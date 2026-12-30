package yamlfield_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlfield"
)

type embedded struct {
	E int
}

// fields holds one field for each rule that [yamlfield.Name],
// [yamlfield.ReadsAnchor], and [yamlfield.OwnNames] apply.
type fields struct {
	embedded //nolint:unused // Only reflect reads the field.

	Inner   embedded `yaml:",inline"`
	Plain   int
	YAML    int `json:"ignored"    yaml:"fromYAML"`
	JSON    int `json:"fromJSON"`
	Skipped int `yaml:"-"`
	Dash    int `yaml:"-,"`
	Options int `yaml:",omitempty"`
	private int //nolint:unused // Only reflect reads the field.

	Alias       embedded `yaml:",inline,alias"`
	AliasFirst  embedded `yaml:",alias,omitempty,inline"`
	AliasJSON   embedded `json:",inline,alias"` //nolint:staticcheck // go-yaml reads the options of a json tag.
	AliasPrefix embedded `yaml:",inline,aliases"`
	AliasNamed  embedded `yaml:",inline,alias=base"`
	AliasOnly   embedded `yaml:",alias"`
	AliasDash   embedded `yaml:"-"`
}

func TestName(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		field  string
		want   string
		inline bool
		skip   bool
	}{
		"lowercased field name":  {field: "Plain", want: "plain"},
		"yaml tag":               {field: "YAML", want: "fromYAML"},
		"json tag":               {field: "JSON", want: "fromJSON"},
		"dash tag":               {field: "Skipped", skip: true},
		"dash name with options": {field: "Dash", want: "-"},
		"options without a name": {field: "Options", want: "options"},
		"inline":                 {field: "Inner", want: "inner", inline: true},
		"unexported embedded":    {field: "embedded", want: "embedded"},
		"unexported":             {field: "private", skip: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			field, ok := reflect.TypeFor[fields]().FieldByName(tc.field)
			require.True(t, ok, "no field %s", tc.field)

			got, inline, skip := yamlfield.Name(field)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.inline, inline)
			assert.Equal(t, tc.skip, skip)
		})
	}
}

func TestReadsAnchor(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		field string
		want  bool
	}{
		"inline and alias":            {field: "Alias", want: true},
		"alias before inline":         {field: "AliasFirst", want: true},
		"json tag":                    {field: "AliasJSON", want: true},
		"option that starts as alias": {field: "AliasPrefix", want: true},
		"alias that names an anchor":  {field: "AliasNamed"},
		"alias without inline":        {field: "AliasOnly"},
		"inline without alias":        {field: "Inner"},
		"neither option":              {field: "Plain"},
		"skipped":                     {field: "AliasDash"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			field, ok := reflect.TypeFor[fields]().FieldByName(tc.field)
			require.True(t, ok, "no field %s", tc.field)

			assert.Equal(t, tc.want, yamlfield.ReadsAnchor(field))
		})
	}
}

func TestOwnNames(t *testing.T) {
	t.Parallel()

	want := map[string]bool{
		"embedded":  true,
		"plain":     true,
		"fromYAML":  true,
		"fromJSON":  true,
		"-":         true,
		"options":   true,
		"aliasonly": true,
	}

	assert.Equal(t, want, yamlfield.OwnNames(reflect.TypeFor[fields]()))
}

// target is the type that the searches of [TestReaches] look for.
type target struct{}

// stopper holds a [target]. The searches of [TestReaches] stop at stopper,
// so they do not find that target.
type stopper struct {
	Target target `yaml:"target"`
}

// loop holds a pointer to itself.
type loop struct {
	Next *loop `yaml:"next"`
}

func TestReaches(t *testing.T) {
	t.Parallel()

	targetType, stopperType := reflect.TypeFor[target](), reflect.TypeFor[stopper]()

	at := func(t reflect.Type) (bool, bool) {
		return t == targetType, t == stopperType
	}

	tcs := map[string]struct {
		typ  reflect.Type
		want bool
	}{
		"itself":        {typ: targetType, want: true},
		"pointer":       {typ: reflect.TypeFor[*target](), want: true},
		"slice":         {typ: reflect.TypeFor[[]target](), want: true},
		"array":         {typ: reflect.TypeFor[[2]target](), want: true},
		"map key":       {typ: reflect.TypeFor[map[target]int](), want: true},
		"map element":   {typ: reflect.TypeFor[map[int]target](), want: true},
		"field":         {typ: reflect.TypeFor[struct{ T target }](), want: true},
		"skipped field": {typ: reflect.TypeFor[struct{ t target }]()},
		"tag of dash": {typ: reflect.TypeFor[struct {
			T target `yaml:"-"`
		}]()},
		"stops above it": {typ: reflect.TypeFor[[]stopper]()},
		"recursive type": {typ: reflect.TypeFor[loop]()},
		"other type":     {typ: reflect.TypeFor[int]()},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamlfield.Reaches(tc.typ, at))
		})
	}
}
