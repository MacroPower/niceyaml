package schemalint

import (
	"fmt"
	"reflect"
	"slices"

	"go.jacobcolvin.com/x/jsonschema"

	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamlfield"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Finding is one problem that a lint found in a schema.
type Finding struct {
	// Message names the path of the property and the problem, as in
	// "$.seats: required, so its default 20 never applies".
	Message string
	// Details holds the text of each detail of the problem.
	Details []string
}

// RequiredDeprecated returns a [Finding] for each property that the
// document both requires and deprecates, as [Doc.Properties] reads them. A
// user cannot remove such a property, so the user cannot follow the
// warning about it.
func RequiredDeprecated(d *Doc) []Finding {
	var out []Finding

	for _, p := range d.Properties() {
		if p.Required && p.Deprecated {
			out = append(out, Finding{Message: fmt.Sprintf("%s: required and deprecated", p.Path)})
		}
	}

	return out
}

// UnusedDefaults returns a [Finding] for each property that the document
// requires, that a document replaces whole, and whose default is not zero.
// Every file must then write the property, so the default never applies.
// The walk reads the schema document beside t, the Go type that a file
// decodes into. The defaults function returns the addressable value that a
// decode of a type starts from.
//
// A mapping merges field by field into a struct, or into a pointer to a
// struct, when the struct does not decode itself. A document replaces every
// other value whole. The walk follows properties, items, and
// additionalProperties through the chains of schemas, as [Doc.Marked]
// describes a chain. Under an item, a map value, or a nil pointer, it reads
// the defaults of the type. Under a pointer that a parent default sets, it
// reads the value that the parent set. The walk reads a pointer that the
// inline option tags in the same way.
//
// The walk skips a field with the tag yaml:",inline,alias", because only a
// merge key of a document fills it. The keys that the mapping writes do
// not. The walk also skips a field of an inline struct when the struct that
// holds it inline has a field of the same name. The decoder then fills the
// outer field, and the inner field keeps its default.
//
// The type that declares a field can give the field another default than
// the one at the path of the property. A detail of the finding then names
// that other default.
func UnusedDefaults(d *Doc, t reflect.Type, defaults func(t reflect.Type) reflect.Value) []Finding {
	w := &defaultsWalk{
		doc:      d,
		defaults: defaults,
		onPath:   map[defaultsKey]bool{},
	}

	w.walk(d.root, defaults(t), paths.Doc())

	return w.found
}

// defaultsWalk walks a schema beside the Go type that a document of the
// schema decodes into. At each place, it also reads the defaults that the
// decode starts from.
type defaultsWalk struct {
	doc      *Doc
	defaults func(t reflect.Type) reflect.Value
	onPath   map[defaultsKey]bool
	found    []Finding
}

// defaultsKey names a schema and the Go type that the walk reads beside
// it.
//
//nolint:unused // The fields tell the keys of a map apart.
type defaultsKey struct {
	schema *jsonschema.Schema
	typ    reflect.Type
}

// walk reads the value at path with the schema s. A decode of the value
// starts from v. The walk follows properties, items, and
// additionalProperties of each schema in the chain of s. For a pointer, it
// reads the target, as [defaultsWalk.target] returns it. The walk skips a
// value without a target.
func (w *defaultsWalk) walk(s *jsonschema.Schema, v reflect.Value, path paths.Path) {
	v, ok := w.target(v)
	if !ok {
		return
	}

	t := v.Type()

	key := defaultsKey{schema: s, typ: t}
	if s == nil || w.onPath[key] {
		return
	}

	w.onPath[key] = true
	defer delete(w.onPath, key)

	group := w.doc.chain(s)

	switch {
	case t.Kind() == reflect.Struct && !unmarshaler.DecodesItself(t):
		w.fields(group, t, v, path)

	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		for _, g := range group {
			w.walk(g.Items, w.defaults(t.Elem()), path.IndexAll())
		}

	case t.Kind() == reflect.Map:
		for _, g := range group {
			w.walk(g.AdditionalProperties, w.defaults(t.Elem()), path.ChildAll())
		}
	}
}

// target returns the value that v points to through every pointer on it, or
// v itself when v is not a pointer. The target of a nil pointer is the
// defaults of its type. The bool result is false for a pointer type such as
// "type P *P", which points to itself and never ends in another type.
func (w *defaultsWalk) target(v reflect.Value) (reflect.Value, bool) {
	if unmarshaler.Base(v.Type()).Kind() == reflect.Pointer {
		return reflect.Value{}, false
	}

	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v = w.defaults(v.Type().Elem())
		} else {
			v = v.Elem()
		}
	}

	return v, true
}

