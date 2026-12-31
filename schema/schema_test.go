package schema_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/jsonschema"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/taggedscalar"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/schema"
)

// compileSchema compiles schemaData into a [*schema.Schema] with opts and
// fails the test when the schema does not compile.
func compileSchema(tb testing.TB, schemaData string, opts ...schema.CompileOption) *schema.Schema {
	tb.Helper()

	v, err := schema.Compile(tb.Context(), []byte(schemaData), opts...)
	require.NoError(tb, err)

	return v
}

// requireUnresolved returns the path of bound, which does not select
// anything in doc. The test fails when bound does not carry a path or when
// the path resolves.
func requireUnresolved(t *testing.T, doc *niceyaml.Node, bound *niceyaml.SourceError) paths.Path {
	t.Helper()

	path := yamltest.PathOf(t, bound)

	_, err := doc.At(path)
	require.Error(t, err, "path from the error resolves")

	return path
}

// requireExcessiveAliasing fails the test unless err is a refusal of the
// alias limit. Such an error matches [schema.ErrExcessiveAliasing], the
// document or the value is at fault for it, and it does not wrap
// [schema.ErrValidate].
func requireExcessiveAliasing(t *testing.T, err error) {
	t.Helper()

	require.ErrorIs(t, err, schema.ErrExcessiveAliasing)
	require.NotErrorIs(t, err, schema.ErrValidate)
	assert.True(t, niceyaml.IsInvalid(err), "IsInvalid(%v)", err)
}

// requireNoFault fails the test unless err is not a fault of a document
// wherever a check returns it as it is. A [niceyaml.ValidatorFunc] and a
// function of [niceyaml.WithValueCheck] each return err, and
// [niceyaml.IsInvalid] must not report either result. Each result must
// still match is.
func requireNoFault(t *testing.T, err, is error) {
	t.Helper()

	require.ErrorIs(t, err, is)

	doc := yamltest.FirstDocument(t, "a: 1\n")

	validated := doc.Validate(t.Context(), niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
		return err
	}))

	checked := doc.DecodeInto(t.Context(), new(map[string]any),
		niceyaml.WithValueCheck(func(context.Context, *map[string]any) error { return err }))

	for name, got := range map[string]error{"validator": validated, "value check": checked} {
		require.ErrorIs(t, got, is, name)
		assert.False(t, niceyaml.IsInvalid(got), "%s: IsInvalid(%v)", name, got)
	}
}

// Schemas that several tests share. A stringMembers document holds only
// strings, and a closedName document holds only a name, which is a string.
// The integersInM and integersInUser schemas take integers for the members
// of the mapping under m or under user.
const (
	stringMembers = `{
		"type": "object",
		"additionalProperties": {"type": "string"}
	}`
	closedName = `{
		"type": "object",
		"properties": {"name": {"type": "string"}},
		"additionalProperties": false
	}`
	integersInM = `{
		"type": "object",
		"properties": {
			"m": {"additionalProperties": {"type": "integer"}}
		}
	}`
	integersInUser = `{
		"type": "object",
		"properties": {
			"user": {"additionalProperties": {"type": "integer"}}
		}
	}`
)

func TestSchema_ValidateValue_Conformance(t *testing.T) {
	t.Parallel()

	// A record requires a name, and takes members of several types under
	// it, each closed to members that its schema does not name.
	const record = `{
		"type": "object",
		"properties": {
			"name": {"type": "string"},
			"age": {"type": "number"},
			"items": {
				"type": "array",
				"items": {"type": "string"}
			},
			"nested": {
				"type": "object",
				"properties": {
					"value": {"type": "string"}
				},
				"required": ["value"],
				"additionalProperties": false
			},
			"users": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"id": {"type": "number"},
						"email": {"type": "string"},
						"profile": {
							"type": "object",
							"properties": {
								"firstName": {"type": "string"},
								"lastName": {"type": "string"},
								"preferences": {
									"type": "array",
									"items": {"type": "string"}
								}
							},
							"required": ["firstName", "lastName"],
							"additionalProperties": false
						}
					},
					"required": ["id", "email", "profile"],
					"additionalProperties": false
				}
			},
			"matrix": {
				"type": "array",
				"items": {
					"type": "array",
					"items": {"type": "number"}
				}
			}
		},
		"required": ["name"],
		"additionalProperties": false
	}`

	// A schema that takes a number for the member x.
	const numberX = `{
		"type": "object",
		"properties": {"x": {"type": "number"}}
	}`

	tcs := map[string]struct {
		// The schema, or record when it is empty.
		schema string
		value  any
		// The text of the error, or empty for a value that the schema
		// accepts.
		err string
	}{
		"valid data": {
			value: map[string]any{
				"name": "Kallistō",
				"age":  30,
			},
		},
		"missing required field": {
			value: map[string]any{
				"age": 30,
			},
			err: `$.name: missing required property "name"`,
		},
		"wrong type for name": {
			value: map[string]any{
				"name": 123,
				"age":  30,
			},
			err: `$.name: expected "string", got "integer"`,
		},
		"wrong type for age": {
			value: map[string]any{
				"name": "Kallistō",
				"age":  "thirty",
			},
			err: `$.age: expected "number", got "string"`,
		},
		"invalid array item": {
			value: map[string]any{
				"name":  "John",
				"items": []any{"valid", 123, "also valid"},
			},
			err: `$.items[1]: expected "string", got "integer"`,
		},
		"nested object validation error": {
			value: map[string]any{
				"name": "Kallistō",
				"nested": map[string]any{
					"notValue": "something",
				},
			},
			err: stringtest.JoinLF(
				"2 schema violations",
				"$.nested.notValue~: value is not allowed",
				`$.nested.value: missing required property "value"`,
			),
		},
		"valid array of objects": {
			value: map[string]any{
				"name": "Kallistō",
				"users": []any{
					map[string]any{
						"id":    1,
						"email": "kallisto@example.com",
						"profile": map[string]any{
							"firstName": "Kallistō",
							"lastName":  "Lykaonis",
						},
					},
					map[string]any{
						"id":    2,
						"email": "aello@example.com",
						"profile": map[string]any{
							"firstName":   "Jane",
							"lastName":    "Thaumantias",
							"preferences": []any{"dark_mode", "notifications"},
						},
					},
				},
			},
		},
		"invalid object in array": {
			value: map[string]any{
				"name": "Kallistō",
				"users": []any{
					map[string]any{
						"id":    "invalid", // Should be number.
						"email": "aello@example.com",
						"profile": map[string]any{
							"firstName": "Aëllo",
							"lastName":  "Thaumantias",
						},
					},
				},
			},
			err: `$.users[0].id: expected "number", got "string"`,
		},
		"missing required field in nested object within array": {
			value: map[string]any{
				"name": "Kallistō",
				"users": []any{
					map[string]any{
						"id":    1,
						"email": "kallisto@example.com",
						"profile": map[string]any{
							"firstName": "Kallistō",
							// Missing lastName.
						},
					},
				},
			},
			err: `$.users[0].profile.lastName: missing required property "lastName"`,
		},
		"valid matrix (2D array)": {
			value: map[string]any{
				"name": "Kallistō",
				"matrix": []any{
					[]any{1, 2, 3},
					[]any{4, 5, 6},
				},
			},
		},
		"invalid element in 2D array": {
			value: map[string]any{
				"name": "Kallistō",
				"matrix": []any{
					[]any{1, 2, 3},
					[]any{4, "invalid", 6}, // Should be number.
				},
			},
			err: `$.matrix[1][1]: expected "number", got "string"`,
		},
		"additional property at root": {
			value: map[string]any{
				"name":      "John",
				"extraProp": "not allowed",
			},
			err: "$.extraProp~: value is not allowed",
		},
		"additional property in nested object": {
			value: map[string]any{
				"name": "Kallistō",
				"nested": map[string]any{
					"value":       "valid",
					"extraNested": "not allowed",
				},
			},
			err: "$.nested.extraNested~: value is not allowed",
		},
		// YAML decodes .nan and .inf into non-finite float64 values. These
		// are not JSON-encodable, but the validator treats them as numbers
		// rather than return an opaque marshaling error.
		"NaN is a number": {
			schema: numberX,
			value:  map[string]any{"x": math.NaN()},
		},
		"positive infinity is a number": {
			schema: numberX,
			value:  map[string]any{"x": math.Inf(1)},
		},
		"negative infinity is a number": {
			schema: numberX,
			value:  map[string]any{"x": math.Inf(-1)},
		},
		// Boolean schemas are valid in JSON Schema. A true schema accepts
		// every value, and a false schema rejects every value.
		"true schema accepts a string":  {schema: "true", value: "anything"},
		"true schema accepts a number":  {schema: "true", value: 42},
		"true schema accepts a mapping": {schema: "true", value: map[string]any{"key": "value"}},
		"false schema rejects a string": {
			schema: "false",
			value:  "anything",
			err:    "$: value is not allowed",
		},
		"false schema rejects a number": {
			schema: "false",
			value:  42,
			err:    "$: value is not allowed",
		},
		"false schema rejects a mapping": {
			schema: "false",
			value:  map[string]any{"key": "value"},
			err:    "$: value is not allowed",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := compileSchema(t, cmp.Or(tc.schema, record)).ValidateValue(t.Context(), tc.value)
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.err)
			require.ErrorAs(t, err, new(*niceyaml.Error))
		})
	}
}

func TestCompile_RequireRefs(t *testing.T) {
	t.Parallel()

	const nope = "https://example.invalid/nope.json"

	// The message of the compile error for a $ref to document.
	unresolved := func(document string) string {
		return fmt.Sprintf("no ref resolver for $ref to %q: schema URI not resolved", document)
	}

	serving := schema.WithJSONSchemaOptions(jsonschema.WithRefResolver(jsonschema.SchemaMap{
		nope: {},
	}))

	tcs := map[string]struct {
		schema string
		// The text of the compile error, or empty for a schema that
		// compiles.
		want string
		opts []schema.CompileOption
	}{
		"ref to another document": {
			schema: `{"properties": {"a": {"$ref": "` + nope + `#/$defs/a"}}}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"relative ref": {
			schema: `{"properties": {"a": {"$ref": "defs.json#/$defs/port"}}}`,
			want:   "compile schema: " + unresolved("defs.json"),
		},
		"dynamic ref to another document": {
			schema: `{"properties": {"a": {"$dynamicRef": "` + nope + `#node"}}}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"under a branch no document takes": {
			schema: `{"if": false, "then": {"$ref": "` + nope + `"}}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"in a definition nothing refers to": {
			schema: `{"$defs": {"unused": {"$ref": "` + nope + `"}}}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"two refs to one document": {
			schema: `{"allOf": [{"$ref": "` + nope + `#/$defs/a"}, {"$ref": "` + nope + `#/$defs/b"}]}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"refs to two documents": {
			schema: `{"allOf": [{"$ref": "a.json"}, {"$ref": "b.json"}]}`,
			want: stringtest.JoinLF(
				"compile schema: "+unresolved("a.json"),
				unresolved("b.json"),
			),
		},
		"password in the ref": {
			schema: `{"$ref": "https://user:secret@example.invalid/nope.json"}`,
			want:   "compile schema: " + unresolved("https://user:xxxxx@example.invalid/nope.json"),
		},
		"required again after not required": {
			opts:   []schema.CompileOption{schema.WithRequireRefs(false), schema.WithRequireRefs(true)},
			schema: `{"$ref": "` + nope + `"}`,
			want:   "compile schema: " + unresolved(nope),
		},
		"refs not required": {
			opts:   []schema.CompileOption{schema.WithRequireRefs(false)},
			schema: `{"properties": {"a": {"$ref": "` + nope + `"}}}`,
		},
		"ref inside the schema": {
			schema: `{"properties": {"a": {"$ref": "#/$defs/a"}}, "$defs": {"a": {"type": "string"}}}`,
		},
		"ref to a document the schema holds": {
			schema: `{
				"properties": {"a": {"$ref": "` + nope + `"}},
				"$defs": {"held": {"$id": "` + nope + `", "type": "string"}}
			}`,
		},
		"ref to the schema by its own id": {
			schema: `{
				"$id": "` + nope + `",
				"properties": {"a": {"$ref": "` + nope + `#/$defs/a"}},
				"$defs": {"a": {"type": "string"}}
			}`,
		},
		"resolver that serves the document": {
			opts:   []schema.CompileOption{serving},
			schema: `{"properties": {"a": {"$ref": "` + nope + `"}}}`,
		},
		// The compile cannot tell which documents a resolver of the
		// caller's serves, so the validation reports the $ref.
		"resolver that does not serve the document": {
			opts:   []schema.CompileOption{serving},
			schema: `{"properties": {"a": {"$ref": "https://example.invalid/other.json"}}}`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, err := schema.Compile(t.Context(), []byte(tc.schema), tc.opts...)
			if tc.want == "" {
				require.NoError(t, err)
				assert.NotNil(t, s)

				return
			}

			require.ErrorIs(t, err, schema.ErrCompile)
			require.ErrorIs(t, err, jsonschema.ErrNotResolved)
			assert.Equal(t, tc.want, err.Error())
			assert.Nil(t, s)

			assert.PanicsWithError(t, tc.want, func() {
				schema.MustCompile([]byte(tc.schema), tc.opts...)
			})
		})
	}
}

func TestCompile_Document(t *testing.T) {
	t.Parallel()

	// A document with a name, which a schema that requires a "name" key
	// accepts, and one without, which it rejects.
	var (
		named   = []string{"name: a\n"}
		unnamed = []string{"value: 1\n"}
	)

	// The schema of each case that reads a number holds one keyword for
	// the member v.
	forV := func(keyword string) string {
		return stringtest.LinesLF("properties:", "  v:", "    "+keyword)
	}

	tcs := map[string]struct {
		// The error that the compile error wraps, or nil.
		err error
		// The limit error that the compile error holds, or nil.
		limit *niceyaml.LimitError
		// The schema document, in JSON or YAML.
		schema string
		// Text that the compile error holds, or empty for a schema that
		// compiles.
		want string
		// Documents that the schema accepts and documents that it rejects.
		valid   []string
		invalid []string
	}{
		"JSON object": {
			schema:  `{"required": ["name"]}`,
			valid:   named,
			invalid: unnamed,
		},
		"JSON object after white space": {
			schema:  "\r\n\t " + `{"required": ["name"]}`,
			valid:   named,
			invalid: unnamed,
		},
		"YAML mapping": {
			schema:  stringtest.LinesLF("type: object", "required: [name]"),
			valid:   named,
			invalid: unnamed,
		},
		"YAML after a comment": {
			schema:  stringtest.LinesLF("# Every document names itself.", "required: [name]"),
			valid:   named,
			invalid: unnamed,
		},
		"YAML larger than the default byte limit of a Source": {
			schema:  strings.Repeat("# The text of a long schema.\n", 10000) + "required: [name]\n",
			valid:   named,
			invalid: unnamed,
		},
		"YAML after a document start": {
			schema:  stringtest.LinesLF("---", "required: [name]"),
			valid:   named,
			invalid: unnamed,
		},
		"YAML with a merge key": {
			schema: stringtest.Input(`
				$defs:
				  named: &named
				    required: [name]
				allOf:
				  - <<: *named
			`),
			valid:   named,
			invalid: unnamed,
		},
		"YAML with a $ref inside the schema": {
			schema: stringtest.Input(`
				$ref: '#/$defs/named'
				$defs:
				  named:
				    required: [name]
			`),
			valid:   named,
			invalid: unnamed,
		},
		"true": {
			schema: "true",
			valid:  unnamed,
		},
		"false": {
			schema:  "false\n",
			invalid: unnamed,
		},
		// The first byte picks the JSON reader, and the compile does not
		// read the data as YAML after the JSON reader refuses it.
		"YAML flow mapping": {
			schema: "{required: [name]}",
			want:   "compile schema: JSON decode: ",
		},
		"JSON with a trailing comma": {
			schema: `{"required": ["name"],}`,
			want:   "compile schema: JSON decode: ",
		},
		"JSON with single quotes": {
			schema: `{'required': ['name']}`,
			want:   "compile schema: JSON decode: ",
		},
		// A YAML reader reads the member as null, and the schema then
		// accepts every document.
		"JSON member with no value": {
			schema: `{"required": }`,
			want:   "compile schema: JSON decode: ",
		},
		"JSON cut short": {
			schema: `{"required": ["name"]`,
			want:   "compile schema: JSON decode: ",
		},
		"YAML that does not parse": {
			schema: stringtest.Input(`
				properties:
				  name: {type: string
				required: [name]
			`),
			want: "compile schema: YAML decode: 3:1: ",
		},
		"YAML duplicate key": {
			schema: stringtest.LinesLF("type: object", "type: string"),
			want:   `compile schema: YAML decode: 2:1: mapping key "type" already defined`,
		},
		// The go-yaml decoder takes far more memory than the text, so the
		// decode refuses text past the load limit. JSON does not have such
		// a limit.
		"YAML past the load limit": {
			schema: "required: [name]\n" + strings.Repeat("#", schema.DefaultLoadLimit),
			want:   "compile schema: YAML decode: text is larger than 10 MiB",
			err:    niceyaml.ErrLimit,
			limit:  &niceyaml.LimitError{Kind: niceyaml.LimitLoad, Max: schema.DefaultLoadLimit},
		},
		"JSON past the load limit": {
			schema:  `{"required": ["name"]}` + strings.Repeat(" ", schema.DefaultLoadLimit),
			valid:   named,
			invalid: unnamed,
		},
		"YAML that is not UTF-8": {
			schema: stringtest.LinesLF("type: object", "description: caf\xe9"),
			want:   "compile schema: YAML decode: 2:17: byte 0xe9 is not UTF-8",
		},
		"two YAML documents": {
			schema: stringtest.Input(`
				type: object
				---
				type: string
			`),
			want: "compile schema: YAML decode: 2:1: multiple documents in source: 2 documents",
		},
		"YAML aliases past the limit": {
			schema: yamltest.AliasLevels(7),
			want:   "compile schema: YAML decode: 9:10: aliases expand the document past the alias limit",
		},
		"YAML infinity": {
			schema: "maximum: .inf\n",
			want:   "compile schema: encode schema document: ",
		},
		"YAML not a number": {
			schema: "maximum: .nan\n",
			want:   "compile schema: encode schema document: ",
		},
		"YAML sequence": {
			schema: "- required: [name]\n",
			want:   "compile schema: schema document must be a JSON object or boolean",
			err:    jsonschema.ErrInvalidSchemaDocument,
		},
		"text": {
			schema: "Not Found",
			want:   "compile schema: schema document must be a JSON object or boolean",
			err:    jsonschema.ErrInvalidSchemaDocument,
		},
		"null": {
			schema: "null",
			want:   "compile schema: schema document must be a JSON object or boolean",
			err:    jsonschema.ErrInvalidSchemaDocument,
		},
		"only a comment": {
			schema: "# No schema yet.\n",
			want:   "compile schema: schema document must be a JSON object or boolean",
			err:    jsonschema.ErrInvalidSchemaDocument,
		},
		"empty": {
			schema: "",
			want:   "compile schema: schema document must be a JSON object or boolean",
			err:    jsonschema.ErrInvalidSchemaDocument,
		},
		// A schema in YAML reads each number as a decode into any reads
		// it, and a document reads its numbers the same way.
		"exponent without a point is text": {
			schema:  forV("const: 1e3"),
			valid:   []string{"v: 1e3\n", "v: '1e3'\n"},
			invalid: []string{"v: 1000\n", "v: 1.0e3\n"},
		},
		"exponent with a point is a number": {
			schema:  forV("const: 1.0e3"),
			valid:   []string{"v: 1000\n", "v: 1.0e3\n"},
			invalid: []string{"v: 1e3\n"},
		},
		"exponent in JSON is a number": {
			schema:  `{"properties": {"v": {"const": 1e3}}}`,
			valid:   []string{"v: 1000\n", "v: 1.0e3\n"},
			invalid: []string{"v: 1e3\n"},
		},
		"leading zero is octal": {
			schema:  forV("const: 010"),
			valid:   []string{"v: 8\n", "v: 010\n"},
			invalid: []string{"v: 10\n"},
		},
		"leading zero in a count is octal": {
			schema:  forV("maxLength: 010"),
			valid:   []string{"v: 12345678\n"},
			invalid: []string{"v: '123456789'\n"},
		},
		"integer past 64 bits is text": {
			schema:  forV("const: 18446744073709551616"),
			valid:   []string{"v: 18446744073709551616\n", "v: '18446744073709551616'\n"},
			invalid: []string{"v: 1.8446744073709551616e+19\n"},
		},
		"integer past 2^53 stays exact": {
			schema:  forV("const: 9007199254740993"),
			valid:   []string{"v: 9007199254740993\n"},
			invalid: []string{"v: 9007199254740992\n"},
		},
		"text under a keyword that takes a number": {
			schema: "maximum: 1e3\n",
			want:   "compile schema: keyword value of a type the schema field cannot hold",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, err := schema.Compile(t.Context(), []byte(tc.schema))
			if tc.want != "" {
				require.ErrorIs(t, err, schema.ErrCompile)
				require.ErrorContains(t, err, tc.want)
				assert.Nil(t, s)

				if tc.err != nil {
					require.ErrorIs(t, err, tc.err)
				}

				le, ok := errors.AsType[*niceyaml.LimitError](err)
				if tc.limit != nil {
					require.True(t, ok)
					assert.Equal(t, *tc.limit, *le)
				} else {
					assert.False(t, ok, "LimitError in %v", err)
				}

				// The text of the schema is at fault, and not a document.
				require.NotErrorIs(t, err, niceyaml.ErrSyntax)
				require.NotErrorIs(t, err, schema.ErrExcessiveAliasing)
				assert.False(t, niceyaml.IsInvalid(err), "IsInvalid(%v)", err)
				requireNoFault(t, err, schema.ErrCompile)

				assert.Panics(t, func() { schema.MustCompile([]byte(tc.schema)) })

				return
			}

			require.NoError(t, err)

			for _, doc := range tc.valid {
				require.NoError(t, yamltest.FirstDocument(t, doc).Validate(t.Context(), s), doc)
			}

			for _, doc := range tc.invalid {
				err := yamltest.FirstDocument(t, doc).Validate(t.Context(), s)
				require.Error(t, err, doc)
				assert.True(t, niceyaml.IsInvalid(err), "IsInvalid(%v)", err)
			}
		})
	}
}

func TestSchema_UnresolvableRef(t *testing.T) {
	t.Parallel()

	unreachable := errors.New("host unreachable")
	refusing := jsonschema.RefResolverFunc(func(_ context.Context, _ string) (*jsonschema.Schema, error) {
		return nil, unreachable
	})

	// Each schema compiles with a $ref that does not resolve, either
	// because the compile does not require it to or because a resolver of
	// the caller's replaces the check. The validator reports the $ref when
	// it reaches it, so the failure has the location of the value that
	// referenced it. The schema is at fault, not the document, so every
	// case wraps ErrValidate.
	tcs := map[string]struct {
		data   map[string]any
		err    error
		schema string
		want   string
		opts   []schema.CompileOption
	}{
		"no resolver": {
			opts:   []schema.CompileOption{schema.WithRequireRefs(false)},
			schema: `{"properties": {"a": {"$ref": "https://example.invalid/nope.json"}}}`,
			data:   map[string]any{"a": 1},
			want:   `cannot resolve $ref "https://example.invalid/nope.json"`,
		},
		"resolver answering not resolved": {
			opts: []schema.CompileOption{schema.WithJSONSchemaOptions(
				jsonschema.WithRefResolver(jsonschema.SchemaMap{}),
			)},
			schema: `{"properties": {"a": {"$ref": "https://example.invalid/nope.json"}}}`,
			data:   map[string]any{"a": 1},
			want:   `cannot resolve $ref "https://example.invalid/nope.json"`,
		},
		"resolver returning an error": {
			opts: []schema.CompileOption{schema.WithJSONSchemaOptions(
				jsonschema.WithRefResolver(refusing),
			)},
			schema: `{"properties": {"a": {"$ref": "https://example.invalid/nope.json"}}}`,
			data:   map[string]any{"a": 1},
			err:    unreachable,
			want:   "host unreachable",
		},
		"beside a violation": {
			opts: []schema.CompileOption{schema.WithRequireRefs(false)},
			schema: `{"properties": {
				"a": {"$ref": "https://example.invalid/nope.json"},
				"b": {"type": "string"}
			}}`,
			data: map[string]any{"a": 1, "b": 2},
			want: `cannot resolve $ref "https://example.invalid/nope.json"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema, tc.opts...)

			err := v.ValidateValue(t.Context(), tc.data)
			require.ErrorIs(t, err, schema.ErrValidate)
			assert.Contains(t, err.Error(), tc.want)

			if tc.err != nil {
				require.ErrorIs(t, err, jsonschema.ErrRefResolve)
				require.ErrorIs(t, err, tc.err)
			}

			// The failure states the error of the resolver, so the tree
			// shows the two in one row.
			assert.Equal(t, 1, strings.Count(niceyaml.FormatError(err, niceyaml.WithContextLines(0)), tc.want))

			var failure *jsonschema.ValidationError

			require.ErrorAs(t, err, &failure)
			assert.Equal(t, jsonschema.KeywordRef, failure.Keyword)

			// The schema is at fault, so the error is not a fault of the
			// value, even beside a violation.
			assert.False(t, niceyaml.IsInvalid(err))

			// A Check of a document reports the same failure.
			doc := yamltest.FirstDocument(t, "a: 1\nb: 2\n")

			checked := doc.Validate(t.Context(), v)
			require.ErrorIs(t, checked, schema.ErrValidate)
			assert.False(t, niceyaml.IsInvalid(checked))
		})
	}

	t.Run("a value check returns the failure as no fault", func(t *testing.T) {
		t.Parallel()

		v := compileSchema(t,
			`{"properties": {"a": {"$ref": "https://example.invalid/nope.json"}}}`,
			schema.WithRequireRefs(false),
		)
		doc := yamltest.FirstDocument(t, "a: 1\n")

		// ValidateValue returns the failure inside Unchecked, so a decode
		// does not treat the document as at fault for it.
		var data map[string]any

		err := doc.DecodeInto(t.Context(), &data,
			niceyaml.WithValueCheck(func(ctx context.Context, m *map[string]any) error {
				return v.ValidateValue(ctx, *m)
			}))

		require.ErrorIs(t, err, schema.ErrValidate)
		assert.False(t, niceyaml.IsInvalid(err))
	})
}

func TestSchema_PathTarget(t *testing.T) {
	t.Parallel()

	// The validator chooses whether to highlight the key or the value by
	// the keyword of the violation. Each case checks which part of the YAML
	// the error overlay style wraps.
	tcs := map[string]struct {
		schema string
		input  string
		want   string // The text that the error style wraps.
	}{
		"type error highlights value": {
			schema: `{
				"type": "object",
				"properties": {
					"name": {"type": "string"}
				}
			}`,
			input: "name: 123",
			want:  "123",
		},
		"additional property highlights key": {
			schema: closedName,
			input: stringtest.Input(`
				name: valid
				extra: notAllowed
			`),
			want: "extra",
		},
		"required error highlights the parent key": {
			// A missing required property carries the path that it has when
			// it is present, which binds at the key of the mapping that
			// does not have it.
			schema: `{
				"type": "object",
				"properties": {
					"user": {
						"type": "object",
						"properties": {
							"name": {"type": "string"}
						},
						"required": ["name"]
					}
				}
			}`,
			input: stringtest.Input(`
				user:
				  age: 30
			`),
			want: "user",
		},
		"error behind a merge key highlights the anchored value": {
			// The validator sees merged data, so the path leads through
			// the merge key to the anchor that defines the offending
			// value.
			schema: `{
				"type": "object",
				"properties": {
					"user": {
						"type": "object",
						"properties": {
							"age": {"type": "integer"}
						}
					}
				}
			}`,
			input: stringtest.Input(`
				base: &b
				  age: old
				user:
				  <<: *b
				  name: x
			`),
			want: "old",
		},
		"required error on the root highlights the first key": {
			schema: `{
				"type": "object",
				"required": ["name"]
			}`,
			input: "other: x",
			want:  "other",
		},
		"enum error highlights value": {
			schema: `{
				"type": "object",
				"properties": {
					"status": {"enum": ["active", "inactive"]}
				}
			}`,
			input: "status: unknown",
			want:  "unknown",
		},
		"minimum error highlights value": {
			schema: `{
				"type": "object",
				"properties": {
					"age": {"type": "integer", "minimum": 0}
				}
			}`,
			input: "age: -5",
			want:  "-5",
		},
		"pattern error highlights value": {
			schema: `{
				"type": "object",
				"properties": {
					"email": {"type": "string", "pattern": "^[a-z]+@[a-z]+\\.[a-z]+$"}
				}
			}`,
			input: "email: notanemail",
			want:  "notanemail",
		},
		"minItems error highlights key": {
			schema: `{
				"type": "object",
				"properties": {
					"items": {"type": "array", "minItems": 2}
				}
			}`,
			input: stringtest.Input(`
				items:
				  - one
			`),
			want: "items",
		},
		"array item type error highlights value": {
			schema: `{
				"type": "object",
				"properties": {
					"numbers": {
						"type": "array",
						"items": {"type": "integer"}
					}
				}
			}`,
			input: stringtest.Input(`
				numbers:
				  - 1
				  - notanumber
				  - 3
			`),
			want: "notanumber",
		},
		"propertyNames error highlights the offending key": {
			// The library reports a propertyNames violation at the
			// offending property with the keyword "propertyNames", so the
			// error binds at that key.
			schema: `{
				"type": "object",
				"properties": {
					"config": {
						"type": "object",
						"propertyNames": {"pattern": "^[a-z]+$"}
					}
				}
			}`,
			input: stringtest.Input(`
				config:
				  BadKey: 1
			`),
			want: "BadKey",
		},
		"hexadecimal key highlights value": {
			// The key decodes to the member name 16, which the source
			// spells 0x10, so the path names the member by its source
			// spelling.
			schema: `{
				"type": "object",
				"properties": {
					"16": {"type": "integer"}
				}
			}`,
			input: "0x10: hello",
			want:  "hello",
		},
		"tilde null key highlights value": {
			// The key decodes to the member name null, which the source
			// spells ~, so the path names the member by its source
			// spelling.
			schema: stringMembers,
			input:  "~: 5",
			want:   "5",
		},
		"spelled-out null key highlights value": {
			schema: stringMembers,
			input:  "NULL: 5",
			want:   "5",
		},
		"boolean key highlights the key": {
			schema: closedName,
			input:  "True: nope",
			want:   "True",
		},
		"false subschema on a keyword-named property highlights value": {
			// A property named like a keyword that constrains a key
			// ("additionalProperties") must still highlight the value, not
			// the key.
			schema: `{
				"type": "object",
				"properties": {
					"additionalProperties": false
				}
			}`,
			input: "additionalProperties: 5",
			want:  "5",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)

			err := yamltest.FirstDocument(t, tc.input).Validate(t.Context(), v)
			bound := yamltest.RequireSourceError(t, err)

			assert.Contains(t, yamltest.NewXMLPrinter().PrintError(bound),
				"<genericError>"+tc.want+"</genericError>")
		})
	}
}

