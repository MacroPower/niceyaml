package schema_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/jsonschema"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/schema"
)

// Shared holds a field that the structs of [TestCheckFields] embed.
type Shared struct {
	Note string `json:"note"`
}

type (
	jsonNamed struct {
		Name string `json:"name"`
		Port int    `json:"port,omitempty"`
	}

	yamlNamed struct {
		ServerName string `yaml:"server_name"`
		Port       int
	}

	jsonOptions struct {
		Port int `json:"Port,omitempty" yaml:"port"`
	}

	tagsAgree struct {
		Port int `json:"port" yaml:"port,omitempty"`
	}

	yamlOptionsOnly struct {
		ServerPort int `json:"serverPort" yaml:",omitempty"`
	}

	dashName struct {
		Dash string `yaml:"-,"`
	}

	decoderSkips struct {
		Name  string `json:"name"`
		Cache string `yaml:"-"`
	}

	genSkips struct {
		Port int `json:"-" yaml:"port"`
	}

	bothSkip struct {
		Name  string `json:"name"`
		Cache string `json:"-"`
		cache string //nolint:unused // Only reflect reads the field.
	}

	embedsShared struct {
		Shared

		Price int `json:"price"`
	}

	inlinesShared struct {
		Shared `yaml:",inline"`

		Price int `json:"price"`
	}

	skipsShared struct {
		Shared `yaml:"-"`

		Price int `json:"price"`
	}

	namedInline struct {
		Extra Shared `yaml:",inline"`
	}

	jsonNamedInline struct {
		Shared `json:"shared" yaml:",inline"`
	}

	genSkipsInline struct {
		Shared `json:"-" yaml:",inline"`

		Price int `json:"price"`
	}

	embedOption struct {
		Extra Shared `json:",embed"`
	}

	embedOptionInline struct {
		Extra Shared `json:",embed" yaml:",inline"`
	}

	decoderSkipsEmbedOption struct {
		Extra Shared `json:",embed" yaml:"-"`

		Price int `json:"price"`
	}

	embedMap struct {
		Name  string            `json:"name"`
		Extra map[string]string `json:",embed"`
	}

	nested struct {
		Items map[string][]*yamlNamed `json:"items"`
	}

	holdsText struct {
		At text `json:"at"`
	}

	holdsProvided struct {
		Server provided `json:"server"`
	}

	holdsEndpoint struct {
		Endpoint endpoint `json:"endpoint"`
		Timeout  int
	}

	holdsQuantity struct {
		Memory quantity `json:"memory"`
	}
)

// endpoint stands for a type of another package, whose fields the program
// cannot tag. A [niceyaml.CustomUnmarshaler] decodes it whole.
type endpoint struct {
	Host string
	Port int
}

// quantity stands for a type of another package that decodes itself
// through UnmarshalJSON, as [niceyaml.JSONUnmarshalers] turns on.
type quantity struct {
	Value int
	Unit  string
}

func (q *quantity) UnmarshalJSON(b []byte) error {
	var s string

	err := json.Unmarshal(b, &s)
	if err != nil {
		return err //nolint:wrapcheck // The test returns the error as it is.
	}

	q.Unit = strings.TrimLeft(s, "0123456789")

	v, err := strconv.Atoi(strings.TrimSuffix(s, q.Unit))
	if err != nil {
		return err //nolint:wrapcheck // The test returns the error as it is.
	}

	q.Value = v

	return nil
}

// decodeEndpoint decodes an [endpoint] from its "host:port" text.
var decodeEndpoint = niceyaml.CustomUnmarshaler(
	func(_ context.Context, e *endpoint, decode func(any) error) error {
		var s string

		err := decode(&s)
		if err != nil {
			return err
		}

		host, port, err := net.SplitHostPort(s)
		if err != nil {
			return err //nolint:wrapcheck // The test returns the error as it is.
		}

		e.Host = host
		e.Port, err = strconv.Atoi(port)

		return err //nolint:wrapcheck // The test returns the error as it is.
	},
)

// provided supplies its own schema, which names its field as the decoder
// does.
type provided struct {
	ServerName string `yaml:"server_name"`
}

func (provided) JSONSchema(context.Context, jsonschema.TypeContext) (jsonschema.TypeSchema, error) {
	return jsonschema.TypeSchema{Value: &jsonschema.Schema{
		Type:       "object",
		Properties: map[string]*jsonschema.Schema{"server_name": {Type: "string"}},
		Required:   []string{"server_name"},
	}}, nil
}

