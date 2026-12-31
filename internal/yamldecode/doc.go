// Package yamldecode is a copy of the decoder of go-yaml. Every decode of
// niceyaml runs this copy.
//
// The copy holds go-yaml's decode.go, context.go, struct.go, and
// internal/format at the commit that UPSTREAM_COMMIT names. The sync.sh
// script copies them from a checkout of go-yaml at that commit. It
// rewrites the package clause and the import paths of go-yaml's internal
// packages. It points the import of go-yaml's parser at the copy of that
// parser in internal/yamlparse, so a decode of text parses the text with
// that copy. The script ports go-yaml's decoder and fuzz tests too.
//
// The copy builds on the go-yaml module that go.mod requires for the ast
// and token packages. So the commit of the copy must match the version
// that go.mod requires. LICENSE holds the license of go-yaml.
//
// Each diff under patches holds the fixes of one area. The sync.sh script
// applies the diffs in the order of their numbers after it copies the
// files. Put a change to a copied file into the diff of its area, so that
// the next sync keeps it. The tests in decode_patch_test.go pin the cases
// of the diffs.
//
// The option.go, upstream.go, and yaml.go files and the errors package,
// which sync.sh does not write, stand in for the parts of go-yaml that the
// copy needs outside the copied files. The decode options are copies of
// go-yaml's, because go-yaml's options set the unexported fields of
// go-yaml's own Decoder. The Unmarshal and NodeToValue functions are
// copies of go-yaml's too. The comment, map, validator, and unmarshaler
// types are aliases of go-yaml's types. So a type that implements an
// unmarshaler interface of go-yaml decodes itself through the copy. The
// errors package builds go-yaml's error types, so [errors.As] to a
// [*github.com/goccy/go-yaml.TypeError] matches an error of the copy.
//
// # Decoding
//
// The diffs repair defects of go-yaml's decoder. They also add the
// features that niceyaml builds on, such as the error types of this
// package.
//
// The decoder reads a text as the parser copy reads it, and the patch
// tests of internal/yamlparse pin those readings. It reads aliases, tags,
// and `<<` merge keys as YAML does where go-yaml loops, panics, or
// misreads them. A struct reads the string keys of a mapping that also
// holds a key of another kind, where go-yaml reads none of the keys. The
// unmarshaler of a type reads an alias of an anchored null as it reads the
// null at the anchor.
//
// The option.go file also holds the options that go-yaml lacks, such as
// [CallbackUnmarshaler]. A function from that option decodes its value
// through the callback that an UnmarshalYAML method gets, and not from a
// text of the value.
//
// A decode of the copy does not call the functions that
// [github.com/goccy/go-yaml.RegisterCustomUnmarshaler] registers, because
// go-yaml keeps them in unexported package state. Give a decode the
// [CallbackUnmarshaler] or the [CustomUnmarshaler] option instead.
//
// # Unmarshaler Text
//
// The decoder hands some unmarshalers a text that it writes from the node
// of the value. That text reads as the value of the node, with the
// comments of the document. Go-yaml refuses or misreads many texts that
// YAML allows. So the text writes a node in another form where go-yaml
// does not read the form of the document, as in "k: \"\"" for "k: |+".
//
// The comments of the format package give the reason for each such form.
// The TestUnmarshalerBytes tests in decode_patch_test.go and the
// TestDocument_Decode_TextOf tests of the niceyaml package pin the forms.
package yamldecode
