// Package yamlscan is a patched copy of the scanner of go-yaml.
//
// The copy holds go-yaml's scanner package and the Tokenize function of
// its lexer package at the commit that UPSTREAM_COMMIT names. It emits the
// [github.com/goccy/go-yaml/token.Token] values of the go-yaml module that
// go.mod requires, so the commit of the copy must match that version.
// LICENSE holds the license of go-yaml.
//
// # Patches
//
// The patches make the Origins of the tokens join to the source. They also
// make each position name the rune where the text of its token starts.
// Each patch to a copied file carries a comment that opens with
// "niceyaml:". The copy keeps the spaces and tabs that end a line, the
// whitespace in front of a ":" or "?", and the code of a "\x", "\u", or
// "\U" escape. It ends the last token with the text that ends the input.
// It gives a source without tokens, such as one of whitespace alone, one
// token that holds the whole text. It reads each line ending once, and a
// CRLF stays whole in one Origin. It does not repeat the end of a token as
// a token of its own. It closes the flow collections that a document
// leaves open at a "---" or "..." marker.
//
// Tokenize counts the positions from the joined Origins, in place of the
// counts of the scanner. It also moves the whitespace that go-yaml drops
// from an Origin to the token where niceyaml's tokens package expects it.
// The files position.go and settle.go hold those passes. A last pass in
// misread.go reports each token that the go-yaml parser misreads as an
// invalid token, as the patches below describe. Some invalid tokens hold
// their fault in the rune right after the end of their Origin, as a bad
// escape in a double-quoted scalar does. FaultPlace in fault.go gives the
// place of that rune, which the position of the token does not name. The
// scanner builds those tokens with the messages that fault.go defines.
//
// Some patches change what the go-yaml parser reads, so that it reads the
// text as YAML does:
//
//   - The copy emits a tag that ends the input, where go-yaml drops it.
//     The parser then reads "b: !!str" as an empty string, as it reads the
//     same text with a final line break.
//   - In a flow collection, a "]" or a "}" right after a tag closes the
//     tag, as a "," does. Go-yaml reads a "]" into the tag, and it refuses
//     a "}" as a tag character. So go-yaml refuses "[a: !t]" and "{a:
//     !t}", and the parser copy in internal/yamlparse reads each tag on a
//     null. A verbatim tag keeps a "]" before its ">", as in
//     "[!<tag:a]b>]".
//   - In a flow collection, a verbatim tag keeps a "," before its first
//     ">", as YAML allows. Go-yaml ends the tag at the ",", so it refuses
//     "[!<tag:yaml.org,2002:str> x]". The copy reads that text as ["x"].
//   - A verbatim tag that does not match the production "!<" ns-uri-char+
//     ">" of YAML is an invalid token with the message "found invalid
//     verbatim tag" and the quoted tag. Such a tag lacks its ">", holds a
//     rune that is not a URI character, or holds text after its ">", as in
//     "a: !<a>x b". Go-yaml reads such a tag as a local tag, so it reads
//     "a: !<a b" as {a: b}. The check does not move the end of the tag, so
//     a "]" or a "," before the first ">" stays in the tag, and "[!<a] b]"
//     holds the invalid tag "!<a]".
//   - A verbatim tag that names neither a local tag nor a URI is an
//     invalid token with the same message. A local tag starts with "!",
//     and a URI starts with a scheme and a ":". A verbatim tag is not
//     resolved, so "!<!>" is invalid too. Go-yaml reads "- !<!> a" and "-
//     !<$:?> a" as ["a"], and "a: !<a> b" as {a: b}. The copy keeps
//     "!<!a>" and "!<tag:x>", and it checks only the scheme of a URI.
//   - A tag shorthand that does not match the production
//     c-ns-shorthand-tag of YAML is an invalid token with the message
//     "found invalid tag" and the quoted tag. Such a tag can have a handle
//     without a suffix, as "!!" and "!e!" do. Other such tags have a
//     suffix that holds a rune that is not a URI character, a "!", a ",",
//     a "[", a "]", or a "%" without two hex digits after it. Go-yaml
//     reads such a tag as a local tag. So it reads "a: !café b", "a:
//     !e!a!b b", and "a: !a,b b" as {a: b}. The check does not move the
//     end of the tag, so in a flow collection a ",", a "]", or a "}" still
//     ends it, and "[!t]" keeps its tag.
//   - The copy keeps the rune after a double-quoted scalar that holds a
//     tab between its quotes. Go-yaml skips one rune for each such tab
//     that more text follows on its line.
//   - In block context, a tag without a value does not type the first key
//     of the next line, nor the first key of the mapping below the tag.
//     Go-yaml reads that key as a string, so it reads the key 0x10 below
//     "a: !t" as "0x10" and not as 16. A scalar that a line break parts
//     from its ":" is not such a key, so the tag types it, as go-yaml
//     does. So the copy reads the key of "? !t\n  1\n  : b" as the string
//     "1". In a flow mapping, a tag on the line above an implicit key
//     types the key, as go-yaml types the key of "{!t 0x10: 1}". So the
//     copy reads the key of "{!t\n0x10: 1}" as the string "0x10".
//   - A comment or an anchor between a tag and its scalar does not hide
//     the tag. A scalar under a tag outside the YAML core reads as a
//     string, as it does right after the tag. Go-yaml types the scalar
//     only when the tag is the token right before it. So it reads "a: !t #
//     m\n  1" and "a: !t &x 1" as the integer 1, but "a: !t 1" as the
//     string "1".
//   - A verbatim tag of the YAML core schema, such as
//     "!<tag:yaml.org,2002:int>", types its scalar as its shorthand, such
//     as "!!int", does. So the copy reads the 3 of "a:
//     !<tag:yaml.org,2002:int> 3" as an integer, where go-yaml reads a
//     verbatim tag as a local tag and the 3 as a string. The verbatim
//     merge tag before an explicit "<<" key keeps the key a merge key, as
//     "!!merge" does. CoreTag in coretag.go gives the shorthand of such a
//     tag, and the copies of go-yaml's parser and decoder read tags with
//     it too.
//   - A tag whose %TAG handle maps to the prefix "tag:yaml.org,2002:",
//     such as "!e!int" under "%TAG !e! tag:yaml.org,2002:", types its
//     scalar as the tag that it names, such as "!!int", does. The scanner
//     tracks the directives with TagHandles in coretag.go, and a directive
//     governs only the document right after it. Go-yaml reads such a tag
//     as a local tag, so it reads the 3 of "a: !e!int 3" as a string.
//   - A tab after a tag closes the tag, as a space does. Go-yaml reads the
//     tab and the text after it up to the next space, line break, or ","
//     in a flow collection into the tag. So it reads "!t\t&x 1" as the tag
//     "!t\t&x" on 1, without the anchor x.
//   - A tab after the name of an anchor or an alias closes the name, as a
//     space does. Go-yaml reads the tab and the text after it into the
//     name, up to the next space, line break, or comment. In a flow
//     collection a flow indicator such as "," ends the name too. So
//     go-yaml reads "&x\t1" as the anchor x1 on an empty value.
//   - A tab ends a word of a directive, as a space does. Go-yaml reads the
//     tab and the words after it into one word. So it ignores "%YAML\t9.9"
//     and "%TAG\t!!\ttag:x:" as unknown directives, and it refuses "%TAG
//     !e!\ttag:x:" as a %TAG directive of one parameter. Such a tab does
//     not indent its line, so the copy reads "%FOO a\t-" as it reads "%FOO
//     a -".
//   - A quote, a "@", or a "`" inside a directive is a rune of a word,
//     because YAML reads each word of a directive as a run of ns-char.
//     Go-yaml opens a quoted scalar at the quote and runs it past the line
//     break. It refuses the "@" or the "`" as a reserved character. So it
//     refuses "%FOO a 'x" and "%FOO a @x" followed by "---".
//   - A ",", a "]", or a "}" that ends the name of an anchor or an alias
//     in a flow collection closes the name, as a space does. Go-yaml ends
//     the name token there, but it reads a ":" as an indicator only after
//     the next space or line break. So it reads the ":" in "{? [*x]: 1}"
//     and in "{? {k: *x}: 1}" as a plain scalar, and the ":" in "{a: *x,b:
//     1}" into the key "b:". The copy reads each of those ":" as an
//     indicator, as it reads them after "[*x ]" or "*x, b".
//   - Some tokens take the spaces and tabs after them through the last
//     tab. These are the tokens of a tag, of the name of an anchor or an
//     alias, of a "<<" merge key, and of a quoted scalar. So is the token
//     of the "]" or "}" that ends a flow collection. Go-yaml opens the
//     next token with the tab after a space, or with the tab right after
//     the closing quote or bracket. It refuses a key or a ":" after that
//     tab as a tab used as indentation. So go-yaml refuses "&x \ta: 1",
//     "'a'\t: 1", and "{[a]\t: 1}". The copy reads the first as the anchor
//     x on the key a, the second as {a: 1}, and the third as {[a]: 1}.
//     When a space follows the last tab and a ":" indicator follows the
//     blanks on the same line, the ":" takes all of them. So the ":" of
//     "*x\t : 1" holds "\t :".
//   - Inside a flow collection, a tab before a key is separation, as a
//     space is. Go-yaml refuses a key or a ":" after that tab as a tab
//     used as indentation, also on a line below a comment. So go-yaml
//     refuses "{\tb: 2}", and the copy reads it as {b: 2}. A tab before a
//     "-" there is separation too. So the copy reports the "-" of "[\t-
//     a]" as an invalid token, because a flow collection does not hold a
//     sequence entry, and go-yaml refuses the tab.
//   - A tab that indents a block mapping key or a block sequence "-" is
//     invalid on every line. Go-yaml accepts the tab on the line after a
//     "---" line, a blank line, a comment that ends with a CRLF, or a line
//     that ends with an anchor or a tag. It also accepts the tab after one
//     space inside a block collection. So go-yaml reads "---\n\tb: 2" as
//     {b: 2} and "!t\n\ta: 1" as {a: 1}, and the copy refuses both. The
//     copy refuses the tab after any number of spaces, but go-yaml refuses
//     it only after one space at most. So go-yaml reads "  \tb: 1" as {b:
//     1} and "-  \tb: 1" as [{b: 1}]. The copy also refuses the tab when a
//     quoted scalar, a tag, an anchor, an alias, or a flow collection
//     opens the key, or when tags and anchors alone form the key. Go-yaml
//     reads "\t'b': 2" and "\t!t b: 2" as {b: 2}, and "\t!!null : a" as
//     {null: a}. Its scanner also takes the tab before "[a]" in "\t[a]:
//     1", but its parser refuses a flow collection as the key of a block
//     mapping.
//   - A tab that indents the "?" of a block explicit key is invalid, also
//     after a "-", a "?", or a ":" on its line. Go-yaml accepts the tab,
//     so it reads "\t? a\n: 1" as {a: 1} and "- \t? a\n  : 1" as [{a: 1}].
//     The copy refuses both. Inside a flow collection a tab before a "?"
//     is separation, so the copy reads "{\t? a : 1}" as {a: 1}.
//   - A "---" or "..." marker at the start of a line ends a block scalar,
//     also on the first line of its text. Go-yaml ends the scalar at a
//     marker only on a later line of its text. So go-yaml reads a "|"
//     header on a "---" line, with the lines "---" and "c" after it, as
//     one document with the text "---\nc". The copy reads the two
//     documents "" and "c".
//   - A "..." at the start of a line is a document end marker only when a
//     space, a tab, a line break, or the end of the input follows it. The
//     same rule holds for a "---" header. Go-yaml reads the marker
//     whatever follows it. So its parser refuses "...x", reads "...x: 1"
//     as {x: 1}, and reads "...#c" as an empty document. The copy reads
//     "...x" and "...#c" as plain scalars, and "...x: 1" as {"...x": 1}.
//   - Inside a flow collection, a line folds into the plain scalar on the
//     line above. YAML folds it only when the spaces that open the line
//     pass the indent of the block node that holds the collection. Go-yaml
//     cuts the scalar at a line that starts at or left of the last ":",
//     "?", or "-" indicator. It reads a "-" there as a sequence entry. It
//     reads a "-" that starts a line right of that indicator as a folded
//     block scalar, which takes the rest of the text. So go-yaml refuses
//     `{a: b\n - c}` and `{a: b\n    - c}`, and the copy reads both as
//     `{a: "b - c"}`. YAML drops the indent of each folded line, tabs
//     included, and so does the copy. Go-yaml reads a tab that opens the
//     line into the scalar. Where YAML refuses the scalar as the key of a
//     ":" on a folded line, the copy cuts the scalar at the start of that
//     line. It reads a "-" or "?" that opens the line as an indicator. It
//     reports such a "-" as an invalid token, because a flow collection
//     does not hold a sequence entry. So the parser refuses "{a: b\n c:
//     d}" and "{a: b\n    c: d}" as YAML does. Go-yaml reads the second of
//     those as {a: "b c: d"}. A ":" that a character other than a blank or
//     a flow indicator follows stays in a value or in an item of a flow
//     sequence that spans lines, as YAML keeps it. So the copy reads "{a:
//     !t b\n c :d}" as {a: "b c :d"}, where go-yaml refuses the ":" after
//     its cut. The copy reads a value the same way below a comment line
//     after the ":" of its key. So it reads "{a: # c\n b\n c:d}" as {a: "b
//     c:d"}, and it refuses "{a: # c\n b\n c: d}". The copy keeps such a
//     ":" in a value and in an item of a flow sequence on one line too.
//     Such a ":" also starts a plain scalar at the start of a key of a
//     flow mapping. It does so after a "?" and after the properties of a
//     key too. So the copy reads "{:b}" and "{? :b}" as {":b": null},
//     where go-yaml's lexer reads that ":" as an indicator. Inside a flow
//     mapping, go-yaml reads that ":" on one line as an indicator in some
//     places. It does so after a tag or an anchor on a value, below a
//     comment line after the ":" of the key, and in an item of a flow
//     sequence. So go-yaml refuses "{a: !t b c:d}" and "{a: # c\n b c:d}",
//     and the copy reads both as {a: "b c:d"}. Go-yaml reads "{a: [b
//     c:d]}" as {a: [{"b c": d}]}, and the copy reads it as {a: ["b
//     c:d"]}. A ":" before such a character ends a key of a flow mapping
//     that spans lines, as go-yaml reads it in a key on one line. So the
//     copy reads "{a\n b:c}" as {"a b": c}, as go-yaml reads "{a b:c}".
//   - YAML reads a line of a flow collection only when the spaces that
//     open the line pass the indent of the block node that holds the
//     collection. Go-yaml does not check that indent inside a flow
//     collection, so its parser reads "key: [a\n]" as {key: [a]}. The copy
//     reports the first character of such a line as an invalid token, so
//     the decode of "key: [a\n]" and of "flow: [a,\nb]" fails. It reports
//     a quoted scalar with such a line as one invalid token, as for "key:
//     ["a\nb"]". A "]" or "}" there still closes its collection. A comment
//     line can start at any column, and so can each line of a flow
//     collection that is the root node of its document. The check skips a
//     "---" or "..." marker, which ends the document, so a collection that
//     is still open at the marker fails as one that is never closed.
//   - Outside a flow collection, YAML checks the indent of each line of a
//     quoted scalar after the first. It reads such a line only when the
//     spaces that open it pass the indent of the block node that holds the
//     scalar. That indent is the column of the "-" or "?" in front of the
//     scalar, or of the key in front of its ":". A key without content
//     starts at its tag or anchor, so the copy reads the scalar of
//     "x:\n  !t : 'a\n   b'" as "a b". That key sets the indent of a flow
//     collection after its ":" the same way, as in "x:\n  !t :
//     [a,\n   b]". Go-yaml does not check that indent, so its parser reads
//     "key: 'a\nb'" as {key: "a b"}. The copy reports such a scalar as one
//     invalid token, so the decode of "key: 'a\nb'" and of "key: \"a\n\""
//     fails. A blank line of the scalar can start at any column, and so
//     can each line of a scalar that is the root node of its document.
//   - Outside a flow collection, YAML indents a block scalar past the
//     block node that holds it. The copy refuses a block scalar header at
//     or left of the column of the key, "?", or "-" that holds the scalar.
//     It does so when only spaces, tags, and anchors stand before the
//     header on its line. Go-yaml refuses such a header only in column 1,
//     when a line left of the block follows it. So go-yaml reads
//     "a:\n  b:\n  |\n   foo\n" as {a: {b: "foo\n"}}, "a:\n|\n foo\n" as
//     {a: "foo\n"}, and "a:\n&x |\n\nb: 1\n" as {a: "", b: 1}. The copy
//     reports the header line as one invalid token and scans the lines
//     below it as ordinary tokens. A header that opens its document holds
//     the root node, so the check skips it.
//   - Inside a flow mapping, a ":" that a blank or a flow indicator
//     follows ends the plain value of a key on one line, as YAML ends it.
//     Go-yaml keeps each ":" of that value in the scalar, so it reads "{a:
//     b c: d}" as {a: "b c: d"}. YAML refuses the text, because a "," must
//     come before the next key. The copy reports the value and the second
//     ":" as an invalid token. So the decode of "{a: b c: d}" and of "{a:
//     b c: d, e: f}" fails. A tag or an anchor in front of the value does
//     not change where it ends. Go-yaml reads the ":" after a tagged or
//     anchored value as an indicator. So its parser reads "{a: !t b c: d,
//     e: f}" as {a: {"b c": d}, e: f}. The copy reports that ":" as an
//     invalid token too. A ":" that another character follows stays in the
//     value, as in "{a: 12:30}". The copy reports only a value that the
//     flow mapping holds itself. A flow sequence inside the flow mapping
//     keeps the reading of a flow sequence that stands alone. So "{x: [a:
//     c: d]}" fails in the parser, as "[a: c: d]" does.
//   - A ":" right before a "," or a "]" ends the plain scalar of a key in
//     a flow sequence, as it ends a key inside a flow mapping. The key can
//     be an explicit key or the implicit key of a single pair. Go-yaml
//     keeps that ":" in the scalar, so it reads "[? a:]" with the key "a:"
//     and "[a:]" as ["a:"]. The copy reads the key a, and the ":" as an
//     indicator. For an explicit key, it does so also below a comment line
//     above the key or above its tag or anchor, as in "[? # c\n a:]".
//     Go-yaml reads that ":" after a quoted key or an alias as a plain
//     scalar, as in "['a':]". The copy reads it as an indicator. Go-yaml
//     also reads that ":" after a flow collection that is an explicit key
//     as a plain scalar, as in "[? {a: b}:]", and the copy reads it as an
//     indicator. The copy also reads it as an indicator after a comment
//     after an explicit key, as in "[? a # c\n:]". The implicit key can be
//     empty, so a ":" right after the "[" or a "," of a flow sequence is
//     an indicator too, also below a comment line, as in "[:]" and "[a,
//     :]". Go-yaml reads that ":" as a plain scalar, so it reads "[:]" as
//     [":"]. The parser copy in internal/yamlparse reads it as [{null:
//     null}]. A tag or an anchor before that ":" keeps the ":" in a
//     scalar, as in "[!t :]".
//   - A ":" right after a quoted key in a flow sequence is an indicator
//     whatever character follows it, as YAML reads the ":" after a
//     JSON-like key. Go-yaml reads that ":" and the text after it as a
//     plain scalar, so it reads "[? 'a':b]" as [{a: ":b"}], and it refuses
//     "['a':b]". The copy reads both as [{a: b}]. The key can be an
//     explicit key or the implicit key of a single pair. An implicit key
//     and its ":" must stand on one line, so "['a'\n :b]" keeps the ":" in
//     a scalar. A flow collection that is an explicit key works the same
//     way, so the copy reads "[? {a: b}:c]" as [{{a: b}: c}], where
//     go-yaml refuses the text. A flow collection at the start of an entry
//     of a flow sequence is the implicit key of a single pair. It works
//     the same way, as in "[{a: b}:c]" and "[[a]:]". The collection, its
//     tags and anchors, and the ":" must stand on one line. So the copy
//     keeps the ":" of "[[a]\n:b]" and of "[[a] # c\n:b]" in a scalar.
//   - YAML takes a quoted implicit key of a flow sequence on one line
//     only. So a ":" on a line below such a key stays in a scalar whatever
//     character follows it. Go-yaml reads that ":" as an indicator only
//     before a blank, so it reads "['a'\n: b]" as [{a: b}]. The copy keeps
//     the ":" in a scalar, so the parser refuses the text. An alias
//     implicit key works the same way. So the copy keeps the ":" of "[&x
//     a,\n*x\n: b]" in a scalar, where go-yaml reads the text as [a, {a:
//     b}]. A comment after the key ends the line of the key. A quoted
//     implicit key that spans lines breaks the same rule. So the copy
//     keeps the ":" of "['a\n b': c]" in a scalar too, where go-yaml reads
//     the text as [{a b: c}]. The tags and anchors of a quoted implicit
//     key stand on the line of the key too. So the copy keeps the ":" of
//     "[&x\n'a': b]" in a scalar, where go-yaml reads the text as [{a:
//     b}]. The ":" of a quoted or alias explicit key can stand on a line
//     of its own, as in "[? 'a'\n: b]" and "[? *x\n: b]".
//   - The tags and anchors of a plain implicit key of a flow sequence
//     stand on the line of the key too. YAML ends the plain key at a ":"
//     before a blank, a "," or a "]", so it refuses the text. Go-yaml
//     reads "[&x\na: b]" as [{a: b}]. The copy reports the key and the ":"
//     as an invalid token, so the decode of "[&x\na: b]" and of "[!t\na:
//     b]" fails. A comment between a property and the key ends the line of
//     the property. Properties on a line below the "[" or a comment stand
//     on the line of the key, so "[\n&x a: b]" reads as [{a: b}]. A plain
//     explicit key can stand below its properties, as in "[? &x\na: b]".
//   - A ":" right before a "," or a "]" also ends the plain value of a
//     pair in a flow sequence. YAML then refuses the text, because the
//     value of a pair cannot hold an implicit key. Go-yaml keeps that ":"
//     in the value, so it reads "[a: b:]" as [{a: "b:"}]. The copy reports
//     the value and the ":" as an invalid token. Its message names the
//     value of a pair in a flow sequence, also when a flow mapping holds
//     the sequence. So the decode of "[a: b:]" and of "[? a: !t b:, c]"
//     fails. A ":" that another character follows stays in the value, as
//     in "[a: b:c]". The copy also reports such a ":" right after the ":"
//     of the pair, or after a tag, an anchor, or a comment line there, as
//     in "[a: :]". A plain value cannot start with that ":", and go-yaml
//     reads it as the value ":".
//   - A tab after the text of a plain scalar on its line stays in the
//     scalar, as a space does and as YAML keeps it. Go-yaml drops such a
//     tab from the value and keeps it in the Origin alone. So it reads "a:
//     b\tc" as {a: "bc"} and "a: 1\t2" as {a: 12}, and the copy reads them
//     as {a: "b\tc"} and {a: "1\t2"}. A tab that opens a line stays out of
//     the scalar, as YAML drops it with the indent.
//   - A "?" before a line break or the end of the input is the indicator
//     of an explicit key, as a "?" before a space is. A plain scalar
//     starts with "?" only when a character of the scalar follows it, and
//     a line break is not such a character. Go-yaml reads that "?" as a
//     plain scalar, so it reads "[?\n]" as ["?"], "[?\n a]" as ["? a"],
//     and "?\n" as "?". The copy reads them as [{null: null}], [{a:
//     null}], and {null: null}. A "?" that opens a later line of a plain
//     scalar stays in the scalar, as in "a: b\n  ?".
//   - Inside a flow collection, a "?" right before a ",", a "]", or a "}"
//     is an invalid token. A key indicator needs white space or a line
//     break after it, and a plain scalar cannot start with a "?" that a
//     flow indicator follows. Go-yaml reads that "?" as a plain scalar, so
//     yaml.Unmarshal reads "[?]" as ["?"] and "{x: ?}" as {x: "?"}. A "?"
//     after the text of a plain scalar stays in the scalar, as in "[a ?]".
//   - A "-" right after a tag or an anchor on its line is an invalid
//     token. YAML puts a line break between the properties of a block
//     sequence and its first "-". The go-yaml parser reads "a: !t - 1" as
//     {a: [1]}. So the copy refuses that "-" with the message "sequence
//     entries are not allowed after tag on the same line". The parser
//     refuses the "-" of "a: &x - 1", and the copy refuses it first with
//     the message of the parser.
//   - Inside a flow collection, a "-" that starts a sequence entry is an
//     invalid token. A flow collection does not hold a block sequence. The
//     go-yaml parser reads "[- 1]" as [[1]] and "{a: - 1}" as {a: [1]}.
//     The message is "sequence entries are not allowed in a flow
//     collection". A "-" right after a tag or an anchor on its line keeps
//     the message of the tag or the anchor, as in "[&x - 1]".
//   - Inside a flow collection, a plain scalar "-" right before a flow
//     indicator is an invalid token. A plain scalar starts with a "-" only
//     before a character of the scalar. Go-yaml reads "[-]" as ["-"] and
//     "{a: -}" as {a: "-"}. The message is "a plain scalar cannot start
//     with a "-" before a flow indicator". A "-" right before a ":" starts
//     a plain scalar, so the copy reads "{-: 1}" with the key "-".
//   - Inside a flow collection, a plain scalar that holds a flow indicator
//     is an invalid token. YAML ends such a scalar at each flow indicator.
//     Go-yaml ends it at a "]" only inside a flow sequence and at a "}"
//     only inside a flow mapping. So it reads "[a}]" as ["a}"] and "{a:
//     b]}" as {a: "b]"}. The message is "a plain scalar in a flow
//     collection cannot hold a flow indicator".
//   - The "&" or "*" of a name that holds a flow indicator is an invalid
//     token. YAML does not allow a flow indicator in such a name. Outside
//     a flow collection, go-yaml reads each flow indicator into the name.
//     Inside one, it reads a "]" or a "}" into the name, as it reads them
//     into a plain scalar. So it reads "[&x} 1, *x}]" as [1, 1] and "a:
//     &x, 1" as {a: 1}. The message is "the name of an anchor or an alias
//     cannot hold a flow indicator".
//   - Inside a flow collection, the header of a literal or a folded block
//     scalar is an invalid token. YAML allows a block scalar only in block
//     context. The go-yaml parser reads "[x, >\n  a\n]" as ["x", "a\n"].
//     The message is "a flow collection cannot hold a block scalar".
//   - A ":" that opens its line outside a flow collection sets the indent
//     of its value. So a block scalar or a plain value that continues on
//     the next line below the ":" of an explicit key reads as YAML reads
//     it. Go-yaml keeps the column of the last indicator or key inside the
//     explicit key. That is the column of the "-" of a block sequence key,
//     the quote of a quoted key, or the last key inside a flow collection
//     key. So go-yaml refuses "? \"k\"\n: |\n  v", and its lexer gives
//     "? - a\n: >\n  b" and "? {a: b}\n: |\n  x" an empty block scalar.
//     The copy reads the three texts as {k: "v\n"}, {[a]: "b\n"}, and {{a:
//     b}: "x\n"}. The same holds for a ":" without a key on its line,
//     which starts an empty key, as in ": b\nc: d", "a: 'q'\n: x\n  y",
//     and "? a\n: : b\n  c: d". Go-yaml keeps the column of the last key
//     or quoted value, or 0 at the start of the input. So its lexer folds
//     c into the value of the first text as "b c", and it ends the value
//     of the second text at the column of 'q'.
//   - A plain value or a block scalar below an implicit key with a tag or
//     an anchor ends at the column of the first of them. Go-yaml ends the
//     value at the column of the key's scalar. So go-yaml refuses "&k a:
//     b\n  c" and "&k a: |\n  x", and the copy reads them as {a: "b c"}
//     and {a: "x\n"}. Go-yaml also adds the indentation indicator of a
//     block scalar header to the column of the key's scalar. So it refuses
//     "&k a: |2\n  x", which the copy reads as {a: "x\n"}. Properties on a
//     line above the key do not count. A "<<" merge key reads the same
//     way. Go-yaml ends the value at the column of the "<<", so it refuses
//     "&x <<: |\n  x". The copy reads the block as "x\n", and the decoder
//     refuses that string as the value of a merge.
//   - The value after a flow collection key of a block mapping ends at the
//     line break, as in "[a]: b\nc: d". A next line right of the "[" or
//     the "{" of the key continues the value. A tag or an anchor in front
//     of the key on its line moves that column to the first of them, as
//     after a scalar key. Go-yaml keeps the column of the last key before
//     the collection, or no column at all. So its lexer folds the next
//     line into the value, as "b c", and the parser copy in
//     internal/yamlparse refuses the ":" after it. The copy reads the text
//     as {[a]: b, c: d}. The column counts for the indentation indicator
//     of a block scalar too. So go-yaml reads the block of "[a]:
//     |2\n   x\n" as "  x\n" and that of "{a: b}: |2\n   x\n" as "x\n",
//     and the copy reads " x\n" for both. A ":" on a line below the
//     collection takes the value of an explicit key, as in "? [a]\n: b",
//     and keeps the column of that ":".
//   - The value after an alias key ends at the column of the "*" on its
//     line, as in "*x : b\nc: d". The value after an empty key with a tag
//     or an anchor ends at the column of the key's first tag or anchor on
//     its line, as in "!!str : b\nc: d". Go-yaml keeps the column of the
//     last key or indicator before the key, or no column at all. So its
//     lexer folds the next line into the value of both texts, as "b c".
//     The copy reads the next line as the key c. The column counts for the
//     indentation indicator of a block scalar too. So go-yaml reads the
//     block of "a:\n  *x : |2\n     x\n" as "   x\n" and that of "*x :
//     |2\n   x\n" as "  x\n", and the copy reads " x\n" for both.
//   - An empty key can stand right after a "-" or a "?" on its line, as in
//     "- : b" and "? : b". YAML puts the compact mapping of the entry or
//     of the explicit key at the column of the ":". So the value of the
//     key ends there. Go-yaml keeps the column of the "-" or the "?". So
//     its lexer folds the next key of "- : b\n  c: d" and of "? : b\n  c:
//     d" into the value, as "b c". It reads the block of "- : |2\n    x\n"
//     and of "? : |2\n    x\n" as "  x\n". The copy reads the next line as
//     the key c and the block as "x\n". The parser copy in
//     internal/yamlparse reads the empty key after a "-" but refuses the
//     empty key after a "?" in block context.
//   - A folded block scalar folds the line break above a last line that
//     holds one rune and ends the input, as it folds the line break above
//     any other line. Go-yaml folds a line break at the first rune of the
//     line below it. But it skips that step for the rune that ends the
//     input. So it reads "a: >\n  x\n  y" as {a: "x\ny"} and "a:
//     >\n  x\n\n  y" as {a: "x\n\ny"}. The copy reads them as {a: "x y"}
//     and {a: "x\ny"}. A line break or a second rune at the end, as in "a:
//     >\n  x\n  yz", gives the same reading in both.
//   - A block scalar keeps the spaces and tabs that end its last line, as
//     YAML keeps them. Chomping removes only the final line break and the
//     empty lines at the end. Go-yaml drops the spaces under the strip
//     indicator, so it reads "a: |-\n  x \n" as {a: "x"}. It also drops
//     the spaces and tabs that end the input without a line break, so it
//     reads "a: |\n  x\t" as {a: "x"}. The copy reads them as {a: "x "}
//     and {a: "x\t"}.
//   - A tab inside the indent of the last line of a block scalar is
//     invalid also when it ends the input. Go-yaml refuses that tab only
//     before a line break. At the end of the input it drops the tab, so it
//     reads "a: |\n  x\n\t" as {a: "x\n"}. The copy refuses it with "found
//     a tab character where an indentation space is expected", as both
//     refuse "a: |\n  x\n\t\n".
//   - The content of a block scalar sits right of its parent node. So
//     until the first content line sets the indent of the block, a tab at
//     or left of the column of the parent key or entry is inside the
//     indent. Go-yaml refuses such a tab only in column 1. Elsewhere it
//     reads the tab as content. So it reads "a:\n  b: |\n  \tfoo\n" as {a:
//     {b: "\tfoo\n"}} and "a:\n  b: |\n  \t\n  c: 1\n" as {a: {b: "\t\n",
//     c: 1}}. The copy refuses both with "found a tab character where an
//     indentation space is expected". It refuses such a line at the end of
//     the input too, as in "a:\n  b: |\n  \t\n", because it meets the line
//     before it knows whether a node follows. The YAML grammar reads that
//     last line as a comment after the document.
//   - A leading blank line of a block scalar with more spaces than the
//     first content line is invalid also when that content line holds one
//     rune that ends the input. Go-yaml checks the leading blank lines at
//     the first content rune of the block. But it skips that check for the
//     rune that ends the input. So go-yaml reads "a: |\n    \n  x" as {a:
//     "\nx"}. The copy refuses it with "invalid number of indent is
//     specified after space only", as both refuse "a: |\n    \n  x\n".
//   - A block scalar with keep chomping that does not hold any line reads
//     as "", because keep chomping keeps one line feed for each empty
//     line. Go-yaml reads that block as "\n", so it reads "a: |+\n" as {a:
//     "\n"}, and the copy reads it as {a: ""}. Go-yaml also refuses a line
//     left of that block, as in "a: |+\nb: 1\n". A block that holds one
//     empty line reads as "\n" in both, as in "a: |+\n\n". A line of
//     indent spaces that ends the input without a line break is such an
//     empty line when the block does not hold another line. The YAML test
//     suite reads it so, and both read "- |+\n   " as ["\n"].
//   - A line left of a block scalar with keep chomping that holds empty
//     lines alone, or no line, ends the scalar, as it ends a scalar with
//     text. Go-yaml refuses that line with "could not find multi-line
//     content". It reads the content token that keep chomping emits as a
//     block scalar header in column 1, because the scan gives the token
//     that column. So go-yaml refuses "a: |+\n\nb: 1\n" and "a: |+\nb:
//     1\n", and the copy reads {a: "\n", b: 1} and {a: "", b: 1}. The copy
//     refuses a header at the column of its key when it scans the header,
//     so it still refuses "a:\n|+\n\nb: 1\n". It also refuses
//     "a:\n|+\n  \nb: 1\n" and "a:\r\n|+\r\n\r\nb: 1\r\n", which go-yaml
//     reads because their content token stands past column 1.
//   - A tab in the blanks that open a blank or comment line is a
//     separation space, so the line does not indent anything. Inside a
//     block collection, go-yaml refuses such a tab at or left of the last
//     key or "-" entry with "found character '\t' that cannot start any
//     token". So go-yaml refuses "a: 1\n\t\nb: 2" and "a: 1\n\t# c\nb: 2",
//     and the copy reads {a: 1, b: 2} for each. The tab line stays invalid
//     inside a plain scalar that the next line continues, as in "a:
//     x\n\t\n  y".
//   - Outside a flow collection, a line that opens with "-" right of the
//     indent continues a plain scalar as any other line does. Go-yaml
//     reads the rest of the scalar as a folded block there. So it keeps
//     the spaces and tabs that end each line, and the line break above a
//     line that a tab or more spaces open. It also reads a comment or a ":
//     " on those lines as text, and it refuses a later line that opens
//     with "-" left of the first. Go-yaml reads "a: b\n  -c  \n  dd" as
//     {a: "b -c   dd"} and "a: b\n  -c #x\n" as {a: "b -c #x"}. The copy
//     reads {a: "b -c dd"} and {a: "b -c"}. Go-yaml reads "a: b\n  -c: d"
//     as {a: "b -c: d"}, and the parser refuses the ":" that the copy
//     reads as an indicator. Go-yaml refuses "a: b\n    -c\n  -d", and the
//     copy reads {a: "b -c -d"}. A tab line after such a scalar reads as
//     after any other plain scalar. So go-yaml refuses "a: b\n  -c\n\t\n"
//     and reads "a: b\n  -c\n  \t\n" as {a: "b -c\n\t"}, and the copy
//     reads {a: "b -c"} for both.
//   - A tab before the ":" of a "<<" key makes it a merge key, as a space
//     does. Go-yaml reads "<<\t: *a" as the string key "<<".
//   - A tab after the ":" of a "<<" key makes it a merge key, as a space
//     does. Go-yaml reads "<<:\t*a" as the string key "<<".
//   - An explicit "<<" key is a merge key, as "<<:" is. Go-yaml reads "?
//     <<\n: *a" as the string key "<<". An anchor and a "!" or "!!merge"
//     tag can stand before the key on its line, in either order, as in "?
//     &x <<\n: *a" and "? !!merge &x <<\n: *a". The tag can also stand on
//     a line above the key, after the "?", as in "? !!merge\n  <<\n: *a"
//     and "{? !!merge\n <<\n : *a}". So can the anchor, alone or next to
//     such a tag, in either order, as in "? &x\n  <<\n: *a", "{? &x\n <<\n
//     : *a}", and "? &x !!merge\n  <<\n: *a".
//   - A tag other than the non-specific tag "!" and the merge tag before a
//     "<<" key makes the "<<" a plain scalar, as in "!!str <<: x" and "!t
//     <<: x". So a tag reads the same before an implicit and an explicit
//     "<<" key, and only the tags that yaml.v3 merges with keep a merge
//     key. Under a "%TAG !!" directive with another prefix, "!!merge"
//     names a tag of that prefix, so "<<" after it is a plain scalar too.
//     An anchor can stand between the tag and the key. In block context,
//     the tag must stand on the line of the "<<". A tag on a line above it
//     belongs to the mapping. Go-yaml reads a merge key. Its parser
//     refuses a core scalar tag such as "!!str" before that key with
//     "unexpected scalar value", and its decoder merges after any other
//     tag. The copy reads "!!str <<: x" as {"<<": x}, and "!t <<: {a: 1}"
//     as {"<<": {a: 1}} where go-yaml reads {a: 1}.
//   - A "#" right after the chomping or indentation indicator of a block
//     scalar header stays in the header, so the header is an invalid
//     token. Go-yaml reads that "#" as the start of a comment, so it reads
//     "a: >-#c\n  x\n" as {a: x}. A header that ends the input keeps its
//     last rune, so "a: |#" and "a: >-x" without a line break are invalid
//     headers. Go-yaml drops that rune and reads both as {a: ""}.
//   - A "#" that a rune other than a space, a tab, or a line break
//     precedes outside a plain scalar is an invalid token that runs to the
//     end of its line. Such a rune can be a ",", "[", "{", "]", or "}", a
//     closing quote, or the ":" of a JSON-like key. Go-yaml opens a
//     comment there. So it reads "[a,#c\n]" as [a] and "key: \"v\"#c" as
//     {key: v}, and the decode of both fails with the copy. A "#" inside a
//     plain scalar stays text, as in "[a#c]".
//   - The text of a block scalar at the root of a document can start in
//     column 1, because YAML gives the root node the parent indent -1. A
//     root block whose text starts in column 1 takes every later line up
//     to a document marker. Go-yaml reads a line in column 1 below a
//     header in column 1 as the end of the block. So it refuses
//     "|\nfoo\n", "&a\n|\nfoo\n", and the bare document after "..." in "a:
//     1\n...\n|\nfoo\n" with "could not find multi-line content", and the
//     copy reads "foo\n" for each. The copy reads "|\nfoo\nbar: 1\n" as
//     "foo\nbar: 1\n" and "|\n...\n" as "". Go-yaml also refuses a tab in
//     column 1 of a root block, as in "|\n\tx\n", and the copy reads
//     "\tx\n". A header in column 1 below a key or an entry does not hold
//     the root node, with or without a property line between. So the copy
//     refuses it at the column of its key, as in "a:\n|\nfoo\n". A header
//     in a flow collection does not hold the root node either. The copy
//     refuses "|+\n  \n# c\n" with "invalid number of indent is specified
//     after space only", because its leading empty line holds more spaces
//     than the text. Go-yaml reads it as "\n".
//   - An indentation indicator of a block scalar at the root counts from
//     column 1, wherever the header stands on its line. Go-yaml counts
//     from column 0 after "---" or a tag on the line of the header. So it
//     reads "!!str |2\n   x\n" as "  x\n" and "|2\n   x\n" as " x\n", and
//     the copy reads " x\n" for both.
//   - A "..." marker clears the indent state of the document before it, as
//     a "---" marker does. So the root content of a bare document after
//     "..." reads as it reads after "---". Go-yaml keeps that state after
//     "...". So it reads a later line of a root scalar at or left of the
//     last ":", "?", or "-" indicator of the document before as the end of
//     the scalar. It refuses "a: 1\n...\n!!str |\nfoo\n" and "a:\n  b:
//     1\n...\nfoo\n bar\n", and the copy reads "foo\n" and "foo bar" for
//     their second documents.
//   - A block scalar with an indentation indicator reads an empty line, or
//     a line of spaces, that ends the input as YAML does. Such a line does
//     not hold content, so it does not need the indent that the indicator
//     sets. Go-yaml checks the column of the rune that ends the input
//     against that indent. So it refuses "a: |2\n  x\n\n" and "a: |+2\n\n"
//     with "invalid number of indent is specified in the multi-line
//     header". The copy reads them as {a: "x\n"} and {a: "\n"}. A line
//     with content left of that indent stays invalid, as in "a: |2\n x".
//   - The blank lines after a block scalar without text under clip or
//     strip chomping belong to the scalar, and chomping drops them. So the
//     line after them reads as it reads without them. Go-yaml reads those
//     blank lines as text of the next token. It gives "? |\n\n: 1\n" a
//     second key "\n", and it reads the "?" of "? |\n\n? b\n" and the tag
//     of "b: |\n\n!!str s: 1\n" into a plain scalar. Its parser refuses
//     "a: |\n\n# c\nb: 1\n" with "non-map value is specified". The copy
//     reads the four texts as {"": 1}, {"": null, b: null}, {b: "", s: 1},
//     and {a: "", b: 1}. Keep chomping keeps the blank lines as text.
//   - A CRLF inside a quoted scalar is one line break, as YAML reads it.
//     So a CRLF folds to a space, as a line feed does. Go-yaml reads the
//     "\r" and the "\n" as two line breaks. So it reads "a: \"b\r\n  c\""
//     as {a: "b\nc"} and "a: 'b\r\n\r\n  c'" as {a: "b\n\n\nc"}. The copy
//     reads them as {a: "b c"} and {a: "b\nc"}.
//   - A block scalar without an indentation indicator refuses a leading
//     blank line that holds more spaces than its first content line, as
//     YAML refuses it. Go-yaml counts every rune before the line break,
//     tabs included, and refuses the line only when it holds two or more
//     runes more than the content. It checks only the last leading blank
//     line. So go-yaml reads "a: |\n   \n  foo\n" and "a:
//     |\n    \n\n  foo\n" as {a: "\nfoo\n"} and {a: "\n\nfoo\n"}, and the
//     copy refuses both.
//   - A block scalar without an indentation indicator takes its indent
//     from the spaces that open its first line with a rune other than a
//     space, as YAML does. A line that holds a tab is such a line. Go-yaml
//     takes the indent from the first rune after the tab that is not a
//     space, or from the next line when the tab ends its line. So it drops
//     the spaces after the tab, and one space too many from each later
//     line. Go-yaml reads "a: |\n  \tfoo\n   bar\n" as {a: "\tfoo\nbar\n"}
//     and "a: |\n \t\n  foo\n" as {a: "\t\nfoo\n"}, and the copy reads {a:
//     "\tfoo\n bar\n"} and {a: "\t\n foo\n"}. In the copy, a later line
//     with fewer spaces than the tab line ends the block. So the copy
//     reads "a: |\n  \tfoo\n  bar\nx: 1\n" as {a: "\tfoo\nbar\n", x: 1},
//     where go-yaml refuses "bar". The tab line runs the check of the
//     leading blank lines. So the copy refuses "a: |\n   \n  \tfoo\n",
//     which go-yaml reads as {a: "\n\tfoo\n"}. Go-yaml counts a tab as a
//     space in that check, so it refuses "a: |\n  \t\t\n  foo\n", and the
//     copy reads {a: "\t\t\nfoo\n"}.
//
// # Sync
//
// The sync.sh script merges a new commit of go-yaml into the copy. It
// rewrites only the package clause of each file and the reference of
// Tokenize to the Scanner. Each patch to the copy is a commit of niceyaml
// that changes the files that sync.sh writes. So the patch series sits on
// top of the unchanged copy. The history of go-yaml holds the unchanged
// copy of each commit, and sync.sh reads it from there. To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml whose history also
//     holds the commit that UPSTREAM_COMMIT names.
//  2. Require the new commit of go-yaml in go.mod. The copies of go-yaml's
//     decoder in internal/yamldecode, of its parser in internal/yamlparse,
//     and of its encoder in internal/yamlencode build on the same module,
//     so sync those copies too.
//  3. Run sync.sh with the path of the clone. Its merge takes the
//     unchanged copy of the old commit as the base. One side is the copy
//     in this package, and the other side is the unchanged copy of the new
//     commit. Resolve each conflict that sync.sh reports.
//  4. Run the tests of this package. The corpus test reads each input
//     under testdata/corpus. It checks that the Origins join to the input
//     and that each position names the rune where the text of its token
//     starts. It also checks that the tokens have the types and values
//     that go-yaml's lexer gives them, except on the inputs where a patch
//     changes them. That check skips each input where either stream holds
//     an invalid token and each input where the lexer does not give any
//     token.
package yamlscan
