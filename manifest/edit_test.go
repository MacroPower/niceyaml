package manifest_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

var (
	// A Drink at cafe.jacobcolvin.com/v1beta1, with spec after it.
	drinkDoc = stringtest.LinesLF(
		"apiVersion: cafe.jacobcolvin.com/v1beta1",
		"kind: Drink",
		"metadata:",
		"  name: kaffe",
		"spec:",
	)

	// A Drink with the color field that v1 of [drinkOptions] removes.
	colorDrinkDoc = drinkDoc + "  color: red\n"

	// The size of v1 for each size of v1beta1.
	sizes = map[string]string{"S": "small", "M": "medium", "L": "large"}

	// A Cafe at v1 whose spec holds a motto and then the seats, as
	// [greeted] encodes them.
	seatedDoc = stringtest.LinesLF(
		"apiVersion: v1",
		"kind: Cafe",
		"spec:",
		"  motto: stay a while",
		"  seats: 4",
	)
)

// seated is the spec of a Cafe that declares the seats alone.
type seated struct {
	Seats int `yaml:"seats"`
}

// greeted is the spec of a Cafe that declares the motto and the seats.
type greeted struct {
	Motto string `yaml:"motto"`
	Seats int    `yaml:"seats"`
}

// drinkOptions returns the options of a registry with one kind, Drink. The
// edits of its v1 convert the size, remove the color, and panic on a boom
// field. The written version is v1beta1 when lagging is set, and v1
// otherwise.
func drinkOptions(lagging bool) []manifest.RegistryOption {
	var mark []manifest.VersionOption

	if lagging {
		mark = append(mark, manifest.Written())
	}

	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithMigrateHint(migrateHint),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Drink",
			manifest.Version("cafe.jacobcolvin.com/v1beta1", mark...),
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Migrate(spec.Child("size"), func(ctx context.Context, n *edit.Node) error {
					text, _ := n.Scalar()

					size, ok := sizes[text]
					if !ok {
						return niceyaml.NewError(fmt.Sprintf("no cafe.jacobcolvin.com/v1 size for %q", text),
							niceyaml.WithDetails(errors.New("use S, M, or L")))
					}

					return n.Set(ctx, size)
				}),
				manifest.Migrate(spec.Child("color"), func(_ context.Context, n *edit.Node) error {
					return n.Remove(edit.WithReason("menu colors moved to the theme of the Cafe"))
				}),
				manifest.Migrate(spec.Child("boom"), func(context.Context, *edit.Node) error {
					panic("boom")
				}),
			),
		)),
	}
}

// adoptOptions returns the options of a registry with one kind, Cafe,
// whose v1 moves the name and the seats of an unversioned document below
// metadata and spec.
func adoptOptions() []manifest.RegistryOption {
	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[Cafe]("Cafe", manifest.NameField(meta.Child("name")),
			manifest.Unversioned(),
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Migrate(paths.Doc().Child("name"), func(_ context.Context, n *edit.Node) error {
					return n.Move(meta.Child("name"))
				}),
				manifest.Migrate(paths.Doc().Child("seats"), func(_ context.Context, n *edit.Node) error {
					return n.Move(spec.Child("seats"))
				}),
			),
		)),
	}
}

// shiftOptions returns the options of a registry with one kind, Shift. Its
// v1 has a schema that requires the open time to match HH:MM, and its v2
// renames open to start.
func shiftOptions() []manifest.RegistryOption {
	const v1Schema = `{"properties": {"spec": {"properties": {"open": {"pattern": "^[0-9]{2}:[0-9]{2}$"}}}}}`

	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Shift",
			manifest.Version("cafe.jacobcolvin.com/v1alpha1"),
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Schema(schema.Embedded([]byte(v1Schema))),
				manifest.Migrate(spec.Child("opens"), rename("open")),
			),
			manifest.Version("cafe.jacobcolvin.com/v2",
				manifest.Written(),
				manifest.Migrate(spec.Child("open"), rename("start")),
			),
			manifest.Version("cafe.jacobcolvin.com/v3"),
		)),
	}
}

