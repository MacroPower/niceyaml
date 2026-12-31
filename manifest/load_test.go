package manifest_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"weak"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/matcher"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

var (
	cafeDoc = stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Cafe",
		"metadata:",
		"  name: yamull",
		"spec:",
		"  seats: 40",
	)

	hoursDoc = stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1alpha1",
		"kind: Hours",
		"metadata:",
		"  name: weekday",
		"spec:",
		`  opens: "07:00" # summer hours`,
		`  closes: "19:00"`,
	)

	menuDoc = stringtest.LinesLF(
		"# Fika menu, updated each season.",
		"apiVersion: cafe.jacobcolvin.com/v1beta1",
		"kind: Dish",
		"metadata:",
		"  name: kanelbulle",
		"spec:",
		"  cost: 45 # kr",
		"  tags: vegan",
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

	// A MenuItem whose kind is misspelled.
	specialsDoc = stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Menuitem",
		"metadata:",
		"  name: smorgas",
	)

	// A Tab at v0, which [tabOptions] removes while the kind still lists
	// it.
	tabDoc = stringtest.LinesLF(
		"apiVersion: v0",
		"kind: Tab",
		"metadata:",
		"  name: jar",
	)

	// The files of the example directory.
	exampleFiles = map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc, "menu.yaml": menuDoc}

	// A MenuItem at each version, each of which sets the fields that the
	// schemas of [deprecationOptions] deprecate.
	deprecatedMenu = stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1beta1",
		"kind: Dish",
		"metadata:",
		"  name: kanelbulle",
		"spec:",
		"  cost: 45",
		"  legacyPricing: true",
		"---",
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: MenuItem",
		"metadata:",
		"  name: semla",
		"spec:",
		"  price: 65",
		"  legacyPricing: true",
	)

	// The error of an alarm level that a document misspells.
	errUnknownAlarmLevel = errors.New("unknown level")
)

// mapFS returns a file system that holds files under the directory config.
func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, text := range files {
		fsys["config/"+name] = &fstest.MapFile{Data: []byte(text)}
	}

	return fsys
}

// configFS returns the input of the directory config of a file system that
// holds files there, read with opts.
func configFS(files map[string]string, opts ...input.Option) input.Input {
	return input.FS(mapFS(files), "config", opts...)
}

// notExistReason returns the reason that the system gives for a path that
// does not exist, such as "no such file or directory".
func notExistReason(t *testing.T) string {
	t.Helper()

	return openReason(t, filepath.Join(t.TempDir(), "missing"))
}

// openReason returns the reason that the system gives when it refuses to
// open the file at name, such as "permission denied".
func openReason(t *testing.T, name string) string {
	t.Helper()

	f, err := os.Open(name) //nolint:gosec // A test file.
	if err == nil {
		require.NoError(t, f.Close())
	}

	var pe *fs.PathError

	require.ErrorAs(t, err, &pe)

	return pe.Err.Error()
}

// tabOptions returns the options that add the kind Tab and remove its v0,
// a version that the kind still lists.
func tabOptions() []manifest.RegistryOption {
	return []manifest.RegistryOption{
		manifest.WithRemoved("v0", "Tab"),
		manifest.WithKinds(manifest.NewKind[Tip]("Tab",
			manifest.Version("v0"),
			manifest.Version("v1"),
		)),
	}
}

// listObjects returns a line for each object of set, in load order.
func listObjects(set *manifest.Set) []string {
	var got []string

	for o := range set.Objects() {
		version := o.Version
		if version == "" {
			version = "unversioned"
		}

		got = append(got, fmt.Sprintf("%s %q %s up-to-date=%t", o.Kind, o.Name, version, o.UpToDate))
	}

	return got
}

// loadCase is a case of a table that loads files from the directory config
// of a file system.
type loadCase struct {
	files map[string]string
	opts  []manifest.RegistryOption
	in    []input.Option
	load  []manifest.LoadOption
	want  []string
	warns string
	err   string
	// Matches lists the errors that the error of the load, or its warnings
	// when the load succeeds, must match. NotMatches lists the errors that
	// the error of the load must not match.
	matches, notMatches []error
}

// run loads the files of tc with the registry of its opts. It compares the
// objects and the warnings of the set, or the error of the load.
func (tc loadCase) run(t *testing.T) {
	t.Helper()

	set, err := manifest.MustNewRegistry(tc.opts...).Load(t.Context(), configFS(tc.files, tc.in...), tc.load...)
	if tc.err != "" {
		require.Error(t, err)
		assert.Nil(t, set)
		assert.Equal(t, tc.err, niceyaml.FormatError(err))
		require.ErrorAs(t, err, new(*manifest.LoadError))

		for _, m := range tc.matches {
			require.ErrorIs(t, err, m)
		}

		for _, m := range tc.notMatches {
			require.NotErrorIs(t, err, m)
		}

		return
	}

	require.NoError(t, err)
	assert.Equal(t, tc.want, listObjects(set))

	if tc.warns == "" {
		require.NoError(t, set.Warnings())

		return
	}

	assert.Equal(t, tc.warns, niceyaml.FormatError(set.Warnings()))

	for _, m := range tc.matches {
		require.ErrorIs(t, set.Warnings(), m)
	}
}

func TestRegistry_Load(t *testing.T) {
	t.Parallel()

	// The opts of each case come after those of [cafeOptions].
	tcs := map[string]loadCase{
		"example directory": {
			files: exampleFiles,
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			warns: stringtest.JoinLF(
				`config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"`-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Hours",
				"   3 | metadata:",
			),
		},
		"unknown kind close to a name": {
			files: map[string]string{
				"cafe.yaml":     cafeDoc,
				"specials.yaml": specialsDoc,
			},
			err: stringtest.JoinLF(
				`config/specials.yaml:2:7: $.kind: unknown kind "Menuitem"`,
				`|-- did you mean "MenuItem"?`,
				"`-- a newer release of cafe might read this kind",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Menuitem",
				"     |       ^^^^^^^^",
				"   3 | metadata:",
				"   4 |   name: smorgas",
			),
			matches: []error{manifest.ErrUnknownKind},
		},
		"unknown kind far from every name": {
			files: map[string]string{
				"cafe.yaml":  cafeDoc,
				"other.yaml": stringtest.LinesLF("apiVersion: example.com/v1", "kind: Deployment"),
			},
			err: stringtest.JoinLF(
				`config/other.yaml:2:7: $.kind: unknown kind "Deployment"`,
				"`-- cafe reads Cafe, Hours, and MenuItem",
				"",
				"   1 | apiVersion: example.com/v1",
				"   2 | kind: Deployment",
				"     |       ^^^^^^^^^^",
			),
			matches: []error{manifest.ErrUnknownKind},
		},
		"unknown version": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v2",
					"kind: Hours",
					"metadata:",
					"  name: weekday",
				),
			},
			err: stringtest.JoinLF(
				`config/hours.yaml:1:13: $.apiVersion: unknown version "cafe.jacobcolvin.com/v2" for Hours`,
				"|-- cafe reads cafe.jacobcolvin.com/v1alpha1 and cafe.jacobcolvin.com/v1",
				"`-- a newer release of cafe might read this version",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v2",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Hours",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrUnknownVersion},
		},
		"unknown version under an old kind name": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"specials.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v2",
					"kind: Dish",
					"metadata:",
					"  name: smorgas",
				),
			},
			err: stringtest.JoinLF(
				`config/specials.yaml:1:13: $.apiVersion: unknown version "cafe.jacobcolvin.com/v2" for MenuItem`,
				"|-- cafe reads cafe.jacobcolvin.com/v1beta1 and cafe.jacobcolvin.com/v1",
				"|-- a newer release of cafe might read this version",
				"`-- cafe.jacobcolvin.com/v1beta1 calls MenuItem \"Dish\"",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v2",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Dish",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrUnknownVersion},
		},
		"kind name the version does not give": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Dish",
					"metadata:",
					"  name: semla",
				),
			},
			err: stringtest.JoinLF(
				`config/menu.yaml:2:7: $.kind: cafe.jacobcolvin.com/v1 has no kind "Dish"`,
				`|-- cafe.jacobcolvin.com/v1 calls it "MenuItem"`,
				"`-- set kind to \"MenuItem\", or set apiVersion to cafe.jacobcolvin.com/v1beta1, which calls it \"Dish\"",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Dish",
				"     |       ^^^^",
				"   3 | metadata:",
				"   4 |   name: semla",
			),
			matches: []error{manifest.ErrKindMismatch},
		},
		"removed version": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"old-menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1alpha1",
					"kind: Dish",
					"metadata:",
					"  name: semla",
				),
			},
			err: stringtest.JoinLF(
				`config/old-menu.yaml:1:13: $.apiVersion: removed version "cafe.jacobcolvin.com/v1alpha1" of Dish`,
				"`-- cafe 3.0 removed Dish v1alpha1, see https://jacobcolvin.com/cafe/upgrade/3",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Dish",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"removed version that the kind still lists": {
			files: map[string]string{"cafe.yaml": cafeDoc, "tab.yaml": tabDoc},
			opts:  tabOptions(),
			err: stringtest.JoinLF(
				`config/tab.yaml:1:13: $.apiVersion: removed version "v0" of Tab`,
				"",
				"   1 | apiVersion: v0",
				"     |             ^^",
				"   2 | kind: Tab",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"missing type fields in a walked file": {
			files: map[string]string{"cafe.yaml": cafeDoc, "notes.yaml": "- buy oat milk\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing apiVersion and kind",
				"`-- add apiVersion and kind, or move the file out of config",
				"",
				"   1 | - buy oat milk",
				"     | ^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"missing kind": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml":    stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "a: 1"),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:1: missing kind",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"     | ^^^^^^^^^^",
				"   2 | a: 1",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"kind under a null tag": {
			// The decode reads the kind as null, so the document lacks it.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml":    stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "kind: !!null Cafe"),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:1: missing kind",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"     | ^^^^^^^^^^",
				"   2 | kind: !!null Cafe",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"kind below a null tag on its mapping": {
			// The decode reads metadata as null, so the document lacks the
			// kind.
			opts: []manifest.RegistryOption{manifest.WithKindField(meta.Child("kind"))},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1", "metadata: !!null &m {kind: Cafe, name: yamull}",
			)},
			err: stringtest.JoinLF(
				"config: 2 errors",
				"|-- config/cafe.yaml:1:1: missing kind",
				"`-- missing Cafe",
				"    `-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
				"",
				"config/cafe.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"     | ^^^^^^^^^^ missing kind",
				"   2 | metadata: !!null &m {kind: Cafe, name: yamull}",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version under a null tag": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml": stringtest.LinesLF(
					"apiVersion: !!null cafe.jacobcolvin.com/v1", "kind: MenuItem", "metadata:", "  name: z",
				),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:1: missing apiVersion",
				"",
				"   1 | apiVersion: !!null cafe.jacobcolvin.com/v1",
				"     | ^^^^^^^^^^",
				"   2 | kind: MenuItem",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version under an int tag": {
			// The decode rejects the text under !!int, which does not
			// spell an integer.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml": stringtest.LinesLF(
					"apiVersion: !!int cafe.jacobcolvin.com/v1", "kind: MenuItem", "metadata:", "  name: z",
				),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:19: $.apiVersion: apiVersion must be text",
				"",
				"   1 | apiVersion: !!int cafe.jacobcolvin.com/v1",
				"     |                   ^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: MenuItem",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version under a binary tag": {
			// The decode rejects the text, because it is not base64.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml": stringtest.LinesLF(
					"apiVersion: !!binary cafe.jacobcolvin.com/v1", "kind: MenuItem", "metadata:", "  name: z",
				),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:22: $.apiVersion: apiVersion must be text",
				"",
				"   1 | apiVersion: !!binary cafe.jacobcolvin.com/v1",
				"     |                      ^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: MenuItem",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version in base64 under a binary tag": {
			// The decode reads the bytes of the base64 text.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml": stringtest.LinesLF(
					"apiVersion: !!binary Y2FmZS5qYWNvYmNvbHZpbi5jb20vdjE=", "kind: MenuItem", "metadata:", "  name: z",
				),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:22: $.apiVersion: go-yaml's decoder reads !!binary Y2FmZS5qYWNvYmNvbHZpbi5jb20vdjE= as "+
					`"cafe.jacobcolvin.com/v1"; write "Y2FmZS5qYWNvYmNvbHZpbi5jb20vdjE="`,
				"",
				"   1 | apiVersion: !!binary Y2FmZS5qYWNvYmNvbHZpbi5jb20vdjE=",
				"     |                      ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: MenuItem",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version under a timestamp tag": {
			// The decode reads a time, which is not text.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"x.yaml": stringtest.LinesLF(
					"apiVersion: !!timestamp cafe.jacobcolvin.com/v1", "kind: MenuItem", "metadata:", "  name: z",
				),
			},
			err: stringtest.JoinLF(
				"config/x.yaml:1:25: $.apiVersion: apiVersion must be text",
				"",
				"   1 | apiVersion: !!timestamp cafe.jacobcolvin.com/v1",
				"     |                         ^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: MenuItem",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"kind from an alias": {
			files: map[string]string{
				"cafe.yaml":  cafeDoc,
				"hours.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "kind: *k"),
			},
			err: stringtest.JoinLF(
				"config/hours.yaml:2:7: $.kind: kind must not come from an alias",
				"`-- write the kind in the document itself",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: *k",
				"     |       ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"kind from an alias of a reference document": {
			// The path to the kind selects the alias, but the load reads a
			// type field only where the document writes it.
			files: map[string]string{
				"cafe.yaml":  cafeDoc,
				"hours.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "kind: *k"),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(niceyaml.NewSourceFromString("k: &k Hours\n"))),
			},
			err: stringtest.JoinLF(
				"config/hours.yaml:2:7: $.kind: kind must not come from an alias",
				"`-- write the kind in the document itself",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: *k",
				"     |       ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"name from a merge key": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  labels: &b {name: yamull}",
					"  <<: *b",
				),
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:5:3: $.metadata.name: name must not come from a merge key",
				"`-- write the name in the document itself",
				"",
				"   3 | metadata:",
				"   4 |   labels: &b {name: yamull}",
				"   5 |   <<: *b",
				"     |   ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"name from a merge key whose source holds it before a merge key of a reference document": {
			// The source b holds name itself, so the decode reads it from
			// b and not from the reference document that b merges.
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  labels: &b {<<: *r, name: yamull}",
					"  <<: *b",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &r {name: other}\n"),
				)),
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:5:3: $.metadata.name: name must not come from a merge key",
				"`-- write the name in the document itself",
				"",
				"   3 | metadata:",
				"   4 |   labels: &b {<<: *r, name: yamull}",
				"   5 |   <<: *b",
				"     |   ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"name of the mapping before a merge key that brings in a name": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  labels: &b {name: other}",
					"  name: yamull",
					"  <<: *b",
				),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"type fields before a merge key of a reference document that holds them": {
			// The kind of the document wins over the kind of the reference
			// document, so the load routes the document as Hours.
			opts: []manifest.RegistryOption{
				manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)),
			},
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Hours",
					"<<: *b",
					"metadata:",
					"  name: weekday",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {kind: Cafe, spec: {seats: 2}}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"type fields before a merge key of a reference document without them": {
			// The decoder reads the type fields of the document itself.
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Hours",
					"<<: *b",
					"metadata:",
					"  name: weekday",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {spec: {open: 8}}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"kind before apiVersion and a merge key of a reference document that holds apiVersion": {
			// The apiVersion of the document wins over the one of the
			// reference document.
			opts: []manifest.RegistryOption{
				manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)),
			},
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"kind: Hours",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"<<: *b",
					"metadata:",
					"  name: weekday",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {apiVersion: other/v1, spec: {open: 8}}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"metadata before a merge key of a reference document that holds metadata": {
			// The metadata of the document wins over the metadata of the
			// reference document.
			opts: []manifest.RegistryOption{
				manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)),
			},
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"metadata:",
					"  name: weekday",
					"<<: *b",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Hours",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {metadata: {name: other}, spec: {open: 8}}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"metadata and type fields before a merge key of a reference document that holds apiVersion": {
			// The type fields of the document win over the apiVersion of
			// the reference document.
			opts: []manifest.RegistryOption{
				manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)),
			},
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"metadata:",
					"  name: weekday",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Hours",
					"<<: *b",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {apiVersion: other/v1, spec: {open: 8}}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"merge key whose alias reads an anchor between the type fields that merges apiVersion": {
			// The apiVersion of the document wins over the one that the
			// merge key brings in.
			opts: []manifest.RegistryOption{
				manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)),
			},
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"extra: &x {<<: *b}",
					"kind: Hours",
					"<<: *x",
					"metadata:",
					"  name: weekday",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {apiVersion: other/v1}\n"),
				)),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"type fields after a merge key that reads a reference document": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"<<: *b",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {spec: {seats: 2}}\n"),
				)),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"name before a merge key of a reference document that holds a name": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
					"  <<: *b",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {name: other, labels: {floor: one}}\n"),
				)),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"name before a merge key of a reference document without it": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
					"  <<: *b",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {labels: {floor: one}}\n"),
				)),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"name after a merge key that reads a reference document": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  <<: *b",
					"  name: yamull",
				),
			},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {name: other, labels: {floor: one}}\n"),
				)),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"name that is no string": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: 0x10",
				),
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:4:9: $.metadata.name: name must be a non-empty string",
				"",
				"   2 | kind: Cafe",
				"   3 | metadata:",
				"   4 |   name: 0x10",
				"     |         ^^^^",
			),
			matches: []error{manifest.ErrMissingName},
		},
		"duplicate name": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu-extra.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1beta1",
					"kind: Dish",
					"metadata:",
					"  name: semla",
				),
				"menu.yaml": menuDoc,
			},
			err: stringtest.JoinLF(
				`config/menu.yaml:13:9: $.metadata.name: duplicate MenuItem "semla"`,
				"`-- config/menu-extra.yaml:4:9: $.metadata.name: first defined here",
				"",
				"config/menu.yaml",
				"  11 | kind: MenuItem",
				"  12 | metadata:",
				"  13 |   name: semla",
				"     |         ^^^^^",
				"  14 | spec:",
				"  15 |   price: 65",
				"",
				"config/menu-extra.yaml",
				"   2 | kind: Dish",
				"   3 | metadata:",
				"   4 |   name: semla",
				"     |         ^^^^^ first defined here",
			),
			matches: []error{manifest.ErrDuplicateName},
		},
		"missing required kind": {
			files: map[string]string{"menu.yaml": menuDoc},
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			),
			matches: []error{manifest.ErrMissingManifest},
		},
		"missing required kind in an empty directory": {
			files: map[string]string{"cafe.YAML": cafeDoc},
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"|-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
				"`-- config holds no file that matches *.yaml or *.yml",
			),
			matches: []error{manifest.ErrMissingManifest},
		},
		"second singleton": {
			files: map[string]string{
				"cafe-copy.yaml": strings.Replace(cafeDoc, "yamull", "copy", 1),
				"cafe.yaml":      cafeDoc,
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:7: $.kind: more than one Cafe",
				"`-- config/cafe-copy.yaml:2:7: $.kind: first defined here",
				"",
				"config/cafe.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"     |       ^^^^",
				"   3 | metadata:",
				"   4 |   name: yamull",
				"",
				"config/cafe-copy.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"     |       ^^^^ first defined here",
				"   3 | metadata:",
				"   4 |   name: copy",
			),
			matches: []error{manifest.ErrExtraManifest},
		},
		"schema violation in a second document": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu.yaml": strings.Replace(menuDoc, "price: 65", "price: 0", 1),
			},
			err: stringtest.JoinLF(
				"config/menu.yaml:15:10: $.spec.price: 0 is less than 1",
				"",
				"  13 |   name: semla",
				"  14 | spec:",
				"  15 |   price: 0",
				"     |          ^",
				"  16 |   tags: [seasonal]",
				"  17 |   legacyPricing: true",
			),
		},
		"unknown field beside the type fields": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
					"wifi: open",
				),
			},
			err: stringtest.JoinLF(
				`config/cafe.yaml:5:1: $.wifi~: unknown field "wifi"`,
				"",
				"   3 | metadata:",
				"   4 |   name: yamull",
				"   5 | wifi: open",
				"     | ^^^^",
			),
			matches: []error{niceyaml.ErrUnknownField},
		},
		"unknown field and a rejected value beside the type fields": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
					"spec:",
					"  seats: many",
					"wifi: open",
				),
			},
			err: stringtest.JoinLF(
				"config: 2 errors",
				"|-- config/cafe.yaml:6:10: $.spec.seats: expected integer, got string",
				"`-- config/cafe.yaml:7:1: $.wifi~: unknown field \"wifi\"",
				"",
				"config/cafe.yaml",
				"   4 |   name: yamull",
				"   5 | spec:",
				"   6 |   seats: many",
				"     |          ^^^^ expected integer, got string",
				"   7 | wifi: open",
				"     | ^^^^ unknown field \"wifi\"",
			),
			matches: []error{niceyaml.ErrUnknownField},
		},
		"flow mapping with type fields": {
			files: map[string]string{
				"cafe.yaml": "{apiVersion: cafe.jacobcolvin.com/v1, kind: Cafe, metadata: {name: yamull}}\n",
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"anchored mapping with type fields": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"&cafe",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
				),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"tagged mapping with type fields": {
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF(
					"!!map",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Cafe",
					"metadata:",
					"  name: yamull",
				),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"failing load with a warning": {
			files: map[string]string{
				"cafe.yaml":     cafeDoc,
				"hours.yaml":    hoursDoc,
				"specials.yaml": specialsDoc,
			},
			err: stringtest.JoinLF(
				"config: 1 error, 1 warning",
				`|-- config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"|   `-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1",
				"`-- config/specials.yaml:2:7: $.kind: unknown kind \"Menuitem\"",
				`    |-- did you mean "MenuItem"?`,
				"    `-- a newer release of cafe might read this kind",
				"",
				"config/hours.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				`     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^ warning: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"   2 | kind: Hours",
				"   3 | metadata:",
				"",
				"config/specials.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Menuitem",
				`     |       ^^^^^^^^ unknown kind "Menuitem"`,
				"   3 | metadata:",
				"   4 |   name: smorgas",
			),
			matches: []error{manifest.ErrUnknownKind, manifest.ErrDeprecated},
		},
		"strict mode": {
			files: map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc},
			load:  []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			err: stringtest.JoinLF(
				`config/hours.yaml:1:13: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"`-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Hours",
				"   3 | metadata:",
			),
			matches: []error{manifest.ErrDeprecated},
		},
		"filtered warning in strict mode": {
			files: map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc},
			load: []manifest.LoadOption{
				manifest.WithWarningsAsErrors(true),
				manifest.WithWarningFilter(func(w *manifest.Problem) bool {
					allowed := errors.Is(w, manifest.ErrDeprecatedVersion) && w.Kind == "Hours" &&
						w.Version == "cafe.jacobcolvin.com/v1alpha1" && w.File == "config/hours.yaml"

					return !allowed
				}),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
			},
		},
		"deprecated kind": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"tip.yaml": stringtest.LinesLF(
					"apiVersion: tip/v1",
					"kind: Tip",
					"metadata:",
					"  name: jar",
				),
			},
			opts: withKinds(manifest.NewKind[Tip]("Tip", manifest.NameField(meta.Child("name")),
				manifest.DeprecatedKind("cafe 5.0 removes Tip"),
				manifest.Version("tip/v1"),
			)),
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Tip "jar" tip/v1 up-to-date=true`,
			},
			warns: stringtest.JoinLF(
				`config/tip.yaml:2:7: warning: $.kind: deprecated kind "Tip"`,
				"`-- cafe 5.0 removes Tip",
				"",
				"   1 | apiVersion: tip/v1",
				"   2 | kind: Tip",
				"     |       ^^^",
				"   3 | metadata:",
				"   4 |   name: jar",
			),
		},
		"set checks off": {
			files: map[string]string{"cafe-copy.yaml": cafeDoc, "cafe.yaml": cafeDoc},
			load:  []manifest.LoadOption{manifest.WithSetChecks(false)},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
		},
		"ignored documents": {
			files: map[string]string{
				"cafe.yaml":   cafeDoc,
				"deploy.yaml": stringtest.LinesLF("apiVersion: apps/v1", "kind: Deployment"),
			},
			opts: []manifest.RegistryOption{manifest.WithIgnore(matcher.Text(paths.Doc().Child("apiVersion"),
				func(v string) bool { return !strings.HasPrefix(v, "cafe.jacobcolvin.com/") }))},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"documents that several ignores skip": {
			files: map[string]string{
				"cafe.yaml":   cafeDoc,
				"deploy.yaml": stringtest.LinesLF("apiVersion: apps/v1", "kind: Deployment"),
				"map.yaml":    stringtest.LinesLF("apiVersion: v1", "kind: ConfigMap"),
			},
			opts: []manifest.RegistryOption{
				manifest.WithIgnore(matcher.Content(paths.Doc().Child("apiVersion"), "apps/v1")),
				manifest.WithIgnore(matcher.Content(paths.Doc().Child("kind"), "ConfigMap")),
			},
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"older document whose new layout a matcher rejects": {
			// A load asks the matchers about the text of the file alone.
			files: map[string]string{"hours.yaml": hoursDoc},
			opts:  []manifest.RegistryOption{rejects(spec.Child("open"))},
			load:  []manifest.LoadOption{manifest.WithSetChecks(false)},
			want:  []string{`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`},
			warns: stringtest.JoinLF(
				`config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"`-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
				"   2 | kind: Hours",
				"   3 | metadata:",
			),
		},
		"empty and comment files": {
			files: map[string]string{"cafe.yaml": cafeDoc, "empty.yaml": "", "notes.yaml": "# nothing\n"},
			want:  []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.opts = cafeOptions(tc.opts...)
			tc.run(t)
		})
	}
}