// text decodes itself from a string, so its fields do not need tags.
type text struct {
	Value string
}

func (t text) MarshalText() ([]byte, error) {
	return []byte(t.Value), nil
}

func (t *text) UnmarshalText(b []byte) error {
	t.Value = string(b)

	return nil
}

// fieldsCase is a case of [TestCheckFields] for one type.
type fieldsCase struct {
	// The call of [schema.CheckFields] for the type.
	check func() error
	// The function that returns the schema that the generator writes for
	// the type.
	gen func(t *testing.T) *schema.Schema
	// The function that decodes doc into the type.
	decode func(ctx context.Context, doc *niceyaml.Node) error
	// A document that the type decodes.
	input string
	// A message for each field that the check reports, without the text of
	// [schema.ErrFieldMismatch].
	want []string
}

// fieldsCaseFor returns a [fieldsCase] for T.
func fieldsCaseFor[T any](input string, want ...string) fieldsCase {
	return fieldsCase{
		check: func() error { return schema.CheckFields[T]() },
		gen: func(t *testing.T) *schema.Schema {
			t.Helper()

			generated, err := jsonschema.GenerateFor[T](t.Context())
			require.NoError(t, err)

			return schema.FromJSONSchema(jsonschema.MustCompile(generated))
		},
		decode: func(ctx context.Context, doc *niceyaml.Node) error {
			_, err := doc.Decode[T](ctx, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))

			return err
		},
		input: input,
		want:  want,
	}
}