func TestSchema_YAMLNativeTypes(t *testing.T) {
	t.Parallel()

	// YAML decodes !!binary into []byte and !!timestamp into time.Time,
	// neither of which the JSON Schema validator accepts. The validator
	// converts them to their JSON spellings, so a tagged scalar does not
	// suppress every other constraint in the document. A !!timestamp that
	// the source wrote as a bare date becomes a full-date, also behind an
	// alias or a merge key. The same date has that spelling without the tag.
	//
	// Several cases share a schema, which takes a date-time or a date for
	// d, or a date for the d of the mapping under m.
	const (
		dateTime = `{
			"type": "object",
			"properties": {"d": {"type": "string", "format": "date-time"}}
		}`
		date = `{
			"type": "object",
			"properties": {"d": {"type": "string", "format": "date"}}
		}`
		dateInM = `{
			"type": "object",
			"properties": {
				"m": {
					"type": "object",
					"properties": {"d": {"type": "string", "format": "date"}}
				}
			}
		}`
	)

	reference := func(text string) niceyaml.SourceOption {
		return niceyaml.WithReferences(niceyaml.NewSourceFromString(text))
	}

	tcs := map[string]struct {
		schema string
		input  string
		err    string
		opts   []niceyaml.SourceOption
	}{
		"binary scalar": {
			schema: `{
				"type": "object",
				"properties": {"b": {"type": "string"}}
			}`,
			input: "b: !!binary aGk=",
		},
		"timestamp scalar": {
			schema: `{
				"type": "object",
				"properties": {"d": {"type": "string"}}
			}`,
			input: "d: !!timestamp 2024-01-01T00:00:00Z",
		},
		"date-only timestamp matches format date": {
			schema: date,
			input:  "d: !!timestamp 2001-12-14",
		},
		"date-only timestamp is no date-time": {
			schema: dateTime,
			input:  "d: !!timestamp 2001-12-14",
			err:    `1:16: $.d: string does not match format "date-time"`,
		},
		"midnight date-time timestamp keeps its time": {
			schema: dateTime,
			input:  "d: !!timestamp 2001-12-14T00:00:00Z",
		},
		"date-only timestamp in a sequence": {
			schema: `{
				"type": "object",
				"properties": {
					"d": {
						"type": "array",
						"items": {"type": "string", "format": "date"}
					}
				}
			}`,
			input: "d: [!!timestamp 2001-12-14]",
		},
		"date-only block scalar timestamp matches format date": {
			schema: date,
			input: stringtest.Input(`
				d: !!timestamp >-
				  2001-12-14
			`),
		},
		"repeated key keeps the later midnight date-time": {
			schema: dateTime,
			input: stringtest.Input(`
				d: !!timestamp 2001-12-14
				d: !!timestamp 2001-12-14T00:00:00Z
			`),
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
		},
		"repeated key keeps the later date": {
			schema: date,
			input: stringtest.Input(`
				d: !!timestamp 2001-12-14T00:00:00Z
				d: !!timestamp 2001-12-14
			`),
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
		},
		"tagged key keeps the later midnight date-time": {
			// The !!null tag makes the key x name the member null. A
			// decode reads both keys as null, so the source allows
			// duplicate keys.
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			schema: `{
				"type": "object",
				"properties": {"null": {"type": "string", "format": "date-time"}}
			}`,
			input: stringtest.Input(`
				null: !!timestamp 2001-12-14
				!!null x: !!timestamp 2001-12-14T00:00:00Z
			`),
		},
		"alias key keeps the later midnight date-time": {
			// The alias key names the member d, as its anchored value
			// does. A decode reads both keys as d, so the source allows
			// duplicate keys.
			opts:   []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			schema: dateTime,
			input: stringtest.Input(`
				a: &k d
				d: !!timestamp 2001-12-14
				*k : !!timestamp 2001-12-14T00:00:00Z
			`),
		},
		"merge key keeps the merged midnight date-time": {
			// The mapping does not write d, so the merge key sets it.
			schema: dateTime,
			input: stringtest.Input(`
				base: &base
				  d: !!timestamp 2001-12-14T00:00:00Z
				e: 1
				<<: *base
			`),
		},
		"date-only timestamp behind an alias matches format date": {
			schema: `{
				"type": "object",
				"properties": {
					"a": {"type": "string", "format": "date"},
					"d": {"type": "string", "format": "date"}
				}
			}`,
			input: stringtest.Input(`
				a: &x !!timestamp 2001-12-14
				d: *x
			`),
		},
		"date-only timestamp in an aliased mapping matches format date": {
			schema: dateInM,
			input: stringtest.Input(`
				base: &b {d: !!timestamp 2001-12-14}
				m: *b
			`),
		},
		"merged date-only timestamp matches format date": {
			schema: dateInM,
			input: stringtest.Input(`
				base: &b {d: !!timestamp 2001-12-14}
				m: {<<: *b}
			`),
		},
		"merged date hidden by a same-spelled key stays a date": {
			// The quoted key decodes to the member 0x10, so the merge
			// still sets the member 16.
			schema: `{
				"type": "object",
				"properties": {
					"m": {
						"type": "object",
						"properties": {"16": {"type": "string", "format": "date"}}
					}
				}
			}`,
			input: `m: {<<: {0x10: !!timestamp 2001-12-14}, "0x10": 5}`,
		},
		"merge sequence keeps the earlier source's date": {
			// An earlier merge source sets d in place of a later one.
			schema: dateInM,
			input: stringtest.Input(`
				b1: &b1
				  d: !!timestamp 2001-12-14
				b2: &b2
				  d: !!timestamp 2001-12-14T00:00:00Z
				m: {<<: [*b1, *b2]}
			`),
		},
		"merge sequence keeps the earlier source's midnight date-time": {
			schema: `{
				"type": "object",
				"properties": {
					"m": {
						"type": "object",
						"properties": {"d": {"type": "string", "format": "date-time"}}
					}
				}
			}`,
			input: stringtest.Input(`
				b1: &b1
				  d: !!timestamp 2001-12-14T00:00:00Z
				b2: &b2
				  d: !!timestamp 2001-12-14
				m: {<<: [*b1, *b2]}
			`),
		},
		// The scalar of a timestamp behind an alias of a reference document
		// does not stand in the document, so the timestamp keeps its time.
		"date-only timestamp of a reference document is a date-time": {
			schema: dateTime,
			input:  "d: *x",
			opts:   []niceyaml.SourceOption{reference("a: &x !!timestamp 2001-12-14")},
		},
		"date-only timestamp merged from a reference document is a date-time": {
			schema: dateTime,
			input:  "<<: *x",
			opts:   []niceyaml.SourceOption{reference("a: &x {d: !!timestamp 2001-12-14}")},
		},
		// The merge source that does not resolve in the document might set
		// d in place of the later source.
		"date-only timestamp merged after a source of a reference document is a date-time": {
			schema: dateTime,
			input: stringtest.Input(`
				base: &base {d: !!timestamp 2001-12-14}
				<<: [*x, *base]
			`),
			opts: []niceyaml.SourceOption{reference("a: &x {e: 1}")},
		},
		"binary scalar violating a constraint": {
			schema: `{
				"type": "object",
				"properties": {"n": {"type": "integer"}}
			}`,
			input: stringtest.Input(`
				b: !!binary aGk=
				n: notint
			`),
			err: `2:4: $.n: expected "integer", got "string"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema,
				schema.WithJSONSchemaOptions(jsonschema.WithFormats(true)))

			err := yamltest.FirstDocument(t, tc.input, tc.opts...).Validate(t.Context(), v)
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tc.err)
			require.NotErrorIs(t, err, schema.ErrValidate)
		})
	}
}

// requestSchema is a schema for the body of a request, which does not come
// from a document. A port of 0 breaks its minimum, and a body without a
// name breaks its required.
const requestSchema = `{
	"type": "object",
	"properties": {
		"port": {"type": "integer", "minimum": 1},
		"name": {"type": "string"}
	},
	"required": ["name"]
}`

var (
	// A document that holds a request with a port of 0 under the key
	// request.
	requestDocument = stringtest.LinesLF(
		"request:",
		"  port: 0",
	)

	// A sentinel that a caller wraps beside the error of a check.
	errPlaceCheck = errors.New("check")

	// The error of [failingMarshaler].
	errMarshal = errors.New("marshal")

	// Gives [registeredListen] a function in go-yaml's global registry.
	registerListen = sync.OnceFunc(func() {
		yaml.RegisterCustomMarshaler(func(registeredListen) ([]byte, error) {
			return []byte("registered"), nil
		})
	})

	// The error of [heldPanicMarshaler], which holds a panic that the
	// method recovered itself.
	errHeldPanic = fmt.Errorf("marshal: %w", &niceyaml.PanicError{Value: "held bug", Stack: []byte("stack")})
)

func TestSchema_ValidateValue(t *testing.T) {
	t.Parallel()

	v := compileSchema(t, requestSchema)

	// The value did not come from a document, so the error is bound to a
	// source without text or a name. Its text then names the path of each
	// violation wherever the error prints.
	tcs := map[string]struct {
		data       map[string]any
		want       string
		wantFormat string
		wantPaths  []string
	}{
		"one violation": {
			data:       map[string]any{"port": 0, "name": "x"},
			want:       "$.port: 0 is less than 1",
			wantFormat: "$.port: 0 is less than 1",
			wantPaths:  []string{"$.port"},
		},
		"two violations": {
			data: map[string]any{"port": 0},
			want: stringtest.JoinLF(
				"2 schema violations",
				"$.port: 0 is less than 1",
				`$.name: missing required property "name"`,
			),
			wantFormat: stringtest.JoinLF(
				"2 schema violations",
				"|-- $.port: 0 is less than 1",
				"`-- $.name: missing required property \"name\"",
			),
			wantPaths: []string{"$.port", "$.name"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := v.ValidateValue(t.Context(), tc.data)
			require.EqualError(t, err, tc.want)

			// A wrapper and a join keep the text of the error that they
			// hold, so each path shows through both.
			assert.Equal(t, tc.want, fmt.Sprintf("%v", err))
			require.EqualError(t, fmt.Errorf("invalid request: %w", err), "invalid request: "+tc.want)
			require.EqualError(t, errors.Join(errors.New("other failure"), err), "other failure\n"+tc.want)

			// The value is at fault, and errors.As finds the first
			// violation.
			assert.True(t, niceyaml.IsInvalid(err))
			require.NotErrorIs(t, err, schema.ErrValidate)

			assert.Equal(t, jsonschema.KeywordMinimum, requireViolation(t, err).Keyword)

			// The source does not hold a line to excerpt, so the tree does
			// not hold a line that says so.
			assert.Equal(t, tc.wantFormat, niceyaml.FormatError(err))
			assert.Equal(t, tc.wantFormat, fmt.Sprintf("%+v", err))

			bound := yamltest.RequireSourceError(t, err)
			assert.Empty(t, bound.Source().Name())
			assert.Zero(t, bound.Source().Lines().Len())

			var gotPaths []string

			for problem := range niceyaml.NewErrorTree(err).Problems() {
				require.NotNil(t, problem.Bound)

				_, ok := problem.Bound.Position()
				assert.False(t, ok)

				gotPaths = append(gotPaths, yamltest.PathOf(t, problem).String())
			}

			assert.Equal(t, tc.wantPaths, gotPaths)

			// The value did not come from a document, so no binding of the
			// result names a Node, a document, or the index of one.
			for _, b := range yamltest.BoundIn(err) {
				_, ok := b.Node()
				assert.False(t, ok)

				_, ok = b.Document()
				assert.False(t, ok)

				_, ok = b.DocumentIndex()
				assert.False(t, ok)

				// The reason for a path is the one of a document without
				// content, which FormatError leaves out.
				if _, hasPath := b.Path(); hasPath {
					require.ErrorIs(t, b.Unresolved(), paths.ErrNoDocument)
				}
			}
		})
	}

	t.Run("conforming value", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, v.ValidateValue(t.Context(), map[string]any{"port": 80, "name": "x"}))
	})

	t.Run("the result reads the same once a document placed it", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, requestDocument, niceyaml.WithName("app.yaml"))
		base := paths.Doc().Child("request")

		err := v.ValidateValue(t.Context(), map[string]any{"port": 0, "name": "x"})
		require.EqualError(t, err, "$.port: 0 is less than 1")

		got := doc.Bind(niceyaml.Rebase(err, base))
		require.EqualError(t, got, "app.yaml:2:9: $.request.port: 0 is less than 1")
		assert.NotSame(t, err, got)

		bound := yamltest.RequireSourceError(t, got)
		assert.Same(t, doc.Source(), bound.Source())

		// Rebase and Bind build a new error and do not change the result.
		require.EqualError(t, err, "$.port: 0 is less than 1")

		require.ErrorAs(t, err, &bound)
		assert.NotSame(t, doc.Source(), bound.Source())
	})

	t.Run("a value that does not encode is no fault", func(t *testing.T) {
		t.Parallel()

		// The encoder does not write a channel, so the check cannot run.
		err := v.ValidateValue(t.Context(), map[string]any{"port": 80, "name": make(chan int)})
		requireNoFault(t, err, schema.ErrValidate)
		require.ErrorIs(t, err, encoder.ErrEncode)
	})
}

