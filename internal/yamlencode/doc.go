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
// The diffs make the encoder read the YAML of a marshaler through
// [ParseDocument], as a decode of niceyaml reads it. So the copy writes
// what a decode reads and refuses what a decode refuses. The encoder
// decodes the JSON of a MarshalJSON method with [JSONValue] and writes
// the value as it writes a Go value. Go-yaml's encoder converts the JSON
// to YAML and reads that YAML. The diffs also make the encoder look up
// the marshalers of the options by the type of each value, inside an
// interface too.
//
// The diffs make the encoder move the outermost block collection in the
// YAML of a marshaler to the column where it starts a collection of its
// own. Go-yaml's encoder keeps the column of the text, so an AST node in
// a field moves right with each decode and encode. A collection inside
// the outermost one keeps its distance to it, and a flow collection keeps
// the columns of the text.
//
// The diffs make the encoder indent a mapping under a tag or an anchor
// below its key, as it indents a bare one. Examples are the marshaler
// texts "!t\na: 1" and "&x\na: 1". Go-yaml's encoder does not indent a
// mapping under an anchor, or a mapping under a tag in a struct field. It
// writes the anchored text under the key k as "k: &x\na: 1", which reads
// back as two keys.
//
// # Refused Values
//
// The diffs make the encoder refuse a value of a type that the
// [RefuseValue] option names when the value is not behind a pointer. An
// omitempty or an omitzero option omits such a value only when it is the
// zero value. The refuse.go file, which sync.sh does not write, holds the
// option.
//
// The diffs make the encoder refuse a value that contains itself with an
// error that matches [ErrSelfReference]. Go-yaml's encoder overflows the
// stack on such a value, and the runtime then ends the process. The
// encoder records each pointer, map, and slice that it is inside, and it
// limits how deep the values of marshalers nest. An encoder that runs
// inside a marshaler of another one shares the record through
// [ShareOpenValues]. The searches for the merge key of a mapping stop at
// such a value too. The open.go file, which sync.sh does not write, holds
// the record.
//
// # Map Keys
//
// The diffs make the encoder write each map key so that the key reads
// back. It encodes the key of a map entry before the value, in the order
// of the text. It writes the entries of a Go map in one order on every
// encode, also when fmt prints one text for two keys. It sorts a map key
// or a map value that fmt prints without end by its type. An AST node
// that contains itself is such a key.
//
// # Inline Fields
//
// The diffs make the encoder accept a struct with an inline field that
// shares its name with the key of another field.
//
// The diffs make the encoder put the key of each entry of an inline field
// at the column of the mapping. In the YAML of a marshaler, each entry of
// a flow mapping starts at a column of its own. Go-yaml's encoder keeps
// that column and writes invalid YAML or another value.
//
// The diffs make the encoder skip each entry of an inline field whose key
// another field of the struct replaces. Go-yaml's encoder encodes the
// entry before it drops it, so a later pointer can encode as an alias of
// an anchor that the text does not hold. Go-yaml's encoder also writes
// such an entry when the name of the field needs quotes, as "@type" does.
//
// An entry that the encoder leaves out can hold an anchor of a
// marshaler's YAML. An alias of that anchor in another entry of the YAML
// then reads another anchor of the name, or none. So the diffs make the
// encode fail with an error that names the alias. The encode fails also
// when the other anchor holds an equal value. The encoder does not check
// an alias whose anchor lies outside the YAML of its marshaler. The
// alias.go file, which sync.sh does not write, holds the check.
//
// # Repeated Keys
//
// The diffs make the encoder write an entry that two inline fields share
// once. A decode refuses a second entry of one key, and it reads the
// first one into both fields. The encode fails when the two entries of
// the key differ. Two entries are equal when their Go values are deeply
// equal, or when their nodes hold the same YAML without an anchor or an
// alias. The layout of the YAML, such as its quotes and its flow style,
// does not count. So the encode can also fail for two values of different
// types that a decode reads as one value, such as the int 1 and the float
// 1.0.
//
// The entries that a merge of an alias reads do not make the encode fail,
// because a key of the mapping overrides a merged one. The entries of a
// pointer in full stand in for a merge, so they do not make the encode
// fail either. The mapping keeps the entry of the other field, or the
// first of two entries of pointers in full. The encode still fails when
// an inline field takes the merge key of a mapping that also holds the
// string key "<<", because a decode reads the two as one key.
//
// The encoder compares the keys of a mapping as the duplicate-key check
// of internal/yamlparse does. So a quoted key, a tagged key, and an
// anchored key can equal a plain one. That check does not follow an
// alias, and it reads the sequence [a] and the string "[a]" as two keys.
// A decode into a map gives the keys of such a pair one name and refuses
// the second, and the encoder still writes both. The entry.go file, which
// sync.sh does not write, holds the comparisons.
//
// # Anchors
//
// The diffs make the encoder flatten an inline field with a named anchor,
// such as `yaml:",inline,anchor=x"`, into the mapping of the struct. The
// anchor sits on that mapping. The encoder does not indent the mapping of
// a struct with an inline anchor when no key holds the struct. So a
// struct with an inline anchor x writes as "&x\nw: 1" at the root and as
// "- &x\n  w: 1" in a slice. Go-yaml's encoder indents the mapping of an
// unnamed inline anchor one level there.
//
// A pointer that an earlier anchor of the same name holds encodes in full
// from the mapping of the inline anchor on. A pointer that the last such
// anchor inside the mapping holds encodes as an alias after the mapping.
// A later field can anchor the pointer of another such anchor again.
//
// The diffs make the encoder refuse a value that needs two anchors, such
// as a marshaler's "&a 1" in a field with the anchor option. A struct
// whose inline fields name two different anchors is such a value too.
//
// A pointer encodes as an alias only when an anchor holds a pointer to a
// value of the same type. So a pointer to the first field of an anchored
// struct encodes in full. The encoder keeps each anchored value alive. So
// a pointer that a marshaler creates never encodes as an alias of a value
// that the garbage collector freed at the same address.
//
// # Pointers in Full
//
// The diffs make the encoder write a pointer that an anchor holds in full
// when an alias of the anchor reads another value. An alias does so in
// these places:
//
//   - Inside and after a later anchor of the same name.
//   - After an anchor whose value holds an anchor of the same name,
//     because an alias reads the last anchor of its name before it.
//   - After an unnamed inline anchor, `yaml:",inline,anchor"`, on a
//     mapping that holds other entries than those of the field.
//
// The pointer in full leaves out the anchors of its fields. A pointer in
// full in an inline field stands in for a merge. So it leaves out each
// key that another field of the struct has, also when the encoder omits
// that field.
//
// A field tagged `yaml:",inline,alias"` writes a pointer in full too when
// the last anchor of the name holds another value. A decode then does not
// set the field, because it reads the field only from a merge key. The
// encoder keeps the alias when that anchor holds a deeply equal value of
// the same type. It also keeps the alias when the anchor is the unnamed
// inline anchor of the pointer to a struct beside other entries, and no
// field replaced an entry of the pointer. The same rules hold for the
// pointer of an inline field inside the field, because a decode reads
// that pointer only from the merge key too.
//
// When the pointer wrote a merge key, or shares that of an earlier field,
// the encoder does not compare the merged entries. It writes the pointer
// in full beside each key that a field of the struct has, and beside any
// key when the struct holds an inline map or marshaler. It also does so
// beside any key when an inline interface field holds a struct whose
// inline alias field holds a value. A key of another inline field does
// not count when the pointer holds the same entry itself and not through
// the merge alone.
//
// A pointer in full can thus lose the value of an inline alias field. So
// the encoder still writes an alias of an unnamed inline anchor beside
// other entries when both of these conditions hold:
//
//   - The type of the struct that the field points to, or a type nested
//     in it, has an inline alias field.
//   - The mapping of the anchor holds every entry of the field and a
//     merge key.
//
// The encoder writes the pointer in full when that mapping also holds an
// anchor of the same name, because the alias then reads the inner anchor.
// The encoder does not check which field wrote the merge key, or whether
// a later anchor takes the name. The alias can therefore read another
// value where the pointer in full reads back equal. A decode then sets an
// inline alias field that was nil, or it reads the key of a sibling field
// in place of the same key of the merge.
//
// # Merge Keys
//
// The diffs make the encoder write at most one merge key into the mapping
// of a struct with inline fields, because a decode refuses a second one.
// The first inline field whose pointer encodes as an alias takes the
// merge key, and the encoder writes the pointer of a later inline field
// in full. Two pointers in full can hold the same key, and the mapping
// then keeps the first entry of the key. The encode fails when these
// rules still put a second merge key into the mapping, such as for two
// inline alias fields that merge aliases of different values. Two inline
// alias fields share the merge key when they hold one pointer, or
// pointers of one type to deeply equal values.
//
// An inline field without the alias option can hold the same pointer as
// an inline alias field. The struct of that pointer can have an inline
// alias field with an anchored pointer of its own. The text of the
// pointer in full then takes the merge key for the inner pointer, so the
// two fields share a merge of the outer pointer. The encode fails when
// that merge can change an inline alias field inside the struct at any
// depth. The encoder decides so by the names of the keys and not by their
// values, so the encode can also fail for a value that the merge reads
// back equal.
//
// A pointer in full can hold an inline alias field of its own. That field
// takes the merge key itself, or a later anchor took its name and the
// text loses the field. So an earlier inline field leaves the merge key
// to such a pointer. When the text in full loses the field, the pointer
// encodes as an alias in any case. The encode then fails when another
// field needs the merge key for another pointer.
//
// A field tagged `yaml:",inline"` leaves the merge key to an inline field
// tagged `yaml:",inline,alias"` and to an inline field with a marshaler.
// The inline fields of an inline struct count too. The encoder does not
// know ahead of the marshaler whether its YAML holds a merge key, so the
// field leaves the key in both cases. It also leaves the key to an alias
// field that is nil, and to one whose pointer does not have an anchor,
// because a decode of the merge sets that field. A nil alias field counts
// also inside an inline struct that the encoder omits.
//
// Beside such an alias field or a marshaler, a pointer still encodes as
// an alias when its struct has an inline alias field with an anchored
// pointer. But the encoder writes the pointer in full when that text
// keeps an inline alias field that a merge of the alias changes.
//
// A decode reads an inline alias field, and each inline field inside it,
// only from the merge key. So a field tagged `yaml:",inline"` inside an
// inline alias field does not leave the merge key to another field.
//
// A field tagged `yaml:",inline,alias=x"` follows the rules of a field
// tagged `yaml:",inline"`, because a decode reads both from plain keys.
// The encoder compares the name x with the anchor of the pointer also
// when the field leaves the merge key to another field.
//
// # Alias Fields in Pointers
//
// The pointer of a field tagged `yaml:",inline"` can point to a struct
// with an inline alias field that is zero, such as a nil pointer. A merge
// of an alias sets that field, because the field reads the merge key of
// the mapping that holds the merge. So the encoder writes the pointer in
// full, also when the anchor holds only the entries of the pointer. It
// still writes the alias when the text in full loses the value of an
// inline alias field, or when another inline alias field of the struct
// holds a value. The text in full loses such a value without an anchor. A
// value with an anchor puts a merge into that text, and the merge sets
// the zero field too.
//
// A merge of an alias of such a pointer can also change an inline alias
// field that holds a value. The field then reads the mapping of the
// pointer, and not the mapping that the merge key of the pointer names.
// The two readings can differ in these cases:
//
//   - The pointer writes a key that the field reads.
//   - The field has an inline alias field of its own.
//   - The type of the field has an unmarshaler. It can read a key that is
//     not the key of a field.
//
// So the encoder writes the pointer in full, and that text merges the
// alias of the field. The encoder compares the names of the keys and not
// their values, and it takes an inline map or a marshaler in the pointer
// to write every key.
//
// The field can hold an anchored pointer itself, or a struct that writes
// only a merge of one, such as a struct with one inline pointer. The
// encoder still writes the alias of the outer pointer when the field
// writes any other entry, because the text in full loses that entry. It
// also does so when a later anchor took the name of the alias of the
// field. The same holds when a struct without an anchor in the field has
// an inline alias field that holds a value.
//
// An inline alias field beside the outer pointer can hold a value without
// an anchor. A decode can read that value only from the merge of the
// outer pointer. So the encoder also keeps the alias when the field
// beside the pointer can read a key that the pointer writes.
//
// An inline alias field that holds a struct and not a pointer has entries
// also when the struct is zero. A pointer in full leaves out these
// entries, because a decode reads the field only from a merge. In the
// mapping, they can hide the entries of another inline field that has the
// same keys.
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
//  4. Run the tests of this package. The differential test encodes a set
//     of Go values, the values of the YAML test suite, and a set of
//     marshaler texts. It encodes each with the copy and with go-yaml. It
//     expects the same text and the same error from both on the Go values
//     and the values of the suite. On the marshaler texts, it checks each
//     difference against a decode of niceyaml. The exception is a text
//     that the copy refuses with [ErrDirective]. It also encodes the JSON
//     of the values of the suite with the encoder package, which runs the
//     copy. A decode of niceyaml must read each text of that encode as the
//     value of its JSON.
package yamlencode