// fields reads each field of v with the properties of the schemas of
// group. The value v is a struct of type t that a mapping merges into field
// by field. The method records each field that group requires, that a
// document replaces whole, and whose default is not zero.
func (w *defaultsWalk) fields(group []*jsonschema.Schema, t reflect.Type, v reflect.Value, path paths.Path) {
	required := map[string]bool{}
	props := map[string][]*jsonschema.Schema{}

	for _, g := range group {
		for _, name := range g.Required {
			required[name] = true
		}

		for name, sub := range g.Properties {
			props[name] = append(props[name], sub)
		}
	}

	for _, f := range w.fieldsOf(t, v, nil, nil) {
		at := path.Child(f.name)

		if required[f.name] && replacedWhole(f.value.Type()) && !f.value.IsZero() {
			w.found = append(w.found, w.defaultFinding(at, f))
		}

		for _, sub := range props[f.name] {
			w.walk(sub, f.value, at)
		}
	}
}

// defaultFinding returns the finding of the field f at path, which the
// schema requires although its default is not zero. The type that declares
// f can give the field another default than the one at path. A detail then
// names that other default.
func (w *defaultsWalk) defaultFinding(path paths.Path, f structField) Finding {
	finding := Finding{
		Message: fmt.Sprintf("%s: required, so its default %s never applies", path, valueText(f.value)),
	}

	own := w.defaults(f.owner).FieldByIndex(f.index)
	if reflect.DeepEqual(own.Interface(), f.value.Interface()) {
		return finding
	}

	text := valueText(own)
	finding.Details = []string{
		fmt.Sprintf("%s defaults %s to %s on its own, so omitzero makes %s optional with %s at "+
			"its other places", f.owner.Name(), f.name, text, f.name, text),
	}

	return finding
}

// structField is a field that a decode of a struct reads, with its default
// at one place.
type structField struct {
	owner reflect.Type
	value reflect.Value
	name  string
	index []int
}

// fieldsOf returns each field that a decode of v, a struct of type t,
// reads by name, with the fields of each struct that t holds inline. For
// an inline pointer, it reads the target, as [defaultsWalk.target] returns
// it. It leaves out the fields that the decoder skips or cannot set. The
// decoder fills a field that reads an anchor, as [yamlfield.ReadsAnchor]
// reports, only from a merge key. No key of the mapping itself sets it, so
// fieldsOf leaves out such a field.
//
// The holders are the types of the structs that hold v inline. A struct
// type can hold itself inline through a pointer. So that the search ends,
// fieldsOf leaves out a struct whose type is t or one of the holders.
//
// The shadowed map holds the names that [yamlfield.OwnNames] returns for the
// struct that holds v inline. The decoder gives a key with such a name to
// the field of that struct, and it resets the field of v to its default.
// So fieldsOf leaves out the field of v. The decoder does not reset a field
// that is itself inline, so shadowed does not apply to the fields below it.
func (w *defaultsWalk) fieldsOf(
	t reflect.Type,
	v reflect.Value,
	holders []reflect.Type,
	shadowed map[string]bool,
) []structField {
	var out []structField

	holders = append(holders, t)

	for i := range t.NumField() {
		field := t.Field(i)

		name, inline, skip := yamlfield.Name(field)
		if skip || !v.Field(i).CanInterface() {
			continue
		}

		if !inline {
			if !shadowed[name] {
				out = append(out, structField{owner: t, value: v.Field(i), name: name, index: []int{i}})
			}

			continue
		}

		if yamlfield.ReadsAnchor(field) {
			continue
		}

		inner, ok := w.target(v.Field(i))
		if !ok || slices.Contains(holders, inner.Type()) {
			continue
		}

		if inner.Kind() == reflect.Struct && !unmarshaler.DecodesItself(inner.Type()) {
			out = append(out, w.fieldsOf(inner.Type(), inner, holders, yamlfield.OwnNames(t))...)
		}
	}

	return out
}

// replacedWhole reports whether a document replaces a value of type t
// whole. The document merges a mapping field by field into a struct, or
// into a pointer to a struct, when the struct does not decode itself. It
// replaces every other value whole.
func replacedWhole(t reflect.Type) bool {
	base := unmarshaler.Base(t)

	return base.Kind() != reflect.Struct || unmarshaler.DecodesItself(base)
}
