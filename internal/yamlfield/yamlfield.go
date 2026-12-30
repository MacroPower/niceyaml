// Package yamlfield holds the rules that go-yaml follows when it decodes a
// mapping into a struct. The rules give the key that each field reads, the
// fields that go-yaml skips, and the fields that it decodes inline.
//
// Code that pairs the fields of a decoded struct with the entries of its
// mapping calls [Name] for each field. The fields then pair as the decoder
// reads them.
//
// The fields of an inline struct sit beside the fields of its parent. When
// a field of the parent that is not inline has the same name as one of
// them, the decoder resets the field of the inline struct. Go-yaml sets it
// to zero, and the decoder of niceyaml sets it to the value that it started
// from. [OwnNames] returns the names of the fields of the parent that reset
// such a field.
//
// The decoder of niceyaml does not reset the fields of an inline struct
// that decodes itself, or a field that is itself inline. Neither decoder
// resets the fields of a struct that reads an anchor, which [ReadsAnchor]
// reports.
//
// Code that searches the types that a decode can reach from another type
// calls [Reaches]. For example, it can look for a type with a method that
// a decode calls. The search follows the fields that the decoder reads.
package yamlfield

import (
	"reflect"
	"slices"
	"strings"
)

// Name returns the name that go-yaml decodes field under. The second
// result reports whether the field is inline, so that its own fields sit
// beside its siblings. The third result reports whether go-yaml skips the
// field.
//
// The name comes from the yaml tag, or from the json tag when the field
// lacks a yaml tag. When that tag does not name the field, the name is the
// lowercased field name. Go-yaml skips an unexported field that is not
// embedded, and a field whose tag is "-".
func Name(field reflect.StructField) (string, bool, bool) {
	tag, skip := fieldTag(field)
	if skip {
		return "", false, true
	}

	name := strings.ToLower(field.Name)

	options := strings.Split(tag, ",")
	if options[0] != "" {
		name = options[0]
	}

	return name, slices.Contains(options[1:], "inline"), false
}

// ReadsAnchor reports whether field is inline and carries the alias option,
// as in `yaml:",inline,alias"`. The decoder fills such a field from the
// anchor that a `<<` merge key of the mapping names. It does not fill the
// field from the other keys of the mapping. The alias option of a tag that
// names the anchor, as in `yaml:",inline,alias=base"`, does not count.
func ReadsAnchor(field reflect.StructField) bool {
	if _, inline, skip := Name(field); skip || !inline {
		return false
	}

	tag, _ := fieldTag(field)

	// Go-yaml reads each option that starts with "alias" as the alias
	// option. An option with a "=" names the anchor.
	return slices.ContainsFunc(strings.Split(tag, ",")[1:], func(option string) bool {
		return strings.HasPrefix(option, "alias") && !strings.Contains(option, "=")
	})
}

// fieldTag returns the tag that go-yaml reads for field. It is the yaml
// tag, or the json tag when the field lacks a yaml tag. The second result
// reports whether go-yaml skips the field.
func fieldTag(field reflect.StructField) (string, bool) {
	if field.PkgPath != "" && !field.Anonymous {
		return "", true
	}

	tag := field.Tag.Get("yaml")
	if tag == "" {
		tag = field.Tag.Get("json")
	}

	return tag, tag == "-"
}

// OwnNames returns the name of each field of t, a struct type, as [Name]
// returns it. It leaves out the fields that go-yaml skips and the inline
// fields.
func OwnNames(t reflect.Type) map[string]bool {
	names := map[string]bool{}

	for field := range t.Fields() {
		if name, inline, skip := Name(field); !skip && !inline {
			names[name] = true
		}
	}

	return names
}

// Reaches reports whether the function at finds a type that a decode into t
// reaches. Those types are t itself and each type that the decoder reaches
// from t through a pointer, an array or slice element, a map key or
// element, or a struct field. The search follows only the struct fields
// that go-yaml does not skip, as [Name] reports.
//
// The first result of at reports whether at found the type, which ends the
// whole search. The second result reports whether the search leaves out the
// types below that type. The search calls the function once for each type,
// so it ends for a type that holds itself.
func Reaches(t reflect.Type, at func(reflect.Type) (bool, bool)) bool {
	return reaches(t, at, map[reflect.Type]bool{})
}

// reaches is [Reaches] for a search that already called the function at for
// the types in seen.
func reaches(t reflect.Type, at func(reflect.Type) (bool, bool), seen map[reflect.Type]bool) bool {
	if seen[t] {
		return false
	}

	seen[t] = true

	if found, stop := at(t); found || stop {
		return found
	}

	switch t.Kind() {
	case reflect.Pointer, reflect.Array, reflect.Slice:
		return reaches(t.Elem(), at, seen)

	case reflect.Map:
		return reaches(t.Key(), at, seen) || reaches(t.Elem(), at, seen)

	case reflect.Struct:
		for field := range t.Fields() {
			if _, _, skip := Name(field); !skip && reaches(field.Type, at, seen) {
				return true
			}
		}

		return false

	default:
		return false
	}
}