func TestCheckFields(t *testing.T) {
	t.Parallel()

	yamlNamedWant := []string{
		`yamlNamed.ServerName: field needs json:"server_name", because gen names it "ServerName" ` +
			`and the decode reads "server_name"`,
		`yamlNamed.Port: field needs json:"port", because gen names it "Port" and the decode reads "port"`,
	}

	tcs := map[string]fieldsCase{
		"json tags":                   fieldsCaseFor[jsonNamed]("name: a\nport: 1\n"),
		"yaml tag and untagged field": fieldsCaseFor[yamlNamed]("server_name: a\nport: 1\n", yamlNamedWant...),
		"json tag with options": fieldsCaseFor[jsonOptions]("port: 1\n",
			`jsonOptions.Port: field needs json:"port,omitempty", because gen names it "Port" `+
				`and the decode reads "port"`,
		),
		"yaml and json tags that agree": fieldsCaseFor[tagsAgree]("port: 1\n"),
		"yaml tag that holds only options": fieldsCaseFor[yamlOptionsOnly]("serverport: 1\n",
			`yamlOptionsOnly.ServerPort: field needs yaml:"serverPort,omitempty", because gen names it "serverPort" `+
				`and the decode reads "serverport"`,
		),
		"yaml name of a dash": fieldsCaseFor[dashName]("\"-\": a\n",
			`dashName.Dash: field needs a yaml name other than "-", because the decode reads "-" `+
				`and gen cannot name a property "-"`,
		),
		"field the decoder skips": fieldsCaseFor[decoderSkips]("name: a\n",
			`decoderSkips.Cache: field needs json:"-", because the decode skips it and gen names it "Cache"`,
		),
		"field gen leaves out": fieldsCaseFor[genSkips]("port: 1\n",
			`genSkips.Port: field needs json:"port", because gen leaves it out and the decode reads "port"`,
		),
		"field both leave out": fieldsCaseFor[bothSkip]("name: a\n"),
		"embedded struct without an inline option": fieldsCaseFor[embedsShared]("shared:\n  note: a\nprice: 1\n",
			`embedsShared.Shared: embedded struct needs yaml:",inline", because gen reads it inline `+
				`and the decode nests it`,
		),
		"embedded struct with an inline option": fieldsCaseFor[inlinesShared]("note: a\nprice: 1\n"),
		"embedded struct the decoder skips": fieldsCaseFor[skipsShared]("price: 1\n",
			`skipsShared.Shared: embedded struct needs json:"-", because the decode skips it and gen reads it inline`,
		),
		"named field with an inline option": fieldsCaseFor[namedInline]("note: a\n",
			`namedInline.Extra: named field has an inline option, which the decode reads inline and gen nests`,
		),
		"embedded field with a JSON name and an inline option": fieldsCaseFor[jsonNamedInline]("note: a\n",
			`jsonNamedInline.Shared: embedded field has a JSON name and an inline option, `+
				`which the decode reads inline and gen nests`,
		),
		"field gen leaves out with an inline option": fieldsCaseFor[genSkipsInline]("note: a\nprice: 1\n",
			`genSkipsInline.Shared: field has json:"-" and an inline option, `+
				`which the decode reads inline and gen leaves out`,
		),
		"embed option": fieldsCaseFor[embedOption]("extra:\n  note: a\n",
			`embedOption.Extra: field with the embed option needs yaml:",inline", because gen reads it inline `+
				`and the decode nests it`,
		),
		"embed option with an inline option": fieldsCaseFor[embedOptionInline]("note: a\n"),
		"embed option the decoder skips": fieldsCaseFor[decoderSkipsEmbedOption]("price: 1\n",
			`decoderSkipsEmbedOption.Extra: field with the embed option needs json:"-", `+
				`because the decode skips it and gen reads it inline`,
		),
		"embed option on a map": fieldsCaseFor[embedMap]("name: a\nextra:\n  b: c\n",
			`embedMap.Extra: field with the embed option needs json:"extra", because gen merges its entries `+
				`into the parent and the decode reads "extra"`,
		),
		"struct the decode reaches": fieldsCaseFor[nested](
			"items:\n  a:\n    - server_name: a\n      port: 1\n",
			yamlNamedWant...,
		),
		"type that decodes itself":          fieldsCaseFor[holdsText]("at: a\n"),
		"type that supplies its own schema": fieldsCaseFor[holdsProvided]("server:\n  server_name: a\n"),
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)
			require.NoError(t, tc.decode(t.Context(), doc), "the type decodes the input")

			err := tc.check()
			if len(tc.want) == 0 {
				require.NoError(t, err)
				require.NoError(t, doc.Validate(t.Context(), tc.gen(t)), "the generated schema accepts the input")

				return
			}

			require.ErrorIs(t, err, schema.ErrFieldMismatch)

			want := make([]string, 0, len(tc.want))
			for _, msg := range tc.want {
				want = append(want, schema.ErrFieldMismatch.Error()+": "+msg)
			}

			require.EqualError(t, err, strings.Join(want, "\n"))

			var joined interface{ Unwrap() []error }

			require.ErrorAs(t, err, &joined)

			for _, branch := range joined.Unwrap() {
				require.ErrorIs(t, branch, schema.ErrFieldMismatch)
			}

			require.Error(t, doc.Validate(t.Context(), tc.gen(t)), "the generated schema rejects the input")
		})
	}
}

func TestCheckFieldsUnmarshalers(t *testing.T) {
	t.Parallel()

	endpointWant := []string{
		`holdsEndpoint.Timeout: field needs json:"timeout", because gen names it "Timeout" ` +
			`and the decode reads "timeout"`,
		`endpoint.Host: field needs json:"host", because gen names it "Host" and the decode reads "host"`,
		`endpoint.Port: field needs json:"port", because gen names it "Port" and the decode reads "port"`,
	}
	timeoutWant := endpointWant[:1]
	quantityWant := []string{
		`quantity.Value: field needs json:"value", because gen names it "Value" and the decode reads "value"`,
		`quantity.Unit: field needs json:"unit", because gen names it "Unit" and the decode reads "unit"`,
	}

	tcs := map[string]struct {
		check func(us ...niceyaml.TypeRule) error
		us    []niceyaml.TypeRule
		want  []string
	}{
		"type without an unmarshaler": {
			check: schema.CheckFields[holdsEndpoint],
			want:  endpointWant,
		},
		"custom unmarshaler": {
			check: schema.CheckFields[holdsEndpoint],
			us:    []niceyaml.TypeRule{decodeEndpoint},
			want:  timeoutWant,
		},
		"nil function removes a custom unmarshaler": {
			check: schema.CheckFields[holdsEndpoint],
			us:    []niceyaml.TypeRule{decodeEndpoint, niceyaml.CustomUnmarshaler[endpoint](nil)},
			want:  endpointWant,
		},
		"UnmarshalJSON methods off": {
			check: schema.CheckFields[holdsQuantity],
			want:  quantityWant,
		},
		"UnmarshalJSON methods on": {
			check: schema.CheckFields[holdsQuantity],
			us:    []niceyaml.TypeRule{niceyaml.JSONUnmarshalers(true)},
		},
		"last JSONUnmarshalers applies": {
			check: schema.CheckFields[holdsQuantity],
			us:    []niceyaml.TypeRule{niceyaml.JSONUnmarshalers(true), niceyaml.JSONUnmarshalers(false)},
			want:  quantityWant,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.check(tc.us...)
			if len(tc.want) == 0 {
				require.NoError(t, err)

				return
			}

			want := make([]string, 0, len(tc.want))
			for _, msg := range tc.want {
				want = append(want, schema.ErrFieldMismatch.Error()+": "+msg)
			}

			require.ErrorIs(t, err, schema.ErrFieldMismatch)
			require.EqualError(t, err, strings.Join(want, "\n"))
		})
	}
}

