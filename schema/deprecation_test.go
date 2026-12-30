package schema_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/schema"
)

// cafeSchema marks fields and values of a cafe deprecated in each way that
// the tests of deprecations read.
const cafeSchema = `{
  "type": "object",
  "properties": {
    "legacyPricing": {"deprecated": true, "deprecationMessage": "legacyPricing has no effect. Remove it."},
    "notes": {"deprecated": true, "description": "Notes.\n\nDeprecated: keep notes in the wiki."},
    "seats": {"type": "integer", "minimum": 1},
    "wifi": {
      "type": "object",
      "properties": {
        "security": {
          "$ref": "#/$defs/security",
          "if": {"const": "wep"},
          "then": {"deprecated": true, "deprecationMessage": "WEP is not secure. Set security to wpa3."}
        }
      }
    },
    "printer": {"$ref": "#/$defs/printer"},
    "tags": {"type": "array", "items": {"enum": ["seasonal", "vegan", "old"], "if": {"const": "old"}, "then": {"deprecated": true}}},
    "dishes": {"type": "object", "additionalProperties": {"$ref": "#/$defs/dish"}},
    "milks": {
      "type": "object",
      "propertyNames": {"anyOf": [{"pattern": "^[a-z]+$"}, {"pattern": "^[A-Z]", "deprecated": true, "deprecationMessage": "write the milk in lowercase"}]}
    },
    "sizes": {"anyOf": [{"type": "string", "deprecated": true}, {"type": "integer"}]}
  },
  "$defs": {
    "security": {"deprecated": true, "deprecationMessage": "cafe 5.0 replaces security with wifi.mode."},
    "printer": {"type": "object", "deprecated": true, "deprecationMessage": "cafe 5.0 drops printers."},
    "dish": {"type": "object", "properties": {"cost": {"deprecated": true, "deprecationMessage": "write price"}, "price": {"type": "integer"}}}
  }
}`

// aliasedSchema deprecates the value of two properties through one
// definition, so an alias gives one node two deprecated schemas.
const aliasedSchema = `{
  "properties": {"special": {"$ref": "#/$defs/dish"}, "offer": {"$ref": "#/$defs/dish"}},
  "$defs": {"dish": {"type": "string", "deprecated": true, "deprecationMessage": "write the dish under dishes"}}
}`

// warningRows returns the text of each problem of err on a line, with the
// text of each of its details on a line under it, indented.
func warningRows(err error) string {
	var rows []string

	for problem := range niceyaml.Problems(err) {
		rows = append(rows, problem.Err.Error())

		for _, detail := range problem.Children {
			if detail.Detail {
				rows = append(rows, "  "+detail.Message())
			}
		}
	}

	return stringtest.JoinLF(rows...)
}