func TestRegistry_Load_Inputs(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)

	cafe := niceyaml.NewSourceFromString(cafeDoc, niceyaml.WithName("cafe.yaml"))
	hours := niceyaml.NewSourceFromString(hoursDoc, niceyaml.WithName("hours.yaml"))
	nope := niceyaml.NewSourceFromString(stringtest.LinesLF("apiVersion: x/v1", "kind: Nope"),
		niceyaml.WithName("nope.yaml"))
	cafePath := yamltest.WriteFile(t, t.TempDir(), "config/cafe.yaml", cafeDoc)

	tcs := map[string]struct {
		// The options of the registry, in place of [cafeOptions].
		opts []manifest.RegistryOption
		in   input.Input
		want []string
		err  string
	}{
		"source without type fields that several unversioned kinds can take": {
			// A source is not a file of a directory, so the error does not
			// ask the user to move the file.
			opts: withKinds(
				manifest.NewKind[CafeSpec]("Cafe", manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
				manifest.NewKind[HoursSpec](
					"Hours",
					manifest.Unversioned(),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				),
			),
			in: input.Sources(niceyaml.NewSourceFromString("seats: 12\n", niceyaml.WithName("notes.yaml"))),
			err: stringtest.LinesLF(
				"notes.yaml:1:1: missing kind",
				"`-- set kind to Cafe or Hours",
				"",
			),
		},
		"sources": {
			in: input.Sources(cafe, hours),
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
			},
		},
		"directory and a file inside it": {
			in:   input.Join(input.Path(filepath.Dir(cafePath)), input.Path(cafePath)),
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"one source twice": {
			in:   input.Join(input.Sources(cafe), input.Sources(cafe)),
			want: []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"one file of a file system twice": {
			in: input.Join(
				configFS(map[string]string{"cafe.yaml": cafeDoc}),
				input.FS(mapFS(map[string]string{"cafe.yaml": cafeDoc}), "config/cafe.yaml"),
			),
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err: "more than one Cafe",
		},
		"zero input": {
			in: input.Input{},
			err: stringtest.JoinLF(
				"missing Cafe",
				"`-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			),
		},
		"named heading of a lone source": {
			in:  input.Sources(niceyaml.NewSourceFromString("", niceyaml.WithName("stdin.yaml"))),
			err: "stdin.yaml: missing Cafe",
		},
		"named heading of a lone reader": {
			in:  input.Reader("body.yaml", strings.NewReader("")),
			err: "body.yaml: missing Cafe",
		},
		"path of a dash": {
			in:  input.Path("-"),
			err: "-: " + notExistReason(t),
		},
		"unnamed heading of several inputs": {
			in:  input.Join(input.Sources(hours), input.Sources(nope)),
			err: "2 errors, 1 warning\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := reg
			if tc.opts != nil {
				reg = manifest.MustNewRegistry(tc.opts...)
			}

			set, err := reg.Load(t.Context(), tc.in)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, niceyaml.FormatError(err), tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, listObjects(set))
		})
	}
}

// TestRegistry_Load_DotDotAfterSymlink loads the directory that "link/.."
// names, with link leading to real/sub. The OS reads real, so the heading
// of the load names real.
func TestRegistry_Load_DotDotAfterSymlink(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows drops a .. element as text before it follows a symlink")
	}

	dir := t.TempDir()

	tree{
		files: map[string]string{"real/hours.yaml": hoursDoc},
		dirs:  []string{"real/sub"},
		links: map[string]string{"link": "real/sub"},
	}.write(t, dir)

	physical, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	// The test builds the path as text, because filepath.Join cleans it.
	_, err = newCafeRegistry(t).Load(t.Context(), input.Path(dir+"/link/.."))
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(niceyaml.FormatError(err), filepath.Join(physical, "real")+": "),
		niceyaml.FormatError(err))
}

// TestRegistry_Load_LinkProblems loads a directory whose only file that
// the patterns select is a link that the walk cannot read. The walk
// selected the link, so the missing Cafe does not say that the directory
// does not hold a file that matches.
func TestRegistry_Load_LinkProblems(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		fsys   func(dir string) fs.FS
		target string
		// The problem of the link, as the load formats it.
		problem string
		err     error
	}{
		"link that the file system does not report": {
			fsys: func(dir string) fs.FS {
				// The struct hides every method of the file system but
				// Open.
				return struct{ fs.FS }{os.DirFS(dir)}
			},
			target: "../shared/hours.yaml",
			problem: stringtest.JoinLF(
				"|-- config/hours.yaml: is a link, and the file system does not report where it leads",
				"|   `-- pass WithOutsideLinks(true) to read it, or implement fs.ReadLinkFS in the file system "+
					"and in each file system that it wraps",
			),
			err: input.ErrOutsideLink,
		},
		"link that Lstat cannot describe": {
			fsys:    func(dir string) fs.FS { return lstatDeniedFS{os.DirFS(dir)} },
			target:  "../shared/hours.yaml",
			problem: "|-- config/hours.yaml: permission denied",
			err:     fs.ErrPermission,
		},
		"link outside the directory": {
			fsys:   os.DirFS,
			target: "../shared/hours.yaml",
			problem: stringtest.JoinLF(
				"|-- config/hours.yaml: links to ../shared/hours.yaml, which leads outside config",
				"|   `-- copy the file into config, or make config itself the link",
			),
			err: input.ErrOutsideLink,
		},
		"dangling link": {
			fsys:    os.DirFS,
			target:  "gone.yaml",
			problem: "|-- config/hours.yaml: links to gone.yaml, which does not exist",
			err:     fs.ErrNotExist,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			tree{
				files: map[string]string{"shared/hours.yaml": hoursDoc},
				links: map[string]string{"config/hours.yaml": tc.target},
			}.write(t, dir)

			_, err := newCafeRegistry(t).Load(t.Context(), input.FS(tc.fsys(dir), "config"))
			require.ErrorIs(t, err, tc.err)
			require.ErrorIs(t, err, manifest.ErrMissingManifest)

			assert.Equal(t, stringtest.JoinLF(
				"config: 2 errors",
				tc.problem,
				"`-- missing Cafe",
				"    `-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			), niceyaml.FormatError(err))
		})
	}
}

// lstatDeniedFS is a file system that implements [fs.ReadLinkFS] and whose
// Lstat fails with an error that matches [fs.ErrPermission].
type lstatDeniedFS struct{ fs.FS }

func (f lstatDeniedFS) ReadLink(name string) (string, error) {
	return fs.ReadLink(f.FS, name) //nolint:wrapcheck // The walk reads the error of the file system.
}

func (f lstatDeniedFS) Lstat(name string) (fs.FileInfo, error) {
	return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrPermission}
}

func TestRegistry_Load_Context(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := newCafeRegistry(t).Load(ctx, configFS(map[string]string{"cafe.yaml": cafeDoc}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestRegistry_Check(t *testing.T) {
	t.Parallel()

	errPricey := errors.New("pricey")

	// A check that binds an error in the MenuItem kanelbulle through its
	// Object. Kanelbulle migrates, so the error tests the bind of a
	// migrated document.
	failKanelbulle := manifest.WithCheck(func(_ context.Context, set *manifest.Set) error {
		item, ok := set.Get[MenuItem]("kanelbulle")
		if !ok {
			return errors.New("no kanelbulle")
		}

		return item.Bind(niceyaml.NewError("too cheap", niceyaml.AtPath(spec.Child("price"))))
	})

	menuExtra := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1beta1",
		"kind: Dish",
		"metadata:",
		"  name: semla",
	)

	// The opts of each case come after those of [cafeOptions]. The err and
	// warns fields hold the first line of each error.
	tcs := map[string]struct {
		files   map[string]string
		opts    []manifest.RegistryOption
		load    []manifest.LoadOption
		want    []string
		warns   string
		err     string
		matches []error
	}{
		"passing load": {
			files: exampleFiles,
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			warns:   `config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
			matches: []error{manifest.ErrDeprecated},
		},
		"failing document beside a warning": {
			files: map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc, "specials.yaml": specialsDoc},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
			},
			err:     "config: 1 error, 1 warning",
			matches: []error{manifest.ErrUnknownKind, manifest.ErrDeprecated},
		},
		"schema violation in a second document": {
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu.yaml": strings.Replace(menuDoc, "price: 65", "price: 0", 1),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
			},
			err:     "config/menu.yaml:15:10: $.spec.price: 0 is less than 1",
			matches: []error{schema.ErrViolation},
		},
		"duplicate name": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu-extra.yaml": menuExtra, "menu.yaml": menuDoc},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
			},
			err:     `config/menu.yaml:13:9: $.metadata.name: duplicate MenuItem "semla"`,
			matches: []error{manifest.ErrDuplicateName},
		},
		"second singleton": {
			files: map[string]string{
				"cafe-copy.yaml": strings.Replace(cafeDoc, "yamull", "copy", 1),
				"cafe.yaml":      cafeDoc,
			},
			want:    []string{`Cafe "copy" cafe.jacobcolvin.com/v1 up-to-date=true`},
			err:     "config/cafe.yaml:2:7: $.kind: more than one Cafe",
			matches: []error{manifest.ErrExtraManifest},
		},
		"missing required kind": {
			files: map[string]string{"menu.yaml": menuDoc},
			want: []string{
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err:     "config: missing Cafe",
			matches: []error{manifest.ErrMissingManifest},
		},
		"strict mode": {
			files:   map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc},
			load:    []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			want:    []string{`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`},
			err:     `config/hours.yaml:1:13: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
			matches: []error{manifest.ErrDeprecated},
		},
		"strict mode with every warning dropped": {
			files: map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc},
			load: []manifest.LoadOption{
				manifest.WithWarningsAsErrors(true),
				manifest.WithWarningFilter(func(*manifest.Problem) bool { return false }),
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`,
			},
		},
		"set checks off": {
			files: map[string]string{
				"cafe-copy.yaml": cafeDoc,
				"cafe.yaml":      cafeDoc,
				"menu.yaml":      strings.Replace(menuDoc, "price: 65", "price: 0", 1),
			},
			load: []manifest.LoadOption{manifest.WithSetChecks(false)},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
			},
			err: "config/menu.yaml:15:10: $.spec.price: 0 is less than 1",
		},
		"check error bound through an object": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc},
			opts:  []manifest.RegistryOption{failKanelbulle},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err: "config/menu.yaml:7:9: $.spec.price: too cheap",
		},
		"check error bound through the current document": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc},
			opts: []manifest.RegistryOption{manifest.WithCheck(func(ctx context.Context, set *manifest.Set) error {
				item, ok := set.Get[MenuItem]("kanelbulle")
				if !ok {
					return errors.New("no kanelbulle")
				}

				// The validator reads the price, which the file of
				// kanelbulle writes as cost.
				return item.Current.Validate(ctx, niceyaml.ValidatorFunc(
					func(ctx context.Context, n *niceyaml.Node) error {
						price, err := n.DecodeAt[int](ctx, spec.Child("price"))
						if err != nil {
							return err
						}

						return niceyaml.NewError(fmt.Sprintf("%d kr is too cheap", price),
							niceyaml.AtPath(spec.Child("price")))
					},
				))
			})},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err: "config/menu.yaml:7:9: $.spec.price: 45 kr is too cheap",
		},
		"check error bound in no document": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc},
			opts: []manifest.RegistryOption{manifest.WithCheck(func(context.Context, *manifest.Set) error {
				return errPricey
			})},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err:     "config: pricey",
			matches: []error{errPricey},
		},
		"check error bound in a whole file": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc},
			opts: []manifest.RegistryOption{manifest.WithCheck(func(_ context.Context, set *manifest.Set) error {
				semla, ok := set.Get[MenuItem]("semla")
				if !ok {
					return errors.New("no semla")
				}

				return semla.Original.Source().Bind(errors.New("whole file"))
			})},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err: "config/menu.yaml: whole file",
		},
		"failing document skips the checks of the set": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc, "specials.yaml": specialsDoc},
			opts:  []manifest.RegistryOption{failKanelbulle},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err:     `config/specials.yaml:2:7: $.kind: unknown kind "Menuitem"`,
			matches: []error{manifest.ErrUnknownKind},
		},
		"check runs after an error of an earlier check": {
			files: map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc},
			opts: []manifest.RegistryOption{
				manifest.WithCheck(func(context.Context, *manifest.Set) error {
					return errPricey
				}),
				failKanelbulle,
			},
			want: []string{
				`Cafe "yamull" cafe.jacobcolvin.com/v1 up-to-date=true`,
				`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
			},
			err:     "config: 2 errors",
			matches: []error{errPricey},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := newCafeRegistry(t, tc.opts...)
			in := configFS(tc.files)

			// Check returns its result even when the documents fail, and
			// its error is the one that Checked.Err returns.
			checked, err := reg.Check(t.Context(), in, tc.load...)
			require.NotNil(t, checked)
			require.Equal(t, checked.Err(), err)
			assert.Equal(t, tc.want, listObjects(checked.Set()))
			assert.Equal(t, checked.Warnings(), checked.Set().Warnings())

			set, loadErr := reg.Load(t.Context(), in, tc.load...)

			if tc.err != "" {
				require.ErrorAs(t, err, new(*manifest.LoadError))
				assert.Equal(t, tc.err, firstLine(niceyaml.FormatError(checked.Err())))
				require.NoError(t, checked.Warnings())

				for _, m := range tc.matches {
					require.ErrorIs(t, checked.Err(), m)
				}

				// Load returns the same error, and a nil set.
				require.Error(t, loadErr)
				assert.Nil(t, set)
				assert.Equal(t, niceyaml.FormatError(checked.Err()), niceyaml.FormatError(loadErr))

				return
			}

			require.NoError(t, checked.Err())
			assert.Equal(t, tc.warns, firstLine(niceyaml.FormatError(checked.Warnings())))

			for _, m := range tc.matches {
				require.ErrorIs(t, checked.Warnings(), m)
			}

			require.NoError(t, loadErr)
			assert.Equal(t, tc.want, listObjects(set))
		})
	}
}

func TestRegistry_Check_Fails(t *testing.T) {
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

			checked, err := newCafeRegistry(t).Check(ctx, tc.in)
			require.ErrorIs(t, err, tc.err)
			assert.Nil(t, checked)
		})
	}
}

// sixteenOptions returns the options of a registry whose version field is
// 16, which a decode also reads for the keys 0x10 and 0o20.
func sixteenOptions() []manifest.RegistryOption {
	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithVersionField(paths.Doc().Child("16")),
		manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe",
			manifest.Unversioned(),
			manifest.Version("cafe.jacobcolvin.com/v1"),
		)),
	}
}

// fanOut returns the text of a reference document whose anchor a0 holds
// the mapping {q: 1}. Each anchor aN up to a<levels> merges the anchor
// before it four times.
func fanOut(levels int) string {
	var b strings.Builder

	b.WriteString("a0: &a0 {q: 1}\n")

	for n := 1; n <= levels; n++ {
		prev := fmt.Sprintf("*a%d", n-1)
		fmt.Fprintf(&b, "a%d: &a%d {<<: [%s, %s, %s, %s]}\n", n, n, prev, prev, prev, prev)
	}

	return b.String()
}

