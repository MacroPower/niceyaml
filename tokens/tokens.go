package tokens

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/internal/reposition"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// Tokenize returns the token stream for the given YAML source. It reads
// the tokens with niceyaml's copy of the go-yaml scanner. The tokens that
// the go-yaml parser reads have the types and values that the go-yaml
// lexer gives them. The exceptions are the constructs that the copy reads
// as YAML does, and the documents after an unclosed flow collection. Their
// Origins join to the source without its byte order marks. Each byte of
// the source that is not valid UTF-8 becomes U+FFFD in the Origins. Every
// token's Line, Column, and Offset count from 1 and name the rune of the
// joined Origins where its text starts. [ForParser] returns the stream to
// hand the go-yaml parser.
//
// # Origins
//
// Every token stream that the module works with comes through Tokenize.
// The copy of the scanner keeps the text that the go-yaml lexer drops from
// the Origins. It keeps the spaces and tabs that end a line or fill a
// blank line. It keeps the whitespace in front of a ":" or "?" indicator.
// It keeps the letter and hex digits of a "\x", "\u", or "\U" escape in a
// double-quoted scalar. It ends the last token with the text that ends the
// source, such as the final line ending. It reads each line ending once.
// The lexer repeats the line ending after a tag at the start of the next
// token. The copy also omits the tokens that the lexer repeats. One is the
// end of the invalid token that the lexer makes of text after a block
// scalar header. Another is the tab that cuts a quoted scalar.
//
// The whitespace between the text of two tokens opens the Origin of the
// later token, as the go-yaml lexer places it. Tags, the names of anchors
// and aliases, quoted scalars, and the "]" or "}" that ends a flow
// collection are an exception. Each of them takes the spaces and tabs
// after it through the last tab, unless those blanks run to a line break.
// So in "a: &x \t1" the Origin of the name holds "x \t", and the Origin of
// the value holds "1". When a space follows the last tab and a ":"
// indicator follows the blanks on the same line, the ":" takes all of them
// instead. So in "*x\t : 1" the Origin of the name holds "x", and the
// Origin of the ":" holds "\t :".
//
// Plain scalars are an exception too, and so are "<<" merge keys. Each of
// them takes all the spaces and tabs between its text and the next
// indicator or comment on its line. So in "<<\t : *a" the Origin of the
// "<<" holds "<<\t ", and the Origin of the ":" holds ":".
//
// Where the lexer drops the spaces and tabs that end a line, the earlier
// token ends with the line breaks in front of the later token. The later
// token keeps the indentation of its own line. One Origin holds both runes
// of a CRLF.
//
// # YAML Readings
//
// The copy reads some constructs as YAML reads them, but the go-yaml lexer
// reads them in another way. So a decode of the stream of Tokenize reads
// these constructs as YAML does, and not as
// [github.com/goccy/go-yaml.Unmarshal] reads them:
//
//   - A tag that ends the source is a token, but the lexer drops it. A
//     decode reads "b: !!str" as an empty string, as it reads the same
//     text with a final line break. A space, a tab, or a line break closes
//     a tag. So in a file of "a: !t:" the tag "!t:" ends the source.
//   - In a flow collection, a ",", a "]", or a "}" closes a tag. The lexer
//     reads a "]" into the tag, and it refuses a "}" there. So a decode
//     reads "[a: !t]" as [{a: null}] and "{a: !t}" as {a: null}, and
//     yaml.Unmarshal refuses both. A verbatim tag keeps a "," between its
//     "!<" and its first ">", but the lexer ends the tag there. So a
//     decode reads "[!<tag:yaml.org,2002:str> x]" as ["x"], and
//     yaml.Unmarshal refuses it.
//   - A verbatim tag that does not match the production "!<" ns-uri-char+
//     ">" of YAML is an invalid token. The lexer reads it as a local tag.
//     Such a tag lacks its ">", holds a rune that is not a URI character,
//     or holds text after its ">", as in "a: !<a>x b". So the decode of
//     "a: !<a b" fails, and yaml.Unmarshal reads it as {a: b}. A verbatim
//     tag that names neither a local tag nor a URI is an invalid token
//     too. A local tag starts with "!" and is not "!" alone, and a URI
//     starts with a scheme and a ":". So the decodes of "- !<!> a", "-
//     !<$:?> a", and "a: !<a> b" fail, and yaml.Unmarshal reads them as
//     ["a"], ["a"], and {a: b}.
//   - A tag shorthand that does not match the production
//     c-ns-shorthand-tag of YAML is an invalid token. The lexer reads it
//     as a local tag. Such a tag has a handle but does not have a suffix,
//     as in "!!". Or its suffix holds a rune that is not a URI character,
//     a "!", a ",", a "[", a "]", or a "%" without two hex digits after
//     it. So the decodes of "a: !café b", "a: !e!a!b b", and "a: !a,b b"
//     fail, and yaml.Unmarshal reads each of them as {a: b}.
//   - A tab after a tag closes the tag, as a space does. The lexer reads
//     the tab and the text after it up to the next space, line break, or
//     "," in a flow collection into the tag. So the lexer reads "a: !t\t&x
//     1" as the tag "!t\t&x" on 1, without the anchor x. It reads "a:
//     !!str\t|" as the tag "!!str\t|" on the plain scalar of the next
//     line, and not as a literal block scalar.
//   - A tab after the name of an anchor or an alias closes the name, as a
//     space does. The lexer reads the tab and the text after it into the
//     name, up to the next space, line break, or comment. In a flow
//     collection a flow indicator such as "," ends the name too. So the
//     lexer reads "a: &x\t1" as the anchor x1 on an empty value, and an
//     alias *x does not find the anchor x.
//   - A tab ends a word of a directive, as a space does. The lexer reads
//     the tab and the words after it into one word. So a decode reads
//     "%TAG\t!!\ttag:x:" as a %TAG directive and refuses "%YAML\t9.9" as
//     an unknown version. yaml.Unmarshal ignores both as unknown
//     directives, and it refuses "%TAG !e!\ttag:x:".
//   - An indicator inside a directive, such as a quote, a "@", a "|", a
//     "&", or a "[", is a rune of a word. YAML reads each word of a
//     directive as a run of ns-char, but the lexer reads the indicator as
//     in content. So yaml.Unmarshal refuses "%FOO a 'x", "%FOO a @x", "%FOO
//     |x", and "%FOO &" before a "---", and a decode ignores each of these
//     directives. In "%FOO |" the lexer opens a block scalar, which takes
//     the directive on the next line as its text. So a decode applies a
//     %TAG directive there, and yaml.Unmarshal ignores it.
//   - Spaces and tabs after a tag, or after the name of an anchor or an
//     alias, separate it from a key after them. The lexer refuses a key or
//     a ":" after a space and a tab there as a tab used as indentation. So
//     the lexer refuses "&x \ta: 1" and "*x \t: 1", and the copy reads
//     them as "&x a: 1" and "*x : 1". The lexer also refuses the ":" after
//     a tab after a quoted scalar, as in "'a'\t: 1", and the copy reads
//     {a: 1}. The lexer also refuses the ":" after a tab after the "]" or
//     "}" that ends a flow collection, as in "{[a]\t: 1}", and the copy
//     reads {[a]: 1}.
//   - Inside a flow collection, a tab before a key is separation, as a
//     space is. The lexer refuses a key or a ":" after that tab as a tab
//     used as indentation, also on a line below a comment. So the lexer
//     refuses "{\tb: 2}", and the copy reads it as {b: 2}. A tab before a
//     "-" there is separation too. So the copy reports the "-" of "[\t-
//     a]" as an invalid token, because a flow collection does not hold a
//     sequence entry. The lexer refuses the tab.
//   - A tab that indents a block mapping key or a block sequence "-" is
//     invalid on every line. The lexer accepts the tab on the line after a
//     "---" line, a blank line, a comment that ends with a CRLF, or a line
//     that ends with an anchor or a tag. It also accepts the tab after one
//     space inside a block collection. So the lexer reads "---\n\tb: 2" as
//     {b: 2} and "!t\n\ta: 1" as {a: 1}, and the copy refuses both. The
//     copy refuses the tab after any number of spaces, but the lexer
//     refuses it only after one space at most. So the lexer reads "  \tb:
//     1" as {b: 1} and "-  \tb: 1" as [{b: 1}]. The copy also refuses the
//     tab when a quoted scalar, a tag, an anchor, or an alias opens the
//     key, or when tags and anchors alone form the key. The lexer reads
//     "\t'b': 2" and "\t!t b: 2" as {b: 2}, and "\t!!null : a" as {null:
//     a}. The copy also refuses the tab before a "<<" key, and the lexer
//     reads "\t<<: {a: 1}" as a merge.
//   - A tab that indents the "?" of a block explicit key is invalid, also
//     after a "-", a "?", or a ":" on its line. The lexer accepts the tab,
//     so it reads "\t? a\n: 1" as {a: 1} and "- \t? a\n  : 1" as [{a: 1}].
//     The copy refuses both. Inside a flow collection a tab before a "?"
//     is separation, so the copy reads "{\t? a : 1}" as {a: 1}.
//   - A "---" or "..." marker at the start of a line ends a block scalar,
//     also on the first line of its text. The lexer ends the scalar at a
//     marker only on a later line of its text. So the lexer reads a "|"
//     header on a "---" line, with the lines "---" and "c" after it, as
//     one document with the text "---\nc". The copy reads the two
//     documents "" and "c".
//   - The copy reads the rune after a double-quoted scalar that holds a
//     tab between its quotes. The lexer skips one rune after the closing
//     quote for each tab that a rune other than a space or a tab follows
//     on its line. It does not skip a rune for a tab right before the
//     closing quote. When the lexer skips a line break, it places each
//     later token on the line of the scalar.
//   - In block context, a tag without a value on its line does not type
//     the first key of the next line, nor the first key of the mapping
//     below it. A tag that go-yaml does not reserve, such as "!t", types
//     the next token as a string on its own line, as in "a: !t 0x10". The
//     lexer types the key below the tag as a string too. So it reads the
//     key 0x10 below "a: !t" as "0x10" and not as 16. In a flow mapping, a
//     tag on the line above an implicit key types the key, as the lexer
//     does. So the copy reads the key of "{!t\n0x10: 1}" as "0x10".
//   - Inside a flow collection, a line folds into the plain scalar on the
//     line above. YAML folds it only when the spaces that open the line
//     pass the indent of the block node that holds the collection. The
//     lexer cuts the scalar at a line that starts at or left of the last
//     ":", "?", or "-" indicator. It reads a "-" there as a sequence
//     entry. It reads a "-" that starts a line right of that indicator as
//     the start of a folded block scalar. That scalar takes the rest of
//     the text. So the lexer reads `{a: b\n - c}` as the scalar b, a "-",
//     and the scalar c. The copy reads the one scalar `b - c`. A tab that
//     opens a folded line belongs to the indent of the line, and the copy
//     drops it from the scalar. The lexer reads the tab into the scalar,
//     so it reads "{a: b\n \tc}" as "b \tc", but the copy reads "b c".
//     YAML refuses the scalar as the key of a ":" on a folded line where
//     the scalar is the value of another key or an implicit key in a flow
//     sequence. There the copy cuts the scalar at the start of that line,
//     and it reads a "-" or "?" that opens the line as an indicator. It
//     reports such a "-" as an invalid token, because a flow collection
//     does not hold a sequence entry. So the go-yaml parser refuses "{a:
//     b\n c: d}" and "{a: b\n    c: d}". The lexer reads the second of
//     those as the one scalar "b c: d". A value or an item of a flow
//     sequence that spans lines keeps a ":" that a character other than a
//     blank or a flow indicator follows, as YAML keeps it. So the copy
//     reads "{a: !t b\n c :d}" as the one scalar "b c :d". The lexer cuts
//     the scalar at the line and reads the ":" as an indicator. Such a ":"
//     ends a key of a flow mapping that spans lines, as the lexer reads it
//     in a key on one line. So the copy and the lexer read "{a\n b:c}" as
//     the key "a b" and the value c.
//   - YAML reads a line of a flow collection only when the spaces that
//     open the line pass the indent of the block node that holds the
//     collection. The lexer does not check that indent inside a flow
//     collection, so the go-yaml parser reads "key: [a\n]" as the sequence
//     [a]. The copy reports the first character of such a line as an
//     invalid token, so the decode of "key: [a\n]" and of "flow: [a,\nb]"
//     fails. It reports a quoted scalar with such a line as one invalid
//     token, as for "key: ["a\nb"]". A "]" or "}" there still closes its
//     collection. A comment line can start at any column, and so can each
//     line of a flow collection that is the root node of its document. A
//     "---" or "..." marker ends the document, and the check skips it. So
//     a collection that is still open at the marker fails as one that is
//     never closed.
//   - Outside a flow collection, YAML requires the spaces that open each
//     line of a quoted scalar after the first to pass the indent of the
//     block node that holds the scalar. The lexer does not check that
//     indent, so the go-yaml parser reads "key: 'a\nb'" as the string "a
//     b". The copy reports such a scalar as one invalid token, so the
//     decode of "key: 'a\nb'" and of "key: \"a\n\"" fails. A blank line of
//     the scalar can start at any column. So can each line of a scalar
//     that is the root node of its document.
//   - Outside a flow collection, YAML indents a block scalar past the
//     block node that holds it. The lexer refuses a block scalar header at
//     the column of its key only in column 1, when a line left of the
//     block follows it. So the go-yaml parser reads
//     "a:\n  b:\n  |\n   foo\n" as {a: {b: "foo\n"}} and "a:\n|\n foo\n"
//     as {a: "foo\n"}. The copy checks a header when only spaces, tags,
//     and anchors stand before it on its line. It reports such a header at
//     or left of the column of the key, "?", or "-" that holds the scalar
//     as an invalid token that holds the header line. A header that opens
//     its document holds the root node, so the check skips it.
//   - Inside a flow mapping, a ":" that a blank or a flow indicator
//     follows ends the plain value of a key on one line, as YAML ends it.
//     The lexer keeps each ":" of that value in the scalar, so it reads
//     "{a: b c: d}" as the value "b c: d". YAML refuses the text, because
//     a "," must come before the next key. The copy reports the value and
//     the second ":" as an invalid token. So the decode of "{a: b c: d}"
//     and of "{a: b c: d, e: f}" fails. A tag or an anchor in front of the
//     value does not change where it ends. The lexer reads the ":" after a
//     tagged or anchored value as an indicator. So the parser reads "{a:
//     !t b c: d, e: f}" as a nested mapping. The copy reports that ":" as
//     an invalid token too. The value keeps a ":" that another character
//     follows, as in "{a: 12:30}". A value after a tag or an anchor keeps
//     such a ":" too, and so does an item of a flow sequence. The lexer
//     reads the ":" as an indicator in a tagged or anchored value and in
//     an item. So the lexer reads "{a: [b c:d]}" as the key "b c" and the
//     value d, and the copy reads the item "b c:d".
//   - A ":" right before a "," or a "]" ends the plain scalar of an
//     explicit key in a flow sequence, as it ends a key inside a flow
//     mapping. The lexer keeps that ":" in the scalar, so it reads "[?
//     a:]" as the key "a:". The copy reads the key a, and it reads the ":"
//     as an indicator. It does so even when a comment line stands above
//     the key, or above its tag or anchor, as in "[? # c\n a:]" and
//     "[? # c\n &x a:]". After a quoted key, an alias, or a comment after
//     the key, as in "[? 'a':]" and "[? a # c\n:]", the lexer reads that
//     ":" as a plain scalar, and the copy reads it as an indicator.
//   - A ":" right after the "[" or a "," of a flow sequence, and before a
//     "," or a "]", is the indicator of an empty key. The lexer reads that
//     ":" as a plain scalar, so it reads "[:]" as the string ":". The copy
//     reads a pair with an empty key and an empty value.
//   - The value of a plain scalar keeps a tab between two runes of its
//     text on one line, as it keeps a space. The lexer keeps such a tab in
//     the Origin alone and drops it from the value. So the lexer reads "a:
//     b\tc" as the value "bc" and "a: 1\t2" as the integer 12, and the
//     copy reads the strings "b\tc" and "1\t2". A tab that opens a line
//     belongs to the indent, so the value does not hold it.
//   - A "?" before a line break or the end of the text is the indicator of
//     an explicit key, as a "?" before a space is. A plain scalar starts
//     with "?" only when a character of the scalar follows it. The lexer
//     reads that "?" as a plain scalar, so it reads "[?\n]" and "?\n" as
//     the string "?" and "[?\n a]" as "? a". The copy reads an explicit
//     key without a node in the first two and the key a in the last.
//     Inside a flow collection, the copy reports a "?" right before a ",",
//     "]", or "}" as an invalid token. YAML reads such a "?" neither as a
//     key indicator nor as the start of a plain scalar. So the decode of
//     "[?]" and of "{x: ?}" fails, but the lexer reads the plain scalar
//     "?".
//   - A "-" right after a tag or an anchor on its line is an invalid
//     token, because YAML puts a line break between the properties of a
//     block sequence and its first "-". The go-yaml parser reads "a: !t -
//     1" as {a: [1]}, so the decode of "a: !t - 1" fails with the copy.
//   - Inside a flow collection, a "-" that starts a sequence entry is an
//     invalid token, because a flow collection does not hold a block
//     sequence. The go-yaml parser reads "[- 1]" as [[1]].
//   - Inside a flow collection, a plain scalar "-" right before a flow
//     indicator is an invalid token. A plain scalar starts with a "-" only
//     before a character of the scalar. The lexer reads "[-]" as the
//     string "-".
//   - Inside a flow collection, a plain scalar that holds a flow indicator
//     is an invalid token. YAML ends such a scalar at each flow indicator.
//     But the lexer ends it at a "]" only inside a flow sequence and at a
//     "}" only inside a flow mapping. So the lexer reads "[a}]" as the
//     string "a}".
//   - The first character of the name of an anchor or an alias belongs to
//     the name, even when it is an indicator such as a quote, a "!", or a
//     "|". YAML excludes only the spaces, the tabs, the line breaks, and
//     the flow indicators from a name. The lexer reads an indicator there
//     as the start of another construct. So it refuses "a: &'x 1", and it
//     reads "a: &!x 1" as the tag "!x" on the string "1". It reads
//     "a: &\"x y\" 1" as the anchor name x y on the value 1. The copy
//     reads the name up to the first space there, so the value is the
//     string "y\" 1".
//   - The "&" or "*" of a name that holds a flow indicator is an invalid
//     token. YAML does not allow a flow indicator in such a name, and the
//     lexer reads "a: &x, 1" as the anchor "x," on the value 1.
//   - A "&" or a "*" without a name is an invalid token, except in a
//     directive. YAML puts the name of an anchor or an alias right after
//     the indicator. So a space, a tab, a line break, a flow indicator, or
//     the end of the text there leaves the indicator without a name. The
//     go-yaml parser takes the next token as the name. So it reads
//     "a: & 1\nb: 2" as {a: null, b: 2}.
//   - Inside a flow collection, the header of a literal or a folded block
//     scalar is an invalid token, because YAML allows a block scalar only
//     in block context. The go-yaml parser reads "[x, >\n  a\n]" as ["x",
//     "a\n"].
//   - Inside a flow collection, the "%" of a directive is an invalid
//     token, because a flow collection does not hold a directive. The
//     go-yaml parser refuses the "%" of "[%x]" too. On an indented line,
//     the lexer reads the "%" as text, so it reads "a:\n  b: [%x]" as
//     {a: {b: ["%x"]}}.
//   - Outside a flow collection, a "%" that opens a plain scalar is an
//     invalid token. YAML does not let a plain scalar start with a "%",
//     and a directive starts in the first column of its line. On an
//     indented line, the lexer reads the "%" as text. So it reads
//     "a:\n  b: %x" as {a: {b: "%x"}}. On any other line it reads a
//     directive, so it reads "a: %x\n---\nb: 1" as {a: null} and {b: 1}.
//   - A folded block scalar folds the line break above a last line that
//     holds one rune and ends the text, as it folds the line break above
//     any other line. The lexer keeps that line break. So it reads "a:
//     >\n  x\n  y" as the value "x\ny", and the copy reads "x y".
//   - A block scalar keeps the spaces and tabs that end its last line. The
//     lexer drops the spaces under the strip indicator, and the spaces and
//     tabs at the end of the text without a line break. So it reads "a:
//     |-\n  x \n" as the value "x" and "a: |\n  x\t" as "x", and the copy
//     reads "x " and "x\t".
//   - A "..." at the start of a line is a document end marker only when a
//     blank, a line break, or the end of the text follows it. The same
//     rule holds for a "---" header. The lexer reads the marker whatever
//     follows it. So it reads "...x" as a marker and the string "x", and
//     "...x: 1" as a marker and the key x. The copy reads the plain scalar
//     "...x" in both.
//   - A tab inside the indent of the last line of a block scalar is
//     invalid even when it ends the text. The lexer drops that tab, so it
//     reads "a: |\n  x\n\t" as the value "x\n". The copy reads an invalid
//     token, as both read for "a: |\n  x\n\t\n".
//   - The content of a block scalar sits right of its parent. So until the
//     first content line sets the indent of the block, a tab at or left of
//     the column of the parent key or entry is inside the indent. The
//     lexer reads such a tab as content unless it sits in column 1. So it
//     reads "a:\n  b: |\n  \tfoo\n" as the value "\tfoo\n", and the copy
//     reads an invalid token. The copy also reads the invalid token for
//     such a line at the end of the text, as in "a:\n  b: |\n  \t\n". The
//     YAML grammar reads that line as a comment after the document.
//   - A leading blank line of a block scalar with more spaces than the
//     first content line is invalid even when that content line holds one
//     rune that ends the text. The lexer skips that check, so it reads
//     "a: |\n    \n  x" as the value "\nx". The copy reads an invalid
//     token, as both read for "a: |\n    \n  x\n".
//   - A block scalar with keep chomping and without any line reads as "",
//     because keep chomping keeps one line feed for each empty line. The
//     lexer reads that block as "\n", so it reads "a: |+\n" as the value
//     "\n". The copy reads "". At the end of the text it does not give the
//     block a content token, as for a block with clip chomping. A block
//     that holds one empty line reads as "\n" in both, as in "a: |+\n\n".
//   - A block scalar with keep chomping can hold empty lines alone, or no
//     line. A line left of such a scalar ends it. The lexer refuses that
//     line with "could not find multi-line content", as in "a: |+\n\nb:
//     1\n" and "a: |+\nb: 1\n". The copy reads the values "\n" and "" and
//     the key b. A block scalar header in column 1 under a key is invalid.
//     The lexer reads such a header when the blank line after it holds
//     spaces or ends with a CRLF. The copy refuses it there too, as in
//     "a:\n|+\n  \nb: 1\n".
//   - A tab in the blanks that open a blank or comment line separates as a
//     space does, so the line does not indent anything. Inside a block
//     collection, the lexer refuses such a tab at or left of the last key
//     or "-" entry as a tab used as indentation. So the lexer refuses "a:
//     1\n\t\nb: 2" and "a: 1\n\t# c\nb: 2", and the copy reads {a: 1, b:
//     2}. The token before the line takes the line into its Origin, as it
//     takes a line of spaces. The tab line is invalid inside a plain
//     scalar that the next line continues, as in "a: x\n\t\n  y".
//   - Outside a flow collection, a line that opens with "-" right of the
//     indent continues a plain scalar as any other line does. The lexer
//     reads the rest of the scalar as a folded block there. So it keeps
//     the spaces and tabs that end each line, and the line break above a
//     line that a tab or more spaces open. It also reads a comment or a ":
//     " on those lines as text. The lexer reads "a: b\n  -c  \n  dd" as
//     the value "b -c   dd" and "a: b\n  -c #x\n" as "b -c #x". The copy
//     reads "b -c dd", and the value "b -c" before a comment. The lexer
//     reads "a: b\n  -c: d" as the one value "b -c: d". The copy reads the
//     ":" as an indicator, and the go-yaml parser refuses that text. A tab
//     line after such a scalar reads as after any other plain scalar. So
//     the lexer refuses "a: b\n  -c\n\t\n" and reads "a: b\n  -c\n  \t\n"
//     as the value "b -c\n\t". The copy reads "b -c" for both.
//   - A tab before the ":" of a "<<" key makes it a merge key, as a space
//     does. The lexer reads "<<\t: *a" with the string key "<<", and the
//     copy reads a merge key.
//   - A tab after the ":" of a "<<" key makes it a merge key, as a space
//     does. The lexer reads "<<:\t*a" with the string key "<<", and the
//     copy reads a merge key.
//   - A "<<" key whose ":" ends the text or stands before a flow indicator
//     is a merge key. The lexer reads "{<<:{q: 1}}" with the string key
//     "<<", and the copy reads a merge key.
//   - A longer plain key that holds "<<" is a string key. The lexer reads
//     the "<<" of "x<<: *a" and of "<<:: 1" as a merge key, and the copy
//     reads the string keys "x<<" and "<<:".
//   - The name of an anchor or an alias keeps its "<<" and its ":". The
//     lexer cuts the name "a<<:" of "&a<<: b" into a merge key and the
//     string ":", and the copy reads it whole.
//   - An explicit "<<" key is a merge key, as "<<:" is. The lexer reads "?
//     <<\n: *a" with the string key "<<", and the copy reads a merge key.
//   - A comment after the header of a block scalar must follow a space or
//     a tab. The lexer reads a "#" right after the chomping or indentation
//     indicator of the header, as in "a: >-#c", as the start of a comment.
//     The copy keeps that "#" in the header, so the header is an invalid
//     token, and the decode of "a: >-#c\n  x\n" fails. A header that ends
//     the text keeps its last rune. The lexer drops that rune, so it reads
//     "a: |#" and "a: >-x" without a line break as an empty value. The
//     copy reports both headers as invalid tokens.
//   - A plain value or a block scalar below an implicit key with a tag or
//     an anchor ends at the column of the first of them. The lexer ends
//     the value at the column of the key's scalar. So it cuts "&k a:
//     b\n  c" into the values "b" and "c". It ends the block scalar of "&k
//     a: |\n  x" before its content. The copy reads them as {a: "b c"} and
//     {a: "x"}, and go-yaml refuses both.
//   - The text of a block scalar at the root of a document can start in
//     column 1. It takes every later line up to a document marker. The
//     lexer reads a line in column 1 below a header in column 1 as the end
//     of the block, so it refuses "|\nfoo\n", "&a\n|\nfoo\n", and
//     "|\n...\n". It also refuses a tab in column 1 of a root block, as in
//     "|\n\tx\n". The copy reads "foo\n", "foo\n", "", and "\tx\n", and it
//     reads "|\nfoo\nbar: 1\n" as "foo\nbar: 1\n". A header in column 1
//     below a key or an entry does not hold the root node. So the copy
//     refuses it at the column of its key, as in "a:\n|\nfoo\n". The copy
//     refuses "|+\n  \n# c\n", whose leading empty line holds more spaces
//     than the text, and the lexer reads it as "\n".
//   - An indentation indicator of a block scalar at the root counts from
//     column 1, wherever the header stands on its line. The lexer counts
//     from column 0 after "---" or a tag on the line of the header, so it
//     reads "!!str |2\n   x\n" as "  x\n". The copy reads " x\n", as both
//     read for "|2\n   x\n".
//   - The value after an alias key ends at the column of the "*" of the
//     key. The value after an empty key with a tag or an anchor ends at
//     the column of the first tag or anchor of the key on its line. The
//     lexer ends the value at the column of the last key or indicator
//     before the key, or at no column. So the lexer reads "*x : b\nc: d"
//     and "!!str : b\nc: d" with the value "b c". The copy reads the next
//     line as the key c. The lexer reads the block of "*x : |2\n   x\n" as
//     "  x\n" and that of "a:\n  !!str : |2\n     x\n" as "   x\n". The
//     copy reads " x\n" for both.
//   - An empty key can stand right after a "-" or a "?" on its line, as in
//     "- : b" and "? : b". The value of that key ends at the column of its
//     ":". The lexer ends the value at the column of the "-" or the "?".
//     So the lexer reads "- : b\n  c: d" and "? : b\n  c: d" with the
//     value "b c". The copy reads the next line as the key c. The lexer
//     reads the block of "- : |2\n    x\n" and of "? : |2\n    x\n" as
//     "  x\n", and the copy reads "x\n".
//   - The value after a flow collection key of a block mapping ends at the
//     column of the "[" or the "{" of the key. When a tag or an anchor
//     stands in front of the key on its line, the value ends at the column
//     of the first of them. The lexer ends the value at the column of the
//     last key inside the collection, or at no column. So the lexer reads
//     "[a]: b\nc: d" with the value "b c". The copy reads {[a]: b, c: d}.
//     The lexer reads the block of "{a: b}: |2\n   x\n" as "x\n" and that
//     of "[a]: |2\n   x\n" as "  x\n". The copy reads " x\n" for both.
//   - A "..." marker clears the indent state of the document before it, as
//     a "---" marker does. The lexer keeps that state after "...". So it
//     ends a root scalar of the next document at a line at or left of the
//     last ":", "?", or "-" indicator of the document before. The lexer
//     reads an empty string before "foo" in "a: 1\n...\n!!str |\nfoo\n".
//     It cuts the scalar of "a:\n  b: 1\n...\nfoo\n bar\n" into "foo" and
//     "bar". The copy reads "foo\n" and "foo bar".
//   - A block scalar with an indentation indicator reads an empty line, or
//     a line of spaces, that ends the text as YAML does. The lexer checks
//     that line against the indent that the indicator sets, so it reads
//     "a: |2\n  x\n\n" and "a: |+2\n\n" with an invalid token. The copy
//     reads "x\n" and "\n".
//   - The blank lines after a block scalar without text under clip or
//     strip chomping belong to the scalar, and chomping drops them. The
//     lexer reads them as text of the next token. So it reads "? |\n\n:
//     1\n" with a second key "\n", and it reads "? b" in "? |\n\n? b\n" as
//     a plain scalar. It reads a comment line after them, as in "a: |\n\n#
//     c\nb: 1\n", with a string "\n" in front, which go-yaml's parser
//     refuses. The copy reads the next line as it reads it without the
//     blank lines.
//   - A CRLF inside a quoted scalar is one line break, so it folds to a
//     space as a line feed does. The lexer reads the "\r" and the "\n" as
//     two line breaks, so it reads "a: \"b\r\n  c\"" as {a: "b\nc"}. The
//     copy reads {a: "b c"}.
//   - A line break inside a single-quoted scalar folds with the spaces and
//     tabs before it, as in a double-quoted scalar. The lexer keeps the
//     last tab before the line break, and the spaces and tabs before that
//     tab. So it reads "a: 'b\t\n  c'" as {a: "b\t c"}. The copy reads
//     {a: "b c"}.
//   - An escaped quote that opens a line of a single-quoted scalar ends the
//     indent of that line. The lexer reads the text after the quote as
//     indent too. So it drops the spaces and tabs there, and it reads a line
//     break there as an empty line. It reads the value "b ' c" as "b 'c"
//     when a line break stands before the quote. It reads "b '\nc" when
//     one stands on each side of it. The copy reads "b ' c" for both.
//   - A space that an escape writes in a double-quoted scalar is content, so
//     a line break after it does not fold it away. The lexer drops it with
//     the unescaped spaces there. So it reads "a: \"b\\x20\n  c\"" as
//     {a: "b c"}. The copy reads {a: "b  c"}.
//   - The spaces before an escaped line break of a double-quoted scalar are
//     content. So an empty line after that line break does not fold them
//     away. The lexer drops them. So it reads "a: \"b \\\n\n  c\"" as
//     {a: "b\nc"}. The copy reads {a: "b \nc"}.
//   - A "#" opens a comment only after a space, a tab, or a line break, or
//     at the start of the source. Outside a plain scalar, the copy reports
//     a "#" that another rune precedes as an invalid token that runs to
//     the end of its line. Such a rune can be a ",", "[", "{", "]", or
//     "}", a closing quote, or the ":" of a JSON-like key. The lexer reads
//     a comment there. So the decode of "[a,#c\n]" and of "key: \"v\"#c"
//     fails.
//   - A block scalar without an indentation indicator refuses a leading
//     blank line that holds more spaces than its first content line. The
//     lexer counts every rune of that line, tabs included. It refuses the
//     line only when it holds two or more runes more than the content. It
//     checks only the last leading blank line. So yaml.Unmarshal reads
//     "a: |\n   \n  foo\n" as {a: "\nfoo\n"}. The copy makes an invalid
//     token of the blank line and the first rune of the content.
//   - A block scalar without an indentation indicator takes its indent
//     from the spaces that open its first line with a rune other than a
//     space. A tab is such a rune. The lexer takes the indent from the
//     first rune after the tab that is not a space, or from the next line
//     when the tab ends its line. So it reads "a: |\n  \tfoo\n   bar\n"
//     with the value "\tfoo\nbar\n" and "a: |\n \t\n  foo\n" with
//     "\t\nfoo\n". The copy reads "\tfoo\n bar\n" and "\t\n foo\n". The
//     lexer cuts the block of "a: |\n  \tfoo\n  bar\nx: 1\n" above "bar",
//     and the copy keeps "bar" in the block. The copy refuses
//     "a: |\n   \n  \tfoo\n", whose leading blank line holds more spaces
//     than the tab line. The lexer counts a tab as a space, so it refuses
//     "a: |\n  \t\t\n  foo\n", and the copy reads the value "\t\t\nfoo\n".
//
// A tab used as indentation makes the lexer read an invalid token when one
// space at most comes before the tab. The copy makes the invalid token
// after any number of spaces. When a "-" or ":" indicator follows the tab,
// the invalid token holds it. The copy also makes the invalid token for a
// tab that indents the "?" of a block explicit key. That token holds the
// "?". The copy makes the invalid token on the line after a tag too. It
// does the same after a comment that ends with a CRLF, and after a block
// scalar header that an invalid token ends. The lexer accepts the tab in
// those places. The copy also makes the invalid token for a tab that
// indents the last line of a block scalar at the end of the text. The
// lexer drops that tab. A tab at or left of the parent of a block scalar
// before its first content line gets the invalid token too. The lexer
// reads that tab as content. Between the entries of a block collection, a
// tab that opens a blank or comment line does not indent the line. So the
// copy does not make an invalid token for it.
//
// # Byte Order Marks
//
// Tokenize drops a UTF-8 byte order mark where YAML allows one. YAML
// allows a mark at the start of a line before the content of a document,
// and in front of a "---" or "..." marker. The go-yaml lexer reads such a
// mark as text and puts it in the first key. Every position names a rune
// of the text without those marks.
//
// # Unclosed Flow Collections
//
// The go-yaml lexer counts the flow collections that it has open, and a
// "---" or "..." marker does not reset the counts. After an unclosed "{"
// or "[", the lexer reads every later document as the inside of a flow
// collection. Inside a flow collection, a "," splits a plain scalar. The
// copy closes every open flow collection at a marker. So each document
// after the marker reads as it does in a source that starts at the marker.
//
// # Positions
//
// Every token's Line, Column, and Offset name the rune of the joined
// Origins where its text starts. That rune is the rune of the source
// without its byte order marks. Lines, columns, and offsets count from 1,
// and offsets count runes. The Origin can open with whitespace and line
// endings before that rune. The text of a token is its Origin without the
// whitespace around it. For a token cut across lines, such as a block
// scalar, the position names the first line that holds text.
//
// A token whose Origin does not hold text, such as the empty content of a
// block scalar, sits where the next text starts. It thus shares the
// position of the token after it. When text does not follow it, the token
// sits at the end of the last line.
//
// An invalid token follows the same rule. The scanner can find the fault
// of an invalid token in its Origin after the first rune of its text. A
// tab that indents a later line of a block scalar is such a fault, and it
// sits in the whitespace that ends the Origin. The token still sits where
// its text starts, or where a token without text sits when its Origin
// holds whitespace alone. So the syntax error that the go-yaml parser
// builds from such a token names that place. The go-yaml lexer names the
// rune of the fault instead.
//
// The scanner can also find the fault in the rune right after the end of
// the Origin, as for a bad escape or a "---" line inside a quoted scalar.
// That token sits where its text starts too. So the error that the go-yaml
// parser builds from it over the stream of [ForParser] names that place.
// Only the parse of a [go.jacobcolvin.com/niceyaml.Source] names the rune
// of the fault, so "a: \"xyz \\q\"" fails there at 1:10, the "q".
//
// The lexer does not emit a token for a source of whitespace alone.
// Tokenize gives such a source one token that holds the whole text, so the
// stream still covers the file. The token sits at line 1, column 1.
// [IsPlaceholder] reports whether a token is that one.
//
// # Parser Input
//
// The first token that holds text opens with all the whitespace ahead of
// it, blank lines included. The go-yaml parser rejects a key whose Origin
// holds a blank line with a tab in front of its text. So hand the parser
// the stream that [ForParser] returns.
func Tokenize(src string) token.Tokens {
	src, _ = bom.Drop(src)

	return yamlscan.Tokenize(src)
}