func TestSchema_Check_Deprecations(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		schema string
		input  string
		want   string
	}{
		"field": {
			input: "legacyPricing: true\n",
			want: stringtest.JoinLF(
				`cafe.yaml:1:1: warning: $.legacyPricing~: deprecated field "legacyPricing"`,
				"  legacyPricing has no effect. Remove it.",
			),
		},
		"field without a message": {
			input: "notes: call the roaster\n",
			want:  `cafe.yaml:1:1: warning: $.notes~: deprecated field "notes"`,
		},
		"scalar value": {
			input: stringtest.LinesLF("wifi:", "  security: wpa3"),
			want: stringtest.JoinLF(
				`cafe.yaml:2:13: warning: $.wifi.security: deprecated value "wpa3"`,
				"  cafe 5.0 replaces security with wifi.mode.",
			),
		},
		"block scalar value": {
			// The warning gives the string that a decode reads, not the
			// indicator of the block scalar.
			input: stringtest.LinesLF("sizes: >-", "  extra", "  large"),
			want:  `cafe.yaml:1:8: warning: $.sizes: deprecated value "extra large"`,
		},
		"value under a tag that converts it": {
			// The warning gives the string that the decode reads and the
			// schema validates, not the text of the token.
			input: "sizes: !!str\n",
			want:  `cafe.yaml:1:8: warning: $.sizes: deprecated value ""`,
		},
		"two schemas at one value": {
			input: stringtest.LinesLF("wifi:", "  security: wep"),
			want: stringtest.JoinLF(
				`cafe.yaml:2:13: warning: $.wifi.security: deprecated value "wep"`,
				"  cafe 5.0 replaces security with wifi.mode.",
				"  WEP is not secure. Set security to wpa3.",
			),
		},
		"field of a definition": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla:",
				"    cost: 45",
			),
			want: stringtest.JoinLF(
				`cafe.yaml:3:5: warning: $.dishes.semla.cost~: deprecated field "cost"`,
				"  write price",
			),
		},
		"each item": {
			input: "tags: [old, vegan, old]\n",
			want: stringtest.JoinLF(
				`cafe.yaml:1:8: warning: $.tags[0]: deprecated value "old"`,
				`cafe.yaml:1:20: warning: $.tags[2]: deprecated value "old"`,
			),
		},
		"key under propertyNames": {
			input: stringtest.LinesLF(
				"milks:",
				"  Oat: 1",
				"  soy: 2",
			),
			want: stringtest.JoinLF(
				`cafe.yaml:2:3: warning: $.milks.Oat~: deprecated field "Oat"`,
				"  write the milk in lowercase",
			),
		},
		"branch that the value fails": {
			input: "sizes: 3\n",
		},
		"branch that the value passes": {
			input: "sizes: large\n",
			want:  `cafe.yaml:1:8: warning: $.sizes: deprecated value "large"`,
		},
		"mapping": {
			input: stringtest.LinesLF("printer:", "  host: kitchen"),
			want: stringtest.JoinLF(
				`cafe.yaml:1:1: warning: $.printer: deprecated value`,
				"  cafe 5.0 drops printers.",
			),
		},
		"alias": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla: &dish",
				"    cost: 45",
				"  bulle: *dish",
			),
			want: stringtest.JoinLF(
				`cafe.yaml:3:5: warning: $.dishes.semla.cost~: deprecated field "cost"`,
				"  write price",
			),
		},
		"merge key": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla: &dish",
				"    cost: 45",
				"  bulle:",
				"    <<: *dish",
				"    price: 40",
			),
			want: stringtest.JoinLF(
				`cafe.yaml:3:5: warning: $.dishes.semla.cost~: deprecated field "cost"`,
				"  write price",
			),
		},
		// The check reports two warnings with one message apart, because
		// each binds at its own key.
		"one message at two keys": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla:",
				"    cost: 45",
				"  bulle:",
				"    cost: 40",
			),
			want: stringtest.JoinLF(
				`cafe.yaml:3:5: warning: $.dishes.semla.cost~: deprecated field "cost"`,
				"  write price",
				`cafe.yaml:5:5: warning: $.dishes.bulle.cost~: deprecated field "cost"`,
				"  write price",
			),
		},
		// Two schemas with one message give the warning one detail.
		"one message from two schemas": {
			schema: aliasedSchema,
			input:  stringtest.LinesLF("special: &dish semla", "offer: *dish"),
			want: stringtest.JoinLF(
				`cafe.yaml:1:16: warning: $.special: deprecated value "semla"`,
				"  write the dish under dishes",
			),
		},
		"root": {
			schema: `{"deprecated": true, "deprecationMessage": "cafe 5.0 reads cafe.toml"}`,
			input:  "seats: 40\n",
			want: stringtest.JoinLF(
				`cafe.yaml:1:1: warning: $: deprecated value`,
				"  cafe 5.0 reads cafe.toml",
			),
		},
		"no deprecation": {
			input: "seats: 40\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := compileSchema(t, cmp.Or(tc.schema, cafeSchema))
			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("cafe.yaml"))
			warnings := niceyaml.NewWarnings()

			require.NoError(t, doc.Validate(warnings.Context(t.Context()), s))

			warned := warnings.Err()
			if tc.want == "" {
				assert.NoError(t, warned)

				return
			}

			require.Error(t, warned)
			assert.Equal(t, tc.want, warningRows(warned))
			assert.False(t, niceyaml.HasErrors(warned))
			assert.True(t, niceyaml.IsInvalid(warned))

			for problem := range niceyaml.Problems(warned) {
				require.ErrorIs(t, problem.Err, schema.ErrDeprecated)
				assert.True(t, problem.Warning)
			}
		})
	}
}

// deprecationRows returns one line for each problem of err that wraps a
// [*schema.Deprecation]. The line holds the path of the problem, whether
// the deprecation marks a key or a value, and its message. A line under it,
// indented, holds the schema path and the message of each of its schemas.
func deprecationRows(t *testing.T, err error) string {
	t.Helper()

	var rows []string

	for problem := range niceyaml.Problems(err) {
		d, ok := errors.AsType[*schema.Deprecation](problem.Err)
		require.True(t, ok)

		target := "value"
		if d.Key {
			target = "key"
		}

		path, _ := problem.Path()
		rows = append(rows, fmt.Sprintf("%s %s: %s", path, target, d.Message))

		for _, s := range d.Schemas {
			rows = append(rows, fmt.Sprintf("  %q %q", s.SchemaPath, s.Message))
		}
	}

	return stringtest.JoinLF(rows...)
}