// typedConfig names its fields by yaml tags that differ from its json
// tags.
type typedConfig struct {
	Mode   typedMode   `json:"MODE"   yaml:"mode,omitempty"`
	Tags   []string    `json:"TAGS"   yaml:"tags,omitempty"`
	Listen typedListen `json:"LISTEN" yaml:"listen"`
}

type typedListen struct {
	Port int `json:"PORT" yaml:"port"`
}

type typedMode string

// typedSlice and typedMap are typed containers that can hold themselves.
type (
	typedSlice []any
	typedMap   map[string]any
)

// cycleNode can point to itself through an encoded field.
type cycleNode struct {
	Next *cycleNode `yaml:"next"`
}

// sharedFields can hold one pointer in both of its fields.
type sharedFields struct {
	A *string `yaml:"a"`
	B *string `yaml:"b"`
}

// hiddenCycle can point to itself through a field that the encoder does not
// write.
type hiddenCycle struct {
	Self *hiddenCycle `yaml:"-"`
	A    string       `yaml:"a"`
}

// typedWrapper holds any value under the key x.
type typedWrapper struct {
	X any `yaml:"x"`
}

// typedDAG can point to one node through both of its fields.
type typedDAG struct {
	Left  *typedDAG `yaml:"left"`
	Right *typedDAG `yaml:"right"`
}

// newTypedDAG returns a chain of levels nodes, each of which points to the
// node after it through both of its fields. The encoder writes 2^levels
// copies of the last node.
func newTypedDAG(levels int) *typedDAG {
	var d *typedDAG

	for range levels {
		d = &typedDAG{Left: d, Right: d}
	}

	return d
}

// typedTree points back to its parent. Its MarshalYAML method writes only
// the name and the children, so the encoder does not follow the parent.
type typedTree struct {
	Parent   *typedTree   `yaml:"parent"`
	Name     string       `yaml:"name"`
	Children []*typedTree `yaml:"children"`
}

func (t *typedTree) MarshalYAML() (any, error) {
	return map[string]any{"name": t.Name, "children": t.Children}, nil
}

// selfMarshaler returns itself from its MarshalYAML method.
type selfMarshaler struct {
	Name string `yaml:"name"`
}

func (s *selfMarshaler) MarshalYAML() (any, error) {
	return []any{s}, nil
}

// freshSlice marshals as a new slice, which holds a binary of n bytes. Each
// call first collects the slices of earlier calls, so the slice can take the
// address of a collected one.
type freshSlice int

// MarshalYAML returns the slice.
func (n freshSlice) MarshalYAML() (any, error) {
	runtime.GC()

	return []any{taggedscalar.Binary(make([]byte, n))}, nil
}

// freshChain marshals as a new pointer to the count before it, and 0 as
// "end". Each call first collects the pointers that the walk left, so the
// pointer can take the address of a collected one.
type freshChain int

// MarshalYAML returns the pointer, or "end" for 0.
func (c freshChain) MarshalYAML() (any, error) {
	runtime.GC()

	if c == 0 {
		return "end", nil
	}

	next := new(any)
	*next = c - 1

	return next, nil
}

// endlessMarshaler returns a new value of its own type from each call of
// its MarshalYAML method.
type endlessMarshaler int

func (e endlessMarshaler) MarshalYAML(context.Context) (any, error) {
	return []any{e + 1}, nil
}

// sharedMarshaler writes the value that it holds from its MarshalYAML
// method.
type sharedMarshaler struct {
	value any
}

func (s sharedMarshaler) MarshalYAML() (any, error) {
	return s.value, nil
}

// levelsMarshaler writes the value that [nestedLevels] returns for its
// depth from its MarshalYAML method. Its kind is int, so a slice of it
// does not hold a pointer, map, or slice that the encoder follows.
type levelsMarshaler int

func (l levelsMarshaler) MarshalYAML() (any, error) {
	return nestedLevels(int(l)), nil
}

// nestedLevels returns a []any with depth levels. Each level lists the
// next level ten times, so the value expands to 10^depth scalars.
func nestedLevels(depth int) any {
	var levels any = []any{"x"}

	for range depth {
		level := make([]any, 10)
		for i := range level {
			level[i] = levels
		}

		levels = level
	}

	return levels
}

// taggedText writes itself as the YAML text that it holds, such as a tagged
// scalar.
type taggedText string

func (s taggedText) MarshalYAML() ([]byte, error) {
	return []byte(s), nil
}

// redactedKey is a key that writes a short text in place of its bytes.
type redactedKey []byte

func (redactedKey) MarshalText() ([]byte, error) {
	return []byte("k"), nil
}

// taggedFields holds the text of a !!timestamp and a !!binary.
type taggedFields struct {
	At   taggedText `yaml:"at"`
	Data taggedText `yaml:"data"`
}

// typedTimeout holds a duration, which the encoder writes as its text.
type typedTimeout struct {
	Timeout time.Duration `yaml:"timeout"`
}

// failingMarshaler returns errMarshal from its MarshalYAML method.
type failingMarshaler struct{}

func (failingMarshaler) MarshalYAML() (any, error) {
	return nil, errMarshal
}

// heldPanicMarshaler returns errHeldPanic, an error that holds a
// [*niceyaml.PanicError], from its MarshalYAML method.
type heldPanicMarshaler struct{}

func (heldPanicMarshaler) MarshalYAML() (any, error) {
	return nil, errHeldPanic
}

// panickingMarshaler panics in its MarshalYAML method.
type panickingMarshaler struct{}

func (panickingMarshaler) MarshalYAML() (any, error) {
	panic("marshal bug")
}

// panickingContextMarshaler panics in its MarshalYAML method, which takes
// a context.
type panickingContextMarshaler struct{}

func (panickingContextMarshaler) MarshalYAML(context.Context) (any, error) {
	panic("marshal bug")
}

// panickingText panics in its MarshalText method.
type panickingText struct{}

func (panickingText) MarshalText() ([]byte, error) {
	panic("marshal bug")
}

// registeredListen is a type that go-yaml's global registry of marshalers
// gives a function.
type registeredListen struct {
	Next *registeredListen `yaml:"next,omitempty"`
	Port int               `yaml:"port"`
}

// panickingListen holds a field whose MarshalYAML method panics.
type panickingListen struct {
	Listen panickingMarshaler `yaml:"listen"`
}

// panickingContextListen holds a field whose MarshalYAML method, which
// takes a context, panics.
type panickingContextListen struct {
	Listen panickingContextMarshaler `yaml:"listen"`
}

// jsonHidden can point to itself through a field that only its json tag
// hides from the encoder.
type jsonHidden struct {
	Self *jsonHidden `json:"-"`
	A    string      `yaml:"a"`
}

// embeddedListen is an unexported type that [typedEmbedded] embeds.
type embeddedListen struct {
	Listen typedListen `yaml:"listen"`
}

// typedEmbedded writes the fields of an unexported embedded struct inline.
type typedEmbedded struct {
	embeddedListen `yaml:",inline"` //nolint:unused // Only reflect reads the field.
}

// embeddedTags is an unexported named slice that [typedEmbeddedTags]
// embeds.
type embeddedTags []string

// typedEmbeddedTags embeds an unexported named slice, which makes the
// encoder panic.
type typedEmbeddedTags struct {
	embeddedTags `yaml:"tags"` //nolint:unused // Only reflect reads the field.
}

// typedRatio holds a float, which the encoder can write in exponent form.
type typedRatio struct {
	Ratio float64 `yaml:"ratio"`
}