func TestRegistry_Load_Unversioned(t *testing.T) {
	t.Parallel()

	opts := func(extra ...manifest.KindOption) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("cafe"),
			manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe", append(extra,
				manifest.Unversioned(),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			)...)),
		}
	}

	// A registry whose kinds Cafe and Hours both read the unversioned
	// layout without a claim.
	twoPlain := func() []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("cafe"),
			manifest.WithKinds(
				manifest.NewKind[CafeSpec]("Cafe", manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
				manifest.NewKind[HoursSpec](
					"Hours",
					manifest.Unversioned(),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				),
			),
		}
	}

	// A registry whose kind field sits below metadata.
	nested := []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKindField(meta.Child("kind")),
		manifest.WithKinds(manifest.NewKind[Cafe]("Cafe",
			manifest.Unversioned(),
			manifest.Version("cafe.jacobcolvin.com/v1"),
		)),
	}

	// The input of a reference document that holds the anchor b.
	baseReference := []input.Option{
		input.WithSourceOptions(niceyaml.WithReferences(
			niceyaml.NewSourceFromString("base: &b {seats: 5}\n"),
		)),
	}

	tcs := map[string]loadCase{
		"plain document": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": "seats: 40\n"},
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"engine error of the write of the version field over a field that an earlier version created": {
			// The write of v2 created the field, and the write of the next
			// version fails there, so the problem names both.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Cafe",
					manifest.Unversioned(),
					manifest.Version("v2"),
					manifest.Version("v\x01\xff3"),
				)),
			},
			files: map[string]string{"cafe.yaml": "seats: 40\n"},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:1: $: value does not encode: string holds the byte 0xff, "+
					"which is not UTF-8",
				"|-- the document has no apiVersion and no kind, so cafe reads it as an unversioned Cafe",
				"|-- move the file out of config if it is not a Cafe",
				"|-- report this to the authors of cafe",
				"|-- v2 sets $.apiVersion",
				"`-- v\u2401\ufffd3 sets $.apiVersion",
				"",
				"   1 | seats: 40",
				"     | ^^^^^",
			),
		},
		"plain document of the wrong layout": {
			opts:  opts(),
			files: map[string]string{"notes.yaml": "- a\n"},
			// The kind field needs a mapping at the root.
			err: stringtest.JoinLF(
				"config/notes.yaml:1:3: $: cafe.jacobcolvin.com/v1 sets $.kind, but the document holds a sequence",
				"|-- the document has no apiVersion and no kind, so cafe reads it as an unversioned Cafe",
				"|-- move the file out of config if it is not a Cafe",
				"`-- cafe.jacobcolvin.com/v1 sets $.kind",
				"",
				"   1 | - a",
				"     |   ^",
			),
		},
		"version before a merge key that brings it in under another key text": {
			// The decode reads the 0x10 that the merge key brings in as
			// the key 16, but the entry 16 of the mapping wins over it.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: [&b {0x10: a}, *b]", "seats: 9",
			)},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"version before a merge key whose reference document holds it under another key text": {
			// The decode reads the 0x10 of the reference document as the
			// key 16, but the entry 16 of the mapping wins over it.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x10: cafe.jacobcolvin.com/v9}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: *b", "seats: 9",
			)},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"version before a merge key whose reference document merges it under another key text": {
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("inner: &c {0o20: cafe.jacobcolvin.com/v9}\nbase: &b {<<: *c}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: *b", "seats: 9",
			)},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"version before a merge key whose reference document holds a key that does not decode": {
			// The entry 16 of the mapping wins over any key of the
			// reference document, so the load reads the version. The
			// decode then fails at the key !!bool x.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {? !!bool x : other}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: *b", "seats: 9",
			)},
			err: stringtest.JoinLF(
				`config/cafe.yaml:3:5: $.x~: cannot convert "x" to boolean`,
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"   3 | <<: *b",
				"     |     ^",
				"   4 | seats: 9",
			),
		},
		"version before a merge key whose reference document holds other keys": {
			// The entry 16 of the mapping gives the version, and the
			// strict decode then finds the key 0x11, which no field reads.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x11: other}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: *b", "seats: 9",
			)},
			err: stringtest.JoinLF(
				`config/cafe.yaml:3:5: $.0x11~: unknown field "0x11"`,
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"   3 | <<: *b",
				"     |     ^",
				"   4 | seats: 9",
			),
		},
		"no version and a merge key whose reference document holds it under another key text": {
			// The decode reads the 0x10 of the reference document as the
			// version, so the load must not route the document as
			// unversioned.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x10: cafe.jacobcolvin.com/v9}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Cafe", "seats: 9", "<<: *b")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:1: $.16: 16 might come from a merge key that reads a reference document",
				"`-- write the 16 in the document itself",
				"",
				"   1 | kind: Cafe",
				"   2 | seats: 9",
				"   3 | <<: *b",
				"     | ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"no type fields and a merge key whose reference document holds the version under another key text": {
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x10: cafe.jacobcolvin.com/v1}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("seats: 9", "<<: *b")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:1: $.16: 16 might come from a merge key that reads a reference document",
				"`-- write the 16 in the document itself",
				"",
				"   1 | seats: 9",
				"   2 | <<: *b",
				"     | ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"no version and a merge key whose reference document holds a key that does not decode": {
			// A decode cannot read the key !!bool x, so it might read it
			// as 16.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {? !!bool x : other}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Cafe", "seats: 9", "<<: *b")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:1: $.16: 16 might come from a merge key that reads a reference document",
				"`-- write the 16 in the document itself",
				"",
				"   1 | kind: Cafe",
				"   2 | seats: 9",
				"   3 | <<: *b",
				"     | ^^",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version after a merge key whose reference document holds it under another key text": {
			// The entry 16 of the document comes after the merge key, so
			// the decode reads it in place of the 0x10 of the reference
			// document.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x10: cafe.jacobcolvin.com/v9}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"kind: Cafe", "seats: 9", "<<: *b", "16: cafe.jacobcolvin.com/v1",
			)},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"version before a merge key whose reference document fans out": {
			// Each anchor of the reference document merges the one before
			// it four times. The search for the version reads each mapping
			// once. So the load does not take time that grows with the
			// count of paths through the anchors.
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString(fanOut(16)),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "<<: *a16",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:5: aliases expand the document past the alias limit",
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"   3 | <<: *a16",
				"     |     ^",
			),
			matches: []error{niceyaml.ErrExcessiveAliasing},
		},
		"version that a merge key brings in through an alias key that reads its anchor at its own place": {
			// The alias key *n reads the anchor before it, 0x10, also
			// where the merge key brings in the mapping of s. So the merge
			// key brings in the key 16.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"x: &n 0x10", "s: &s {*n : cafe.jacobcolvin.com/v1}", "y: &n 1", "<<: *s", "seats: 9",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:4:1: $.16: 16 must not come from a merge key",
				"`-- write the 16 in the document itself",
				"",
				"   2 | s: &s {*n : cafe.jacobcolvin.com/v1}",
				"   3 | y: &n 1",
				"   4 | <<: *s",
				"     | ^^",
				"   5 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version that a later alias key of a reference document reads": {
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(niceyaml.NewSourceFromString("r: &r 0x10\n"))),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "? *r", ": other",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:3: $.16: 16 must not come from the key *r",
				"|-- 1:1: a decode reads *r in place of this 16",
				"`-- remove one of the two",
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"     | ^^ a decode reads *r in place of this 16",
				"   2 | kind: Cafe",
				"   3 | ? *r",
				"     |   ^^",
				"   4 | : other",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version that a later alias key reads after an anchor on a merge value": {
			// The anchor on the merge value comes before the anchor of a,
			// so *x reads 0x10.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"m:", "  <<: &x {p: 1}", "a: &x 0x10", "16: cafe.jacobcolvin.com/v1", "kind: Cafe", "? *x", ": other",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:6:3: $.16: 16 must not come from the key *x",
				"|-- 4:1: a decode reads *x in place of this 16",
				"`-- remove one of the two",
				"",
				"   2 |   <<: &x {p: 1}",
				"   3 | a: &x 0x10",
				"   4 | 16: cafe.jacobcolvin.com/v1",
				"     | ^^ a decode reads *x in place of this 16",
				"   5 | kind: Cafe",
				"   6 | ? *x",
				"     |   ^^",
				"   7 | : other",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version that a later alias key reads after a merge of an earlier anchor of its name": {
			// The merge key of m2 does not define the anchor &v 1 again,
			// so *v reads the last anchor of its name, &v 0x10.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"k3: &c {k: &v 1}",
				"v: &v 0x10",
				"m2:",
				"  <<: *c",
				"16: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"? *v",
				": other",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:7:3: $.16: 16 must not come from the key *v",
				"|-- 5:1: a decode reads *v in place of this 16",
				"`-- remove one of the two",
				"",
				"   3 | m2:",
				"   4 |   <<: *c",
				"   5 | 16: cafe.jacobcolvin.com/v1",
				"     | ^^ a decode reads *v in place of this 16",
				"   6 | kind: Cafe",
				"   7 | ? *v",
				"     |   ^^",
				"   8 | : other",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version before a later key that does not decode": {
			// A decode cannot read the key !!bool x, so it might read it
			// as 16.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "? !!bool x", ": other",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:10: $.16: 16 might come from the key !!bool x, which does not decode",
				"`-- write the key !!bool x so that it decodes",
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"   3 | ? !!bool x",
				"     |          ^",
				"   4 | : other",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version that a merge key brings in under another key text": {
			opts:  sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("b: &b {0o20: a}", "<<: *b", "seats: 9")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:1: $.16: 16 must not come from a merge key",
				"`-- write the 16 in the document itself",
				"",
				"   1 | b: &b {0o20: a}",
				"   2 | <<: *b",
				"     | ^^",
				"   3 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"no version and a merge key that brings in a key that does not decode": {
			// A decode cannot read the key !!bool x, so it might read it
			// as 16.
			opts:  sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("b: &b {? !!bool x : a}", "<<: *b", "seats: 9")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:1: $.16: 16 might come from a merge key that brings in a key that does not decode",
				"`-- write the 16 in the document itself",
				"",
				"   1 | b: &b {? !!bool x : a}",
				"   2 | <<: *b",
				"     | ^^",
				"   3 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"no version and a merge key whose reference document merges an anchor that no document defines": {
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {<<: *missing}\n"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("seats: 9", "<<: *b")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:5: $: cafe.jacobcolvin.com/v1 sets $.kind, "+
					"which goes through <<: *b at 2:1, a merge key that reads a reference document, so that document decides which names $ reads",
				"|-- the document has no 16 and no kind, so cafe reads it as an unversioned Cafe",
				"|-- move the file out of config if it is not a Cafe",
				"`-- cafe.jacobcolvin.com/v1 sets $.kind",
				"",
				"   1 | seats: 9",
				"   2 | <<: *b",
				"     |     ^^",
			),
			matches: []error{manifest.ErrFieldAlias, paths.ErrReferenceAlias},
		},
		"version before a later key that the decode reads as it without duplicate keys": {
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "0x10: cafe.jacobcolvin.com/v9", "seats: 9",
			)},
			err: stringtest.JoinLF(
				`config/cafe.yaml:3:1: mapping key "0x10" already defined at [1:1]`,
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"   2 | kind: Cafe",
				"   3 | 0x10: cafe.jacobcolvin.com/v9",
				"     | ^^^^",
				"   4 | seats: 9",
			),
			matches: []error{niceyaml.ErrSyntax},
		},
		"version that a later key of the mapping replaces": {
			// The decode reads the key 0x10 as 16, and a later entry wins,
			// so the decode reads v9 as the version. The parse refuses the
			// two keys unless the source allows duplicate keys.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"16: cafe.jacobcolvin.com/v1", "kind: Cafe", "0x10: cafe.jacobcolvin.com/v9", "seats: 9",
			)},
			in: []input.Option{input.WithSourceOptions(niceyaml.WithAllowDuplicateKeys(true))},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:1: $.16: 16 must not come from the key 0x10",
				"|-- 1:1: a decode reads 0x10 in place of this 16",
				"`-- remove one of the two",
				"",
				"   1 | 16: cafe.jacobcolvin.com/v1",
				"     | ^^ a decode reads 0x10 in place of this 16",
				"   2 | kind: Cafe",
				"   3 | 0x10: cafe.jacobcolvin.com/v9",
				"     | ^^^^",
				"   4 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version that a later alias key of the mapping replaces": {
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"x: &k 0x10", "16: cafe.jacobcolvin.com/v1", "*k : other", "kind: Cafe", "seats: 9",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:3:1: $.16: 16 must not come from the key *k",
				"|-- 2:1: a decode reads *k in place of this 16",
				"`-- remove one of the two",
				"",
				"   1 | x: &k 0x10",
				"   2 | 16: cafe.jacobcolvin.com/v1",
				"     | ^^ a decode reads *k in place of this 16",
				"   3 | *k : other",
				"     | ^^",
				"   4 | kind: Cafe",
				"   5 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version under a key that a decode reads as the version field": {
			// A path names a key by its text, so $.16 does not select
			// 0x10, but a decode reads 0x10 as 16.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"0x10: cafe.jacobcolvin.com/v1", "kind: Cafe", "seats: 9",
			)},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:1: $.16: 16 must not come from the key 0x10",
				"`-- write the key as 16",
				"",
				"   1 | 0x10: cafe.jacobcolvin.com/v1",
				"     | ^^^^",
				"   2 | kind: Cafe",
				"   3 | seats: 9",
			),
			matches: []error{manifest.ErrFieldAlias},
		},
		"version after an earlier key that a decode reads as the version field": {
			// The decode reads the last of the two entries. It refuses the
			// two keys unless the source allows duplicate keys.
			opts: sixteenOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"0x10: other", "16: cafe.jacobcolvin.com/v1", "kind: Cafe", "seats: 9",
			)},
			in:   []input.Option{input.WithSourceOptions(niceyaml.WithAllowDuplicateKeys(true))},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"versioned document": {
			opts: opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"seats: 1",
			)},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"versioned document with a merge key that reads a reference document": {
			opts: append(opts(), manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn))),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"<<: *b",
			)},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {apiVersion: other/v1, seats: 5}\n"),
				)),
			},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"versioned document with a merge key of a reference document without the type fields": {
			opts: opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"<<: *b",
			)},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {seats: 5}\n"),
				)),
			},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"versioned document after a merge key that reads a reference document": {
			opts: opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"<<: *b",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
			)},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {seats: 5}\n"),
				)),
			},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		// The mapping of the reference document does not hold the type
		// fields, so the migration writes them beside the merge key.
		"plain document with a merge key that reads a reference document": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": "<<: *b\n"},
			in:    baseReference,
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"plain document with an entry before a merge key that reads the same key in a reference document": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("seats: 1", "<<: *b")},
			in:    baseReference,
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"plain document with an entry after a merge key that reads a reference document": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("<<: *b", "seats: 1")},
			in:    baseReference,
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"plain flow document with a trailing comma after a merge key that reads a reference document": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": "{seats: 1, <<: *b,}\n"},
			in:    baseReference,
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"plain document whose merge key reads a reference document, with a nested kind field": {
			opts:  nested,
			files: map[string]string{"cafe.yaml": "<<: *b\n"},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {spec: {seats: 5}}\n"),
				)),
			},
			want: []string{`Cafe "" unversioned up-to-date=false`},
		},
		// The mapping of the reference document holds metadata, so the
		// lookup of the kind field passes through the merge key, and the
		// migration fails.
		"plain document whose merge key brings in the mapping of a nested kind field": {
			opts:  nested,
			files: map[string]string{"cafe.yaml": "<<: *b\n"},
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {metadata: {name: yamull}}\n"),
				)),
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:5: $: cafe.jacobcolvin.com/v1 sets $.metadata.kind, "+
					"which goes through <<: *b at 1:1, a merge key that reads a reference document, so that document decides which names $ reads",
				"|-- the document has no apiVersion and no kind, so cafe reads it as an unversioned Cafe",
				"|-- move the file out of config if it is not a Cafe",
				"`-- cafe.jacobcolvin.com/v1 sets $.metadata.kind",
				"",
				"   1 | <<: *b",
				"     |     ^^",
			),
			matches: []error{manifest.ErrFieldAlias, paths.ErrReferenceAlias},
		},
		"claimed document with a version": {
			opts: opts(manifest.Claim(matcher.Exists(paths.Doc().Child("seats")))),
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "seats: 1"),
			},
			want: []string{`Cafe "" cafe.jacobcolvin.com/v1 up-to-date=true`},
		},
		"error of a claimed document with a version": {
			// The document declares its version, so the detail names the
			// kind field alone.
			opts: opts(manifest.Claim(matcher.Exists(paths.Doc().Child("seats")))),
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "seats: many"),
			},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:8: $.seats: expected integer, got string",
				"`-- the document has no kind, so cafe reads it as a Cafe",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | seats: many",
				"     |        ^^^^",
			),
		},
		"documents that several claims accept": {
			opts: withKinds(
				manifest.NewKind[CafeSpec]("Cafe",
					manifest.Claim(matcher.Exists(paths.Doc().Child("seats"))),
					manifest.Claim(matcher.Exists(paths.Doc().Child("currency"))),
					manifest.Unversioned(),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				),
				manifest.NewKind[HoursSpec](
					"Hours",
					manifest.Unversioned(),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				),
			),
			files: map[string]string{
				"a.yaml": "seats: 40\n",
				"b.yaml": "currency: SEK\n",
				"c.yaml": `open: "07:00"` + "\n",
			},
			want: []string{
				`Cafe "" unversioned up-to-date=false`,
				`Cafe "" unversioned up-to-date=false`,
				`Hours "" unversioned up-to-date=false`,
			},
		},
		"kind without a version": {
			opts:  opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Cafe", "seats: 40")},
			want:  []string{`Cafe "" unversioned up-to-date=false`},
		},
		"error of a kind without a version": {
			// The document might have lost its version field by mistake,
			// so its first error says how the load read it.
			opts:  opts(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Cafe", "seats: many", "chairs: 4")},
			err: stringtest.JoinLF(
				"config: 2 errors",
				"|-- config/cafe.yaml:2:8: $.seats: expected integer, got string",
				"|   `-- the document has no apiVersion, so cafe reads it as an unversioned Cafe",
				"`-- config/cafe.yaml:3:1: $.chairs~: unknown field \"chairs\"",
				"",
				"config/cafe.yaml",
				"   1 | kind: Cafe",
				"   2 | seats: many",
				"     |        ^^^^ expected integer, got string",
				"   3 | chairs: 4",
				"     | ^^^^^^ unknown field \"chairs\"",
			),
		},
		"kind without a version that its kind needs": {
			opts: withKinds(
				manifest.NewKind[CafeSpec]("Cafe", manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
				manifest.NewKind[HoursSpec]("Hours", manifest.Version("cafe.jacobcolvin.com/v1")),
			),
			files: map[string]string{"hours.yaml": stringtest.LinesLF("kind: Hours", `open: "07:00"`)},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:1: missing apiVersion",
				"",
				"   1 | kind: Hours",
				"     | ^^^^",
				"   2 | open: \"07:00\"",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"old kind name without a version": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe",
					manifest.Unversioned(),
					manifest.Version("cafe.jacobcolvin.com/v1beta1", manifest.KindName("Bistro")),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Bistro", "seats: 40")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:7: $.kind: the unversioned layout of Cafe has no kind \"Bistro\"",
				"|-- the unversioned layout of Cafe calls it \"Cafe\"",
				"`-- set kind to \"Cafe\", or set apiVersion to cafe.jacobcolvin.com/v1beta1, which calls it \"Bistro\"",
				"",
				"   1 | kind: Bistro",
				"     |       ^^^^^^",
				"   2 | seats: 40",
			),
			matches: []error{manifest.ErrKindMismatch},
		},
		"old kind name without a version that its kind needs": {
			// The kind does not list the unversioned layout, so the
			// document does not declare a layout with another kind name.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe",
					manifest.Version("cafe.jacobcolvin.com/v1beta1", manifest.KindName("Bistro")),
					manifest.Version("cafe.jacobcolvin.com/v1"),
				)),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Bistro", "seats: 40")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:1: missing apiVersion",
				"",
				"   1 | kind: Bistro",
				"     | ^^^^",
				"   2 | seats: 40",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"several unversioned kinds without a claim": {
			opts: twoPlain(),
			files: map[string]string{
				"cafe.yaml":  stringtest.LinesLF("kind: Cafe", "seats: 40"),
				"hours.yaml": stringtest.LinesLF("kind: Hours", `open: "07:00"`),
			},
			want: []string{`Cafe "" unversioned up-to-date=false`, `Hours "" unversioned up-to-date=false`},
		},
		"plain document that several unversioned kinds can take": {
			opts: twoPlain(),
			files: map[string]string{
				"cafe.yaml":  stringtest.LinesLF("kind: Cafe", "seats: 40"),
				"notes.yaml": "seats: 12\n",
			},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing kind",
				"|-- set kind to Cafe or Hours",
				"`-- move the file out of config if it is not one of them",
				"",
				"   1 | seats: 12",
				"     | ^^^^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"plain document beside a removed unversioned layout": {
			// The load cannot pick between Cafe and the removed layout of
			// Hours. The hint leaves Hours out, because a document that
			// names Hours without a version fails as a removed version.
			opts: []manifest.RegistryOption{
				manifest.WithRemoved("", "Hours"),
				manifest.WithKinds(
					manifest.NewKind[CafeSpec](
						"Cafe",
						manifest.Unversioned(),
						manifest.Version("cafe.jacobcolvin.com/v1"),
					),
					manifest.NewKind[HoursSpec]("Hours", manifest.Version("cafe.jacobcolvin.com/v1")),
				),
			},
			files: map[string]string{"notes.yaml": "seats: 12\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing kind",
				"|-- set kind to Cafe",
				"`-- move the file out of config if it is not a Cafe",
				"",
				"   1 | seats: 12",
				"     | ^^^^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"plain document beside a removed unversioned layout that its kind lists": {
			opts: []manifest.RegistryOption{
				manifest.WithRemoved("", "Hours"),
				manifest.WithKinds(
					manifest.NewKind[CafeSpec](
						"Cafe",
						manifest.Unversioned(),
						manifest.Version("cafe.jacobcolvin.com/v1"),
					),
					manifest.NewKind[HoursSpec](
						"Hours",
						manifest.Unversioned(),
						manifest.Version("cafe.jacobcolvin.com/v1"),
					),
				),
			},
			files: map[string]string{"notes.yaml": "seats: 12\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing kind",
				"|-- set kind to Cafe",
				"`-- move the file out of config if it is not a Cafe",
				"",
				"   1 | seats: 12",
				"     | ^^^^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"plain document beside removed unversioned layouts alone": {
			// No kind reads a document without a version field, so the
			// hint asks for both type fields.
			opts: []manifest.RegistryOption{
				manifest.WithRemoved("", "Cafe"),
				manifest.WithRemoved("", "Hours"),
				manifest.WithKinds(
					manifest.NewKind[CafeSpec]("Cafe", manifest.Version("cafe.jacobcolvin.com/v1")),
					manifest.NewKind[HoursSpec]("Hours", manifest.Version("cafe.jacobcolvin.com/v1")),
				),
			},
			files: map[string]string{"notes.yaml": "seats: 12\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing apiVersion and kind",
				"`-- add apiVersion and kind, or move the file out of config",
				"",
				"   1 | seats: 12",
				"     | ^^^^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"plain document in a registry without kinds": {
			opts:  []manifest.RegistryOption{manifest.WithAppName("cafe")},
			files: map[string]string{"notes.yaml": "seats: 12\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing apiVersion and kind",
				"`-- add apiVersion and kind, or move the file out of config",
				"",
				"   1 | seats: 12",
				"     | ^^^^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"kind of a removed unversioned layout": {
			opts: []manifest.RegistryOption{
				manifest.WithRemoved("", "Cafe", "cafe 7.0 reads only files with apiVersion and kind"),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe", manifest.Version("cafe.jacobcolvin.com/v1"))),
			},
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("seats: 40", "kind: Cafe")},
			err: stringtest.JoinLF(
				"config/cafe.yaml:2:7: $.kind: removed unversioned layout of Cafe",
				"`-- cafe 7.0 reads only files with apiVersion and kind",
				"",
				"   1 | seats: 40",
				"   2 | kind: Cafe",
				"     |       ^^^^",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"kind of a removed unversioned layout that the registry does not hold": {
			// The removal is of the layout that the document declares, so
			// the document does not fail as an unknown kind.
			opts:  append(opts(), manifest.WithRemoved("", "Bistro", "cafe 7.0 removed Bistro, write a Cafe")),
			files: map[string]string{"bistro.yaml": stringtest.LinesLF("kind: Bistro", "seats: 40")},
			err: stringtest.JoinLF(
				"config/bistro.yaml:1:7: $.kind: removed unversioned layout of Bistro",
				"`-- cafe 7.0 removed Bistro, write a Cafe",
				"",
				"   1 | kind: Bistro",
				"     |       ^^^^^^",
				"   2 | seats: 40",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"version of a kind that the registry does not hold, beside its removed unversioned layout": {
			// The removal does not name the version that the document
			// declares.
			opts: append(opts(), manifest.WithRemoved("", "Bistro", "cafe 7.0 removed Bistro, write a Cafe")),
			files: map[string]string{"bistro.yaml": stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1", "kind: Bistro", "seats: 40",
			)},
			err: stringtest.JoinLF(
				`config/bistro.yaml:2:7: $.kind: unknown kind "Bistro"`,
				"|-- cafe reads Cafe",
				"`-- a newer release of cafe might read this kind",
				"",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1",
				"   2 | kind: Bistro",
				"     |       ^^^^^^",
				"   3 | seats: 40",
			),
			matches: []error{manifest.ErrUnknownKind},
		},
		"removed unversioned layout": {
			opts: []manifest.RegistryOption{
				manifest.WithRemoved("", "Cafe", "cafe 7.0 reads only files with apiVersion and kind"),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe", manifest.Version("cafe.jacobcolvin.com/v1"))),
			},
			files: map[string]string{"cafe.yaml": "seats: 40\n"},
			err: stringtest.JoinLF(
				"config/cafe.yaml:1:1: removed unversioned layout of Cafe",
				"`-- cafe 7.0 reads only files with apiVersion and kind",
				"",
				"   1 | seats: 40",
				"     | ^^^^^",
			),
		},
		"version only": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Config",
					manifest.Version("1"), manifest.Version("2"))),
			},
			files: map[string]string{"a.yaml": stringtest.LinesLF("version: 2", "seats: 3"), "b.yaml": "version: 3\n"},
			err: stringtest.JoinLF(
				`config/b.yaml:1:10: $.version: unknown version "3" for Config`,
				"|-- cafe reads version 1 and version 2",
				"`-- a newer release of cafe might read this version",
				"",
				"   1 | version: 3",
				"     |          ^",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.run(t)
		})
	}
}

// stageSource, stageTransform, and stageSink are the Go types of a format
// that names each kind in a type field and does not version its kinds.
// They do not declare the type field.
type stageSource struct {
	ID    string `json:"id"`
	Topic string `json:"topic,omitzero"`
}

type stageTransform struct {
	ID   string `json:"id"`
	Expr string `json:"expr,omitzero"`
}

type stageSink struct {
	ID  string `json:"id"`
	URL string `json:"url,omitzero"`
}

func TestRegistry_Load_KindOnly(t *testing.T) {
	t.Parallel()

	typ := paths.Doc().Child("type")
	id := manifest.NameField(paths.Doc().Child("id"))
	// A closed schema that leaves the type field out.
	sinkSchema := schema.Embedded([]byte(
		`{"additionalProperties": false, "properties": {"id": {"type": "string"}, "url": {"type": "string"}}}`,
	))

	// The options of a registry whose kinds list the unversioned layout
	// alone. The sink takes sink as its options.
	opts := func(sink ...manifest.KindOption) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("pipectl"),
			manifest.WithKindField(typ),
			manifest.WithKinds(
				manifest.NewKind[stageSource]("source", id, manifest.Unversioned()),
				manifest.NewKind[stageTransform]("transform", id, manifest.Unversioned()),
				manifest.NewKind[stageSink]("sink",
					slices.Concat([]manifest.KindOption{id}, sink, []manifest.KindOption{
						manifest.Unversioned(manifest.Schema(sinkSchema)),
					})...),
			),
		}
	}

	// The options of a registry that holds the sink alone.
	sinkOnly := []manifest.RegistryOption{
		manifest.WithAppName("pipectl"),
		manifest.WithKindField(typ),
		manifest.WithKinds(manifest.NewKind[stageSink]("sink", manifest.Unversioned(manifest.Schema(sinkSchema)))),
	}

	// A schema that reads the type field only inside a branch, and the
	// options of a registry whose sink takes it with the options layout.
	branchSchema := manifest.Schema(schema.Embedded([]byte(`{
  "properties": {"id": {"type": "string"}},
  "if": {"properties": {"type": {"const": "sink"}}, "required": ["type"]},
  "then": {"required": ["url"]}
}`)))
	branch := func(layout ...manifest.VersionOption) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("pipectl"),
			manifest.WithKindField(typ),
			manifest.WithKinds(manifest.NewKind[stageSink]("sink", id,
				manifest.Unversioned(append([]manifest.VersionOption{branchSchema}, layout...)...))),
		}
	}

	source := stringtest.LinesLF("type: source", "id: in", "topic: events")

	// The options of a registry whose sink gained a version, beside a
	// source that lists the unversioned layout alone.
	grown := []manifest.RegistryOption{
		manifest.WithAppName("pipectl"),
		manifest.WithKindField(typ),
		manifest.WithVersionField(paths.Doc().Child("v")),
		manifest.WithKinds(
			manifest.NewKind[stageSource]("source", id, manifest.Unversioned()),
			manifest.NewKind[stageSink]("sink", id,
				manifest.Unversioned(),
				manifest.Version("2", manifest.Migrate(paths.Doc().Child("endpoint"),
					func(_ context.Context, n *edit.Node) error { return n.SetKey("url") })),
			),
		),
	}

	tcs := map[string]loadCase{
		"schema that reads the kind field inside a branch": {
			// The load cannot tell whether the check sees the type field
			// that the document writes.
			opts:  branch(),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("type: sink", "id: out")},
			err: stringtest.JoinLF(
				"config/pipe.yaml: pipectl cannot tell whether its schema of the unversioned layout of sink reads $.type",
				"|-- a branch or a $ref to another document might read it",
				"`-- declare $.type under properties outside every branch and every such $ref, "+
					"or pass manifest.SchemaTypeFields",
			),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"schema that reads the kind field inside a branch and a document without one": {
			// The check sees the same lines whether or not the schema
			// reads the type field.
			opts:  branch(),
			files: map[string]string{"sink.yaml": "id: out\n"},
			want:  []string{`sink "out" unversioned up-to-date=true`},
		},
		"branch that sees the kind field": {
			opts: branch(manifest.SchemaTypeFields(true)),
			files: map[string]string{
				"pipe.yaml": stringtest.LinesLF("type: sink", "id: out", "url: https://jacobcolvin.com"),
			},
			want: []string{`sink "out" unversioned up-to-date=true`},
		},
		"branch that sees the kind field and fails": {
			opts:  branch(manifest.SchemaTypeFields(true)),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("type: sink", "id: out")},
			err: stringtest.JoinLF(
				`config/pipe.yaml:1:1: $.url: missing required property "url"`,
				"",
				"   1 | type: sink",
				"     | ^^^^",
				"   2 | id: out",
			),
			notMatches: []error{manifest.ErrSchemaTypeField},
		},
		"branch that hides the kind field": {
			// The condition does not hold without the type field.
			opts:  branch(manifest.SchemaTypeFields(false)),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("type: sink", "id: out")},
			want:  []string{`sink "out" unversioned up-to-date=true`},
		},
		"documents of each kind": {
			opts: opts(),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF(
				"type: source", "id: in", "topic: events",
				"---",
				"type: transform", "id: t", "expr: a+b",
				"---",
				"type: sink", "id: out", "url: https://jacobcolvin.com",
			)},
			want: []string{
				`source "in" unversioned up-to-date=true`,
				`transform "t" unversioned up-to-date=true`,
				`sink "out" unversioned up-to-date=true`,
			},
		},
		"schema that requires the kind field": {
			opts: []manifest.RegistryOption{
				manifest.WithKindField(typ),
				manifest.WithKinds(manifest.NewKind[stageSink]("sink", manifest.Unversioned(manifest.Schema(
					schema.Embedded([]byte(`{"required": ["type"], "properties": {"type": {"const": "sink"}}}`)),
				)))),
			},
			files: map[string]string{
				"a.yaml": stringtest.LinesLF("type: sink", "id: out"),
				"b.yaml": "id: plain\n",
			},
			err: stringtest.JoinLF(
				`config/b.yaml:1:1: $.type: missing required property "type"`,
				"|-- the document has no type, so this program reads it as a sink",
				"`-- move the file out of config if it is not a sink",
				"",
				"   1 | id: plain",
				"     | ^^",
			),
		},
		"schema error": {
			// The registry does not list a version, so the error does not
			// say that the document lacks one.
			opts: opts(),
			files: map[string]string{
				"pipe.yaml": stringtest.LinesLF("type: sink", "id: out", "url: 8080"),
			},
			err: stringtest.JoinLF(
				`config/pipe.yaml:3:6: $.url: expected "string", got "integer"`,
				"",
				"   1 | type: sink",
				"   2 | id: out",
				"   3 | url: 8080",
				"     |      ^^^^",
			),
		},
		"misspelled kind": {
			opts:  opts(),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("type: sinkk", "id: out")},
			err: stringtest.JoinLF(
				`config/pipe.yaml:1:7: $.type: unknown kind "sinkk"`,
				"`-- did you mean \"sink\"?",
				"",
				"   1 | type: sinkk",
				"     |       ^^^^^",
				"   2 | id: out",
			),
			matches: []error{manifest.ErrUnknownKind},
		},
		"document without a kind": {
			opts:  opts(),
			files: map[string]string{"in.yaml": source, "notes.yaml": "id: nokind\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing type",
				"|-- set type to source, transform, or sink",
				"`-- move the file out of config if it is not one of them",
				"",
				"   1 | id: nokind",
				"     | ^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"document without a kind beside a document with one": {
			opts: opts(),
			files: map[string]string{
				"pipe.yaml": stringtest.LinesLF("type: source", "id: in", "---", "id: nokind"),
			},
			err: stringtest.JoinLF(
				"config/pipe.yaml:4:1: missing type",
				"`-- set type to source, transform, or sink",
				"",
				"   2 | id: in",
				"   3 | ---",
				"   4 | id: nokind",
				"     | ^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"document without a kind in a registry of one kind": {
			opts:  sinkOnly,
			files: map[string]string{"sink.yaml": stringtest.LinesLF("id: out", "url: 8080")},
			err: stringtest.JoinLF(
				`config/sink.yaml:2:6: $.url: expected "string", got "integer"`,
				"|-- the document has no type, so pipectl reads it as a sink",
				"`-- move the file out of config if it is not a sink",
				"",
				"   1 | id: out",
				"   2 | url: 8080",
				"     |      ^^^^",
			),
		},
		"document without a kind that no kind takes": {
			opts: []manifest.RegistryOption{
				manifest.WithKindField(typ),
				manifest.WithKinds(manifest.NewKind[stageSink]("sink",
					manifest.Claim(matcher.Exists(paths.Doc().Child("url"))), manifest.Unversioned())),
			},
			files: map[string]string{"notes.yaml": "id: nokind\n"},
			err: stringtest.JoinLF(
				"config/notes.yaml:1:1: missing type",
				"`-- add type, or move the file out of config",
				"",
				"   1 | id: nokind",
				"     | ^^",
			),
			matches: []error{manifest.ErrMissingTypeField},
		},
		"version field that the kind does not read": {
			opts: opts(),
			files: map[string]string{
				"pipe.yaml": stringtest.LinesLF("apiVersion: v1", "type: sink", "id: out"),
			},
			err: stringtest.JoinLF(
				`config/pipe.yaml:1:13: $.apiVersion: unknown version "v1" for sink`,
				"|-- pipectl reads sink without apiVersion",
				"`-- a newer release of pipectl might read this version",
				"",
				"   1 | apiVersion: v1",
				"     |             ^^",
				"   2 | type: sink",
				"   3 | id: out",
			),
			matches: []error{manifest.ErrUnknownVersion},
		},
		"kind that gains a version": {
			// The files that leave the version out keep loading, and reach
			// the layout of the version through its edit.
			opts: grown,
			files: map[string]string{"pipe.yaml": stringtest.LinesLF(
				"type: source", "id: in",
				"---",
				"type: sink", "id: old", "endpoint: https://jacobcolvin.com",
				"---",
				"v: 2", "type: sink", "id: new", "url: https://jacobcolvin.com",
			)},
			want: []string{
				`source "in" unversioned up-to-date=true`,
				`sink "old" unversioned up-to-date=false`,
				`sink "new" 2 up-to-date=true`,
			},
		},
		"errors beside a kind that gains a version": {
			// The sink might have lost its version field by mistake. The
			// source does not have a version to lose.
			opts: grown,
			files: map[string]string{"pipe.yaml": stringtest.LinesLF(
				"type: source", "id: in", "port: 1",
				"---",
				"type: sink", "id: old", "port: 2",
			)},
			err: stringtest.JoinLF(
				"config: 2 errors",
				`|-- config/pipe.yaml:3:1: $.port~: unknown field "port"`,
				"`-- config/pipe.yaml:7:1: $.port~: unknown field \"port\"",
				"    `-- the document has no v, so pipectl reads it as an unversioned sink",
				"",
				"config/pipe.yaml",
				"   1 | type: source",
				"   2 | id: in",
				"   3 | port: 1",
				`     | ^^^^ unknown field "port"`,
				"   4 | ---",
				"   5 | type: sink",
				"   6 | id: old",
				"   7 | port: 2",
				`     | ^^^^ unknown field "port"`,
			),
		},
		"kind that the format removed": {
			// The format does not have versions, so the error names the
			// kind alone, at the field that names it.
			opts:  append(opts(), manifest.WithRemoved("", "legacy", "pipectl 2 removed legacy, write a source")),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("id: old", "type: legacy")},
			err: stringtest.JoinLF(
				`config/pipe.yaml:2:7: $.type: removed kind "legacy"`,
				"`-- pipectl 2 removed legacy, write a source",
				"",
				"   1 | id: old",
				"   2 | type: legacy",
				"     |       ^^^^^^",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"kind that the format removed, beside a kind that gains a version": {
			// The messages of this registry name the version field, so the
			// error names the layout that the document declares.
			opts: append(slices.Clone(grown),
				manifest.WithRemoved("", "legacy", "pipectl 2 removed legacy, write a source")),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF("id: old", "type: legacy")},
			err: stringtest.JoinLF(
				"config/pipe.yaml:2:7: $.type: removed unversioned layout of legacy",
				"`-- pipectl 2 removed legacy, write a source",
				"",
				"   1 | id: old",
				"   2 | type: legacy",
				"     |       ^^^^^^",
			),
			matches: []error{manifest.ErrRemovedVersion},
		},
		"missing required kind that a load picks without the kind field": {
			// The registry does not list a version, so the hint names the
			// kind field alone.
			opts: []manifest.RegistryOption{
				manifest.WithKindField(typ),
				manifest.WithKinds(
					manifest.NewKind[stageSource]("source", manifest.Required(), manifest.Unversioned()),
					manifest.NewKind[stageSink]("sink",
						manifest.Claim(matcher.Exists(paths.Doc().Child("url"))), manifest.Unversioned()),
				),
			},
			files: map[string]string{"sink.yaml": stringtest.LinesLF("id: out", "url: https://jacobcolvin.com")},
			err: stringtest.JoinLF(
				"config: missing source",
				"`-- add a document with type: source",
			),
		},
		"missing required kind": {
			opts:  opts(manifest.Required()),
			files: map[string]string{"in.yaml": source},
			err: stringtest.JoinLF(
				"config: missing sink",
				"`-- add a document with type: sink",
			),
		},
		"second manifest of a singleton kind": {
			opts: opts(manifest.Singleton()),
			files: map[string]string{"pipe.yaml": stringtest.LinesLF(
				"type: sink", "id: a", "---", "type: sink", "id: b",
			)},
			err: stringtest.JoinLF(
				"config/pipe.yaml:4:7: $.type: more than one sink",
				"`-- 1:7: $.type: first defined here",
				"",
				"   1 | type: sink",
				"     |       ^^^^ first defined here",
				"   2 | id: a",
				"   3 | ---",
				"   4 | type: sink",
				"     |       ^^^^",
				"   5 | id: b",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.run(t)
		})
	}
}

