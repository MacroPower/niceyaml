package manifest_test

import (
	"errors"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

func TestRegistry_Verify(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		schema []byte
		err    string
	}{
		"schema compiles": {
			schema: []byte(itemSchema),
		},
		"schema does not compile": {
			schema: []byte(`{"type": 5}`),
			err:    "MenuItem v1: ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(manifest.WithKinds(manifest.NewKind[MenuItem]("MenuItem",
				manifest.Version("v1", manifest.Schema(schema.Embedded(tc.schema))),
			)))

			err := reg.Verify(t.Context())
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, schema.ErrCompile)
			assert.Contains(t, err.Error(), tc.err)
			requireVerifyRows(t, err, []error{schema.ErrCompile})
		})
	}
}

// verifyMarks holds the sentinels that the rows of
// [manifest.Registry.Verify] match.
var verifyMarks = []error{
	schema.ErrLoad,
	schema.ErrCompile,
	manifest.ErrSchemaTypeField,
	manifest.ErrUndeclaredTypeField,
	manifest.ErrUnfollowableDeprecation,
	manifest.ErrUnusedDefault,
}

// requireVerifyRows requires that err, an error of
// [manifest.Registry.Verify], holds one row per sentinel of want, in
// order. Each row matches its sentinel and none of the other sentinels of
// verifyMarks, and [niceyaml.IsInvalid] reports false for it.
func requireVerifyRows(t *testing.T, err error, want []error) {
	t.Helper()

	var rows []error

	for p := range niceyaml.Problems(err) {
		rows = append(rows, p.Err)
	}

	require.Len(t, rows, len(want))

	for i, row := range rows {
		assert.False(t, niceyaml.IsInvalid(row), "IsInvalid(%v)", row)

		for _, mark := range verifyMarks {
			if errors.Is(want[i], mark) {
				require.ErrorIs(t, row, mark)
			} else {
				require.NotErrorIs(t, row, mark)
			}
		}
	}
}