func TestCheckFieldsUnmarshalersMatchDecode(t *testing.T) {
	t.Parallel()

	us := []niceyaml.TypeRule{decodeEndpoint, niceyaml.JSONUnmarshalers(true)}

	type config struct {
		Endpoint endpoint `json:"endpoint"`
		Memory   quantity `json:"memory"`
	}

	require.NoError(t, schema.CheckFields[config](us...))

	doc := yamltest.FirstDocument(t, "endpoint: a.test:80\nmemory: 64Mi\n")

	got, err := doc.Decode[config](t.Context(),
		niceyaml.OverrideTypeRules(us...),
		niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
	)
	require.NoError(t, err)
	require.Equal(t, config{
		Endpoint: endpoint{Host: "a.test", Port: 80},
		Memory:   quantity{Value: 64, Unit: "Mi"},
	}, got)
}

// typeConfig is the type of [TestCheckType]. Gen requires each field
// without omitzero.
type typeConfig struct {
	Kitchen typePrinter   `json:"kitchen"`
	Spare   *typePrinter  `json:"spare,omitzero"`
	Name    string        `json:"name"`
	Old     string        `json:"old"             jsonschema:"deprecated=true"`
	Seats   int           `json:"seats"`
	Tables  []typePrinter `json:"tables,omitzero"`
}

// typePrinter is a printer of [typeConfig].
type typePrinter struct {
	Port int `json:"port"`
}