func TestRegistry_Load_Written(t *testing.T) {
	t.Parallel()

	// The options of a registry whose Required Cafe lists versions, beside
	// a Tip whose file stands in for the rest of a set that lacks the
	// Cafe.
	opts := func(versions ...manifest.KindOption) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("cafe"),
			manifest.WithKinds(
				manifest.NewKind[CafeSpec]("Cafe", append([]manifest.KindOption{manifest.Required()}, versions...)...),
				manifest.NewKind[Tip]("Tip", manifest.Version("cafe.jacobcolvin.com/v1")),
			),
		}
	}

	tip := map[string]string{"tip.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "kind: Tip")}
	beta := map[string]string{"cafe.yaml": stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1beta1",
		"kind: Cafe",
		"seats: 40",
	)}

	tcs := map[string]loadCase{
		"hint without written": {
			opts:  opts(manifest.Version("cafe.jacobcolvin.com/v1beta1"), manifest.Version("cafe.jacobcolvin.com/v1")),
			files: tip,
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			),
		},
		"hint with written on an older version": {
			opts: opts(
				manifest.Version("cafe.jacobcolvin.com/v1beta1", manifest.Written()),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			),
			files: tip,
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a document with apiVersion: cafe.jacobcolvin.com/v1beta1 and kind: Cafe",
			),
		},
		"hint of an unversioned kind without written": {
			opts:  opts(manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
			files: tip,
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			),
		},
		"hint of an unversioned kind with written on the layout": {
			opts:  opts(manifest.Unversioned(manifest.Written()), manifest.Version("cafe.jacobcolvin.com/v1")),
			files: tip,
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a Cafe document without apiVersion and kind",
			),
		},
		"hint of an unversioned kind beside another one": {
			// A document without type fields does not pick between the
			// kinds, so the hint names the kind field.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(
					manifest.NewKind[CafeSpec]("Cafe", manifest.Required(),
						manifest.Unversioned(manifest.Written()), manifest.Version("cafe.jacobcolvin.com/v1")),
					manifest.NewKind[HoursSpec]("Hours",
						manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
				),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("kind: Hours", `open: "07:00"`)},
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a document with kind: Cafe and without apiVersion",
			),
		},
		"hint of a claimed unversioned kind beside another one": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(
					manifest.NewKind[CafeSpec]("Cafe", manifest.Required(),
						manifest.Claim(matcher.Exists(paths.Doc().Child("seats"))),
						manifest.Unversioned(manifest.Written()), manifest.Version("cafe.jacobcolvin.com/v1")),
					manifest.NewKind[HoursSpec]("Hours",
						manifest.Unversioned(), manifest.Version("cafe.jacobcolvin.com/v1")),
				),
			},
			files: map[string]string{"hours.yaml": `open: "07:00"` + "\n"},
			err: stringtest.JoinLF(
				"config: missing Cafe",
				"`-- add a Cafe document without apiVersion and kind",
			),
		},
		"hint of an unversioned kind under a version field alone": {
			// The registry names the version field, so the hint does too.
			opts: []manifest.RegistryOption{
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[CafeSpec]("Config", manifest.Required(), manifest.Unversioned())),
			},
			files: map[string]string{"empty.yaml": ""},
			err: stringtest.JoinLF(
				"config: missing Config",
				"`-- add a Config document without version",
			),
		},
		"older document without written": {
			opts:  opts(manifest.Version("cafe.jacobcolvin.com/v1beta1"), manifest.Version("cafe.jacobcolvin.com/v1")),
			files: beta,
			want:  []string{`Cafe "" cafe.jacobcolvin.com/v1beta1 up-to-date=false`},
		},
		"older document with written on its version": {
			opts: opts(
				manifest.Version("cafe.jacobcolvin.com/v1beta1", manifest.Written()),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			),
			files: beta,
			want:  []string{`Cafe "" cafe.jacobcolvin.com/v1beta1 up-to-date=true`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.run(t)
		})
	}
}

func TestRegistry_Load_SchemaLoad(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe",
		manifest.Version("v1", manifest.Schema(schema.Embedded([]byte(`{"type": 5}`)))),
	)))

	src := niceyaml.NewSourceFromString(
		stringtest.LinesLF("apiVersion: v1", "kind: Cafe"),
		niceyaml.WithName("cafe.yaml"),
	)

	_, err := reg.Load(t.Context(), input.Sources(src))
	require.ErrorIs(t, err, schema.ErrCompile)
	assert.False(t, niceyaml.IsInvalid(err))
	assert.Equal(t, "cafe.yaml: this program cannot load its schema of Cafe v1", firstLine(err.Error()))
}

func TestRegistry_Load_SchemaLoad_Detach(t *testing.T) {
	t.Parallel()

	errBadSchema := errors.New("bad schema")

	// The loader fails with an error bound in the YAML file of the schema.
	// The problem of the load keeps that error as a mark and as a detail.
	// Nothing else holds the Source of the schema.
	load := func(t *testing.T) (weak.Pointer[niceyaml.Source], error) {
		t.Helper()

		var held weak.Pointer[niceyaml.Source]

		ref := schema.Loadable("cafe.schema", func(_ context.Context) ([]byte, error) {
			src := niceyaml.NewSourceFromString("type: 5\n", niceyaml.WithName("cafe.schema.yaml"))
			held = weak.Make(src)

			return nil, fmt.Errorf("%w: %w", errBadSchema,
				yamltest.Document(t, src).Bind(yamltest.ErrorAt("type must be text", "type")))
		})

		reg := manifest.MustNewRegistry(manifest.WithKinds(manifest.NewKind[CafeSpec]("Cafe",
			manifest.Version("v1", manifest.Schema(ref)),
		)))

		src := niceyaml.NewSourceFromString(
			stringtest.LinesLF("apiVersion: v1", "kind: Cafe"),
			niceyaml.WithName("cafe.yaml"),
		)

		_, err := reg.Load(t.Context(), input.Sources(src))
		require.ErrorIs(t, err, errBadSchema)
		require.NotNil(t, held.Value())

		detached := niceyaml.Detach(err)
		assert.Equal(t, niceyaml.FormatError(err), niceyaml.FormatError(detached))

		return held, detached //nolint:wrapcheck // The test reads the error that Detach returns.
	}

	held, detached := load(t)

	require.ErrorIs(t, detached, errBadSchema)
	assert.Contains(t, niceyaml.FormatError(detached), "type must be text")

	assert.Eventually(t, func() bool {
		runtime.GC()

		return held.Value() == nil
	}, 5*time.Second, 10*time.Millisecond)

	runtime.KeepAlive(detached)
}

func TestRegistry_Load_Checks(t *testing.T) {
	t.Parallel()

	errPricey := errors.New("pricey")

	tcs := map[string]struct {
		check func(ctx context.Context, set *manifest.Set) error
		err   string
		warns string
	}{
		"error bound through an object": {
			check: func(_ context.Context, set *manifest.Set) error {
				var errs []error

				for item := range set.All[MenuItem]() {
					if item.Value.Spec.Price > 50 {
						errs = append(errs, item.Bind(niceyaml.NewError("price is more than 50 kr",
							niceyaml.AtPath(paths.Doc().Child("spec", "price")))))
					}
				}

				return errors.Join(errs...)
			},
			err: stringtest.JoinLF(
				"config/menu.yaml:15:10: $.spec.price: price is more than 50 kr",
				"",
				"  13 |   name: semla",
				"  14 | spec:",
				"  15 |   price: 65",
				"     |          ^^",
				"  16 |   tags: [seasonal]",
				"  17 |   legacyPricing: true",
			),
		},
		"error bound in no document": {
			check: func(context.Context, *manifest.Set) error { return errPricey },
			err:   "config: pricey",
		},
		"error without a location": {
			check: func(_ context.Context, set *manifest.Set) error {
				item, ok := set.Get[MenuItem]("kanelbulle")
				require.True(t, ok)

				return item.Bind(errors.New("no Hours serve kanelbulle"))
			},
			err: "config/menu.yaml:1: document 1: no Hours serve kanelbulle",
		},
		"warning": {
			check: func(_ context.Context, set *manifest.Set) error {
				cafe, ok := set.Get[Cafe]("yamull")
				require.True(t, ok)

				return cafe.Bind(niceyaml.NewWarning("small cafe",
					niceyaml.AtPath(paths.Doc().Child("spec", "seats"))))
			},
			warns: stringtest.JoinLF(
				"config/cafe.yaml:6:10: warning: $.spec.seats: small cafe",
				"",
				"   4 |   name: yamull",
				"   5 | spec:",
				"   6 |   seats: 40",
				"     |          ^^",
			),
		},
		"panic": {
			check: func(context.Context, *manifest.Set) error { panic("boom") },
			err:   "config: check panicked: boom",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := newCafeRegistry(t, manifest.WithCheck(tc.check))

			set, err := reg.Load(t.Context(),
				configFS(map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc}))
			if tc.err != "" {
				require.Error(t, err)
				assert.Equal(t, tc.err, niceyaml.FormatError(err))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.warns, niceyaml.FormatError(set.Warnings()))
		})
	}

	t.Run("warning after an empty document names its manifest", func(t *testing.T) {
		t.Parallel()

		reg := newCafeRegistry(t, manifest.WithCheck(func(_ context.Context, set *manifest.Set) error {
			cafe, ok := set.Get[Cafe]("yamull")
			require.True(t, ok)

			return cafe.Bind(niceyaml.NewWarning("small cafe", niceyaml.AtPath(paths.Doc().Child("spec", "seats"))))
		}))

		set, err := reg.Load(t.Context(), configFS(map[string]string{"cafe.yaml": "---\n---\n" + cafeDoc}))
		require.NoError(t, err)

		w, ok := errors.AsType[*manifest.Problem](set.Warnings())
		require.True(t, ok)
		assert.Equal(t, "Cafe cafe.jacobcolvin.com/v1", w.Kind+" "+w.Version)
	})
}

func TestRegistry_Load_Panics(t *testing.T) {
	t.Parallel()

	errBoom := errors.New("boom")

	boom := matcher.Func(func(context.Context, *niceyaml.Node) (bool, error) { panic(errBoom) })

	tcs := map[string]struct {
		opts []manifest.RegistryOption
		file string
		err  string
	}{
		"matcher of WithIgnore": {
			// The panic fails the one document, so the load misses its
			// Cafe as well.
			opts: cafeOptions(manifest.WithIgnore(boom)),
			file: cafeDoc,
			err: stringtest.JoinLF(
				"config: 2 errors",
				"|-- config/cafe.yaml: matcher panicked: boom",
				"`-- missing Cafe",
				"    `-- add a document with apiVersion: cafe.jacobcolvin.com/v1 and kind: Cafe",
			),
		},
		"matcher of Claim": {
			// The document does not have a kind field, so the load asks
			// the claims of each kind.
			opts: withKinds(manifest.NewKind[CafeSpec]("Cafe",
				manifest.Claim(boom),
				manifest.Unversioned(),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			)),
			file: "seats: 40\n",
			err:  "config/cafe.yaml: matcher panicked: boom",
		},
		"validator of a decode": {
			opts: cafeOptions(manifest.WithDecodeOptions(niceyaml.WithValidator(niceyaml.ValidatorFunc(
				func(context.Context, *niceyaml.Node) error { panic(errBoom) },
			)))),
			file: cafeDoc,
			err:  "config/cafe.yaml: validator panicked: boom",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg, err := manifest.NewRegistry(tc.opts...)
			require.NoError(t, err)

			require.NotPanics(t, func() {
				_, err = reg.Load(t.Context(), configFS(map[string]string{"cafe.yaml": tc.file}))
			})
			require.Error(t, err)
			assert.Equal(t, tc.err, niceyaml.FormatError(err))
			require.ErrorIs(t, err, errBoom)
			assert.False(t, niceyaml.IsInvalid(err))

			p, ok := errors.AsType[*niceyaml.PanicError](err)
			require.True(t, ok)
			assert.Equal(t, errBoom, p.Value)
		})
	}
}

// deprecationOptions returns the options of a registry whose schema of
// each version of MenuItem deprecates a field: cost at v1beta1, and
// legacyPricing at v1.
func deprecationOptions() []manifest.RegistryOption {
	older := `{"type": "object", "properties": {"spec": {"type": "object", "properties": {
  "cost": {"deprecated": true, "deprecationMessage": "write price"}}}}}`
	current := `{"type": "object", "properties": {"spec": {"type": "object", "properties": {
  "price": {"type": "integer", "minimum": 1},
  "legacyPricing": {"deprecated": true, "deprecationMessage": "legacyPricing has no effect. Remove it."}}}}}`

	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[MenuItem]("MenuItem", manifest.NameField(meta.Child("name")),
			manifest.Version("cafe.jacobcolvin.com/v1beta1",
				manifest.KindName("Dish"),
				manifest.Schema(schema.Embedded([]byte(older))),
			),
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Schema(schema.Embedded([]byte(current))),
				manifest.Migrate(spec.Child("cost"), rename("price")),
			),
		)),
	}
}