// IsPlaceholder reports whether tk is the token that [Tokenize] makes for
// a source of whitespace alone. The lexer does not emit a token for such a
// source. The parser reads that token as a plain scalar that holds the
// text. The go-yaml Unmarshal does not read a value from the text, so a
// decoder that wants to agree with Unmarshal treats the token as empty.
// Tokenize makes the placeholder as the only token of its stream. So a
// token linked to a neighbor, such as the content of a block scalar, is
// never a placeholder.
func IsPlaceholder(tk *token.Token) bool {
	if tk == nil || tk.Type != token.StringType || tk.Origin != tk.Value || tk.Prev != nil || tk.Next != nil {
		return false
	}

	return strings.Trim(tk.Origin, " \t\r\n") == ""
}

// ForParser returns clones of tks for the go-yaml parser to read.
//
// The first token of a stream from [Tokenize] that holds text opens with
// all the whitespace ahead of that text, blank lines included. The lexer
// keeps only the line breaks of the blank lines and the indentation of the
// last line. The parser trims spaces and line breaks from the start of a
// key's Origin and rejects the key when a line break remains. A blank line
// that holds a tab in front of the first key therefore makes the parser
// reject valid YAML. In the clone of that token, each blank line in front
// of the text keeps only its line break. The clone also keeps the
// indentation of the line that the text starts on. Every other clone keeps
// the Origin of its token.
//
// Tokenize puts the content of a block scalar that holds whitespace alone
// where the next text starts. When that text is a comment, the parser
// reads the comment as sharing a line with the scalar and attaches it
// there. The clone of that content moves to where the token before it
// ends, on the line after the header, as the lexer places it. An empty
// content, such as that of a header without lines after it, keeps its
// position, as does every other clone. An invalid token that stands for
// such content keeps its position too, as for the tab line of
// `a: |\n\t\n---`. The parser refuses that token before it reads a
// comment. Its error then names the place of the token in tks, as the
// parse of a [go.jacobcolvin.com/niceyaml.Source] names it.
//
// The parser relinks Next and Prev when it moves comment tokens, and the
// clones take that change in place of tks. The clones link to each other
// and not to any token outside the result. ForParser drops nil tokens.
//
// The parser builds from the clones the tree that go-yaml builds from the
// text, not the tree of [go.jacobcolvin.com/niceyaml.Source.File]. That
// method reads the clones with a patched copy of the parser. The copy
// takes comments in some places where the parser rejects them, such as the
// comment line in "? A\n# c\n: b".
func ForParser(tks token.Tokens) token.Tokens {
	result := make(token.Tokens, 0, len(tks))

	shaped := false

	// The last clone that is not a comment. A clone of whitespace alone
	// that follows a block scalar header, with only comments between them,
	// is the content of that scalar.
	var lastBody *token.Token

	for _, clone := range clones(tks) {
		if !shaped && strings.Trim(clone.Origin, " \t\r\n") != "" {
			clone.Origin = bareLeadingLines(clone.Origin)
			shaped = true
		}

		if blockHeader(lastBody) && clone.Type != token.InvalidType && clone.Origin != "" &&
			strings.Trim(clone.Origin, " \t\r\n") == "" {
			placeAfter(clone, result[len(result)-1])
		}

		if clone.Type != token.CommentType {
			lastBody = clone
		}

		result.Add(clone)
	}

	// Clone copies Next and Prev, and Add rewires only the links between
	// clones, so sever the links that the ends keep to tokens outside tks.
	if len(result) > 0 {
		result[0].Prev = nil
		result[len(result)-1].Next = nil
	}

	return result
}