func TestCheckType(t *testing.T) {
	t.Parallel()

	generated := func(t *testing.T) *schema.Schema {
		t.Helper()

		doc, err := jsonschema.GenerateFor[typeConfig](t.Context())
		require.NoError(t, err)

		return schema.FromJSONSchema(jsonschema.MustCompile(doc))
	}

	written := func(text string) func(t *testing.T) *schema.Schema {
		return func(t *testing.T) *schema.Schema {
			t.Helper()

			s, err := schema.Compile(t.Context(), []byte(text))
			require.NoError(t, err)

			return s
		}
	}

	tcs := map[string]struct {
		schema   func(t *testing.T) *schema.Schema
		defaults []niceyaml.TypeRule
		want     []string
		marks    []error
	}{
		"generated schema": {
			schema:   generated,
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Seats = 20 })},
			want: []string{
				"$.old: required and deprecated",
				"$.seats: required, so its default 20 never applies",
			},
			marks: []error{schema.ErrUnfollowableDeprecation, schema.ErrUnusedDefault},
		},
		"optional with a default": {
			schema:   written(`{"properties": {"seats": {"type": "integer"}}}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Seats = 20 })},
		},
		"required with a zero default": {
			schema: written(`{"required": ["seats"]}`),
		},
		"required struct that merges": {
			schema:   written(`{"required": ["kitchen"]}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Kitchen.Port = 9100 })},
		},
		"default that a parent sets": {
			schema: written(`{"properties": {"kitchen": {"$ref": "#/$defs/printer"}},
  "$defs": {"printer": {"required": ["port"]}}}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Kitchen.Port = 9101 })},
			want: []string{
				stringtest.JoinLF(
					"$.kitchen.port: required, so its default 9101 never applies",
					"`-- typePrinter defaults port to 0 on its own, so omitzero makes port optional with 0 at its other places",
				),
			},
			marks: []error{schema.ErrUnusedDefault},
		},
		"default of an item": {
			schema:   written(`{"properties": {"tables": {"items": {"required": ["port"]}}}}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(p *typePrinter) { p.Port = 9100 })},
			want:     []string{"$.tables[*].port: required, so its default 9100 never applies"},
			marks:    []error{schema.ErrUnusedDefault},
		},
		"default of a nil pointer": {
			schema:   written(`{"properties": {"spare": {"anyOf": [{"type": "null"}, {"required": ["port"]}]}}}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(p *typePrinter) { p.Port = 9100 })},
			want:     []string{"$.spare.port: required, so its default 9100 never applies"},
			marks:    []error{schema.ErrUnusedDefault},
		},
		"required under a branch": {
			schema:   written(`{"anyOf": [{"required": ["seats"]}, {"required": ["name"]}]}`),
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Seats = 20 })},
		},
		"deprecated behind a $ref": {
			schema: written(`{"required": ["old"], "properties": {"old": {"$ref": "#/$defs/old"}},
  "$defs": {"old": {"deprecated": true}}}`),
			want:  []string{"$.old: required and deprecated"},
			marks: []error{schema.ErrUnfollowableDeprecation},
		},
		"deprecated behind a $dynamicRef": {
			schema: written(`{"required": ["old"], "properties": {"old": {"$dynamicRef": "#old"}},
  "$defs": {"old": {"$dynamicAnchor": "old", "deprecated": true}}}`),
			want:  []string{"$.old: required and deprecated"},
			marks: []error{schema.ErrUnfollowableDeprecation},
		},
		"deprecated in an allOf branch": {
			schema: written(`{"required": ["old"],
  "properties": {"old": {"allOf": [{"type": "string"}, {"deprecated": true}]}}}`),
			want:  []string{"$.old: required and deprecated"},
			marks: []error{schema.ErrUnfollowableDeprecation},
		},
		"deprecated behind a $ref to another document": {
			schema: func(t *testing.T) *schema.Schema {
				t.Helper()

				s, err := schema.NewRegistry().Schema(t.Context(), schema.FileFS(yamltest.MapFS(map[string]string{
					"s.json":    `{"required": ["old"], "properties": {"old": {"$ref": "defs.json"}}}`,
					"defs.json": `{"deprecated": true}`,
				}), "s.json"))
				require.NoError(t, err)

				return s
			},
		},
		"deprecated behind the anyOf of a pointer": {
			schema: written(`{"required": ["old"],
  "properties": {"old": {"anyOf": [{"type": "null"}, {"deprecated": true}]}}}`),
			want:  []string{"$.old: required and deprecated"},
			marks: []error{schema.ErrUnfollowableDeprecation},
		},
		"deprecated under a branch": {
			schema: written(`{"required": ["old"],
  "properties": {"old": {"anyOf": [{"type": "string"}, {"deprecated": true}]}}}`),
		},
		"deprecated and optional": {
			schema: written(`{"properties": {"old": {"deprecated": true}}}`),
		},
		"deprecated root": {
			schema: written(`{"deprecated": true, "properties": {"name": {"type": "string"}}}`),
		},
		"accept all": {
			schema:   func(*testing.T) *schema.Schema { return schema.AcceptAll() },
			defaults: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(c *typeConfig) { c.Seats = 20 })},
		},
		"nil schema": {
			schema: func(*testing.T) *schema.Schema { return nil },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := schema.CheckType[typeConfig](tc.schema(t), tc.defaults...)
			if len(tc.want) == 0 {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			require.False(t, niceyaml.IsInvalid(err))

			var (
				rows  []string
				marks []error
			)

			for p := range niceyaml.Problems(err) {
				rows = append(rows, niceyaml.FormatError(p.Err))

				for _, mark := range []error{schema.ErrUnfollowableDeprecation, schema.ErrUnusedDefault} {
					if errors.Is(p.Err, mark) {
						marks = append(marks, mark)
					}
				}
			}

			assert.Equal(t, tc.want, rows)
			assert.Equal(t, tc.marks, marks)
		})
	}
}

// inlineSeats is a struct that the types of [TestCheckTypeInlinePointer]
// hold inline.
type inlineSeats struct {
	Seats int    `yaml:"seats"`
	Tag   string `yaml:"tag"`
}

// inlineLoop is a struct type that holds itself inline.
type inlineLoop struct {
	Next  *inlineLoop `yaml:",inline"`
	Seats int         `yaml:"seats"`
}