func TestRegistry_Load_Deprecations(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(deprecationOptions()...)

	set, err := reg.Load(t.Context(), configFS(map[string]string{"menu.yaml": deprecatedMenu}))
	require.NoError(t, err)

	// The schema of v1beta1 deprecates cost, but only the schema of the
	// current version warns.
	assert.Equal(t, stringtest.JoinLF(
		"config: 2 warnings",
		`|-- config/menu.yaml:7:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
		"|   `-- legacyPricing has no effect. Remove it.",
		"`-- config/menu.yaml:15:3: warning: $.spec.legacyPricing~: deprecated field \"legacyPricing\"",
		"",
		"config/menu.yaml",
		"   5 | spec:",
		"   6 |   cost: 45",
		"   7 |   legacyPricing: true",
		`     |   ^^^^^^^^^^^^^ warning: deprecated field "legacyPricing"`,
		"   8 | ---",
		"   9 | apiVersion: cafe.jacobcolvin.com/v1",
		"     | ...",
		"  13 | spec:",
		"  14 |   price: 65",
		"  15 |   legacyPricing: true",
		`     |   ^^^^^^^^^^^^^ warning: deprecated field "legacyPricing"`,
	),
		niceyaml.FormatError(set.Warnings()))

	var rows []string

	for problem := range niceyaml.Problems(set.Warnings()) {
		require.ErrorIs(t, problem.Err, manifest.ErrDeprecated)

		w, ok := errors.AsType[*manifest.Problem](problem.Err)
		require.True(t, ok)

		// The warning of a schema check also wraps its deprecation, which
		// names the schema.
		d, ok := errors.AsType[*schema.Deprecation](problem.Err)
		require.True(t, ok)
		require.Len(t, d.Schemas, 1)

		rows = append(rows, fmt.Sprintf("%s %s %s %s %s",
			w.File, w.Kind, w.Version, w.Path, d.Schemas[0].SchemaPath))
	}

	assert.Equal(t, []string{
		"config/menu.yaml MenuItem cafe.jacobcolvin.com/v1beta1 $.spec.legacyPricing~ /properties/spec/properties/legacyPricing",
		"config/menu.yaml MenuItem cafe.jacobcolvin.com/v1 $.spec.legacyPricing~ /properties/spec/properties/legacyPricing",
	}, rows)

	// A document that fails the schema reports its deprecations beside its
	// violations.
	_, err = reg.Load(t.Context(), configFS(map[string]string{"menu.yaml": stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: MenuItem",
		"metadata:",
		"  name: semla",
		"spec:",
		"  price: 0",
		"  legacyPricing: true",
	)}))
	require.Error(t, err)
	assert.Equal(t, stringtest.JoinLF(
		"config: 1 error, 1 warning",
		"config/menu.yaml:6:10: $.spec.price: 0 is less than 1",
		`config/menu.yaml:7:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
	), err.Error())
}

func TestRegistry_Load_DeprecationMarks(t *testing.T) {
	t.Parallel()

	// The schema of a current version that deprecates $.spec.legacy.
	legacy := schema.Embedded([]byte(`{"properties": {"spec": {"properties": {"legacy": {"deprecated": true}}}}}`))

	// The options of a registry of one kind, Hours, with versions.
	hours := func(versions ...manifest.KindOption) []manifest.RegistryOption {
		return withKinds(manifest.NewKind[map[string]any]("Hours", versions...))
	}

	// The options of a registry of one kind, Config, whose documents write
	// a version field alone. Version 1 and the whole kind are deprecated.
	versionOnly := []manifest.RegistryOption{
		manifest.WithVersionOnly(paths.Doc().Child("version")),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
			manifest.DeprecatedKind(),
			manifest.Version("1", manifest.Deprecated()),
			manifest.Version("2"),
		)),
	}

	// A filter that accepts the deprecated version 1 of Config and the
	// deprecated version x/v1alpha1 of Hours.
	accept := manifest.WithWarningFilter(func(w *manifest.Problem) bool {
		accepted := errors.Is(w, manifest.ErrDeprecatedVersion) &&
			(w.Kind == "Config" && w.Version == "1" || w.Kind == "Hours" && w.Version == "x/v1alpha1")

		return !accepted
	})

	// A filter that accepts each deprecation of the schema at
	// /properties/spec/properties/legacy.
	acceptSchema := manifest.WithWarningFilter(func(w *manifest.Problem) bool {
		d, ok := errors.AsType[*schema.Deprecation](w)
		if !ok {
			return true
		}

		return slices.ContainsFunc(d.Schemas, func(s schema.DeprecatedSchema) bool {
			return s.SchemaPath != "/properties/spec/properties/legacy"
		})
	})

	oldHours := stringtest.LinesLF("apiVersion: x/v1alpha1", "kind: Hours", "spec:", "  legacy: true")

	tcs := map[string]struct {
		opts []manifest.RegistryOption
		load []manifest.LoadOption
		file string
		// Want holds the path and the message of each warning, and the
		// sentinels among version, kind, and deprecated that it matches.
		// The path of each schema follows for a warning that wraps a
		// [*schema.Deprecation].
		want []string
	}{
		"deprecated version": {
			opts: hours(manifest.Version("x/v1alpha1", manifest.Deprecated()), manifest.Version("x/v1")),
			file: stringtest.LinesLF("apiVersion: x/v1alpha1", "kind: Hours"),
			want: []string{`$.apiVersion: deprecated version "x/v1alpha1": version, deprecated`},
		},
		"deprecated unversioned layout": {
			opts: hours(manifest.Unversioned(manifest.Deprecated()), manifest.Version("x/v1")),
			file: "spec: {}\n",
			want: []string{"-: deprecated unversioned layout of Hours: version, deprecated"},
		},
		"deprecated kind": {
			opts: hours(manifest.DeprecatedKind(), manifest.Version("x/v1")),
			file: stringtest.LinesLF("apiVersion: x/v1", "kind: Hours"),
			want: []string{`$.kind: deprecated kind "Hours": kind, deprecated`},
		},
		"deprecated kind at an older version": {
			opts: hours(manifest.DeprecatedKind(), manifest.Version("x/v1alpha1"), manifest.Version("x/v1")),
			file: stringtest.LinesLF("apiVersion: x/v1alpha1", "kind: Hours"),
			want: []string{`$.kind: deprecated kind "Hours": kind, deprecated`},
		},
		"deprecated kind under the unversioned layout": {
			opts: hours(manifest.DeprecatedKind(), manifest.Unversioned()),
			file: "spec: {}\n",
			want: []string{`-: deprecated kind "Hours": kind, deprecated`},
		},
		"deprecated field": {
			opts: hours(manifest.Version("x/v1", manifest.Schema(legacy))),
			file: stringtest.LinesLF("apiVersion: x/v1", "kind: Hours", "spec:", "  legacy: true"),
			want: []string{`$.spec.legacy~: deprecated field "legacy": deprecated, /properties/spec/properties/legacy`},
		},
		"deprecated version and kind under a version field alone": {
			opts: versionOnly,
			file: "version: 1\n",
			want: []string{
				`$.version: deprecated version "1": version, deprecated`,
				`$.version: deprecated kind "Config": kind, deprecated`,
			},
		},
		"filter that accepts a deprecated version": {
			opts: hours(
				manifest.Version("x/v1alpha1", manifest.Deprecated()),
				manifest.Version("x/v1", manifest.Schema(legacy)),
			),
			load: []manifest.LoadOption{accept},
			file: oldHours,
			want: []string{`$.spec.legacy~: deprecated field "legacy": deprecated, /properties/spec/properties/legacy`},
		},
		"filter that accepts a deprecated schema": {
			opts: hours(
				manifest.Version("x/v1alpha1", manifest.Deprecated()),
				manifest.Version("x/v1", manifest.Schema(legacy)),
			),
			load: []manifest.LoadOption{acceptSchema},
			file: oldHours,
			want: []string{`$.apiVersion: deprecated version "x/v1alpha1": version, deprecated`},
		},
		"filter that accepts a deprecated version under a version field alone": {
			opts: versionOnly,
			load: []manifest.LoadOption{accept},
			file: "version: 1\n",
			want: []string{`$.version: deprecated kind "Config": kind, deprecated`},
		},
	}

	marks := []struct {
		err  error
		name string
	}{
		{name: "version", err: manifest.ErrDeprecatedVersion},
		{name: "kind", err: manifest.ErrDeprecatedKind},
		{name: "deprecated", err: manifest.ErrDeprecated},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(tc.opts...)

			set, err := reg.Load(t.Context(), configFS(map[string]string{"hours.yaml": tc.file}), tc.load...)
			require.NoError(t, err)

			var got []string

			for problem := range niceyaml.Problems(set.Warnings()) {
				w, ok := errors.AsType[*manifest.Problem](problem.Err)
				require.True(t, ok)

				var matched []string

				for _, m := range marks {
					if errors.Is(problem.Err, m.err) {
						matched = append(matched, m.name)
					}
				}

				if d, ok := errors.AsType[*schema.Deprecation](problem.Err); ok {
					for _, s := range d.Schemas {
						matched = append(matched, s.SchemaPath)
					}
				}

				got = append(got, fmt.Sprintf("%s: %s: %s", problemPath(w), w.Error(), strings.Join(matched, ", ")))
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRegistry_Load_WarningFilters(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)
	files := map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc}

	// Each case loads one warning, about the deprecated version of the
	// hours, with one filter for each entry of keeps.
	tcs := map[string]struct {
		// Keeps holds what each filter returns, in the order of the
		// options.
		keeps []bool
		// Calls holds the number of warnings that each filter gets.
		calls []int
		// Kept reports whether the load keeps the warning.
		kept bool
	}{
		"one filter that keeps": {
			keeps: []bool{true},
			calls: []int{1},
			kept:  true,
		},
		"filter that keeps before one that drops": {
			keeps: []bool{true, false},
			calls: []int{1, 1},
		},
		"filter that drops before one that keeps": {
			keeps: []bool{false, true},
			calls: []int{1, 0},
		},
		"two filters that keep": {
			keeps: []bool{true, true},
			calls: []int{1, 1},
			kept:  true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := make([]int, len(tc.keeps))

			var opts []manifest.LoadOption

			for i, keep := range tc.keeps {
				opts = append(opts, manifest.WithWarningFilter(func(w *manifest.Problem) bool {
					assert.ErrorIs(t, w, manifest.ErrDeprecatedVersion)

					calls[i]++

					return keep
				}))
			}

			set, err := reg.Load(t.Context(), configFS(files), opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.calls, calls)

			if tc.kept {
				require.ErrorIs(t, set.Warnings(), manifest.ErrDeprecatedVersion)
			} else {
				require.NoError(t, set.Warnings())
			}
		})
	}

	// A filter sees only warnings, so one that drops every row it gets
	// keeps each error and the load still fails.
	t.Run("error beside a warning", func(t *testing.T) {
		t.Parallel()

		var seen []error

		dropAll := manifest.WithWarningFilter(func(p *manifest.Problem) bool {
			seen = append(seen, p.Err)

			return false
		})

		_, err := reg.Load(t.Context(), configFS(map[string]string{
			"cafe.yaml":  cafeDoc,
			"hours.yaml": hoursDoc,
			"menu.yaml":  strings.Replace(menuDoc, "price: 65", "price: 0", 1),
		}), dropAll)
		require.ErrorIs(t, err, schema.ErrViolation)
		require.NotErrorIs(t, err, manifest.ErrDeprecatedVersion)
		assert.Equal(t, "config/menu.yaml:15:10: $.spec.price: 0 is less than 1", err.Error())

		require.Len(t, seen, 1)
		require.ErrorIs(t, seen[0], manifest.ErrDeprecatedVersion)
	})
}

func TestRegistry_Load_Defaults(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(
		manifest.WithDecodeOptions(niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *CafeSpec) {
			s.Seats = 20
			s.Currency = "SEK"
		}))),
		manifest.WithKinds(manifest.NewKind[Cafe](
			"Cafe",
			manifest.NameField(meta.Child("name")),
			manifest.DecodeOptions(
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *CafeSpec) { s.Currency = "EUR" })),
			),
			manifest.Version("cafe.jacobcolvin.com/v1"),
		)),
	)

	set, err := reg.Load(t.Context(), configFS(map[string]string{"cafe.yaml": cafeDoc}))
	require.NoError(t, err)

	// The defaults of the kind replace those of the registry for one type.
	cafe, ok := set.Get[Cafe]("yamull")
	require.True(t, ok)
	assert.Equal(t, CafeSpec{Seats: 40, Currency: "EUR"}, cafe.Value.Spec)
}

func TestRegistry_Load_NodeCheck(t *testing.T) {
	t.Parallel()

	fsys := mapFS(map[string]string{
		"cafe.yaml":  cafeDoc,
		"hours.yaml": hoursDoc,
	})

	var (
		mu  sync.Mutex
		got []string
	)

	// Each string that the document holds gets its Node. The string fields
	// that the document leaves out get a nil Node.
	reg := newCafeRegistry(t,
		manifest.WithDecodeOptions(
			niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, _ *string) error {
				if n == nil {
					return nil
				}

				// The Node names the file system of the user.
				assert.Equal(t, fs.FS(fsys), n.FS())

				mu.Lock()
				defer mu.Unlock()

				got = append(got, n.FilePath()+" "+n.Path().String())

				return nil
			}),
		),
	)

	_, err := reg.Load(t.Context(), input.FS(fsys, "config"))
	require.NoError(t, err)

	// The Node names the file of the user. Its path follows the layout of
	// the current version. So the migrated document of hours.yaml writes
	// open and close where the file writes opens and closes.
	assert.ElementsMatch(t, []string{
		"config/cafe.yaml $.metadata.name",
		"config/hours.yaml $.metadata.name",
		"config/hours.yaml $.spec.open",
		"config/hours.yaml $.spec.close",
	}, got)
}

func TestRegistry_Load_NodeCheckLayers(t *testing.T) {
	t.Parallel()

	// Each case merges the top layer, config/prod/doc.yaml, over the base
	// layer, config/base/doc.yaml, and reads the Node of the string that
	// the top layer sets.
	item := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: MenuItem",
		"metadata:",
		"  name: semla",
		"spec:",
		"  price: 3",
	)

	tcs := map[string]struct {
		base string
		top  string
		path string
		// The file path of the Node.
		file string
		// The file path of the origin of the Node.
		origin string
		opts   []manifest.RegistryOption
	}{
		"document of the current version": {
			base: item,
			top:  stringtest.LinesLF("metadata:", "  name: top"),
			path: "$.metadata.name",
			// The decode reads the merged Source, whose file path is that
			// of the lowest layer. The origin names the top layer.
			file:   "config/base/doc.yaml",
			origin: "config/prod/doc.yaml",
		},
		"document of the current version under registry unmarshalers": {
			base: item,
			top:  stringtest.LinesLF("metadata:", "  name: top"),
			path: "$.metadata.name",
			opts: []manifest.RegistryOption{
				manifest.WithTypeRules(niceyaml.CustomUnmarshaler(decodeAlarmLevel)),
			},
			// The decode reads a copy that holds the unmarshalers of the
			// registry. No merge built the copy, so its origin is the Node
			// itself, with the file path of the lowest layer.
			file:   "config/base/doc.yaml",
			origin: "config/base/doc.yaml",
		},
		"migrated document": {
			base: stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"kind: Hours",
				"metadata:",
				"  name: weekday",
			),
			top:  stringtest.LinesLF("spec:", `  opens: "08:00"`),
			path: "$.spec.open",
			// The decode reads a copy of the merged Source, which is not
			// itself merged. Its origin is the Node itself, with the file
			// path of the lowest layer.
			file:   "config/base/doc.yaml",
			origin: "config/base/doc.yaml",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				mu   sync.Mutex
				file string
				orig string
			)

			check := manifest.WithDecodeOptions(
				niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, _ *string) error {
					if n == nil || n.Path().String() != tc.path {
						return nil
					}

					origin, err := n.Origin()
					if err != nil {
						return fmt.Errorf("origin: %w", err)
					}

					mu.Lock()
					defer mu.Unlock()

					file, orig = n.FilePath(), origin.FilePath()

					return nil
				}),
			)
			reg := newCafeRegistry(t, append(tc.opts, check)...)

			base := niceyaml.NewSourceFromString(tc.base, niceyaml.WithFilePath("config/base/doc.yaml"))
			top := niceyaml.NewSourceFromString(tc.top, niceyaml.WithFilePath("config/prod/doc.yaml"))
			merged := yamltest.Layers(t, base, top)

			_, err := reg.Load(t.Context(), input.Sources(merged), manifest.WithSetChecks(false))
			require.NoError(t, err)

			assert.Equal(t, tc.file, file)
			assert.Equal(t, tc.origin, orig)
		})
	}
}

func TestRegistry_Load_UnknownFieldsWarn(t *testing.T) {
	t.Parallel()

	// The load warns about the unknown key and still admits the type
	// fields, which the Go type does not declare.
	reg := newCafeRegistry(t, manifest.WithDecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)))

	set, err := reg.Load(t.Context(), configFS(map[string]string{"cafe.yaml": stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Cafe",
		"metadata:",
		"  name: yamull",
		"wifi: open",
	)}))
	require.NoError(t, err)

	warnings := set.Warnings()
	require.ErrorIs(t, warnings, niceyaml.ErrUnknownField)
	require.EqualError(t, warnings, `config/cafe.yaml:5:1: warning: $.wifi~: unknown field "wifi"`)

	_, ok := set.Get[Cafe]("yamull")
	assert.True(t, ok)
}

// Alarm is a kind whose level a document writes by name, which a function
// from niceyaml.CustomUnmarshaler reads.
type Alarm struct {
	Metadata Metadata  `json:"metadata"`
	Spec     AlarmSpec `json:"spec"`
}

// AlarmSpec describes an alarm.
type AlarmSpec struct {
	Level AlarmLevel `json:"level"`
}

// AlarmLevel is the level of an alarm. It does not have a method.
type AlarmLevel int

// The levels of an alarm.
const (
	alarmLow AlarmLevel = iota + 1
	alarmHigh
)

// decodeAlarmLevel decodes an [AlarmLevel] from its name.
func decodeAlarmLevel(_ context.Context, l *AlarmLevel, decode func(any) error) error {
	var name string

	err := decode(&name)
	if err != nil {
		return err
	}

	switch name {
	case "low":
		*l = alarmLow
	case "high":
		*l = alarmHigh
	default:
		return fmt.Errorf("%w %q", errUnknownAlarmLevel, name)
	}

	return nil
}

func TestRegistry_Load_Unmarshalers(t *testing.T) {
	t.Parallel()

	levelNames := niceyaml.CustomUnmarshaler(decodeAlarmLevel)

	seven := niceyaml.CustomUnmarshaler(func(_ context.Context, l *AlarmLevel, _ func(any) error) error {
		*l = 7

		return nil
	})

	levelPath := paths.Current().Child("spec", "level")

	// Neither the validator nor the edit passes an option to its decode,
	// so each reads a level name only through the unmarshalers of the
	// load.
	options := func(us []niceyaml.TypeRule, decodeOpts []niceyaml.DecodeOption) []manifest.RegistryOption {
		readLevel := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			_, err := n.DecodeAt[AlarmLevel](ctx, levelPath)

			return err
		})

		return []manifest.RegistryOption{
			manifest.WithTypeRules(us...),
			manifest.WithDecodeOptions(niceyaml.WithValidator(readLevel)),
			manifest.WithDecodeOptions(decodeOpts...),
			manifest.WithKinds(manifest.NewKind[Alarm]("Alarm", manifest.NameField(meta.Child("name")),
				manifest.Version("alarm.jacobcolvin.com/v1alpha1"),
				manifest.Version("alarm.jacobcolvin.com/v1",
					manifest.Migrate(spec.Child("severity"), func(ctx context.Context, n *edit.Node) error {
						_, err := n.Decode[AlarmLevel](ctx)
						if err != nil {
							return err
						}

						return n.SetKey("level")
					}),
				),
			)),
		}
	}

	current := stringtest.LinesLF(
		"apiVersion: alarm.jacobcolvin.com/v1",
		"kind: Alarm",
		"metadata:",
		"  name: smoke",
		"spec:",
		"  level: high",
	)

	older := stringtest.LinesLF(
		"apiVersion: alarm.jacobcolvin.com/v1alpha1",
		"kind: Alarm",
		"metadata:",
		"  name: smoke",
		"spec:",
		"  severity: high",
	)

	tcs := map[string]struct {
		in         input.Input
		us         []niceyaml.TypeRule
		decodeOpts []niceyaml.DecodeOption
		err        string
		want       AlarmLevel
	}{
		"a file the load reads": {
			in:   configFS(map[string]string{"alarm.yaml": current}),
			us:   []niceyaml.TypeRule{levelNames},
			want: alarmHigh,
		},
		"a Source the program built": {
			in:   input.Sources(niceyaml.NewSourceFromString(current, niceyaml.WithName("alarm.yaml"))),
			us:   []niceyaml.TypeRule{levelNames},
			want: alarmHigh,
		},
		"the edit of a file the load reads": {
			in:   configFS(map[string]string{"alarm.yaml": older}),
			us:   []niceyaml.TypeRule{levelNames},
			want: alarmHigh,
		},
		"the edit of a Source the program built": {
			in:   input.Sources(niceyaml.NewSourceFromString(older, niceyaml.WithName("alarm.yaml"))),
			us:   []niceyaml.TypeRule{levelNames},
			want: alarmHigh,
		},
		"the source options of an input apply over them": {
			in: configFS(map[string]string{"alarm.yaml": current},
				input.WithSourceOptions(niceyaml.WithTypeRules(seven))),
			us:   []niceyaml.TypeRule{levelNames},
			want: 7,
		},
		"the unmarshalers of a Source the program built apply over them": {
			in: input.Sources(niceyaml.NewSourceFromString(current,
				niceyaml.WithName("alarm.yaml"), niceyaml.WithTypeRules(seven))),
			us:   []niceyaml.TypeRule{levelNames},
			want: 7,
		},
		"a later function for a type replaces an earlier one": {
			in:   configFS(map[string]string{"alarm.yaml": current}),
			us:   []niceyaml.TypeRule{levelNames, seven},
			want: 7,
		},
		"the decode options of the registry apply over them": {
			in:         configFS(map[string]string{"alarm.yaml": current}),
			us:         []niceyaml.TypeRule{levelNames},
			decodeOpts: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(seven)},
			want:       7,
		},
		"without them, a level reads as an integer": {
			in:  configFS(map[string]string{"alarm.yaml": current}),
			err: "config/alarm.yaml:6:10: $.spec.level: expected integer, got string",
		},
		"without them, the edit reads a level as an integer": {
			in:  input.Sources(niceyaml.NewSourceFromString(older, niceyaml.WithName("alarm.yaml"))),
			err: "alarm.yaml:6:13: $.spec.severity: expected integer, got string",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg, err := manifest.NewRegistry(options(tc.us, tc.decodeOpts)...)
			require.NoError(t, err)

			set, err := reg.Load(t.Context(), tc.in)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, niceyaml.FormatError(err), tc.err)

				return
			}

			require.NoError(t, err)

			alarm, ok := set.Get[Alarm]("smoke")
			require.True(t, ok)
			assert.Equal(t, tc.want, alarm.Value.Spec.Level)
		})
	}
}

func TestRegistry_Load_AliasExpansion(t *testing.T) {
	t.Parallel()

	// The level decodes through a function from niceyaml.CustomUnmarshaler.
	// The decoder hands the function the node of the level, so the 20 aliases
	// of the anchor a, of 100 bytes, do not write any text.
	head := stringtest.LinesLF(
		"apiVersion: alarm.jacobcolvin.com/v1",
		"kind: Alarm",
		"metadata:",
		"  name: smoke",
		"  labels:",
		"    a: &a "+strings.Repeat("x", 100),
	)
	doc := head + yamltest.GenerateLines(20, "    l%d: *a") + stringtest.LinesLF("spec:", "  level: high")

	// The level holds 20 aliases of a.
	aliasedLevel := head + stringtest.LinesLF("spec:", "  level: "+yamltest.FlowSequence("*a", 20))

	reg := manifest.MustNewRegistry(
		manifest.WithTypeRules(niceyaml.CustomUnmarshaler(decodeAlarmLevel)),
		manifest.WithKinds(manifest.NewKind[Alarm]("Alarm",
			manifest.NameField(meta.Child("name")), manifest.Version("alarm.jacobcolvin.com/v1"))),
	)

	tcs := map[string]struct {
		doc  string
		err  string
		opts []niceyaml.SourceOption
	}{
		"aliases past the document byte limit": {
			doc:  aliasedLevel,
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			err:  "config/alarm.yaml:8:3: $.spec.level: expected string, got sequence",
		},
		"aliases outside the text past the document byte limit": {
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"aliases within a raised document byte limit": {
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(4096)},
		},
		"aliases with the alias limit off": {
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024), niceyaml.WithAliasLimit(false)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := doc
			if tc.doc != "" {
				text = tc.doc
			}

			in := configFS(map[string]string{"alarm.yaml": text}, input.WithSourceOptions(tc.opts...))

			set, err := reg.Load(t.Context(), in)
			if tc.err == "" {
				require.NoError(t, err)

				alarm, ok := set.Get[Alarm]("smoke")
				require.True(t, ok)
				assert.Len(t, alarm.Value.Metadata.Labels, 21)

				return
			}

			require.Error(t, err)
			assert.Contains(t, niceyaml.FormatError(err), tc.err)
			require.ErrorIs(t, err, niceyaml.ErrWrongKind)
			require.NotErrorIs(t, err, niceyaml.ErrLimit)
		})
	}
}

func TestRegistry_Load_ByteOrderMark(t *testing.T) {
	t.Parallel()

	// The level reads text through a function from
	// niceyaml.CustomUnmarshaler, so the load decodes the working copy of
	// each document. A byte order mark that opens a later document belongs
	// to that document, not to the working copy of the one before it.
	alarm := func(name string) string {
		return stringtest.LinesLF(
			"apiVersion: alarm.jacobcolvin.com/v1",
			"kind: Alarm",
			"metadata:",
			"  name: "+name,
			"spec:",
			"  level: high",
		)
	}

	stream := alarm("a") + "\uFEFF---\n" + alarm("b")

	reg := manifest.MustNewRegistry(
		manifest.WithTypeRules(niceyaml.CustomUnmarshaler(decodeAlarmLevel)),
		manifest.WithKinds(manifest.NewKind[Alarm]("Alarm",
			manifest.NameField(meta.Child("name")), manifest.Version("alarm.jacobcolvin.com/v1"))),
	)

	tcs := map[string]struct {
		text string
	}{
		"LF line endings": {
			text: stream,
		},
		"CRLF line endings": {
			text: strings.ReplaceAll(stream, "\n", "\r\n"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := input.Sources(niceyaml.NewSourceFromString(tc.text, niceyaml.WithName("alarm.yaml")))

			set, err := reg.Load(t.Context(), in)
			require.NoError(t, err)

			for _, name := range []string{"a", "b"} {
				got, ok := set.Get[Alarm](name)
				require.True(t, ok, name)
				assert.Equal(t, alarmHigh, got.Value.Spec.Level, name)
			}
		})
	}
}

func TestLoadError(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)

	_, err := reg.Load(t.Context(), configFS(map[string]string{
		"cafe.yaml":     cafeDoc,
		"hours.yaml":    hoursDoc,
		"menu.yaml":     strings.Replace(menuDoc, "price: 65", "price: 0", 1),
		"specials.yaml": specialsDoc,
	}))
	require.Error(t, err)

	assert.Equal(t, stringtest.JoinLF(
		"config: 2 errors, 1 warning",
		`config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
		"config/menu.yaml:15:10: $.spec.price: 0 is less than 1",
		`config/specials.yaml:2:7: $.kind: unknown kind "Menuitem"`,
	), err.Error())

	var rows []string

	for row := range niceyaml.Problems(err) {
		level := "error"
		if row.Warning {
			level = "warning"
		}

		p, ok := errors.AsType[*manifest.Problem](row.Err)
		require.True(t, ok, "row %q", row.Message())

		rows = append(rows, level+" "+p.File+" "+p.Kind+" "+p.Version+" "+p.Path.String()+": "+row.Message())
	}

	assert.Equal(t, []string{
		`warning config/hours.yaml Hours cafe.jacobcolvin.com/v1alpha1 $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
		`error config/menu.yaml MenuItem cafe.jacobcolvin.com/v1 $.spec.price: 0 is less than 1`,
		`error config/specials.yaml   $.kind: unknown kind "Menuitem"`,
	}, rows)

	strict := niceyaml.AsErrors(err)

	require.ErrorAs(t, strict, new(*manifest.LoadError))
	assert.Equal(t, "config: 3 errors", firstLine(strict.Error()))
	assert.True(t, niceyaml.IsInvalid(err))

	require.ErrorAs(t, strict, new(*manifest.Problem))

	// Detach rebuilds the LoadError around detached bindings, so the
	// result keeps its type and renders as err does, but does not hold a
	// Source.
	detached := niceyaml.Detach(err)

	assert.NotSame(t, err, detached)
	require.ErrorAs(t, detached, new(*manifest.LoadError))
	require.ErrorAs(t, detached, new(*manifest.Problem))
	assert.Equal(t, err.Error(), detached.Error())
	assert.Equal(t, niceyaml.FormatError(err), niceyaml.FormatError(detached))

	bindings := slices.Collect(niceyaml.Bindings(detached))
	require.NotEmpty(t, bindings)

	for _, b := range bindings {
		assert.Nil(t, b.Source(), b.Error())
	}

	assert.Same(t, detached, niceyaml.Detach(detached))
}

// detachedLoad loads files with a registry of opts. It returns weak
// pointers to the Sources of the files and the detached LoadError of the
// load. Nothing else holds the Sources.
func detachedLoad(
	t *testing.T,
	opts []manifest.RegistryOption,
	files map[string]string,
) ([]weak.Pointer[niceyaml.Source], error) {
	t.Helper()

	reg, err := manifest.NewRegistry(opts...)
	require.NoError(t, err)

	sources := make([]*niceyaml.Source, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		sources = append(sources, niceyaml.NewSourceFromString(files[name], niceyaml.WithName(name)))
	}

	_, err = reg.Load(t.Context(), input.Sources(sources...))
	require.Error(t, err)

	weaks := make([]weak.Pointer[niceyaml.Source], 0, len(sources))
	for _, src := range sources {
		weaks = append(weaks, weak.Make(src))
	}

	detached := niceyaml.Detach(err)
	assert.Equal(t, niceyaml.FormatError(err), niceyaml.FormatError(detached))

	return weaks, detached //nolint:wrapcheck // The test reads the error that Detach returns.
}

// errMarshaler is a value whose MarshalYAML method fails with err.
type errMarshaler struct{ err error }

// MarshalYAML returns the error of m.
func (m errMarshaler) MarshalYAML() (any, error) {
	return nil, m.err
}

func TestLoadError_Detach(t *testing.T) {
	t.Parallel()

	// The options of the café registry with check.
	checked := func(t *testing.T, check func(t *testing.T, set *manifest.Set) error) []manifest.RegistryOption {
		t.Helper()

		return cafeOptions(manifest.WithCheck(func(_ context.Context, set *manifest.Set) error {
			return check(t, set)
		}))
	}

	// The options of a registry whose Hours v1 runs edit on the opens
	// field.
	migrated := func(fn func(ctx context.Context, n *edit.Node) error) []manifest.RegistryOption {
		return withKinds(manifest.NewKind[Hours]("Hours", manifest.NameField(meta.Child("name")),
			manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
			manifest.Version("cafe.jacobcolvin.com/v1", manifest.Migrate(spec.Child("opens"), fn)),
		))
	}

	cafeFiles := map[string]string{"cafe.yaml": cafeDoc, "menu.yaml": menuDoc}
	hoursFiles := map[string]string{"hours.yaml": hoursDoc}

	tcs := map[string]struct {
		opts  func(t *testing.T) []manifest.RegistryOption
		files map[string]string
		want  string
	}{
		// The Problem of the row wraps the error of the check, and the
		// detail of that error binds in another document.
		"detail in another document": {
			opts: func(t *testing.T) []manifest.RegistryOption {
				t.Helper()

				return checked(t, func(t *testing.T, set *manifest.Set) error {
					t.Helper()

					cafe, ok := set.Get[Cafe]("yamull")
					require.True(t, ok)

					semla, ok := set.Get[MenuItem]("semla")
					require.True(t, ok)

					return cafe.Bind(niceyaml.NewError("too few seats",
						niceyaml.AtPath(spec.Child("seats")),
						niceyaml.WithDetails(semla.Bind(niceyaml.NewError("semla sells out",
							niceyaml.AtPath(spec.Child("price"))))),
					))
				})
			},
			files: cafeFiles,
			want:  "semla sells out",
		},
		// The load wraps the panic in an error of its own around the bound
		// value of the panic.
		"check that panics with a binding": {
			opts: func(t *testing.T) []manifest.RegistryOption {
				t.Helper()

				return checked(t, func(t *testing.T, set *manifest.Set) error {
					t.Helper()

					cafe, ok := set.Get[Cafe]("yamull")
					require.True(t, ok)

					panic(cafe.Bind(niceyaml.NewError("too few seats", niceyaml.AtPath(spec.Child("seats")))))
				})
			},
			files: cafeFiles,
			want:  "check panicked: ",
		},
		// The error of the edit comes from the edit package, which keeps
		// the error of the marshaler as its cause. That error binds in the
		// loaded document.
		"edit whose marshaler fails with a binding": {
			opts: func(t *testing.T) []manifest.RegistryOption {
				t.Helper()

				return migrated(func(ctx context.Context, n *edit.Node) error {
					_, err := n.Decode[int](ctx)
					require.Error(t, err)

					return n.Set(ctx, errMarshaler{err: err})
				})
			},
			files: hoursFiles,
			want:  "cannot write the value of $.spec.opens",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			weaks, detached := detachedLoad(t, tc.opts(t), tc.files)

			require.ErrorAs(t, detached, new(*manifest.LoadError))

			var bound int

			for row := range niceyaml.Problems(detached) {
				for node := range niceyaml.NewErrorTree(row.Err).All() {
					if node.Bound != nil {
						bound++

						assert.Nil(t, node.Source(), node.Message())
					}
				}
			}

			assert.Positive(t, bound)

			for _, w := range weaks {
				assert.Eventually(t, func() bool {
					runtime.GC()

					return w.Value() == nil
				}, 5*time.Second, 10*time.Millisecond)
			}

			assert.Contains(t, niceyaml.FormatError(detached), tc.want)
			runtime.KeepAlive(detached)
		})
	}
}

func TestRegistry_Load_Problems(t *testing.T) {
	t.Parallel()

	// The options of a registry of one kind, Hours, with versions.
	hours := func(versions ...manifest.KindOption) []manifest.RegistryOption {
		return withKinds(manifest.NewKind[Hours]("Hours", versions...))
	}

	tcs := map[string]struct {
		files map[string]string
		opts  []manifest.RegistryOption
		load  []manifest.LoadOption
		want  []string
	}{
		"decode error under an old kind name": {
			opts: hours(
				manifest.Version("x/v1beta1", manifest.KindName("Times")),
				manifest.Version("x/v1"),
			),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v1beta1", "kind: Times", "spec:", "  open: [7]"),
			},
			want: []string{`error "config/hours.yaml" "Hours" "x/v1beta1" $.spec.open: expected string, got sequence`},
		},
		"decode error of an unversioned document": {
			opts: hours(manifest.Unversioned()),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("kind: Hours", "spec:", "  open: [7]"),
			},
			want: []string{`error "config/hours.yaml" "Hours" "" $.spec.open: expected string, got sequence`},
		},
		"decode error under a version field alone": {
			opts: []manifest.RegistryOption{
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[Hours]("Config", manifest.Version("1"))),
			},
			files: map[string]string{
				"config.yaml": stringtest.LinesLF("version: 1", "spec:", "  open: [7]"),
			},
			want: []string{`error "config/config.yaml" "Config" "1" $.spec.open: expected string, got sequence`},
		},
		"unknown version of a kind": {
			opts: hours(manifest.Version("x/v1")),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v9", "kind: Hours"),
			},
			want: []string{`error "config/hours.yaml" "Hours" "" $.apiVersion: unknown version "x/v9" for Hours`},
		},
		"unknown kind": {
			opts: hours(manifest.Version("x/v1")),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v1", "kind: Hour"),
			},
			want: []string{`error "config/hours.yaml" "" "" $.kind: unknown kind "Hour"`},
		},
		"syntax error": {
			opts: hours(manifest.Version("x/v1")),
			files: map[string]string{
				"hours.yaml": "spec: [\n",
			},
			want: []string{`error "config/hours.yaml" "" "" -: sequence end token ']' not found`},
		},
		"required kind that the set lacks": {
			opts: withKinds(
				manifest.NewKind[Hours]("Hours", manifest.Version("x/v1"), manifest.Required()),
				manifest.NewKind[map[string]any]("Times", manifest.Version("x/v1")),
			),
			files: map[string]string{
				"times.yaml": stringtest.LinesLF("apiVersion: x/v1", "kind: Times"),
			},
			want: []string{`error "" "" "" -: missing Hours`},
		},
		"error of a check": {
			opts: append(hours(manifest.Version("x/v1")),
				manifest.WithCheck(func(context.Context, *manifest.Set) error {
					return errors.New("dangling reference")
				})),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v1", "kind: Hours"),
			},
			want: []string{`error "" "" "" -: dangling reference`},
		},
		"errors of a check bound to a document": {
			opts: append(hours(manifest.Version("x/v1")),
				manifest.WithCheck(func(_ context.Context, set *manifest.Set) error {
					var errs []error

					for o := range set.Objects() {
						errs = append(errs,
							o.Bind(niceyaml.NewError("no location in the document")),
							o.Bind(niceyaml.NewError("about the root value", niceyaml.AtPath(paths.Doc()))))
					}

					return errors.Join(errs...)
				})),
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v1", "kind: Hours"),
			},
			want: []string{
				`error "config/hours.yaml" "Hours" "x/v1" $: about the root value`,
				`error "config/hours.yaml" "Hours" "x/v1" -: no location in the document`,
			},
		},
		"warning in strict mode": {
			opts: hours(manifest.DeprecatedKind(), manifest.Version("x/v1")),
			load: []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: x/v1", "kind: Hours"),
			},
			want: []string{
				`error of a warning "config/hours.yaml" "Hours" "x/v1" $.kind: deprecated kind "Hours"`,
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(tc.opts...)

			_, err := reg.Load(t.Context(), configFS(tc.files), tc.load...)
			require.Error(t, err)

			var got []string

			for row := range niceyaml.Problems(err) {
				p, ok := errors.AsType[*manifest.Problem](row.Err)
				require.True(t, ok, "row %q", row.Message())

				// In strict mode, a row that is an error can hold the
				// Problem of a warning.
				level := "error"
				switch {
				case row.Warning:
					level = "warning"
				case !niceyaml.HasErrors(p):
					level = "error of a warning"
				}

				got = append(got, fmt.Sprintf("%s %q %q %q %s: %s",
					level, p.File, p.Kind, p.Version, problemPath(p), row.Message()))
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

// problemPath returns the path of p, or "-" for a [*manifest.Problem]
// without a path.
func problemPath(p *manifest.Problem) string {
	if !p.HasPath {
		return "-"
	}

	return p.Path.String()
}

func TestProblem(t *testing.T) {
	t.Parallel()

	p := &manifest.Problem{Err: manifest.ErrDeprecated}
	assert.Equal(t, "deprecated", p.Error())
	require.ErrorIs(t, p, manifest.ErrDeprecated)
	assert.Empty(t, (&manifest.Problem{}).Error())
}

// firstLine returns the first line of s.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")

	return line
}

func TestRegistry_Load_Layers(t *testing.T) {
	t.Parallel()

	hours := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1alpha1",
		"kind: Hours",
		"metadata:",
		"  name: weekday",
	)
	item := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: MenuItem",
		"metadata:",
		"  name: semla",
		"spec:",
		"  price: 3",
	)

	// Each case merges the top layer, config/prod/doc.yaml, over the base
	// layer, config/base/doc.yaml.
	tcs := map[string]struct {
		base  string
		top   string
		want  []string
		errIs error
		err   string
	}{
		"layers agree": {
			base: hours,
			top:  stringtest.LinesLF("spec:", `  opens: "08:00"`),
			want: []string{`Hours "weekday" cafe.jacobcolvin.com/v1alpha1 up-to-date=false`},
		},
		"layers declare different versions": {
			base:  hours,
			top:   "apiVersion: cafe.jacobcolvin.com/v1\n",
			errIs: manifest.ErrMixedLayers,
			err: stringtest.JoinLF(
				"config/base/doc.yaml:1:13: $.apiVersion: layers declare different versions",
				"`-- config/prod/doc.yaml:1:13: $.apiVersion: cafe.jacobcolvin.com/v1 overrides cafe.jacobcolvin.com/v1alpha1",
			),
		},
		"top layer writes a value that the schema rejects": {
			base: item,
			top:  stringtest.LinesLF("spec:", "  price: 0"),
			err:  stringtest.LinesLF("config/prod/doc.yaml:2:10: $.spec.price: 0 is less than 1"),
		},
		"top layer writes an unknown field": {
			base: item,
			top:  stringtest.LinesLF("spec:", "  extra: 1"),
			err:  stringtest.LinesLF(`config/prod/doc.yaml:2:3: $.spec.extra~: unknown field "extra"`),
		},
		"top layer writes a name that is not a string": {
			base: item,
			top:  stringtest.LinesLF("metadata:", "  name: 5"),
			err:  stringtest.LinesLF("config/prod/doc.yaml:2:9: $.metadata.name: name must be a non-empty string"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base := niceyaml.NewSourceFromString(tc.base, niceyaml.WithName("config/base/doc.yaml"))
			top := niceyaml.NewSourceFromString(tc.top, niceyaml.WithName("config/prod/doc.yaml"))
			merged := yamltest.Layers(t, base, top)

			set, err := newCafeRegistry(t).Load(t.Context(), input.Sources(merged), manifest.WithSetChecks(false))
			if tc.err != "" {
				require.Error(t, err)

				if tc.errIs != nil {
					require.ErrorIs(t, err, tc.errIs)
				}

				assert.Equal(t, tc.err, firstTwoLines(niceyaml.FormatError(err)))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, listObjects(set))
		})
	}
}