func TestSchema_ValidateValue_Typed(t *testing.T) {
	t.Parallel()

	registerListen()

	v := compileSchema(t, `{
		"type": "object",
		"properties": {
			"listen": {
				"type": "object",
				"properties": {"port": {"type": "integer", "maximum": 65535}}
			},
			"mode": {"enum": ["fast", "slow"]},
			"tags": {"type": "array", "items": {"type": "string", "minLength": 1}},
			"at": {"type": "string", "pattern": "^2019-"},
			"data": {"const": "aGk="},
			"timeout": {"type": "string", "pattern": "^[0-9]+s$"},
			"ratio": {"type": "number"}
		}
	}`)

	at := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)

	namedTag := yamltest.FirstDocument(t, "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n").AST()
	namedTagMapping, ok := namedTag.(*ast.MappingNode)
	require.True(t, ok)

	// Each typed value checks as the document that the encoder writes for
	// it, so each path names a key by its yaml tag.
	tcs := map[string]struct {
		data any
		want string
	}{
		"struct": {
			data: typedConfig{Listen: typedListen{Port: 99999}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"pointer to a Node": {
			data: map[string]any{"listen": yamltest.FirstDocument(t, "port: 99999\n")},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"pointer to a struct": {
			data: &typedConfig{Listen: typedListen{Port: 99999}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"typed map": {
			data: map[string]typedListen{"listen": {Port: 99999}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"struct inside a map": {
			data: map[string]any{"listen": typedListen{Port: 99999}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"named scalar inside a map": {
			data: map[string]any{"mode": typedMode("medium")},
			want: "$.mode: value does not match any enum member",
		},
		"string slice inside a slice": {
			data: map[string]any{"tags": []any{[]string{"x"}}},
			want: `$.tags[0]: expected "string", got "array"`,
		},
		"string slice inside a map": {
			data: map[string]any{"tags": []string{"x", ""}},
			want: "$.tags[1]: string length 0 is less than 1",
		},
		"conforming struct": {
			data: &typedConfig{Mode: "fast", Tags: []string{"x"}, Listen: typedListen{Port: 80}},
		},
		"nil pointer": {
			data: (*typedConfig)(nil),
			want: `$: expected "object", got "null"`,
		},
		"struct inside an ordered mapping": {
			data: yaml.MapSlice{{Key: "listen", Value: typedListen{Port: 99999}}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		// The later of two items with one key sets the member, as in a
		// decode into a map.
		"ordered mapping whose later item breaks a constraint": {
			data: yaml.MapSlice{
				{Key: "listen", Value: typedListen{Port: 80}},
				{Key: "listen", Value: typedListen{Port: 99999}},
			},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		"ordered mapping whose earlier item breaks a constraint": {
			data: yaml.MapSlice{
				{Key: "listen", Value: typedListen{Port: 99999}},
				{Key: "listen", Value: typedListen{Port: 80}},
			},
		},
		// The encoder does not call a function that go-yaml's global
		// registry holds, so it writes the fields of the type.
		"type with a registered marshaler": {
			data: map[string]any{"listen": registeredListen{Port: 99999}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		// The encoder writes a zero Node as null.
		"zero Node without a pointer": {
			data: map[string]any{"mode": niceyaml.Node{}},
			want: "$.mode: value does not match any enum member",
		},
		// The decode of the encoded document yields a timestamp and a
		// !!binary, which check as their text.
		"timestamp and binary fields": {
			data: taggedFields{At: "!!timestamp 2020-01-02", Data: "!!binary aGk="},
			want: `$.at: string does not match pattern "^2019-"`,
		},
		// The encoder writes a duration and a time as one scalar of text.
		"duration field": {
			data: typedTimeout{Timeout: 1500 * time.Millisecond},
			want: `$.timeout: string does not match pattern "^[0-9]+s$"`,
		},
		"time pointer inside a map": {
			data: map[string]any{"at": &at},
			want: `$.at: string does not match pattern "^2019-"`,
		},
		"unexported embedded struct": {
			data: typedEmbedded{embeddedListen{Listen: typedListen{Port: 99999}}},
			want: "$.listen.port: 99999 is greater than 65535",
		},
		// The encoder writes a []byte inside a typed value as a sequence
		// of integers, not as base64 text.
		"bytes inside a struct": {
			data: struct {
				Data any `yaml:"data"`
			}{Data: []byte("hi")},
			want: "$.data: value does not match const",
		},
		"bytes inside a map": {
			data: map[string]any{"data": []byte("hi")},
		},
		"large float in exponent form": {
			data: typedRatio{Ratio: 1000000.0},
		},
		"small float in exponent form": {
			data: typedRatio{Ratio: 0.00001},
		},
		"float with a fraction": {
			data: typedRatio{Ratio: 0.5},
		},
		"float in exponent form inside a map": {
			data: map[string]any{"ratio": 0.00001},
		},
		// The decode reads a named tag handle that the encoded document
		// does not declare, as the encoder writes it.
		"AST node with a named tag handle": {
			data: map[string]any{"k": namedTagMapping.Values[0].Value},
		},
		"marshaler with a named tag handle": {
			data: struct {
				K taggedText `yaml:"k"`
			}{K: "!e!x 9"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := v.ValidateValue(t.Context(), tc.data)
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.want)
			assert.True(t, niceyaml.IsInvalid(err))
			require.ErrorIs(t, err, schema.ErrViolation)
			require.NotErrorIs(t, err, schema.ErrValidate)
		})
	}

	t.Run("a document places the result", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"mode: fast",
			"listen:",
			"  port: 80",
		), niceyaml.WithName("svc.yaml"))

		var cfg typedConfig

		require.NoError(t, doc.DecodeInto(t.Context(), &cfg))

		// A program sets the port after the decode, such as from its
		// environment.
		cfg.Listen.Port = 99999

		err := doc.Bind(v.ValidateValue(t.Context(), &cfg))
		require.EqualError(t, err, "svc.yaml:3:9: $.listen.port: 99999 is greater than 65535")
	})

	t.Run("values that do not encode are no fault", func(t *testing.T) {
		t.Parallel()

		// The check cannot run on a value that the encoder does not write,
		// and the error of the encoder is in the chain.
		tcs := map[string]struct {
			data any
			err  error
			want string
			// Holds the value of the panic whose PanicError the error
			// holds, or nil for an error without one.
			panicked any
		}{
			"channel inside an ordered mapping": {
				data: yaml.MapSlice{{Key: "mode", Value: make(chan int)}},
				err:  encoder.ErrEncode,
			},
			"channel inside a slice": {
				data: map[string]any{"tags": []any{make(chan int)}},
				err:  encoder.ErrEncode,
			},
			"Node without a pointer": {
				data: map[string]any{"listen": *yamltest.FirstDocument(t, "port: 80\n")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode niceyaml.Node: value does not encode: the type niceyaml.Node " +
					"does not encode without a pointer: hold a value of type *niceyaml.Node instead",
			},
			"marshaler that fails": {
				data: map[string]any{"listen": failingMarshaler{}},
				err:  errMarshal,
			},
			// The check counts a method that returns an error as one node,
			// also when the error holds a panic, and the encode returns
			// the error.
			"marshaler that fails with a held panic": {
				data: map[string]any{"listen": heldPanicMarshaler{}},
				err:  errHeldPanic,
				want: "validate schema: encode schema_test.heldPanicMarshaler: " +
					"value does not encode: marshal: panic: held bug",
				panicked: "held bug",
			},
			// The check calls each MarshalYAML method that returns a value
			// before the encode, and it returns a panic there as an error
			// that holds it.
			"marshaler that panics": {
				data: panickingMarshaler{},
				err:  schema.ErrValidate,
				want: "validate schema: the MarshalYAML method of " +
					"schema_test.panickingMarshaler panicked: marshal bug",
				panicked: "marshal bug",
			},
			"marshaler with a context that panics": {
				data: panickingContextMarshaler{},
				err:  schema.ErrValidate,
				want: "validate schema: the MarshalYAML method of " +
					"schema_test.panickingContextMarshaler panicked: marshal bug",
				panicked: "marshal bug",
			},
			"struct field whose marshaler panics": {
				data: panickingListen{},
				err:  schema.ErrValidate,
				want: "validate schema: the MarshalYAML method of " +
					"schema_test.panickingMarshaler panicked: marshal bug",
				panicked: "marshal bug",
			},
			"struct field whose marshaler with a context panics": {
				data: panickingContextListen{},
				err:  schema.ErrValidate,
				want: "validate schema: the MarshalYAML method of " +
					"schema_test.panickingContextMarshaler panicked: marshal bug",
				panicked: "marshal bug",
			},
			// The check does not call a MarshalText method, so the encode
			// returns its panic.
			"text marshaler that panics": {
				data:     map[string]any{"mode": panickingText{}},
				err:      schema.ErrValidate,
				panicked: "marshal bug",
			},
			// Go-yaml's encoder panics on this field, and the check
			// returns the panic as an error that holds it.
			"unexported embedded named slice": {
				data: typedEmbeddedTags{embeddedTags{"a"}},
				err:  schema.ErrValidate,
				want: "validate schema: encode schema_test.typedEmbeddedTags: encoder panicked: " +
					"reflect.Value.Interface: cannot return value obtained from unexported field or method",
				panicked: "reflect.Value.Interface: cannot return value obtained from unexported field or method",
			},
			// YAML cannot hold a string that is not UTF-8, so the encoder
			// refuses it.
			"named scalar of text that is not UTF-8": {
				data: map[string]any{"mode": typedMode("\xff")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode schema_test.typedMode: value does not encode: " +
					"string holds the byte 0xff, which is not UTF-8",
			},
			// A decode refuses text under the int tag, so the encoder
			// refuses it. The text of the error names the problem without
			// the position of the encoded text.
			"marshaler writing text under the int tag": {
				data: map[string]any{"listen": taggedText("!!int x")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode schema_test.taggedText: value does not encode: " +
					"scalar under the !!int tag: expected integer, got string",
			},
			// A decode refuses a merge key of a scalar.
			"marshaler writing a merge key of a scalar": {
				data: map[string]any{"listen": taggedText("<<: 1")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode schema_test.taggedText: value does not encode: " +
					"merge key reads a scalar, not a mapping",
			},
			// YAML allows only URI characters in a tag, and go-yaml reads
			// the tag as a local tag, so the encoder refuses it.
			"marshaler whose tag holds a control character": {
				data: map[string]any{"k": taggedText("!t\x01 v")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode schema_test.taggedText: value does not encode: " +
					`found invalid tag "!t\x01"`,
			},
			// Go-yaml's encoder writes the anchor of a marshaler as it is,
			// and a decode refuses the control character that it holds, so
			// the encoder refuses it.
			"marshaler whose anchor holds a control character": {
				data: map[string]any{"k": taggedText("&a\x01 v")},
				err:  encoder.ErrEncode,
				want: "validate schema: encode schema_test.taggedText: value does not encode: " +
					"found character U+0001 that YAML does not allow",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var err error

				require.NotPanics(t, func() { err = v.ValidateValue(t.Context(), tc.data) })
				requireNoFault(t, err, schema.ErrValidate)
				require.ErrorIs(t, err, tc.err)
				assert.False(t, niceyaml.IsInvalid(err))

				if tc.want != "" {
					require.EqualError(t, err, tc.want)
				}

				p, ok := errors.AsType[*niceyaml.PanicError](err)
				require.Equal(t, tc.panicked != nil, ok)

				if ok {
					assert.Equal(t, tc.panicked, p.Value)
					assert.NotEmpty(t, p.Stack)
				}
			})
		}
	})

	// The value is not at fault when the context ended, so the error of
	// the context is in the chain.
	t.Run("values checked after the context ended", func(t *testing.T) {
		t.Parallel()

		canceled, cancel := context.WithCancel(t.Context())
		cancel()

		expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
		t.Cleanup(stop)

		tcs := map[string]struct {
			ctx  context.Context //nolint:containedctx // Each case ends its context.
			data any
			err  error
		}{
			"conforming struct after a cancel": {
				ctx:  canceled,
				data: &typedConfig{Mode: "fast", Listen: typedListen{Port: 80}},
				err:  context.Canceled,
			},
			"struct breaking a constraint after a cancel": {
				ctx:  canceled,
				data: typedConfig{Listen: typedListen{Port: 99999}},
				err:  context.Canceled,
			},
			"struct inside a map after a deadline": {
				ctx:  expired,
				data: map[string]any{"listen": typedListen{Port: 80}},
				err:  context.DeadlineExceeded,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := v.ValidateValue(tc.ctx, tc.data)
				requireNoFault(t, err, schema.ErrValidate)
				require.ErrorIs(t, err, tc.err)
				assert.False(t, niceyaml.IsInvalid(err))
			})
		}
	})
}

func TestSchema_ValidateValue_InlineAlias(t *testing.T) {
	t.Parallel()

	type image struct {
		Image string `yaml:"image"`
	}

	type template struct {
		Spec *image `yaml:"spec,anchor=spec"`
	}

	type service struct {
		Base *image `yaml:",inline,alias"`
	}

	type config struct {
		Templates []template `yaml:"templates"`
		Services  []service  `yaml:"services"`
	}

	v := compileSchema(t, `{
		"properties": {
			"services": {"items": {"properties": {"image": {"pattern": "^ok"}}}}
		}
	}`)

	// The service holds the first template. The anchor of the second template
	// takes the name of the first anchor.
	tcs := map[string]struct {
		first  string
		second string
		want   string
	}{
		"service that breaks the pattern": {
			first:  "bad:1",
			second: "ok:1",
			want:   `$.services[0].image: string does not match pattern "^ok"`,
		},
		"service that matches the pattern": {
			first:  "ok:1",
			second: "bad:1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first, second := &image{Image: tc.first}, &image{Image: tc.second}

			err := v.ValidateValue(t.Context(), config{
				Templates: []template{{Spec: first}, {Spec: second}},
				Services:  []service{{Base: first}},
			})
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.want)
		})
	}
}

func TestSchema_ValidateValue_Place(t *testing.T) {
	t.Parallel()

	v := compileSchema(t, requestSchema)

	doc := yamltest.FirstDocument(t, requestDocument, niceyaml.WithName("app.yaml"))
	base := paths.Doc().Child("request")

	// A port of 0 breaks the schema once, and a request without a name
	// breaks it a second time.
	one := v.ValidateValue(t.Context(), map[string]any{"port": 0, "name": "x"})
	two := v.ValidateValue(t.Context(), map[string]any{"port": 0})

	// The result does not stand in a document, so Rebase and Bind place it
	// as they place an error that no source bound yet. Each path then shows
	// once, with or without a wrapper around the result.
	tcs := map[string]struct {
		result      error
		wantBound   string
		wantWrapped string
		// The result bound through the root without a Rebase, where each
		// path reads from the root of the document.
		wantRoot string
	}{
		"one violation": {
			result:      one,
			wantBound:   "app.yaml:2:9: $.request.port: 0 is less than 1",
			wantWrapped: "app.yaml:2:9: $.request.port: check: 0 is less than 1",
			wantRoot:    "app.yaml:1:1: $.port: 0 is less than 1",
		},
		"two violations": {
			result: two,
			wantBound: stringtest.JoinLF(
				"app.yaml: 2 schema violations",
				`app.yaml:1:1: $.request.name: missing required property "name"`,
				"app.yaml:2:9: $.request.port: 0 is less than 1",
			),
			wantWrapped: stringtest.JoinLF(
				"app.yaml: check: 2 schema violations",
				`app.yaml:1:1: $.request.name: missing required property "name"`,
				"app.yaml:2:9: $.request.port: 0 is less than 1",
			),
			wantRoot: stringtest.JoinLF(
				"app.yaml: 2 schema violations",
				"app.yaml:1:1: $.port: 0 is less than 1",
				`app.yaml:1:1: $.name: missing required property "name"`,
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.result

			placed := doc.Bind(niceyaml.Rebase(err, base))
			require.EqualError(t, placed, tc.wantBound)
			assert.True(t, niceyaml.IsInvalid(placed))

			var violation *schema.Violation

			require.ErrorAs(t, placed, &violation)
			yamltest.AssertBoundTo(t, doc.Source(), placed)

			require.EqualError(t,
				doc.Bind(niceyaml.Rebase(fmt.Errorf("check: %w", err), base)),
				tc.wantWrapped,
			)
			require.EqualError(t,
				doc.Bind(niceyaml.Rebase(fmt.Errorf("check: %w", fmt.Errorf("body: %w", err)), base)),
				strings.Replace(tc.wantWrapped, "check: ", "check: body: ", 1),
			)

			// A wrapper that names a sentinel beside the result reads as a
			// wrapper around only the result.
			require.EqualError(t,
				doc.Bind(niceyaml.Rebase(fmt.Errorf("%w: %w", errPlaceCheck, err), base)),
				tc.wantWrapped,
			)

			// A Node scoped to the value puts its own path in front, and
			// the root reads each path from the root of the document.
			require.EqualError(t, yamltest.At(t, doc, base).Bind(err), tc.wantBound)
			require.EqualError(t, doc.Bind(err), tc.wantRoot)

			// A summary and a join place each result that they hold.
			require.EqualError(t,
				doc.Bind(niceyaml.Rebase(errors.Join(err), base)),
				tc.wantBound,
			)
		})
	}

	t.Run("a wrapper keeps what it matches", func(t *testing.T) {
		t.Parallel()

		wrapped := &yamltest.CheckError{Err: one}
		require.EqualError(t, wrapped, "check: $.port: 0 is less than 1")

		placed := doc.Bind(niceyaml.Rebase(wrapped, base))
		require.EqualError(t, placed, "app.yaml:2:9: $.request.port: check: 0 is less than 1")
		require.ErrorIs(t, placed, wrapped)

		var got *yamltest.CheckError

		require.ErrorAs(t, placed, &got)
		assert.Same(t, wrapped, got)
	})

	t.Run("a wrapper keeps the errors beside the result", func(t *testing.T) {
		t.Parallel()

		typed := &yamltest.CheckError{Err: errPlaceCheck}

		placed := doc.Bind(niceyaml.Rebase(fmt.Errorf("%w: %w", typed, one), base))
		require.EqualError(t, placed, "app.yaml:2:9: $.request.port: check: check: 0 is less than 1")
		require.ErrorIs(t, placed, errPlaceCheck)
		assert.True(t, niceyaml.IsInvalid(placed))

		var got *yamltest.CheckError

		require.ErrorAs(t, placed, &got)
		assert.Same(t, typed, got)

		var violation *schema.Violation

		require.ErrorAs(t, placed, &violation)
	})

	t.Run("a wrapper that rewrites the text keeps its text", func(t *testing.T) {
		t.Parallel()

		// The text of each wrapper does not hold the text of the result, or
		// holds it twice, so a binding cannot remove a path from it. The
		// document still places every violation, and the wrapper keeps the
		// text that it wrote.
		tcs := map[string]struct {
			err  error
			want string
		}{
			"message of its own": {
				err:  yamltest.RewriteError{Err: one},
				want: "app.yaml:2:9: $.request.port: rewritten",
			},
			"message of its own above two violations": {
				err: yamltest.RewriteError{Err: two},
				want: stringtest.JoinLF(
					"app.yaml: rewritten",
					`app.yaml:1:1: $.request.name: missing required property "name"`,
					"app.yaml:2:9: $.request.port: 0 is less than 1",
				),
			},
			"message of its own beside a sentinel": {
				err:  fmt.Errorf("%w: %w", errPlaceCheck, yamltest.RewriteError{Err: one}),
				want: "app.yaml:2:9: $.request.port: check: rewritten",
			},
			"upper case": {
				err:  yamltest.UpperError{Err: one},
				want: "app.yaml:2:9: $.request.port: $.PORT: 0 IS LESS THAN 1",
			},
			"indented lines": {
				err: yamltest.IndentError{Err: two},
				want: stringtest.JoinLF(
					"app.yaml: validation:",
					"  2 schema violations",
					"  $.port: 0 is less than 1",
					`  $.name: missing required property "name"`,
					`app.yaml:1:1: $.request.name: missing required property "name"`,
					"app.yaml:2:9: $.request.port: 0 is less than 1",
				),
			},
			"text held twice": {
				err:  fmt.Errorf("%w (again: %s)", one, one.Error()),
				want: "app.yaml:2:9: $.request.port: $.port: 0 is less than 1 (again: $.port: 0 is less than 1)",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				placed := doc.Bind(niceyaml.Rebase(tc.err, base))
				require.EqualError(t, placed, tc.want)
				require.ErrorIs(t, placed, tc.err)
				assert.True(t, niceyaml.IsInvalid(placed))

				var violation *schema.Violation

				require.ErrorAs(t, placed, &violation)
				yamltest.AssertBoundTo(t, doc.Source(), placed)
			})
		}
	})

	t.Run("a Validate method returns the result", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			request placeRequest
			want    string
		}{
			"as it is": {
				request: placeRequest{schema: v},
				want:    "app.yaml:2:9: $.request.port: 0 is less than 1",
			},
			"under a message of its own": {
				request: placeRequest{schema: v, rewrite: true},
				want:    "app.yaml:2:9: $.request.port: rewritten",
			},
			"inside Invalid": {
				request: placeRequest{schema: v, invalid: true},
				want:    "app.yaml:2:9: $.request.port: 0 is less than 1",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				cfg := placeConfig{Request: tc.request}

				err := doc.DecodeInto(t.Context(), &cfg)
				require.EqualError(t, err, tc.want)
				assert.True(t, niceyaml.IsInvalid(err))
			})
		}
	})

	t.Run("an Error with no option places the result", func(t *testing.T) {
		t.Parallel()

		request := yamltest.At(t, doc, base)

		const want = "app.yaml:2:9: $.request.port: 0 is less than 1"

		// Invalid and Locate without an option do not add anything to the
		// result, so it places as it does without them.
		require.EqualError(t, request.Bind(niceyaml.Invalid(one)), want)
		require.EqualError(t, request.Bind(niceyaml.Locate(one)), want)
		require.EqualError(t, doc.Bind(niceyaml.Rebase(niceyaml.Invalid(one), base)), want)
		require.EqualError(t,
			doc.Bind(niceyaml.Rebase(fmt.Errorf("check: %w", niceyaml.Invalid(one)), base)),
			"app.yaml:2:9: $.request.port: check: 0 is less than 1",
		)
		require.EqualError(t,
			doc.Bind(niceyaml.Rebase(fmt.Errorf("%w: %w", errPlaceCheck, niceyaml.Locate(one)), base)),
			"app.yaml:2:9: $.request.port: check: 0 is less than 1",
		)

		yamltest.AssertBoundTo(t, doc.Source(), request.Bind(niceyaml.Invalid(one)))
	})

	t.Run("an Error with a location or details places the result", func(t *testing.T) {
		t.Parallel()

		at := niceyaml.AtPath(paths.Current())
		why := niceyaml.WithDetails(errors.New("the body of the request"))

		// An Error writes the message of the error that it wraps, so the
		// Error binds around the violations as it binds around errors that
		// no source bound yet. No line keeps a path from the value.
		tcs := map[string]struct {
			err         error
			want        string
			wantDetails []string
		}{
			// The violation keeps its own location for one violation, as
			// each does for two.
			"location above one violation": {
				err:  niceyaml.Invalid(one, at),
				want: "app.yaml:2:9: $.request.port: 0 is less than 1",
			},
			"location above two violations": {
				err: niceyaml.Invalid(two, at),
				want: stringtest.JoinLF(
					"app.yaml:1:1: $.request: 2 schema violations",
					`app.yaml:1:1: $.request.name: missing required property "name"`,
					"app.yaml:2:9: $.request.port: 0 is less than 1",
				),
			},
			"wrapper around a location": {
				err: fmt.Errorf("check: %w", niceyaml.Locate(two, at)),
				want: stringtest.JoinLF(
					"app.yaml:1:1: $.request: check: 2 schema violations",
					`app.yaml:1:1: $.request.name: missing required property "name"`,
					"app.yaml:2:9: $.request.port: 0 is less than 1",
				),
			},
			"details beside one violation": {
				err:         niceyaml.Locate(one, why),
				want:        "app.yaml:2:9: $.request.port: 0 is less than 1",
				wantDetails: []string{"the body of the request"},
			},
			"details beside two violations": {
				err: niceyaml.Invalid(two, why),
				want: stringtest.JoinLF(
					"app.yaml: 2 schema violations",
					`app.yaml:1:1: $.request.name: missing required property "name"`,
					"app.yaml:2:9: $.request.port: 0 is less than 1",
				),
				wantDetails: []string{"the body of the request"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				placed := doc.Bind(niceyaml.Rebase(tc.err, base))
				require.EqualError(t, placed, tc.want)
				assert.True(t, niceyaml.IsInvalid(placed))

				bound := yamltest.RequireSourceError(t, placed)

				var gotDetails []string

				for _, detail := range yamltest.DetailsOf(bound) {
					gotDetails = append(gotDetails, detail.Message())
				}

				assert.Equal(t, tc.wantDetails, gotDetails)

				for _, problem := range yamltest.ProblemsOf(bound) {
					assert.Same(t, doc.Source(), problem.Source())
				}
			})
		}
	})

	t.Run("a Validator returns the result", func(t *testing.T) {
		t.Parallel()

		check := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			return v.ValidateValue(ctx, map[string]any{"port": 0, "name": "x"})
		})

		err := yamltest.At(t, doc, base).Validate(t.Context(), check)
		require.EqualError(t, err, "app.yaml:2:9: $.request.port: 0 is less than 1")
	})

	t.Run("a summary and a detail place the results they hold", func(t *testing.T) {
		t.Parallel()

		unnamed := v.ValidateValue(t.Context(), map[string]any{"port": 80})

		summary := niceyaml.NewSummary("request checks", one, unnamed)
		require.EqualError(t, doc.Bind(niceyaml.Rebase(summary, base)), stringtest.JoinLF(
			"app.yaml: request checks",
			`app.yaml:1:1: $.request.name: missing required property "name"`,
			"app.yaml:2:9: $.request.port: 0 is less than 1",
		))

		detailed := niceyaml.NewError(
			"bad request",
			niceyaml.AtPath(base),
			niceyaml.WithDetails(niceyaml.Rebase(one, base)),
		)

		bound := yamltest.RequireSourceError(t, doc.Bind(detailed))
		require.Len(t, yamltest.DetailsOf(bound), 1)
		assert.Same(t, doc.Source(), yamltest.DetailsOf(bound)[0].Source())
	})

	t.Run("each violation places on its own", func(t *testing.T) {
		t.Parallel()

		result := yamltest.RequireSourceError(t, two)

		violations := yamltest.ProblemsOf(result)
		require.Len(t, violations, 2)

		// A caller that keeps only some of the violations places the ones
		// that it keeps, and each stands in the document as it does when
		// the caller places the whole result.
		want := []string{
			"app.yaml:2:9: $.request.port: 0 is less than 1",
			`app.yaml:1:1: $.request.name: missing required property "name"`,
		}

		for i, violation := range violations {
			placed := doc.Bind(niceyaml.Rebase(violation.Err, base))
			require.EqualError(t, placed, want[i])
			assert.True(t, niceyaml.IsInvalid(placed))
			yamltest.AssertBoundTo(t, doc.Source(), placed)

			// The violation itself remains bound to the source of the
			// result.
			assert.NotSame(t, doc.Source(), violation.Source())
		}

		kept := errors.Join(violations[1].Err, violations[0].Err)
		require.EqualError(t, yamltest.At(t, doc, base).Bind(kept), stringtest.JoinLF(want[1], want[0]))
	})

	t.Run("path names a key as the decoder does", func(t *testing.T) {
		t.Parallel()

		ports := compileSchema(t, `{"properties": {"ports": {"additionalProperties": {"minimum": 1}}}}`)
		hex := yamltest.FirstDocument(t, stringtest.LinesLF("ports:", "  0x10: 0"), niceyaml.WithName("app.yaml"))

		data, err := hex.Decode[any](t.Context())
		require.NoError(t, err)

		// The decoder names the key 0x10 as 16, and ValidateValue does not
		// read a source that spells it another way.
		err = ports.ValidateValue(t.Context(), data)

		located := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "$.ports.16", yamltest.PathOf(t, located).String())

		// A binding reads the names as the decoder does, so it finds the
		// entry and writes the path as the document spells it.
		require.EqualError(t, hex.Bind(err), "app.yaml:2:9: $.ports.0x10: 0 is less than 1")
		require.EqualError(t,
			hex.Bind(niceyaml.Rebase(err, paths.Doc())),
			"app.yaml:2:9: $.ports.0x10: 0 is less than 1",
		)
	})

	t.Run("names below a respelled key and an element", func(t *testing.T) {
		t.Parallel()

		cfg := compileSchema(t, `{
			"properties": {
				"ports": {"additionalProperties": {"required": ["name"], "properties": {"name": {"minLength": 1}}}},
				"items": {"items": {"propertyNames": {"maxLength": 1}}}
			}
		}`)
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"request:",
			"  ports:",
			"    0x10:",
			`      name: ""`,
			"    0x20: {}",
			"  items:",
			"    - {ab: 1}",
		), niceyaml.WithName("app.yaml"))
		base := paths.Doc().Child("request")

		data, err := yamltest.At(t, doc, base).Decode[any](t.Context())
		require.NoError(t, err)

		err = cfg.ValidateValue(t.Context(), data)

		// The unbound text names each value as the decoder does, and each
		// element as an index.
		require.EqualError(t, err, stringtest.JoinLF(
			"3 schema violations",
			`$.items[0].ab~: property name "ab" is invalid`,
			"$.ports.16.name: string length 0 is less than 1",
			`$.ports.32.name: missing required property "name"`,
		))

		require.EqualError(t, doc.Bind(niceyaml.Rebase(err, base)), stringtest.JoinLF(
			"app.yaml: 3 schema violations",
			"app.yaml:4:13: $.request.ports.0x10.name: string length 0 is less than 1",
			`app.yaml:5:5: $.request.ports.0x20.name: missing required property "name"`,
			`app.yaml:7:8: $.request.items[0].ab~: property name "ab" is invalid`,
		))
	})
}

// placeConfig holds a [placeRequest] under the key request.
type placeConfig struct {
	Request placeRequest `yaml:"request"`
}

// placeRequest checks itself against a schema that the test sets before the
// decode, and returns what ValidateValue returns. With invalid, it returns
// that result inside [niceyaml.Invalid] without an option. With rewrite, it
// returns that result inside a [yamltest.RewriteError]. The encoder writes
// an empty name, so the request passes the required keyword.
type placeRequest struct {
	schema *schema.Schema

	Name string `yaml:"name"`
	Port int    `yaml:"port"`

	invalid bool
	rewrite bool
}

func (r placeRequest) Validate() error {
	err := r.schema.ValidateValue(context.Background(), r)

	switch {
	case r.invalid:
		return niceyaml.Invalid(err)

	case r.rewrite:
		return yamltest.RewriteError{Err: err}
	}

	//nolint:wrapcheck // The test checks where a decode places the result as it is.
	return err
}

func TestSchema_ValidateValue_OrderedMap(t *testing.T) {
	t.Parallel()

	// A decode with niceyaml.WithYAMLOrderedMaps yields yaml.MapSlice for
	// every mapping, which the JSON Schema validator does not accept.
	// ValidateValue converts each one to a map with the same members, so
	// the schema checks the data as it checks a plain decode.
	//
	// Each level of the bomb maps ten keys to the level under it, so the
	// last level expands to 10^4 mappings.
	var bomb strings.Builder

	bomb.WriteString("l0: &l0 {a: x}\n")

	for level := 1; level <= 4; level++ {
		members := make([]string, 0, 10)
		for i := range 10 {
			members = append(members, fmt.Sprintf("k%d: *l%d", i, level-1))
		}

		fmt.Fprintf(&bomb, "l%d: &l%d {%s}\n", level, level, strings.Join(members, ", "))
	}

	// Two cases share a schema, which takes a string for the member a.
	const stringA = `{
		"type": "object",
		"properties": {"a": {"type": "string"}}
	}`

	tcs := map[string]struct {
		schema    string
		input     string
		err       string
		excessive bool
	}{
		"conforming ordered mapping": {
			schema: stringA,
			input:  "a: x",
		},
		"top-level violation": {
			schema: stringA,
			input:  "a: 1",
			err:    `$.a: expected "string", got "integer"`,
		},
		"nested ordered mapping": {
			schema: `{
				"type": "object",
				"properties": {
					"n": {
						"type": "object",
						"properties": {"b": {"type": "integer"}}
					}
				}
			}`,
			input: "n: {b: notint}",
			err:   `$.n.b: expected "integer", got "string"`,
		},
		"ordered mapping inside a sequence": {
			schema: `{
				"type": "object",
				"properties": {
					"items": {
						"type": "array",
						"items": {
							"type": "object",
							"properties": {"b": {"type": "integer"}}
						}
					}
				}
			}`,
			input: "items: [{b: notint}]",
			err:   `$.items[0].b: expected "integer", got "string"`,
		},
		"binary scalar inside ordered mapping": {
			schema: `{
				"type": "object",
				"properties": {"b": {"type": "string"}}
			}`,
			input: "b: !!binary aGk=",
		},
		"alias bomb of ordered mappings": {
			schema:    `{"type": "object"}`,
			input:     bomb.String(),
			excessive: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)

			// The source turns the alias limit off, so the bomb decodes.
			// ValidateValue does not take a source, and it still applies
			// the limit to the value.
			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithAliasLimit(false))

			data, err := doc.Decode[any](t.Context(), niceyaml.WithYAMLOrderedMaps(true))
			require.NoError(t, err)

			err = v.ValidateValue(t.Context(), data)

			switch {
			case tc.excessive:
				requireExcessiveAliasing(t, err)

			case tc.err != "":
				require.EqualError(t, err, tc.err)
				require.NotErrorIs(t, err, schema.ErrValidate)

			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestSchema_Check_OrderedMapDates(t *testing.T) {
	t.Parallel()

	// The niceyaml.WithYAMLOrderedMaps option reaches the decode that gets
	// it and not the decode that the schema runs. So the schema reads plain
	// maps, and a date-only timestamp under a key that the decoder respells
	// keeps its full-date spelling.
	v := compileSchema(t,
		`{"additionalProperties": {"type": "string", "format": "date"}}`,
		schema.WithJSONSchemaOptions(jsonschema.WithFormats(true)))

	tcs := map[string]struct {
		input string
	}{
		"hexadecimal key": {input: "0x10: !!timestamp 2001-12-14\n"},
		"null key":        {input: "~: !!timestamp 2001-12-14\n"},
		"bool-tagged key": {input: "!!bool yes: !!timestamp 2001-12-14\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			_, err := doc.Decode[any](t.Context(),
				niceyaml.WithYAMLOrderedMaps(true),
				niceyaml.WithValidator(v),
			)
			require.NoError(t, err)
		})
	}
}

func TestSchema_AliasExpansion(t *testing.T) {
	t.Parallel()

	// A decode shares an anchored map, slice, or !!binary between its
	// aliases. So each alias adds a full copy of the anchored value to the
	// data that the validator reads, and each level of aliases nested in
	// aliases multiplies it. Validation rejects such a value before it
	// checks it, and rejects a value that contains itself.
	t.Run("documents", func(t *testing.T) {
		t.Parallel()

		// Each document from binaryAliases anchors size bytes as a
		// !!binary and lists count aliases of it.
		binaryAliases := func(size, count int) string {
			text := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xab}, size))

			return stringtest.LinesLF(
				"bin: &bin !!binary "+text,
				"list: "+yamltest.FlowSequence("*bin", count),
			)
		}

		tcs := map[string]struct {
			schema    string
			input     string
			err       string
			excessive bool
		}{
			"alias bomb": {
				schema:    `{"type": "object"}`,
				input:     yamltest.AliasLevels(8),
				excessive: true,
			},
			"binary aliased many times": {
				// Each alias adds the 22 KB of base64 text again.
				schema:    `{"type": "object"}`,
				input:     binaryAliases(16<<10, 1000),
				excessive: true,
			},
			"binary aliased a few times": {
				// The aliases make up nine tenths of the base64 text, which
				// is within the limit.
				schema: `{"properties": {"list": {"items": {"type": "string"}}}}`,
				input:  binaryAliases(4<<10, 10),
			},
			"small mapping aliased in each item of a long list": {
				// Each alias counts as a node of the document, so the 150
				// aliases are a small enough share of what a decode reads.
				schema: `{"properties": {"matrix": {"items": {"required": ["os"]}}}}`,
				input: stringtest.LinesLF(
					"base: &b {os: linux, arch: amd64, go: stable, cgo: false}",
					"matrix:",
				) + strings.Repeat("  - *b\n", 150),
			},
			"anchor reused a few times": {
				schema: `{
					"type": "object",
					"additionalProperties": {
						"type": "object",
						"properties": {"a": {"type": "string"}}
					}
				}`,
				input: stringtest.Input(`
					base: &b {a: 1}
					x1: *b
					x2: *b
					x3: *b
				`),
				err: "4 schema violations",
			},
			"alias to a sibling in an anchor": {
				schema: `{
					"properties": {
						"base": {"properties": {"health": {"type": "integer"}}}
					}
				}`,
				input: stringtest.Input(`
					base: &b
					  port: &p 80
					  health: *p
				`),
			},
			"merge keys": {
				schema: `{
					"type": "object",
					"additionalProperties": {
						"type": "object",
						"required": ["name", "replicas"]
					}
				}`,
				input: stringtest.Input(`
					defaults: &defaults {name: app, replicas: 1}
					dev:
					  <<: *defaults
					staging:
					  <<: *defaults
					  replicas: 2
					prod:
					  <<: *defaults
					  replicas: 3
				`),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				v := compileSchema(t, tc.schema)
				doc := yamltest.FirstDocument(t, tc.input)

				// A source with the alias limit off decodes the value that
				// ValidateValue checks, and ValidateValue still applies the
				// limit to it.
				trusted := yamltest.FirstDocument(t, tc.input, niceyaml.WithAliasLimit(false))

				data, err := trusted.Decode[any](t.Context())
				require.NoError(t, err)

				for _, err := range []error{
					doc.Validate(t.Context(), v),
					v.ValidateValue(t.Context(), data),
				} {
					switch {
					case tc.excessive:
						requireExcessiveAliasing(t, err)

					case tc.err != "":
						require.ErrorContains(t, err, tc.err)
						require.NotErrorIs(t, err, schema.ErrValidate)

					default:
						require.NoError(t, err)
					}
				}
			})
		}
	})

	// The decoder writes out in full what an alias refers to when it
	// spells a key or a !!str value that holds one. It also reads a
	// mapping that a merge key brings in again at every merge. Such a
	// document costs its expanded size while it decodes, and the decoded
	// value might not share anything, as when a later key replaces the
	// member that held the anchors. Each case runs Check alone, because a
	// decode of the document pays that cost.
	t.Run("decoded aliases", func(t *testing.T) {
		t.Parallel()

		// The alias key *k spells a, so it replaces the member that holds
		// the levels, and the decoded value does not hold them.
		lists := "k: &k a\n" + yamltest.AliasLevels(7) + "*k : small\n"

		// The mapping under b writes the last level as a key.
		keyed := lists + yamltest.AliasKey("b", 7)

		// The sequence k lists 500 aliases to a scalar of 2000 bytes.
		scalarAliases := stringtest.LinesLF(
			"a: &a "+strings.Repeat("x", 2000),
			"k: &k "+yamltest.FlowSequence("*a", 500),
		)

		v := compileSchema(t, `{"maxProperties": 5}`)

		tcs := map[string]struct {
			path      paths.Path
			input     string
			excessive bool
		}{
			"alias bomb as mapping key": {
				input:     keyed,
				excessive: true,
			},
			"alias bomb as flow mapping key": {
				input:     lists + "b: {*l7 : v}\n",
				excessive: true,
			},
			"alias bomb under a string tag": {
				input:     lists + "b: !!str *l7\n",
				excessive: true,
			},
			"merge key bomb": {
				input:     yamltest.MergeLevels(7),
				excessive: true,
			},
			"node holding an alias with a bomb outside it": {
				// A decode of a node that holds an alias reads the whole
				// document to find the anchor.
				path:      paths.Current().Child("c"),
				input:     keyed + "c: [*k]\n",
				excessive: true,
			},
			"alias to a small sequence as mapping key": {input: stringtest.LinesLF("s: &s [a, b]", "*s : v")},
			// The key holds a copy of the long scalar for each alias.
			"scalar aliases written out in a key": {
				input:     scalarAliases + "m: {? *k : v}\n",
				excessive: true,
			},
			"scalar aliases in a value": {input: scalarAliases + "m: {n: *k}\n"},
			// The decoder reads an alias inside the content of its own
			// anchor as null, so each such alias reads one node.
			"aliases inside their own anchor": {
				input: "x: &x [" + strings.Repeat("a, ", 10) + strings.Repeat("*x, ", 299) + "*x]\n",
			},
			"aliases to the anchor of a mapping inside it": {
				input: stringtest.LinesLF(
					"tree: &t",
					"  name: root",
					"  children:",
				) + strings.Repeat("    - {name: c, parent: *t}\n", 120),
			},
			"aliases to an enclosing anchor inside a nested one": {
				input: "a: &A {inner: &B " + yamltest.FlowSequence("*A", 300) + "}\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.path)

				err := doc.Validate(t.Context(), v)
				if !tc.excessive {
					require.NoError(t, err)

					return
				}

				requireExcessiveAliasing(t, err)
			})
		}

		// The document keeps its count for every Node of it. So the alias
		// limit treats each Node that holds an alias as it treats the whole
		// document, even when several check at once. A Node without an
		// alias decodes on its own.
		t.Run("nodes of one document", func(t *testing.T) {
			t.Parallel()

			bomb := yamltest.FirstDocument(t, keyed+stringtest.LinesLF(
				"c: [*k]",
				"d: [*k]",
				"e: [x]",
			))

			// The 200 aliases in list repeat a sequence of 1000 numbers,
			// so they make up more of list than the limit allows. The 2000
			// numbers in filler keep their share of the document within
			// it.
			diluted := yamltest.FirstDocument(t, stringtest.LinesLF(
				"filler: "+yamltest.FlowSequence("0", 2000),
				"big: &big "+yamltest.FlowSequence("0", 1000),
				"list: "+yamltest.FlowSequence("*big", 200),
			))

			// The base64 text of 16 KB of bytes, which takes 22 KB.
			text := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xab}, 16<<10))

			// The 1000 aliases in list each repeat the base64 text, and
			// other holds one more.
			binary := yamltest.FirstDocument(t, stringtest.LinesLF(
				"bin: &bin !!binary "+text,
				"list: "+yamltest.FlowSequence("*bin", 1000),
				"other: [*bin]",
			))

			// The aliases repeat the same text through the tagged alias
			// under s.
			chained := yamltest.FirstDocument(t, stringtest.LinesLF(
				"bin: &bin !!binary "+text,
				"s: &s !foo *bin",
				"list: "+yamltest.FlowSequence("*s", 1000),
				"other: [*s]",
			))

			tcs := map[string]struct {
				doc       *niceyaml.Node
				path      paths.Path
				excessive bool
			}{
				"first node holding an alias": {
					doc:       bomb,
					path:      paths.Current().Child("c"),
					excessive: true,
				},
				"second node holding an alias": {
					doc:       bomb,
					path:      paths.Current().Child("d"),
					excessive: true,
				},
				"node without an alias": {
					doc:  bomb,
					path: paths.Current().Child("e"),
				},
				"document diluting its aliases": {doc: diluted},
				"node of a document diluting its aliases": {
					doc:  diluted,
					path: paths.Current().Child("list"),
				},
				"node with one alias to a binary aliased many times": {
					doc:       binary,
					path:      paths.Current().Child("other"),
					excessive: true,
				},
				"document with aliases to a tag over an alias to a binary": {
					doc:       chained,
					excessive: true,
				},
				"node of aliases to a tag over an alias to a binary": {
					doc:       chained,
					path:      paths.Current().Child("list"),
					excessive: true,
				},
				"node with one alias to a tag over an alias to a binary": {
					doc:       chained,
					path:      paths.Current().Child("other"),
					excessive: true,
				},
			}

			for name, tc := range tcs {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					node := yamltest.AtOrSelf(t, tc.doc, tc.path)

					for range 2 {
						err := node.Validate(t.Context(), v)
						if !tc.excessive {
							require.NoError(t, err)

							continue
						}

						requireExcessiveAliasing(t, err)
					}
				})
			}
		})
	})

	// A source with the alias limit off decodes and validates a document
	// that the limit refuses. The schema then reads every use of every
	// alias, so each case is small.
	t.Run("sources with the limit off", func(t *testing.T) {
		t.Parallel()

		v := compileSchema(t, `{"type": ["object", "array"]}`)

		tcs := map[string]struct {
			path  paths.Path
			input string
		}{
			"alias bomb": {input: yamltest.AliasLevels(4)},
			"node of an alias bomb": {
				path:  paths.Current().Child("a").Index(4),
				input: yamltest.AliasLevels(4),
			},
			"merge key bomb":            {input: yamltest.MergeLevels(4)},
			"alias bomb as mapping key": {input: yamltest.AliasLevels(4) + yamltest.AliasKey("b", 4)},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.path)

				requireExcessiveAliasing(t, doc.Validate(t.Context(), v))

				trusted := yamltest.FirstDocument(t, tc.input, niceyaml.WithAliasLimit(false))
				trusted = yamltest.AtOrSelf(t, trusted, tc.path)

				require.NoError(t, trusted.Validate(t.Context(), v))

				// The schema passes as a validator of a decode too, and
				// the decode then reads the node.
				data, err := trusted.Decode[any](t.Context(), niceyaml.WithValidator(v))
				require.NoError(t, err)
				assert.NotEmpty(t, data)
			})
		}
	})

	// The count of a document reads through each alias that a reference
	// document resolves. The decode that Check runs thus refuses the
	// document at the alias that repeats the most.
	t.Run("reference aliases", func(t *testing.T) {
		t.Parallel()

		// The anchored mapping of the reference document holds 1000
		// entries.
		refs := yamltest.References("defaults: &defaults\n" + yamltest.GenerateLines(1000, "  k%d: v"))
		v := compileSchema(t, `{"maxProperties": 5}`)

		// The refusal binds at an alias of the document, even for a node
		// under the root.
		tcs := map[string]struct {
			path  paths.Path
			input string
			// The message of the refusal, or empty for a document within
			// the limit.
			want string
		}{
			"aliases to a mapping of a reference document": {
				input: "items: " + yamltest.FlowSequence("*defaults", 300) + "\n",
				want:  "app.yaml:1:9: aliases expand the document past the alias limit",
			},
			"node of aliases to a mapping of a reference document": {
				path:  paths.Current().Child("items"),
				input: "items: " + yamltest.FlowSequence("*defaults", 300) + "\n",
				want:  "app.yaml:1:9: aliases expand the document past the alias limit",
			},
			"aliases to an anchor on a tagged alias to a reference document": {
				input: stringtest.LinesLF(
					"local: &local !foo *defaults",
					"items: "+yamltest.FlowSequence("*local", 300),
				),
				want: "app.yaml:2:9: aliases expand the document past the alias limit",
			},
			"a few aliases to a mapping of a reference document": {
				input: "items: " + yamltest.FlowSequence("*defaults", 2) + "\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				root := yamltest.FirstDocument(t, tc.input, refs, niceyaml.WithName("app.yaml"))
				doc := yamltest.AtOrSelf(t, root, tc.path)

				// A rule of the root that returns the Check result of the
				// node as its own.
				rule := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
					return v.Check(ctx, doc)
				})

				_, err := doc.Decode[any](t.Context(), niceyaml.WithValidator(v))
				if tc.want == "" {
					require.NoError(t, err)
					require.NoError(t, v.Check(t.Context(), doc))
					require.NoError(t, root.Validate(t.Context(), rule))

					return
				}

				require.EqualError(t, err, tc.want)
				requireExcessiveAliasing(t, err)

				// A direct call to Check binds the refusal at the node, as
				// Validate does, so the rule reports it at the node too.
				require.EqualError(t, doc.Validate(t.Context(), v), tc.want)

				direct := v.Check(t.Context(), doc)
				require.EqualError(t, direct, tc.want)
				requireExcessiveAliasing(t, direct)

				require.EqualError(t, root.Validate(t.Context(), rule), tc.want)

				// With the alias limit off, the schema reads every use of
				// the mapping and the document conforms.
				trusted := yamltest.FirstDocument(t, tc.input, refs, niceyaml.WithAliasLimit(false))
				trusted = yamltest.AtOrSelf(t, trusted, tc.path)

				_, err = trusted.Decode[any](t.Context(), niceyaml.WithValidator(v))
				require.NoError(t, err)
			})
		}
	})

	t.Run("values", func(t *testing.T) {
		t.Parallel()

		v := compileSchema(t, `{
			"properties": {
				"a": {"type": "string"},
				"b": {"type": "string"}
			}
		}`)

		selfMap := map[string]any{}
		selfMap["self"] = selfMap

		selfSlice := make([]any, 1)
		selfSlice[0] = selfSlice

		outerMap := map[string]any{}
		outerMap["list"] = []any{outerMap}

		bin := []byte("hi")

		selfNode := &cycleNode{}
		selfNode.Next = selfNode

		registerListen()

		selfRegistered := &registeredListen{}
		selfRegistered.Next = selfRegistered

		selfTyped := typedSlice{nil}
		selfTyped[0] = selfTyped

		selfTypedMap := typedMap{}
		selfTypedMap["self"] = selfTypedMap

		outerTyped := map[string]any{}
		outerTyped["list"] = []map[string]any{outerTyped}

		shared := "x"
		hidden := &hiddenCycle{A: "x"}
		hidden.Self = hidden

		selfMarshal := &selfMarshaler{Name: "x"}

		root := &typedTree{Name: "root"}
		root.Children = []*typedTree{{Name: "kid", Parent: root}}

		sharedLevels := nestedLevels(6)

		jsonSelf := &jsonHidden{A: "x"}
		jsonSelf.Self = jsonSelf

		// A Node and a Source write their decoded value, which shares the
		// value of each anchor among its aliases.
		levels := yamltest.AliasLevels(7)
		trustedSource := niceyaml.NewSourceFromString(levels, niceyaml.WithAliasLimit(false))

		trustedNode, err := trustedSource.Document()
		require.NoError(t, err)

		// Each source from binarySource anchors size bytes as a !!binary
		// and lists count aliases of it. The value of a Node writes the
		// base64 text of the bytes at each alias.
		binarySource := func(size, count int) *niceyaml.Source {
			text := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xab}, size))

			return niceyaml.NewSourceFromString(stringtest.LinesLF(
				"bin: &bin !!binary "+text,
				"list: "+yamltest.FlowSequence("*bin", count),
			), niceyaml.WithAliasLimit(false))
		}

		binarySourceBomb := binarySource(16<<10, 1000)

		binaryNodeBomb, err := binarySourceBomb.Document()
		require.NoError(t, err)

		binaryNodeFew, err := binarySource(4<<10, 10).Document()
		require.NoError(t, err)

		// Each element shares the bytes of one address, as an assignment
		// of a net.IP shares them. Counted as base64 text, the uses would
		// pass the limit.
		gateways := make([]net.IP, 25000)
		gateway := net.ParseIP("10.0.0.1")

		for i := range gateways {
			gateways[i] = gateway
		}

		// Each element shares the 4 KB of one key, but writes one
		// character.
		keys := make([]redactedKey, 300)
		key := redactedKey(bytes.Repeat([]byte{0xab}, 4<<10))

		for i := range keys {
			keys[i] = key
		}

		tcs := map[string]struct {
			data      any
			err       error
			excessive bool
		}{
			"map containing itself": {
				data: selfMap,
				err:  schema.ErrValidate,
			},
			"slice containing itself": {
				data: selfSlice,
				err:  schema.ErrValidate,
			},
			"map containing itself through a slice": {
				data: outerMap,
				err:  schema.ErrValidate,
			},
			"bytes under two keys": {data: map[string]any{"a": bin, "b": bin}},
			// A key that is not a string appears in full as the member
			// name, so it counts as a value does.
			"ordered mapping key containing itself": {
				data: yaml.MapSlice{{Key: selfSlice, Value: 1}},
				err:  schema.ErrValidate,
			},
			"ordered mapping key sharing a slice": {
				data:      yaml.MapSlice{{Key: sharedLevels, Value: 1}},
				excessive: true,
			},
			// The encoder writes a typed value in full, so the check
			// refuses one that contains itself before the encode.
			"pointer containing itself": {
				data: selfNode,
				err:  schema.ErrValidate,
			},
			"typed slice containing itself": {
				data: map[string]any{"a": selfTyped},
				err:  schema.ErrValidate,
			},
			"typed map containing itself": {
				data: selfTypedMap,
				err:  schema.ErrValidate,
			},
			"map containing itself through a typed slice": {
				data: outerTyped,
				err:  schema.ErrValidate,
			},
			"ordered mapping value containing itself": {
				data: yaml.MapSlice{{Key: "a", Value: selfSlice}},
				err:  schema.ErrValidate,
			},
			"typed map key containing itself": {
				data: map[*cycleNode]string{selfNode: "x"},
				err:  schema.ErrValidate,
			},
			"pointer under two fields": {data: sharedFields{A: &shared, B: &shared}},
			// The encoder does not write a field tagged "-".
			"skipped field containing the value": {data: hidden},
			// The encoder writes each use of a shared value in full, so
			// the check counts each use of one inside a typed value.
			"struct holding a shared slice": {
				data:      typedWrapper{X: sharedLevels},
				excessive: true,
			},
			"struct holding a shared slice inside a map": {
				data:      map[string]any{"x": []typedWrapper{{X: sharedLevels}}},
				excessive: true,
			},
			"pointers sharing a node": {
				data:      newTypedDAG(20),
				excessive: true,
			},
			"a few pointers sharing a node": {data: newTypedDAG(4)},
			// The check follows the value that a MarshalYAML method
			// returns, as the encoder does.
			"marshaler leaving out a parent": {data: root},
			"marshaler returning itself": {
				data: selfMarshal,
				err:  schema.ErrValidate,
			},
			"marshaler returning a new value each time": {
				data: endlessMarshaler(0),
				err:  schema.ErrValidate,
			},
			// Each call returns a value of its own, so the check does not
			// count one as a use of another, and it does not find a cycle.
			"marshalers returning new slices":              {data: slices.Repeat([]freshSlice{30 << 10}, 100)},
			"marshalers returning new pointers in a chain": {data: freshChain(50)},
			"marshaler returning a shared slice": {
				data:      sharedMarshaler{value: sharedLevels},
				excessive: true,
			},
			// The check calls the method of each element of a slice of a
			// scalar kind, as the encoder does.
			"slice of a named int whose marshaler returns a shared slice": {
				data:      map[string]any{"x": []levelsMarshaler{0, 6}},
				excessive: true,
			},
			"slice of a named int whose marshaler returns a small slice": {
				data: map[string]any{"x": []levelsMarshaler{1, 1}},
			},
			// The encoder reads the json tag of a field without a yaml
			// tag, so it does not write this field.
			"field that its json tag skips containing the value": {data: jsonSelf},
			// The limit applies to a value of a source with the limit off.
			"node of a source with the limit off": {
				data:      trustedNode,
				excessive: true,
			},
			"node of a source with the limit off inside a map": {
				data:      map[string]any{"cfg": trustedNode},
				excessive: true,
			},
			"node of a source with the limit off inside a struct": {
				data:      typedWrapper{X: trustedNode},
				excessive: true,
			},
			"source with the limit off": {
				data:      trustedSource,
				excessive: true,
			},
			// A binary counts one node per character of its base64 text at
			// each alias, as it does in a decoded value.
			"node of a source with the limit off aliasing a binary": {
				data:      binaryNodeBomb,
				excessive: true,
			},
			"node aliasing a binary inside a map": {
				data:      map[string]any{"cfg": binaryNodeBomb},
				excessive: true,
			},
			"source with the limit off aliasing a binary": {
				data:      binarySourceBomb,
				excessive: true,
			},
			"node aliasing a binary a few times": {data: binaryNodeFew},
			// A byte slice that writes its text through a method counts as
			// one node at each use, as a string does.
			"shared address used many times":  {data: map[string]any{"gateways": gateways}},
			"shared key writing a short text": {data: map[string]any{"keys": keys}},
			// The walk follows the fields of a type that only go-yaml's
			// global registry gives a function.
			"type with a registered marshaler containing itself": {
				data: selfRegistered,
				err:  schema.ErrValidate,
			},
			// The encoder applies the limit to the text that a MarshalYAML
			// method writes.
			"marshaler writing text past the limit": {
				data:      map[string]any{"a": taggedText(levels)},
				excessive: true,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := v.ValidateValue(t.Context(), tc.data)

				switch {
				case tc.excessive:
					requireExcessiveAliasing(t, err)

				case tc.err != nil:
					// A value that contains itself is not a fault of a
					// document, because no document decodes to one.
					require.ErrorIs(t, err, tc.err)
					require.NotErrorIs(t, err, schema.ErrExcessiveAliasing)
					assert.False(t, niceyaml.IsInvalid(err))
					requireNoFault(t, err, tc.err)

				default:
					require.NoError(t, err)
				}
			})
		}
	})
}