// inlineLeft and [inlineRight] hold each other inline.
type inlineLeft struct {
	Right *inlineRight `yaml:",inline"`
	Seats int          `yaml:"seats"`
}

// inlineRight and [inlineLeft] hold each other inline.
type inlineRight struct {
	Left *inlineLeft `yaml:",inline"`
}

func TestCheckTypeInlinePointer(t *testing.T) {
	t.Parallel()

	type pointer struct {
		In *inlineSeats `yaml:",inline"`
	}

	type pointerToPointer struct {
		In **inlineSeats `yaml:",inline"`
	}

	type nested struct {
		In *pointer `yaml:",inline"`
	}

	type anchor struct {
		In *inlineSeats `yaml:",inline,alias"`
	}

	type anchorValue struct {
		In inlineSeats `yaml:",inline,alias"`
	}

	type anchorNested struct {
		In pointer `yaml:",inline,alias"`
	}

	type looped struct {
		In pointerLoop `yaml:",inline"`
	}

	type shadowed struct {
		In    *inlineSeats `yaml:",inline"`
		Seats int          `yaml:"seats"`
	}

	type shadowedValue struct {
		In    inlineSeats `yaml:",inline"`
		Seats int         `yaml:"seats"`
	}

	type shadowedDeep struct {
		In    *pointer `yaml:",inline"`
		Seats int      `yaml:"seats"`
	}

	seats := niceyaml.TypeDefaults(func(s *inlineSeats) { s.Seats = 20 })

	tcs := map[string]struct {
		check func(s *schema.Schema, rules ...niceyaml.TypeRule) error
		rules []niceyaml.TypeRule
		want  string
	}{
		"nil pointer": {
			check: schema.CheckType[pointer],
			rules: []niceyaml.TypeRule{seats},
			want:  "$.seats: required, so its default 20 never applies",
		},
		"nil pointer without defaults": {
			check: schema.CheckType[pointer],
		},
		"nil pointer to a pointer": {
			check: schema.CheckType[pointerToPointer],
			rules: []niceyaml.TypeRule{seats},
			want:  "$.seats: required, so its default 20 never applies",
		},
		"nil pointer under a nil pointer": {
			check: schema.CheckType[nested],
			rules: []niceyaml.TypeRule{seats},
			want:  "$.seats: required, so its default 20 never applies",
		},
		"pointer that a parent sets": {
			check: schema.CheckType[pointer],
			rules: []niceyaml.TypeRule{
				seats,
				niceyaml.TypeDefaults(func(p *pointer) { p.In = &inlineSeats{Seats: 30} }),
			},
			want: "$.seats: required, so its default 30 never applies",
		},
		// Only a merge key fills a field that reads an anchor, so the
		// defaults below it apply when the document writes seats.
		"nil pointer that reads an anchor": {
			check: schema.CheckType[anchor],
			rules: []niceyaml.TypeRule{seats},
		},
		"set pointer that reads an anchor": {
			check: schema.CheckType[anchor],
			rules: []niceyaml.TypeRule{
				niceyaml.TypeDefaults(func(a *anchor) { a.In = &inlineSeats{Seats: 30} }),
			},
		},
		"struct value that reads an anchor": {
			check: schema.CheckType[anchorValue],
			rules: []niceyaml.TypeRule{seats},
		},
		"nil pointer in a struct value that reads an anchor": {
			check: schema.CheckType[anchorNested],
			rules: []niceyaml.TypeRule{seats},
		},
		// The outer field takes the value of the document, and the inner
		// field keeps its default.
		"field that the outer struct names too": {
			check: schema.CheckType[shadowed],
			rules: []niceyaml.TypeRule{seats},
		},
		"field of a struct value that the outer struct names too": {
			check: schema.CheckType[shadowedValue],
			rules: []niceyaml.TypeRule{seats},
		},
		// A document also sets the field of a struct two levels down.
		"deeper field that the outer struct names too": {
			check: schema.CheckType[shadowedDeep],
			rules: []niceyaml.TypeRule{seats},
			want:  "$.seats: required, so its default 20 never applies",
		},
		// The check ends for a type that every decode rejects.
		"structs that hold each other": {
			check: schema.CheckType[inlineLeft],
			rules: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(l *inlineLeft) { l.Seats = 20 })},
			want:  "$.seats: required, so its default 20 never applies",
		},
		"struct that holds itself": {
			check: schema.CheckType[inlineLoop],
			rules: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(l *inlineLoop) { l.Seats = 20 })},
			want:  "$.seats: required, so its default 20 never applies",
		},
		"struct that points to itself": {
			check: schema.CheckType[inlineLoop],
			rules: []niceyaml.TypeRule{niceyaml.TypeDefaults(func(l *inlineLoop) {
				l.Next = l
				l.Seats = 20
			})},
			want: "$.seats: required, so its default 20 never applies",
		},
		"pointer that points to itself": {
			check: schema.CheckType[looped],
			rules: []niceyaml.TypeRule{seats},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, err := schema.Compile(t.Context(), []byte(`{"required": ["seats"]}`))
			require.NoError(t, err)

			err = tc.check(s, tc.rules...)
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, schema.ErrUnusedDefault)
			require.EqualError(t, err, tc.want)
		})
	}
}