func TestRegistry_Load_Hint(t *testing.T) {
	t.Parallel()

	hint := "`-- " + migrateHint

	tcs := map[string]struct {
		opts  []manifest.RegistryOption
		files map[string]string
		// Outside holds files that the case writes beside the directory
		// config, each of which the load reads through a link of the same
		// name in config.
		outside map[string]string
		// Err is the error of the load, whose formatted text the case
		// reads in place of the warnings.
		err error
		// Want is text that the formatted warnings or error hold.
		want string
		// Hint reports whether the problems end their details with the
		// migrate hint.
		hint bool
	}{
		"deprecated version": {
			opts:  cafeOptions(),
			files: map[string]string{"hours.yaml": hoursDoc},
			want:  stringtest.LinesLF("|-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1", hint),
			hint:  true,
		},
		"deprecated version in a file that links outside the directory": {
			opts:    cafeOptions(),
			outside: map[string]string{"hours.yaml": hoursDoc},
			want:    "`-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1\n",
		},
		"removed version that the kind still lists": {
			opts:  cafeOptions(tabOptions()...),
			files: map[string]string{"tab.yaml": tabDoc},
			err:   manifest.ErrRemovedVersion,
			want:  stringtest.LinesLF(`$.apiVersion: removed version "v0" of Tab`, hint),
			hint:  true,
		},
		"removed unversioned layout that the kind still lists": {
			opts: []manifest.RegistryOption{
				manifest.WithMigrateHint(migrateHint),
				manifest.WithRemoved("", "Tab"),
				manifest.WithKinds(manifest.NewKind[Tip]("Tab", manifest.Unversioned(), manifest.Version("v1"))),
			},
			files: map[string]string{"tab.yaml": stringtest.LinesLF("kind: Tab", "metadata:", "  name: jar")},
			err:   manifest.ErrRemovedVersion,
			want:  stringtest.LinesLF("removed unversioned layout of Tab", hint),
			hint:  true,
		},
		"removed unversioned layout that the kind still lists, under two names of the kind": {
			opts: []manifest.RegistryOption{
				manifest.WithMigrateHint(migrateHint),
				manifest.WithRemoved("", "Tab"),
				manifest.WithRemoved("", "Bill"),
				manifest.WithKinds(manifest.NewKind[Tip]("Tab",
					manifest.Unversioned(),
					manifest.Version("v0", manifest.KindName("Bill")),
					manifest.Version("v1"),
				)),
			},
			files: map[string]string{"tab.yaml": stringtest.LinesLF("kind: Tab", "metadata:", "  name: jar")},
			err:   manifest.ErrRemovedVersion,
			want:  stringtest.LinesLF("removed unversioned layout of Bill", hint),
			hint:  true,
		},
		"removal by the written version": {
			opts:  drinkOptions(false),
			files: map[string]string{"drink.yaml": colorDrinkDoc},
			want:  stringtest.LinesLF("|-- menu colors moved to the theme of the Cafe", hint),
			hint:  true,
		},
		"removal by a version newer than the written one": {
			opts:  drinkOptions(true),
			files: map[string]string{"drink.yaml": colorDrinkDoc},
			want:  "`-- menu colors moved to the theme of the Cafe\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.MkdirAll(config, 0o750))
			yamltest.WriteFiles(t, config, tc.files)
			yamltest.WriteFiles(t, filepath.Dir(config), tc.outside)

			for name := range tc.outside {
				yamltest.SymlinkOrSkip(t, filepath.Join("..", name), filepath.Join(config, name))
			}

			set, err := manifest.MustNewRegistry(tc.opts...).Load(t.Context(),
				input.Path(config, input.WithOutsideLinks(true)), manifest.WithSetChecks(false))

			var got string

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				got = niceyaml.FormatError(err)
			} else {
				require.NoError(t, err)

				got = niceyaml.FormatError(set.Warnings())
			}

			assert.Contains(t, got, tc.want)

			if tc.hint {
				assert.Contains(t, got, hint)
			} else {
				assert.NotContains(t, got, hint)
			}
		})
	}
}

// firstTwoLines returns the first two lines of s: the headline of a
// problem and its first detail.
func firstTwoLines(s string) string {
	lines := strings.SplitN(s, "\n", 3)

	return strings.Join(lines[:min(2, len(lines))], "\n")
}

// Shift is a kind whose spec checks its hours.
type Shift struct {
	Spec ShiftSpec `json:"spec"`
}

// ShiftSpec holds the hours of a shift, which must not close before it
// opens, and warns about a shift that opens before six.
type ShiftSpec struct {
	Open  string `json:"open,omitzero"`
	Close string `json:"close,omitzero"`
}

// Validate reports a shift that closes before it opens, and warns about a
// shift that opens before six. A shift without a close closes at 17:00.
func (s ShiftSpec) Validate() error {
	var errs []error

	if s.Open != "" && s.Open < "06:00" {
		errs = append(errs, niceyaml.NewWarning("opens before six", niceyaml.AtPath(paths.Current().Child("open"))))
	}

	closes := s.Close
	if closes == "" {
		closes = "17:00"
	}

	if closes < s.Open {
		errs = append(errs, niceyaml.NewError(fmt.Sprintf("closes at %s, before it opens at %s", closes, s.Open),
			niceyaml.AtPath(paths.Current().Child("close"))))
	}

	return errors.Join(errs...)
}

func TestRegistry_Load_Warnings(t *testing.T) {
	t.Parallel()

	// The validator warns about the open field of the spec of a Shift.
	openWarning := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		n.Warn(ctx, niceyaml.NewWarning("open moves to hours", niceyaml.AtPath(spec.Child("open"))))

		return nil
	})

	// Each registry holds the kind Shift, with extra on the kind and its
	// versions after it.
	shiftOptions := func(extra ...manifest.KindOption) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("cafe"),
			manifest.WithKinds(manifest.NewKind[Shift]("Shift", extra...)),
		}
	}
	v1 := manifest.Version("cafe.jacobcolvin.com/v1")

	// The check runs the validator on each Shift of the set, in the layout
	// of the current version.
	validateOpen := manifest.WithCheck(func(ctx context.Context, set *manifest.Set) error {
		var errs []error

		for o := range set.All[Shift]() {
			errs = append(errs, o.Current.Validate(ctx, openWarning))
		}

		return errors.Join(errs...)
	})

	shift := func(version, open, closes string) string {
		return stringtest.LinesLF(
			"apiVersion: "+version,
			"kind: Shift",
			"spec:",
			fmt.Sprintf("  open: %q", open),
			fmt.Sprintf("  close: %q", closes),
		)
	}

	// Each case loads shift.yaml, and the load reports the warnings of
	// each check that the case runs.
	tcs := map[string]struct {
		opts  []manifest.RegistryOption
		file  string
		err   string
		warns string
	}{
		"a Validate method warns in a document that passes": {
			opts:  shiftOptions(v1),
			file:  shift("cafe.jacobcolvin.com/v1", "05:00", "12:00"),
			warns: "config/shift.yaml:4:9: warning: $.spec.open: opens before six",
		},
		"a Validate method warns in a document that fails": {
			opts: shiftOptions(v1),
			file: shift("cafe.jacobcolvin.com/v1", "05:00", "04:00"),
			err: stringtest.JoinLF(
				"config: 1 error, 1 warning",
				"config/shift.yaml:4:9: warning: $.spec.open: opens before six",
				"config/shift.yaml:5:10: $.spec.close: closes at 04:00, before it opens at 05:00",
			),
		},
		"a claim whose match warns": {
			opts: shiftOptions(
				manifest.Claim(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					return true, doc.Validate(ctx, openWarning)
				})),
				manifest.Unversioned(),
				v1,
			),
			file:  stringtest.LinesLF("spec:", `  open: "07:00"`),
			warns: "config/shift.yaml:2:9: warning: $.spec.open: open moves to hours",
		},
		"an ignore matcher whose match warns about a document it keeps": {
			opts: append(shiftOptions(v1),
				manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					return false, doc.Validate(ctx, openWarning)
				})),
			),
			file:  shift("cafe.jacobcolvin.com/v1", "07:00", "12:00"),
			warns: "config/shift.yaml:4:9: warning: $.spec.open: open moves to hours",
		},
		"an edit whose decode warns": {
			opts: shiftOptions(
				manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
				manifest.Version("cafe.jacobcolvin.com/v1",
					manifest.Migrate(spec.Child("open"), func(ctx context.Context, n *edit.Node) error {
						_, err := n.Decode[string](ctx, niceyaml.WithValidator(openWarning))

						return err //nolint:wrapcheck // The load binds the error of an edit.
					}),
				),
			),
			file:  shift("cafe.jacobcolvin.com/v1alpha1", "07:00", "12:00"),
			warns: "config/shift.yaml:4:9: warning: $.spec.open: open moves to hours",
		},
		"a check that runs a validator with its context": {
			opts:  append(shiftOptions(v1), validateOpen),
			file:  shift("cafe.jacobcolvin.com/v1", "07:00", "12:00"),
			warns: "config/shift.yaml:4:9: warning: $.spec.open: open moves to hours",
		},
		"a check that runs a validator on a migrated document": {
			// The file writes opens, which the edit renames to open. The
			// validator reads the layout of the current version, and its
			// warning binds where the file writes opens.
			opts: append(shiftOptions(
				manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
				manifest.Version("cafe.jacobcolvin.com/v1", manifest.Migrate(spec.Child("opens"), rename("open"))),
			), validateOpen),
			file: stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1alpha1",
				"kind: Shift",
				"spec:",
				`  opens: "07:00"`,
			),
			warns: "config/shift.yaml:4:10: warning: $.spec.open: open moves to hours",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(tc.opts...)

			set, err := reg.Load(t.Context(), configFS(map[string]string{"shift.yaml": tc.file}))
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			require.Error(t, set.Warnings())
			assert.Equal(t, tc.warns, set.Warnings().Error())
		})
	}
}

func TestRegistry_Load_Collector(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[Shift]("Shift", manifest.Version("cafe.jacobcolvin.com/v1"))),
	)

	// The Validate method of the spec warns about the open field of each
	// file, and a close before the open fails the document.
	shift := func(open, closes string) string {
		return stringtest.LinesLF(
			"apiVersion: cafe.jacobcolvin.com/v1",
			"kind: Shift",
			"spec:",
			fmt.Sprintf("  open: %q", open),
			fmt.Sprintf("  close: %q", closes),
		)
	}
	early := configFS(map[string]string{"shift.yaml": shift("05:00", "12:00")})
	wrong := configFS(map[string]string{"shift.yaml": shift("05:00", "04:00")})
	dropAll := manifest.WithWarningFilter(func(*manifest.Problem) bool { return false })

	const warning = "config/shift.yaml:4:9: warning: $.spec.open: opens before six"

	// Each warning of a load wraps a [*manifest.Problem].
	requireProblems := func(t *testing.T, w *niceyaml.Warnings) {
		t.Helper()

		for warning := range w.All() {
			var p *manifest.Problem

			require.ErrorAs(t, warning.Err, &p, warning.Message())
		}
	}

	t.Run("a load that passes delivers its warnings", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		set, err := reg.Load(w.Context(t.Context()), early)
		require.NoError(t, err)
		require.EqualError(t, set.Warnings(), warning)
		require.EqualError(t, w.Err(), warning)
		requireProblems(t, w)
	})

	t.Run("a check delivers its warnings", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		checked, err := reg.Check(w.Context(t.Context()), early)
		require.NoError(t, err)
		require.EqualError(t, checked.Warnings(), warning)
		require.EqualError(t, w.Err(), warning)
	})

	t.Run("a load that fails delivers its warnings", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		_, err := reg.Load(w.Context(t.Context()), wrong)
		require.Error(t, err)
		require.EqualError(t, w.Err(), warning)
		requireProblems(t, w)

		// The report shows the warning once, though both the error and the
		// collector hold it.
		require.EqualError(t, w.Report(err), stringtest.JoinLF(
			"config/shift.yaml: 1 error, 1 warning",
			warning,
			"config/shift.yaml:5:10: $.spec.close: closes at 04:00, before it opens at 05:00",
		))
	})

	t.Run("a filter keeps a warning from the collector", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		_, err := reg.Load(w.Context(t.Context()), early, dropAll)
		require.NoError(t, err)
		require.NoError(t, w.Err())
	})

	t.Run("strict mode keeps a warning from the collector", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		_, err := reg.Load(w.Context(t.Context()), early, manifest.WithWarningsAsErrors(true))
		require.EqualError(t, err, "config/shift.yaml:4:9: $.spec.open: opens before six")
		require.NoError(t, w.Err())
	})

	t.Run("a document that a matcher skips drops the warnings of the match", func(t *testing.T) {
		t.Parallel()

		ignoring := manifest.MustNewRegistry(
			manifest.WithAppName("cafe"),
			manifest.WithKinds(manifest.NewKind[Shift]("Shift", manifest.Version("cafe.jacobcolvin.com/v1"))),
			manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
				doc.Warn(ctx, niceyaml.NewWarning("not a manifest"))

				return true, nil
			})),
		)

		w := niceyaml.NewWarnings()

		set, err := ignoring.Load(w.Context(t.Context()), early)
		require.NoError(t, err)
		require.NoError(t, set.Warnings())
		require.NoError(t, w.Err())
	})

	t.Run("a plan does not deliver its warnings", func(t *testing.T) {
		t.Parallel()

		w := niceyaml.NewWarnings()

		plan, err := reg.PlanMigration(w.Context(t.Context()), early)
		require.NoError(t, err)
		require.EqualError(t, plan.Warnings(), warning)
		require.NoError(t, w.Err())
	})

	// A load inside a hook of a call hands each warning that it keeps to
	// the collector of the call, once and as the load reports it. Each
	// case warns from one check of the load, and that check must not hand
	// its warning to the collector of the call itself.
	t.Run("a load inside a validator", func(t *testing.T) {
		t.Parallel()

		// The validator warns about the open field of the spec of a Shift.
		openWarning := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			n.Warn(ctx, niceyaml.NewWarning("open moves to hours", niceyaml.AtPath(spec.Child("open"))))

			return nil
		})
		shiftKind := func(opts ...manifest.KindOption) manifest.RegistryOption {
			return manifest.WithKinds(manifest.NewKind[Shift]("Shift", opts...))
		}
		v1 := manifest.Version("cafe.jacobcolvin.com/v1")
		late := configFS(map[string]string{"shift.yaml": shift("07:00", "12:00")})
		moved := "config/shift.yaml:4:9: warning: $.spec.open: open moves to hours"

		tcs := map[string]struct {
			opts  []manifest.RegistryOption
			files input.Input
			want  string
		}{
			"the decode of a kind": {
				opts:  []manifest.RegistryOption{shiftKind(v1)},
				files: early,
				want:  warning,
			},
			"a schema": {
				opts: []manifest.RegistryOption{shiftKind(manifest.Version("cafe.jacobcolvin.com/v1",
					manifest.Schema(schema.Embedded([]byte(
						`{"properties": {"spec": {"properties": {"close": {"deprecated": true}}}}}`,
					))),
				))},
				files: late,
				want:  `config/shift.yaml:5:3: warning: $.spec.close~: deprecated field "close"`,
			},
			"an ignore matcher": {
				opts: []manifest.RegistryOption{
					shiftKind(v1),
					manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
						return false, doc.Validate(ctx, openWarning)
					})),
				},
				files: late,
				want:  moved,
			},
			"a claim matcher": {
				opts: []manifest.RegistryOption{shiftKind(
					manifest.Claim(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
						return true, doc.Validate(ctx, openWarning)
					})),
					manifest.Unversioned(),
					v1,
				)},
				files: configFS(map[string]string{"shift.yaml": stringtest.LinesLF("spec:", `  open: "07:00"`)}),
				want:  "config/shift.yaml:2:9: warning: $.spec.open: open moves to hours",
			},
			"an edit of a version": {
				opts: []manifest.RegistryOption{shiftKind(
					manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
					manifest.Version("cafe.jacobcolvin.com/v1",
						manifest.Migrate(spec.Child("open"), func(ctx context.Context, n *edit.Node) error {
							_, err := n.Decode[string](ctx, niceyaml.WithValidator(openWarning))

							return err //nolint:wrapcheck // The load binds the error of an edit.
						}),
					),
				)},
				files: configFS(map[string]string{"shift.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1alpha1",
					"kind: Shift",
					"spec:",
					`  open: "07:00"`,
				)}),
				want: moved,
			},
			"a check": {
				opts: []manifest.RegistryOption{
					shiftKind(v1),
					manifest.WithCheck(func(ctx context.Context, set *manifest.Set) error {
						var errs []error

						for o := range set.All[Shift]() {
							errs = append(errs, o.Current.Validate(ctx, openWarning))
						}

						return errors.Join(errs...)
					}),
				},
				files: late,
				want:  moved,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				opts := append([]manifest.RegistryOption{manifest.WithAppName("cafe")}, tc.opts...)
				reg := manifest.MustNewRegistry(opts...)

				// The function loads the files of the case inside a
				// validator, and returns what the collector of the
				// validator gets.
				loadIn := func(t *testing.T, opts ...manifest.LoadOption) *niceyaml.Warnings {
					t.Helper()

					load := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
						_, err := reg.Load(ctx, tc.files, opts...)

						return err //nolint:wrapcheck // The validator fails with the error of the load.
					})

					w := niceyaml.NewWarnings()
					doc := niceyaml.NewSourceFromString("{}\n", niceyaml.WithName("outer.yaml"))

					err := doc.ValidateDocuments(w.Context(t.Context()), load)
					require.NoError(t, err)

					return w
				}

				w := loadIn(t)
				require.EqualError(t, w.Err(), tc.want)
				requireProblems(t, w)

				w = loadIn(t, dropAll)
				require.NoError(t, w.Err())
			})
		}
	})
}

func TestRegistry_Load_ValidatorPlainWarning(t *testing.T) {
	t.Parallel()

	// The validator warns a plain error at the open field of the spec,
	// which the decode presumes a fault of the document.
	legacy := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		open, err := n.At(spec.Child("open"))
		if err != nil {
			return err //nolint:wrapcheck // The decode binds the error of a validator.
		}

		open.Warn(ctx, errors.New("legacy open"))

		return nil
	})

	reg := manifest.MustNewRegistry(
		manifest.WithAppName("cafe"),
		manifest.WithDecodeOptions(niceyaml.WithValidator(legacy)),
		manifest.WithKinds(manifest.NewKind[Shift]("Shift", manifest.Version("cafe.jacobcolvin.com/v1"))),
	)

	in := configFS(map[string]string{"shift.yaml": stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Shift",
		"spec:",
		`  open: "07:00"`,
	)})

	t.Run("warning", func(t *testing.T) {
		t.Parallel()

		var got []string

		set, err := reg.Load(t.Context(), in, manifest.WithWarningFilter(func(p *manifest.Problem) bool {
			got = append(got, p.Error())

			return true
		}))
		require.NoError(t, err)

		// The Problem holds the message of the check, and the warnings of
		// the set bind it.
		assert.Equal(t, []string{"legacy open"}, got)
		assert.Equal(t, "config/shift.yaml:4:9: warning: $.spec.open: legacy open", set.Warnings().Error())
		assert.True(t, niceyaml.IsInvalid(set.Warnings()))
	})

	t.Run("strict", func(t *testing.T) {
		t.Parallel()

		_, err := reg.Load(t.Context(), in, manifest.WithWarningsAsErrors(true))
		require.EqualError(t, err, "config/shift.yaml:4:9: $.spec.open: legacy open")
		assert.True(t, niceyaml.IsInvalid(err))

		var p *manifest.Problem

		require.ErrorAs(t, err, &p)
		assert.Equal(t, "legacy open", p.Error())
		assert.Equal(t, "Shift", p.Kind)
	})
}

