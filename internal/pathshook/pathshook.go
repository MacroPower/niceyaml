// Package pathshook holds what the paths package hands to the internal
// packages of niceyaml without adding it to the API of paths.
//
// The paths package sets each variable when it loads, so a package that
// imports both finds every variable set. The paths package imports this
// package, so this package cannot import paths. A parameter that names a
// type of paths, such as a *paths.Resolver, thus has the type any here.
package pathshook

import "github.com/goccy/go-yaml/ast"

// MappingKeys returns the positions of the keys of mapping that r, a
// *paths.Resolver, keeps for the lookups of its paths. Each position is an
// index in the Values of mapping. The names map holds the position of the
// last entry with each key name, as
// [go.jacobcolvin.com/niceyaml/paths.Resolver.KeyName] spells keys. It
// also holds the last `<<` merge key under the name `<<` when mapping does
// not hold a real key of that name. The merges slice holds the position of
// each `<<` merge key, in document order.
//
// The resolver reads the keys of mapping the first time a lookup or a call
// of MappingKeys asks for them. Later lookups and calls share the map and
// the slice of that read, so a caller must not change them.
var MappingKeys func(r any, mapping *ast.MappingNode) (names map[string]int, merges []int)