// seatOptions returns the options of a registry with one kind, Cafe. Each
// edit migrates the spec to the next version after v1, so the first edit
// gives v2.
func seatOptions(fns ...edit.Func) []manifest.RegistryOption {
	versions := []manifest.KindOption{manifest.Version("v1")}
	for i, fn := range fns {
		versions = append(versions, manifest.Version(fmt.Sprintf("v%d", i+2), manifest.Migrate(spec, fn)))
	}

	return []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Cafe", versions...)),
	}
}

// dropMotto is an edit that decodes the spec into [seated] and sets it
// back, so the Set drops the motto.
func dropMotto(ctx context.Context, n *edit.Node) error {
	old, err := n.Decode[seated](ctx)
	if err != nil {
		return err
	}

	return n.Set(ctx, old)
}

// keepMotto returns an edit that decodes the spec into [greeted], adds
// seats to its seats, and writes it back. The edit writes with Update when
// update is set, and with Set otherwise.
func keepMotto(seats int, update bool) edit.Func {
	return func(ctx context.Context, n *edit.Node) error {
		old, err := n.Decode[greeted](ctx)
		if err != nil {
			return err
		}

		old.Seats += seats

		if update {
			return n.Update(ctx, old)
		}

		return n.Set(ctx, old)
	}
}

func TestEditID_String(t *testing.T) {
	t.Parallel()

	id := manifest.EditID{Kind: "Hours", Version: "cafe.jacobcolvin.com/v2", Edit: 3}
	assert.Equal(t, "Hours cafe.jacobcolvin.com/v2 edit 3", id.String())
}

