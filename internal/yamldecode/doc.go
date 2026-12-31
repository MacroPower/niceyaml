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
// does not read the form of the document. The sections from Empty Values
// to Quoted Scalars name those forms.
//
// # Empty Values
//
// Go-yaml refuses a tagged key right after a nested empty value or item,
// as in "a:\n  b:\n!t k: 1". So the text writes "null" for each value and
// item without a tag that the document leaves empty, as in
// "a:\n  b: null\n!t k: 1". A string or a binary tag gives an empty value
// another text, as in "a: \"\"" for "a: !!str".
//
// # Keys
//
// Go-yaml reads a plain key right after the tag of its mapping, such as
// "!t", as a string of its source text. So the text writes a number, a
// boolean, or a null there under a "?", as in "!t\n? 010\n: x".
//
// Go-yaml finds a merge key in a plain key that is longer than "<<" and
// ends in "<<", also with spaces and colons after it, as in "b<<: x" and
// "<<:: x". So the text writes such a key in double quotes, as in
// "\"b<<\": x". Under a "?" in a block mapping, the key keeps its text,
// because go-yaml reads it there. The decoder reads a plain "<<" without a
// colon in a flow mapping as a string, and go-yaml refuses "{<<: null}".
// So the text quotes that key when more text follows it on its line, as in
// "{\"<<\": null}" for "{<<}".
//
// A plain "-" or "?" is a scalar only right before the colon of a pair, as
// in "-: 1". So the text writes such a key in double quotes in the place
// of an alias, as in "- \"-\"" for "- *x", and as the text of a map key.
//
// # Plain Scalars
//
// A plain scalar in a document can start with "---", "...", or a byte
// order mark, as in "v: --- a". At the start of a line of the text, "---"
// and "..." are document markers before a blank, and go-yaml ends the
// document at "..." also before a letter. The tokenizer of niceyaml drops
// a byte order mark at the start of a text. So the text writes a plain
// scalar that starts with a document marker, "...", or a byte order mark
// in double quotes. Examples are "\"--- a\"" for "v: --- a" and
// "\"---\": 1" for "---: 1".
//
// When a line below the first line of a plain scalar opens with "-",
// go-yaml reads the rest of the scalar as the text of a block scalar. The
// value then holds each comment, and some of the blanks and line breaks,
// after that "-". So the text writes such a scalar in double quotes, as in
// "cmd: \"foo --bar\" # c" for "cmd: foo\n  --bar # c".
//
// # Tabs
//
// Go-yaml refuses a tab at the start of a line of a block collection. So
// the text writes an empty line for a blank line that holds a tab. It
// writes a space for each tab that indents a comment, as in
// "a: 1\n\n # c\nb: 2" for "a: 1\n\t\n\t# c\nb: 2".
//
// Go-yaml also refuses a tab before a plain key of a flow mapping, or of a
// pair in a flow sequence. So the text writes a space for each tab before
// such a key, also under a "?", as in "{ a: 1}" for "{\ta: 1}".
//
// # Tags
//
// Go-yaml refuses or misreads a "!!" tag that it does not know on many
// scalar keys. So the text writes the tag of such a key in its verbatim
// form, as in "!<tag:yaml.org,2002:foo> a: x" for "!!foo a: x".
//
// Go-yaml refuses a text with two %TAG directives, and it reads the token
// after any tag as a string under a "%TAG !!" directive. So the text does
// not hold a directive. It writes each tag of a handle that the document
// declares in its verbatim form, as in "!<tag:x:y> 1" for "!e!y 1" when a
// directive gives "!e!" the prefix "tag:x:". Go-yaml ends a tag at a ","
// in a flow collection, so a verbatim tag there escapes the ",", as in
// "{!<tag:yaml.org%2C2002:foo> a: x}".
//
// Go-yaml resolves a plain scalar before it applies the tag, so it refuses
// a number, a boolean, or a null under "!!binary". So the text writes such
// a scalar in double quotes, as in "!!binary \"1234\"" for
// "!!binary 1234". Go-yaml also reads a written null under "!!str" as "",
// and a number there as the string of its value, such as "16" for
// "!!str 0x10". So the text writes "!!str \"null\"" and "!!str \"0x10\"".
//
// Go-yaml reads the string of a quoted scalar or a block scalar under
// "!!int" or "!!float" as a decimal number, and it drops the error of any
// other string. It reads "!!int \"0x10\"" as 0 and "!!int \"017\"" as 17.
// So the text writes a hexadecimal, octal, or binary number there without
// quotes, as in "!!int 0x10" for "!!int \"0x10\"". It does the same for an
// infinity, a NaN, and a number that holds "_".
//
// Go-yaml stops at the first space or tab in base64 text and drops the
// rest without an error. So the text writes a "!!binary" scalar whose
// value holds a space or a tab in double quotes and without its white
// space, as in "!!binary \"aGk=\"" for "!!binary >-\n  aG\n  k=".
//
// # Anchors
//
// Go-yaml reads an anchor only with a node on its line. So the text writes
// a null after the anchor of an explicit key without a node, as in
// "? &x null" for "? &x". It leaves out a tag such as "!t", because
// go-yaml reads "&x !t null" as the string "null". It keeps a "!!binary"
// tag, and a scalar tag such as "!!int" under a "%TAG !!" directive with a
// custom prefix, before a "\"\"", as in "? &x !!binary \"\"".
//
// Go-yaml does not read a null under an anchor as a plain null. It refuses
// one for an int, and it does not set a pointer to nil. So the text writes
// an alias inside a value without the name of its anchor, as in
// "{b: null}" for "{b: *x}" when x anchors the null of "!t &x". The text
// of a value that is itself that alias keeps the name, as in "&x null".
//
// # Block Scalars
//
// Go-yaml refuses a line break between a core scalar tag, such as "!!str",
// and the header of a block scalar. So the text writes the tag on the line
// of the header.
//
// A block scalar can end a document without a final line break. The text
// ends the last line of such a scalar, and the header takes strip chomping
// when the value does not hold the added line break. An entry or a colon
// can then take the line after the scalar, as after an alias or an
// explicit key without a colon. The added line break also avoids a defect.
// Go-yaml does not fold the line break before a last line of one character
// that ends the input, so it reads ">-\n  foo\n  b" as "foo\nb".
//
// Go-yaml compares block scalar keys by their headers, and it counts the
// indent of a value from the content of such a key. So the text writes a
// block scalar that is itself an explicit key in double quotes, as in
// "? \"a\\nb\"\n: 1" for "? |-\n  a\n  b\n: 1".
//
// Go-yaml also misreads or refuses these block scalars:
//
//   - Many block scalars whose value is empty or holds only spaces, tabs,
//     and line breaks.
//   - Block scalars with strip chomping that end in spaces. Go-yaml drops
//     those spaces.
//   - Block scalars that end the input without a line break. Go-yaml drops
//     the spaces and tabs at their end.
//   - Many block scalars without an indentation indicator whose first
//     content line starts with a tab.
//   - Block scalars with an indentation indicator in many places, such as
//     after a tag at the root of the text. Go-yaml counts the indicator
//     from the wrong column there.
//
// So the text writes a block scalar in double quotes when its header has
// an indentation indicator or when its first content line starts with a
// tab. It does the same when the scalar does not hold text and when its
// value ends in a space or a tab. Examples are these texts:
//
//   - "k: \"\"" for "k: |+".
//   - "k: \" x\"" for "k: |2-\n   x".
//   - "k: \"t \"" for "k: |-\n  t \n".
//   - "k: \"\\tt\"" for "k: |-\n  \tt".
//
// Go-yaml also refuses a block scalar whose header and content both start
// in the first column, as in "|\na\nb\n". So the text indents the content
// of such a scalar by one space, as in "|\n a\n b\n" for
// "  |\n  a\n  b\n".
//
// # Quoted Scalars
//
// Go-yaml reads a CRLF between quotes as two line breaks, so it reads
// "a\nb" where a document holds "a b". So the text writes "\n" for each
// line break in a quoted scalar, as in "'a\n  b'" for "'a\r\n  b'".
//
// Go-yaml reads the text after an escaped quote that opens a line of a
// single-quoted scalar as the indent of the line. It drops a space there,
// and it reads a line break there as an empty line. So the text writes
// such a scalar in double quotes, as in "\"a ' b\"" where go-yaml reads
// "a 'b" or "a '\nb".
//
// Go-yaml drops a space that an escape writes right before a line break of
// a double-quoted scalar. It also drops the spaces before an escaped line
// break that an empty line follows. So the text writes such a scalar on
// one line, as in "\"a  b\"" for "\"a\\x20\n b\"" and "\"a \\nb\"" for
// "\"a \\\n\n b\"".
package yamldecode