func TestRegistry_Load_LeftOut(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[Shift]("Shift",
			manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
			manifest.Version("cafe.jacobcolvin.com/v1", manifest.Migrate(spec.Child("opens"), rename("open"))),
		)),
	)

	src := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"apiVersion: cafe.jacobcolvin.com/v1alpha1",
			"kind: Shift",
			"spec:",
			`  opens: "18:00"`,
		),
		niceyaml.WithName("hours.yaml"),
	)

	_, err := reg.Load(t.Context(), input.Sources(src))
	require.Error(t, err)
	assert.Equal(t, stringtest.JoinLF(
		"hours.yaml:3:1: $.spec.close: closes at 17:00, before it opens at 18:00",
		"`-- the file leaves out the field that cafe.jacobcolvin.com/v1 names close, so it holds its default",
	),
		firstTwoLines(niceyaml.FormatError(err)))
}

// TypeMeta holds the type fields, as the TypeMeta of Kubernetes does.
type TypeMeta struct {
	APIVersion string `json:"apiVersion,omitzero"`
	Kind       string `json:"kind,omitzero"`
}

// Brew is the Go type of a kind, and declares the type fields through its
// TypeMeta.
type Brew struct {
	TypeMeta `json:",inline"`

	Metadata Metadata `json:"metadata"`
}

// brewSchema returns a closed schema that requires and declares the type
// fields, and admits only version and kind as their values.
func brewSchema(version, kind string) string {
	return fmt.Sprintf(`{
  "type": "object",
  "required": ["apiVersion", "kind"],
  "properties": {
    "apiVersion": {"const": %q},
    "kind": {"const": %q},
    "metadata": {"type": "object"}
  },
  "additionalProperties": false
}`, version, kind)
}

func TestRegistry_Load_TypeFields(t *testing.T) {
	t.Parallel()

	coffee := stringtest.LinesLF("apiVersion: v1", "kind: Coffee", "metadata:", "  name: bryggkaffe")
	brew := stringtest.LinesLF("apiVersion: v2", "kind: Brew", "metadata:", "  name: bryggkaffe")

	// A closed schema that leaves the type fields out.
	closed := `{"type": "object", "properties": {"metadata": {"type": "object"}}, "additionalProperties": false}`

	tcs := map[string]struct {
		// The schemas of v1 and v2, where "" gives the version none.
		v1, v2 string
		doc    string
		decode []niceyaml.DecodeOption
		err    string
	}{
		"current version": {
			doc: brew,
		},
		"older version": {
			doc: coffee,
		},
		"current version in block scalars": {
			// Each type field holds the string that a decode reads.
			doc: stringtest.LinesLF(
				"apiVersion: |-", "  v2", "kind: |-", "  Brew", "metadata:", "  name: bryggkaffe",
			),
		},
		"older version in block scalars": {
			doc: stringtest.LinesLF(
				"apiVersion: |-", "  v1", "kind: |-", "  Coffee", "metadata:", "  name: bryggkaffe",
			),
		},
		"schemas that declare the type fields": {
			v1:  brewSchema("v1", "Coffee"),
			v2:  brewSchema("v2", "Brew"),
			doc: coffee,
		},
		"closed schema that leaves the type fields out": {
			v1:  closed,
			v2:  closed,
			doc: coffee,
		},
		"closed schema and a flow mapping": {
			v2:  closed,
			doc: "{apiVersion: v2, kind: Brew, metadata: {name: bryggkaffe}}\n",
		},
		"closed schema and a flow mapping that ends in the type fields": {
			v2:  closed,
			doc: "{metadata: {name: bryggkaffe}, apiVersion: v2, kind: Brew}\n",
		},
		"closed schema and a document of type fields alone": {
			v2:  closed,
			doc: stringtest.LinesLF("apiVersion: v2", "kind: Brew"),
			// The schema check passes, so the check of the name fails.
			err: stringtest.JoinLF(
				"brew.yaml:1:1: $.metadata.name: name must be a non-empty string",
				"",
				"   1 | apiVersion: v2",
				"     | ^^^^^^^^^^",
				"   2 | kind: Brew",
			),
		},
		"schema that rejects a type field": {
			v2:  brewSchema("v2", "Tea"),
			doc: brew,
			err: stringtest.JoinLF(
				"brew.yaml:2:7: $.kind: value does not match const",
				"",
				"   1 | apiVersion: v2",
				"   2 | kind: Brew",
				"     |       ^^^^",
				"   3 | metadata:",
				"   4 |   name: bryggkaffe",
			),
		},
		"validator that reads a type field": {
			doc: coffee,
			decode: []niceyaml.DecodeOption{niceyaml.WithValidator(niceyaml.ValidatorFunc(
				func(ctx context.Context, n *niceyaml.Node) error {
					kind, err := n.DecodeAt[string](ctx, paths.Doc().Child("kind"))
					if err != nil {
						return err
					}

					if kind != "Brew" {
						return niceyaml.NewError("kind is " + kind)
					}

					return nil
				},
			))},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v1, v2 []manifest.VersionOption

			if tc.v1 != "" {
				v1 = append(v1, manifest.Schema(schema.Embedded([]byte(tc.v1))))
			}

			if tc.v2 != "" {
				v2 = append(v2, manifest.Schema(schema.Embedded([]byte(tc.v2))))
			}

			reg := manifest.MustNewRegistry(
				manifest.WithDecodeOptions(tc.decode...),
				manifest.WithKinds(manifest.NewKind[Brew]("Brew", manifest.NameField(meta.Child("name")),
					manifest.Version("v1", append(v1, manifest.KindName("Coffee"))...),
					manifest.Version("v2", v2...),
				)),
			)

			set, err := reg.Load(t.Context(),
				input.Sources(niceyaml.NewSourceFromString(tc.doc, niceyaml.WithName("brew.yaml"))))
			if tc.err != "" {
				require.Error(t, err)
				assert.Equal(t, tc.err, niceyaml.FormatError(err))

				return
			}

			require.NoError(t, err)

			got, ok := set.Get[Brew]("bryggkaffe")
			require.True(t, ok)
			assert.Equal(t, TypeMeta{APIVersion: "v2", Kind: "Brew"}, got.Value.TypeMeta)
		})
	}
}

func TestRegistry_Load_SchemaTypeFields(t *testing.T) {
	t.Parallel()

	bare := stringtest.LinesLF("apiVersion: v2", "kind: Brew")
	brew := stringtest.LinesLF("apiVersion: v2", "kind: Brew", "metadata:", "  name: bryggkaffe")
	plain := stringtest.LinesLF("metadata:", "  name: bryggkaffe")
	// A document that names its kind without a version.
	kinded := stringtest.LinesLF("kind: Brew", "metadata:", "  name: bryggkaffe")

	// Two documents of the same version in one stream.
	stream := stringtest.LinesLF(
		"apiVersion: v2", "kind: Brew", "metadata:", "  name: bryggkaffe",
		"---",
		"apiVersion: v2", "kind: Brew", "metadata:", "  name: kokekaffe",
	)

	// A schema that reads the kind field inside a branch.
	branch := `{
  "if": {"properties": {"kind": {"const": "Brew"}}, "required": ["kind"]},
  "then": {"required": ["metadata"]}
}`

	// A schema that requires the kind field outside every branch and reads
	// it inside one branch for each kind.
	union := `{
  "required": ["kind"],
  "properties": {"apiVersion": {"type": "string"}},
  "oneOf": [
    {"properties": {"kind": {"const": "Brew"}}, "required": ["metadata"]},
    {"properties": {"kind": {"const": "Tea"}}}
  ]
}`

	// A schema that requires the kind field beside a $ref to common.json.
	requiredOutside := `{
  "$ref": "common.json#/$defs/TypeMeta",
  "required": ["kind"],
  "properties": {"apiVersion": {"type": "string"}}
}`

	// A schema that reads both type fields behind a $ref to common.json.
	outside := `{"allOf": [{"$ref": "common.json#/$defs/TypeMeta"}]}`

	// A closed schema that leaves the type fields out, behind a $ref to
	// common.json.
	closedOutside := `{"$ref": "common.json#/$defs/Closed"}`

	// A closed schema that leaves the type fields out.
	closed := `{"type": "object", "properties": {"metadata": {"type": "object"}}, "additionalProperties": false}`

	// A Draft-07 schema that declares the kind field with a $ref to
	// common.json. Draft-07 ignores each sibling of a $ref.
	declaredOutside := func(def string) string {
		return `{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "properties": {"apiVersion": {"type": "string"}, "kind": {"$ref": "common.json#/$defs/` + def + `"}}
}`
	}

	common := `{"$defs": {
  "Brew": {"const": "Brew"},
  "Tea": {"const": "Tea"},
  "TypeMeta": {
    "required": ["apiVersion", "kind"],
    "properties": {"apiVersion": {"type": "string"}, "kind": {"type": "string"}}
  },
  "Closed": {"type": "object", "properties": {"metadata": {"type": "object"}}, "additionalProperties": false}
}}`

	why := "a branch or a $ref to another document might read it"
	remedy := func(p string) string {
		return "declare " + p + " under properties outside every branch and every such $ref, " +
			"or pass manifest.SchemaTypeFields"
	}

	unsureKind := stringtest.JoinLF(
		"brew.yaml: this program cannot tell whether its schema of Brew v2 reads $.kind",
		"|-- "+why,
		"`-- "+remedy("$.kind"),
	)

	unsureBoth := stringtest.JoinLF(
		"brew.yaml: 2 errors",
		"|-- brew.yaml: this program cannot tell whether its schema of Brew v2 reads $.apiVersion",
		"|   |-- "+why,
		"|   `-- "+remedy("$.apiVersion"),
		"`-- brew.yaml: this program cannot tell whether its schema of Brew v2 reads $.kind",
		"    |-- "+why,
		"    `-- "+remedy("$.kind"),
	)

	// The error of a check that requires both type fields and does not see
	// them. It binds at the root mapping of the document, as the document
	// writes it.
	missingBoth := stringtest.JoinLF(
		"brew.yaml: 2 errors",
		`|-- brew.yaml:1:1: $.apiVersion: missing required property "apiVersion"`,
		"`-- brew.yaml:1:1: $.kind: missing required property \"kind\"",
		"",
		"brew.yaml",
		"   1 | apiVersion: v2",
		`     | ^^^^^^^^^^ missing required property "apiVersion"; missing required property "kind"`,
		"   2 | kind: Brew",
		"   3 | metadata:",
	)

	visible := []manifest.VersionOption{manifest.SchemaTypeFields(true)}
	hidden := []manifest.VersionOption{manifest.SchemaTypeFields(false)}

	tcs := map[string]struct {
		// The schema of v2, and the other options of v2.
		schema  string
		version []manifest.VersionOption
		// The schema belongs to v1 instead, a version that every document
		// of the case leaves behind.
		older bool
		// The schema and the other options belong to the unversioned
		// layout instead, which takes the place of v1.
		unversioned bool
		// The unversioned layout takes the place of v1. It does not have a
		// schema, and the schema belongs to v2.
		layout bool
		// The kind claims each document that holds metadata.
		claim bool
		doc   string
		err   string
		// The error is the fault of the author of the registry.
		author bool
	}{
		"branch without the option": {
			schema: branch,
			doc:    brew,
			err:    unsureKind,
			author: true,
		},
		"branch without the option on a version that the document does not reach": {
			schema: branch,
			older:  true,
			doc:    brew,
		},
		"branch that sees the type fields": {
			schema:  branch,
			version: visible,
			doc:     brew,
		},
		"branch that sees the type fields and fails": {
			schema:  branch,
			version: visible,
			doc:     bare,
			err: stringtest.JoinLF(
				`brew.yaml:1:1: $.metadata: missing required property "metadata"`,
				"",
				"   1 | apiVersion: v2",
				"     | ^^^^^^^^^^",
				"   2 | kind: Brew",
			),
		},
		"branch that hides the type fields": {
			// The condition does not hold without the kind field, so the
			// schema check passes and the check of the name fails.
			schema:  branch,
			version: hidden,
			doc:     bare,
			err: stringtest.JoinLF(
				"brew.yaml:1:1: $.metadata.name: name must be a non-empty string",
				"",
				"   1 | apiVersion: v2",
				"     | ^^^^^^^^^^",
				"   2 | kind: Brew",
			),
		},
		"branch without the option on each document of a stream": {
			schema: branch,
			doc:    stream,
			err: stringtest.JoinLF(
				"brew.yaml: 2 errors",
				"|-- brew.yaml:1: document 1: this program cannot tell whether its schema of Brew v2 reads $.kind",
				"|   |-- "+why,
				"|   `-- "+remedy("$.kind"),
				"`-- brew.yaml:5: document 2: this program cannot tell whether its schema of Brew v2 reads $.kind",
				"    |-- "+why,
				"    `-- "+remedy("$.kind"),
			),
			author: true,
		},
		"branch that sees the type fields on each document of a stream": {
			schema:  branch,
			version: visible,
			doc:     stream,
		},
		"branch on the unversioned layout": {
			// The document does not write the kind field, so the check
			// sees the same lines whether or not the schema reads it.
			schema:      branch,
			unversioned: true,
			doc:         plain,
		},
		"branch on the unversioned layout of a document with a kind": {
			schema:      branch,
			unversioned: true,
			doc:         kinded,
			err: stringtest.JoinLF(
				"brew.yaml: this program cannot tell whether its schema of the unversioned layout of Brew reads $.kind",
				"|-- the document has no apiVersion, so this program reads it as an unversioned Brew",
				"|-- "+why,
				"`-- "+remedy("$.kind"),
			),
			author: true,
		},
		"branch that sees the type fields on the unversioned layout": {
			schema:      branch,
			version:     visible,
			unversioned: true,
			doc:         kinded,
		},
		"branch that sees the type fields on the unversioned layout and fails": {
			schema:      branch,
			version:     visible,
			unversioned: true,
			doc:         "kind: Brew\n",
			err: stringtest.JoinLF(
				`brew.yaml:1:1: $.metadata: missing required property "metadata"`,
				"`-- the document has no apiVersion, so this program reads it as an unversioned Brew",
				"",
				"   1 | kind: Brew",
				"     | ^^^^",
			),
		},
		"branch that hides the type fields on the unversioned layout": {
			schema:      branch,
			version:     hidden,
			unversioned: true,
			doc:         kinded,
		},
		"closed schema behind a $ref on the unversioned layout of a document with a kind": {
			schema:      closedOutside,
			unversioned: true,
			doc:         kinded,
			err: stringtest.JoinLF(
				"brew.yaml: this program cannot tell whether its schema of the unversioned layout of Brew reads $.kind",
				"|-- the document has no apiVersion, so this program reads it as an unversioned Brew",
				"|-- "+why,
				"`-- "+remedy("$.kind"),
			),
			author: true,
		},
		"required outside the branches that read it without the option": {
			schema: union,
			doc:    brew,
			err:    unsureKind,
			author: true,
		},
		"required outside the branches that see the type fields": {
			schema:  union,
			version: visible,
			doc:     brew,
		},
		"required beside a $ref to another document without the option": {
			schema: requiredOutside,
			doc:    brew,
			err:    unsureKind,
			author: true,
		},
		"required beside a $ref to another document that sees the type fields": {
			schema:  requiredOutside,
			version: visible,
			doc:     brew,
		},
		"$ref to another document without the option": {
			schema: outside,
			doc:    brew,
			err:    unsureBoth,
			author: true,
		},
		"$ref to another document that sees the type fields": {
			schema:  outside,
			version: visible,
			doc:     brew,
		},
		"$ref to another document that hides the type fields": {
			schema:  outside,
			version: hidden,
			doc:     brew,
			err:     missingBoth,
		},
		"declared with a $ref to another document under Draft-07": {
			schema: declaredOutside("Brew"),
			doc:    brew,
		},
		"declared with a $ref to another document under Draft-07 and fails": {
			schema: declaredOutside("Tea"),
			doc:    brew,
			err: stringtest.JoinLF(
				"brew.yaml:2:7: $.kind: value does not match const",
				"",
				"   1 | apiVersion: v2",
				"   2 | kind: Brew",
				"     |       ^^^^",
				"   3 | metadata:",
				"   4 |   name: bryggkaffe",
			),
		},
		"closed schema behind a $ref without the option": {
			schema: closedOutside,
			doc:    brew,
			err:    unsureBoth,
			author: true,
		},
		"closed schema behind a $ref on the unversioned layout": {
			schema:      closedOutside,
			unversioned: true,
			doc:         plain,
		},
		"closed schema behind a $ref that hides the type fields": {
			schema:  closedOutside,
			version: hidden,
			doc:     brew,
		},
		"closed schema that sees the type fields": {
			schema:  closed,
			version: visible,
			doc:     brew,
			err: stringtest.JoinLF(
				"brew.yaml: 2 errors",
				"|-- brew.yaml:1:1: $.apiVersion~: value is not allowed",
				"`-- brew.yaml:2:1: $.kind~: value is not allowed",
				"",
				"brew.yaml",
				"   1 | apiVersion: v2",
				"     | ^^^^^^^^^^ value is not allowed",
				"   2 | kind: Brew",
				"     | ^^^^ value is not allowed",
				"   3 | metadata:",
				"   4 |   name: bryggkaffe",
			),
		},
		"declared schema that hides the type fields": {
			schema:  brewSchema("v2", "Tea"),
			version: hidden,
			doc:     brew,
			err:     missingBoth,
		},
		"older document on the way through the version": {
			schema: branch,
			doc:    stringtest.LinesLF("apiVersion: v1", "kind: Coffee", "metadata:", "  name: bryggkaffe"),
			err:    unsureKind,
			author: true,
		},
		"branch without the option on a claimed document without a kind": {
			// Only the unversioned layout passes a document that does not
			// write the field.
			schema: branch,
			claim:  true,
			doc:    stringtest.LinesLF("apiVersion: v2", "metadata:", "  name: bryggkaffe"),
			err: stringtest.JoinLF(
				"brew.yaml: this program cannot tell whether its schema of Brew v2 reads $.kind",
				"|-- the document has no kind, so this program reads it as a Brew",
				"|-- "+why,
				"`-- "+remedy("$.kind"),
			),
			author: true,
		},
		"unversioned document on the way through the version": {
			schema: branch,
			layout: true,
			doc:    plain,
			err: stringtest.JoinLF(
				"brew.yaml: this program cannot tell whether its schema of Brew v2 reads $.kind",
				"|-- the document has no apiVersion and no kind, so this program reads it as an unversioned Brew",
				"|-- "+why,
				"`-- "+remedy("$.kind"),
			),
			author: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{
				"schema.json": {Data: []byte(tc.schema)},
				"common.json": {Data: []byte(common)},
			}

			sch := manifest.Schema(schema.FileFS(fsys, "schema.json"))

			v1 := manifest.Version("v1", manifest.KindName("Coffee"))
			v2 := tc.version

			if tc.layout {
				v1 = manifest.Unversioned()
			}

			switch {
			case tc.unversioned:
				v1, v2 = manifest.Unversioned(append([]manifest.VersionOption{sch}, v2...)...), nil

			case tc.older:
				v1 = manifest.Version("v1", manifest.KindName("Coffee"), sch)

			default:
				v2 = append([]manifest.VersionOption{sch}, v2...)
			}

			kind := []manifest.KindOption{manifest.NameField(meta.Child("name")), v1, manifest.Version("v2", v2...)}
			if tc.claim {
				kind = append(kind, manifest.Claim(matcher.Exists(meta)))
			}

			reg := manifest.MustNewRegistry(
				manifest.WithKinds(manifest.NewKind[Brew]("Brew", kind...)),
			)

			// The second load reads the type fields of the schema from the
			// cache of the registry, and must class them as the first did.
			for range 2 {
				set, err := reg.Load(t.Context(),
					input.Sources(niceyaml.NewSourceFromString(tc.doc, niceyaml.WithName("brew.yaml"))))
				if tc.err == "" {
					require.NoError(t, err)

					_, ok := set.Get[Brew]("bryggkaffe")
					require.True(t, ok)

					continue
				}

				require.Error(t, err)
				assert.Nil(t, set)
				assert.Equal(t, tc.err, niceyaml.FormatError(err))
				assert.Equal(t, !tc.author, niceyaml.IsInvalid(err))

				if tc.author {
					require.ErrorIs(t, err, manifest.ErrSchemaTypeField)
				} else {
					require.NotErrorIs(t, err, manifest.ErrSchemaTypeField)
				}
			}
		})
	}
}

// Roster is a kind whose schema is closed and does not declare the type
// fields.
type Roster struct {
	Tmpl map[string]any `json:"tmpl,omitzero"`
	Meta Metadata       `json:"meta,omitzero"`
	Spec ShiftSpec      `json:"spec,omitzero"`
}

func TestRegistry_Load_HiddenTypeFields(t *testing.T) {
	t.Parallel()

	// A closed schema that declares neither type field, wherever the
	// registry reads them.
	closed := `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "tmpl": {"type": "object"},
    "meta": {
      "type": "object",
      "additionalProperties": false,
      "properties": {"name": {"type": "string"}}
    },
    "spec": {
      "type": "object",
      "additionalProperties": false,
      "properties": {"open": {"type": "string"}, "close": {"type": "string"}}
    }
  }
}`

	meta := paths.Doc().Child("meta")
	nested := []manifest.RegistryOption{
		manifest.WithVersionField(meta.Child("version")),
		manifest.WithKindField(meta.Child("kind")),
	}

	tcs := map[string]struct {
		opts []manifest.RegistryOption
		doc  string
		err  string
	}{
		"anchor on the kind field": {
			doc: stringtest.LinesLF(
				"apiVersion: v2",
				"kind: &k Roster",
				"spec:",
				`  open: "07:00"`,
				"  close: *k",
			),
		},
		"mapping that holds only the type fields": {
			opts: nested,
			doc: stringtest.LinesLF(
				"meta:",
				"  version: v2",
				"  kind: Roster",
				"spec:",
				`  open: "07:00"`,
			),
		},
		"flow mapping that holds only the type fields": {
			opts: nested,
			doc: stringtest.LinesLF(
				"meta: {version: v2, kind: Roster}",
				"spec:",
				`  open: "07:00"`,
			),
		},
		"root mapping that holds only the type fields": {
			doc: stringtest.LinesLF("apiVersion: v2", "kind: Roster"),
		},
		"merge key before the kind field": {
			doc: stringtest.LinesLF(
				"tmpl: &t",
				"  kind: Template",
				"<<: *t",
				"apiVersion: v2",
				"kind: Roster",
				"spec:",
				`  open: "07:00"`,
			),
		},
		"violation beside the hidden type fields": {
			opts: nested,
			doc: stringtest.LinesLF(
				"meta:",
				"  version: v2",
				"  kind: Roster",
				"spec:",
				"  open: 7",
			),
			err: stringtest.JoinLF(
				`roster.yaml:5:9: $.spec.open: expected "string", got "integer"`,
				"",
				"   3 |   kind: Roster",
				"   4 | spec:",
				"   5 |   open: 7",
				"     |         ^",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(append(slices.Clone(tc.opts),
				manifest.WithKinds(manifest.NewKind[Roster]("Roster",
					manifest.Version("v2", manifest.Schema(schema.Embedded([]byte(closed)))))),
			)...)

			_, err := reg.Load(t.Context(),
				input.Sources(niceyaml.NewSourceFromString(tc.doc, niceyaml.WithName("roster.yaml"))))
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, schema.ErrViolation)
			assert.Equal(t, tc.err, niceyaml.FormatError(err))
		})
	}
}