func TestRegistry_Load_Edits(t *testing.T) {
	t.Parallel()

	// A price edit, which reaches each price through At, so a price that a
	// merge key or an alias shares changes once for each entry.
	prices := []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[map[string]any]("MenuItem",
			manifest.Version("cafe.jacobcolvin.com/v1beta1"),
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Migrate(paths.MustParse("$.spec.extras.*"), func(ctx context.Context, n *edit.Node) error {
					price := n.At(paths.Current().Child("price"))

					ok, err := price.Exists()
					if err != nil || !ok {
						return err
					}

					kr, err := price.Decode[int](ctx)
					if err != nil {
						return err
					}

					return price.Set(ctx, kr*100)
				}),
			),
		)),
	}

	// A rename of closes, where a merge key also brings in closes.
	closes := func(p string) []manifest.RegistryOption {
		return []manifest.RegistryOption{
			manifest.WithAppName("cafe"),
			manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
				manifest.Version("v1"),
				manifest.Version("v2", manifest.Migrate(paths.MustParse(p), rename("close"))),
			)),
		}
	}

	merged := stringtest.LinesLF(
		"apiVersion: v1",
		"kind: Hours",
		"summer: &summer",
		`  closes: "21:00"`,
		"spec:",
		"  <<: *summer",
		`  closes: "19:00"`,
	)

	// A removal of closes.
	removed := []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
			manifest.Version("v1"),
			manifest.Version("v2", manifest.Migrate(spec.Child("closes"), func(_ context.Context, n *edit.Node) error {
				return n.Remove(edit.WithReason("closing is up to the staff"))
			})),
		)),
	}

	// Each case loads without the checks of the set.
	tcs := map[string]loadCase{
		"schema error at the key that the file writes": {
			opts: cafeOptions(),
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1beta1",
					"kind: Dish",
					"metadata:",
					"  name: kanelbulle",
					"spec:",
					"  cost: free # kr",
					"  tags: vegan",
				),
			},
			err: stringtest.JoinLF(
				`config/menu.yaml:6:9: $.spec.price: expected "integer", got "string"`,
				"",
				"   4 |   name: kanelbulle",
				"   5 | spec:",
				"   6 |   cost: free # kr",
				"     |         ^^^^",
				"   7 |   tags: vegan",
			),
		},
		"decode error of an edit": {
			opts: cafeOptions(),
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1beta1",
					"kind: Dish",
					"metadata:",
					"  name: kanelbulle",
					"spec:",
					"  cost: 45 # kr",
					"  tags: [a, b]",
				),
			},
			err: stringtest.JoinLF(
				"config/menu.yaml:7:3: $.spec.tags: expected string, got sequence",
				"`-- cafe.jacobcolvin.com/v1 reads $.spec.tags",
				"",
				"   5 | spec:",
				"   6 |   cost: 45 # kr",
				"   7 |   tags: [a, b]",
				"     |   ^^^^",
			),
			matches: []error{niceyaml.ErrDecode},
		},
		"version field write of an anchored version that an alias reads": {
			// The text defines &v twice, so the load refuses the document.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2"),
				)),
			},
			files: map[string]string{
				"hours.yaml": stringtest.LinesLF("apiVersion: &v v1", "kind: Hours", "m:", "  <<: &v {a: 1}", "x: *v"),
			},
			err: stringtest.JoinLF(
				"config/hours.yaml:4:7: $.m: cafe does not edit a document that defines the anchor &v twice",
				"|-- 1:13: $.apiVersion: &v is defined here",
				"`-- rename one of the two anchors and the aliases that read it",
				"",
				"   1 | apiVersion: &v v1",
				"     |             ^^ &v is defined here",
				"   2 | kind: Hours",
				"   3 | m:",
				"   4 |   <<: &v {a: 1}",
				"     |       ^^",
				"   5 | x: *v",
			),
			matches: []error{edit.ErrUnsupported},
		},
		"refusal of an edit after a rename of an earlier version": {
			// The path of a problem that the edit package finds spells the
			// names of the file, not those of the version before the edit.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2", manifest.Migrate(paths.Doc().Child("old"), rename("spec"))),
					manifest.Version("v3", manifest.Migrate(spec.Child("opens"),
						func(_ context.Context, n *edit.Node) error {
							return n.Remove()
						})),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Hours",
				"old:",
				`  opens: &o "07:00"`,
				"  doors: *o",
			)},
			err: stringtest.JoinLF(
				"config/hours.yaml:5:10: $.old.doors: v3 removes $.spec.opens, which this alias reads, "+
					"and cafe does not write a copy of a value at its alias",
				"|-- set $.spec.doors to the value it reads first, or keep $.spec.opens",
				"`-- v3 removes $.spec.opens",
				"",
				"   3 | old:",
				`   4 |   opens: &o "07:00"`,
				"   5 |   doors: *o",
				"     |          ^^",
			),
			matches: []error{edit.ErrUnsupported},
		},
		"rename to a key that exists": {
			opts: cafeOptions(),
			files: map[string]string{
				"cafe.yaml": cafeDoc,
				"hours.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1alpha1",
					"kind: Hours",
					"metadata:",
					"  name: weekday",
					"spec:",
					`  open: "07:00"`,
					`  opens: "08:00"`,
				),
			},
			err: stringtest.JoinLF(
				"config: 1 error, 1 warning",
				`|-- config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"|   `-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1",
				"`-- config/hours.yaml:7:3: $.spec.opens~: cafe.jacobcolvin.com/v1 renames \"opens\" to \"open\", "+
					"which already exists",
				`    |-- 6:3: $.spec.open~: "open" is defined here`,
				"    |-- remove one of the two",
				"    `-- cafe.jacobcolvin.com/v1 renames $.spec.opens to \"open\"",
				"",
				"config/hours.yaml",
				"   1 | apiVersion: cafe.jacobcolvin.com/v1alpha1",
				`     |             ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^ warning: deprecated version "cafe.jacobcolvin.com/v1alpha1"`,
				"   2 | kind: Hours",
				"   3 | metadata:",
				"   4 |   name: weekday",
				"   5 | spec:",
				`   6 |   open: "07:00"`,
				`     |   ^^^^ "open" is defined here`,
				`   7 |   opens: "08:00"`,
				`     |   ^^^^^ cafe.jacobcolvin.com/v1 renames "opens" to "open", which already exists`,
			),
		},
		"error of an edit": {
			opts:  drinkOptions(false),
			files: map[string]string{"drink.yaml": drinkDoc + "  size: XL\n"},
			err: stringtest.JoinLF(
				`config/drink.yaml:6:9: $.spec.size: no cafe.jacobcolvin.com/v1 size for "XL"`,
				"`-- use S, M, or L",
				"",
				"   4 |   name: kaffe",
				"   5 | spec:",
				"   6 |   size: XL",
				"     |         ^^",
			),
		},
		"panic in an edit": {
			opts:  drinkOptions(false),
			files: map[string]string{"drink.yaml": drinkDoc + "  boom: 1\n"},
			err: stringtest.JoinLF(
				"config/drink.yaml:6:9: $.spec.boom: Drink cafe.jacobcolvin.com/v1 edit 3 panicked: boom",
				"",
				"   4 |   name: kaffe",
				"   5 | spec:",
				"   6 |   boom: 1",
				"     |         ^",
			),
		},
		"removal by the written version in a file that a rewrite cannot write": {
			opts:  drinkOptions(false),
			files: map[string]string{"drink.yaml": drinkDoc + stringtest.LinesLF("  color: red", "  size: S")},
			want:  []string{`Drink "" cafe.jacobcolvin.com/v1beta1 up-to-date=false`},
			warns: stringtest.JoinLF(
				`config/drink.yaml:6:3: warning: $.spec.color~: cafe.jacobcolvin.com/v1 ignores field "color"`,
				"`-- menu colors moved to the theme of the Cafe",
				"",
				"   4 |   name: kaffe",
				"   5 | spec:",
				"   6 |   color: red",
				"     |   ^^^^^",
				"   7 |   size: S",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"removal by the written version in strict mode": {
			opts:  drinkOptions(false),
			files: map[string]string{"drink.yaml": colorDrinkDoc},
			load:  []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			err: stringtest.JoinLF(
				`config/drink.yaml:6:3: $.spec.color~: cafe.jacobcolvin.com/v1 ignores field "color"`,
				"`-- menu colors moved to the theme of the Cafe",
				"",
				"   4 |   name: kaffe",
				"   5 | spec:",
				"   6 |   color: red",
				"     |   ^^^^^",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"removal by a version newer than the written one in strict mode": {
			opts:  drinkOptions(true),
			files: map[string]string{"drink.yaml": colorDrinkDoc},
			load:  []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			want:  []string{`Drink "" cafe.jacobcolvin.com/v1beta1 up-to-date=true`},
			warns: stringtest.JoinLF(
				`config/drink.yaml:6:3: warning: $.spec.color~: cafe.jacobcolvin.com/v1 ignores field "color"`,
				"`-- menu colors moved to the theme of the Cafe",
				"",
				"   4 |   name: kaffe",
				"   5 | spec:",
				"   6 |   color: red",
				"     |   ^^^^^",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"field that a Set of its mapping drops": {
			opts:  seatOptions(dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			want:  []string{`Cafe "" v1 up-to-date=false`},
			warns: stringtest.JoinLF(
				`config/cafe.yaml:4:3: warning: $.spec.motto~: v2 ignores field "motto"`,
				"",
				"   2 | kind: Cafe",
				"   3 | spec:",
				"   4 |   motto: stay a while",
				"     |   ^^^^^",
				"   5 |   seats: 4",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"field that a Set of its mapping drops in strict mode": {
			opts:  seatOptions(dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			load:  []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			err: stringtest.JoinLF(
				`config/cafe.yaml:4:3: $.spec.motto~: v2 ignores field "motto"`,
				"",
				"   2 | kind: Cafe",
				"   3 | spec:",
				"   4 |   motto: stay a while",
				"     |   ^^^^^",
				"   5 |   seats: 4",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"field that a Set drops after an Update that kept it": {
			opts:  seatOptions(keepMotto(1, true), dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			want:  []string{`Cafe "" v1 up-to-date=false`},
			warns: stringtest.JoinLF(
				`config/cafe.yaml:4:3: warning: $.spec.motto~: v3 ignores field "motto"`,
				"",
				"   2 | kind: Cafe",
				"   3 | spec:",
				"   4 |   motto: stay a while",
				"     |   ^^^^^",
				"   5 |   seats: 4",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"field that a Set drops after a Set that kept it and changed the text": {
			// The Set of v2 writes each entry of the spec anew, so the
			// motto that v3 drops is not text of the file.
			opts:  seatOptions(keepMotto(1, false), dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			load:  []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			want:  []string{`Cafe "" v1 up-to-date=false`},
		},
		"field that a Set drops after a Set that left the text as it found it": {
			// The Set of v2 does not change the text, so the motto is
			// still text of the file.
			opts:  seatOptions(keepMotto(0, false), dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			want:  []string{`Cafe "" v1 up-to-date=false`},
			warns: stringtest.JoinLF(
				`config/cafe.yaml:4:3: warning: $.spec.motto~: v3 ignores field "motto"`,
				"",
				"   2 | kind: Cafe",
				"   3 | spec:",
				"   4 |   motto: stay a while",
				"     |   ^^^^^",
				"   5 |   seats: 4",
			),
			matches: []error{manifest.ErrRemoved},
		},
		"item that a Set of its sequence drops": {
			opts: seatOptions(func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Current().Child("tables")).Set(ctx, []string{"window"})
			}),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Cafe",
				"spec:",
				"  tables:",
				"    - window",
				"    - bar",
			)},
			load: []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			want: []string{`Cafe "" v1 up-to-date=false`},
		},
		"mapping that a Set folds into a scalar": {
			opts: seatOptions(func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Current().Child("price")).Set(ctx, 5)
			}),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Cafe",
				"spec:",
				"  price:",
				"    amount: 5",
				"    currency: SEK",
			)},
			want: []string{`Cafe "" v1 up-to-date=false`},
			warns: stringtest.JoinLF(
				"config: 2 warnings",
				`|-- config/cafe.yaml:5:5: warning: $.spec.price.amount~: v2 ignores field "amount"`,
				"`-- config/cafe.yaml:6:5: warning: $.spec.price.currency~: v2 ignores field \"currency\"",
				"",
				"config/cafe.yaml",
				"   3 | spec:",
				"   4 |   price:",
				"   5 |     amount: 5",
				`     |     ^^^^^^ warning: v2 ignores field "amount"`,
				"   6 |     currency: SEK",
				`     |     ^^^^^^^^ warning: v2 ignores field "currency"`,
			),
			matches: []error{manifest.ErrRemoved},
		},
		"schema of a version on the way": {
			opts: shiftOptions(),
			files: map[string]string{
				"holiday.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1alpha1",
					"kind: Shift",
					"spec:",
					"  opens: 10am",
				),
			},
			err: stringtest.JoinLF(
				`config/holiday.yaml:4:10: $.spec.open: string does not match pattern "^[0-9]{2}:[0-9]{2}$"`,
				"`-- cafe.jacobcolvin.com/v1 rejects this value on the way to cafe.jacobcolvin.com/v3",
				"",
				"   2 | kind: Shift",
				"   3 | spec:",
				"   4 |   opens: 10am",
				"     |          ^^^^",
			),
		},
		"value that a merge key shares changes twice": {
			// The calls of the edit act in order. The call on soy reads
			// the price that the call on oat wrote through the merge key,
			// and raises it again.
			opts: prices,
			files: map[string]string{
				"menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1beta1",
					"kind: MenuItem",
					"spec:",
					"  extras:",
					"    oat: &milk { price: 5 }",
					"    soy: { <<: *milk }",
				),
			},
			want: []string{`MenuItem "" cafe.jacobcolvin.com/v1beta1 up-to-date=false`},
		},
		"value that two entries of a path share through an alias": {
			// Each entry takes a call of its own, and the calls act in
			// order. The call on soy reads the price that the call on oat
			// wrote through the alias, and raises it again.
			opts: prices,
			files: map[string]string{
				"menu.yaml": stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1beta1",
					"kind: MenuItem",
					"spec:",
					"  extras:",
					"    oat: &milk { price: 5 }",
					"    soy: *milk",
				),
			},
			want: []string{`MenuItem "" cafe.jacobcolvin.com/v1beta1 up-to-date=false`},
		},
		// The write of the version field writes a label that holds U+0001
		// in double quotes, with an escape for the character.
		"write of a version field whose label holds a control character": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v\x012"),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Hours", "x: 1")},
			want:  []string{`Hours "" v1 up-to-date=false`},
		},
		// The write of the version field is a call too, so its problem
		// names it. The label holds a byte that is not UTF-8, which the
		// encoder refuses. The message draws the U+0001 of the label as
		// U+2401 and the byte as U+FFFD.
		"engine error of the write of the version field at a field of the user": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v\x01\xff2"),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Hours", "x: 1")},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:13: $.apiVersion: value does not encode: string holds the byte 0xff, "+
					"which is not UTF-8",
				"|-- report this to the authors of cafe",
				"`-- v\u2401\ufffd2 sets $.apiVersion from this value",
				"",
				"   1 | apiVersion: v1",
				"     |             ^^",
				"   2 | kind: Hours",
				"   3 | x: 1",
			),
		},
		// The double quotes of the field keep the byte as it is, so the
		// edit, not go-yaml's encoder, writes the byte.
		"engine error of the write of the version field in double quotes": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v\xff2"),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF(`apiVersion: "v1"`, "kind: Hours", "x: 1")},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:13: $.apiVersion: the edit writes the byte 0xff, which is not UTF-8, "+
					"and YAML does not allow that in a text",
				"|-- report this to the authors of cafe",
				"`-- v\ufffd2 sets $.apiVersion from this value",
				"",
				`   1 | apiVersion: "v1"`,
				"     |             ^^^^",
				"   2 | kind: Hours",
				"   3 | x: 1",
			),
		},
		"engine error of the write of a version field of its own": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("1"),
					manifest.Version("v\x01\xff2"),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("version: 1", "x: 1")},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:10: $.version: value does not encode: string holds the byte 0xff, "+
					"which is not UTF-8",
				"|-- report this to the authors of cafe",
				"`-- version v\u2401\ufffd2 sets $.version from this value",
				"",
				"   1 | version: 1",
				"     |          ^",
				"   2 | x: 1",
			),
		},
		// The write of the version field over a field of the user writes
		// the token of the field, as a Set does. A later problem at the
		// field names that write. The next write checks its text before it
		// writes, as a Set checks its value.
		"engine error of the write of the version field over the write of an earlier version": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2"),
					manifest.Version("v\x01\xff3"),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Hours", "x: 1")},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:13: $.apiVersion: value does not encode: string holds the byte 0xff, "+
					"which is not UTF-8",
				"|-- report this to the authors of cafe",
				"|-- v2 sets $.apiVersion from this value",
				"`-- v\u2401\ufffd3 sets $.apiVersion from this value",
				"",
				"   1 | apiVersion: v1",
				"     |             ^^",
				"   2 | kind: Hours",
				"   3 | x: 1",
			),
		},
		"edit that sets the version field after the write of an earlier version": {
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2"),
					manifest.Version("v3", manifest.Migrate(paths.Doc(), func(ctx context.Context, n *edit.Node) error {
						return n.At(paths.MustParse("$.apiVersion")).Set(ctx, "zz")
					})),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Hours", "x: 1")},
			err: stringtest.JoinLF(
				"config/hours.yaml:1:13: $.apiVersion: v3 sets $.apiVersion, which is a protected value",
				"|-- v2 sets $.apiVersion from this value",
				"`-- v3 sets $.apiVersion from this value",
				"",
				"   1 | apiVersion: v1",
				"     |             ^^",
				"   2 | kind: Hours",
				"   3 | x: 1",
			),
			// The edit is at fault, not the file.
			matches: []error{edit.ErrProtected},
		},
		"edit that sets the version field through an alias of its mapping": {
			// The version field is the value that the alias reads, so the
			// edit cannot change it there either. The problem binds at the
			// field, under its path in the user's text.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithVersionField(paths.MustParse("$.metadata.version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2", manifest.Migrate(paths.Doc(), func(ctx context.Context, n *edit.Node) error {
						return n.At(paths.MustParse("$.other.version")).Set(ctx, "v9")
					})),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"kind: Hours",
				"metadata: &m",
				"  version: v1",
				"other: *m",
			)},
			err: stringtest.JoinLF(
				"config/hours.yaml:3:12: $.metadata.version: v2 sets $.other.version, which is a protected value",
				"`-- v2 sets $.other.version from this value",
				"",
				"   1 | kind: Hours",
				"   2 | metadata: &m",
				"   3 |   version: v1",
				"     |            ^^",
				"   4 | other: *m",
			),
			// The edit is at fault, not the file.
			matches: []error{edit.ErrProtected},
		},
		"edit whose path reaches the version field through an alias": {
			// A path of names and indexes selects the protected value, so
			// the edit runs there, and its call fails as a call through
			// Node.At fails.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithVersionField(paths.MustParse("$.metadata.version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.Version("v1"),
					manifest.Version("v2", manifest.Migrate(paths.MustParse("$.other.version"),
						func(ctx context.Context, n *edit.Node) error {
							return n.Set(ctx, "v9")
						})),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"kind: Hours",
				"metadata: &m",
				"  version: v1",
				"other: *m",
			)},
			err: stringtest.JoinLF(
				"config/hours.yaml:3:12: $.metadata.version: v2 sets $.other.version, which is a protected value",
				"`-- v2 sets $.other.version from this value",
				"",
				"   1 | kind: Hours",
				"   2 | metadata: &m",
				"   3 |   version: v1",
				"     |            ^^",
				"   4 | other: *m",
			),
			matches: []error{edit.ErrProtected},
		},
		"edit that drops the error of an edit of the version field": {
			// The edit fails, but the document fails only when the edit
			// returns the error. The edit then names the document, so the
			// name shows that the edit ran.
			opts: []manifest.RegistryOption{
				manifest.WithAppName("cafe"),
				manifest.WithVersionField(paths.MustParse("$.metadata.version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Hours",
					manifest.NameField(paths.MustParse("$.name")),
					manifest.Version("v1"),
					manifest.Version("v2", manifest.Migrate(paths.MustParse("$.other.version"),
						func(ctx context.Context, n *edit.Node) error {
							err := n.Set(ctx, "v9")
							if !errors.Is(err, edit.ErrProtected) {
								return fmt.Errorf("want an error that matches ErrProtected, got %w", err)
							}

							return n.At(paths.MustParse("$.name")).Set(ctx, "weekdays")
						})),
				)),
			},
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"kind: Hours",
				"metadata: &m",
				"  version: v1",
				"other: *m",
			)},
			want: []string{`Hours "weekdays" v1 up-to-date=false`},
		},
		"rename that a merge key undoes": {
			opts:  closes("$.spec.closes"),
			files: map[string]string{"hours.yaml": merged},
			err: stringtest.JoinLF(
				`config/hours.yaml:7:3: $.spec.closes: v2 renames $.spec.closes to "close", but <<: *summer at 6:3 `+
					"also brings in closes, so $.spec still reads closes",
				"|-- 6:3: $.spec: <<: *summer brings in closes here",
				"|-- set $.spec.closes to the value it needs, or remove closes from $.summer too",
				"`-- v2 renames $.spec.closes to \"close\"",
				"",
				`   4 |   closes: "21:00"`,
				"   5 | spec:",
				"   6 |   <<: *summer",
				"     |   ^^ <<: *summer brings in closes here",
				`   7 |   closes: "19:00"`,
				"     |   ^^^^^^",
			),
		},
		"removal that a merge key undoes": {
			opts: removed,
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Hours",
				"summer: &summer",
				`  closes: "21:00"`,
				"spec:",
				"  <<: *summer",
				`  closes: "19:00"`,
			)},
			// The failed edit does not remove a value, so the load does
			// not warn about one.
			err: stringtest.JoinLF(
				"config/hours.yaml:7:3: $.spec.closes: v2 removes $.spec.closes, but <<: *summer at 6:3 also brings "+
					"in closes, so $.spec still reads closes",
				"|-- 6:3: $.spec: <<: *summer brings in closes here",
				"|-- set $.spec.closes to the value it needs, or remove closes from $.summer too",
				"`-- v2 removes $.spec.closes",
				"",
				`   4 |   closes: "21:00"`,
				"   5 | spec:",
				"   6 |   <<: *summer",
				"     |   ^^ <<: *summer brings in closes here",
				`   7 |   closes: "19:00"`,
				"     |   ^^^^^^",
			),
		},
		"rename of every match": {
			// The rename of the source comes first, so the rename of the
			// mapping that merges it then hides the renamed key.
			opts:  closes("$..closes"),
			files: map[string]string{"hours.yaml": merged},
			err: stringtest.JoinLF(
				`config/hours.yaml:7:3: $.spec.closes: v2 renames $.spec.closes to "close", but <<: *summer at 6:3 `+
					"also brings in close, so $.spec then hides the close of $.summer",
				"|-- 6:3: $.spec: <<: *summer brings in close here",
				"|-- write a key that $.summer does not hold, or remove close from $.summer first",
				"`-- v2 renames $.spec.closes to \"close\"",
				"",
				`   4 |   closes: "21:00"`,
				"   5 | spec:",
				"   6 |   <<: *summer",
				"     |   ^^ <<: *summer brings in close here",
				`   7 |   closes: "19:00"`,
				"     |   ^^^^^^",
			),
		},
		"unversioned document that moves its fields": {
			opts:  adoptOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("name: yamull", "seats: 40")},
			want:  []string{`Cafe "yamull" unversioned up-to-date=false`},
		},
		"rename of a key that the mapping writes twice": {
			opts: closes("$.spec.closes"),
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Hours",
				"spec:",
				`  closes: "21:00"`,
				`  closes: "19:00"`,
			)},
			in: []input.Option{input.WithSourceOptions(niceyaml.WithAllowDuplicateKeys(true))},
			err: stringtest.JoinLF(
				`config/hours.yaml:4:3: $.spec.closes: v2 renames $.spec.closes to "close", which reaches "closes", `+
					`a key that its mapping repeats, and cafe does not edit the entries of a repeated key`,
				"|-- 5:3: $.spec.closes: the key \"closes\" is written again here",
				"|-- remove all but one of the entries of the key",
				"`-- v2 renames $.spec.closes to \"close\"",
				"",
				"   2 | kind: Hours",
				"   3 | spec:",
				`   4 |   closes: "21:00"`,
				"     |   ^^^^^^",
				`   5 |   closes: "19:00"`,
				`     |   ^^^^^^ the key "closes" is written again here`,
			),
		},
		"rename through an alias of a reference document": {
			opts: closes("$.spec.closes"),
			files: map[string]string{"hours.yaml": stringtest.LinesLF(
				"apiVersion: v1",
				"kind: Hours",
				"spec: *summer",
			)},
			in: []input.Option{input.WithSourceOptions(niceyaml.WithReferences(
				niceyaml.NewSourceFromString(stringtest.LinesLF("summer: &summer", `  closes: "21:00"`)),
			))},
			// The problem binds at the alias that the path reads through.
			err: stringtest.JoinLF(
				"config/hours.yaml:3:7: $.spec: v2 reads $.spec.closes, which goes through *summer, an alias of a reference document",
				"",
				"   1 | apiVersion: v1",
				"   2 | kind: Hours",
				"   3 | spec: *summer",
				"     |       ^^^^^^^",
			),
			matches: []error{paths.ErrReferenceAlias, paths.ErrAlias},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.load = append([]manifest.LoadOption{manifest.WithSetChecks(false)}, tc.load...)
			tc.run(t)
		})
	}
}