// clones returns a clone of each token of tks that is not nil, in order.
// Each clone is what [token.Token.Clone] makes: a copy of the token with a
// copy of its position. All the clones share one allocation, and all their
// positions share another, however many tokens tks holds.
func clones(tks token.Tokens) []*token.Token {
	n, positions := 0, 0

	for _, tk := range tks {
		if tk != nil {
			n++

			if tk.Position != nil {
				positions++
			}
		}
	}

	copies := make([]token.Token, n)
	posCopies := make([]token.Position, positions)
	out := make([]*token.Token, 0, n)

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		c := &copies[len(out)]
		*c = *tk

		if tk.Position != nil {
			posCopies[0] = *tk.Position
			c.Position = &posCopies[0]
			posCopies = posCopies[1:]
		}

		out = append(out, c)
	}

	return out
}

// blockHeader reports whether tk is the header of a literal or folded
// block scalar.
func blockHeader(tk *token.Token) bool {
	return tk != nil && (tk.Type == token.LiteralType || tk.Type == token.FoldedType)
}

// placeAfter moves tk to the rune that follows the text of prev. It counts
// from the rune that the position of prev names.
func placeAfter(tk, prev *token.Token) {
	if tk.Position == nil || prev.Position == nil {
		return
	}

	rest := strings.TrimLeft(prev.Origin, " \t\r\n")

	tk.Position.Line, tk.Position.Column = lineend.Advance(prev.Position.Line, prev.Position.Column, rest)
	tk.Position.Offset = prev.Position.Offset + utf8.RuneCountInString(rest)
}