func TestSchema_Check_Deprecation(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		schema string
		input  string
		want   string
	}{
		"field": {
			input: "legacyPricing: true\n",
			want: stringtest.JoinLF(
				`$.legacyPricing~ key: deprecated field "legacyPricing"`,
				`  "/properties/legacyPricing" "legacyPricing has no effect. Remove it."`,
			),
		},
		"field without a message": {
			input: "notes: call the roaster\n",
			want: stringtest.JoinLF(
				`$.notes~ key: deprecated field "notes"`,
				`  "/properties/notes" ""`,
			),
		},
		"two schemas at one value": {
			input: stringtest.LinesLF("wifi:", "  security: wep"),
			want: stringtest.JoinLF(
				`$.wifi.security value: deprecated value "wep"`,
				`  "/properties/wifi/properties/security/$ref" "cafe 5.0 replaces security with wifi.mode."`,
				`  "/properties/wifi/properties/security/then" "WEP is not secure. Set security to wpa3."`,
			),
		},
		// Both warnings name one schema, so a report groups them by it.
		"one schema at two keys": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla:",
				"    cost: 45",
				"  bulle:",
				"    cost: 40",
			),
			want: stringtest.JoinLF(
				`$.dishes.semla.cost~ key: deprecated field "cost"`,
				`  "/properties/dishes/additionalProperties/$ref/properties/cost" "write price"`,
				`$.dishes.bulle.cost~ key: deprecated field "cost"`,
				`  "/properties/dishes/additionalProperties/$ref/properties/cost" "write price"`,
			),
		},
		// The check reaches the key through each use of the anchor and
		// along one schema path, so the warning lists the schema once.
		"alias": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla: &dish",
				"    cost: 45",
				"  bulle: *dish",
			),
			want: stringtest.JoinLF(
				`$.dishes.semla.cost~ key: deprecated field "cost"`,
				`  "/properties/dishes/additionalProperties/$ref/properties/cost" "write price"`,
			),
		},
		"merge key": {
			input: stringtest.LinesLF(
				"dishes:",
				"  semla: &dish",
				"    cost: 45",
				"  bulle:",
				"    <<: *dish",
				"    price: 40",
			),
			want: stringtest.JoinLF(
				`$.dishes.semla.cost~ key: deprecated field "cost"`,
				`  "/properties/dishes/additionalProperties/$ref/properties/cost" "write price"`,
			),
		},
		// Each use of the anchor is the value of its own property, so the
		// warning of the one node lists both schemas.
		"alias under two schemas": {
			schema: aliasedSchema,
			input:  stringtest.LinesLF("special: &dish semla", "offer: *dish"),
			want: stringtest.JoinLF(
				`$.special value: deprecated value "semla"`,
				`  "/properties/offer/$ref" "write the dish under dishes"`,
				`  "/properties/special/$ref" "write the dish under dishes"`,
			),
		},
		"key under propertyNames": {
			input: stringtest.LinesLF("milks:", "  Oat: 1"),
			want: stringtest.JoinLF(
				`$.milks.Oat~ key: deprecated field "Oat"`,
				`  "/properties/milks/propertyNames/anyOf/1" "write the milk in lowercase"`,
			),
		},
		"root": {
			schema: `{"deprecated": true, "deprecationMessage": "cafe 5.0 reads cafe.toml"}`,
			input:  "seats: 40\n",
			want: stringtest.JoinLF(
				`$ value: deprecated value`,
				`  "" "cafe 5.0 reads cafe.toml"`,
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := compileSchema(t, cmp.Or(tc.schema, cafeSchema))
			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("cafe.yaml"))
			warnings := niceyaml.NewWarnings()

			require.NoError(t, doc.Validate(warnings.Context(t.Context()), s))
			assert.Equal(t, tc.want, deprecationRows(t, warnings.Err()))
		})
	}
}

