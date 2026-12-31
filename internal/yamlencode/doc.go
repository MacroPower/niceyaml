// Package yamlencode is a copy of the encoder of go-yaml. Every encode of
// niceyaml runs this copy.
//
// The copy holds go-yaml's encode.go, struct.go, and stdlib_quote.go, and
// the encode options of its option.go, at the commit that UPSTREAM_COMMIT
// names. The sync.sh script copies them from a checkout of go-yaml at
// that commit. It rewrites the package clause, and it points the import
// of go-yaml's internal errors package at the stand-in for it in
// internal/yamldecode/errors. The script ports go-yaml's encoder tests
// too.
//
// The copy builds on the go-yaml module that go.mod requires for the ast,
// printer, and token packages. So the commit of the copy must match the
// version that go.mod requires. LICENSE holds the license of go-yaml.
//
// The sync.sh script applies each diff under patches, in the order of
// their numbers, after it copies the files. Each diff groups the changes of
// one area. Put a change to a copied file into the diff of its area, so that
// the next sync keeps it. The tests of this package hold a case for each
// difference from go-yaml's encoder.
//
// The upstream.go and yaml.go files, which sync.sh does not write, stand
// in for the parts of go-yaml that the copy needs outside the copied
// files. The Marshal, MarshalWithOptions, MarshalContext, and ValueToNode
// functions are copies of go-yaml's. The comment, path, map, and
// marshaler types are aliases of go-yaml's types. So a type that
// implements a marshaler interface of go-yaml encodes itself through the
// copy. A [MapSlice] that a decode returns encodes as a mapping.
//
// The go-yaml printer writes some nodes in a form that does not read
// back. The copy keeps that printer, and the encoder package rewrites or
// refuses each such node.
//
// # Marshalers
//
// The encoder reads the YAML of a marshaler with [ParseDocument], as a
// decode of niceyaml reads it. It reads the JSON of a MarshalJSON method
// with [JSONValue]. It looks up the marshalers of the options by the type
// of each value, inside an interface too.
//
// The [RefuseValue] option makes the encoder refuse the values of a type.
// The encoder refuses a value that contains itself with an error that
// matches [ErrSelfReference].
//
// # Struct Tags
//
// These rules cover the anchor, alias, and inline options of struct tags:
//
//   - The encoder writes a pointer that an anchor holds in full, and not
//     as an alias, where an alias of the anchor reads another value, except
//     in the cases below.
//   - An inline field with an anchor, such as `yaml:",inline,anchor=x"`,
//     puts the anchor on the mapping of the struct.
//   - The encoder leaves out each entry of an inline field whose key
//     another field of the struct has. The encode fails when an alias that
//     remains in the YAML of a marshaler reads an anchor in such an entry.
//   - The encoder writes an entry that two inline fields share once. The
//     encode fails when their entries for one key differ. The entries of a
//     pointer that an anchor holds are an exception, because an entry of
//     another field replaces them.
//   - The encoder writes at most one merge key into a mapping. The encode
//     fails when the inline fields of a struct need two.
//   - The encode fails for a value that needs two anchors.
//
// Some values encode without an error and do not read back. A decode sets a
// field tagged `yaml:",inline,alias"` only from a merge of an alias. So the
// text loses the value of such a field when the encoder does not write an
// alias for it. An alias can also read another value in these cases:
//
//   - The mapping of an unnamed inline anchor, `yaml:",inline,anchor"`,
//     holds entries of other fields. A merge of its alias in an inline alias
//     field reads those entries too. An alias of a pointer whose type holds
//     an inline alias field can also read them.
//   - A field tagged `yaml:",inline"` holds an anchored pointer to a struct
//     with an inline alias field. A merge of the alias can set or change that
//     inner field.
//
// # Sync
//
// To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml.
//  2. Require the new commit of go-yaml in go.mod. The copies of
//     go-yaml's scanner, parser, and decoder build on the same module, so
//     sync those copies too.
//  3. Run sync.sh with the path of the clone, and fix each diff that does
//     not apply.
//  4. Run the tests of this package. The differential tests compare the
//     copy with go-yaml's encoder.
package yamlencode
