// Package yamlparse is a copy of the parser of go-yaml, which every parse
// that reads a document as niceyaml reads it runs.
//
// The copy holds the files of go-yaml's parser package at the commit that
// UPSTREAM_COMMIT names. The sync.sh script copies them from a checkout of
// go-yaml at that commit. It rewrites the package clause, and it points the
// import of go-yaml's internal errors package at the stand-in for it in
// internal/yamldecode/errors. So a syntax error of the copy is a
// [*github.com/goccy/go-yaml.SyntaxError], as one of go-yaml's parser is.
// The script also ports go-yaml's parser tests and their test data. The copy
// builds on the go-yaml module that go.mod requires for the ast, lexer, and
// token packages. So the commit of the copy must match that version.
// LICENSE holds the license of go-yaml.
//
// Each diff under patches fixes a defect of go-yaml's parser, or of an
// earlier diff. After it copies the files and ports the tests, the sync.sh
// script applies each diff, in the order of their numbers. So a diff can
// change the ported tests too. A change to a copied file goes into a diff of
// its own, so the next sync keeps it. With the diffs, the copy
// differs from go-yaml as follows:
//
//   - An explicit key in a flow collection can hold a flow collection, with
//     or without an anchor and a tag, as in "{? &x {a: b}: c}" and
//     "[? !!map {a: b}]". Go-yaml refuses such a key, or it reads its tag
//     as the key and drops the collection. A ":" after the collection takes
//     the value of the key. A key without a ":", or with a ":" that a ","
//     or the end of the collection follows, takes a null. A key inside that
//     collection can repeat a key of the mapping that holds the pair. The
//     nodes inside it take paths through "?", such as "$.?.a". Two
//     collection keys repeat each other when their contents match,
//     whatever their quotes and comments, as two scalar keys do.
//   - A "," ends the single pair of a flow sequence at any column, as in
//     "[ a: 1\n  , b]". Go-yaml reads a "," at the column of the pair's key,
//     or of its "?", as one more key. So go-yaml refuses the text.
//   - The single pair of a flow sequence takes a null when a "," or a "]"
//     follows its ":", as in "[a: ]" and "[a: , b]". Go-yaml reads that ","
//     or "]" as the value of the pair, and it refuses the text. It gives
//     the pair a null only when the "]" stands left of the key, as in
//     "[a:\n]". An explicit key without a value in a flow sequence takes a
//     null the same way, with or without its ":", as in "[? a]" and
//     "[? a: ]". The null takes its position from the ":", or from the key
//     when the pair has no ":". For a key with a tag or an anchor, that
//     position comes from the key scalar, not from the tag or the anchor.
//   - In a flow collection, a tag right after a "?" at the end of its line
//     tags the scalar of the key on a later line, as in
//     "[? !t # c\n a: b]". Comment lines can stand between the tag and the
//     scalar, as in "[? !t\n # c\n a: b]". The parse with comments gives
//     them to the scalar as its head comment. Go-yaml groups a tag only
//     with a scalar on its own line. So it reads such a tag as the tag of a
//     null key, and it reads "[? !t\n a]" as [{null: a}]. A ":", a ",", or
//     a closing bracket after the tag keeps the go-yaml reading. A tag
//     after the "?" of a block mapping takes the node on a later line too,
//     as the bullet on properties above the node of a block explicit key
//     says.
//   - The "!!merge" or "!" tag of an explicit key takes a "<<" merge key on
//     a later line, as another tag takes a scalar there. The tag of an
//     implicit key of a flow mapping does too. So the copy reads
//     "{? !!merge\n << : {a: 1}}", "{? !!merge\n <<\n : {a: 1}}",
//     "{!!merge\n << : {a: 1}}", and "? !!merge\n  <<\n: {a: 1}" as a
//     merge of {a: 1}. The scanner copy in internal/yamlscan makes a merge
//     key of such a "<<". Go-yaml groups the merge tag only with a "<<" on
//     its own line. It reads the first text with the tag on a null key and
//     the merge key in the value, and it refuses the others. A scalar
//     other than "<<" on the later line gets the refusal "could not find
//     merge key", as on the line of the tag. An anchor after the tag
//     takes the "<<" on the later line too, so the copy reads
//     "{? !!merge &x\n << : {a: 1}}" and "? !!merge &x\n  <<\n: {a: 1}"
//     as "{? !!merge &x << : {a: 1}}" reads.
//   - The value of a pair in a flow sequence can start on a line below its
//     key, left of the column of the key, as in "[a:\nb]" and
//     "{x: [? a\n b: c]}". The column of an explicit key is the column of
//     its "?". Go-yaml gives such a key a null, and it refuses the value
//     as an entry without a ",". At or left of the column of the key,
//     go-yaml also refuses a tag, as in "[a:\n !t b]", and an anchor
//     without a value, as in "[a:\n&x]". It gives the key a null before a
//     flow mapping at that column, as in "[a:\n {b: c}]", and then it
//     refuses the mapping. Below a key without a value, the copy refuses a
//     key at any column as a second key of the pair. A block scalar header
//     keeps go-yaml's column rules. The scanner copy in internal/yamlscan
//     refuses the header in "[a:\n|\n b]", because a flow collection does
//     not hold a block scalar. A tag that ends the tokens keeps them too. So the
//     copy refuses the tag in "[a:\n !t]" from the tokens of go-yaml's
//     lexer, which reads the "]" into the tag.
//   - In a flow collection, a tag or an anchor of a value, of an entry of
//     a flow sequence, or of the node of an explicit key can hold an empty
//     node. It does when a "," or the end of the collection follows it, at
//     any column. So the copy reads "[&x]", "{a: !t , b: c}",
//     "[a: &x\n  , b]", and "[? &x ]". A secondary scalar tag such as
//     "!!str" holds the default value of its type, and a "!!seq" tag holds
//     an empty sequence, as in go-yaml. Every other tag or anchor holds a
//     null one column after the start of the tag or the anchor. A comment
//     line before the "," or the closing bracket keeps that reading in
//     each parse mode. In most of these positions, go-yaml reads that ","
//     or closing bracket as the node of the tag or the anchor. So it
//     refuses the text. It reads "{? !t }", "{? !!map }",
//     "{a: !!str , b: c}", and "[a: &x\n]" as the copy does. The scanner
//     of internal/yamlscan ends a tag at a "]" or a "}" in a flow
//     collection, so the copy reads "[!t]" and "{a: !t}" from its tokens.
//     Go-yaml's lexer reads that "]" into the tag and refuses that "}", so
//     both parses refuse those texts from the tokens of the lexer.
//   - A converting tag without content, that is "!!int", "!!float",
//     "!!bool", or "!!timestamp", holds a null in each place where the
//     copy gives a secondary scalar tag without content its default value.
//     That null, like such a default value, sits one column after the
//     start of the last property. So the null of "[!!int &x ]" sits one
//     column after the start of the anchor, as the null of
//     "? !!int &x\n: a" does. YAML gives such a tag empty content, which
//     the tag does not convert, so a decode refuses "[!!int , 1]",
//     "{a: !!bool }", and "!!int : a" as it refuses "- !!int\n- 1".
//     Go-yaml gives such a tag the default value of its type, such as 0 or
//     false, in a flow collection and before the ":" of a key. In the
//     other items of this list, the default value of a converting tag
//     means that null. The default value of "!!str" and "!!binary" is "",
//     and the default value of "!!null" is null.
//   - The node of an explicit key with only properties takes the same
//     reading as a value. In a flow mapping, go-yaml gives every tag of
//     such a key a null, as in a block mapping. So it reads "{? !!seq }"
//     with a null key, where the copy reads an empty sequence. It reads
//     "{? !!str }" with a null under the tag, where the copy reads an
//     empty string. Both decode that key as "".
//     In a flow sequence, go-yaml refuses the "]" of "[? !!seq ]", and
//     the copy reads an empty sequence there too.
//   - The copy reads an implicit key of a flow mapping with only anchors
//     and tags and no ":" as its explicit form, as in "{&x }",
//     "{!t , a}", and "{!t &x}". So it reads "{&x }" as {null: null}, as
//     it reads "{? &x }". The AST does not hold a MappingKey node for such
//     a key, and the key takes a null value. Go-yaml refuses each of these
//     keys except a lone secondary scalar tag before a ",". That tag holds
//     the default value of its type, so both parses read "{!!str ,}" as
//     {"": null}. Go-yaml reads "{!!int ,}" as {0: null}, where the copy
//     gives that key a null. The copy also reads "{!!str , a: b}" and
//     "{!!int }", which go-yaml refuses. When a ":" follows the anchor or
//     the tag, as in "{&x : a}" and "{!t : a}", the copy reads the key as
//     its explicit form too, and go-yaml refuses it. In a flow collection,
//     go-yaml's lexer ends a verbatim tag at a ",", as in
//     "[!<tag:yaml.org,2002:str> x]". The copy does not read the cut tag as
//     a tag without content, so the parse of the lexer's tokens refuses
//     that text, as it refuses "{!<tag:yaml.org,2002:str>}" and
//     "{!<tag:yaml.org,2002:str> : a}". The scanner of internal/yamlscan
//     keeps such a tag whole, so the parse of its tokens reads each of
//     these texts as it reads the same text with the tag that the verbatim
//     tag names, here "!!str", as in "[!!str x]", "{!!str}", and
//     "{!!str : a}".
//   - An explicit key in a flow collection takes a null as its node when a
//     ":", a ",", or the end of the collection follows its "?", as in
//     "[? ]", "{? }", and "{? : b}". The null sits one column after the
//     "?". Go-yaml groups the "?" with that token, and it refuses the text.
//   - The node of an explicit key without a ":" in a flow collection ends
//     at a ",", or at the end of the collection. So the copy refuses a node
//     after a collection tag or a quoted scalar in that node, as in
//     "{? !!seq b}", "[? !!map &x b]", and "{? \"a\" b}". The error says
//     "',' or '}' must be specified" in a flow mapping and "',' or ']'
//     must be specified" in a flow sequence, as for "[!!seq b]". It names
//     the scalar after an anchor. Go-yaml reads the node after the key as
//     the value of the key, so it reads "{? !!seq b}" as {null: b} and
//     "{? \"a\" b}" as {a: b}.
//   - An anchor right after a "?" at the end of its line anchors the node
//     of the key on a later line, as in "{? &x # c\n a: b}" and
//     "? &x\n  a\n: b". The node is a scalar, or a tag and the scalar on
//     its line, as in "{? &x\n !t a: b}". Go-yaml groups an anchor only
//     with a node on its own line, so it refuses such an anchor. In a flow
//     collection, a tag can also stand before or after the anchor, as in
//     "[? !t &x\n a]" and "[? &x !t\n a]". Go-yaml reads the first text
//     with a tag on a null key, and it refuses the second. The bullet on
//     properties above the node of a block explicit key says how a tag
//     and a collection node read in a block mapping. In a block
//     mapping, the node must stand right of the "?", or be a block sequence
//     at the column of the "?", as in "? &x\n- a\n: b". Before any other
//     token at or left of that column, the anchor stands on a null key, as
//     in "? &x\n: b". A scalar node must not be the key of a pair on its
//     line. In "? &x\n  a: b", the anchor belongs to the compact mapping
//     that the pair starts. Comment lines can stand between the anchor and
//     the node, as in "{? &x\n # c\n a: b}".
//     In a flow collection, they can also stand on each side of a tag on a
//     line of its own, as in "[? &x\n # c\n !t\n # d\n a]", and between a
//     tag at the end of the line of the "?" and an anchor on a later line,
//     as in "[? !t\n # c\n &x\n a]". The parse with comments gives them to
//     the node as its head comment. A second anchor or an alias on the line
//     below keeps the go-yaml result, also after a tag, as in
//     "[? &x\n !t &y a]" and "[? &x !t\n *y]". YAML does not let an alias
//     carry properties, and it gives a node one tag at most. So in a flow
//     collection, the copy refuses a tag and an anchor of an explicit key,
//     in either order, before an alias or a second tag, as in
//     "[? !t &x\n *y]", "[? !t\n &x\n !u *y]", "[? !t &x !u a]", and
//     "[? &x\n !t !u a]". Go-yaml reads the first and the third text with
//     the tag on a null key and the anchored node in the value of the pair.
//   - The key of the single pair of a flow sequence can be empty, as in
//     "[: b]" and "[a, : ]". A ":" right after the "[" or a "," of the
//     sequence, or after the comment lines below it, starts such a pair.
//     The key takes a null at the position of the ":". The value takes a
//     null one column after the ":" when a "," or the end of the sequence
//     follows the ":". Go-yaml refuses such a ":" as a key without its
//     node. Go-yaml's lexer reads a ":" before a "," or a "]" as a plain
//     scalar there, so both parses read "[:]" from its tokens as [":"].
//     The scanner of internal/yamlscan reads that ":" as an indicator, so
//     the copy reads "[:]" from its tokens as [{null: null}].
//   - [ParseBytes] reads a ":" that a "," or a "]" follows as the ":" of an
//     explicit key of a flow sequence, as YAML does, when the entry does
//     not hold a ":" before it. So it reads "[? a:]", "[? a :]", and
//     "[? a:, b]" with the key a and a null value. Go-yaml's lexer keeps
//     that ":" in the plain scalar of the key, so go-yaml refuses these
//     texts. After a quoted key, a flow collection key, or a line break,
//     the lexer reads that ":" as the plain scalar ":", as in "[? 'a':]"
//     and "[? a\n:]". Go-yaml reads the first text as [{a: ":"}] and
//     refuses the second. ParseBytes reads both with a null value. The
//     text before the ":" takes its type from its value, so the key of
//     "[? 1:]" is an integer. The name of an anchor or an alias keeps the
//     ":", as in "[? &x:]". The tokens of internal/yamlscan already hold
//     that ":" as a token of its own.
//   - [ParseBytes] reads a "?" before a line break or the end of the input
//     as the indicator of an explicit key, wherever the scanner of
//     internal/yamlscan reads it as one. A plain scalar starts with "?"
//     only when a character of the scalar follows it, and a line break is
//     not such a character. So ParseBytes reads "v:\n  ?\n    a: 1" as
//     {v: {{a: 1}: null}}, as it reads "v:\n  ? \n    a: 1". Go-yaml's
//     lexer reads that "?" as a plain scalar. So go-yaml refuses that text
//     with "unexpected key name", and it reads "v:\n  ?\n    ? a" as
//     {v: "? ? a"}. A "?" that opens a later line of a plain scalar stays
//     in the scalar, as in "a: b\n  ?". When go-yaml's lexer reads such a
//     "?" as text of a block scalar, ParseBytes keeps the reading of
//     go-yaml for each "?" of the input, as in "--- |\n---\n?\n  x".
//   - [ParseBytes] reads a plain "<<" after a merge tag as a merge key,
//     wherever the scanner of internal/yamlscan reads one. So it reads
//     "? !!merge <<\n: {a: 1}" and "? !!merge\n  <<\n: {a: 1}" as a merge
//     of {a: 1}, as the parse of the scanner tokens reads them. An anchor
//     and comment lines can stand between the tag and the "<<", as in
//     "? &x !!merge <<" and "? !!merge # c\n  <<". Go-yaml's lexer makes a
//     merge key of a "<<" only when a ":" follows it on its line. So
//     go-yaml refuses these texts with "could not find merge key". A "<<"
//     after the tag "!", or without a tag, keeps the reading of go-yaml,
//     as in "? ! <<\n: {a: 1}" and "? <<\n: {a: 1}". Go-yaml reads it as
//     the string key "<<", but the scanner reads a merge key. A tagged
//     "<<" string on the line of a merge key stays a string, as in
//     "{a: !!str <<, ? !!merge <<\n  : {b: 1}}". The decoder of
//     internal/yamldecode reads the text that it hands an unmarshaler
//     with ParseBytes, and that text writes such a string key as "? <<".
//     A tag on an earlier line of a block mapping can belong to the
//     mapping, as "!t" does in "!t\n<<\t: {a: 1}". The scanner reads a
//     merge key there, and so does ParseBytes, but go-yaml reads the
//     string key "<<". Without the tag, ParseBytes reads "<<\t: {a: 1}"
//     as the string key "<<", as go-yaml does.
//   - The tokens of [ParseBytes] count the CRLF that ends a comment as
//     one line break, and the Origin of the comment holds it. Go-yaml's
//     lexer ends the comment at the "\r". It then reads the "\n" as a
//     line break of its own, and it writes the "\n" into the Origin of the
//     next token. So go-yaml places each token after such a comment one
//     line too low. It places the key b of "a: # c\r\nb: 1" on the third
//     line, and the snippet of an error numbers each later line one too
//     high. ParseBytes places that b on the second line, as the scanner of
//     internal/yamlscan does. A comment that a "\r" alone ends keeps the
//     reading of go-yaml.
//   - The tokens of [ParseBytes] count each CRLF in a quoted scalar as one
//     line break. Go-yaml's lexer counts a line for the "\r" and one more
//     for the "\n" of such a CRLF. So go-yaml places each token after the
//     scalar one line too low for each CRLF in it. It places the key z of
//     "a: 'a\r\n  b'\r\nz: 1" on the fourth line, and the snippet of an
//     error numbers each later line too high. ParseBytes places z on the
//     third line, as the scanner of internal/yamlscan does. Both count a
//     CRLF that a "\\" escapes in a double-quoted scalar once. The lexer
//     places an error inside a quoted scalar at the fault, such as a
//     document marker or a tab that indents a line. So the line of the
//     error counts the CRLFs of the scalar before the fault. Go-yaml
//     names the third line for the marker of "a: 'x\r\n...\r\n'".
//     ParseBytes names the second line, as for the LF form of the input.
//   - The tokens of [ParseBytes] number the columns of the line after a
//     CRLF that a "\\" escapes in a double-quoted scalar from the start of
//     that line. Go-yaml's lexer counts the "\r" and the "\n" of such a
//     CRLF as columns of the next line. So go-yaml numbers the column of
//     each token on that line two too high, and the column of an error at
//     a fault there too. It names column 4 for the unknown escape of
//     "a: \"\\\r\n\\q\"", but the "q" stands at column 2. ParseBytes names
//     column 2, as for the LF form of the input. After a "\\" before a "\r"
//     alone, go-yaml numbers those columns one too high.
//   - [ParseBytes] refuses a tab that indents the line after a CRLF that a
//     "\\" escapes in a double-quoted scalar, as for the LF form of the
//     input. Go-yaml's lexer refuses a tab among the blanks that open a
//     line of such a scalar when the tab does not pass the column of the
//     node that holds the scalar. It numbers the column of the tab two too
//     high after such a CRLF, and one too high after a "\\" before a "\r"
//     alone. So go-yaml reads "a: \"x\\\r\n\ty\"", but it refuses
//     "a: \"x\\\n\ty\"" at [2:1]. ParseBytes refuses both at [2:1]. It
//     refuses the tab too when a later fault in the same scalar stops
//     go-yaml, such as an unknown escape or a missing closing quote.
//   - [ParseBytes] reads the text that go-yaml's lexer skips after a
//     double-quoted scalar with a tab. For each tab in the scalar that a
//     rune other than a blank follows later on its line, the lexer skips
//     one rune after the closing quote without reading it. A tab that a
//     quote follows right away does not count, and neither does a tab
//     that starts a line of the scalar. So go-yaml loses the "," of
//     "[\"a\tb\", c]", the ":" of "\"t\tb\": 1", and the line break of
//     "a: \"t\tb\"\nd: 2", and it refuses each of those inputs. It places
//     the key c of "a: \"t\tb\"\n\nc: 1" on the second line. It reads
//     "a: \"\t\tx\"y" as {a: "\t\tx"} without the "y". ParseBytes lexes
//     the input with a space after such a scalar for each rune that the
//     lexer skips there, past the blanks right after the closing quote,
//     and it takes those spaces out of the positions of the tokens. It
//     reads each of the inputs as the scanner of internal/yamlscan does,
//     and it refuses the "y". It lets the lexer skip a line break before
//     a blank line, and it counts that line break in the lines of the
//     later tokens. Such a space can change how the lexer reads the text
//     after it, and ParseBytes then lexes the input again. After a fixed
//     count of lexes, ParseBytes keeps the reading of go-yaml. So it
//     refuses four pairs of lines such as "k: [\"a\tb\"]\nj: x
//     {\"c\td\"}" with other keys. For each such tab on the line of the
//     closing quote, the lexer counts one column too many for a flow key
//     after the scalar on that line. It refuses a tab that indents a later
//     line of a double-quoted scalar at or left of the column of the key
//     before the scalar. So ParseBytes refuses the tab at column 13 of
//     "{\"a\tb\": 1, c: \"x\n            \ty\"}", which the scanner
//     reads.
//   - [ParseBytes] keeps each tab inside the text of a plain scalar in its
//     value, as YAML keeps it. Go-yaml's lexer puts such a tab in the
//     Origin of the scalar alone. So go-yaml reads "k: a\tb" as
//     {k: "ab"}, "k: a \tb" as {k: "a b"}, and "k: 1\t2" as {k: 12}.
//     ParseBytes reads them as {k: "a\tb"}, {k: "a \tb"}, and
//     {k: "1\t2"}, as the scanner of internal/yamlscan does. The fold of a
//     plain scalar of several lines keeps the tabs inside each line too.
//     A tab at the start or the end of a line of the scalar stays out of
//     it. Go-yaml's lexer also drops a tab from the words of a directive,
//     and ParseBytes keeps that reading.
//   - [ParseBytes] ends the name of an anchor at a tab, as YAML ends it at
//     a blank. Go-yaml's lexer ends the name at a space or a line break.
//     It reads a tab after the name, and the text after the tab, into the
//     name, and it drops the tab from the value of the name. So go-yaml
//     reads "&a\tb c" as the anchor "ab" on the scalar "c", and it refuses
//     "k: &a\t1" with "undefined anchor value". ParseBytes reads them as
//     the anchor "a" on the scalar "b c" and on the integer 1, as the
//     scanner of internal/yamlscan does.
//   - [ParseBytes] ends the name of an alias at a tab, as YAML ends it at
//     a blank. Go-yaml's lexer reads a tab after the name, and the text
//     after the tab, into the name, as it does for an anchor. So go-yaml
//     reads "k: *a\tb" as the alias "ab", and it refuses the alias key of
//     "*a\t: c". ParseBytes refuses "k: *a\tb" with "value is not allowed
//     in this context", and it reads "*a\t: c" as the key "*a", as the
//     scanner of internal/yamlscan does.
//   - [ParseBytes] reads a space and a tab between the name of an anchor
//     or an alias and the ":" of a key, because YAML allows blanks before
//     the ":". Go-yaml's lexer ends the name at the space. It then refuses
//     the tab with "tab character cannot use as a map key directly". It
//     refuses the tab before a plain key after the name as well. So
//     go-yaml refuses "&a \t: c", "&a \tb: c", and the alias key of
//     "*a \t: c". ParseBytes reads them as an empty key with the anchor
//     "a", the key "b" with the anchor "a", and the key "*a", as the
//     scanner of internal/yamlscan does.
//   - [ParseBytes] ends a tag at a tab, as YAML ends it at a blank.
//     Go-yaml's lexer ends a tag at a space or a line break alone. It
//     reads a tab after the tag, and the text after the tab, into the
//     tag. So go-yaml reads "v:\n  !!map\tk: c" as {v: "c"}, under the
//     tag "!!map\tk:". It reads the tag "!!str\t#" on the scalar "c" of
//     "k: !!str\t# c", and it refuses "[!!str\tc]". After a space, it
//     refuses a tab before a plain key, as in "!t \tk: c". ParseBytes
//     reads them as {v: {k: c}}, {k: ""}, ["c"], and {k: c}, as the
//     scanner of internal/yamlscan does.
//   - The parser refuses a "-" right after a tag on its line with the
//     message "sequence entries are not allowed after tag on the same
//     line", as the scanner of internal/yamlscan does. YAML puts a line
//     break between the properties of a block sequence and its first
//     "-". Go-yaml reads "k: !t - 1" as {k: [1]}.
//   - The tokens of [ParseBytes] count each tab inside the text of a
//     plain scalar in their positions. Go-yaml's lexer counts a column for
//     such a tab only when the tab stands at or before the column that it
//     keeps from the last mapping key, "-", or "?" before the tab. It
//     counts the column of the tab of "a:\n  b: c\nd\t: e", for example.
//     It skips the column of each other such tab, but it counts the tab in
//     the offset and in the indent of its line. So go-yaml gives the
//     scalar an offset one too high for each skipped tab on its first
//     line, and it adds those tabs to the IndentNum of the scalar. It gives
//     each later token on the last line of the scalar a column one too low
//     for each skipped tab of the scalar on that line. It adds those tabs
//     to the IndentNum of the token. The tabs after the text on a line
//     count too. For
//     "[a\tb, c\td]", go-yaml gives the scalar c\td the offset 8, the
//     column 6, and the IndentNum 2. ParseBytes gives it the offset 7, the
//     column 7, and the IndentNum 0, as the scanner of internal/yamlscan
//     does. So the position of an error after such a scalar names the
//     column of its token. A tab that opens a later line of the scalar
//     stays in the IndentNum, as in the scanner.
//   - The columns of the tokens of [ParseBytes] count each tab before a
//     token. Go-yaml's lexer moves through such a tab without counting a
//     column for it when the tab stands past the column that it keeps
//     from the last mapping key, "-", or "?". It still counts the tab in
//     the offset. So go-yaml gives the token after the tab, and each later
//     token on its line, a column one too low for each such tab. For
//     "k:\ta # c", go-yaml puts the scalar a at column 3 and the comment
//     at column 5. ParseBytes puts them at columns 4 and 6, as the scanner
//     of internal/yamlscan does. A tab that opens a line before a flow
//     collection counts too, as in "\t[a]". So the position of an error
//     after such a tab names the column of its token. A node after such a
//     tab nests by the counted column. So ParseBytes reads b in
//     "v:\n  ? x\n  :\t? a\n    ? b\n" as a key beside a, and it
//     refuses "v:\n  ? x\n  :\t? a\n   ? b\n", where b stands left of
//     a. ParseBytes moves a token to a column where the source holds its
//     text when one fits. Otherwise it moves the token as far as the last
//     token that it moved on the line, so the columns stay in order. The
//     invalid token of "\t-" holds only the tab, so it keeps the column
//     of go-yaml.
//   - [ParseBytes] places a plain scalar at its first rune when blanks
//     stand between the text of its first line and a line break. Go-yaml's
//     lexer counts each space among those blanks in the column and the
//     offset of the scalar. It counts a tab there in both only when it
//     counts the column of the tab. So go-yaml places the scalar a of
//     "k: a \nz: 1" at the column 5 and the offset 5. ParseBytes places it
//     at the column 4 and the offset 4, as the scanner of
//     internal/yamlscan does. So the position of an error at such a scalar
//     names its first rune.
//   - The offsets of the tokens of [ParseBytes] count the "#" of each
//     comment before them. Go-yaml's lexer leaves that "#" out of the
//     count. So go-yaml gives each token after a comment an offset one
//     too low, and one more too low for each later comment. It gives the
//     key b of "# c\nb: 1" the offset 4, the offset of the line break
//     before b. ParseBytes gives b the offset 5, as the scanner of
//     internal/yamlscan does. Go-yaml's lexer counts the "#" of a
//     comment on the header line of a block scalar, as in "a: | # c".
//   - The offsets of the tokens of [ParseBytes] count each rune of a
//     block scalar header. Go-yaml's lexer leaves the "|" or the ">" out
//     of the count. So go-yaml gives each token after the header an
//     offset one too low. It gives the key b of "a: |\n  x\nb: 1" the
//     offset 9. ParseBytes gives that b the offset 10, as the scanner of
//     internal/yamlscan does. Before a comment on the header line,
//     go-yaml counts the header a second time instead. So it gives the
//     comment and each later token an offset too high, such as 16 for
//     the b of "a: | # c\n  x\nb: 1". ParseBytes gives that b the
//     offset 14. Go-yaml also adds the header to the column of the
//     comment, so it gives the comment of that input the column 7.
//     ParseBytes gives the comment the column 6, the column of its "#",
//     as the scanner of internal/yamlscan does.
//   - The offset of the text of a block scalar in [ParseBytes] names the
//     first rune of the text that is not a blank or a line break.
//     Go-yaml's lexer counts back from the end of the text by the runes
//     of its value, which leaves out the indents. So go-yaml gives the
//     text of "a: |\n  x\n  y\n\nb: 1" the offset 9, the offset of the
//     line break after x. ParseBytes gives it the offset 8, as the
//     scanner of internal/yamlscan does.
//   - The line and the column of the text of a block scalar in
//     [ParseBytes] name that same first rune. Go-yaml's lexer finds the
//     column by a search for the value of the text in its Origin. The
//     search fails for text of several lines, for folded text, and for
//     text that a CRLF ends, so go-yaml gives such text the column 0 when
//     a token follows the scalar. Under an indentation indicator, go-yaml
//     counts the column from the first rune of the value. So it gives the
//     text of "a: |2\n   x\nb: 1" the column 3. It counts the line back
//     from the end of the scalar by the line breaks of the value. So it
//     places the text of "a: |\n  x\n...\n" on the document end marker,
//     at the third line and the column 1. When the scalar ends the input,
//     the lexer counts the line and the column back from the end of the
//     input. So it gives the text of "a: |\n  x\n  y\n" the third line
//     and the column 4. ParseBytes places the text of each of these
//     inputs at the x, as the scanner of internal/yamlscan does. It gives
//     the text of "a: |2\n   x\nb: 1" the column 4, and the text before
//     the marker the second line and the column 3.
//   - The tokens of [ParseBytes] count each tag in full in their offsets
//     and columns. Go-yaml's lexer counts one rune fewer than each tag
//     holds. So go-yaml gives each token after a tag an offset one too
//     low, and one more too low for each later tag. It also gives each
//     later token on the line of the tag a column one too low. It gives
//     the scalar x of "a: !!str x\nb: 1" the offset 9 and the column 9,
//     and the key b the offset 11. ParseBytes gives x the offset 10 and
//     the column 10, and b the offset 12, as the scanner of
//     internal/yamlscan does. So the position of an error after a tag
//     names the column of its token.
//   - The tokens of [ParseBytes] hold the line break that ends a tag
//     once. Go-yaml's lexer writes that line break into the Origin of the
//     tag and again at the start of the Origin of the token after it, as
//     in " !!str\n" and "\n  a" for "k: !!str\n  a". ParseBytes leaves it
//     out of the Origin of the tag. So the Origins of the tokens join to
//     the lines of the input, and the snippet of an error shows each line
//     below the tag with its own number. Go-yaml shows an empty line below
//     the tag, and it numbers each later line one too high. Before a "?",
//     the tag keeps the line break, because the Origin of a "?" holds only
//     the "?".
//   - The snippet of an error of [ParseBytes] shows each "?" on its own
//     line, with the number of that line. Go-yaml's lexer leaves the
//     blanks and the line breaks before a "?" out of the text of its
//     tokens. So go-yaml shows the "?" of "k:\n  ? a" on the line of
//     "k:", as in "1 | k:? a", and it numbers each later line one too
//     low. The tokens of internal/yamlscan already hold that text.
//   - The snippet of an error of [ParseBytes] shows a ":" that opens a
//     line on that line, with the blanks before it. Go-yaml's lexer leaves
//     the blanks and the line breaks before a ":" out of the text of the
//     ":". The text of the token before holds none of them, or only a
//     few, such as the tab of "a\t: 1". So go-yaml shows the ":" of
//     "{a: 1,\n  : b}" on the line above, as in "1 | {a: 1,: b}". It
//     shows the ":" of "&b *a : 2" right after the key, as in "&b *a: 2".
//     The tokens of internal/yamlscan already hold that text.
//   - The snippet of an error of [ParseBytes] shows the lines of the
//     input before the null of an empty value that the parser inserts.
//     The parser links that null to the token after it, but not to the
//     token before it. So the snippet of go-yaml starts at the null. It
//     shows the text " null" in the place of those lines, as in
//     "4 |  null" above "5 |  - 2" for "v:\n- A\n- 1\n- B:\n - 2\n - 3".
//     When the error stands at the null, both snippets start at the null.
//   - The parser appends the null of an empty value at the end of its
//     tokens at times, as for a flow collection without its closing
//     bracket. The snippet of an error of [ParseBytes] shows the lines of
//     the input after that null. The parser links the null to the token
//     before it, but the null does not link to the token after it. So
//     go-yaml shows the text " null" on a line of its own after
//     "1 | [a: " for "[a: \n". It shows none of the lines after the null.
//   - A key without a value in a flow mapping takes a null one column
//     after the first character of the scalar or the alias name of the
//     key. The key might have a "?" or not, as in "{? &x a}",
//     "{!t a, b: c}", and "{*x}". Go-yaml places that null one column
//     after the first character of the tag, the anchor, or the alias of
//     the key, inside that text.
//   - An explicit key in a block mapping can hold a flow collection, with
//     or without an anchor and a tag, as in "? &x {a: b}\n: c" and
//     "? [a]\n: c". The collection and its properties stand on the line of
//     the "?", or on later lines right of it, as the bullet on a flow
//     collection below the "?" says. A ":" on a later line takes the value
//     of the key only at the column of the "?", as the bullet on the column
//     of that ":" says. A ":" left of that column belongs to an outer
//     mapping, so "a:\n  ? [x]\n: b" reads as {a: {[x]: null}, null: b}.
//     Both parses refuse a ":" right of that column, as in "? [a]\n  : c".
//     A key without a ":" takes a null one column after the end of the
//     collection. The nodes inside the
//     collection take paths through "?", as in a flow collection. Go-yaml
//     refuses the ":" after the collection. Without a ":", it reads the tag
//     of a tagged collection as a key with a null node and the collection
//     as the value of that key.
//     A ":" on the line of the collection makes the collection the first
//     key of a compact mapping in the node of the key, as in "? [a]: c".
//     The bullet on a flow collection key of such a mapping covers that
//     reading. Both parses refuse an explicit key with a flow collection
//     right after the ":" of its parent key, as in "a: ? [b]", as they
//     refuse "a: ? b". They refuse it after an anchor or a tag on that line
//     too, as in "a: &x ? [b]". Both parses refuse such an explicit key
//     right after the "---" of a document header too, as in "--- ? [b]".
//   - An explicit key in a block mapping can hold a block sequence. The
//     sequence starts on the line of the "?", on a later line right of the
//     "?", or on a later line at its column, as in "? - a\n  - b\n: c" and
//     "? \n- a\n: b". Comment lines can stand between the "?" and the
//     sequence, and between the sequence and the ":". A ":" that opens its
//     line at the column of the "?" takes the value of the key. A key
//     without such a ":" takes a null. Go-yaml groups the "?" with the "-",
//     and it refuses the "-" with "unexpected scalar value type". YAML puts
//     the ":" of an explicit key at the indent of the mapping, so both
//     parses refuse a ":" right of the "?", as in "? - a\n  - b\n  : c".
//     YAML does not let a compact sequence carry node properties, so both
//     parses refuse "? &x - a". The copy reads a "?" before a line break
//     as a key indicator, so it reads "?\n- a\n: b" as {[a]: b}.
//   - An explicit key in a block mapping can hold a compact mapping, as in
//     "? c: d\n: e" and "? c: d\n  e: f\n: g". The mapping starts on the
//     line of the "?", or on a later line right of the "?", as in
//     "? \n  c: d\n: e". Its first key is a scalar, an alias, or a "<<"
//     merge key, with or without the anchor or the tag on its line, as in
//     "? &x c: d\n: e" and "? <<: {a: 1}\n: e".
//     Comment lines can stand between the "?" and the mapping, and between
//     the mapping and the ":". A ":" that opens its line at the column of
//     the "?" takes the value of the key. A key without such a ":" takes a
//     null. Go-yaml reads the first key of the mapping as the node of the
//     explicit key, and its value as the value of that key. So it reads
//     "? c: d" as {c: d}, and it refuses the text with a ":" below the key.
//     It reads "? <<: {a: 1}" as a merge of {a: 1} into the outer mapping,
//     and the copy reads that text as {{a: 1}: null}.
//     Both parses refuse a ":" right of the "?", as in "? c: d\n : e".
//     The copy reads a "?" before a line break as a key indicator, so it
//     reads "?\n  c: d\n: e" as {{c: d}: e}.
//   - An explicit key in a block mapping can hold a block mapping whose
//     first key is an explicit key, as in "? ? a\n: b" and
//     "? \n  ? a\n: b". The mapping starts on the line of the "?", or on
//     a later line right of the "?". Comment lines can stand between the
//     mapping and the ":". A ":" that opens its line at the column of the
//     outer "?" takes the value of the outer key, so the inner key of
//     "? ? a\n: b" takes a null, and the text reads as {{a: null}: b}. A
//     ":" at the column of the inner "?" takes the value of the inner key,
//     as in "? ? a\n  : b\n: c". Go-yaml groups the outer "?" with the
//     inner one, and it refuses the inner "?" with "unexpected scalar
//     value type". The copy reads a "?" before a line break as a key
//     indicator, so it reads "?\n  ? a\n: c" as {{a: null}: c}.
//   - In a block mapping, the tags and the anchors of an explicit key can
//     stand above a block mapping whose first key is an explicit key. So
//     the copy reads "? !t\n  ? a\n: b" and "? &x\n  ? a\n: b" as
//     {{a: null}: b}, with the properties on the mapping {a: null}. The
//     properties stand on the line of the outer "?", or on later lines
//     right of its column. Comment lines can stand between the properties
//     and the mapping. The inner "?" stands right of the outer "?" and on a
//     later line than the last property. YAML does not let a block mapping
//     start on the line of its properties, so both parses refuse
//     "? !t ? a\n: b". Go-yaml puts the tag on a null key and reads the
//     mapping as the value of that key, so it reads "? !t\n  ? a\n: b" as
//     {null: {a: b}}. It refuses the anchor with "could not find anchor
//     value".
//   - An explicit key in a block mapping takes a null as its node when no
//     token but comments follows its "?", as in "? ". It takes one too when
//     the next token stands on a later line at or left of the column of the
//     "?", as in "? \n: b" and "? \nb: c". A "-" at the column of the "?"
//     starts a block sequence as the node of the key. The null sits one
//     column after the "?". A ":" on a later line takes the value of the
//     key only at the column of the "?". So "x:\n  ? \n: b" reads as
//     {x: {null: null}, null: b}. Go-yaml refuses the "?" at the end of the
//     tokens and the ":", and it reads "? \nb: c" as {b: c}. The copy
//     reads a "?" before a line break as a key indicator, so it also reads
//     "?\n: b" as {null: b}. Go-yaml
//     refuses a key right after the separator of a document header. The
//     copy refuses every explicit key in block context right after the
//     separator too, with or without a node.
//   - An explicit key in a block mapping whose node holds an anchor and no
//     content holds a null under its properties, as in "? &x\nb: 1",
//     "? &x\n: 1", and "? !t &x\nb: 2". The anchors and tags stand on
//     the line of the "?", or on later lines as the next item describes.
//     The node ends at them when no token but
//     comments follows them, when a "---" header or a "..." marker follows
//     them, or when the next token stands on a later line at or left of
//     the column of the "?". A "-" at the column of the "?" starts a block
//     sequence as the node of the key, as in "? &x\n- a". The null sits
//     one column after the start of the last property. A collection tag on
//     the properties holds that null too, as in "? !!seq &x\n: c". The
//     copy refuses such a key on the line of a "---" header, as it refuses
//     a key without a node there. Go-yaml refuses "? &x\nb: 1" and
//     "? &x\n: 1" because it does not find the node of the anchor. It
//     refuses "? !t &x\n: 1" too, and it reads "? !t &x\nb: 2" with the
//     anchor on the null value of the key. A node at the column of the "?"
//     below such a key does not start a pair, so the copy refuses "? &x\na"
//     with "non-map value is specified". YAML gives a node one anchor at
//     most, so the copy refuses a second anchor of such a key with
//     "anchors cannot be used consecutively" when a line follows the key,
//     also when a tag stands between the two, as in "? &x !t &y\nb: 1" and
//     "? &x\n  !t\n  &y\n: 1". Go-yaml refuses those texts because it does
//     not find the node of the first anchor.
//   - The anchors and tags of such a key can also stand on lines below the
//     "?", right of its column, with comment lines between them, as in
//     "? !t\n  &x\nb: 1", "? &x\n  !t\n: 1", and "? \n  &x\nb: 1". They
//     hold a null on the line of the last of them, and the node ends at
//     them as it ends at properties on the line of the "?". The parse with
//     comments gives the comment lines between them to the property after
//     them as its head comment, as in "? !t\n  # c\n  &x\nb: 1". A
//     tag keeps its own line comment after the head comment, as the tag
//     keeps "# e" in "? &x\n  # c\n  !t # e\n: 1". Go-yaml reads
//     "? !t\n  &x\nb: 1" with the anchor on the value of the key, and
//     that value holds the pair b: 1. It refuses
//     "? &x\n  !t\nb: 1" and "? \n  &x\nb: 1" because it does not find
//     the node of the anchor, and it refuses "? !t\n  &x\n: 1" with "found
//     an invalid key for this map".
//   - The node of an explicit key in a block mapping can span lines, but
//     its ":" cannot stand on the last line of the node. YAML reads such a
//     ":" as the colon of an implicit key inside the node, and it limits
//     an implicit key to one line. So the copy refuses "? a\n  b: 1",
//     "? !t a\n  b: 1", and "? 'a\n  b': 1" with "unexpected key name" at
//     the scalar of the node. Go-yaml reads each of them as {"a b": 1}. A
//     ":" on a later line keeps that reading, as in "? a\n  b\n: 1". In a
//     flow collection, the explicit key can span lines before its ":", so
//     the copy reads "{? a\n b: 1}" as go-yaml does.
//   - An implicit key of a block mapping and its ":" stand on one line,
//     whatever the type and the properties of the key. So the copy refuses
//     "!t a\n: 1", "'a'\n: 1", "1\n: 1", and "a # c\n: 1" with
//     "unexpected key name" at the first token of the key. Go-yaml reads
//     them as {a: 1}, {a: 1}, {1: 1}, and {a: 1}. It refuses only a plain
//     key without properties or a line comment, as in "a\n: 1", and a
//     quoted key without properties that spans lines, as in "'a\n b': 1".
//     The copy checks the line of the content of the key, past its tags
//     and anchors. Tags and anchors alone on a line above a ":" are not a
//     key, as the bullet on an empty implicit key of a block mapping says.
//   - A blank line above a key does not count as a line of the key, also
//     when it holds a tab. The scanner of internal/yamlscan gives the
//     blank lines above the first key of the input to the token of the
//     key, as in "\t\na: 1". Go-yaml trims spaces and line breaks from
//     the front of that token, but it keeps the tab. So it counts the
//     break of the tab line as a break inside the key, and it refuses the
//     key with "unexpected key name". The copy trims the tab too, so it
//     reads that text as {a: 1}. Go-yaml's lexer leaves the tab out of
//     the key, so ParseBytes reads it as {a: 1} without the change.
//   - The snippet of an error of [Parse] shows the first text of the
//     input on its own line. A blank line above that text can hold a tab,
//     as in "\t\na\n: 1". The scanner of internal/yamlscan gives such a
//     line to the token of that text. Go-yaml's snippet trims spaces and
//     line breaks from the front of the first token that it shows, but it
//     keeps the tab. So it shows the tab line with the number of the line
//     of the token, and it numbers each later line one too high. For an
//     error at the token, it puts the caret under the line below it.
//     The token of the error of the copy links to clones of the tokens of
//     the parse. In the clone of the first token that holds text, each
//     blank line in front of the text keeps only its line break. So the
//     snippet shows "2 | a" with the caret under "a", as the snippet of
//     [ParseBytes] does. The tokens of the caller keep their Origins.
//   - In a flow collection, the node of an explicit key can hold anchors
//     and tags without content before the ":" of the pair, as in
//     "{? &x : b}", "{? &x !!int : b}", and "[? !t : b]". The properties
//     hold the same empty node as before a "," or the end of the
//     collection, and the ":" takes the value of the key. Comment lines
//     can stand between the properties and the ":", as in
//     "{? &x\n# c\n: b}". Go-yaml refuses such a key with an anchor, or
//     with a tag such as "!t" on the line of the ":". It gives a secondary
//     tag a null, so it reads "{? !!int : b}" and "{? !!seq : b}" with a
//     null key, where the copy reads 0 and an empty sequence. A ":" after
//     the tag of a value keeps the go-yaml refusal, as in "[a: !t : b]".
//     The copy refuses an anchor or a tag before the "?" of any pair in a
//     flow collection, so it refuses "[&x ? !!str : b]", which go-yaml
//     reads with the tag on the key.
//   - The tags and the anchor of an implicit key of a flow mapping can stand
//     on a line above the scalar of the key. So the copy reads
//     "{&x\n a: b}", "{!t\n 'a': b}", "{&x !t\n a}", and
//     "{a: b, &x\n !t c: d}". Comment lines can stand between the
//     properties and the scalar. The parse with comments gives them to the
//     scalar as its head comment. Go-yaml groups a tag or an anchor only
//     with a scalar on its own line, so it refuses such a key. A second
//     anchor or an alias on the line below keeps the go-yaml refusal, as in
//     "{&x\n *y: b}". In a flow sequence, YAML wants the properties of an
//     implicit key on the line of the key. So the copy keeps go-yaml's
//     grouping there.
//   - YAML does not let an alias carry a tag. So in a flow collection, the
//     copy refuses a tag at the end of the line of a "?" when an alias
//     stands on a later line, as in "[? !t\n *y]" and "[? !t\n # c\n *y]".
//     The refusal holds for every tag, the merge tag, the collection tags,
//     and verbatim tags included, as in "[? !!merge\n *y]" and
//     "{? !!map\n *y}". Go-yaml reads such a text with the tag on a null
//     key and the alias in the value of the pair. The tag of an implicit
//     key of a flow mapping does not take an alias on a later line either.
//     So the copy keeps the go-yaml refusal of "{!t\n *y}". A tag and an
//     alias on one line keep the go-yaml reading, as in "[!t *y]".
//   - YAML gives a node one tag at most. So in a flow collection, the copy
//     refuses a tag that follows a tag, as in "[!t !u a]", "[? !t\n !u a]",
//     and "{a: !t\n # c\n !u b}". Comments and one anchor can stand between
//     the tags, as in "[!t &x !u a]". The copy reports "tag is not allowed
//     in this context" at the second tag. Go-yaml reads some of these
//     texts. It nests one tag in the other in "[!t\n !u a]" and
//     "[!t &x !u a]". It reads "[? !t !u a]" as a null key with both tags
//     and the value a. Its decoder drops one of the tags in each text.
//     It reads "{? !t\n !u a}" as a null key with the tag !t and the value
//     !u a. It refuses others, such as "[!t !u a]", with another message.
//   - Outside a flow collection, the copy refuses a second tag of a node
//     too, as in "a: !t\n  !u b" and "a: !t\n  !u\n  b: c". It refuses
//     the text when comments or an anchor stand between the tags, as in
//     "a: !t\n  # c\n  !u b" and "a: !t &x\n  !u b". It reports the same
//     message at the second tag. Go-yaml nests one tag in the other in each
//     of these texts, and its decoder drops one of them. In "!t\n!u a: b",
//     "a: !t\n  !u b: c", and "a: !t &x\n  !u b: c", the first tag tags a
//     block mapping, and the second tag tags its first key. So a second tag
//     on a later line keeps the go-yaml reading when the ":" of a pair
//     follows it on its line. Go-yaml reads "? !t !u a" as a null key with
//     both tags and the value a. It reads "a: !t &x !u b" as b with both
//     tags. It reads a tag right after a secondary tag on one line the same
//     way, as in "d: !!str !u a" and "d: !!timestamp !!int 2001-12-14". It
//     refuses other texts with both tags on one line, such as "a: !t !u b",
//     with another message.
//   - A flow collection can be the implicit key of a pair in a flow
//     collection, with or without an anchor and a tag. Examples are
//     "{[a]: b}", "{&x {a: b}: c}", and "[{a: b}: c]". Go-yaml refuses the
//     ":" after the collection. The copy reads such a key as it reads the
//     explicit key "{? [a]: b}". The "?" of the key has an empty origin, and
//     it takes the position of the first token of the key. In a flow mapping,
//     each flow collection at the start of an entry is a key. Its properties
//     can stand on a line above it, with comment lines between them, as in
//     "{&x\n# c\n[a]: b}". Its ":" can stand on a later line. A key without a
//     ":" takes a null, as in "{[a]}". In a flow sequence, a flow collection
//     at the start of an entry is the key of a single pair when a ":" follows
//     its "]" or "}". Comment lines can stand in front of that key, as in
//     "[x,\n# c\n[a]: b]" and "[x,\n# c\n? [a]: b]", which go-yaml refuses.
//     YAML takes the key itself on one line. So the copy keeps the go-yaml
//     refusal of "[[a]\n: b]", "[[a,\n b]: c]", and "[&x\n[a]: b]". A flow
//     collection in a value keeps the go-yaml refusal too, as in
//     "{a: [b]: c}". Go-yaml's lexer reads a ":" right after the key of a
//     single pair as a plain scalar, as in "[[a]:b]". So both parses refuse
//     its tokens. The scanner of internal/yamlscan reads that ":" as an
//     indicator. So the copy reads "[[a]:b]" from its tokens as [{[a]: b}].
//     The explicit key of a flow collection can hold comment lines between
//     its "?" or its properties and its collection too, as in
//     "{? &x\n# c\n[a]: b}", which go-yaml refuses. The error of a repeated
//     key binds at the first token of the key, which the token stream holds,
//     and not at the "?" that the copy adds.
//   - The message of a repeated key names the later key by its node. It
//     names an alias by "*" and the name of its anchor, as in "*x", and a
//     scalar by its text without its tag, anchor, or quotes. So the copy
//     refuses "{[a]: 1, [a]: 2}" with
//     `mapping key "[a]" already defined at [1:2]`, and "a: 1\n!!str a: 2"
//     with `mapping key "a" already defined at [1:1]`. Go-yaml names the
//     key by its first token, such as "?", "*", "!!str", or "&".
//   - The parse compares alias keys by the names of their anchors, so it
//     reads "m: {*x : 1, *y : 2}" as two keys. An alias key, with or
//     without a tag or a "?", takes the path segment "*" and the name of
//     its anchor, as in "$.m.*x". So the key takes a path apart from that
//     of the quoted key '*x', "$.m.'*x'", and from that of the empty key
//     "", "$.m.". The parse does not resolve an alias, so it refuses only
//     a repeated alias to the same anchor, as in
//     "{!!str *x : 1, *x : 2}". Go-yaml gives every alias key the same
//     empty text. So it refuses any two alias keys in one mapping, and an
//     alias key beside the empty key.
//   - The parse of a block mapping takes time and memory in proportion to
//     its pairs. Go-yaml parses each pair with a call that also parses the
//     pairs after it. Each call copies the pairs of the call below it into
//     a mapping of its own. So go-yaml copies about n*n/2 pairs to parse a
//     mapping of n pairs. The copy appends each pair to one mapping, and it
//     reads the same tree as go-yaml.
//   - The implicit key of an entry of a flow mapping can stand on a line
//     above its ":", as in "{a\n: b}" and "[{a # c\n: b}]". YAML lets the
//     blanks between such a key and its ":" span lines. Go-yaml refuses a
//     plain key there. It reads a quoted key or a number key on a line above
//     its ":", as in "{'a'\n: b}" and "{1\n: b}". The copy reads each of
//     these texts too. The implicit key of a pair in a flow sequence keeps
//     the go-yaml refusal, as in "[a\n: b]".
//   - In a block mapping, comment lines can stand between an explicit key
//     and its ":", as in "? a\n# c\n: b", "? [a]\n# c\n: b", and
//     "? \n# c\n: b". The parse with comments reads each text as the parse
//     without comments does. It gives the comment lines to the value of the
//     key as its head comment, in front of the comment lines between the
//     ":" and the value. The values that the bullet on [ValueComment]
//     lists keep only the first comment. The foot comment of the pair
//     takes the others. So in "? a\n# c\n# d\n: b", the value keeps
//     "# c", and the pair takes "# d" as its foot comment. When the value
//     has an anchor or a tag, or is an alias, the anchor, the tag, or the
//     alias holds all those comment lines, and the parse does not move
//     them. Go-yaml reads "? a\n# c\n: b" without comments. With
//     comments, it reads the comment line where it wants a key, and it
//     refuses each of these texts. It reads a few such texts with
//     comments, as in "? a\n# c\n# d\n: b" and "? a\n# c\n:\nz: 1". In the
//     second text, it gives the comment line to the pair after the key,
//     where the copy gives it to the null value of the key.
//   - In a flow mapping, comment lines can stand between the implicit key
//     of an entry and its ":", as in "{a\n# c\n: b}" and "{'a'\n# c\n:}".
//     The parse with comments reads each such text as the parse without
//     comments does. It gives the comment lines to the value of the key, or
//     to its null, as its head comment. A key with a line comment keeps
//     that comment, so "{a # c\n# d\n: b}" prints "{a # c: b # d}". Go-yaml
//     reads the comment line as the key of the ":", and it refuses each of
//     these texts with comments. A scalar in the value of an entry keeps
//     that refusal, as in "{x: 'a'\n# c\n: b}".
//   - Outside a flow collection, comment lines can stand between a tag or
//     an anchor on a line of its own and the ":" of an empty key on a later
//     line, as in "!t\n# c\n: 1" and "&x\n# c\n: 1". The parse with
//     comments reads each such text as the parse without comments does,
//     with the properties on the mapping that the ":" starts, and it keeps
//     the comment lines above the ":". Go-yaml refuses such a text after an
//     anchor or after a tag other than a secondary scalar tag. It reads
//     "!!str\n# c\n: 1" with comments as "!!str 1 # c", with the tag on
//     the value and without the mapping. The copy refuses that text, as it
//     refuses "!!str\n: 1".
//   - In a block mapping, a node on a line below a key, at the column of the
//     key, does not hold the value of the key when the key has no ":". It
//     does not hold the value either when nothing but a comment follows the
//     ":" on its line. The node can be a scalar, an alias, or a flow
//     collection, as in "a:\nfoo", "a: # c\n[x]", and "? a\n*x". It can
//     also be a "-" after a key without a ":", as in "? a\n- b". The key
//     takes a null, and the copy refuses the node with "non-map value is
//     specified", because the node does not start a pair. Go-yaml reads the
//     node as the value of the key. A "-" after a ":" keeps the go-yaml
//     reading, as in "a:\n- b", because YAML lets a block sequence value
//     stand at the column of its key.
//   - Node properties without content leave the value of a key of a block
//     mapping, or an item of a block sequence, empty when the next node
//     stands on a later line at or left of the column of the key or the
//     "-". The properties end the line of the ":" or the "-", or they
//     stand on later lines right of that column, as in "a: !t\nb: 1",
//     "a: &x\n  !t\nb: 1", "- !t &x\n- 1", "r0:\n- &x\nr1: 1",
//     "a:\n  !t\nb: 1", and "? a\n: &x\nb: 1". Comment lines can stand
//     after them, as in "a: !t\n# c\nb: 1". An explicit key without a ":"
//     can end its line with them too, as in "? !t &x\na". The properties
//     take a null, as they do at the end of the document. A key at the
//     column of the key, or a "-" at the column of the "-", then starts
//     the next entry or item. The copy refuses each other node at the
//     column of a key, and each node left of that column that does not
//     continue an outer collection, with "non-map value is specified", as
//     in "a: &x\nfoo" and "x:\n  a: !t\nfoo". The node can be a scalar, an
//     alias, a flow collection, a block scalar, or a tag, as in
//     "key: &x\n!!map\n  a: b". A collection tag such as "!!seq" holds the
//     null too, so the copy reads "a: !!seq\nb: 1" as {a: null, b: 1}, and
//     it refuses "a: !!seq\n[x]" at the "[". An anchor alone on such a
//     line would start an implicit key that spans lines, so the copy
//     refuses it with "anchor is not allowed in this context", as in
//     "k0: !t\n&x\nk1: 1" and "- !t\n&x\n- 1". Go-yaml reads the next node
//     as the content of the properties, so it reads "a: !t\nb: 1" as
//     {a: {b: 1}} and "a: &x\nfoo" as {a: foo}. It gives the properties a
//     null only for an anchor alone on the line of its key or its "-",
//     without a comment line below it, as in "a: &x\nb: 1". A "-" at the
//     column of a key after its ":" keeps the go-yaml reading, as in
//     "a: !t\n- b".
//   - The implicit key of an entry of a flow mapping, or of a single pair of
//     a flow sequence, can hold anchors and tags without content before the
//     ":" of the pair, as in "{!t : a}", "{&x : a}", and "[&x : b]". The copy
//     reads each key as its explicit form, such as "{? !t : a}". So the
//     properties hold a null, or the default value of a secondary tag, and
//     the ":" takes the value of the key. The AST does not hold a MappingKey
//     node for such a key, because the text does not hold a "?". Go-yaml
//     reads the ":" as the node of the tag or the anchor, and it refuses the
//     text. Go-yaml reads a key of an anchor and then a secondary scalar tag
//     in a flow sequence, as in "[&x !!str : a]", but it puts the anchor on
//     the single-pair mapping. The copy puts the anchor on the key, as it
//     does for "[? &x !!str : a]". So the copy reads "[&x !!str : a, *x]" as
//     [{"": a}, ""], and go-yaml reads it as [{"": a}, {"": a}]. In a flow
//     mapping, the properties and the ":" can stand on two lines, with
//     comment lines between them, as in "{&x\n# c\n: a}". An implicit key of
//     a flow sequence stands on one line, so the copy keeps the go-yaml
//     refusal of "[!t\n: b]". A repeated key of only properties holds the
//     same null, so the copy refuses "{&x : a, &y : b}" with
//     `mapping key "null" already defined at [1:2]`.
//   - The implicit key of a block mapping can hold anchors and tags without
//     content before the ":" of the pair, as in "&x : b", "!t &x : b", and
//     "- !t : b". Properties on the line of the ":" must start their line
//     or follow a "-". They hold a null, or the default value of a
//     secondary scalar tag, and the ":" takes the value of the key. A
//     "!!seq" or "!!map" tag holds a null there, as it does before the ":"
//     of the explicit key "? !!seq\n: a". The null, or the default value,
//     sits one column after the start of the last property, so
//     "!!str &x : a" puts it after the start of the anchor. The key takes
//     all of its properties, so "&x !!int : a" puts the anchor on the key.
//     Go-yaml reads the ":" as the node of the last property. So it
//     refuses the text, or it puts the anchor of "&x !!int : a" on the
//     mapping. A "?", a ":", or a document header before such properties
//     on their line keeps the go-yaml reading, as in "? !t : b" and
//     "a: !t : b". Anchors and tags on a line above the ":" do not belong
//     to the key, as the bullet on an empty implicit key of a block
//     mapping says. The plain value of such a pair ends at the line break
//     before a line at or left of the column of the key, so the copy reads
//     "&x : a\nb: 1" as {null: a, b: 1}. Go-yaml's lexer takes the column
//     of a key from a scalar before the ":". So it folds the next line into
//     the value, as "a b", and go-yaml refuses the ":" after it. The tokens
//     of [ParseBytes] end the value where YAML ends it, wherever the
//     scanner of internal/yamlscan reads such a key. When go-yaml's lexer
//     reads the text of one such key into another token, ParseBytes keeps
//     the reading of go-yaml for each such key of the input. The
//     indentation indicator of a block scalar value counts from the column
//     of the key as well.
//     So the copy reads "&x : |2\n   x" as {null: " x\n"}, and go-yaml
//     reads the value as "  x\n".
//   - The plain value of an alias key of a block mapping ends at the line
//     break before a line at or left of the column of the key, so the copy
//     reads "- &x a\n- *x : b\n  c: d" as [a, {a: b, c: d}]. Go-yaml's
//     lexer takes the column of a key from a scalar before the ":", and an
//     alias key has no such scalar. The lexer keeps the column of the last
//     key or indicator before the alias key instead. So the lexer folds the
//     next line into the value, as "b c", when the alias key opens its
//     block mapping, as in "*x : b\nc: d" and "- *x : b\n  c: d". Go-yaml
//     then refuses the ":" after it. The tokens of [ParseBytes] end such a
//     value as they end the value of a key of only anchors and tags. The
//     alias can follow such properties, as in "- !t *x : b". The
//     indentation indicator of a block scalar value counts from the column
//     of the key as well. So the copy reads the value of
//     "x:\n  *y : |2\n     z" as " z\n", and go-yaml reads it as "   z\n".
//   - Outside a flow collection, a "?" cannot follow an anchor or a tag on
//     its line. YAML does not let a block collection start on the line of
//     the properties of its node. The copy refuses such a "?" as it refuses
//     a "-" after an anchor. The error says "mapping keys are not allowed
//     after anchor on the same line" or "mapping keys are not allowed after
//     tag on the same line". The message names the property right
//     before the "?", as in "a: &x ? b", "!!map ? b", "a: !!str &x ? b",
//     and "--- !t ? b".
//     Go-yaml reads "a: &x ? b" and "a: !!map ? b" as {a: {b: null}}. The
//     copy reads a "?" before a line break as a key indicator, so it also
//     refuses "&x ?\n". A "?"
//     on a later line keeps the go-yaml reading, as in "a: &x\n  ? b".
//   - Comment lines can stand between a directive and its document header,
//     as in `%YAML 1.2\n# c\n---\na: 1` and `%FOO bar\n# c\n---\na: 1`. The
//     parse with comments gives them to the directive node as its comment,
//     after the head comment of the node, as in `# a\n%YAML 1.2\n# c\n---`.
//     Go-yaml refuses these texts with comments, because it reads the
//     comment line where it wants the header. It reads them without
//     comments, as the copy does. Both parses refuse a directive that a
//     header does not follow, also after comment lines, as in
//     "%YAML 1.2\n# c\n...".
//   - A flow collection can follow a reserved scalar tag, such as "!!str",
//     "!!null", or "!!int", as in "p: !!str [1]" and "p: &x !!str {a: 1}".
//     The tag node holds the collection, as it does when an anchor follows
//     the tag, as in "p: !!str &x [1]". Go-yaml refuses the collection in
//     each context of the node, such as an item of a flow sequence or a
//     key. So it refuses "[!!str [1], 2]" and "{!!str [1]: v}" too.
//   - A block collection can start on a line below a reserved scalar tag,
//     with or without an anchor before the tag, as in "p: !!str\n  - 1",
//     "p: &x !!int\n  a: 1", "- !!str\n  ? a\n  : 1", and "!!null\n- 1".
//     The tag node holds the collection, as it does when an anchor follows
//     the tag. Go-yaml refuses each such text, mostly at the first token of
//     the collection with "unexpected scalar value type" or "unexpected
//     scalar value". It refuses an explicit key that holds a flow
//     collection, as in "p: !!str\n  ? [a]\n  : 1", with "found an invalid
//     key for this map". A "?" on the line of the tag, or after the tag in
//     a flow collection, stays refused.
//   - In a block mapping, the flow collection of an explicit key can start
//     on a line below the "?", right of its column, as in "? \n  [a]\n: b"
//     and "? \n  {a: b}". Its anchors and tags can stand on the line of the
//     "?" or on later lines right of its column, as in "? &x\n  [a]" and
//     "? !t\n  &x\n  [a]". Comment lines can stand between them, as in
//     "? \n# c\n  [a]\n: b". The parse with comments gives such a comment
//     line to the collection as its head comment, or to the first pair of
//     a flow mapping. Go-yaml groups the "?" with the "[" or the "{". So it
//     refuses the ":" after the collection, and without a ":" it refuses
//     the "[" or the "{". It reads "? !t\n  [a]" with the tag on a null key
//     and the collection in the value of the pair. A collection at or left
//     of the column of the "?" is not the node of the key, so both parses
//     refuse "? \n[a]\n: b". Go-yaml's lexer reads "?\n  [a]" as the
//     plain scalar "? [a]". The copy reads that "?" as a key indicator, so
//     it reads the text as {[a]: null}.
//   - In a flow collection, a "?" cannot follow an anchor or a tag. YAML
//     does not let a pair of a flow collection carry node properties before
//     its "?". The copy refuses the "?" on the line of the properties, on a
//     later line, and after comment lines, as in "[&x ? a : b]",
//     "[!t\n ? a : b]", and "[a: &x ? b]". It also
//     refuses the "?" after the properties that make up the node of an
//     explicit key, as in "[? !t\n ? a]". The error says "mapping keys are
//     not allowed after anchor in a flow collection" or "mapping keys are
//     not allowed after tag in a flow collection". It names the property
//     right before the "?". Before the first pair of a flow mapping, the
//     properties keep the refusal "could not find flow map content", as in
//     "{&x ? a : b}". The value of an entry of a flow mapping cannot hold a
//     key, so the copy refuses the value at its first token, as in
//     "{k: !t\n ? a : b}". Go-yaml reads "[&x ? a : b]",
//     "[!t\n ? a : b]", and "[!!map ? a : b]" as [{a: b}]. It refuses
//     other such texts with messages that do not name the properties, such
//     as "[!t ? a : b]".
//     Properties after the "?" keep their reading, as in "[? &x a : b]"
//     and "{? !t : b}".
//   - In a block mapping, anchors and tags on the line of a "?" belong to a
//     block sequence whose "-" stands on a later line at the column of the
//     "?", as in "? !t\n- a\n: b" and "? &x\n- a". The sequence is the node
//     of the key, as it is after a "?" without properties. Comment lines
//     can stand between the properties and the sequence, and between the
//     sequence and the ":". Go-yaml groups the "?" with the first property.
//     So it reads "? !t\n- a" with the tag on a null key and the sequence
//     in the value of the pair. It refuses "? !t\n- a\n: b" and such an
//     anchor, as in "? &x\n- a".
//   - The single pair of a flow sequence holds one key, so the copy
//     refuses a second key without a "," before it, as in "[a: b\n c: d]"
//     and "[a:\n  c: d]". The error has the message "',' or ']' must be
//     specified" and binds at the second key, or at its first property. It
//     matches [ErrFlowPair], and it unwraps to a
//     [*github.com/goccy/go-yaml.SyntaxError]. Go-yaml reads a key at the
//     column of the first key into the pair, as in "[a: b\n c: d]". Below
//     a key without a value, the copy without this diff reads a key at any
//     column as a block mapping in the value of the pair, as in
//     "[a:\n  c: d]". Both parsers refuse a key left of the first key as
//     an entry without a "," before it, as in "[ a: b\nc: d]". That
//     error does not match ErrFlowPair, because the same refusal covers
//     entries that are not keys, as in "[x\n y: z]". A "?" after the
//     properties of the value keeps the refusal of the "?" after
//     properties, as in "[a: &x\n ? c : d]".
//   - Comment lines can stand between the "?" of an explicit key and the
//     node of the key, in a block mapping and in a flow collection, as in
//     "? \n# c\n  a\n: 1" and "[? \n# c\n a]". The parse with comments
//     reads the node that the parse without comments reads. It gives the
//     comment lines to the node as its head comment, or to the null of a
//     key without a node, as in "[? \n# c\n ]". The node keeps its line
//     comment after the head comment, as in "? \n# c\n  a # t\n: 1". The
//     value of the key takes only the comment lines after the node. Go-yaml
//     groups the "?" with the first comment line, and it refuses that
//     comment line as the node of the key.
//   - In a block mapping, the copy also refuses a tag before an anchor of
//     an explicit key above an alias, as in "? !t &x\n  *y\n: c" and
//     "m: &m x\n? !t\n  &x\n  *m\n: c". It reports "could not find anchor
//     value" at the anchor. In a block mapping and in a flow collection,
//     it refuses such a tag and anchor above a second anchor, as in
//     "? !t &x\n  &y a\n: c" and "{? !t &x\n &y a\n : c}". It reports
//     "anchors cannot be used consecutively" at the second anchor. Comment
//     lines can stand between the anchor and the alias or the second
//     anchor. Go-yaml reads these texts with the tag on a null key and the
//     anchored node in the value of the pair. In a block mapping, the
//     anchor and the alias or the second anchor must stand right of the
//     "?", and a ":" outside a flow collection must not follow the alias
//     or the second anchor on its line. So the copy reads
//     "? !t &x\n  &y [a]: b\n: c" without this refusal. The tag and the
//     first anchor go on the compact mapping that the flow collection key
//     starts. &y anchors [a], as the bullet on properties above a flow
//     collection key of a compact mapping describes. Go-yaml refuses that
//     text. An anchor or an alias at the column of the
//     "?" starts the next pair, and the tag and the anchor above it hold a
//     null key, as in "? !t &x\n&y a: b".
//   - YAML gives a node one anchor at most, also when a tag stands between
//     two anchors. So the copy refuses the second anchor of "a: &x !t &y b",
//     "[&x !t &y]", and "{? &x !t &y : 1}" with "anchors cannot be used
//     consecutively". It refuses such an anchor in a block collection and
//     in a flow collection, in a key and in a value, with content and
//     without it, also on a line below the tag, as in
//     "a: &x\n  !!str\n  &y b". Go-yaml reads such a node with content
//     under both anchors.
//   - A secondary tag with a name that go-yaml does not reserve, such as
//     "!!x" or "!!foo", takes the places of a primary tag such as "!t". So
//     it tags the key in "{!!x a: 1}", "!!x a: 1", "[!!x a: 1]", and
//     "[? !!x\n a]". Go-yaml groups only its reserved names, such as
//     "!!str", "!!int", and "!!merge", with the scalar after the tag. It
//     leaves any other "!!" tag alone. So it refuses "{!!x a: 1}" with
//     "could not find flow map content". It reads the tag of
//     "{? !!x a : 1}" on a null key, so it refuses the ":" of the pair. It
//     puts the tag of "!!x a: 1" on the mapping, and it reads
//     "[? !!x\n a]" as [{null: a}]. The collection tags, such as "!!map"
//     and "!!seq", do not take the scalar after them. So the copy refuses
//     "[? !!seq\n a]", where go-yaml reads [{null: a}], as the item on the
//     node after an explicit flow key without a ":" says.
//   - A flow mapping must hold an entry before its first ",". So the copy
//     refuses "{, a: 1}", "{,}", and "{ # c\n, a: 1}" at the ",", with
//     "expected map entry, but found ','". Go-yaml reads "{, a: 1}" as
//     {a: 1} and "{,}" as {}. Both parses refuse a "," right after the
//     "[" of a flow sequence, as in "[,]".
//   - A flow collection outside every flow collection can be the implicit
//     key of a pair of a block mapping, as in "[a]: b" and "!!seq [a]: b".
//     Go-yaml refuses the ":" after the collection. The copy reads such a
//     key as it reads the explicit key "? [a]\n: b", with a "?" of an empty
//     origin in front of the key, as in a flow collection. YAML limits an
//     implicit key to one line. So the anchors and tags of the key, the
//     collection, and the ":" stand on one line. Anchors and tags on an
//     earlier line belong to the mapping, as "&m" does in "&m\n&k [a]: b".
//     The key must start a block entry. Its first token opens its line, or
//     it follows a "-" on its line, as in "- [a]: b". It can also follow a
//     ":" that opens its line, the value indicator of an explicit key, as in
//     "? a\n: [b]: c", where YAML reads a compact mapping. The copy keeps
//     the go-yaml refusal of a key whose ":" stands on a later line, as in
//     "[a]\n: b", and of a key that spans lines, as in "[a,\n b]: c". It
//     keeps it in the value of a pair on the line of its key, as in
//     "a: [b]: c", and on the line of a document header, as in the text
//     "--- [a]: b". It refuses a key in the value of such a pair, as in
//     "[a]: b: c", with "mapping value is not allowed in this context". Each
//     line of a scalar value of the pair must stand right of the column of
//     the key. The same holds for each line of the content of a block
//     scalar there, and the indentation indicator of such a block scalar
//     counts from that column, as in "- [a]: |2\n    x". So both parses
//     refuse "- [a]: b\n  c" and "- [a]: |\n  x" at the second line with
//     "non-map value is specified". The scanner of internal/yamlscan ends
//     the value of such a pair at the line break. So the copy reads
//     "[a]: b\nc: d" from its tokens as {[a]: b, c: d}. Go-yaml's lexer
//     does not track the column of the key. It folds the next line into the
//     value, as "b c", and it counts the indentation indicator from another
//     column, so it reads "- [a]: |2\n    x" as "  x\n". So the copy
//     refuses such a value in the tokens of the lexer.
//   - A block scalar header can stand on a line below a reserved scalar tag,
//     such as "!!str" or "!!int". The tag then holds the block scalar, as in
//     "!!str\n|\n  foo", "a: !!str\n  |\n   foo\nb: 1", and
//     "- !!str\n  >\n   foo\n- x". Go-yaml parses the block scalar, but its
//     parse stays on the header. So it refuses the header with "value is
//     not allowed in this context". A header on the line of the tag, as in
//     "!!str |\n  foo", keeps the go-yaml reading.
//   - A "%TAG !!" directive with the prefix "tag:yaml.org,2002:", the default
//     prefix of the "!!" handle, leaves the handle as it is without a
//     directive. So a reserved tag keeps its typed scalar, and its tag node
//     does not take the directive. In "a: !!int 3" under that directive,
//     the tag holds an integer node. Go-yaml reads such a directive as a
//     custom prefix, so it reads the scalar as a string node and gives the
//     tag the directive.
//     The directive also ends a custom "%TAG !!" directive of an earlier
//     document. Every other prefix keeps the go-yaml reading.
//   - A "..." marker right after a "---" header ends the empty document of
//     that header. So the copy reads `---\n...\n---\nb` as an empty
//     document and a document that holds b. Go-yaml loses the marker, and
//     it refuses a header after it with "unexpected scalar value type".
//     Go-yaml reads a directive or a bare document after the marker into
//     the empty document. It also refuses a %YAML directive of the next
//     document as a second version.
//   - A "---" header right after a header starts a document of its own.
//     So the copy reads `---\n---\nb` as an empty document and a document
//     that holds b. The parse without comments drops the comment lines
//     between the two headers, so `---\n# c\n---\nb` reads the same way.
//     Go-yaml drops every token from the second header on, so it loses
//     the later documents and each syntax error in them.
//   - Any number of directives can stand before a document header, as in
//     `%YAML 1.2\n%TAG !e! tag:e.com,2000:\n---\na: 1`. The copy reads each
//     directive as a document of its own, as it reads a single directive.
//     A head comment of the first directive goes to that directive. Go-yaml
//     refuses a text with two or more directives before a header, and it
//     reports the error at the first of them. The copy refuses a repeated
//     %YAML directive at the second one, as in `%YAML 1.2\n%YAML 1.2\n---`.
//     It also refuses a %TAG directive for a handle that an earlier %TAG
//     directive of the document declares, as in
//     `%TAG ! !foo\n%TAG ! !foo\n---\nbar`. Go-yaml does not check the
//     handles. After a "..." marker, the next document can repeat the %YAML
//     directive and the handles.
//   - The handle of a %TAG directive must be "!", "!!", or a named handle,
//     which holds one or more ASCII letters, digits, or "-" between two
//     "!". So the copy refuses "%TAG !é! tag:x:", "%TAG !e tag:x:", and
//     "%TAG !a_b! tag:x:" with "found invalid %TAG handle" at the handle.
//     A quoted scalar is not a handle, so the copy also refuses
//     `%TAG "!e!" tag:x:`. Go-yaml accepts each of these directives, and
//     it reads a quoted handle as the handle without its quotes.
//   - The prefix of a %TAG directive must start with "!" or with the
//     scheme of a URI and a ":", as "tag:x,2000:" does. YAML requires a
//     prefix that does not start with "!" to be a URI prefix. So the copy
//     refuses "%TAG !e! foo/" and "%TAG !e! $:" with "found invalid %TAG
//     prefix" at the prefix. Each rune of a prefix must be a URI
//     character, and a "%" must take two hex digits, so the copy also
//     refuses "%TAG !e! tag:a>b:" and "%TAG !e! tag:x%zz:". YAML does not
//     quote a prefix, so the copy refuses `%TAG !e! "tag:x:"` too, and its
//     message shows the quotes. Go-yaml accepts each such prefix, so it
//     reads `%TAG !e! foo/\n---\na: !e!x 1` as {a: "1"}, and it reads a
//     quoted prefix as the prefix without its quotes.
//   - The copy refuses a tag whose named handle no %TAG directive of its
//     document declares, as in "a: !e!int 3", with "no %TAG directive
//     declares the tag handle !e!" at the tag. A directive governs only
//     the document after it, so the copy also refuses "!e!" in the second
//     document of `%TAG !e! tag:x:\n--- !e!a\n--- !e!b`. Go-yaml reads
//     such a tag as a local tag. The handles "!" and "!!" and a verbatim
//     tag such as "!<!bar>" do not need a directive. Under the
//     [AnyTagHandle] option, the copy reads such a tag as go-yaml does.
//   - A scalar on a line after a "..." marker opens the next document. So
//     the copy reads `a\n...\nb` as a document that holds a and a bare
//     document that holds b. Go-yaml refuses the scalar with "unexpected
//     end content". Any content on the line of the marker stays refused.
//   - The copy refuses any content on the line of a "..." marker with
//     "unexpected end content", because YAML allows only a comment there.
//     So it refuses `a\n... b: 1`, `a\n... - b`, `a\n... [b]`,
//     `a\n... ? b`, `a\n... !!str b`, and `a\n... %YAML 1.2`. Go-yaml
//     refuses only a scalar there, and it reads other content as the next
//     document.
//   - An entry of a flow mapping without a ":", as in "{a, b: c}", takes the
//     path of its key for its pair, its key, and its null. An entry with a
//     ":" takes that path too. So the pair of a in "m: {a, b: c}" has the
//     path "$.m.a". The nodes under the tags and the anchors of such a key
//     take the path of the key too, as in "$.m.a" for the scalar of
//     "m: {!t a, b: c}". Go-yaml gives the pair, the key, and the null of
//     such an entry the path of the mapping.
//   - The node of each collection key that the bullets above add takes the
//     path of the key. Such a key holds a flow collection, as in
//     "? {a: b}" and "{{a: b}: c}", which takes "$.{a: b}". It can also
//     hold a block sequence, a compact mapping, or a block mapping whose
//     first key is explicit, in a block mapping. So "? - a\n: b" gives the
//     sequence "$.'[a]'", and "? a: b\n: x" gives the mapping "$.{a: b}".
//     The tags and anchors around the node, the name node of each anchor,
//     and the comment group of each of these nodes take the path of the
//     key too. The node of an explicit key without content, as in
//     "{? !t : b}", takes the path of the key the same way, and so does
//     the null of a key without a node, as in "? \n: b". The nodes inside
//     a collection key keep their paths through "?", such as "$.?.a".
//     Go-yaml does not read any of these collection keys as a key. It
//     gives the node of a key with only a tag the path of the mapping.
//   - Under a "%TAG !!" directive with a custom prefix, each tag but a
//     reserved name reads its content as it does without the directive.
//     So "!!x" holds a null, "!!x [a]" holds a sequence, and "!!x\ny"
//     holds y. A "!!" tag takes the directive in its tag node, and a typed
//     scalar under it, also under an anchor, reads as a string node with
//     the comment of the scalar. So "!!null null" holds the string null. A
//     tag with another handle, such as "!t", or a verbatim tag keeps a nil
//     directive, unless a directive of its own handle maps it to the YAML
//     core schema. The directive governs only the document after it, so a
//     "!!" tag of a later document reads as it does without the directive.
//     Go-yaml reads the token after any tag of the document as the string
//     content of the tag, and it gives every tag the directive. So it
//     panics on a tag without content, reads the "," of "[!!x , a]" or the
//     "-" of "- !!x\n- b" as that content, and refuses a collection after
//     the tag. It keeps the directive for each later document of the
//     stream. The bullet on reserved names under such a directive covers
//     those names.
//   - YAML does not let an alias carry an anchor. So the copy refuses an
//     anchor whose node is an alias on a later line, as in "[&x\n *y]",
//     "a: &x\n  # c\n  *y", and "a: !!str &x\n  *y". It reports
//     "unexpected scalar value type" at the alias. Go-yaml reads that
//     anchor as a property of the alias. It refuses the anchor before an
//     alias on one line only, as in "[&x *y]". A tag on an alias keeps the
//     go-yaml reading, and so does an anchor over a tagged alias, as in
//     "[&x !t *y]".
//   - With comments, a flow collection keeps the comment after its "[" or
//     "{" and the comment after its "]" or "}" in one comment group, as in
//     "[ # c\n] # d" and "{ # c\n} # d". Go-yaml keeps only the second.
//   - With comments, the empty sequence of a "!!seq" or "!!omap" tag
//     without content does not hold the line comment of the token after
//     the tag. The sequence starts at that token, such as the "}" of
//     "{!!seq\n  } # c". The comment stays with the node of the token,
//     such as the collection of a "]" or a "}". Go-yaml gives the
//     sequence a copy of the comment, so the comment stands twice in the
//     tree. A text that writes each comment of that tree writes the
//     comment twice. The copy after the tag can comment out the ":" of a
//     key.
//   - A "!!float" tag without content in a flow collection holds the float
//     0 with the text "0.0", as in "[!!float ]". Go-yaml gives that node
//     the text "0", which reads as an integer in a text that drops the
//     tag.
//   - The parse reads the token group after the value of an anchor under a
//     reserved scalar tag, such as "!!str" or "!!int", when the anchor
//     stands apart from its value. So the copy reads q beside p in
//     "p: !!str &k [1]\nq: 1" and "p: !!int &k\n  5\nq: 1". It reads 2 as
//     an entry in "- !!str &k [1]\n- 2" and "[!!str &k [1], 2]".
//     Go-yaml skips that group. So it loses q, refuses the 2, or loses a
//     comment line after the value in place of q. An anchor and a scalar
//     on one line, as in "p: !!str &k foo", keep the go-yaml reading.
//   - In a block collection, a secondary scalar tag such as "!!str" can end
//     its node without content, with or without an anchor before it. The
//     node ends when the next token stands on a later line at or left of
//     the column of the "-" of its entry, or of its key. So the tag holds
//     a null in "- &x !!str\n- a", "a: !!int\nb: 1", and
//     "a:\n  b: &x !!null\nc: 1", as it does at the end of the document.
//     Comment lines can stand before the properties and between the
//     anchor and the tag, as in "a: &x\n  # c\n  !!str\nb: 1". The
//     comments between the anchor and the tag become the head comment of
//     the tag, as they do when the tag has content. A tag on a later line
//     than its anchor must stand right of that column, so the copy
//     refuses "- &x\n!!str\n- a", as YAML does. A "-" at the column of
//     the key does not end the node of a value, because it can start a
//     sequence there. The explicit key of a block mapping can hold an
//     anchor and such a tag on one line and no content, as in
//     "? &x !!null\n: b". The key then holds the null, as the key with
//     the tag alone does in "? !!null\n: b". Go-yaml refuses each of
//     these texts.
//   - A ":" outside a flow collection starts a pair of a block mapping whose
//     implicit key is empty, as in ": b", "a: b\n: c", and "- : b". The key
//     takes a null, so spec example 8.18 reads as YAML reads it. Go-yaml
//     refuses a ":" without a token before it. It reads the value of an
//     earlier pair or entry as the key of the ":", and it refuses that
//     key. A "?" on an earlier line still takes the ":" as the end of its
//     explicit key, as in "? a\n: b". The "?" must stand at the column of
//     the ":", and its key must lack a ":". So the second ":" of
//     "? a\n: 1\n: 2" starts an empty key, where go-yaml
//     reads 1 as its key and nests the pair in the value of a. A node alone
//     on the line above the ":", at its column, stays the key of the ":",
//     as in "\"a\"\n: 1". Anchors and tags without content on lines above
//     the ":" leave the key empty at any column, with comment lines between
//     them or not. They are properties of the mapping that the ":" starts,
//     as YAML reads them. So the copy reads "&x\n: 1", "!t\n: 1",
//     "!!map\n: 1", "!t &x\n: 1", "&x !t\n: 1", "!t\n&x\n: 1",
//     "a:\n  &x\n  : 1", and "- !t\n  : 1" as a mapping of a null key that
//     holds the properties. Go-yaml refuses each of these texts with "found
//     an invalid key for this map" or "could not find map". It reads a
//     secondary scalar tag there as the key of the ":", as in "!!str\n: 1"
//     and "!!null\n: 1". Such a tag cannot tag a mapping, so it takes its
//     default value, and the copy refuses the ":" after it with "value is
//     not allowed in this context". A "!!seq" tag fails the same way. The
//     properties must start the mapping, so the copy refuses them after an
//     earlier pair with "non-map value is specified", as in
//     "a: 1\n!!str\n: 2" and "a: 1\n&x\n: 2". In the value of a block
//     collection entry, the ":" must stand right of the column of that
//     entry, which is the column of its key, of its "-", or of the ":" of
//     its explicit key. The mapping takes the column of the ":", also left
//     of the column of the tag, and a later key at that column joins it.
//     So the copy reads "- !t\n : b", "a:\n  !t\n : b\n c: d", and
//     "a: !t\n : b" with the tag on the mapping of the value. The value of
//     that ":" starts after the ":", so the copy refuses "a: !t\n : b: c"
//     as it refuses "a: b: c". A ":" at or left of that column belongs to
//     the collection of the entry or to one around it. So a tag other than
//     a secondary scalar tag keeps the refusal of go-yaml there, as in
//     "a: !t\n: b", "a:\n  !t\n: b", and "- !t\n: b". A secondary scalar
//     tag takes its default value, so "a:\n  !!str\n: b" reads as
//     {a: "", null: b}, as YAML reads it. The value of an explicit key can
//     be a compact mapping whose first key is empty, as in "? a\n: : b". A
//     block sequence cannot start on the line of the ":", so the copy
//     refuses ": - a", as it refuses "key: - a". Neither can
//     the value of an implicit key be a mapping on the line of its ":", so
//     "a: !t : b" keeps go-yaml's refusal, as "key: : b" does. Two empty
//     keys of one mapping repeat each other. After a block sequence, a
//     compact mapping, or a block mapping as the node of an explicit key,
//     only a ":" at the column of the "?" takes the value of the key. So
//     the copy refuses the ":" right of that column in
//     "? - a\n  - b\n  : c", as YAML does. The plain value of a ":" that
//     opens its line, or that follows a "-" or a "?" on its line, ends at
//     the line break before a line at or left of the column of the ":". So
//     the copy reads ": b\nc: d" and "&x\n: b\nc: d" as {null: b, c: d},
//     and "- : b\n  c: d" as [{null: b, c: d}]. Go-yaml's lexer takes the
//     column of a key from a scalar before the ":". So it folds the next
//     line into the value, as "b c", and go-yaml refuses the ":" after it.
//     The tokens of [ParseBytes] end the value where YAML ends it, wherever
//     the scanner of internal/yamlscan reads such a ":". The ":" of an
//     explicit key reads the same way, so "? - a\n: >\n  b" gives the
//     value the text "b\n", where the lexer gives it no content. The
//     indentation indicator of a block scalar value counts from the column
//     of the ":" as well. So the copy reads ": |2\n   x" as {null: " x\n"},
//     and go-yaml's lexer reads the value as "  x\n". When the lexer reads
//     the text of one such ":" into another token, ParseBytes keeps the
//     reading of go-yaml for each such ":" of the input. It still ends the
//     value of a key of only anchors and tags, or of an alias key, where
//     YAML ends it, as in "&x : a\nb: 1\n--- |\n---\n: c". Otherwise the
//     tokens of ParseBytes read the value of such a ":" as go-yaml's lexer
//     reads the value of any block key. So ParseBytes refuses ": a\n\t\n"
//     and ": b\n  - b\n---\nc", as it refuses "a: b\n\t\n" and
//     "a: b\n  - b\n---\nc". It reads ": b\n  - b\n  d: e" as
//     {null: "b - b d: e"}, as it reads "a: b\n  - b\n  d: e" as
//     {a: "b - b d: e"}. The scanner reads the first two texts as {null: a}
//     and {null: "b - b"}, and it refuses the third. Go-yaml refuses each
//     of the three, because it refuses an empty key.
//   - Under a "%TAG !!" directive with a custom prefix, a name that go-yaml
//     reserves, such as "!!map", "!!seq", "!!int", or "!!merge", names a tag
//     of that prefix. So it reads its content as "!!x" does, and it takes
//     the token groups of a primary tag such as "!t". The copy reads
//     "!!map y" and "!!seq y" as the string y, "!!map [a]" as a sequence,
//     and "!!merge y" as the string y. A reserved tag without content in a
//     flow collection holds a null, as in "[!!int , a]" and "{? !!int : b}".
//     A reserved scalar tag without content in a block collection is the
//     exception. It still ends its node as the bullet on a secondary scalar
//     tag in a block collection describes, as in "- !!int\n- b" and
//     "? &x !!int\n: b". Go-yaml refuses "!!map y", "!!seq y", and
//     "!!map [a]" under such a directive with "value is not allowed in this
//     context". It refuses "!!merge y" with "could not find merge key". It
//     reads the "," of "[!!int , a]" as the content of the tag, as the
//     bullet on the directive describes. A directive that restates the
//     default prefix "tag:yaml.org,2002:" keeps the reserved readings, and
//     so does a later document that the directive does not govern.
//   - When a ":" follows an explicit key, the parse with comments gives
//     the comment on the line of the "?" to the mapping key node, as in
//     "? # x\n  a\n: 1" and "{? # x\n a: 1}". Go-yaml drops that comment.
//     When the ":" has a line comment of its own, as in
//     "? # x\n  a\n: # v\n  1", the key holds that comment instead, as it
//     does in go-yaml.
//   - A verbatim tag of the YAML core schema, such as
//     "!<tag:yaml.org,2002:int>", takes the parse rules of its shorthand,
//     such as "!!int", also under a "%TAG !!" directive. So
//     "a: !<tag:yaml.org,2002:int> 3" holds an integer node, and the parse
//     refuses "a: !<tag:yaml.org,2002:map> b" with "could not find map".
//     Go-yaml reads a verbatim tag as a local tag. A verbatim tag with a
//     name that go-yaml does not reserve, such as
//     "!<tag:yaml.org,2002:x>", reads as "!t" does. The tag node keeps the
//     text of the tag as written.
//   - A tag whose %TAG handle maps to the prefix "tag:yaml.org,2002:",
//     such as "!e!int" under "%TAG !e! tag:yaml.org,2002:", or "!int"
//     under "%TAG ! tag:yaml.org,2002:", takes the parse rules of the
//     tag that it names, such as "!!int". The tag node takes the
//     directive, so each reader after the parse can resolve the tag
//     through it with yamlscan.NodeTag. So the 3 of "a: !e!int 3" is an
//     integer node, and the parse refuses "a: !e!map b" with "could not
//     find map". A name that go-yaml does not reserve, such as "!e!x",
//     reads as "!t" does, and a tag whose handle maps to another prefix
//     keeps a nil directive. The directive governs only the document
//     after it. Go-yaml reads every such tag as a local tag with a nil
//     directive. The tag node keeps the text of the tag as written.
//   - The parse with comments keeps the comment after the "{" of a flow
//     mapping in the comment group of the mapping, as in "{ # c\n}" and
//     "a: { # c\n  b: 1}". Go-yaml drops that comment, but it keeps the
//     comment after the "[" of a flow sequence.
//   - An anchor before a "<<" merge key on its line anchors the key, as an
//     anchor before any other key does, also after a "!!merge" tag. Go-yaml
//     anchors the mapping instead, so it refuses "&x <<: {a: 1}\nb: 2" and
//     reads the alias in "m:\n  &x <<: {a: 1}\nn: *x" as the mapping. It
//     refuses the anchor after a "?", as in "{? &x << : {a: 1}}". It reads
//     "m: &x <<: {a: 1}" as {m: {a: 1}}, and the copy refuses that text, as
//     both refuse "m: &x a: 1".
//   - An anchor at the end of the line of a "?" anchors a "<<" merge key
//     on a later line, as it anchors another scalar there. So does an
//     anchor at the start of an entry of a flow mapping. So the copy reads
//     "{? &x\n << : {a: 1}}", "{? &x\n <<\n : {a: 1}}",
//     "? &x\n  <<\n: {a: 1}", and "{&x\n << : {a: 1}}" as a merge of
//     {a: 1}. Comment lines can stand between the anchor and the "<<". The
//     scanner copy in internal/yamlscan makes a merge key of such a "<<".
//     Go-yaml refuses each of these texts. In a block mapping, a ":" on
//     the line of the "<<" makes the "<<" the first key of a compact
//     mapping in the node of the explicit key. The anchor then names that
//     mapping, as it does in "? &x\n  a: b". So the copy reads
//     "? &x\n  << : {a: 1}" as {{a: 1}: null} and "? &x\n  <<: {a: 1}\n: 2"
//     as {{a: 1}: 2}. Go-yaml refuses both texts.
//   - The first key of a compact mapping in the node of an explicit key of
//     a block mapping can be a flow collection, as in "? [a]: c" and
//     "? {a: 1}: b\n: c". YAML reads "? [a]: c" as {{[a]: c}: null}. The
//     copy puts a "?" of an empty origin in front of the collection and its
//     properties, as for the implicit key "[a]: b", so "? &x [a]: b"
//     anchors [a]. The key stands right after the "?" on its line, or at
//     the start of a later line right of the "?", as in "? \n  [a]: b\n: c".
//     The "?" must itself start a block entry, as a flow collection key
//     must. So it opens its line, follows a "-" on its line, or follows a
//     ":" that opens its line, as in "? a\n: ? [b]: c". The copy keeps the
//     go-yaml refusal of the key in the value of a pair on the line of its
//     key, as in "a: ? [b]: c", and on the line of a document header, as in
//     "--- ? [a]: b". A ":" that opens its line at the column of the
//     "?" takes the value of the explicit key, as for a compact mapping
//     with a scalar first key. A ":" at the column of the compact mapping
//     starts a pair of that mapping with an empty key, as in
//     "? [a]: b\n  : c". Go-yaml refuses the ":" after the collection.
//     Each line of a scalar value of the first pair must stand right of
//     the column of the compact mapping. The same holds for each line of
//     the content of a block scalar there. So both parses refuse
//     "? [a]: b\n  c\n: d" and "? [a]: |\n  x\n: c" at the second line
//     with "non-map value is specified". The indentation indicator of such
//     a block scalar counts from the column of the compact mapping, as in
//     "? [a]: |2\n    x\n: c". When the value of the first pair is empty,
//     a line at the column of the compact mapping starts its next pair, as
//     in "? [a]:\n  b: c\n: d".
//     Go-yaml's lexer does not track that column. It folds the next line
//     of the mapping into the value of the first pair, as in
//     "? [a]: b\n  c: d\n: e" and "? [a]: b\n  ? c\n: e", and it counts
//     the indentation indicator from the column of the "?". So the copy
//     refuses such a value in the tokens of the lexer. It reads these texts
//     from the tokens of internal/yamlscan, so "? [a]: b\n  c: d\n: e"
//     reads as {{[a]: b, c: d}: e}.
//   - The "?" in front of such a compact mapping can also stand right
//     after another "?" on its line, when that other "?" starts a block
//     entry, as in "? ? [a]: b" and "- ? ? [a]: b". The node of the outer
//     key is then a block mapping whose first key is the inner explicit
//     key, so "? ? [a]: b\n: c" reads as {{{[a]: b}: null}: c}. The rule
//     nests, so "? ? ? [a]: b" reads as {{{{[a]: b}: null}: null}: null}.
//     Go-yaml refuses the ":" after the collection. The copy keeps that
//     refusal when the outer "?" does not start a block entry, as in
//     "a: ? ? [b]: c" and "--- ? ? [a]: b".
//   - An implicit key in a block mapping can have a line comment after
//     its ":" and its value on a later line. The parse with comments gives
//     that comment to the node of the value that go-yaml's printer writes
//     last on the line of the key. That node is a scalar, the header of a
//     block scalar, the name of an alias, or a flow collection under an
//     anchor or a tag. It is also the name of the anchor or the tag of a
//     block collection. The comment goes before the comments that the node
//     holds. A block scalar holds only that comment, and its value takes
//     the comments of the block scalar. So the tree of "a: # c\n  b"
//     prints "a: b # c", where go-yaml gives the comment to the key and
//     prints "a # c: b".
//     The key keeps the comment for a block collection, for a flow
//     collection without an anchor or a tag on a deeper line, for an
//     explicit key, and inside a flow collection. The printer writes it
//     after the ":" there.
//   - With comments, some values of a pair with an implicit or an
//     explicit key in a block mapping keep only their first comment.
//     These are a scalar, a flow collection, a block scalar without the
//     keep indicator "+", any of them under anchors and tags, and an
//     alias. The foot comment of the pair takes the others, ahead of its
//     own comments. Go-yaml's printer writes such a value after the ":",
//     with the comments of the node or of the name of the alias after it.
//     It writes each comment after the first at column 0. A block
//     sequence cuts the indent of its item off those lines. So the tree of
//     "- b:\n    # t\n    # u\n    1" prints "- b: 1 # t\n  u" with
//     go-yaml. The printer writes a foot comment at the column of
//     the key, so the tree of the copy prints "- b: 1 # t\n  # u". The
//     comment lines between an explicit key and its ":" count as comments
//     of the value, unless the value has an anchor or a tag or is an
//     alias. The comments after the brackets of a flow collection count
//     as comments of the value too. So the tree of
//     "- ? a\n  # d\n  # d2\n  : b" prints "- ? a: b # d\n  # d2", and
//     the tree of "- a: [ # c\n    b] # e" prints "- a: [b] # c\n  # e".
//     The line comment that a value keeps after the comment lines above
//     it counts as well, so the tree of "- b:\n    # t\n    1 # e"
//     prints "- b: 1 # t\n  # e".
//     [ValueComment] gives such a node its comments again, and
//     [ValueFootComment] gives the pair its foot comment without them.
//   - With comments, the parse reads the comment lines that close a
//     document below its root node. It reads them at any column, as in
//     "a\n# c", "[1]\n# c", and "  a: 1\n# c". A block mapping or a block
//     sequence at the root takes them as its foot comment, also left of
//     the column of its first key or "-". So "  a: 1\n  b: 2\n# c" files
//     the comment at $.b, as "a: 1\nb: 2\n# c" does. A flow collection at
//     the root takes them as its foot comment, also under an anchor or a
//     tag, as in "&x [1]\n# c". Any other root, such as a scalar, a block
//     scalar, or an alias, gives them to the comment of the document node.
//     So does a tag without a value, as in "!!str\n# c", where go-yaml
//     gives them to the null of the tag. A directive takes them, as the
//     bullet on directives says. Go-yaml refuses the other texts with
//     comments with "value is not allowed in this context". A node after
//     such comment lines keeps that refusal in each parse mode, at the
//     node.
//   - With comments, the parse gives the line comment after a tag without
//     content to the null of the tag, as in "a: !t # c" and "- !!str # c".
//     Go-yaml gives it to the tag, and its printer does not write the
//     comment of a tag. So go-yaml's tree of "a: !t # c" prints "a: !t ",
//     and the tree of the copy prints "a: !t # c". A null that holds a
//     comment of its own keeps it, and the tag keeps its comment. Inside a
//     flow collection the tag keeps the comment, because the printer
//     writes the collection on one line. The tag of an implicit key above
//     its ":" keeps it too, as in "!t # c\n: v". The printer writes that
//     ":" on the line of the tag. The tag of the node of a block explicit
//     key keeps it as well, as in "? !t # c\n: v" and
//     "? &x\n  !t # c\n: v". The printer writes the ":" of that key right
//     after the node, so a comment of the null there turns the ":" and the
//     value into comment text.
//   - With comments, the parse can find only comments after a tag without
//     a value in block context, to the end of the document. It then files
//     those comment lines as it files them below a scalar in place of the
//     tag. So "a: !t\n# c" gives the comment to the mapping, and its tree
//     prints "a: !t \n# c". Go-yaml gives the comment lines to the null of
//     the tag. Its printer writes them on the line of the tag, in place of
//     the null. So go-yaml's tree of "a: !t\n# c" prints "a: !t # c".
//     Its tree of "a: !t # l\n# c" drops the line comment "# l".
//   - The parse compares the keys of a mapping by the name that a decode
//     into a map with string keys gives them, and go-yaml compares them by
//     their text. A null takes the name null, and a bool, a number, an
//     infinity, or a NaN takes its value as [fmt.Sprint] prints it. So the
//     copy refuses "{null: 1, ~: 2}", "{1: a, 0x1: b}", and
//     "NaN: a\n.nan: b", which go-yaml reads as one entry each. It reads
//     "{~: 1, \"~\": 2}" as two keys, which go-yaml refuses. A "!!str" tag
//     gives a written null, a number, or a bool its text, and the null
//     that the document leaves out the name "", as the decoder reads them.
//     So the copy refuses "{!!str ~: a, \"~\": b}" and
//     "{!!str null: a, null: b}", and it reads "{!!str ~: a, null: b}" and
//     "{!!str ~: a, \"\": b}" as two keys each. The parse compares a flow
//     collection key with another by the name of each scalar inside. A null item or a null
//     value inside takes the name <nil>, as [fmt.Sprint] prints it in the
//     name of the key. So the copy reads "{[~]: a, [\"null\"]: b}" as two
//     keys. The check files the keys inside a value under the names of the
//     keys around them, so "{~: {a: 1}, \"~\": {a: 2}}" holds two keys "a"
//     of two mappings. Each key keeps the path of its text, as in "$.0x1".
//   - A block scalar key repeats another key when a decode into a map with
//     string keys gives them one name, whatever their headers or their
//     quotes. The check takes the content of a block scalar key as its
//     name under any tag, so it reads "? !!int |-\n  0x1\n: x\n1: y" as
//     two keys, and the decoder refuses that text. The copy reads
//     "? |\n  a\n: 1\n? |\n  b\n: 2" and "? |\n  a\n: 1\n\"|\": 2" as
//     two keys each. It refuses
//     "? |\n  a\n: 1\n? >\n  a\n: 2" and "\"a\\n\": 1\n? |\n  a\n: 2"
//     with `mapping key "a\n" already defined`, and "? |-\n  1\n: x\n0x1: y"
//     with `mapping key "0x1" already defined`. The message names a
//     repeated block scalar key by its content. The key, its entry, and
//     the nodes of its value take paths through the content, as in
//     "$.a\n" and "$.a\n.x". Go-yaml compares such a key by its header,
//     such as "|" or "|+", and the paths of these nodes run through the
//     header too.
//   - With comments, the parse gives the comment after a later "-" of a
//     block sequence to the item after it as a head comment, after the
//     comment lines above that "-". So the tree of "- 1\n# h\n- # c\n  2"
//     prints "- 1\n# h\n# c\n- 2", and the comment maps file both lines at
//     $[1]. Go-yaml gives the comment after the first "-" to the first
//     item when no comment lines stand above that "-", and it drops the
//     comment after a later "-" from its printer and its comment map.
//   - Outside the key of an entry of a flow mapping, an implicit key must
//     end on the line of its ":". The copy checks a quoted, number,
//     boolean, null, alias, tagged, or anchored key there, as it checks a
//     plain key. So the copy refuses "['a'\n: b]", "[1\n: b]", and
//     "[!!str\n: 1]" with "map key definition includes an implicit line
//     break". The check counts lines from the first token of the key.
//     That token is the tag or the anchor when the key has one. A quoted
//     key without a tag or an anchor that spans lines passes when it ends
//     on the line of its ":", as in "['a\n b': c]". A key with a tag or an
//     anchor that spans lines fails, as in "[!t 'a\n b': c]". Go-yaml
//     checks only a plain key without a tag or an anchor, as in
//     "[a\n: b]", and it reads "[&x a\n: b]". So go-yaml reads some of
//     these texts, and it refuses the others only by the column of the
//     value.
//   - With comments, the parse gives the comment after a "," of a flow
//     mapping, as in "{a: 1, # c\n b: 2}", to the pair after the ",". The
//     printer writes the comment before the key of that pair, so the tree
//     prints the input. The comment maps file the comment at the path of
//     the pair. Go-yaml gives the comment to the value of that pair, or to its
//     key when the value starts on a later line, in place of the comment
//     that the node holds. Its printer writes the comment after that node
//     on the line of the mapping, so the "}" becomes comment text. Its
//     decoder hands an unmarshaler the text "{a: 1,  b: 2 # c\n}", which
//     starts a line with the "}".
//   - With comments, the parse gives the line comment after the last ","
//     of a flow collection to the collection as its foot comment, as in
//     "{a: 1, # c\n}" and "[a, # c\n]". The comment takes the path of the
//     last value, as the foot comment of a block collection does. So the
//     comment maps file it at $.a and $[0]. A flow collection at the root
//     adds the comment lines that close the document to that foot
//     comment. Go-yaml drops the line comment.
//   - With comments, an implicit key of a flow mapping entry keeps its line
//     comment when its ":" stands on a later line, as in "{a # c\n: b}".
//     Go-yaml refuses that text, and it drops the comment of a quoted key,
//     as in "{\"a\" # c\n: b}". A line comment after the ":" takes the
//     place of the comment of the key, as in "{a # c\n: # d\n b}". The
//     printer writes the comment of the key
//     before the ":", so the tree of "{a # c\n: b}" prints "{a # c: b}".
//   - The value of an entry of a flow mapping is a flow node, so it cannot
//     hold a key. The copy refuses a key there at the first token of the
//     value, as in "{x: \"a\": b, y: c}", "{x: \"a\nb\": c}",
//     "{x: *q : b, y: c}", "{x: ? a : b, y: c}", and
//     "{x: !t\n\"a\": b, y: c}". The error says "a value of a flow
//     mapping cannot hold an implicit key" or "a value of a flow mapping
//     cannot hold an explicit key". Go-yaml reads each of these texts as a
//     nested mapping. It refuses a few of them only when a "}" stands right
//     of the inner key, as in "{x: \"a\": b}". The copy refuses a key in
//     the value the same way when the key of the entry holds only a tag or
//     an anchor, as in "{!t\n: \"a\": b, y: c}" and
//     "{? !t : \"a\": b, y: c}". It also refuses one when the key of the
//     entry is a flow collection, as in "{[x]: \"a\": b, y: c}", and when
//     the "?" of the entry has no node, as in "{? : \"a\": b, y: c}".
//     Go-yaml refuses the keys of these entries, so it does not read the
//     texts as nested mappings.
//   - The value of the single pair of a flow sequence cannot hold a key
//     either. The copy refuses a key there when the key of the pair is
//     a flow collection, as in "[[x]: \"a\": b]" and "[[x]: ? a : b]", or
//     a "?" without a node, as in "[? : \"a\": b]". The error binds at the
//     first token of the value and says "mapping value is not allowed in
//     this context", as the error of "[x: \"a\": b]" does. A "?" behind
//     properties keeps the refusal that names the properties, as in
//     "[[x]: !t\n? a : b]". Go-yaml refuses the keys of these pairs, so it
//     does not read the texts as nested mappings.
//   - The node of an explicit key that holds a scalar takes the path of
//     the key, as in "? a\n: v" and "{? a : v}". The nodes under its tags
//     and anchors, the name node of each anchor, and the comment group of
//     each of these nodes take that path too. So the scalar of
//     "m:\n  ? !t a # l\n  : v" and its comment take "$.m.a". The comment
//     after the anchor of "m:\n  ? &x # l\n    a\n  : v" takes "$.m.a"
//     too. A block scalar key takes the path of the key for its literal
//     node. The string inside that node keeps the path of the mapping.
//     Go-yaml gives the node of each of these keys, and each node under
//     its properties, the path of the mapping.
//   - The parse checks a key of a flow mapping that no ":" follows for
//     duplicates, as it checks a key with a ":". So the copy refuses
//     "{a, a}" and "{a: 1, a}" with `mapping key "a" already defined at
//     [1:2]`. Go-yaml skips that check, so it reads both texts as
//     {a: null}.
//   - The parse compares a flow collection key only with other flow
//     collection keys, in every mapping of the document. So the copy
//     reads "{[a]: 1, \"[a]\": 2}", "{? [a, b] : 1, \"[a, b]\": 2}", and
//     "{? {a: b} : 1, \"{a: b}\": 2}" as two keys each. A decode into a map
//     with string keys reads "[a]" and "\"[a]\"" under one name, and the
//     decoder refuses that pair. Each key keeps the path of its text, so
//     both keys of "{[a]: 1, \"[a]\": 2}" take "$.'[a]'". Go-yaml refuses
//     a flow collection key, as in "{? [a] : 1}", with `found an invalid
//     key for this map`.
//   - In a block mapping, a ":" that opens a later line must stand at the
//     column of the "?" of its explicit key, as in "? a\n: b". YAML puts
//     that ":" at the indent of the mapping. So the copy refuses a ":"
//     right of the "?", as in "? a\n  : b" and "? [a]\n  : b", with
//     "value is not allowed in this context". Go-yaml reads "? a\n  : b"
//     as {a: b}. It also reads "x:\n  ? a\n : b", where the ":" stands
//     left of the "?", as {x: {a: b}}, and the copy refuses that text too.
//   - The null of an explicit key without a value at the end of a
//     document follows the last token of the node of the key in the
//     token chain. So the chain keeps the content of a block scalar key,
//     as in "? |\n  a\n", and the anchor name and the scalar of a key with
//     properties, as in "? &x a\n" and "? !!str a\n". Go-yaml links the
//     null after the header of the block scalar, the anchor, or the tag.
//     So the rest of the node drops out of the chain, and out of the
//     text of the key that a decoder hands an unmarshaler.
//   - In a block mapping, the tags and the anchors of an explicit key on
//     the line of the "?", or on later lines right of its column, belong
//     to the node below them, as in "? !t\n  a\n: b", "? &x !t\n  a",
//     and "? \n  !t\n  a\n: b". Comment lines can stand between the
//     properties and the node. The node stands right of the "?". It can be
//     a scalar, a flow collection, a block sequence, as in
//     "? !!seq\n  - a\n: b", or a compact mapping, as in "? !t\n  a: b".
//     Go-yaml groups a tag only with a node on its own line, and an anchor
//     only with a scalar. So it reads "? !t\n  a" as {null: a} and
//     "? !t\n  \"a\"\n: b" as {null: {a: b}}, and it refuses
//     "? !t\n  a\n: b" and "? &x\n  a: b". YAML does not let an alias
//     carry a tag, so the copy refuses a tag above an alias, as in
//     "? !t\n  *y", which go-yaml reads as {null: *y}.
//   - The alias node of an alias key and its name node take the path of
//     the key, also under a tag, in a block or a flow mapping, and with
//     or without a ":". The comment group of the name node takes that
//     path too. The line comment after the alias sits on that group, so
//     the comment of "m:\n  ? *x # c\n  : a" and of
//     "m: {*x # c\n  : a, b: c}" takes "$.m.*x". Go-yaml gives the name
//     node the path of the mapping.
//   - The tags and the anchors of an explicit key of a block mapping also
//     belong to a compact mapping below them whose first key is a flow
//     collection, as in "? !t\n  [a]: b\n: c" and "? &x\n  [a]: b". The
//     properties stand on the line of the "?" or on later lines right of
//     its column, as for a compact mapping with a scalar first key.
//     Properties on the line of the collection belong to the collection,
//     so "? !t\n  &x [a]: b\n: c" tags the mapping and anchors [a].
//     Go-yaml refuses the ":" after the collection. The later lines of the
//     mapping follow the bullet on a flow collection as the first key of
//     a compact mapping in an explicit key. So the copy reads
//     "? !t\n  [a]: b\n  c: d\n: e" only from the tokens of
//     internal/yamlscan.
//   - A ":" right after the "{" or a "," of a flow mapping starts a pair
//     with an empty key, as in "{: b}" and "{a: b, : c}". So does a ":"
//     after the comment lines below them. The key takes a null at the position of
//     the ":". The value takes a null one column after the ":" when a ","
//     or the end of the mapping follows the ":", as in "{:}" and
//     "{a: b, :}". Go-yaml refuses such a ":" as a key without its node.
//   - A comment on the last line of a plain or quoted scalar on several
//     lines is the line comment of that scalar, as a comment on the line
//     of a scalar on one line is. So the copy gives the key "k m" of
//     "? k\n  m # d\n: 1" the comment "# d", and it reads "a\n b # c" as
//     the scalar "a b" with the comment "# c". Go-yaml reads such a
//     comment as one on a line of its own. It gives "# d" to the value 1,
//     and it refuses the root scalar with "value is not allowed in this
//     context". The content of a block scalar keeps the comment lines
//     below it.
//   - With comments, a comment line below an anchor without a value on the
//     line of its key or its "-" does not change the value of the anchor.
//     The anchor takes the deeper content below such a line, as it does
//     without the comment. So the copy reads "x:\n  a: &x\n# c\n    b: 1"
//     as {x: {a: {b: 1}}} with "# c" in the tree. Go-yaml compares the
//     column of the comment in place of the column of the content. A
//     comment left of the key or the "-" gives the anchor a null. Go-yaml
//     then refuses the content with "value is not allowed in this context"
//     or "non-map value is specified". The copy gives the anchor a null
//     below a comment line that closes the document, as in "a: &x\n# c".
//     Go-yaml takes that comment as the value of the anchor.
//   - With comments, comment lines can stand after the "[", the "{", or a
//     "," of a flow collection, before a "," or the closing bracket, and
//     between an explicit key or a flow collection key and its ":", as in
//     "[1\n# c\n, 2]", "{a: 1,\n# c\n}", and "{? a\n# c\n: 1}". The
//     parse reads each such text as the parse without comments does. The
//     lines before a ":" go to the value of the key as its head comment.
//     So do the lines below a key of only anchors and tags, as in
//     "{&x\n# c\n: 1}". The lines around a "," go to the entry after it as
//     its head comment, around the line comment of the ",". The lines
//     before the closing bracket become the foot comment of the
//     collection, at the path of its last value, or at the path of the
//     collection when it is empty.
//     So the comment maps file the comment of "{a: 1\n# c\n}" at $.a. In a
//     flow sequence, comment lines between a key and its ":" keep the
//     refusal of the parse without comments, as in "[a\n# c\n: b]" and
//     "[&x\n# c\n: b]". Go-yaml refuses each comment line before a "," or
//     a closing bracket, or where a flow mapping wants a key. It reads a
//     comment line before a ":" as the key of the ":", so it refuses some
//     of these texts and moves the tag of "[!!str\n# c\n: 1]" onto the
//     value.
//   - An anchor without a value at the end of a document anchors a null,
//     which sits one column after the start of the anchor. So the copy
//     reads "a: &x" as {a: null}, "- &x" as [null], and "&x" as null,
//     with the anchor x on the null. It reads the anchor before a "---"
//     header or a "..." marker the same way, as in "b: !t &x\n...". A tag
//     before the anchor tags the null. Go-yaml refuses the anchor at the
//     end of the tokens with "undefined anchor value". Before a "---" or a
//     "...", it refuses the anchor in some places with "could not find
//     anchor value". The copy refuses the anchor at or left of the column
//     of its key or its "-", as in "a:\n&x" and "-\n&x". It also refuses
//     the anchor there below a tag on the line of the key or the "-", as in
//     "a: !t\n&x" and "- !t\n&x". YAML reads such an anchor as the start
//     of an implicit key that spans lines.
//   - An anchor can follow a !!map, !!set, !!seq, or !!omap tag, as in
//     "!!map &x {a: b}" and "a: !!seq &x\n  - b". YAML takes the tag and
//     the anchor of a node in either order. The anchor holds the node that
//     the tag holds without it, and the tag holds the anchor, so the tree
//     keeps the order of the text. Comment lines can stand between the tag
//     and the anchor, and between the anchor and the collection. Without a
//     collection, the anchor holds a null, as the tag does, so the copy
//     reads "a: !!map &x" as {a: null}. Go-yaml wants the collection right
//     after such a tag. It refuses the anchor with "could not find map" or
//     "value is not allowed in this context", and it refuses a "&" without
//     a name the same way. The copy keeps that refusal for a "&" whose name
//     does not follow it on its line, as in "!!map & # c\n{a: b}". An
//     anchor on the line of a key below the tag holds the key, as in
//     "!!map\n&x a: b". The copy refuses a scalar, an alias, or a second
//     anchor on the line of the anchor, as in "a: !!map &x b". The refusal
//     names that node, as it does without the anchor.
//   - With comments, an anchor without a value anchors a null when only
//     comment lines follow it up to the end of its document. So the copy
//     reads "&x\n# c" as null and "? &x\n# c" as {null: null}. The
//     comment lines stay in the tree. The copy files the comment after a
//     root anchor as the comment of the document. It files the comment of
//     "  a:\n    &x\n# c" as the foot comment at $.a. Go-yaml takes the
//     first comment as the value of the anchor. It refuses the explicit
//     key of "? &x\n# c" with "could not find anchor value".
//   - A directive below an anchor without a value leaves the anchor a
//     null. The copy refuses the directive, as it does below a scalar or
//     a collection that no "..." ends. So when a "---" header follows
//     "&x\n%YAML 1.2", the copy refuses the directive with "value is not
//     allowed in this context". Go-yaml takes the directive as the value
//     of the anchor.
//   - With comments, the comment lines above a node join the comment lines
//     that the node already holds above its token. The node takes one
//     group with both, in the order of the text. For a mapping with values
//     and no comment of its own, the node is its first pair. So the first
//     pair of "v:\n  # h\n  {\n  # i\n  a: 1}" holds "# h" and "# i".
//     Go-yaml does not read a comment line where a flow mapping wants a
//     key. So it refuses that text with comments, with "could not find
//     flow map content".
//   - The duplicate-key check files each key under a path that quotes the
//     name of every key on it and escapes each quote inside. So a key
//     inside a value never takes the path of a key one level up. The copy
//     reads "\"a.b\": v\n\"'a\":\n  \"b'\": w" and
//     "\"a[0].b\": v\n\"'a\":\n- \"b'\": w" without a duplicate key.
//     Go-yaml files the keys under their node paths, where "b'" inside
//     the value of "'a" takes "$.'a.b'", the path of "a.b". So it refuses
//     both texts with `mapping key "b'" already defined at [1:1]`. Each key
//     keeps its node path, so "b'" keeps "$.'a.b'".
//   - With comments, a value that is not a block scalar keeps its line
//     comment after the comment lines above it, in one comment group, as
//     in "a:\n  # d\n  b # e\n". A tag keeps the comment on its line the
//     same way. A block sequence keeps the comment after its first "-",
//     and a flow collection keeps the comment after its opening bracket.
//     So the tree of "a:\n  # d\n  - # c\n    b" prints
//     "a:\n  # d\n  # c\n  - b". Go-yaml drops the line comment.
//   - With comments, the anchor of a node that starts on a later line
//     takes the comment after the anchor, in place of the name of the
//     anchor. It does so outside a flow collection, when the node prints
//     on the line of the anchor. So the tree of "a: &x # l\n  1" prints
//     "a: &x 1", and the tree of "a: &x # l\n  |\n  x" prints
//     "a: &x |\n  x". Go-yaml writes the comment of the name between the
//     name and the node, as in "a: &x # l 1". The comment then takes the
//     node, so the text reads the anchor without its node. A block scalar
//     loses its header, and its content reads as a plain scalar. Go-yaml
//     does not write the comment of an anchor. A block collection and a
//     node without text, such as an implicit null, keep the comment on
//     the name. Go-yaml writes nothing after the name on its line for
//     them.
//
// # Sync
//
// To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml.
//  2. Require the new commit of go-yaml in go.mod. The copies of go-yaml's
//     scanner in internal/yamlscan, of its decoder in internal/yamldecode,
//     and of its encoder in internal/yamlencode build on the same module,
//     so sync those copies too.
//  3. Run sync.sh with the path of the clone, and fix each diff that does not
//     apply. The script copies the files and ports the tests before it
//     applies the diffs.
//  4. Run the tests of this package. The corpus test parses each input of
//     the corpus of internal/yamlscan with the copy and with go-yaml's
//     parser. It finds the same tree and the same error on each input, from
//     the tokens of go-yaml's lexer and from those of internal/yamlscan.
//     The inputs of patchedInputs in the test are the exception. For each
//     of them, the map names the patch that changes its reading and the
//     readings that differ. Those are every reading, only those of the
//     tokens of internal/yamlscan, only those of the tokens of go-yaml's
//     lexer, only those that keep comments, or only those that drop
//     comments. The
//     test expects the two parses to differ in those readings, so an entry
//     that a sync makes stale fails the test.
package yamlparse