func TestRegistry_Load_EditValues(t *testing.T) {
	t.Parallel()

	set := loadExample(t)

	hours, ok := set.Get[Hours]("weekday")
	require.True(t, ok)
	assert.Equal(t, HoursSpec{Open: "07:00", Close: "19:00"}, hours.Value.Spec)

	item, ok := set.Get[MenuItem]("kanelbulle")
	require.True(t, ok)
	assert.Equal(t, MenuItemSpec{Price: 45, Tags: []string{"vegan"}}, item.Value.Spec)

	reg := manifest.MustNewRegistry(shiftOptions()...)

	src := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"apiVersion: cafe.jacobcolvin.com/v1alpha1",
			"kind: Shift",
			"spec:",
			`  opens: "10:00"`,
		),
		niceyaml.WithName("holiday.yaml"),
	)

	shifts, err := reg.Load(t.Context(), input.Sources(src))
	require.NoError(t, err)

	for shift := range shifts.All[map[string]any]() {
		assert.Equal(t, map[string]any{
			"apiVersion": "cafe.jacobcolvin.com/v3",
			"kind":       "Shift",
			"spec":       map[string]any{"start": "10:00"},
		}, shift.Value)
		assert.Equal(t, "cafe.jacobcolvin.com/v1alpha1", shift.Version)
	}

	drinkReg := manifest.MustNewRegistry(drinkOptions(false)...)

	drinks, err := drinkReg.Load(t.Context(), input.Sources(niceyaml.NewSourceFromString(drinkDoc+"  size: M\n")))
	require.NoError(t, err)

	want := map[string]any{
		"apiVersion": "cafe.jacobcolvin.com/v1",
		"kind":       "Drink",
		"metadata":   map[string]any{"name": "kaffe"},
		"spec":       map[string]any{"size": "medium"},
	}

	for drink := range drinks.All[map[string]any]() {
		assert.Equal(t, want, drink.Value)
	}
}