func TestSchema_SubErrorAnnotations(t *testing.T) {
	t.Parallel()

	// A single violation is the main error itself, and several violations
	// render as annotations with their own paths.
	tcs := map[string]struct {
		schema           string
		input            string
		wantAnnotations  []string // Substrings that should appear in annotation output.
		wantNestedErrors int
	}{
		"single violation has no nested errors": {
			schema: `{
				"type": "object",
				"properties": {
					"name": {"type": "string"}
				}
			}`,
			input:           "name: 123",
			wantAnnotations: []string{`expected "string", got "integer"`},
		},
		"multiple sub-errors from required fields": {
			schema: `{
				"type": "object",
				"properties": {
					"first": {"type": "string"},
					"second": {"type": "string"}
				},
				"required": ["first", "second"]
			}`,
			input:            "other: value",
			wantAnnotations:  []string{"missing required property", "first", "second"},
			wantNestedErrors: 2,
		},
		"nested object sub-error": {
			schema: `{
				"type": "object",
				"properties": {
					"user": {
						"type": "object",
						"properties": {
							"age": {"type": "integer"}
						}
					}
				}
			}`,
			input: stringtest.Input(`
				user:
				  age: notanumber
			`),
			wantAnnotations: []string{`expected "integer", got "string"`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)

			err := yamltest.FirstDocument(t, tc.input).Validate(t.Context(), v)

			errOutput := fmt.Sprintf("%+v", yamltest.RequireSourceError(t, err))

			for _, annotation := range tc.wantAnnotations {
				assert.Contains(t, errOutput, annotation)
			}

			// Unwrap includes the main error and its nested errors.
			assert.Len(t, yamltest.RequireError(t, err).Unwrap(), tc.wantNestedErrors+1)
		})
	}
}