func TestRegistry_Verify_TypeFields(t *testing.T) {
	t.Parallel()

	required := func(p string) string {
		return stringtest.JoinLF(
			"MenuItem v1: "+p+": required, but no properties keyword declares it",
			"`-- declare "+p+" under properties, or remove it from required",
		)
	}

	unsure := func(p string) string {
		return stringtest.JoinLF(
			"MenuItem v1: "+p+": a branch or a $ref to another document might read it",
			"`-- declare "+p+" under properties outside every branch and every such $ref, "+
				"or pass manifest.SchemaTypeFields",
		)
	}

	hidden := func(p string) string {
		return stringtest.JoinLF(
			"MenuItem v1: "+p+": required, but manifest.SchemaTypeFields(false) hides it",
			"`-- remove "+p+" from required, or pass manifest.SchemaTypeFields(true)",
		)
	}

	// A schema that reads the kind field inside a branch.
	branch := `{"if": {"properties": {"kind": {"const": "MenuItem"}}}, "then": {"required": ["metadata"]}}`

	// A schema that reads the kind field behind a $ref to defs.json.
	outside := `{"$ref": "defs.json#/$defs/item", "properties": {"apiVersion": {"type": "string"}}}`
	defs := map[string]string{"defs.json": `{"$defs": {"item": {
  "required": ["kind"],
  "properties": {"kind": {"type": "string"}}}}}`}

	// The files that the Draft-07 schemas name with a $ref. Draft-07
	// ignores each sibling of a $ref.
	draft7 := `"$schema": "http://json-schema.org/draft-07/schema#"`
	defs7 := map[string]string{"defs.json": `{` + draft7 + `, "definitions": {
  "kind": {"type": "string"},
  "meta": {"required": ["kind"], "properties": {"kind": {"type": "string"}}}}}`}

	visible := []manifest.VersionOption{manifest.SchemaTypeFields(true)}
	hiding := []manifest.VersionOption{manifest.SchemaTypeFields(false)}

	tags := paths.Doc().Child("tags").Index(1).Child("kind")

	tcs := map[string]struct {
		opts   []manifest.RegistryOption
		schema string
		// The other files beside the schema, which a $ref of the schema
		// can name.
		files map[string]string
		// The other options of the version that takes the schema.
		version []manifest.VersionOption
		// The schema belongs to the unversioned layout, and v1 does not
		// have one.
		unversioned bool
		want        string
		// The sentinel that each row of the error of Verify matches, in
		// order.
		matches []error
	}{
		"declared and required": {
			schema: brewSchema("v1", "MenuItem"),
		},
		"declared behind a $ref": {
			schema: `{"$ref": "#/$defs/item", "$defs": {"item": {
  "required": ["kind"],
  "properties": {"kind": {"type": "string"}}}}}`,
		},
		"required and not declared": {
			schema:  `{"required": ["kind"], "properties": {"metadata": {"type": "object"}}}`,
			want:    required("$.kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"required behind allOf and not declared": {
			schema:  `{"allOf": [{"required": ["apiVersion"]}]}`,
			want:    required("$.apiVersion"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"one of the type fields declared": {
			schema:  `{"required": ["apiVersion", "kind"], "properties": {"apiVersion": {"type": "string"}}}`,
			want:    required("$.kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"type field below the root": {
			opts:    []manifest.RegistryOption{manifest.WithKindField(meta.Child("kind"))},
			schema:  `{"properties": {"metadata": {"required": ["kind"]}}}`,
			want:    required("$.metadata.kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"type field below an index": {
			opts:    []manifest.RegistryOption{manifest.WithKindField(tags)},
			schema:  `{"properties": {"tags": {"items": {"required": ["kind"]}}}}`,
			want:    required("$.tags[1].kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"type field declared by prefixItems": {
			opts: []manifest.RegistryOption{manifest.WithKindField(tags)},
			schema: `{"properties": {"tags": {"prefixItems": [{}, {
  "required": ["kind"],
  "properties": {"kind": {"type": "string"}}}]}}}`,
		},
		"type field required by additionalItems": {
			opts: []manifest.RegistryOption{manifest.WithKindField(tags)},
			schema: `{"$schema": "http://json-schema.org/draft-07/schema#",
  "properties": {"tags": {"items": [{}], "additionalItems": {"required": ["kind"]}}}}`,
			want:    required("$.tags[1].kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"required in a branch": {
			schema:  `{"oneOf": [{"required": ["kind"]}, {"required": ["metadata"]}]}`,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"declared in a branch": {
			schema:  branch,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"declared outside the branch that reads it": {
			schema: `{"properties": {"kind": {"type": "string"}},
  "if": {"properties": {"kind": {"const": "MenuItem"}}}, "then": {"required": ["metadata"]}}`,
		},
		"closed branches that leave the type fields out": {
			schema: `{"oneOf": [
  {"required": ["metadata"], "properties": {"metadata": {}}, "additionalProperties": false},
  {"required": ["spec"], "properties": {"spec": {}}, "additionalProperties": false}]}`,
		},
		"$ref to another document": {
			schema:  outside,
			files:   defs,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"declared with a $ref to another document": {
			schema: `{"required": ["kind"], "properties": {"kind": {"$ref": "defs.json#/definitions/kind"}}}`,
			files:  defs7,
		},
		"declared with a $ref to another document under Draft-07": {
			schema: `{` + draft7 + `, "required": ["kind"],
  "properties": {"kind": {"$ref": "defs.json#/definitions/kind"}}}`,
			files: defs7,
		},
		"declared in a branch with a $ref to another document under Draft-07": {
			schema: `{` + draft7 + `,
  "oneOf": [{"properties": {"kind": {"$ref": "defs.json#/definitions/kind"}}}]}`,
			files:   defs7,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"type field below a $ref to another document under Draft-07": {
			opts: []manifest.RegistryOption{manifest.WithKindField(meta.Child("kind"))},
			schema: `{` + draft7 + `,
  "properties": {"metadata": {"$ref": "defs.json#/definitions/meta"}}}`,
			files:   defs7,
			want:    unsure("$.metadata.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"required outside the branches that declare it": {
			schema: `{"required": ["kind"], "properties": {"apiVersion": {"type": "string"}},
  "oneOf": [{"properties": {"kind": {"const": "MenuItem"}}}, {"properties": {"kind": {"const": "Tag"}}}]}`,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"required outside the branches that declare it with visible type fields": {
			schema: `{"required": ["kind"], "properties": {"apiVersion": {"type": "string"}},
  "oneOf": [{"properties": {"kind": {"const": "MenuItem"}}}, {"properties": {"kind": {"const": "Tag"}}}]}`,
			version: visible,
		},
		"required beside a $ref to another document": {
			schema: `{"$ref": "defs.json#/$defs/item", "required": ["kind"],
  "properties": {"apiVersion": {"type": "string"}}}`,
			files:   defs,
			want:    unsure("$.kind"),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"required and not declared beside a type field that a branch declares": {
			schema: `{"required": ["apiVersion"], "oneOf": [{"properties": {"kind": {"const": "MenuItem"}}}]}`,
			want: stringtest.JoinLF(
				"|-- MenuItem v1: $.apiVersion: required, but no properties keyword declares it",
				"|   `-- declare $.apiVersion under properties, or remove it from required",
				"`-- MenuItem v1: $.kind: a branch or a $ref to another document might read it",
				"    `-- declare $.kind under properties outside every branch and every such $ref, "+
					"or pass manifest.SchemaTypeFields",
			),
			matches: []error{manifest.ErrUndeclaredTypeField, manifest.ErrSchemaTypeField},
		},
		"declared in a branch with visible type fields": {
			schema:  branch,
			version: visible,
		},
		"declared in a branch with hidden type fields": {
			schema:  branch,
			version: hiding,
		},
		"$ref to another document with visible type fields": {
			schema:  outside,
			files:   defs,
			version: visible,
		},
		"$ref to another document with hidden type fields": {
			schema:  outside,
			files:   defs,
			version: hiding,
		},
		"required and not declared with visible type fields": {
			schema:  `{"required": ["kind"], "properties": {"metadata": {"type": "object"}}}`,
			version: visible,
		},
		"required and not declared with hidden type fields": {
			schema:  `{"required": ["kind"], "properties": {"metadata": {"type": "object"}}}`,
			version: hiding,
			want:    hidden("$.kind"),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"declared and required with hidden type fields": {
			schema:  brewSchema("v1", "MenuItem"),
			version: hiding,
			want: stringtest.JoinLF(
				"|-- MenuItem v1: $.apiVersion: required, but manifest.SchemaTypeFields(false) hides it",
				"|   `-- remove $.apiVersion from required, or pass manifest.SchemaTypeFields(true)",
				"`-- MenuItem v1: $.kind: required, but manifest.SchemaTypeFields(false) hides it",
				"    `-- remove $.kind from required, or pass manifest.SchemaTypeFields(true)",
			),
			matches: []error{manifest.ErrUndeclaredTypeField, manifest.ErrUndeclaredTypeField},
		},
		"required and not declared on the unversioned layout": {
			// A document of the layout might write the kind field, which
			// the check then does not see.
			schema:      `{"required": ["kind"]}`,
			unversioned: true,
			want: stringtest.JoinLF(
				"MenuItem the unversioned layout: $.kind: required, but no properties keyword declares it",
				"`-- declare $.kind under properties, or remove it from required",
			),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
		"declared and required on the unversioned layout": {
			schema:      `{"required": ["kind"], "properties": {"kind": {"const": "MenuItem"}}}`,
			unversioned: true,
		},
		"version field on the unversioned layout": {
			// A document of the layout does not write the version field.
			schema:      `{"required": ["apiVersion"]}`,
			unversioned: true,
		},
		"version field in a branch on the unversioned layout": {
			schema:      `{"oneOf": [{"required": ["apiVersion"]}, {"required": ["metadata"]}]}`,
			unversioned: true,
		},
		"branch on the unversioned layout": {
			// A document of the layout might write the kind field, and a
			// load cannot tell whether the check sees it.
			schema:      branch,
			unversioned: true,
			want: stringtest.JoinLF(
				"MenuItem the unversioned layout: $.kind: a branch or a $ref to another document might read it",
				"`-- declare $.kind under properties outside every branch and every such $ref, "+
					"or pass manifest.SchemaTypeFields",
			),
			matches: []error{manifest.ErrSchemaTypeField},
		},
		"branch on the unversioned layout with visible type fields": {
			schema:      branch,
			version:     visible,
			unversioned: true,
		},
		"branch on the unversioned layout with hidden type fields": {
			schema:      branch,
			version:     hiding,
			unversioned: true,
		},
		"required and not declared on the unversioned layout with hidden type fields": {
			schema:      `{"required": ["kind"], "properties": {"metadata": {"type": "object"}}}`,
			version:     hiding,
			unversioned: true,
			want: stringtest.JoinLF(
				"MenuItem the unversioned layout: $.kind: required, but manifest.SchemaTypeFields(false) hides it",
				"`-- remove $.kind from required, or pass manifest.SchemaTypeFields(true)",
			),
			matches: []error{manifest.ErrUndeclaredTypeField},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{"schema.json": {Data: []byte(tc.schema)}}
			for path, text := range tc.files {
				fsys[path] = &fstest.MapFile{Data: []byte(text)}
			}

			version := append([]manifest.VersionOption{
				manifest.Schema(schema.FileFS(fsys, "schema.json")),
			}, tc.version...)

			versions := []manifest.KindOption{manifest.Version("v1", version...)}
			if tc.unversioned {
				versions = []manifest.KindOption{manifest.Unversioned(version...), manifest.Version("v1")}
			}

			reg := manifest.MustNewRegistry(append(tc.opts,
				manifest.WithKinds(manifest.NewKind[MenuItem]("MenuItem", versions...)))...)

			err := reg.Verify(t.Context())
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Equal(t, tc.want, niceyaml.FormatError(err))
			assert.False(t, niceyaml.IsInvalid(err))
			requireVerifyRows(t, err, tc.matches)
		})
	}
}

func TestRegistry_Verify_Deprecations(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// The schema of the written version v1, or "" for a kind whose
		// current version v2 is the written one.
		written string
		current string
		want    string
	}{
		"deprecated and optional": {
			current: `{"properties": {"spec": {"properties": {"legacyPricing": {"deprecated": true}}}}}`,
		},
		"required and deprecated": {
			current: `{"properties": {"spec": {
  "required": ["legacyPricing"],
  "properties": {"legacyPricing": {"deprecated": true}}}}}`,
			want: "MenuItem v2: $.spec.legacyPricing: required and deprecated",
		},
		"deprecated behind a $ref": {
			current: `{"properties": {"spec": {
  "required": ["legacyPricing"],
  "properties": {"legacyPricing": {"$ref": "#/$defs/pricing"}}}},
  "$defs": {"pricing": {"deprecated": true}}}`,
			want: "MenuItem v2: $.spec.legacyPricing: required and deprecated",
		},
		"required behind allOf": {
			current: `{"properties": {"spec": {
  "allOf": [{"required": ["legacyPricing"]}],
  "properties": {"legacyPricing": {"allOf": [{"deprecated": true}]}}}}}`,
			want: "MenuItem v2: $.spec.legacyPricing: required and deprecated",
		},
		"deprecated under a branch": {
			current: `{"properties": {"spec": {
  "required": ["legacyPricing"],
  "properties": {"legacyPricing": {"anyOf": [{"deprecated": true}, {"type": "string"}]}}}}}`,
		},
		"sibling of a $ref under Draft-07": {
			current: `{"$schema": "http://json-schema.org/draft-07/schema#",
  "properties": {"spec": {
    "required": ["legacyPricing"],
    "properties": {"legacyPricing": {"$ref": "#/definitions/pricing", "deprecated": true}}}},
  "definitions": {"pricing": {"type": "boolean"}}}`,
		},
		"recursive type": {
			current: `{"$ref": "#/$defs/node", "$defs": {"node": {
  "required": ["next"],
  "properties": {"next": {"$ref": "#/$defs/node"}, "old": {"deprecated": true}}}}}`,
		},
		"root": {
			current: `{"deprecated": true}`,
			want: stringtest.JoinLF(
				"MenuItem v2: $: the root schema is deprecated",
				"`-- use manifest.DeprecatedKind instead",
			),
		},
		"root behind a $ref": {
			current: `{"$ref": "#/$defs/item", "$defs": {"item": {"deprecated": true}}}`,
			want: stringtest.JoinLF(
				"MenuItem v2: $: the root schema is deprecated",
				"`-- use manifest.DeprecatedKind instead",
			),
		},
		"deprecated where the written version requires it": {
			written: `{"properties": {"spec": {"required": ["notes"]}}}`,
			current: `{"properties": {"spec": {"properties": {"notes": {"deprecated": true}}}}}`,
			want: stringtest.JoinLF(
				"MenuItem v2: $.spec.notes: deprecated, but v1 requires it",
				"`-- tag the field jsonschema:\"deprecated=false\" until manifest.Written leaves v1",
			),
		},
		"deprecated under another name than the written version requires": {
			// The check matches the properties of the two versions by
			// path, so it misses a property that an edit renames.
			written: `{"properties": {"spec": {"required": ["notes"]}}}`,
			current: `{"properties": {"spec": {"properties": {"remarks": {"deprecated": true}}}}}`,
		},
		"deprecated where the written version leaves it optional": {
			written: `{"properties": {"spec": {"properties": {"notes": {"type": "string"}}}}}`,
			current: `{"properties": {"spec": {"properties": {"notes": {"deprecated": true}}}}}`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := []manifest.VersionOption{}
			second := []manifest.VersionOption{manifest.Schema(schema.Embedded([]byte(tc.current)))}

			if tc.written != "" {
				first = append(first, manifest.Written(), manifest.Schema(schema.Embedded([]byte(tc.written))))
			}

			reg := manifest.MustNewRegistry(manifest.WithKinds(manifest.NewKind[MenuItem]("MenuItem",
				manifest.Version("v1", first...),
				manifest.Version("v2", second...),
			)))

			err := reg.Verify(t.Context())
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Equal(t, tc.want, niceyaml.FormatError(err))
			assert.False(t, niceyaml.IsInvalid(err))

			n := len(slices.Collect(niceyaml.Problems(err)))
			requireVerifyRows(t, err, slices.Repeat([]error{manifest.ErrUnfollowableDeprecation}, n))
			require.ErrorIs(t, err, schema.ErrUnfollowableDeprecation)
		})
	}
}

// verifyCafe is the kind of the tests of the default check.
type verifyCafe struct {
	Spec verifySpec `json:"spec"`
}

// verifySpec describes the café of the tests of the default check.
type verifySpec struct {
	Spare    *verifyPrinter           `json:"spare,omitzero"`
	Printers map[string]verifyPrinter `json:"printers,omitzero"`
	Currency string                   `json:"currency,omitzero"`
	Stations []verifyPrinter          `json:"stations,omitzero"`
	Kitchen  verifyPrinter            `json:"kitchen"`
	Seats    int                      `json:"seats,omitzero"`
}

// verifyPrinter is a printer of the tests of the default check.
type verifyPrinter struct {
	Port int `json:"port,omitzero"`
}

func TestRegistry_Verify_Defaults(t *testing.T) {
	t.Parallel()

	const printer = `"$defs": {"printer": {"type": "object", "required": ["port"]}}`

	tcs := map[string]struct {
		defaults []niceyaml.DecodeOption
		rules    []niceyaml.TypeRule
		schema   string
		want     string
	}{
		"required with a default of the registry rules": {
			rules:  []niceyaml.TypeRule{niceyaml.TypeDefaults(func(s *verifySpec) { s.Seats = 20 })},
			schema: `{"properties": {"spec": {"required": ["seats", "currency"]}}}`,
			want:   "Cafe v1: $.spec.seats: required, so its default 20 never applies",
		},
		"decode options apply over the registry rules": {
			rules:    []niceyaml.TypeRule{niceyaml.TypeDefaults(func(s *verifySpec) { s.Seats = 20 })},
			defaults: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.TypeDefaults[verifySpec](nil))},
			schema:   `{"properties": {"spec": {"required": ["seats", "currency"]}}}`,
		},
		"required with a default": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) { s.Seats = 20 })),
			},
			schema: `{"properties": {"spec": {"required": ["seats", "currency"]}}}`,
			want:   "Cafe v1: $.spec.seats: required, so its default 20 never applies",
		},
		"optional with a default": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) { s.Seats = 20 })),
			},
			schema: `{"properties": {"spec": {"properties": {"seats": {"type": "integer"}}}}}`,
		},
		"required struct that merges": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) { s.Kitchen.Port = 1 })),
			},
			schema: `{"properties": {"spec": {"required": ["kitchen"]}}}`,
		},
		"default that a parent sets": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) { s.Kitchen.Port = 9101 })),
			},
			schema: `{"properties": {"spec": {"properties": {
  "kitchen": {"$ref": "#/$defs/printer"},
  "stations": {"items": {"$ref": "#/$defs/printer"}}}}}, ` + printer + `}`,
			want: stringtest.JoinLF(
				"Cafe v1: $.spec.kitchen.port: required, so its default 9101 never applies",
				"`-- verifyPrinter defaults port to 0 on its own, so omitzero makes port optional with 0 at its other places",
			),
		},
		"default of an item and a map value": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(p *verifyPrinter) { p.Port = 9100 })),
			},
			schema: `{"properties": {"spec": {"properties": {
  "stations": {"items": {"$ref": "#/$defs/printer"}},
  "printers": {"additionalProperties": {"$ref": "#/$defs/printer"}}}}}, ` + printer + `}`,
			want: stringtest.JoinLF(
				"Cafe v1: $.spec.printers.*.port: required, so its default 9100 never applies",
				"Cafe v1: $.spec.stations[*].port: required, so its default 9100 never applies",
			),
		},
		"pointer that a parent sets": {
			defaults: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) {
				s.Spare = &verifyPrinter{Port: 9200}
			}))},
			schema: `{"properties": {"spec": {"properties": {
  "spare": {"anyOf": [{"$ref": "#/$defs/printer"}, {"type": "null"}]}}}}, ` + printer + `}`,
			want: stringtest.JoinLF(
				"Cafe v1: $.spec.spare.port: required, so its default 9200 never applies",
				"`-- verifyPrinter defaults port to 0 on its own, so omitzero makes port optional with 0 at its other places",
			),
		},
		"required under a branch": {
			defaults: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(s *verifySpec) { s.Seats = 20 })),
			},
			schema: `{"properties": {"spec": {"anyOf": [{"required": ["seats"]}, {"required": ["currency"]}]}}}`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(
				manifest.WithTypeRules(tc.rules...),
				manifest.WithKinds(manifest.NewKind[verifyCafe]("Cafe",
					manifest.DecodeOptions(tc.defaults...),
					manifest.Version("v1", manifest.Schema(schema.Embedded([]byte(tc.schema)))),
				)),
			)

			err := reg.Verify(t.Context())
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)

			var rows []string

			for e := range niceyaml.Problems(err) {
				rows = append(rows, niceyaml.FormatError(e.Err))
			}

			assert.Equal(t, tc.want, stringtest.JoinLF(rows...))
			requireVerifyRows(t, err, slices.Repeat([]error{manifest.ErrUnusedDefault}, len(rows)))
			// The rows of schema.CheckType match the same sentinel.
			require.ErrorIs(t, err, schema.ErrUnusedDefault)
		})
	}
}