// pointerLoop is a pointer type that points to itself.
type pointerLoop *pointerLoop

func TestCheckTypePointerLoop(t *testing.T) {
	t.Parallel()

	type loopConfig struct {
		Loop  pointerLoop   `json:"loop"`
		Loops []pointerLoop `json:"loops"`
		Seats int           `json:"seats"`
	}

	s, err := schema.Compile(t.Context(), []byte(`{"required": ["loop", "loops", "seats"],
  "properties": {"loop": {}, "loops": {"items": {}}, "seats": {}}}`))
	require.NoError(t, err)

	require.NoError(t, schema.CheckType[pointerLoop](s))
	require.NoError(t, schema.CheckType[loopConfig](s))

	// The check reports each required field, also when its default holds a
	// pointer that points to itself.
	err = schema.CheckType[loopConfig](s, niceyaml.TypeDefaults(func(c *loopConfig) {
		var loop pointerLoop

		loop = &loop
		c.Loop = loop
		c.Loops = []pointerLoop{loop}
		c.Seats = 20
	}))
	require.ErrorIs(t, err, schema.ErrUnusedDefault)
	require.ErrorContains(t, err, "$.loop: required, so its default 0x")
	require.ErrorContains(t, err, "$.loops: required, so its default [0x")
	require.ErrorContains(t, err, "$.seats: required, so its default 20 never applies")
}

// sliceLoop is a slice type whose elements have its own type.
type sliceLoop []sliceLoop