func TestSchema_ErrorPaths(t *testing.T) {
	t.Parallel()

	whole := compileSchema(t, `{"properties": {"server": {"properties": {"port": {"minimum": 1}}}}}`)
	server := compileSchema(t, `{"properties": {"port": {"minimum": 1}}}`)

	doc := yamltest.FirstDocument(t, stringtest.LinesLF("server:", "  port: 0"))
	serverNode := yamltest.At(t, doc, paths.Doc().Child("server"))

	// The result of a check of value against the schema schemaData.
	validateValue := func(schemaData string, value any) error {
		return compileSchema(t, schemaData).ValidateValue(t.Context(), value)
	}

	// A single violation puts its path on the main error. Several
	// violations leave the main error without a path and report one path
	// per problem under it. A binding reports the `$` path from the root of
	// the document. ValidateValue binds to a source that does not hold a
	// document, so its `$` is the value. Each case holds the result of one
	// validation, and want is the first line that FormatError prints.
	tcs := map[string]struct {
		result          error
		want            string
		wantPath        string   // Expected path on the main error.
		wantNestedPaths []string // Expected paths from nested errors.
	}{
		"value of a document": {
			result:   whole.ValidateValue(t.Context(), map[string]any{"server": map[string]any{"port": 0}}),
			want:     "$.server.port: 0 is less than 1",
			wantPath: "$.server.port",
		},
		"value": {
			result:   server.ValidateValue(t.Context(), map[string]any{"port": 0}),
			want:     "$.port: 0 is less than 1",
			wantPath: "$.port",
		},
		"document": {
			result:   doc.Validate(t.Context(), whole),
			want:     "2:9: $.server.port: 0 is less than 1",
			wantPath: "$.server.port",
		},
		"scoped Node": {
			result:   serverNode.Validate(t.Context(), server),
			want:     "2:9: $.server.port: 0 is less than 1",
			wantPath: "$.server.port",
		},
		"type error has path on main error": {
			result: validateValue(
				`{"type": "object", "properties": {"name": {"type": "string"}}}`,
				map[string]any{"name": 123},
			),
			want:     `$.name: expected "string", got "integer"`,
			wantPath: "$.name",
		},
		"additional property has key path on main error": {
			result: validateValue(
				`{"type": "object", "properties": {"name": {"type": "string"}}, "additionalProperties": false}`,
				map[string]any{"name": "valid", "extra": "invalid"},
			),
			want:     "$.extra~: value is not allowed",
			wantPath: "$.extra~",
		},
		"nested validation error has path on main error": {
			result: validateValue(
				`{"type": "object", "properties": {"user": {"type": "object", "properties": {"age": {"type": "integer"}}}}}`,
				map[string]any{"user": map[string]any{"age": "notanumber"}},
			),
			want:     `$.user.age: expected "integer", got "string"`,
			wantPath: "$.user.age",
		},
		"several violations have paths on nested errors": {
			result: validateValue(
				`{"type": "object", "properties": {"name": {"type": "string"}, "age": {"type": "number"}}}`,
				map[string]any{"name": 123, "age": "thirty"},
			),
			want:            "2 schema violations",
			wantNestedPaths: []string{"$.name", "$.age"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.result
			require.Error(t, err)

			assert.Equal(
				t,
				tc.want,
				strings.SplitN(niceyaml.FormatError(err, niceyaml.WithContextLines(0)), "\n", 2)[0],
			)

			tree := niceyaml.NewErrorTree(err)

			gotPath, ok := tree.Path()
			assert.Equal(t, tc.wantPath != "", ok)

			if ok {
				assert.Equal(t, tc.wantPath, gotPath.String())
			}

			var gotNestedPaths []string

			for _, child := range tree.Children {
				if nestedPath, ok := child.Path(); ok {
					gotNestedPaths = append(gotNestedPaths, nestedPath.String())
				}
			}

			assert.ElementsMatch(t, tc.wantNestedPaths, gotNestedPaths)
		})
	}
}

func TestSchema_Check_Scope(t *testing.T) {
	t.Parallel()

	v := compileSchema(t, `{
		"type": "object",
		"properties": {
			"replicas": {"type": "integer"},
			"16": {"type": "integer"}
		},
		"additionalProperties": false
	}`)

	aliased := compileSchema(t, `{
		"type": "object",
		"properties": {
			"c": {"additionalProperties": {"type": "string"}}
		}
	}`)

	spec := paths.Current().Child("spec")

	// Each case validates the node at path, and the violation resolves
	// from that node.
	tcs := map[string]struct {
		schema *schema.Schema
		path   paths.Path
		input  string
		want   string
		// Where the range of the error starts, counted from 0.
		wantStart position.Position
	}{
		"violation": {
			schema: v,
			path:   spec,
			input: stringtest.Input(`
				replicas: 1
				spec:
				  replicas: many
			`),
			want:      `3:13: $.spec.replicas: expected "integer", got "string"`,
			wantStart: position.New(2, 12),
		},
		// The key decodes to the member name 16, which the source spells
		// 0x10, so the path names the member by its source spelling.
		"decoded key": {
			schema: v,
			path:   spec,
			input: stringtest.Input(`
				0x10: 1
				spec:
				  0x10: hello
			`),
			want:      `3:9: $.spec.0x10: expected "integer", got "string"`,
			wantStart: position.New(2, 8),
		},
		// The alias inside the node refers to an anchor outside it, and
		// the path still names the member by its source spelling.
		"decoded key behind an alias": {
			schema: aliased,
			path:   paths.Current().Child("b"),
			input: stringtest.Input(`
				a: &a {0x10: 1}
				b:
				  c: *a
			`),
			want:      `1:14: $.b.c.0x10: expected "string", got "integer"`,
			wantStart: position.New(0, 13),
		},
		"additional property": {
			schema: v,
			path:   spec,
			input: stringtest.Input(`
				extra: 1
				spec:
				  extra: 1
			`),
			want:      `3:3: $.spec.extra~: value is not allowed`,
			wantStart: position.New(2, 2),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			err := yamltest.At(t, dd, tc.path).Validate(t.Context(), tc.schema)

			bound := yamltest.RequireSourceError(t, err)

			assert.Equal(t, tc.wantStart, yamltest.RangeOf(t, bound).Start)
			assert.Equal(t, tc.want, bound.Error())
		})
	}

	t.Run("a violation at a Node of an alias to a reference binds at the alias", func(t *testing.T) {
		t.Parallel()

		// The schema reads the value of the anchor through the decode. The
		// document does not hold a line for the replicas, so the violation
		// binds at the alias, as it does in a check of the whole document.
		dd := yamltest.FirstDocument(t, stringtest.Input(`
			replicas: 1
			spec: *base
		`), yamltest.References("base: &base {replicas: many}\n"))

		scoped := yamltest.At(t, dd, spec)
		whole := compileSchema(t, `{
			"type": "object",
			"properties": {"spec": {"properties": {"replicas": {"type": "integer"}}}}
		}`)

		for _, err := range []error{scoped.Validate(t.Context(), v), dd.Validate(t.Context(), whole)} {
			bound := yamltest.RequireSourceError(t, err)

			assert.Equal(t, position.New(1, 6), yamltest.RangeOf(t, bound).Start)
			assert.Equal(t, `2:7: $.spec.replicas: expected "integer", got "string"`, bound.Error())
			require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)
		}
	})

	t.Run("the whole document conforms where the node does not", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.Input(`
			replicas: 1
			spec:
			  replicas: many
		`))

		require.Error(t, yamltest.At(t, dd, spec).Validate(t.Context(), v))
		require.NoError(t, dd.Validate(t.Context(), compileSchema(t, `{
			"type": "object",
			"properties": {"replicas": {"type": "integer"}}
		}`)))
	})
}

func TestSchema_Check_SyntaxError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		schema string
		// The error of the document that parsed, empty when it passes.
		err string
	}{
		"schema that would reject the data": {
			schema: `{"type": "string"}`,
			err:    `1:1: $: expected "string", got "object"`,
		},
		"schema that accepts all data": {schema: `true`},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)

			docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(stringtest.Input(`
				a: 1
				---
				b: [
			`)), 2)
			require.ErrorIs(t, docs[1].Err(), niceyaml.ErrSyntax)

			// The second document did not parse, so the schema does not
			// have data to check and returns the syntax error.
			assert.Same(t, docs[1].Err(), v.Check(t.Context(), docs[1]))
			assert.Same(t, docs[1].Err(), docs[1].Validate(t.Context(), v))

			// The first document parsed, so the schema checks it.
			err := docs[0].Validate(t.Context(), v)
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.err)
			}
		})
	}
}

func TestSchema_Check_Bound(t *testing.T) {
	t.Parallel()

	v := compileSchema(t, `{
		"type": "object",
		"properties": {
			"name": {"type": "string"},
			"price": {"type": "number", "minimum": 0}
		}
	}`)

	menu := stringtest.Input(`
		price: 5
		items:
		  - price: 1
		  - price: -2
	`)
	itemPath := paths.Current().Child("items").Index(1)

	tcs := map[string]struct {
		input string
		path  paths.Path
		// The message of the error.
		want string
		// The error is the refusal of the alias limit.
		excessive bool
	}{
		"a document that conforms": {input: menu},
		"a violation at the root": {
			input: "price: -1\n",
			want:  "menu.yaml:1:8: $.price: -1 is less than 0",
		},
		"a violation in a scoped node": {
			input: menu,
			path:  itemPath,
			want:  "menu.yaml:4:12: $.items[1].price: -2 is less than 0",
		},
		"several violations": {
			input: stringtest.LinesLF("name: 1", "price: -1"),
			want: stringtest.JoinLF(
				"menu.yaml: 2 schema violations",
				`menu.yaml:1:7: $.name: expected "string", got "integer"`,
				"menu.yaml:2:8: $.price: -1 is less than 0",
			),
		},
		// The summary heads violations that say where they point, so the
		// scoped node does not give it a location.
		"several violations in a scoped node": {
			input: stringtest.Input(`
				items:
				  - name: 1
				    price: -2
			`),
			path: paths.Current().Child("items").Index(0),
			want: stringtest.JoinLF(
				"menu.yaml: 2 schema violations",
				`menu.yaml:2:11: $.items[0].name: expected "string", got "integer"`,
				"menu.yaml:3:12: $.items[0].price: -2 is less than 0",
			),
		},
		"a decoding error": {
			input: "price: *nope\n",
			want:  `menu.yaml:1:8: $.price: could not find alias "nope"`,
		},
		// The decode that the schema runs refuses the document, and binds
		// the error at the alias that repeats the most.
		"a document past the alias limit": {
			input:     yamltest.AliasLevels(7),
			want:      "menu.yaml:9:10: aliases expand the document past the alias limit",
			excessive: true,
		},
		// The error carries a position already, so the scoped node does
		// not add a path to it.
		"a scoped node past the alias limit": {
			input:     yamltest.AliasLevels(7),
			path:      paths.Current().Child("a"),
			want:      "menu.yaml:9:10: aliases expand the document past the alias limit",
			excessive: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := yamltest.AtOrSelf(t, yamltest.FirstDocumentWithPath(t, tc.input, "menu.yaml"), tc.path)

			err := node.Validate(t.Context(), v)
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.want)

			if tc.excessive {
				requireExcessiveAliasing(t, err)
			}

			bound := yamltest.RequireSourceError(t, err)
			assert.Same(t, node, yamltest.BoundNode(t, bound))
		})
	}

	t.Run("a direct call returns a violation bound at the node", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, menu, "menu.yaml")
		item := yamltest.At(t, doc, itemPath)
		want := "menu.yaml:4:12: $.items[1].price: -2 is less than 0"

		err := v.Check(t.Context(), item)
		require.EqualError(t, err, want)
		assert.Equal(t, "minimum", requireViolation(t, err).Keyword)

		// The path of the violation reads from the node that the schema
		// got, and the binding carries it from the root.
		bound := yamltest.RequireSourceError(t, err)
		assert.Same(t, item, yamltest.BoundNode(t, bound))
		assert.Equal(t, "$.items[1].price", yamltest.PathOf(t, bound).String())

		// The result is bound, so another Node returns it as it is.
		assert.Same(t, err, doc.Bind(err))

		require.EqualError(t, item.Validate(t.Context(), v), want)
	})

	t.Run("a direct call names every violation in its text", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, stringtest.Input(`
			items:
			  - price: -1
			    name: 5
		`), "menu.yaml")
		item := yamltest.At(t, doc, paths.Doc().Child("items").Index(0))

		named := compileSchema(t, `{
			"type": "object",
			"properties": {
				"price": {"type": "integer", "minimum": 0},
				"name": {"type": "string"}
			}
		}`)

		err := named.Check(t.Context(), item)
		require.Error(t, err)

		// A wrapper prints the text of the result, so each violation
		// appears in a log line that holds only the wrapper.
		assert.Equal(t, stringtest.JoinLF(
			"item: menu.yaml: 2 schema violations",
			"menu.yaml:2:12: $.items[0].price: -1 is less than 0",
			`menu.yaml:3:11: $.items[0].name: expected "string", got "integer"`,
		), fmt.Errorf("item: %w", err).Error())
	})

	t.Run("a validator that runs the schema on each element reports the element", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			// Runs the schema on one element.
			run func(ctx context.Context, item *niceyaml.Node) error
		}{
			"through the Validate method of the element": {
				run: func(ctx context.Context, item *niceyaml.Node) error {
					return item.Validate(ctx, v)
				},
			},
			"through a direct call to Check": {
				run: v.Check,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				each := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					items, err := n.Nodes(paths.Current().Child("items").IndexAll())
					if err != nil {
						return err //nolint:wrapcheck // The test inspects the error as it is.
					}

					var errs []error

					for _, item := range items {
						errs = append(errs, tc.run(ctx, item))
					}

					return errors.Join(errs...)
				})

				// The document holds a valid price of its own, which an
				// `@` path read from the root would select.
				doc := yamltest.FirstDocumentWithPath(t, menu, "menu.yaml")

				err := doc.Validate(t.Context(), each)
				require.EqualError(t, err, "menu.yaml:4:12: $.items[1].price: -2 is less than 0")

				assert.Equal(t, "minimum", requireViolation(t, err).Keyword)
			})
		}
	})

	t.Run("a validator that checks another document names that document", func(t *testing.T) {
		t.Parallel()

		other := yamltest.FirstDocumentWithPath(t, stringtest.LinesLF("# other", "price: -1"), "other.yaml")
		include := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			return other.Validate(ctx, v)
		})

		err := yamltest.FirstDocumentWithPath(t, menu, "menu.yaml").Validate(t.Context(), include)
		require.EqualError(t, err, "other.yaml:2:8: $.price: -1 is less than 0")
	})
}