// bareLeadingLines returns origin with each blank line in front of its
// text cut down to its line break. It keeps the indentation of the line
// that the text starts on. An Origin that does not hold text comes back as
// it is.
func bareLeadingLines(origin string) string {
	text := strings.TrimLeft(origin, " \t\r\n")
	if text == "" {
		return origin
	}

	lead := origin[:len(origin)-len(text)]
	cut := strings.LastIndexAny(lead, "\r\n") + 1

	breaks := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return r
		}

		return -1
	}, lead[:cut])

	return breaks + lead[cut:] + text
}

// TrimLineEnding returns s without its trailing line ending: "\n", "\r\n",
// or a bare "\r".
func TrimLineEnding(s string) string {
	return lineend.Trim(s)
}

// ResetPositions clones tks and shifts the positions of the clones. A
// stream cut from a longer one, such as the tokens of one document from
// [go.jacobcolvin.com/niceyaml.Node.Tokens], then counts its lines from 1
// as [Tokenize] does. Every token moves by the same number of lines and
// the same offset distance. Tokens on the first line also move by the same
// number of columns. A whole stream from [Tokenize] comes back as clones
// with the same positions.
//
// The clones keep the invariant of [Tokenize]. Line, Column, and Offset
// name the rune where the token's text starts, and the Origin can open
// with whitespace and line endings before it.
//
// The first token that has a non-nil position and holds something other
// than whitespace anchors the shift. A fresh tokenize places that token
// after all the whitespace and line breaks ahead of its text. Earlier
// tokens can hold some of that whitespace alone, such as the invalid token
// that the lexer emits for a tab that indents a key on the line after a
// tag. The anchor's own Origin can open with the rest, such as the line
// break that ends a preceding "..." line.
//
// A fresh stream counts its positions from line 1, column 1, offset 1. The
// anchor lands there only when its text opens the joined Origins. A token
// whose Origin is empty, such as the empty content of a block scalar,
// shares the position of the text after it. It therefore anchors the shift
// only when none of the tokens of the stream holds text. The tokens of a
// stream that carries whitespace alone move to line 1, column 1, offset 1.
// There [Tokenize] places the token that it makes of such text, ahead of
// the whitespace rather than inside it.
//
// A stream cut before the end of a longer one can end with tokens without
// text, such as the empty content of a block scalar that the next
// document's header closes. The last token of such a stream still links to
// a token after it. These tokens follow the last text of the clones, so
// they do not take the common shift. They move to the end of the last line
// of the joined Origins, before its final line ending, where [Tokenize]
// places them.
//
// The clones link to each other through Next and Prev and not to any token
// outside the result, so the stream stands alone. Tokens with nil
// positions come back as clones with nil positions, and ResetPositions
// drops nil tokens.
func ResetPositions(tks token.Tokens) token.Tokens {
	if len(tks) == 0 {
		return tks
	}

	return reposition.Reset(clones(tks))
}