func TestSchema_Check_DeprecationsOfAFailure(t *testing.T) {
	t.Parallel()

	s := compileSchema(t, cafeSchema)
	doc := yamltest.FirstDocument(
		t,
		stringtest.LinesLF("legacyPricing: true", "seats: 0"),
		niceyaml.WithName("cafe.yaml"),
	)
	warnings := niceyaml.NewWarnings()

	// The check returns only its violations, and it reports its warnings to
	// the collector.
	err := doc.Validate(warnings.Context(t.Context()), s)
	require.EqualError(t, err, "cafe.yaml:2:8: $.seats: 0 is less than 1")
	require.NotErrorIs(t, err, schema.ErrDeprecated)
	require.ErrorIs(t, warnings.Err(), schema.ErrDeprecated)

	assert.Equal(t, stringtest.JoinLF(
		"cafe.yaml: 1 error, 1 warning",
		`cafe.yaml:1:1: warning: $.legacyPricing~: deprecated field "legacyPricing"`,
		"cafe.yaml:2:8: $.seats: 0 is less than 1",
	), warnings.Report(err).Error())

	// A validator that tries a second schema after the first fails still
	// reports the warnings of the first.
	plain := compileSchema(t, `{"type": "object"}`)
	fallback := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		err := s.Check(ctx, n)
		if err != nil {
			return plain.Check(ctx, n)
		}

		return nil
	})

	warnings = niceyaml.NewWarnings()
	require.NoError(t, doc.Validate(warnings.Context(t.Context()), fallback))
	assert.Equal(t, `cafe.yaml:1:1: warning: $.legacyPricing~: deprecated field "legacyPricing"`,
		warnings.Err().Error())
}

func TestSchema_ValidateValue_Deprecations(t *testing.T) {
	t.Parallel()

	s := compileSchema(t, cafeSchema)

	t.Run("a value that passes hands its warnings over", func(t *testing.T) {
		t.Parallel()

		warnings := niceyaml.NewWarnings()

		require.NoError(t, s.ValidateValue(warnings.Context(t.Context()), map[string]any{
			"legacyPricing": true,
			"tags":          []any{"old"},
			"wifi":          map[string]any{"security": "wep"},
		}))
		assert.Equal(t, stringtest.JoinLF(
			"3 warnings",
			`warning: $.legacyPricing~: deprecated field "legacyPricing"`,
			`warning: $.tags[0]: deprecated value "old"`,
			`warning: $.wifi.security: deprecated value "wep"`,
		), warnings.Err().Error())
		require.ErrorIs(t, warnings.Err(), schema.ErrDeprecated)

		assert.Equal(t, stringtest.JoinLF(
			`$.legacyPricing~ key: deprecated field "legacyPricing"`,
			`  "/properties/legacyPricing" "legacyPricing has no effect. Remove it."`,
			`$.tags[0] value: deprecated value "old"`,
			`  "/properties/tags/items/then" ""`,
			`$.wifi.security value: deprecated value "wep"`,
			`  "/properties/wifi/properties/security/$ref" "cafe 5.0 replaces security with wifi.mode."`,
			`  "/properties/wifi/properties/security/then" "WEP is not secure. Set security to wpa3."`,
		), deprecationRows(t, warnings.Err()))
	})

	t.Run("a value that fails hands its warnings over and returns its violations", func(t *testing.T) {
		t.Parallel()

		warnings := niceyaml.NewWarnings()

		err := s.ValidateValue(warnings.Context(t.Context()), map[string]any{"legacyPricing": true, "seats": 0})
		require.EqualError(t, err, "$.seats: 0 is less than 1")
		require.NotErrorIs(t, err, schema.ErrDeprecated)
		assert.Equal(t, `warning: $.legacyPricing~: deprecated field "legacyPricing"`, warnings.Err().Error())
		assert.Equal(t, stringtest.JoinLF(
			"1 error, 1 warning",
			"$.seats: 0 is less than 1",
			`warning: $.legacyPricing~: deprecated field "legacyPricing"`,
		), warnings.Report(err).Error())
	})

	t.Run("a value from no document quotes its JSON text", func(t *testing.T) {
		t.Parallel()

		warnings := niceyaml.NewWarnings()

		require.NoError(t, s.ValidateValue(warnings.Context(t.Context()),
			map[string]any{"sizes": "large", "printer": map[string]any{}}))
		assert.Equal(t, stringtest.JoinLF(
			"2 warnings",
			`warning: $.printer: deprecated value`,
			`warning: $.sizes: deprecated value "large"`,
		), warnings.Err().Error())
	})
}

func TestDeprecation(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input *schema.Deprecation
		want  string
		is    bool
	}{
		"deprecation": {
			input: &schema.Deprecation{Message: `deprecated field "legacyPricing"`},
			want:  `deprecated field "legacyPricing"`,
			is:    true,
		},
		"nil": {},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.input.Error())
			assert.Equal(t, tc.is, errors.Is(tc.input, schema.ErrDeprecated))
			assert.NotErrorIs(t, tc.input, schema.ErrViolation)
		})
	}
}