func TestSchema_SourcePath(t *testing.T) {
	t.Parallel()

	// A violation's path spells each key as the source does, so a key that
	// the decoder respells, such as 0x10 for the member name 16, still
	// names the member. The path prints in the error and resolves with
	// Node.At. Where the walk cannot tell which key in the source names the
	// member, the path keeps the decoded name, which Node.At does not
	// resolve. The error binds at the node of the member where the walk
	// reached it, and at the key of the mapping that holds the member where
	// the walk did not. Such a case sets unresolved.
	//
	// Several cases share a schema, which takes strings for the members of
	// the document, or integers for the members of the mapping under m or
	// under user. Others take an integer for the member 16, a string or a
	// mapping for each member, or strings for the members of the mapping
	// under b.
	const (
		integer16 = `{
			"type": "object",
			"properties": {"16": {"type": "integer"}}
		}`
		stringOrObjectMembers = `{
			"type": "object",
			"additionalProperties": {"type": ["string", "object"]}
		}`
		stringsInB = `{
			"type": "object",
			"properties": {
				"b": {"additionalProperties": {"type": "string"}}
			}
		}`
	)

	// A decode refuses keys that it reads as one name unless the source
	// allows duplicate keys, so the cases that write such keys build their
	// Source with this option.
	duplicates := []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)}

	tcs := map[string]struct {
		schema     string
		input      string
		want       string
		opts       []niceyaml.SourceOption
		unresolved bool
	}{
		"hexadecimal key": {
			schema: integer16,
			input:  "0x10: hello\n",
			want:   `1:7: $.0x10: expected "integer", got "string"`,
		},
		"tilde null key": {
			schema: stringMembers,
			input:  "~: 5\n",
			want:   `1:4: $.'~': expected "string", got "integer"`,
		},
		"merge key ahead of a null key": {
			schema: stringOrObjectMembers,
			input:  stringtest.LinesLF("<<: {a: x}", "~: 5"),
			want:   `2:4: $.'~': expected ["string", "object"], got "integer"`,
		},
		"merge key ahead of an empty key": {
			schema: stringOrObjectMembers,
			input: stringtest.Input(`
				<<: {a: x}
				"": 5
			`),
			want: `2:5: $.'': expected ["string", "object"], got "integer"`,
		},
		"respelled key wins over a later merge key": {
			// The key of the mapping replaces the merge, so the member 16
			// holds x, and the path names the key of the mapping.
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  0x10: x
				  <<: {16: 1}
			`),
			want: `2:9: $.user.0x10: expected "integer", got "string"`,
		},
		"key wins over a later merge key of the same spelling": {
			// A path through 0x10 selects the key of the mapping, which
			// hides the key that the merge brings in.
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  0x10: x
				  <<: {0x10: 1}
			`),
			want: `2:9: $.user.0x10: expected "integer", got "string"`,
		},
		"respelled key a merge key brings in": {
			schema: integersInUser,
			input: stringtest.LinesLF(
				"user:",
				"  <<: {0x10: x}",
			),
			want: `2:14: $.user.0x10: expected "integer", got "string"`,
		},
		"later key shadows a merged member": {
			// The decoder sets 0x10: x after the merge, so the member 16
			// holds x rather than the 5 that the merge brings in.
			schema: integersInM,
			input:  stringtest.LinesLF("b: &b {16: 5}", "m: {<<: *b, 0x10: x}"),
			want:   `2:19: $.m.0x10: expected "integer", got "string"`,
		},
		"merged member hidden by a same-spelled key": {
			// The merge brings in 0x10: x as the member 16. The quoted key
			// "0x10" of m names a separate member with the same spelling,
			// and a path selector matches that key. So the path keeps the
			// name 16 and the error binds at the x.
			schema:     integersInM,
			input:      stringtest.LinesLF(`m: {<<: {0x10: x}, "0x10": 5}`),
			want:       `1:16: $.m.16: expected "integer", got "string"`,
			unresolved: true,
		},
		"tagged alias key replaces an earlier key": {
			// The tag might change the name that the alias key decodes to,
			// so the key 0x10 before it cannot name the member 16.
			schema: integersInM,
			input:  stringtest.LinesLF("a: &k 16", "m: {0x10: 5, ? !!str *k : x}"),
			opts:   duplicates,
			want:   `2:27: $.m.16: expected "integer", got "string"`,
		},
		"merge source with a tagged alias key": {
			// A key of the merge source might decode to any name, so the
			// key 0x10 of a later source cannot name the member 16.
			schema: integersInM,
			input: stringtest.Input(`
				a: &k 16
				b: &b {? !!str *k : x}
				m: {<<: [*b, {0x10: 5}]}
			`),
			want: `2:21: $.m.16: expected "integer", got "string"`,
		},
		"alias key of a sequence beside a respelled key": {
			// The alias key reads a sequence, which a decode names [a], so
			// the walk names each key of m and finds the member 16 at
			// 0x10.
			schema: integersInM,
			input:  stringtest.LinesLF("s: &s [a]", "m: {0x10: x, ? *s : 1}"),
			want:   `2:11: $.m.0x10: expected "integer", got "string"`,
		},
		"spelled-out null key": {
			schema: stringMembers,
			input:  "NULL: 5\n",
			want:   `1:7: $.NULL: expected "string", got "integer"`,
		},
		"boolean key targeted by the failure": {
			schema: closedName,
			input:  "True: nope\n",
			want:   "1:1: $.True~: value is not allowed",
		},
		"bool-tagged key": {
			schema: stringMembers,
			input:  "!!bool yes: 5\n",
			want:   `1:13: $.yes: expected "string", got "integer"`,
		},
		"null-tagged key": {
			schema: stringMembers,
			input:  "!!null x: 5\n",
			want:   `1:11: $.x: expected "string", got "integer"`,
		},
		"null-tagged empty key": {
			// The key decodes to null, and the path spells it as the empty
			// key that the source writes.
			schema: stringMembers,
			input:  stringtest.LinesLF(`!!null "": 5`),
			want:   `1:12: $.'': expected "string", got "integer"`,
		},
		"int-tagged quoted key": {
			schema: stringMembers,
			input:  stringtest.LinesLF(`!!int "0x10": 5`),
			want:   `1:15: $.0x10: expected "string", got "integer"`,
		},
		"timestamp-tagged key": {
			schema: stringMembers,
			input:  stringtest.LinesLF("? !!timestamp 2001-01-01", ": 5"),
			want:   `2:3: $.2001-01-01: expected "string", got "integer"`,
		},
		"float key": {
			schema: stringMembers,
			input:  "1.5: 5\n",
			want:   `1:6: $.'1.5': expected "string", got "integer"`,
		},
		"two keys decoding to one name": {
			// Both keys decode to 1, and the decoder keeps the later
			// member, so the path names the later key.
			schema: stringMembers,
			input:  stringtest.LinesLF("1.0: x", "1: 2"),
			opts:   duplicates,
			want:   `2:4: $.1: expected "string", got "integer"`,
		},
		"key with a dot": {
			schema: stringMembers,
			input:  "a.b: 5\n",
			want:   `1:6: $.'a.b': expected "string", got "integer"`,
		},
		"key with a space": {
			schema: stringMembers,
			input:  "a b: 5\n",
			want:   `1:6: $.'a b': expected "string", got "integer"`,
		},
		"nested respelled key": {
			schema: `{
				"type": "object",
				"properties": {
					"spec": {
						"type": "object",
						"properties": {"16": {"type": "integer"}}
					}
				}
			}`,
			input: stringtest.LinesLF(
				"spec:",
				"  0x10: hello",
			),
			want: `2:9: $.spec.0x10: expected "integer", got "string"`,
		},
		"respelled key inside a sequence": {
			schema: `{
				"type": "object",
				"properties": {
					"items": {
						"type": "array",
						"items": {
							"type": "object",
							"properties": {"16": {"type": "integer"}}
						}
					}
				}
			}`,
			input: stringtest.Input(`
				items:
				  - 0x10: 1
				  - 0x10: hello
			`),
			want: `3:11: $.items[1].0x10: expected "integer", got "string"`,
		},
		"alias key": {
			schema: stringMembers,
			input:  stringtest.LinesLF("a: &k name", "*k : 5"),
			want:   `2:6: $.name: expected "string", got "integer"`,
		},
		"key named like an alias": {
			// The alias *k decodes to the key name, so the member k is the
			// entry k: 1.
			schema: `{
				"type": "object",
				"properties": {"k": {"type": "string"}}
			}`,
			input: stringtest.Input(`
				a: &k name
				k: 1
				*k : v
			`),
			want: `2:4: $.k: expected "string", got "integer"`,
		},
		"alias key overrides an earlier key": {
			// The decoder keeps the member that the alias key sets, so the
			// path spells the keys under it.
			schema: `{
				"type": "object",
				"properties": {
					"name": {"additionalProperties": {"type": "integer"}}
				}
			}`,
			input: stringtest.Input(`
				a: &k name
				name: {16: x}
				*k : {0x10: y}
			`),
			opts: duplicates,
			want: `3:13: $.name.0x10: expected "integer", got "string"`,
		},
		"alias key overrides a respelled key": {
			schema: integer16,
			input: stringtest.Input(`
				a: &k 16
				0x10: hello
				*k : [1]
			`),
			opts: duplicates,
			want: `3:1: $.16: expected "integer", got "array"`,
		},
		"block scalar key": {
			schema: stringMembers,
			input: stringtest.Input(`
				? |-
				  n
				: 5
			`),
			want: `3:3: $.n: expected "string", got "integer"`,
		},
		"respelled key behind an alias": {
			schema: stringsInB,
			input:  stringtest.LinesLF("a: &a {0x10: 1}", "b: *a"),
			want:   `1:14: $.b.0x10: expected "string", got "integer"`,
		},
		"respelled key behind an alias to a block mapping": {
			schema: stringsInB,
			input: stringtest.Input(`
				a: &a
				  0x10: 1
				b: *a
			`),
			want: `2:9: $.b.0x10: expected "string", got "integer"`,
		},
		"respelled key behind a redefined anchor": {
			// The alias refers to the last anchor of its name before it.
			schema: `{
				"type": "object",
				"properties": {
					"c": {"additionalProperties": {"type": "string"}}
				}
			}`,
			input: stringtest.Input(`
				a: &a {16: x}
				b: &a {0x10: 1}
				c: *a
			`),
			want: `2:14: $.c.0x10: expected "string", got "integer"`,
		},
		"respelled key behind the last anchor of its name after a merge of an earlier one": {
			// The merge does not define the &x inside base again, so *x
			// refers to the &x of other.
			schema: `{
				"type": "object",
				"properties": {
					"m": {
						"properties": {
							"v": {"additionalProperties": {"type": "string"}}
						}
					}
				}
			}`,
			input: stringtest.Input(`
				base: &b
				  k: &x {16: x}
				other: &x {0x10: 1}
				m:
				  <<: *b
				  v: *x
			`),
			want: `3:18: $.m.v.0x10: expected "string", got "integer"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)
			dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

			err := dd.Validate(t.Context(), v)

			bound := yamltest.RequireSourceError(t, err)

			gotPath := yamltest.PathOf(t, bound)
			assert.Equal(t, tc.want, bound.Error())
			assert.Contains(t, tc.want, ": "+gotPath.String()+": ", "the message spells another path")

			_, err = dd.At(gotPath)
			if tc.unresolved {
				require.Error(t, err, "path from the error resolves")

				return
			}

			require.NoError(t, err, "path from the error does not resolve")
		})
	}
}

func TestSchema_SourcePath_ReferenceAlias(t *testing.T) {
	t.Parallel()

	// An alias to an anchor of a reference document resolves in the decode
	// and not in the document, so the walk cannot follow it. The path keeps
	// the decoded name of a member under the alias. A merge key that names
	// such an alias might set a member of any name, so the key 0x10 of a
	// later source of that merge key cannot name the member 16 either.
	refs := yamltest.References(stringtest.LinesLF(
		"base: &base {0x10: x}",
		"other: &other {k: 1}",
	))

	tcs := map[string]struct {
		schema string
		input  string
		want   string
	}{
		"member below the alias": {
			schema: `{
				"type": "object",
				"properties": {
					"a": {"additionalProperties": {"type": "integer"}}
				}
			}`,
			input: "a: *base\n",
			want:  "$.a.16",
		},
		"member beside a merge of the alias": {
			schema: `{
				"type": "object",
				"additionalProperties": {"type": "integer"}
			}`,
			input: "<<: [*other, {0x10: x}]\n",
			want:  "$.16",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, tc.schema)
			doc := yamltest.FirstDocument(t, tc.input, refs)

			_, err := doc.Decode[any](t.Context(), niceyaml.WithValidator(v))

			bound := yamltest.RequireSourceError(t, err)
			assert.Equal(t, tc.want, requireUnresolved(t, doc, bound).String())
		})
	}
}

func TestSchema_SourcePath_HiddenKey(t *testing.T) {
	t.Parallel()

	// In each case another entry hides the key of the member that holds x.
	// That entry is a later own key, or an own key or an earlier source
	// beside the merge key that brings in the member. The path keeps the
	// decoded name of that member and does not select anything, and the
	// error binds at the x. The quoted "0x10" decodes to the member 0x10,
	// as does an alias key whose anchor holds it.
	//
	// The integersBelowUser schema takes integers for the members of each
	// mapping under user.
	const integersBelowUser = `{
		"type": "object",
		"properties": {
			"user": {
				"additionalProperties": {
					"additionalProperties": {"type": "integer"}
				}
			}
		}
	}`

	tcs := map[string]struct {
		schema string
		input  string
		want   string
		opts   []niceyaml.SourceOption
	}{
		// In the cases of integersInUser, the key 0x10 sets the member 16
		// to x. Another entry spells its key 0x10 too, and a path through
		// 0x10 selects that entry, so the error binds at the x rather than
		// at the valid 1.
		"own key after the merge key": {
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  <<: {0x10: x}
				  "0x10": 1
			`),
			want: `2:14: $.user.16: expected "integer", got "string"`,
		},
		"own key before the merge key": {
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  "0x10": 1
				  <<: {0x10: x}
			`),
			want: `3:14: $.user.16: expected "integer", got "string"`,
		},
		"earlier source of one merge key": {
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  <<: [{"0x10": 1}, {0x10: x}]
			`),
			want: `2:28: $.user.16: expected "integer", got "string"`,
		},
		"earlier aliased source of one merge key": {
			schema: integersInUser,
			input: stringtest.Input(`
				a: &a {"0x10": 1}
				b: &b {0x10: x}
				user:
				  <<: [*a, *b]
			`),
			want: `2:14: $.user.16: expected "integer", got "string"`,
		},
		"earlier merge key": {
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  <<: {"0x10": 1}
				  <<: {0x10: x}
			`),
			want: `3:14: $.user.16: expected "integer", got "string"`,
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
		},
		"later own key": {
			schema: integersInUser,
			input: stringtest.Input(`
				user:
				  0x10: x
				  "0x10": 1
			`),
			want: `2:9: $.user.16: expected "integer", got "string"`,
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
		},
		"later alias key": {
			schema: integersInUser,
			input: stringtest.Input(`
				k: &k "0x10"
				user:
				  0x10: x
				  *k : 1
			`),
			want: `3:9: $.user.16: expected "integer", got "string"`,
		},
		// In the cases of integersBelowUser, the x is under the member of
		// the hidden key, so the keys under it keep their decoded names
		// too.
		"below an own key before the merge key": {
			schema: integersBelowUser,
			input:  stringtest.LinesLF(`user: {"0x10": 1, <<: {0x10: {0x11: x}}}`),
			want:   `1:37: $.user.16.17: expected "integer", got "string"`,
		},
		"below a block own key before the merge key": {
			schema: integersBelowUser,
			input: stringtest.Input(`
				user:
				  "0x10": 1
				  <<: {0x10: {0x11: x}}
			`),
			want: `3:21: $.user.16.17: expected "integer", got "string"`,
		},
		"below an earlier source of one merge key": {
			schema: integersBelowUser,
			input:  stringtest.LinesLF(`user: {<<: [{"0x10": 1}, {0x10: {0x11: x}}]}`),
			want:   `1:40: $.user.16.17: expected "integer", got "string"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, tc.opts...)

			err := doc.Validate(t.Context(), compileSchema(t, tc.schema))

			bound := yamltest.RequireSourceError(t, err)
			assert.Equal(t, tc.want, bound.Error())
			requireUnresolved(t, doc, bound)
		})
	}
}

func TestSchema_SourcePath_HiddenKeyName(t *testing.T) {
	t.Parallel()

	// The schema does not allow any member of user, so each violation
	// points at a key. The merge brings in 0x10 as the member 16, and the
	// quoted key "0x10" takes a path through 0x10. The path of the member
	// 16 keeps its decoded name, and its error binds at the key that the
	// merge brings in.
	v := compileSchema(t, `{
		"type": "object",
		"properties": {"user": {"additionalProperties": false}}
	}`)

	dd := yamltest.FirstDocument(t, stringtest.Input(`
		user:
		  <<: {0x10: x}
		  "0x10": 1
	`))

	err := dd.Validate(t.Context(), v)

	bound := yamltest.RequireSourceError(t, err)

	var got []string

	for _, child := range yamltest.ProblemsOf(bound) {
		got = append(got, child.Bound.Error())
	}

	assert.ElementsMatch(t, []string{
		"2:8: $.user.16~: value is not allowed",
		"3:3: $.user.0x10~: value is not allowed",
	}, got)
}

func TestSchema_SourcePath_SeveralViolations(t *testing.T) {
	t.Parallel()

	// Several violations lie under one mapping, and each path spells the
	// key of the member that the decode keeps. The cases cover the later of
	// two keys that decode to 1, an explicit key written before a merge
	// key, and an alias key. The path spells the alias key by the content
	// of its anchor. A decode reads 1.0 and 1 as one name, so the source
	// allows duplicate keys.
	v := compileSchema(t, `{"additionalProperties": {"type": "integer"}}`)

	dd := yamltest.FirstDocument(t, stringtest.Input(`
		base: &b {m: 1}
		0x10: a
		<<: *b
		1.0: b
		1: c
		a: &k name
		*k : d
	`), niceyaml.WithAllowDuplicateKeys(true))

	err := dd.Validate(t.Context(), v)

	bound := yamltest.RequireSourceError(t, err)

	var got []string

	for _, child := range yamltest.ProblemsOf(bound) {
		path := yamltest.PathOf(t, child)

		_, err := dd.At(path)
		require.NoError(t, err, "path %s does not resolve", path)

		got = append(got, path.String())
	}

	assert.ElementsMatch(t, []string{"$.base", "$.0x10", "$.1", "$.a", "$.name"}, got)
}

func TestSchema_SourcePath_MergeReads(t *testing.T) {
	t.Parallel()

	// Every member of m breaks the schema, and the violations of one Check
	// share one limit on the nodes that they read under the merge key.
	// Check reports each violation past that limit too, with a path that
	// keeps the decoded name of its key, which does not select an entry.
	// With the alias limit off on the Source, Check reads every merge
	// source and spells every key.
	v := compileSchema(t, integersInM)

	tcs := map[string]struct {
		opts    []niceyaml.SourceOption
		members int
		decoded bool
	}{
		"few merge sources": {members: 10},
		"many merge sources": {
			members: 2000,
			decoded: true,
		},
		"many merge sources without alias limit": {
			members: 2000,
			opts:    []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, yamltest.WideMerge(tc.members), tc.opts...)

			err := v.Check(t.Context(), dd)

			violations := yamltest.ProblemsOf(yamltest.RequireError(t, err))
			require.Len(t, violations, tc.members)

			spelled := 0

			for _, violation := range violations {
				path := yamltest.PathOf(t, yamltest.RequireError(t, violation.Err))

				if strings.HasPrefix(path.String(), "@.m.0x") {
					_, err := dd.At(path)
					require.NoError(t, err, "path %s does not resolve", path)

					spelled++
				}
			}

			if tc.decoded {
				assert.Positive(t, spelled)
				assert.Less(t, spelled, tc.members)

				return
			}

			assert.Equal(t, tc.members, spelled)
		})
	}
}

func TestSchema_RefToRejectingSchema(t *testing.T) {
	t.Parallel()

	// A $ref can resolve to a schema that does not allow any value. Such a
	// $ref fails as a violation of the document, at the value that the
	// reference applies to, and not as a reference that the validator could
	// not resolve.
	tcs := map[string]string{
		"false":  `{"$defs": {"never": false}, "properties": {"a": {"$ref": "#/$defs/never"}}}`,
		"not":    `{"$defs": {"never": {"not": {}}}, "properties": {"a": {"$ref": "#/$defs/never"}}}`,
		"chain":  `{"$defs": {"never": false, "via": {"$ref": "#/$defs/never"}}, "properties": {"a": {"$ref": "#/$defs/via"}}}`,
		"direct": `{"properties": {"a": false}}`,
	}

	for name, schemaData := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := compileSchema(t, schemaData)

			err := v.Check(t.Context(), yamltest.FirstDocument(t, "a: 1\n"))
			require.NotErrorIs(t, err, schema.ErrValidate)

			// Check binds the violation at the value that the reference
			// applies to.
			bound := yamltest.RequireSourceError(t, err)
			assert.Equal(t, "$.a", yamltest.PathOf(t, bound).String())
			assert.Equal(t, position.New(0, 3), yamltest.PositionOf(t, bound))
		})
	}
}

