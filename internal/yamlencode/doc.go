// Package yamlencode is a copy of the encoder of go-yaml, which every encode
// of niceyaml runs.
//
// The copy holds go-yaml's encode.go, struct.go, and stdlib_quote.go, and
// the encode options of its option.go, at the commit that UPSTREAM_COMMIT
// names. The sync.sh script copies them from a checkout of go-yaml at that
// commit. It rewrites the package clause, and it points the import of
// go-yaml's internal errors package at the stand-in for it in
// internal/yamldecode/errors. The script ports go-yaml's encoder tests too.
// The copy builds on the go-yaml module that go.mod requires for the ast,
// printer, and token packages. So the commit of the copy must match the
// version that go.mod requires. LICENSE holds the license of go-yaml.
//
// The sync.sh script applies each diff under patches, in the order of the
// names, after it copies the files. A change to a copied file goes into a
// diff of its own, so the next sync keeps it. With the diffs, the copy
// differs from go-yaml's encoder as follows:
//
//   - 01-parse-as-niceyaml: the encoder reads the YAML that a marshaler, a
//     MarshalYAML method, or a function of [CustomMarshaler] returns as a
//     decode of niceyaml reads a text, without its comments. The scanner
//     copy in internal/yamlscan tokenizes the text, as the Tokenize
//     function of the tokens package does, and internal/docparse parses
//     the tokens with the parser copy in internal/yamlparse. Go-yaml's
//     encoder reads the text with go-yaml's lexer and parser. So the copy
//     writes what a decode of niceyaml reads, and it refuses the texts
//     that a decode refuses. The docs of internal/yamlscan and of
//     internal/yamlparse list the readings that differ from go-yaml. For
//     example, the copy writes "[a: , b]" and "[!t\t1, 2]", which go-yaml
//     refuses. It refuses "{a: b c: d}" and "key: [a\n]", which go-yaml
//     writes as {a: "b c: d"} and {key: [a]}. The functions of parse.go
//     hold that reading. The parser skips the token group after the
//     anchored value of a scalar tag that go-yaml reserves, such as !!str.
//     It skips that group when the value is a collection or starts on a
//     line below the anchor.
//     A decode reads comments, so the parser skips a comment line right
//     after such a value in place of the line below it. After a parse
//     that leaves out a line, the copy reads the comments between such a
//     value and that line, so it reads "p: !!int &k\n  4\n# l\nq: 1" as
//     {p: 4, q: 1}. After a parse that fails, it reads the comments right
//     after the value of every anchor under such a tag that has a value.
//     So it reads "- !!int &k\n  4\n# c\n- 2" as [4, 2], where the skip
//     of the "-" makes the parse fail without the comment. The copy keeps
//     each comment that the parser skips in place of a line, as the head
//     comment of the next entry, and it drops every other comment. So it
//     writes "- !!int &k\n  4\n# c\n- 2" as "- !!int &k 4\n# c\n- 2",
//     with its comment line, and a decode of the output reads the same
//     value. It refuses "p: !!int &k\n  4\nq: 1", where the parser leaves
//     out the line of q, as a decode refuses it. The parser also nests
//     the lines after a tag or an anchor on an empty value in that value,
//     so it reads "a: !t\nb: 1" as {a: {b: 1}}, where YAML reads b beside
//     a.
//     The copy refuses such a text, as a decode refuses it. Go-yaml's
//     encoder writes the nested reading.
//   - 02-marshaler-inside-interface: the encoder looks up the functions
//     of [CustomMarshaler] for a value inside an interface by the type
//     of that value. An entry of a map[string]any and a field of type
//     any are such values. The encoder calls the function of the type
//     ahead of a method of the value, as it does in a slot of that
//     type. Go-yaml's encoder looks the functions up by the type of the
//     interface first, which never names a function. It then calls a
//     MarshalYAML or a MarshalText method of the value, or a
//     MarshalJSON method under [UseJSONMarshaler], or it writes a
//     [time.Duration] or a [time.Time] by its own rule. It reaches the
//     function of the type only for a value that none of those rules
//     covers. A nil pointer inside an interface writes as null when a
//     function names its type. Go-yaml's encoder calls the method of
//     the nil pointer, and a method with a value receiver panics there.
//   - 03-one-document: the encoder refuses a marshaler text with more
//     than one document that holds a node, with an error that matches
//     [ErrDocuments]. A value is one node, and a decode of niceyaml
//     refuses such a text as one value. Go-yaml's encoder writes the
//     first of those documents and drops the others. The encoder also
//     refuses a text with a directive, with an error that matches
//     [ErrDirective]. Go-yaml's parser reads a directive as a document
//     of its own. So for "%YAML 1.2\n---\na: 1", go-yaml's encoder writes
//     the directive alone, which a decode refuses, though a decode reads
//     the text as {a: 1}. The encoder also refuses a text in which no
//     document holds a node, such as a comment alone or "---", with an
//     error that matches [ErrNoNode]. Go-yaml's encoder returns a nil
//     node for such a text. Its printer writes that node as "<nil>" or as
//     a panic message, or it drops a sequence entry, and the encode of a
//     struct field panics on it. The function documentBody of parse.go
//     holds each of these checks.
//   - 04-map-key: the encode of a map fails with the error of the encode
//     of a key, as it fails with the error of a value. So an error of the
//     MarshalYAML method, the MarshalText method, or the function of
//     [CustomMarshaler] of a key fails the encode. A key of a type that
//     the encoder cannot write, such as complex128 or a channel, fails it
//     as a value of that type does. Go-yaml's encoder drops the error and
//     writes the key as [fmt.Sprint] formats it. The copy never writes the
//     [fmt.Sprint] text of a key. Go-yaml's encoder writes that text for
//     each key whose node is not a key node. In the copy, a key whose node
//     is not a key node after the wrap of a collection fails the encode.
//     The copy also writes each key whose node is a sequence or a mapping
//     as an explicit key, whether the collection is bare or under tags or
//     anchors, as in "{? !t [a]: c}" and "? [a]\n: c". A Go array, a
//     struct, a MapItem, and a marshaler that returns a collection give
//     such a node. Go-yaml's encoder writes a bare collection key as
//     [fmt.Sprint] formats the Go value. So it writes the array key
//     [1]string{"a"} as "\"[a]\": c". A decode reads neither text back
//     as the array. Go-yaml's encoder writes a collection key under tags
//     or anchors as an implicit key.
//     So a key whose marshaler returns "!t [a]" writes as "!t [a]: c",
//     which go-yaml's parser refuses. A decode of niceyaml reads a block
//     collection under a tag as a collection of its own, so "!t\n- a: c"
//     reads as a sequence that holds {a: c}. A decode of niceyaml reads
//     "{!t [a]: c}" and "{? !t [a]: c}" alike, and it reads "!t [a]: c"
//     and "? !t [a]\n: c" alike. Go-yaml's yaml.Unmarshal refuses each of
//     them. So the copy keeps the explicit form, which every reader that
//     takes a "?" key reads. The encoder package puts the ":" of such a key
//     of a block mapping on the line below it. Go-yaml's parser refuses a
//     block collection in an explicit key, as in "? - a", though YAML
//     allows one. So the copy sets flow style on the collection of such a
//     key. The copy puts the
//     "?" at the column of the mapping. The collection can sit at another
//     column, such as a sequence under the IndentSequence option. A "?"
//     at that column writes YAML that does not read back.
//     The copy writes the key of a [MapItem] and each key of a [MapSlice]
//     by the rule of the key of a Go map. So it writes
//     MapSlice{{Key: 1, Value: 2}} as "1: 2", and it writes a nil key as
//     null. A decode into a MapSlice returns such keys, such as the
//     integer and the bool keys of "1: a\ntrue: b". Go-yaml's encoder
//     asserts each MapItem key to a string, so it panics on a MapSlice or
//     a MapItem key of another type.
//   - 05-export-parse: the encoder reads the YAML of a marshaler through
//     [ParseDocument]. ParseDocument parses the text as
//     01-parse-as-niceyaml describes and takes its node as
//     03-one-document describes. Other packages call ParseDocument to
//     read a marshaler text as the encoder reads it. Its errors match a
//     sentinel for each refusal that the message alone does not name,
//     such as [ErrMisnested].
//   - 06-map-item-mapping: the encoder makes a bare [MapItem] as a block
//     mapping of one value. Go-yaml's encoder makes a lone mapping value.
//     Both nodes print the same text, and the parser reads that text as a
//     mapping. So the node of the copy matches the parse of its own text,
//     at any depth of the value. The text differs under an anchor, as for
//     a struct field tagged `yaml:"m,anchor=x"`. The copy writes
//     "m: &x\n  k: v", and go-yaml writes "m: &x   k: v", which the
//     parser refuses. Under flow style, the encoder package
//     writes a MapItem inside a collection as a flow mapping, such as
//     "{x: {b: 2}}". Go-yaml writes "{x:\n  b: 2}", which reads back as
//     {x: "b: 2"}.
//   - 07-nil-map-key: the encoder takes the value of each key of a Go map
//     from the map's iterator. Go-yaml's encoder looks each value up by
//     the interface value of its key, which panics in
//     [reflect.Value.MapIndex] on a nil interface key. The copy writes such
//     a key as null, as it writes a nil pointer key. The lookup also misses
//     a key that does not equal itself. So go-yaml's encoder writes the
//     value under a NaN float key as null, and the copy writes the value.
//   - 08-map-key-order: the encoder sorts the keys of a Go map by their
//     [fmt.Sprint] text, as go-yaml's encoder does. It orders two keys
//     with the same text by their type name, then by their Go-syntax
//     text, and then by the Go-syntax text of their values. So it writes
//     map[any]int{"1": 1, 1: 2} as "1: 2\n\"1\": 1\n" on every encode.
//     Go-yaml's encoder writes such keys in the random order of the map.
//   - 09-json-value: under [UseJSONMarshaler], the encoder decodes the JSON
//     of a MarshalJSON method with [JSONValue] and writes the value of the
//     JSON as it writes a Go value. Go-yaml's encoder converts the JSON to
//     YAML with its JSONToYAML and reads that YAML as the YAML of a
//     marshaler. Its decoder reads 1e3, 1e-07, and an integer outside the
//     range of 64 bits as strings. Its Marshal writes "\n" as a literal
//     block that reads as "", a "<<" key as a merge key, and "? x" as a
//     mapping. The value of the copy follows the [Flow] option and the flow
//     option of a struct field. The encoder looks up the functions of
//     [CustomMarshaler] for each value of the JSON by its Go type.
//
// The files that sync.sh does not write stand in for the parts of go-yaml
// that the copy needs outside those files. The Marshal, MarshalWithOptions,
// MarshalContext, and ValueToNode functions are copies of go-yaml's. The
// comment, path, map, and marshaler types are aliases of go-yaml's types.
// So a type that implements a marshaler interface of go-yaml encodes itself
// through the copy. A [MapSlice] that a decode returns encodes as a
// mapping.
//
// The copy also differs from go-yaml's encoder in the code that it calls:
//
//   - [JSONValue] decodes the JSON of a MarshalJSON method under
//     [UseJSONMarshaler] with [encoding/json]. It returns a [MapSlice] for
//     each object and an []any for each array. It refuses an integer
//     outside the range of int64 and uint64 and a number beyond the range
//     of float64. It also refuses an object that repeats a key and text
//     that is not exactly one JSON value.
//   - An encode of the copy does not call the functions that
//     [github.com/goccy/go-yaml.RegisterCustomMarshaler] registers, because
//     go-yaml keeps them in unexported package state. It writes such a type
//     as it writes a type without a marshaler. Give an encode the
//     [CustomMarshaler] option instead.
//
// The go-yaml printer writes some nodes in a form that does not read back.
// Such nodes come from a marshaler's text, and the copy makes one for the
// explicit key of a collection key. The copy keeps that printer, and the
// encoder package rewrites or refuses each such node. For example, the copy
// writes the key [a] with the value c as "? [a]: c". That text reads back as
// a key that holds the mapping {[a]: c}, so the encoder package writes the
// ":" on the line below the key.
//
// # Sync
//
// To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml.
//  2. Require the new commit of go-yaml in go.mod. The copies of go-yaml's
//     scanner, parser, and decoder build on the same module, so sync those
//     copies too.
//  3. Run sync.sh with the path of the clone, and fix each diff that does
//     not apply.
//  4. Run the tests of this package. The differential test encodes a set
//     of Go values, the values of the YAML test suite, and a set of
//     marshaler texts. It encodes each with the copy and with go-yaml. It
//     expects the same text and the same error from both on the Go values
//     and the values of the suite. On the marshaler texts, it checks each
//     difference against a decode of niceyaml, except where the copy
//     refuses a directive. It also encodes the JSON of the values of the
//     suite with the copy alone. A decode of niceyaml must read each text
//     of the copy as the value of its JSON.
package yamlencode