func TestCheckTypeValueLoop(t *testing.T) {
	t.Parallel()

	type config struct {
		P any `json:"p"`
	}

	type mapConfig struct {
		P map[string]any `json:"p"`
	}

	type sliceConfig struct {
		P sliceLoop `json:"p"`
	}

	// Each of these types holds a value in one field. Encoding a box or an
	// embedded box reads that field. The other types hold the value in a
	// field that json.Marshal skips and fmt.Sprint reads.
	//
	//nolint:unused // json.Marshal and fmt.Sprint read the fields.
	type (
		box             struct{ V any }
		embedded        struct{ box }
		embeddedPointer struct{ *box }
		hidden          struct {
			Encodes any
			v       any
		}
		skipped struct {
			Encodes any
			V       any `json:"-"`
		}
		anyLoop     any
		embeddedAny struct {
			anyLoop

			Encodes any
		}
	)

	loopMap := func() map[string]any {
		m := map[string]any{}
		m["self"] = m

		return m
	}

	loopSlice := func() sliceLoop {
		s := make(sliceLoop, 1)
		s[0] = s

		return s
	}

	loopPointer := func() any {
		var loop pointerLoop

		loop = &loop

		return loop
	}

	loopAny := func() any {
		var loop any

		loop = &loop

		return loop
	}

	schemaOf := func(t *testing.T) *schema.Schema {
		t.Helper()

		s, err := schema.Compile(t.Context(), []byte(`{"required": ["p"]}`))
		require.NoError(t, err)

		return s
	}

	// Each want is the text of the default. It ends at the first digits of
	// the address when the text is a pointer.
	tcs := map[string]struct {
		value func() any
		want  string
	}{
		"pointer that points to itself": {
			value: loopPointer,
			want:  "0x",
		},
		"pointer to an interface that holds it": {
			value: loopAny,
			want:  "0x",
		},
		"pointer that ends in null": {
			value: func() any { return pointerLoop(new(pointerLoop)) },
			want:  "null never applies",
		},
		"map that holds itself": {
			value: func() any { return loopMap() },
			want:  "map[string]interface {}(...) never applies",
		},
		"pointer to a map that holds itself": {
			value: func() any {
				m := loopMap()

				return &m
			},
			want: "*map[string]interface {}(...) never applies",
		},
		"slice that holds itself": {
			value: func() any { return loopSlice() },
			want:  "schema_test.sliceLoop(...) never applies",
		},
		"pointer loop in a map": {
			value: func() any { return map[string]any{"a": loopPointer()} },
			want:  "map[a:0x",
		},
		"pointer loop in a struct": {
			value: func() any { return box{V: []any{loopAny()}} },
			want:  "{[0x",
		},
		"pointer loop beside a map that holds itself": {
			value: func() any { return []any{loopPointer(), loopMap()} },
			want:  "[]interface {}(...) never applies",
		},
		"struct that points to itself": {
			value: func() any {
				b := &box{}
				b.V = b

				return b
			},
			want: "&{0x",
		},
		"loop in an unexported field": {
			value: func() any { return hidden{Encodes: 20, v: loopPointer()} },
			want:  `{"Encodes":20} never applies`,
		},
		"loop in a field with the tag -": {
			value: func() any { return skipped{Encodes: 20, V: loopPointer()} },
			want:  `{"Encodes":20} never applies`,
		},
		"loop in an embedded interface of an unexported type": {
			value: func() any { return embeddedAny{Encodes: 20, anyLoop: loopPointer()} },
			want:  `{"Encodes":20} never applies`,
		},
		"loop in an embedded struct of an unexported type": {
			value: func() any { return embedded{box{V: loopPointer()}} },
			want:  "{{0x",
		},
		"loop in an embedded pointer to a struct of an unexported type": {
			value: func() any { return embeddedPointer{&box{V: loopPointer()}} },
			want:  "{0x",
		},
		"loop in an array": {
			value: func() any { return [1]any{loopPointer()} },
			want:  "[0x",
		},
		"loop in a map key": {
			value: func() any { return map[any]int{loopPointer(): 1} },
			want:  "map[0x",
		},
		"slice that holds a part of itself": {
			value: func() any {
				s := []any{func() {}, nil}
				s[1] = s[:1]

				return s
			},
			want: "[0x",
		},
		"map loop in an unexported field beside a function": {
			value: func() any { return hidden{Encodes: func() {}, v: loopMap()} },
			want:  "schema_test.hidden(...) never applies",
		},
		"map that repeats without a loop": {
			value: func() any {
				m := map[string]any{"a": 1}

				return []any{m, m}
			},
			want: `[{"a":1},{"a":1}] never applies`,
		},
		"map that repeats without a loop beside a function": {
			value: func() any {
				m := map[string]any{"a": 1}

				return []any{m, m, func() {}}
			},
			want: "[map[a:1] map[a:1] 0x",
		},
		"pointer that repeats without a loop": {
			value: func() any {
				n := new(20)

				return []any{n, n}
			},
			want: "[20,20] never applies",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := schema.CheckType[config](schemaOf(t), niceyaml.TypeDefaults(func(c *config) {
				c.P = tc.value()
			}))
			require.ErrorIs(t, err, schema.ErrUnusedDefault)
			require.ErrorContains(t, err, "$.p: required, so its default "+tc.want)
		})
	}

	t.Run("map field", func(t *testing.T) {
		t.Parallel()

		err := schema.CheckType[mapConfig](schemaOf(t), niceyaml.TypeDefaults(func(c *mapConfig) {
			c.P = loopMap()
		}))
		require.ErrorIs(t, err, schema.ErrUnusedDefault)
		require.EqualError(t, err,
			"$.p: required, so its default map[string]interface {}(...) never applies")
	})

	t.Run("slice field", func(t *testing.T) {
		t.Parallel()

		err := schema.CheckType[sliceConfig](schemaOf(t), niceyaml.TypeDefaults(func(c *sliceConfig) {
			c.P = loopSlice()
		}))
		require.ErrorIs(t, err, schema.ErrUnusedDefault)
		require.EqualError(t, err,
			"$.p: required, so its default schema_test.sliceLoop(...) never applies")
	})
}