func TestFromJSONSchema(t *testing.T) {
	t.Parallel()

	t.Run("wraps a compiled validator", func(t *testing.T) {
		t.Parallel()

		s := schema.FromJSONSchema(jsonschema.MustCompileJSON([]byte(`{"type": "object"}`)))

		require.NoError(t, s.ValidateValue(t.Context(), map[string]any{"key": "value"}))
		require.Error(t, s.ValidateValue(t.Context(), "value"))
	})

	t.Run("nil validator panics", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t, "schema.FromJSONSchema: validator is nil", func() {
			schema.FromJSONSchema(nil)
		})
	})
}

func TestSchema_Ref(t *testing.T) {
	t.Parallel()

	s := schema.MustCompile([]byte(`{"type": "object"}`))

	ref, err := s.Resolve(t.Context(), yamltest.FirstDocument(t, "key: value\n"))
	require.NoError(t, err)
	assert.Same(t, s, ref.Schema())
	assert.Equal(t, s.Ref(), ref)
	assert.Empty(t, ref.Key())

	assert.Nil(t, schema.Embedded([]byte(`{}`)).Schema())
	assert.Nil(t, schema.Ref{}.Schema())
}

// keysOf returns the [schema.Ref.Key] of each of refs, in order.
func keysOf(refs []schema.Ref) []string {
	keys := make([]string, 0, len(refs))
	for i := range refs {
		keys = append(keys, refs[i].Key())
	}

	return keys
}

func TestSchema_Dependencies(t *testing.T) {
	t.Parallel()

	const (
		stringDefs  = `{"type": "string"}`
		integerDefs = `{"type": "integer"}`
		refDefs     = `{"properties": {"a": {"$ref": "defs.json"}}}`
	)

	notString := map[string]any{"a": 1}

	t.Run("file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		yamltest.WriteFiles(t, dir, map[string]string{
			"svc/service.json":  `{"properties": {"a": {"$ref": "../shared/defs.json"}}}`,
			"shared/defs.json":  stringDefs,
			"shared/other.json": stringDefs,
		})

		service := schema.File(filepath.Join(dir, "svc", "service.json"))
		defs := schema.File(filepath.Join(dir, "shared", "defs.json"))

		reg := schema.NewRegistry()

		s, err := reg.Schema(t.Context(), service)
		require.NoError(t, err)

		// The document of the schema comes first, whatever fragment the
		// request named.
		want := []string{service.Key(), defs.Key()}
		assert.Equal(t, want, keysOf(s.Dependencies()))

		whole, err := reg.Schema(t.Context(), service.WithFragment("/properties/a"))
		require.NoError(t, err)
		assert.Equal(t, want, keysOf(whole.Dependencies()))

		// A change to defs.json outside the directory of the schema does
		// not drop the cached schema until the program passes the
		// dependency to Invalidate.
		yamltest.WriteFile(t, dir, "shared/defs.json", integerDefs)

		again, err := reg.Schema(t.Context(), service)
		require.NoError(t, err)
		require.Same(t, s, again)

		reg.Invalidate(s.Dependencies()[1])

		again, err = reg.Schema(t.Context(), service)
		require.NoError(t, err)
		assert.NotSame(t, s, again)
		require.NoError(t, again.ValidateValue(t.Context(), notString))
	})

	t.Run("file system", func(t *testing.T) {
		t.Parallel()

		fsys := yamltest.MapFS(map[string]string{
			"schemas/s.json":    refDefs,
			"schemas/defs.json": stringDefs,
		})

		ref := schema.FileFS(fsys, "schemas/s.json")
		reg := schema.NewRegistry()

		s, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)

		deps := s.Dependencies()
		require.Len(t, deps, 2)
		assert.Equal(t, "schemas/s.json", deps[0].Name())
		assert.Equal(t, "schemas/defs.json", deps[1].Name())
		assert.Equal(t, schema.FileFS(fsys, "schemas/defs.json").Key(), deps[1].Key())

		// The Ref keeps the file system, so Invalidate for the Ref drops
		// the schema of fsys and not that of another file system with the
		// same paths.
		other := yamltest.MapFS(map[string]string{
			"schemas/s.json":    refDefs,
			"schemas/defs.json": stringDefs,
		})

		kept, err := reg.Schema(t.Context(), schema.FileFS(other, "schemas/s.json"))
		require.NoError(t, err)

		reg.Invalidate(deps[1])

		again, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)
		assert.NotSame(t, s, again)

		keptAgain, err := reg.Schema(t.Context(), schema.FileFS(other, "schemas/s.json"))
		require.NoError(t, err)
		assert.Same(t, kept, keptAgain)
	})

	t.Run("file system path with a doubled slash", func(t *testing.T) {
		t.Parallel()

		fsys := yamltest.MapFS(map[string]string{
			"s.json":        `{"properties": {"a": {"$ref": "sub//defs.json"}}}`,
			"sub/defs.json": stringDefs,
		})

		ref := schema.FileFS(fsys, "s.json")
		defs := schema.FileFS(fsys, "sub/defs.json")

		reg := schema.NewRegistry()

		s, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)
		require.Error(t, s.ValidateValue(t.Context(), notString))

		// The registry reads the cleaned path, and the Ref spells it so.
		deps := s.Dependencies()
		assert.Equal(t, []string{ref.Key(), defs.Key()}, keysOf(deps))

		reg.Invalidate(deps[1])

		again, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)
		assert.NotSame(t, s, again)

		// A Ref that spells the cleaned path drops the schema too.
		reg.Invalidate(defs)

		third, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)
		assert.NotSame(t, again, third)
	})

	t.Run("URL", func(t *testing.T) {
		t.Parallel()

		docs := map[string]string{"/s.json": refDefs, "/defs.json": stringDefs}

		client := yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, ok := docs[r.URL.Path]
			if !ok {
				return yamltest.Respond(http.StatusNotFound, "")(r)
			}

			return yamltest.Respond(http.StatusOK, body)(r)
		}).Client()

		reg := schema.NewRegistry(schema.WithHTTPClient(client))

		s, err := reg.Schema(t.Context(), schema.URL("https://user:secret@schemas.test/s.json"))
		require.NoError(t, err)

		// The Refs leave out the userinfo of the URL.
		deps := s.Dependencies()
		assert.Equal(t, []string{"https://schemas.test/s.json", "https://schemas.test/defs.json"}, keysOf(deps))

		reg.Invalidate(deps[1])

		again, err := reg.Schema(t.Context(), schema.URL("https://user:secret@schemas.test/s.json"))
		require.NoError(t, err)
		assert.NotSame(t, s, again)
	})

	t.Run("Loadable", func(t *testing.T) {
		t.Parallel()

		var loads int

		ref := schema.Loadable("loadable", func(context.Context) ([]byte, error) {
			loads++

			return []byte(stringDefs), nil
		})

		reg := schema.NewRegistry()

		s, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)

		deps := s.Dependencies()
		assert.Equal(t, []string{ref.Key()}, keysOf(deps))

		reg.Invalidate(deps...)

		_, err = reg.Schema(t.Context(), ref)
		require.NoError(t, err)
		assert.Equal(t, 2, loads)

		// The Ref loads the schema too.
		fromDep, err := reg.Schema(t.Context(), deps[0])
		require.NoError(t, err)
		assert.NotNil(t, fromDep)
	})

	t.Run("validation adds documents", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		yamltest.WriteFile(t, dir, "s.json", `{"properties": {"a": {"$ref": "mid.json"}}}`)

		ref := schema.File(filepath.Join(dir, "s.json"))
		reg := schema.NewRegistry(
			schema.WithCompileOptions(schema.WithRequireRefs(false)),
			schema.WithRetryAfter(time.Nanosecond),
		)

		s, err := reg.Schema(t.Context(), ref)
		require.NoError(t, err)

		// The compile did not load mid.json, but it reached the file.
		mid := schema.File(filepath.Join(dir, "mid.json"))
		assert.Equal(t, []string{ref.Key(), mid.Key()}, keysOf(s.Dependencies()))

		yamltest.WriteFiles(t, dir, map[string]string{"mid.json": `{"$ref": "defs.json"}`, "defs.json": stringDefs})
		require.NoError(t, s.ValidateValue(t.Context(), map[string]any{"a": "x"}))

		defs := schema.File(filepath.Join(dir, "defs.json"))
		assert.Equal(t, []string{ref.Key(), defs.Key(), mid.Key()}, keysOf(s.Dependencies()))
	})

	t.Run("derived schema", func(t *testing.T) {
		t.Parallel()

		ref := schema.FileFS(yamltest.MapFS(map[string]string{"s.json": refDefs, "defs.json": stringDefs}), "s.json")

		s, err := schema.NewRegistry().Schema(t.Context(), ref)
		require.NoError(t, err)

		assert.Equal(t, s.Dependencies(), s.WithoutDeprecations().Dependencies())
		assert.Equal(t, s.Dependencies(), s.WithoutFields(paths.Doc().Child("b")).Dependencies())
	})

	t.Run("schema no registry compiled", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, compileSchema(t, stringDefs).Dependencies())
		assert.Nil(t, schema.AcceptAll().Dependencies())
	})
}

func TestSchema_JSONSchema(t *testing.T) {
	t.Parallel()

	v := jsonschema.MustCompileJSON([]byte(`{"type": "object"}`))

	tcs := map[string]struct {
		schema *schema.Schema
		want   *jsonschema.Validator
	}{
		"from a validator":     {schema: schema.FromJSONSchema(v), want: v},
		"without deprecations": {schema: schema.FromJSONSchema(v).WithoutDeprecations(), want: v},
		"accept all":           {schema: schema.AcceptAll(), want: nil},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.want == nil {
				assert.Nil(t, tc.schema.JSONSchema())

				return
			}

			assert.Same(t, tc.want, tc.schema.JSONSchema())
		})
	}

	t.Run("compiled", func(t *testing.T) {
		t.Parallel()

		s := compileSchema(t, `{"type": "object"}`)
		require.NotNil(t, s.JSONSchema())
		require.NoError(t, s.JSONSchema().Validate(t.Context(), map[string]any{}))
		require.Error(t, s.JSONSchema().Validate(t.Context(), "value"))
	})
}

func TestSchema_AcceptsAll(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocument(t, yamltest.SchemaDirective("none", "a: 1\n"))

	directive, err := schema.Directive().Resolve(t.Context(), doc)
	require.NoError(t, err)

	none := directive.Schema()
	require.NotNil(t, none)

	tcs := map[string]struct {
		schema *schema.Schema
		want   bool
	}{
		"accept all":                          {schema: schema.AcceptAll(), want: true},
		"accept all without deprecations":     {schema: schema.AcceptAll().WithoutDeprecations(), want: true},
		"directive none":                      {schema: none, want: true},
		"directive none without deprecations": {schema: none.WithoutDeprecations(), want: true},
		"compiled true":                       {schema: compileSchema(t, `true`), want: false},
		"compiled object":                     {schema: compileSchema(t, `{"type": "object"}`), want: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.schema.AcceptsAll())
		})
	}
}

func TestSchema_WithoutDeprecations(t *testing.T) {
	t.Parallel()

	s := compileSchema(t, cafeSchema)
	quiet := s.WithoutDeprecations()
	doc := yamltest.FirstDocument(
		t,
		stringtest.LinesLF("legacyPricing: true", "seats: 0"),
		niceyaml.WithName("cafe.yaml"),
	)

	tcs := map[string]struct {
		schema *schema.Schema
		warns  bool
	}{
		"the schema warns":            {schema: s, warns: true},
		"the derived schema is quiet": {schema: quiet, warns: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("check", func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()

				err := doc.Validate(warnings.Context(t.Context()), tc.schema)
				require.EqualError(t, err, "cafe.yaml:2:8: $.seats: 0 is less than 1")
				require.ErrorIs(t, err, schema.ErrViolation)

				if tc.warns {
					require.ErrorIs(t, warnings.Err(), schema.ErrDeprecated)
				} else {
					require.NoError(t, warnings.Err())
				}
			})

			t.Run("value", func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()

				err := tc.schema.ValidateValue(warnings.Context(t.Context()), map[string]any{"legacyPricing": true})
				require.NoError(t, err)

				if tc.warns {
					require.ErrorIs(t, warnings.Err(), schema.ErrDeprecated)
				} else {
					require.NoError(t, warnings.Err())
				}
			})
		})
	}

	t.Run("shares the validator", func(t *testing.T) {
		t.Parallel()

		assert.Same(t, s.JSONSchema(), quiet.JSONSchema())
		assert.NotSame(t, s, quiet)
	})

	t.Run("accept all", func(t *testing.T) {
		t.Parallel()

		quiet := schema.AcceptAll().WithoutDeprecations()
		require.NoError(t, quiet.ValidateValue(t.Context(), "value"))
		assert.Nil(t, quiet.JSONSchema())
	})
}

func TestSchema_WithoutFields(t *testing.T) {
	t.Parallel()

	// A closed schema that does not declare the envelope keys apiVersion
	// and kind, at the root or in an item of items.
	closed := compileSchema(t, `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "meta": {"type": "object", "additionalProperties": false, "properties": {"name": {"type": "string"}}},
    "items": {"type": "array", "items": {"type": "object", "additionalProperties": false}},
    "spec": {"type": "object", "properties": {"port": {"type": "integer", "minimum": 1}}}
  }
}`)

	root := paths.Doc()
	apiVersion, kind := root.Child("apiVersion"), root.Child("kind")

	tcs := map[string]struct {
		schema *schema.Schema
		doc    string
		err    string
	}{
		"the schema sees every field": {
			schema: closed,
			doc:    stringtest.LinesLF("apiVersion: v1", "kind: Cafe", "spec:", "  port: 0"),
			err: stringtest.JoinLF(
				"cafe.yaml: 3 schema violations",
				"cafe.yaml:1:1: $.apiVersion~: value is not allowed",
				"cafe.yaml:2:1: $.kind~: value is not allowed",
				"cafe.yaml:4:9: $.spec.port: 0 is less than 1",
			),
		},
		"another violation keeps its location": {
			schema: closed.WithoutFields(apiVersion, kind),
			doc:    stringtest.LinesLF("apiVersion: v1", "kind: Cafe", "spec:", "  port: 0"),
			err:    "cafe.yaml:4:9: $.spec.port: 0 is less than 1",
		},
		"fields from successive calls": {
			schema: closed.WithoutFields(apiVersion).WithoutFields(kind),
			doc:    stringtest.LinesLF("apiVersion: v1", "kind: Cafe"),
		},
		"current path": {
			schema: closed.WithoutFields(paths.Current().Child("apiVersion"), paths.Current().Child("kind")),
			doc:    stringtest.LinesLF("apiVersion: v1", "kind: Cafe"),
		},
		"field that the value does not hold": {
			schema: closed.WithoutFields(
				apiVersion, kind, root.Child("meta", "kind"), root.Child("items").Index(3).Child("kind"),
			),
			doc: stringtest.LinesLF("kind: Cafe", "items:", "  - {}"),
		},
		"mapping that held only the field": {
			schema: closed.WithoutFields(root.Child("meta", "kind")),
			doc:    stringtest.LinesLF("meta:", "  kind: Cafe"),
		},
		"item of a sequence": {
			schema: closed.WithoutFields(root.Child("items").Index(1).Child("kind")),
			doc:    stringtest.LinesLF("items:", "  - kind: Cafe", "  - kind: Hours"),
			err:    "cafe.yaml:2:5: $.items[0].kind~: value is not allowed",
		},
		"anchor on the field": {
			schema: closed.WithoutFields(kind),
			doc:    stringtest.LinesLF("kind: &k Cafe", "meta:", "  name: *k"),
		},
		"field that a merge key also brings in": {
			schema: closed.WithoutFields(kind),
			doc:    stringtest.LinesLF("<<: {kind: Hours}", "kind: Cafe"),
		},
		"decoded name of a respelled key": {
			schema: closed.WithoutFields(root.Child("16")),
			doc:    "0x10: Cafe\n",
		},
		"source spelling of a respelled key": {
			schema: closed.WithoutFields(root.Child("0x10")),
			doc:    "0x10: Cafe\n",
			err:    "cafe.yaml:1:1: $.0x10~: value is not allowed",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.doc, niceyaml.WithName("cafe.yaml"))

			err := doc.Validate(t.Context(), tc.schema)
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, schema.ErrViolation)
			assert.Equal(t, tc.err, err.Error())
		})
	}

	t.Run("value", func(t *testing.T) {
		t.Parallel()

		data := map[string]any{
			"apiVersion": "v1",
			"meta":       map[string]any{"kind": "Cafe", "name": "yamull"},
			"items":      []any{map[string]any{"kind": "Cafe"}},
		}

		s := closed.WithoutFields(apiVersion, root.Child("meta", "kind"), root.Child("items").Index(0).Child("kind"))
		require.NoError(t, s.ValidateValue(t.Context(), data))

		// The removal works on a copy, so the data keeps every field.
		assert.Equal(t, map[string]any{
			"apiVersion": "v1",
			"meta":       map[string]any{"kind": "Cafe", "name": "yamull"},
			"items":      []any{map[string]any{"kind": "Cafe"}},
		}, data)

		err := closed.WithoutFields(apiVersion).ValidateValue(t.Context(), data)
		require.ErrorIs(t, err, schema.ErrViolation)
	})

	t.Run("deprecated field", func(t *testing.T) {
		t.Parallel()

		s := compileSchema(t, cafeSchema)
		doc := yamltest.FirstDocument(t, "legacyPricing: true\n")

		warnings := niceyaml.NewWarnings()
		require.NoError(t, doc.Validate(warnings.Context(t.Context()), s))
		require.ErrorIs(t, warnings.Err(), schema.ErrDeprecated)

		warnings = niceyaml.NewWarnings()
		require.NoError(t, doc.Validate(warnings.Context(t.Context()), s.WithoutFields(root.Child("legacyPricing"))))
		require.NoError(t, warnings.Err())
	})

	t.Run("shares the validator", func(t *testing.T) {
		t.Parallel()

		derived := closed.WithoutFields(kind)
		assert.Same(t, closed.JSONSchema(), derived.JSONSchema())
		assert.NotSame(t, closed, derived)

		// The call does not change the schema that WithoutFields derived
		// from.
		doc := yamltest.FirstDocument(t, "kind: Cafe\n")
		require.ErrorIs(t, doc.Validate(t.Context(), closed), schema.ErrViolation)
	})

	t.Run("accept all", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, schema.AcceptAll().WithoutFields(kind).ValidateValue(t.Context(), "value"))
	})

	t.Run("panics", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			path paths.Path
			want string
		}{
			"root": {
				path: root,
				want: "schema.Schema.WithoutFields: path $ does not end in a name",
			},
			"index": {
				path: root.Child("items").Index(0),
				want: "schema.Schema.WithoutFields: path $.items[0] does not end in a name",
			},
			"key": {
				path: kind.Key(),
				want: "schema.Schema.WithoutFields: path $.kind~ does not end in a name",
			},
			"wildcard": {
				path: root.Child("items").IndexAll().Child("kind"),
				want: "schema.Schema.WithoutFields: path $.items[*].kind holds the index-all selector [*]",
			},
			"recursive": {
				path: root.Recursive("kind"),
				want: "schema.Schema.WithoutFields: path $..kind does not end in a name",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, tc.want, func() { closed.WithoutFields(tc.path) })
			})
		}
	})
}

func TestAcceptAll(t *testing.T) {
	t.Parallel()

	t.Run("returns a new schema on each call", func(t *testing.T) {
		t.Parallel()

		first := schema.AcceptAll()
		*first = schema.Schema{}

		again := schema.AcceptAll()
		assert.NotSame(t, first, again)
		assert.True(t, again.AcceptsAll())
	})

	t.Run("passes every value", func(t *testing.T) {
		t.Parallel()

		warnings := niceyaml.NewWarnings()
		require.NoError(t, schema.AcceptAll().ValidateValue(warnings.Context(t.Context()), "value"))
		require.NoError(t, schema.AcceptAll().ValidateValue(t.Context(), nil))
		require.NoError(t, warnings.Err())
	})

	t.Run("passes a document without a decode", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			body string
		}{
			"mapping":            {body: "kind: Deployment\n"},
			"undefined alias":    {body: "a: *nope\n"},
			"excessive aliasing": {body: yamltest.AliasLevels(7)},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.body)
				require.NoError(t, doc.Validate(t.Context(), schema.AcceptAll()))
			})
		}
	})

	t.Run("returns the error of the document", func(t *testing.T) {
		t.Parallel()

		docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString("a: 1\n---\nb: [\n"), 2)
		require.ErrorIs(t, docs[1].Err(), niceyaml.ErrSyntax)
		require.ErrorIs(t, docs[1].Validate(t.Context(), schema.AcceptAll()), niceyaml.ErrSyntax)
	})

	t.Run("resolves itself", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "a: *nope\n")

		all := schema.AcceptAll()
		ref, err := all.Resolve(t.Context(), doc)
		require.NoError(t, err)
		assert.Same(t, all, ref.Schema())

		reg := schema.NewRegistry(schema.WithResolvers(schema.AcceptAll(), compileSchema(t, `false`)))
		require.NoError(t, reg.Check(t.Context(), doc))
	})
}