func TestRegistry_Load_MergedTypeFields(t *testing.T) {
	t.Parallel()

	// The type fields of the document come after the merge key, so they
	// hide each type field that the merge key brings in.
	typeFields := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Cafe",
		"metadata:",
		"  name: yamull",
	)

	tcs := map[string]struct {
		doc  string
		ref  string
		mode *niceyaml.UnknownFieldsMode
		want Cafe
		err  string
	}{
		"reference document that writes the kind": {
			doc:  "<<: *b\n" + typeFields,
			ref:  "base: &b {kind: Hours, spec: {seats: 2}}\n",
			want: Cafe{Metadata: Metadata{Name: "yamull"}, Spec: CafeSpec{Seats: 2}},
		},
		"reference document that writes the version": {
			doc:  "<<: *b\n" + typeFields,
			ref:  "base: &b {apiVersion: v0, spec: {seats: 2}}\n",
			want: Cafe{Metadata: Metadata{Name: "yamull"}, Spec: CafeSpec{Seats: 2}},
		},
		"merge key of a reference document that brings in the kind": {
			doc:  "<<: *b\n" + typeFields,
			ref:  stringtest.LinesLF("hours: &h {kind: Hours}", "base: &b {<<: *h, spec: {seats: 2}}"),
			want: Cafe{Metadata: Metadata{Name: "yamull"}, Spec: CafeSpec{Seats: 2}},
		},
		"reference document that writes the kind under the warn mode": {
			doc:  "<<: *b\n" + typeFields,
			ref:  "base: &b {kind: Hours, spec: {seats: 2}}\n",
			mode: new(niceyaml.UnknownFieldsWarn),
			want: Cafe{Metadata: Metadata{Name: "yamull"}, Spec: CafeSpec{Seats: 2}},
		},
		"mapping of the document that writes the kind": {
			doc:  "<<: {kind: Hours, spec: {seats: 2}}\n" + typeFields,
			want: Cafe{Metadata: Metadata{Name: "yamull"}, Spec: CafeSpec{Seats: 2}},
		},
		"anchored mapping that another alias reads": {
			// The labels read the anchor as the document writes it, with
			// the kind.
			doc:  "<<: &extra {kind: Hours}\n" + typeFields + "  labels: *extra\n",
			want: Cafe{Metadata: Metadata{Name: "yamull", Labels: map[string]string{"kind": "Hours"}}},
		},
		// The decode leaves out the kind that the merge key brings in, but
		// the labels read the anchor on it.
		"anchor on the kind that a merge key brings in": {
			doc: "<<: {kind: &k Hours, spec: {seats: 2}}\n" + typeFields + "  labels: {a: *k}\n",
			want: Cafe{
				Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "Hours"}},
				Spec:     CafeSpec{Seats: 2},
			},
		},
		"anchor on the kind that a merge key brings in under the warn mode": {
			doc:  "<<: {kind: &k Hours, spec: {seats: 2}}\n" + typeFields + "  labels: {a: *k}\n",
			mode: new(niceyaml.UnknownFieldsWarn),
			want: Cafe{
				Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "Hours"}},
				Spec:     CafeSpec{Seats: 2},
			},
		},
		// The merged anchor reads an anchor that the document writes
		// before it.
		"merged anchor that reads an earlier anchor": {
			doc: stringtest.LinesLF(
				"metadata:",
				"  name: yamull",
				"  labels: {a: &z '5'}",
				"<<: &a {kind: Hours, spec: {currency: *z}}",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
			),
			want: Cafe{
				Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "5"}},
				Spec:     CafeSpec{Currency: "5"},
			},
		},
		"merged anchor that reads an earlier anchor under the warn mode": {
			doc: stringtest.LinesLF(
				"metadata:",
				"  name: yamull",
				"  labels: {a: &z '5'}",
				"<<: &a {kind: Hours, spec: {currency: *z}}",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
			),
			mode: new(niceyaml.UnknownFieldsWarn),
			want: Cafe{
				Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "5"}},
				Spec:     CafeSpec{Currency: "5"},
			},
		},
		// The decode leaves out the kind of the document, but the labels
		// read the anchor on it.
		"anchor on the kind of the document": {
			doc: stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: &k Cafe",
				"metadata:",
				"  name: yamull",
				"  labels: {a: *k}",
			),
			want: Cafe{Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "Cafe"}}},
		},
		"anchor on the kind of the document under the warn mode": {
			doc: stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: &k Cafe",
				"metadata:",
				"  name: yamull",
				"  labels: {a: *k}",
			),
			mode: new(niceyaml.UnknownFieldsWarn),
			want: Cafe{Metadata: Metadata{Name: "yamull", Labels: map[string]string{"a": "Cafe"}}},
		},
		"unknown field of a reference document": {
			doc: "<<: *b\n" + typeFields,
			ref: "base: &b {kind: Hours, seat: 2}\n",
			err: stringtest.JoinLF(
				`config/cafe.yaml:1:5: $.seat~: unknown field "seat"`,
				"",
				"   1 | <<: *b",
				"     |     ^",
				"   2 | apiVersion: cafe.jacobcolvin.com/v1",
				"   3 | kind: Cafe",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []manifest.RegistryOption

			if tc.mode != nil {
				opts = append(opts, manifest.WithDecodeOptions(niceyaml.WithUnknownFields(*tc.mode)))
			}

			var in []input.Option

			if tc.ref != "" {
				ref := niceyaml.NewSourceFromString(tc.ref)
				in = append(in, input.WithSourceOptions(niceyaml.WithReferences(ref)))
			}

			set, err := manifest.MustNewRegistry(cafeOptions(opts...)...).Load(t.Context(),
				configFS(map[string]string{"cafe.yaml": tc.doc}, in...))
			if tc.err != "" {
				require.Error(t, err)
				assert.Equal(t, tc.err, niceyaml.FormatError(err))
				require.ErrorIs(t, err, niceyaml.ErrUnknownField)

				return
			}

			require.NoError(t, err)
			require.NoError(t, set.Warnings())

			got, ok := set.Get[Cafe]("yamull")
			require.True(t, ok)
			assert.Equal(t, tc.want, got.Value)
		})
	}
}

func TestRegistry_Load_DefaultsReferenceMerge(t *testing.T) {
	t.Parallel()

	// The metadata of a config, which holds its version beside fields that
	// the Go type declares.
	type configMeta struct {
		Name string `yaml:"name"`
		Size string `yaml:"size"`
	}

	type config struct {
		Meta *configMeta `yaml:"meta"`
	}

	reg := manifest.MustNewRegistry(
		manifest.WithVersionOnly(paths.Doc().Child("meta", "version")),
		manifest.WithKinds(manifest.NewKind[config]("Config", manifest.Singleton(), manifest.Version("1"))),
		manifest.WithDecodeOptions(
			niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(m *configMeta) { m.Size = "M" })),
		),
	)

	ref := niceyaml.NewSourceFromString("base: &base {size: L}\n")

	// The decoder creates the metadata from zero, so it decodes again from
	// its defaults. That decode reads the mapping without the version,
	// which the Go type does not declare, as the decoder read it.
	set, err := reg.Load(t.Context(), configFS(map[string]string{
		"app.yaml": stringtest.LinesLF("meta:", "  <<: *base", "  version: 1", "  name: app"),
	}, input.WithSourceOptions(niceyaml.WithReferences(ref))))
	require.NoError(t, err)

	got, ok := set.One[config]()
	require.True(t, ok)
	assert.Equal(t, &configMeta{Name: "app", Size: "L"}, got.Value.Meta)
}

// selfMeta is metadata that decodes itself into a type without the version
// field, which the load admits as a known key.
type selfMeta struct {
	Name string `yaml:"name"`
	Size string `yaml:"size"`
}

func (m *selfMeta) UnmarshalYAML(unmarshal func(any) error) error {
	type fields selfMeta

	return unmarshal((*fields)(m))
}

func TestRegistry_Load_DefaultsBelowTypeField(t *testing.T) {
	t.Parallel()

	type config struct {
		Meta *selfMeta `yaml:"meta"`
	}

	reg := manifest.MustNewRegistry(
		manifest.WithVersionOnly(paths.Doc().Child("meta", "version")),
		manifest.WithKinds(manifest.NewKind[config]("Config", manifest.Singleton(), manifest.Version("1"))),
		manifest.WithDecodeOptions(
			niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(m *selfMeta) { m.Size = "M" })),
		),
	)

	// The decoder creates the metadata from zero, so it decodes again from
	// its defaults. That decode reads the mapping without the version, as
	// the decoder read it, so the unmarshaler does not reject the version.
	set, err := reg.Load(t.Context(), configFS(map[string]string{
		"app.yaml": stringtest.LinesLF("meta:", "  version: 1", "  name: app"),
	}))
	require.NoError(t, err)

	got, ok := set.One[config]()
	require.True(t, ok)
	assert.Equal(t, &selfMeta{Name: "app", Size: "M"}, got.Value.Meta)
}

// cafeFields holds the fields of a Cafe, for an unmarshaler of Cafe that
// decodes it field by field.
type cafeFields Cafe

// brewFields holds the fields of a Brew, for an unmarshaler of Brew that
// decodes it field by field.
type brewFields Brew

// metadataFields holds the fields of a Metadata, for an unmarshaler of
// Metadata that decodes it field by field.
type metadataFields Metadata

// jsonCafe is the Go type of a kind that reads its JSON through a method
// of its own, which rejects unknown fields.
type jsonCafe Cafe

// UnmarshalJSON decodes c from data field by field, and rejects each key
// that no field reads.
func (c *jsonCafe) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var f cafeFields

	err := dec.Decode(&f)
	if err != nil {
		return fmt.Errorf("decode cafe: %w", err)
	}

	*c = jsonCafe(f)

	return nil
}

// inlineCafe is the Go type of a kind that holds a Cafe inline.
type inlineCafe struct {
	Cafe Cafe `yaml:",inline"`
}

func TestRegistry_Load_SelfDecodingTypes(t *testing.T) {
	t.Parallel()

	yamull := Metadata{Name: "yamull"}
	named := manifest.NameField(meta.Child("name"))

	tcs := map[string]struct {
		// The options of the registry, whose unmarshaler counts each of
		// its calls in calls. The registry holds one kind, of version v1.
		opts func(calls *atomic.Int32) []manifest.RegistryOption
		// The value of the manifest, when the load succeeds.
		want any
		// The error of the load.
		err string
		// The name of the kind.
		kind string
		// The calls that the load makes to the unmarshaler of opts.
		calls int32
	}{
		"custom unmarshaler of the kind": {
			kind: "Cafe",
			opts: func(calls *atomic.Int32) []manifest.RegistryOption {
				return []manifest.RegistryOption{
					manifest.WithTypeRules(niceyaml.CustomUnmarshaler(
						func(_ context.Context, c *Cafe, decode func(any) error) error {
							calls.Add(1)

							var f cafeFields

							err := decode(&f)
							*c = Cafe(f)

							return err
						},
					)),
					manifest.WithKinds(manifest.NewKind[Cafe]("Cafe", named, manifest.Version("v1"))),
				}
			},
			// The decode function admits the type fields, although Cafe
			// does not have a field for them.
			want:  Cafe{Metadata: yamull},
			calls: 1,
		},
		"custom unmarshaler of a kind that declares the type fields": {
			kind: "Brew",
			opts: func(calls *atomic.Int32) []manifest.RegistryOption {
				return []manifest.RegistryOption{
					manifest.WithTypeRules(niceyaml.CustomUnmarshaler(
						func(_ context.Context, b *Brew, decode func(any) error) error {
							calls.Add(1)

							var f brewFields

							err := decode(&f)
							*b = Brew(f)

							return err
						},
					)),
					manifest.WithKinds(manifest.NewKind[Brew]("Brew", named, manifest.Version("v1"))),
				}
			},
			// The unmarshaler sees the type fields.
			want:  Brew{TypeMeta: TypeMeta{APIVersion: "v1", Kind: "Brew"}, Metadata: yamull},
			calls: 1,
		},
		"custom unmarshaler below the kind": {
			kind: "Brew",
			opts: func(calls *atomic.Int32) []manifest.RegistryOption {
				return []manifest.RegistryOption{
					manifest.WithTypeRules(niceyaml.CustomUnmarshaler(
						func(_ context.Context, m *Metadata, decode func(any) error) error {
							calls.Add(1)

							var f metadataFields

							err := decode(&f)
							*m = Metadata(f)

							return err
						},
					)),
					manifest.WithKinds(manifest.NewKind[Brew]("Brew", named, manifest.Version("v1"))),
				}
			},
			want:  Brew{TypeMeta: TypeMeta{APIVersion: "v1", Kind: "Brew"}, Metadata: yamull},
			calls: 1,
		},
		"custom unmarshaler of an inline field of the kind": {
			kind: "Cafe",
			opts: func(calls *atomic.Int32) []manifest.RegistryOption {
				return []manifest.RegistryOption{
					manifest.WithTypeRules(niceyaml.CustomUnmarshaler(
						func(_ context.Context, c *Cafe, decode func(any) error) error {
							calls.Add(1)

							var f cafeFields

							err := decode(&f)
							*c = Cafe(f)

							return err
						},
					)),
					manifest.WithKinds(manifest.NewKind[inlineCafe]("Cafe", named, manifest.Version("v1"))),
				}
			},
			// The load checks the keys of the mapping of an inline field,
			// so it admits the type fields that Cafe does not declare.
			want:  inlineCafe{Cafe: Cafe{Metadata: yamull}},
			calls: 1,
		},
		"JSON unmarshaler of the kind": {
			kind: "Cafe",
			opts: func(*atomic.Int32) []manifest.RegistryOption {
				return []manifest.RegistryOption{
					manifest.WithTypeRules(niceyaml.JSONUnmarshalers(true)),
					manifest.WithKinds(manifest.NewKind[jsonCafe]("Cafe", named, manifest.Version("v1"))),
				}
			},
			// The UnmarshalJSON method of jsonCafe rejects the type
			// fields.
			err: `cafe.yaml:1:1: $: decode cafe: json: unknown field "apiVersion"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32

			reg := manifest.MustNewRegistry(tc.opts(&calls)...)

			doc := stringtest.LinesLF("apiVersion: v1", "kind: "+tc.kind, "metadata:", "  name: yamull")

			set, err := reg.Load(t.Context(),
				input.Sources(niceyaml.NewSourceFromString(doc, niceyaml.WithName("cafe.yaml"))))
			assert.Equal(t, tc.calls, calls.Load())

			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)

			var got []any

			for o := range set.Objects() {
				got = append(got, o.Value)
			}

			assert.Equal(t, []any{tc.want}, got)
		})
	}
}

func TestRegistry_Load_NestedTypeField(t *testing.T) {
	t.Parallel()

	doc := stringtest.LinesLF("apiVersion: v1", "metadata:", "  kind: Cafe", "  name: yamull")

	tcs := map[string]struct {
		schema string
		err    string
	}{
		"schema that declares the type field": {
			schema: `{"properties": {"metadata": {
  "required": ["kind"],
  "properties": {"kind": {"const": "Cafe"}, "name": {"type": "string"}},
  "additionalProperties": false}}}`,
		},
		"closed schema that leaves the type field out": {
			schema: `{"properties": {"metadata": {
  "properties": {"name": {"type": "string"}},
  "additionalProperties": false}}}`,
		},
		"schema that rejects the type field": {
			schema: `{"properties": {"metadata": {"properties": {"kind": {"const": "Bar"}}}}}`,
			err:    "cafe.yaml:3:9: $.metadata.kind: value does not match const",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(
				manifest.WithKindField(meta.Child("kind")),
				manifest.WithKinds(manifest.NewKind[Cafe]("Cafe", manifest.NameField(meta.Child("name")),
					manifest.Version("v1", manifest.Schema(schema.Embedded([]byte(tc.schema)))),
				)),
			)

			set, err := reg.Load(t.Context(),
				input.Sources(niceyaml.NewSourceFromString(doc, niceyaml.WithName("cafe.yaml"))))
			if tc.err != "" {
				require.Error(t, err)
				assert.Equal(t, tc.err, firstLine(niceyaml.FormatError(err)))

				return
			}

			require.NoError(t, err)

			_, ok := set.Get[Cafe]("yamull")
			assert.True(t, ok)
		})
	}
}

func TestRegistry_Load_VersionText(t *testing.T) {
	t.Parallel()

	// The versions name each reading of the numbers below, so a load that
	// reads a number as go-yaml's decoder prints it picks another version.
	reg := manifest.MustNewRegistry(
		manifest.WithKinds(manifest.NewKind[map[string]any]("Cafe",
			manifest.Version("1.0"), manifest.Version("1.1"), manifest.Version("1.10"), manifest.Version("v1"),
			manifest.Version("16"), manifest.Version("0x10"), manifest.Version("8"), manifest.Version("010"),
			manifest.Version("1"), manifest.Version("null"), manifest.Version("~"),
		)),
	)

	tcs := map[string]struct {
		version string
		// The version that the document loads at, or the error of the
		// load.
		want, err string
	}{
		"plain text":                {version: "v1", want: "v1"},
		"plain integer":             {version: "16", want: "16"},
		"double-quoted float":       {version: `"1.10"`, want: "1.10"},
		"single-quoted hex integer": {version: "'0x10'", want: "0x10"},
		"block scalar":              {version: "|-\n  1.10", want: "1.10"},
		"quoted null word":          {version: `"null"`, want: "null"},
		"quoted tilde":              {version: `"~"`, want: "~"},
		"plain float with a zero": {
			version: "1.10",
			err:     `c.yaml:2:13: $.apiVersion: go-yaml's decoder reads 1.10 as "1.1"; write "1.10"`,
		},
		"plain float": {
			version: "1.0",
			err:     `c.yaml:2:13: $.apiVersion: go-yaml's decoder reads 1.0 as "1"; write "1.0"`,
		},
		"plain hex integer": {
			version: "0x10",
			err:     `c.yaml:2:13: $.apiVersion: go-yaml's decoder reads 0x10 as "16"; write "0x10"`,
		},
		"plain octal integer": {
			version: "010",
			err:     `c.yaml:2:13: $.apiVersion: go-yaml's decoder reads 010 as "8"; write "010"`,
		},
		"plain infinity": {
			version: ".inf",
			err:     `c.yaml:2:13: $.apiVersion: go-yaml's decoder reads .inf as "+Inf"; write ".inf"`,
		},
		"float under a string tag":    {version: "!!str 1.0", want: "1.0"},
		"anchored float under a tag":  {version: "&v !!str 1.0", want: "1.0"},
		"plain null":                  {version: "null", err: "c.yaml:1:1: missing apiVersion"},
		"plain tilde":                 {version: "~", err: "c.yaml:1:1: missing apiVersion"},
		"double-quoted string escape": {version: `"v\x31"`, want: "v1"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := stringtest.LinesLF("kind: Cafe", "apiVersion: "+tc.version)

			set, err := reg.Load(
				t.Context(),
				input.Sources(niceyaml.NewSourceFromString(text, niceyaml.WithName("c.yaml"))),
			)
			if tc.err != "" {
				require.Error(t, err)
				assert.Equal(t, tc.err, err.Error())
				require.ErrorIs(t, err, manifest.ErrMissingTypeField)
				require.NotErrorIs(t, err, manifest.ErrUnknownVersion)
				assert.True(t, niceyaml.IsInvalid(err))

				return
			}

			require.NoError(t, err)

			var got []string

			for o := range set.Objects() {
				got = append(got, o.Version)
			}

			assert.Equal(t, []string{tc.want}, got)
		})
	}
}

func TestRegistry_Load_Encoding(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)

	// NotUTF8 returns the error of a file in the encoding enc.
	notUTF8 := func(enc string) string {
		return stringtest.JoinLF("config/cafe.yaml: file is "+enc+", not UTF-8", "`-- save the file as UTF-8")
	}

	tcs := map[string]struct {
		text string
		err  string
	}{
		"utf-8": {
			text: cafeDoc,
		},
		"utf-8 with a byte order mark": {
			text: "\ufeff" + cafeDoc,
		},
		"latin-1 byte": {
			text: stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"metadata:",
				"  name: sm\xf6rg\xe5s",
			),
			err: stringtest.JoinLF(
				"config/cafe.yaml:4:11: byte 0xf6 is not UTF-8",
				"`-- save the file as UTF-8",
				"",
				"   2 | kind: Cafe",
				"   3 | metadata:",
				"   4 |   name: sm\ufffdrg\ufffds",
				"     |           ^",
			),
		},
		"utf-16 byte order mark": {
			text: "\xff\xfea\x00:\x00",
			err:  notUTF8("UTF-16"),
		},
		"utf-16 without a byte order mark": {
			text: "\x00a\x00:",
			err:  notUTF8("UTF-16"),
		},
		"utf-32 byte order mark": {
			text: "\xff\xfe\x00\x00a\x00\x00\x00",
			err:  notUTF8("UTF-32"),
		},
		"utf-32 without a byte order mark": {
			text: "a\x00\x00\x00",
			err:  notUTF8("UTF-32"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := reg.Load(t.Context(), configFS(map[string]string{"cafe.yaml": tc.text}),
				manifest.WithSetChecks(false))
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, manifest.ErrEncoding)
			assert.True(t, niceyaml.IsInvalid(err))
			assert.Equal(t, tc.err, niceyaml.FormatError(err))
		})
	}
}

func TestRegistry_Load_EncodingOfEachInput(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)

	latin1 := stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1",
		"kind: Cafe",
		"metadata:",
		"  name: sm\xf6rg\xe5s",
	)

	tcs := map[string]struct {
		in   func(t *testing.T) input.Input
		is   error
		want string
	}{
		"file on disk": {
			in: func(t *testing.T) input.Input {
				t.Helper()

				return input.Path(yamltest.WriteFile(t, t.TempDir(), "cafe.yaml", latin1))
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- save the file as UTF-8"),
		},
		"file of a file system": {
			in: func(*testing.T) input.Input {
				return configFS(map[string]string{"cafe.yaml": latin1})
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("config/cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- save the file as UTF-8"),
		},
		"reader": {
			in: func(*testing.T) input.Input {
				return input.Reader("cafe.yaml", strings.NewReader(latin1))
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- encode the text as UTF-8"),
		},
		"reader with a file path": {
			in: func(*testing.T) input.Input {
				return input.Reader("cafe.yaml", strings.NewReader(latin1),
					input.WithSourceOptions(niceyaml.WithFilePath("cafe.yaml")))
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- save the file as UTF-8"),
		},
		"source": {
			in: func(*testing.T) input.Input {
				return input.Sources(niceyaml.NewSourceFromString(latin1, niceyaml.WithName("cafe.yaml")))
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- encode the text as UTF-8"),
		},
		"source of a file": {
			in: func(t *testing.T) input.Input {
				t.Helper()

				src, err := niceyaml.NewSourceFromFile(yamltest.WriteFile(t, t.TempDir(), "cafe.yaml", latin1))
				require.NoError(t, err)

				return input.Sources(src)
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml:4:11: byte 0xf6 is not UTF-8", "`-- save the file as UTF-8"),
		},
		"utf-16 source": {
			in: func(*testing.T) input.Input {
				return input.Sources(niceyaml.NewSourceFromString("\xff\xfea\x00:\x00",
					niceyaml.WithName("cafe.yaml")))
			},
			is:   manifest.ErrEncoding,
			want: stringtest.JoinLF("cafe.yaml: text is UTF-16, not UTF-8", "`-- encode the text as UTF-8"),
		},
		"source past its byte limit": {
			in: func(*testing.T) input.Input {
				return input.Sources(niceyaml.NewSourceFromString(latin1,
					niceyaml.WithName("big.yaml"), niceyaml.WithByteLimit(10)))
			},
			is:   niceyaml.ErrLimit,
			want: "big.yaml: file is larger than 10 bytes",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := reg.Load(t.Context(), tc.in(t), manifest.WithSetChecks(false))
			require.ErrorIs(t, err, tc.is)
			assert.True(t, niceyaml.IsInvalid(err))
			assert.Contains(t, filepath.ToSlash(niceyaml.FormatError(err)), tc.want)
		})
	}
}

func TestWithSkips(t *testing.T) {
	t.Parallel()

	skip := func(index int, places ...int) manifest.Skip {
		return manifest.Skip{File: "config/a.yaml", Edit: editID(index), Places: places}
	}

	tcs := map[string]struct {
		want string
		// The title of the edit of the hosts, which the last call names,
		// or "none" for an edit that does not make a call.
		title   string
		skips   []manifest.Skip
		skipped []bool
		blocked bool
	}{
		"no skip": {
			want:    "version: \"2\"\nlisten: 80\nhosts: [aa, bb, cc]\n",
			skipped: []bool{false, false, false, false},
		},
		"an edit": {
			skips:   []manifest.Skip{skip(2)},
			want:    "version: \"2\"\nlisten: 80\ndebug: true\nhosts: [aa, bb, cc]\n",
			skipped: []bool{false, true, false, false},
		},
		"places of an edit": {
			skips:   []manifest.Skip{skip(3, 0, 2)},
			title:   "Double b",
			want:    "version: \"2\"\nlisten: 80\nhosts: [a, bb, c]\n",
			skipped: []bool{false, false, false, false},
		},
		"places of an edit in two skips": {
			skips:   []manifest.Skip{skip(3, 0), skip(3, 1)},
			want:    "version: \"2\"\nlisten: 80\nhosts: [a, b, cc]\n",
			skipped: []bool{false, false, false, false},
		},
		"every place of an edit": {
			skips:   []manifest.Skip{skip(3, 0, 1, 2)},
			title:   "none",
			want:    "version: \"2\"\nlisten: 80\nhosts: [a, b, c]\n",
			skipped: []bool{false, false, false, false},
		},
		"an edit and places of it": {
			skips:   []manifest.Skip{skip(3, 0), skip(3)},
			want:    "version: \"2\"\nlisten: 80\nhosts: [a, b, c]\n",
			skipped: []bool{false, false, true, false},
		},
		"an edit that the schema needs": {
			skips:   []manifest.Skip{skip(1)},
			skipped: []bool{true, false, false, false},
			blocked: true,
		},
		"another file": {
			skips:   []manifest.Skip{{File: "config/b.yaml", Edit: editID(1)}},
			want:    "version: \"2\"\nlisten: 80\nhosts: [aa, bb, cc]\n",
			skipped: []bool{false, false, false, false},
		},
		"another document": {
			skips:   []manifest.Skip{{File: "config/a.yaml", Document: 1, Edit: editID(1)}},
			want:    "version: \"2\"\nlisten: 80\nhosts: [aa, bb, cc]\n",
			skipped: []bool{false, false, false, false},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(reviewOptions()...)
			files := configFS(map[string]string{"a.yaml": reviewDoc})

			plan, err := reg.PlanMigration(t.Context(), files, manifest.WithSkips(tc.skips...))
			require.NotNil(t, plan)

			// A plan reports each edit, also for a file that it blocks.
			var (
				skipped []bool
				titles  []string
			)

			for _, s := range plan.Edits() {
				skipped = append(skipped, s.Skipped)
				titles = append(titles, s.Title)
			}

			assert.Equal(t, tc.skipped, skipped)

			// The calls of an edit name it. An edit does not make a call
			// when the plan leaves out the edit or every place of the
			// edit. Such an edit does not have a title.
			want := []string{"Rename port to listen", "Remove debug", cmp.Or(tc.title, "Double c"), ""}
			if tc.title == "none" {
				want[2] = ""
			}

			for i, left := range tc.skipped {
				if left {
					want[i] = ""
				}
			}

			assert.Equal(t, want, titles)

			if tc.blocked {
				require.Error(t, err)
				assert.Equal(t, []string{"config/a.yaml"}, plan.Blocked())
				assert.Empty(t, plan.Files())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, afters(plan))
		})
	}
}

func TestWithSkips_Load(t *testing.T) {
	t.Parallel()

	// A load reads each file as every edit leaves it, so it ignores the
	// skips.
	reg := manifest.MustNewRegistry(reviewOptions()...)
	skip := manifest.WithSkips(manifest.Skip{File: "config/a.yaml", Edit: editID(1)})

	set, err := reg.Load(t.Context(), configFS(map[string]string{"a.yaml": reviewDoc}), skip)
	require.NoError(t, err)
	require.NotNil(t, set)
}
