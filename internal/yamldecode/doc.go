// Package yamldecode is a copy of the decoder of go-yaml, which every
// decode of niceyaml runs.
//
// The copy holds go-yaml's decode.go, context.go, struct.go, and
// internal/format at the commit that UPSTREAM_COMMIT names. The sync.sh
// script copies them from a checkout of go-yaml at that commit. It
// rewrites the package clause and the import paths of go-yaml's internal
// packages. It ports go-yaml's decoder and fuzz tests. It also points the
// import of go-yaml's parser at the copy of that parser in
// internal/yamlparse. So a decode of text parses it with that copy. The
// copy builds on the go-yaml module that go.mod requires for the ast and
// token packages. So the commit of the copy must match the version that
// go.mod requires. LICENSE holds the license of go-yaml.
//
// Each diff under patches holds the fixes of one area. The fixes repair
// defects of go-yaml's decoder or add features that niceyaml reads its
// errors with. The sync.sh script applies the diffs in the order of their
// numbers after it copies the files. A change to a copied file goes into
// the diff of its area, so the next sync keeps it. With the diffs, the
// copy differs from go-yaml as follows:
//
//   - A decode of text parses it with the ParseBytes of
//     internal/yamlparse. That function reads the tokens of the scanner of
//     internal/yamlscan and not those of go-yaml's lexer. So the decoder
//     reads a text as the parse of a Source reads it, as the readings of
//     internal/yamlparse list, apart from a byte order mark at the start
//     of the text. The Source drops that mark, and the decoder keeps it,
//     as go-yaml does. It reads "? <<\n: {a: 1}" as a merge of {a: 1} and
//     "[ \"a\":b ]" as [{a: b}], and it refuses "[-]" and "a: \"x\"#c", as
//     YAML does. The error of a fault in a quoted scalar or a tag names
//     the start of that token. The snippet of a syntax error shows the
//     empty line after a line break that ends the input, as in "   4 | ".
//   - The text that the decoder hands an unmarshaler ends where the last
//     node of the input ends, as in go-yaml. The scanner gives the blanks
//     and the line breaks that end the input to the last token. The
//     decoder leaves them out of the text of that token. The content of a
//     block scalar and a comment keep them.
//   - A struct that holds a map inline does not make a decode under
//     [DisallowUnknownField] panic, and the map takes every key.
//   - An integer under a !!int tag decodes into each integer type, and a
//     value under the tag that does not spell an integer fails.
//   - An alias inside the anchor that it names reads as null, in a typed
//     target and in the text that the decoder hands an unmarshaler. A `<<`
//     merge of such an alias, alone or in a sequence, fails with a
//     [MergeLoopError], where go-yaml does not find the anchor.
//   - The decoder checks its context as it reads, and [AliasBudget] bounds
//     what it reads through aliases. The budget bounds the nodes that the
//     decoder reads below aliases, and the bytes and the levels of the
//     text that it writes for aliases. The formatter weighs the text of an
//     alias with the indent of the alias before it builds that text. So an
//     alias far right in its line does not build text past the bound. A
//     decode past the text bound or the depth bound fails with an
//     [*AliasBudgetError] at the outermost alias whose text passed the
//     bound. That error comes back alone, also under [CollectErrors].
//   - The error of a value that decodes itself comes back in an
//     [UnmarshalerError] with the node of that value. The error of the
//     unmarshaler stays as the unmarshaler returned it, with the field
//     that a TypeError in it names. An unmarshaler can return an error of
//     its callback unchanged, and that error stays where the decoder found
//     it.
//   - A nil pointer below the target gets a value, and a pointer that
//     holds a value decodes from that value.
//   - A pointer type that never ends in a type that is not a pointer fails
//     with a TypeError.
//   - A pointer target at an alias to a null becomes nil.
//   - The formatter reads the tokens of a parse once for each decoder.
//   - An alias without an anchor under a merge key, or at a mapping or a
//     sequence of a typed target, fails with a [MissingAnchorError].
//   - An alias with a comment after its name finds its anchor.
//   - With [ResolveAlias], each alias reads the node that a function binds
//     it to, and the decoder holds each anchor by its node. An alias
//     inside the anchor that it reads reads as null, even where the
//     decoder has not read that anchor before. The decoder reads the
//     entries that a merge brings in inside the anchor of their alias,
//     also in a sequence or in a sequence that an alias reads. So the rule
//     holds in those entries too. A merge of such an alias fails with a
//     [MergeLoopError]. Under a merge, a resolver from [ResolveMergeAlias]
//     binds each alias that the decoder enters. So an alias that the
//     resolver from ResolveAlias binds to a null still closes the loop
//     when the merge resolver binds it to its anchor. The decoder keeps
//     the value of an anchor that an alias reads into an any value. Each
//     later alias takes that value. A read from another place can give
//     another value. So the decoder does not keep the value of a read in
//     which such an alias read as null. An inline alias field reads an
//     anchor that the decoder has not read.
//   - A pointer to a node type of the go-yaml ast package points to the
//     node of the document, also where the node sits under an anchor or a
//     tag. It does not point to a copy.
//   - The decoder names the unknown fields of a mapping in the order of
//     the document, so a decode that returns one names the first. It
//     builds the mapping of an inline field in that order too. So it reads
//     the entries, and finds their errors, in the same order at every
//     decode.
//   - With [CollectErrors], a decode goes on past each error and returns
//     every error it finds, as an [Errors] in the order of the document. A
//     map still stops at the error of a key or of a `<<` merge key. Each
//     error comes in a [PathError] with the path on which the decoder read
//     its value. So a value that several aliases read gives one error for
//     each alias. The path names a key with an anchor or a tag by its
//     text. It names an alias key by the text of the node of its anchor.
//   - With [ReportUnknownField], a decode hands each unknown field to a
//     function in place of returning its error. It hands on the fields
//     that the decoder finds in the anchor of each alias that takes the
//     value of that anchor. It drops the fields of a failed call of the
//     callback of an unmarshaler, unless the unmarshaler returns the error
//     of that call as it is.
//   - With [StartValue], the decoder starts each value that it creates
//     from the value that a function gives its type. Go-yaml starts it
//     from zero. An alias takes the value of its anchor only where its
//     place starts from the value that the place of the anchor started
//     from. A field of an inline struct that the struct that holds it
//     names too keeps the value that it started from. Go-yaml sets such a
//     field to zero.
//   - A resolver from [ResolveAlias] can bind an alias to an anchor of
//     another parse. The text that the decoder hands an unmarshaler holds
//     such an alias written out as the value of that anchor. The space and
//     the line breaks that end the other parse stay out of the text.
//   - With [AllowUnknownField], a decode accepts each unknown field that a
//     function allows by the node of its key. The decode does not fail for
//     such a field, and it does not report one.
//   - The text that the decoder hands an unmarshaler writes each alias
//     inside a flow collection as its anchor in flow style. So the text
//     reads as the same value. A block collection of the anchor becomes a
//     flow collection. A string whose text reads as another value inside a
//     flow collection becomes a double-quoted string. The text leaves out
//     the comments that the nodes of the anchor hold, other than the line
//     comment of a tag and of the name of an anchor. The text writes an
//     anchor in flow style inside a flow collection and in a key. There,
//     an empty node under a tag that reads it as null, such as `!!map`,
//     `!!set`, or a local tag, becomes `null` without the tag, also below
//     an anchor. A flow collection refuses `!!map null` and `!!set null`,
//     and it reads `!t null` as the string "null". The anchor and the line
//     comment of the tag stay, and the comments keep their document order.
//     An empty node under `!!null` keeps its tag, as in `!!null null`.
//   - The text that the decoder hands an unmarshaler holds the whole key
//     of each mapping entry. Go-yaml writes only the first token of the
//     key, such as the `*` of an alias or the `&` of an anchor. It writes
//     a key that is an alias as its anchor in flow style on one line,
//     because an implicit key sits on one line. Under the `?` of an
//     explicit key in a block mapping, the colon after such an alias stays
//     on the line where the document puts it.
//   - Some aliases, such as an alias to a block scalar, have text that
//     ends its line. The text that the decoder hands an unmarshaler leaves
//     out the line breaks and the blank lines after such an alias. So a
//     block scalar with keep chomping keeps its value.
//   - An alias in a typed target or under a merge key reads its anchor. An
//     alias that the anchor holds then reads inside that anchor. An anchor
//     can hold an alias of its own name, or an alias that leads back to
//     it, under a tag. An alias of such an anchor still reads as null in a
//     typed target. A merge of such an alias fails with a
//     [MergeLoopError]. Go-yaml follows those aliases until the decode
//     fails with exceeded max depth. A tag on the way to the alias that
//     reads a null as another value, such as "!!str", still applies to a
//     scalar, or to a pointer to one. So a "!!str" tag gives the empty
//     string there. Only maps, structs, slices, and arrays, and pointers
//     to them, read an alias under such a tag as null. Any other tag, such
//     as a local tag or "!!null", keeps the null. So when no tag on the
//     way reads a null as another value, every target reads the alias as
//     null. An alias that reads as null sets a pointer to nil. A pointer
//     to a type that decodes itself is the exception, because that type
//     reads the text of the null. That text keeps a secondary scalar tag
//     such as "!!str" and leaves out a local tag. A pointer to an AST node
//     type or to the [github.com/goccy/go-yaml/ast.Node] interface is
//     another exception, because it points to the node. The null leaves a
//     value that is not a pointer or an interface at its start, as a null
//     does. Unless a custom unmarshaler decodes it, a [time.Time] reads
//     the alias as a struct does, and a [time.Duration] reads it as an
//     integer does.
//   - A `<<` merge key reads its keys in the order of YAML's merge spec. A
//     key of the mapping that holds the merge key wins over a key that the
//     merge brings in, wherever the mapping writes it. A key of an earlier
//     mapping of a merge sequence wins over a key of a later one. A key of
//     an earlier merge key of the mapping wins the same way. Go-yaml sets
//     the entries in the order of the text, so the later entry wins there.
//     An ordered map holds a key that a merge brings in once, at the first
//     place that sets it, with the value of the entry that wins. A merged
//     mapping that repeats a key, as AllowDuplicateMapKey allows, gives an
//     item for each of its entries. An entry of a mapping that wins over
//     that source takes the place of the first such item and drops the
//     others.
//   - A key that a Go map cannot hold, such as a sequence or a mapping in
//     a map of interface keys, fails with a syntax error at the key.
//     Go-yaml panics on such a key.
//   - A struct reads a `<<` merge key that holds a sequence of mappings,
//     or an alias to such a sequence, as the other targets do. It takes
//     the keys of each mapping in the order of the merge spec. The
//     mappings of the sequence make one merged mapping, so a key that two
//     of them set is not a duplicate key. Go-yaml refuses the sequence in
//     a struct.
//   - The text that the decoder hands an unmarshaler writes a colon on the
//     line after each explicit key of a block mapping that the document
//     writes without a colon. A colon on the line of the key turns the key
//     into a mapping. The next entry starts on a line of its own. Go-yaml
//     writes the next key right after the colon, so that key reads with a
//     colon in front of it. Go-yaml's lexer leaves out the line break and
//     the indent before the `?` of a next explicit key after some keys,
//     such as an anchor, a quoted scalar, or a flow collection. The text
//     writes them after the colon line, so "v:\n  ? &x\n  ? b\n" gives v
//     the text "? &x\n:\n? b\n:". After a comment, the lexer also leaves
//     the indent of a `?` out of the text of every token, also when its
//     key has a colon. A `?` at column 0 then reads as a key of an outer
//     mapping. The text writes that indent in a block mapping, so "v:\n  -
//     ? a # c\n    ? b\n" gives v the text "- ? a \n  :\n  ? b\n  :". The
//     comment after the key stays on the line of the key, and a key
//     without a node writes "? null". Go-yaml writes "null" on a line of
//     its own there.
//   - The text that the decoder hands an unmarshaler keeps the place of
//     the `?` that starts a block mapping. Go-yaml's lexer leaves out the
//     blanks and the line break before that `?`. So go-yaml writes the `?`
//     right after the colon, the anchor, or the dash before the mapping,
//     as in "w:? a", and after a tag it writes the `?` at column 0. A `?`
//     below the token before it starts a line of its own at its indent, so
//     the text of v in "v:\n  w:\n    ? a\n    ? b\n" is "w:\n  ?
//     a\n  :\n  ? b\n  :". A `?` on the line of a colon keeps a space for
//     each column after the colon, as in ": ? b". A tab after the colon
//     counts as one column, so ":\t? b" gives ": ? b".
//   - The parser reads a node after a tag on the line of the `?` as the
//     value of a pair without a colon. The text that the decoder hands an
//     unmarshaler keeps a block mapping or a block sequence there on its
//     lines below the colon. It writes any other value after the colon on
//     its line. A tag or an anchor of an implicit null there writes "null"
//     after it.
//   - The text that the decoder hands an unmarshaler writes "? null" for
//     an explicit key without a node, in a block mapping and in a flow
//     collection. It writes the colon after such a key on a line of its
//     own. Go-yaml writes the `?` and the colon on one line, as in "?: 1",
//     which reads as the key "?". The text writes the anchors and the tags
//     of such a key in a block mapping of the document as they stand,
//     without "null". It does so when they stand on the line of its `?` or
//     on later lines right of its column, as in "? !t &x\n: b" and "?
//     !t\n  &x\n: b". It keeps each comment between them on its line, as
//     in "? !t # c\n  &x\n: b" and "? !t\n  # c\n  &x\n: b". The parser
//     reads such properties on a null key, and go-yaml refuses that text.
//     The decoder reads a key under a string tag as "", so the text writes
//     `""` after its anchor, as in "? &x \"\"\n: b" for "? &x !!str\n: b".
//     The text writes "null" after an anchor of any other such key, as in
//     "? &x null\n: b" for the entry of "[? &x : b]", so go-yaml reads
//     that text too. A comment on the line of the `?` stays on the line of
//     the key, as in "? # c\n  &x\n: b", and a comment after the colon
//     stays after the colon.
//   - The text that the decoder hands an unmarshaler keeps the colon after
//     each explicit key of a block mapping on the line where the document
//     puts it. Go-yaml writes the colon right after a key that is a flow
//     collection or a quoted scalar, as in "? [a]: 1" and "? 'a': 1". The
//     parser reads each of them as an explicit key that holds a mapping,
//     {[a]: 1} and {a: 1}.
//   - An entry of an anchor adds that anchor to the anchors that the
//     decoder has entered. Go-yaml copies the whole set at each entry. The
//     copy enters an anchor at each `<<` merge of an alias. So with
//     go-yaml's copies, a chain of n merge keys takes time and memory that
//     grow with the cube of n.
//   - The text that the decoder hands an unmarshaler writes "null" after
//     an anchor without a node and before the comment of the anchor.
//     Go-yaml writes that "null" after the comment. The "null" then starts
//     the next line, and the next entry reads with "null" in front of it.
//     In a parse without comments, go-yaml leaves out the "null" until an
//     unmarshaler of the null reads it. The text keeps the "null" for an
//     anchor alone at the end of a block collection too.
//   - The text that the decoder hands an unmarshaler writes "null" before
//     the comment after the colon of an explicit key without a value.
//     Go-yaml writes that "null" after the comment. The "null" then starts
//     the next line, and the next entry reads with "null" in front of it.
//   - A decode into a typed map writes the entries that a `<<` merge key
//     brings in straight into the map of the mapping that holds the merge
//     key. A decode into a struct writes the nodes of those entries
//     straight into the map of nodes that it reads the fields from. A
//     decode into a MapSlice writes the items of those entries straight
//     into the MapSlice of the mapping. Go-yaml decodes each merged
//     mapping into a map or a MapSlice of its own and copies it into the
//     map or the MapSlice of the mapping. A merged mapping that merges
//     another mapping copies the map or the MapSlice of that mapping in
//     turn. So with go-yaml, a chain of n merge keys takes time and memory
//     that grow with the cube of n.
//   - The text that the decoder hands an unmarshaler for a sequence or a
//     mapping takes time and memory that grow in step with the count of
//     its entries. Go-yaml copies the text that it wrote before each entry
//     of a sequence or a mapping when it adds the entry. So with go-yaml,
//     the text of a collection of n entries takes time and memory that
//     grow with the square of n.
//   - Only a key that two entries of one mapping give is a duplicate key.
//     A key that a `<<` merge key brings in is not a duplicate of a key of
//     the mapping that holds the merge key. It is not a duplicate of a key
//     of another mapping of the merge either. So a struct and a MapSlice
//     take such a key when the decoder refuses duplicate keys, as a map
//     does. Go-yaml refuses a key that the mapping and its merge key both
//     set, in a struct and in a MapSlice. In a MapSlice, it also refuses a
//     key that two mappings of a merge sequence set.
//   - A null under an anchor or a tag reads as a null does. So does an
//     alias or an anchor that leads to a null through other anchors and
//     aliases. An explicit key reads as a null when its node after the "?"
//     does. The null sets a pointer to nil and leaves any other value at
//     its start. Go-yaml refuses such a null in a struct, a map, or an
//     integer, and in a pointer to one of those. It points a pointer to
//     any other type, such as a string or a slice, at a zero value. A tag
//     that reads a null as another value, such as "!!str", still gives
//     that value to a scalar. A struct, a map, a slice, or an array still
//     reads a null under such a tag as a null. A written null under
//     "!!str", as in "!!str ~", is the exception. It reads as its text for
//     every target, so such a target refuses it as it refuses the empty
//     string under the tag. A type that decodes itself reads the text of
//     the null. A [time.Time] or a [time.Duration] reads the null as a
//     null, unless a custom unmarshaler decodes it. An alias on the way
//     reads the last anchor of its name before it. [Decoder.ReadsNull]
//     reports whether a decode reads a node as a null.
//     [Decoder.DecodesKeyItself] reports whether a decode of a map reads a
//     key of a type through its unmarshaler.
//   - The text that the decoder hands an unmarshaler writes a value for a
//     tag without content in a flow collection. After a tag such as
//     "!!null" or "!!str", it writes the default value of the tag, such as
//     `null` or `""`. It writes that value in the text of the whole
//     collection. Outside an implicit key, the text of the entry alone
//     holds the value too, even after an anchor before the tag. So the
//     entry of "[&y !!str, 1]" has the text "!!str \"\"", and the entry of
//     "[? !!str : 1]" has the text "? !!str \"\"\n: 1". Go-yaml writes
//     "!!str" alone. A decode refuses a converting tag without content,
//     such as "!!int", so the decoder does not hand such a tag to an
//     unmarshaler. The text of the collection holds "null" in place of a
//     custom tag, "!!map", or "!!set". Go-yaml refuses every tag without
//     content right before `]` or `}`. Before `,`, and before `]` or `}`
//     after spaces or a line break, it refuses such a tag other than
//     "!!seq" or "!!omap". Before `,`, it also accepts a secondary scalar
//     tag. It reads a scalar under a custom tag as a string.
//   - The text that the decoder hands an unmarshaler writes `[]` after a
//     "!!seq" or "!!omap" tag without content. In a flow collection or
//     before the next key of a block mapping, the parser reads such a tag
//     as an empty sequence. Go-yaml writes the tag alone. Go-yaml and the
//     copy read the tag alone as a null. Go-yaml reads the text with `[]`
//     as an empty sequence in a value. It refuses the text in a key, as it
//     refuses every sequence key. A space takes the place of each tab
//     after the tag, because the parser copy refuses a tab between `[]`
//     and the colon of a key.
//   - The text that the decoder hands an unmarshaler leaves out a tag
//     other than a secondary scalar tag before an anchor without content.
//     It writes "null" after the anchor. The decoder reads "[!t &x ]" as
//     [null], so the text of the entry is "&x null". With an explicit key,
//     as in "[? !t &x : b]" and "[? !!map &x : b]", the text of the entry
//     is "? &x null\n: b". The scanner copy in internal/yamlscan types the
//     scalar after a tag and an anchor by the tag. So it reads "!t &x
//     null" as the string "null". The flow text of an alias leaves out
//     such a tag too, so "[!t &x , *x]" gives "[&x null , &x null]". The
//     text also leaves out a tag after the anchor of an explicit key
//     without a node, so the text of the entry of "[? &x !t : b]" is "? &x
//     null\n: b".
//   - A flow collection can hold an anchor without content after a
//     secondary scalar tag, as in `[!!str &x ]`. The text that the decoder
//     hands an unmarshaler writes the default value of the tag, such as
//     `null` or `""`, after that anchor. It writes the value in the text
//     of the whole collection and in the text of the entry alone. The
//     parser copy gives such an anchor that default value, but go-yaml's
//     parser refuses the collection. Go-yaml's formatter does not write
//     any text for the value, so the text ends at the anchor name. A
//     decode of that text fails with undefined anchor value, or reads an
//     explicit key as another key. After a comment on the anchor name, the
//     formatter writes a `null` value on the next line. When the text
//     holds another comment, it joins that value to the anchor name, as in
//     `&xnull`.
//   - The text that the decoder hands an unmarshaler for an alias of such
//     an anchor inside a block collection keeps the blank before the
//     alias. So "m: [!!null &x ]\nv:\n  k: *x\n" gives v the text "k: &x
//     !!null null". Go-yaml reads the alias without its tag, and the token
//     of the default value does not hold a blank ahead of it. So go-yaml's
//     formatter joins the value to the colon or the dash, as in "k:null".
//     Go-yaml and this decoder read that text as a string.
//   - The text that the decoder hands an unmarshaler writes a space in
//     place of each tab after the name of an anchor. Go-yaml reads a tab
//     after an anchor name, and the text after the tab, into the name.
//   - The text that the decoder hands an unmarshaler writes a space in
//     place of each tab after a tag. Go-yaml reads a tab after a tag, and
//     the text after the tab, into the tag. So it reads "!!str\tb" as a
//     null, and it refuses "[!!str\tb]". The tags of a block key that the
//     text writes without "null" after its anchor keep the tab. Go-yaml
//     refuses "? !t &x", but it reads "? !t\t&x" as a tag on a null key.
//   - The text that the decoder hands an unmarshaler writes a
//     double-quoted scalar that holds a tab between its quotes with Go's
//     quoting of its value. So the text writes the tab as the escape of a
//     backslash and a "t". Go-yaml skips one rune after the scalar for
//     each tab that more text follows on its line. So it refuses
//     "[\"x\ty\"]", because it skips the "]".
//   - The text that the decoder hands an unmarshaler writes a plain scalar
//     whose text holds a tab with Go's quoting of its value, in any
//     context. So "k: 1\t2" gives "k: \"1\\t2\"". Go-yaml's lexer leaves a
//     tab inside a plain scalar out of its value. So it reads "k: a\tb" as
//     {k: "ab"} and "k: 1\t2" as {k: 12}. The parser copy keeps the tab,
//     as YAML does.
//   - The text that the decoder hands an unmarshaler writes a space for
//     each tab of the blanks right after the closing quote of a quoted
//     scalar. So "{\"ab\"\t: 1}" gives "{\"ab\" : 1}", "{'a'\t: 1}" gives
//     "{'a' : 1}", and "{\"a\tb\"\t: 1}" gives "{\"a\\tb\" : 1}". The
//     scanner gives those blanks to the scalar. Go-yaml refuses a tab
//     between a quoted key and its colon. It reads the tab after
//     "\"a\tb\"" only because it skips one rune for the tab between the
//     quotes.
//   - The text that the decoder hands an unmarshaler writes the value of
//     an anchor at the place and the indent of its alias. A value whose
//     text starts with a line break, as a block mapping or a block
//     sequence does, keeps that start. Go-yaml leaves out the line breaks
//     and the indent before the alias. So an alias on the line after a
//     dash or a colon with a line comment starts its value at the start of
//     the line, left of the entries of its collection. The text then does
//     not parse.
//   - [Decoder.ReadsNull] also reports an alias inside the anchor that it
//     names as a null for a pointer type, as the decoder reads it there. A
//     pointer to a type that decodes itself, or to the
//     [github.com/goccy/go-yaml/ast.Node] interface, does not count. It
//     reports such an alias as a null for a value that is not a pointer
//     too, except an [github.com/goccy/go-yaml/ast.Node] or a type that
//     decodes itself. The root decode of niceyaml asks it whether a root
//     reads as null.
//   - An explicit key can hold an anchor that ends the line of its `?`.
//     The text that the decoder hands an unmarshaler writes that anchor,
//     and a tag after it, on the line of the node of the key. Go-yaml
//     groups an anchor only with a scalar on its line, so it refuses an
//     anchor that stands above its node. A key without a node writes the
//     anchor on the line of a tag after it, because the tag stands in for
//     the node. The lines that held the anchor and the tag stay in the
//     text with their comments. A block collection starts its own line, so
//     the anchor and the tag stay above it, as in "? &x !!map\n  ? a\n  :
//     b\n: c" for "v:\n  ? &x !!map\n    ? a\n    : b\n  : c". The parser
//     refuses the collection on the line of the props, as in "? \n  &x
//     !!map ? a".
//   - The text that the decoder hands an unmarshaler writes "null" and a
//     space before the line comment of an implicit key in a flow mapping
//     that the document writes without a colon. It writes that comment
//     once. Go-yaml writes "null" right before the copy of the comment
//     that the parser gives the null. A plain key keeps the space before
//     the "#" in its own text, so the value reads as the string "null# c".
//     A key that holds an anchor and a tag without content gets the same
//     text. So "v: {&x !!str # c\n  }" gives "v: {&x !!str \"\" : null #
//     c\n  }". The text writes a blank between "null" and the copy of the
//     comment that the parser gives the null. A key that holds a tag and
//     then an anchor without content, or only such an anchor, gets the
//     same text. So "v: {!!str &x # c\n  }" gives "v: {&x !!str \"\" :
//     null # c\n  }", and "v: {&x # c\n  }" gives "v: {&x null : null #
//     c\n  }". After a "!!seq" or "!!omap" tag, the key writes "[]", so
//     "v: {!!seq &x # c\n  }" gives "v: {&x !!seq [] : null # c\n  }". The
//     parser gives the comment of such a key to the name of the anchor,
//     and it gives the null no copy. Go-yaml writes the colon and the null
//     after that comment. On the line of the key, they then read as part
//     of the comment, as in "v: {&x !!str \"\" # c : null  }". With the
//     line break of the key, the colon starts the next line at column 0.
//     Under a block node, a reader that checks the indent of a flow
//     collection refuses that line.
//   - A pointer target becomes nil at a node that reads as a null through
//     its anchors, aliases, and tags. Examples are a chain of several
//     aliases and an alias of a tagged null. The root of a decode follows
//     the same rule as a node below the root. A pointer to a node type
//     still points to the node.
//   - The text that the decoder hands an unmarshaler writes ": null"
//     before the line comment of an explicit key in a flow collection that
//     the document writes without a colon. It writes that comment once.
//     Go-yaml writes "null" after the colon and then the copy of the
//     comment that the parser gives the null. It does not write a space
//     before the "#", so the value reads as the string "null# c". When
//     go-yaml writes the whole key, the colon also starts the line after
//     the comment. The parser refuses a value after such a colon when the
//     flow collection sits under a block collection. A key that holds a
//     tag and then an anchor without content, as in "[? !!str &x # c\n ]",
//     gets the same text. The parser gives its comment to the name of the
//     anchor. The text of the key ends with that comment, so a colon and a
//     null after the key follow the "#" on its line. A key that holds only
//     an anchor, as in "[? &x # c\n  ]", or only the "?", gets "null"
//     before the colon, as in "[{? &x null: null # c\n  }]". Go-yaml
//     writes the colon on the line after the comment.
//   - The text that the decoder hands an unmarshaler lowers each comment
//     line after an alias whose text ends its line to the indent of the
//     alias. The line then does not read as the content of a block scalar
//     that ends the anchor's text. Go-yaml keeps the indent of the comment
//     line. A line at or past the indent of the scalar's content then
//     reads into the value of the scalar.
//   - An alias key of a scalar anchor decodes into a map of interface
//     keys, such as map[any]int, as a plain key does. The key holds the
//     value that the decoder kept for the anchor. Go-yaml fails with
//     `cannot convert "string" type to "interface" type` after it has kept
//     the value of the anchor. Its key has the type of the kept value,
//     such as string, and the map checks the key for the kind of the
//     interface.
//   - The text that the decoder hands an unmarshaler starts with the %TAG
//     lines of its document and a "---" line. So each tag in the text
//     reads as the document reads it. [Decoder.Decode] reads the %TAG
//     lines of each document of its stream, and [Directives] gives them
//     for a decode of a node. Go-yaml leaves the directives out of the
//     text. A tag such as "!!int" under "%TAG !! tag:a,2000:" then reads
//     as the core tag in that text. The text leaves out a "%TAG !!" line
//     with the prefix "tag:yaml.org,2002:", which the parser reads as no
//     directive. Go-yaml reads the token after every tag as a string under
//     any "%TAG !!" line. So under that line it reads "a: !!int 1" as {a:
//     "1"}.
//   - With [TagText], the text that the decoder hands an unmarshaler
//     writes each tag token in the form that a function returns for it. An
//     alias can read a node of a reference document, whose %TAG directives
//     the text does not hold. The function can then write each tag of that
//     node in its verbatim form. So the tag reads in the text as that
//     document reads it. When that document gives "!e!" the prefix
//     "tag:x,2000:", "!e!x" becomes "!<tag:x,2000:x>". Go-yaml refuses
//     such a text inside a flow collection, as in "[!<tag:x,2000:x> 1]",
//     because its scanner ends a tag at a "," there, also inside the "<>"
//     of a verbatim tag. Outside a flow collection, go-yaml reads the
//     verbatim tag as a local tag. The text writes the shorthand of a
//     verbatim core tag that the function returns, as it does for a
//     verbatim core tag of the decoded document. So a "[!e!int 1]" of a
//     reference document that declares "%TAG !e! tag:yaml.org,2002:" gives
//     "[!!int 1]", and "a: !e!int 1" gives "a: !!int 1". When the %TAG
//     lines of the text declare "!!", the tag keeps its verbatim form.
//     Inside a flow collection, a verbatim tag outside the core schema
//     with a "," takes the shorthand of a handle that the text declares,
//     as such a tag of the decoded document does. So "[!e!x 1]" gives
//     "%TAG !t1! tag:x," and "---", then "[!t1!2000:x 1]". The function
//     can write a string tag without content in verbatim form inside a
//     flow collection. The text then writes `""` in place of the tag, as
//     it does for a verbatim string tag of the decoded document. So a
//     "[!!str]" of the reference document gives "[\"\"]" under "%TAG !!
//     tag:a,2000:".
//   - The parse of the text that the decoder hands an UnmarshalText method
//     reads a tag whose named handle the %TAG directives of the text do
//     not declare, as go-yaml reads it. The parse of the YAML that the
//     decoder converts to JSON for an UnmarshalJSON method reads such a
//     tag too. Every other parse of the decoder refuses such a tag. The
//     text can lack the directive of the document of its node. Examples
//     are a node of a reference document that an alias reads and a decode
//     of a node without [Directives].
//   - The text that the decoder hands an unmarshaler writes the comment
//     lines above a flow mapping before its opening brace. Go-yaml writes
//     them after the brace, before the first key, so the key starts a line
//     at column 0.
//   - The text that the decoder hands an unmarshaler writes the comment
//     after the opening bracket of a flow collection right after that
//     bracket. Go-yaml writes it after the closing bracket, with its line
//     break. In another flow collection, the next "]", "}", or "," then
//     starts a line at column 0. The decoder writes the comment lines that
//     a flow collection keeps in its own comment group before its opening
//     bracket. Go-yaml writes them after the closing bracket. A flow
//     sequence keeps the comment lines above it in that group. A flow
//     mapping keeps them when it has no values or has a comment of its
//     own.
//   - A number or a boolean under "!!str" reads as the text that the
//     document writes, also under an anchor after the tag. So "!!str 0x1"
//     reads as "0x1" and "!!str True" as "True", as a value, a key, or a
//     root. A numeric target reads that text as it reads a quoted string.
//     Go-yaml reads the value that the parser resolved, such as "1" and
//     "true". So the text that the decoder hands an unmarshaler writes
//     such a scalar double-quoted when its text differs from the string of
//     that value, as in "!!str \"0x1\"".
//   - A written null under "!!str" reads as the text that the document
//     writes, as YAML reads it, also under an anchor on either side of the
//     tag. So "!!str ~" reads as "~" and "!!str Null" as "Null", as a
//     value, a key, or a root. An alias of the anchor reads the same. A
//     map, a struct, a slice, or an array refuses such a null as a string,
//     with "string was used where mapping is expected" or its sequence
//     form. A null that the document leaves out under the tag, as in "k:
//     !!str", still reads as "". Such a target still reads it as a null. A
//     tag on an alias of a null, which YAML refuses, keeps that reading
//     too. Go-yaml reads every null under "!!str" as "". The text that the
//     decoder hands an unmarshaler writes a "!!str" tag on an alias of
//     such a null as the text double-quoted. An example is "c: !!str
//     \"~\"" after "x: &x !!str ~".
//   - A `<<` merge of an alias charges [AliasBudget] for each entry of the
//     mapping of its anchor, whatever the order of the anchor and a tag on
//     that mapping. So "&k !t" costs as much as "!t &k" and as an anchor
//     without a tag.
//   - A value under a "!!float" or a "!!timestamp" tag fails when it does
//     not convert. Text that is not a time fails in a [time.Time] too. A
//     null or an empty node under such a tag fails too. The error is a
//     [*github.com/goccy/go-yaml.TypeError], as under "!!int". A number
//     out of the range of a float64 still reads as an infinity. Go-yaml
//     reads 0 and the zero time. A quoted number under "!!float" reads as
//     the same number written plain, as under "!!int". So "0x10" reads as
//     16 and "012" as the octal 10, and go-yaml reads 0 and 12. A quoted
//     ".inf" or ".nan" reads as an infinity or a NaN, and go-yaml reads 0.
//   - A null or an empty node under a "!!binary" tag reads as empty bytes,
//     the value of the empty base64 text, as an empty node under "!!str"
//     reads as "". So "a: !!binary" reads as {a: []byte{}}, as "{a:
//     !!binary }" does. Go-yaml refuses the null with `cannot convert
//     "<nil>" to string`. A mapping or a sequence under the tag still
//     fails.
//   - The text that the decoder hands an unmarshaler writes a comment
//     between two entries of a flow collection where the document puts it.
//     The parser gives such a comment to a node of the later entry, such
//     as the value of a pair or the node of a sequence entry. Go-yaml
//     writes the comment after the text of that node. So the line break of
//     the comment puts the closing bracket of the collection at column 0.
//     The parser refuses that text when the collection sits under a block
//     node.
//   - The text that the decoder hands an unmarshaler writes the line
//     comment after the last "," of a flow collection before its closing
//     bracket, as in "{a: 1 # c\n}" for "{a: 1, # c\n}". The parser of
//     internal/yamlparse gives that comment to the collection as its foot
//     comment. Go-yaml writes the foot comment of a flow sequence after
//     its closing bracket. So in another flow collection, the line break
//     of the comment puts the next "]", "}", or "," at column 0.
//   - The text that the decoder hands an unmarshaler for a flow mapping at
//     the root keeps the comment lines below the mapping. It keeps the
//     line break that ends the document too, as in "{a: 1}\n# c\n". The
//     parser of internal/yamlparse gives those lines to the mapping as its
//     foot comment, and the copy writes them after the "}". Go-yaml leaves
//     the foot comment of a flow mapping out of the text, so the text is
//     "{a: 1}". Go-yaml writes the foot comment of a flow sequence after
//     its "]".
//   - A typed map decodes the node of an explicit key, and not the key
//     with its "?". The parser also puts a "?" in front of each flow
//     collection that is the implicit key of an entry of a flow
//     collection. An example is the key of "{{a: 1}: 1}". So such a key
//     decodes into a struct or an array key, and into a pointer to one. An
//     error at the key sits at its node and names the type of that node,
//     as in "int was used where mapping is expected". Go-yaml names the
//     type "key" there. The [Step] of the value of the entry names such a
//     key by the text of its node. So does the Step of the key.
//   - The text that the decoder hands an unmarshaler keeps the comment
//     lines between the "?" of an explicit key and its node in their
//     place. So do the comment lines between a key and its ":" on a later
//     line. The parser gives such comment lines to the node of the key, or
//     to the value of the pair, as a head comment. Go-yaml writes them
//     after the text of that node. So "? j\n# c\n: 2" reads as "? j\n: 2#
//     c", whose value is the string "2# c". Go-yaml's parser lets the head
//     comment of a value take the place of its line comment, as in "? j\n#
//     c\n: 2 # v\nk: 1". Go-yaml then drops "# v" and the line break after
//     it, so "k: 1" joins the line of the value. The comment lines between
//     the colon and the value make a head comment too, as in "k:\n  #
//     c\n  2 # v". The parser copy keeps the line comment after the head
//     comment, in one group, also on the last line of a value that spans
//     lines. It drops that comment only on the header line of a block
//     scalar. The copy writes the line comment after the value, also when
//     no node holds it.
//   - At the end of the document, the text that the decoder hands an
//     unmarshaler leaves out the null of a tag without content, such as
//     "a: 1 # x\nb: !!str". The text leaves out that null also when the
//     document holds comments. Go-yaml writes that null as "null" on a
//     line of its own, where it reads as a key without a value.
//   - The text that the decoder hands an unmarshaler keeps the spaces,
//     tabs, line breaks, and blank lines after the colon of a pair. The
//     value or the next entry then starts on its own line. The tokens of
//     internal/yamlscan put that text in the colon token, and go-yaml
//     writes the colon as ":" alone. So "k: \nj: 2" reads as "k:j: 2".
//   - Two entries of one mapping whose keys decode to one value are a
//     duplicate key, unless AllowDuplicateMapKey allows them. So are an
//     alias key and the key of its anchor, and two keys that differ only
//     in their scalar form, such as 1 and 0x1. The decoder checks the keys
//     of a mapping that it reads into an any value, by the name that the
//     key takes there. It also checks the keys of a typed map of any
//     comparable key type. It checks each key before it reads the value of
//     the entry. So an anchor in an earlier value reaches an alias in a
//     later key. The decoder reads every document into an any value before
//     it decodes the target, so the check reaches every target. Go-yaml
//     checks only string keys, and only in a struct, a typed map, or a
//     MapSlice. So it keeps the later of two such entries in an any value.
//   - The text that the decoder hands an unmarshaler keeps each comment
//     line before a "," or the "]" of a flow sequence in its place. The
//     parser gives such a line to the next entry or to the sequence, and
//     go-yaml writes it with that node. The copy leaves it out of the text
//     of the node. Go-yaml leaves out a "," right before the "]". When
//     comment lines come before such a ",", the copy writes them and the
//     blanks before the ",", so the "]" keeps its column. The text of the
//     token before the comment lines can hold their line break, as the
//     text of an alias does. The comment lines start on a line of their
//     own also when the copy leaves out or rewrites that token. When an
//     explicit key in such a sequence has no colon, go-yaml writes its
//     colon after the line breaks that end the key. So the comment line
//     joins the key. The copy writes that colon right after the key.
//   - The text that the decoder hands an unmarshaler keeps each comment
//     line between the "{" or a "," of a flow mapping and the next key in
//     its place. The pair that holds the line leaves it out. So "v: {j:
//     2,\n  # d\n  k: 1}" gives the text "{j: 2,\n  # d\n  k: 1}" for v.
//     An alias key "*b" to the anchor "&b z" in place of k gives "{j:
//     2,\n  # d\n  z: 1}". A line comment after the "{" or the "," comes
//     before the comment lines.
//   - The text that the decoder hands an unmarshaler keeps each comment
//     line before the "}" of a flow mapping, and before a "," right before
//     the "}". The text of a flow sequence keeps such lines before its "]"
//     the same way. The mapping holds such a line as its foot comment. The
//     copy writes the line in its place. So "v: {\n  k: 1,\n  # e\n  }"
//     gives the text "{\n  k: 1\n  # e\n  }" for v.
//   - The text that the decoder hands an unmarshaler keeps each comment
//     line before a "," between two pairs of a flow mapping. The text of a
//     flow sequence keeps such lines before its "," too. The pair after
//     the "," holds such a line. The copy writes the line in its place and
//     leaves it out of the text of the pair. So "v: {k: 1\n  # e\n  , j:
//     2}" gives the text "{k: 1\n  # e\n  , j: 2}" for v.
//   - The text that the decoder hands an unmarshaler for the single pair
//     of a flow sequence writes the colon of an explicit key on the line
//     below the key. The colon stands at the column of the `?`, so "[? a :
//     b]" gives the text "? a\n: b". Outside the flow sequence, a colon on
//     the line of the key turns the key into a mapping. Go-yaml writes "?
//     a : b", which the parser reads as the mapping {a: b} in the key. A
//     flow collection that the document writes as a key without a `?`
//     keeps the colon on its line, as in "[a]: b".
//   - The text that the decoder hands an unmarshaler keeps the line
//     comment after the value of a flow sequence entry when comment lines
//     stand above the value. Go-yaml's parser gives those lines to the
//     value as its head comment in place of the line comment. Go-yaml
//     writes the head comment alone. The parser copy keeps both comments
//     in one group. Go-yaml's parser does not give any node the line
//     comment after a value that spans lines, as in "[\nb\nc # d\n]" or
//     "[\nx: b\nc # d\n]". Go-yaml drops that comment. The parser copy
//     gives it to the value as its line comment, so the copy writes it on
//     the last line of the value. When a line comment ends the line before
//     a "," right before the "]", the copy writes the blanks before the
//     ",", so the "]" keeps its column. Go-yaml leaves out the "," and its
//     blanks, so the "]" starts a line at column 0, and the parser refuses
//     that text under a block node.
//   - The text that the decoder hands an unmarshaler for a value that it
//     reads through an alias charges each of its bytes to the text budget
//     of [AliasBudget]. The text of a value that a merge of an alias
//     brings in charges each of its bytes too. The text of any other value
//     charges only the aliases inside it. So each alias of one anchor in a
//     sequence of a type with UnmarshalYAML([]byte) or UnmarshalText
//     charges the text of the anchor again. Each merge of that anchor into
//     a mapping whose values have such a type charges it again too. Each
//     alias charges its text after the formatter indents it. It charges
//     the length of that text less the bytes that the aliases inside it
//     charged. So each byte of the text charges once. The depth bound
//     counts the levels of the text from its root. Each level of the text
//     of a value that the decoder reads through an alias counts.
//   - The text that the decoder hands an unmarshaler writes the comments
//     of the anchor of an alias where the anchor puts them. That holds
//     outside a flow collection, also when the node that the unmarshaler
//     reads does not hold a comment. Go-yaml then writes each comment that
//     a node of the anchor holds and an empty line in its place too. So a
//     literal with a comment after its header gains a line break at the
//     start of its value.
//   - The text that the decoder hands an unmarshaler keeps the line
//     comment of a tag outside an implicit key, both inside and outside a
//     flow collection. So "a: [!!seq # c\n    [1]]" keeps its comment and
//     its line break. An implicit key sits on one line, so the text leaves
//     the comment out of an implicit key. In a flow collection, the
//     comment of a tag without content follows the value that the text
//     writes for the tag, as in "[!!str \"\" # c\n  ]". Before a colon,
//     the text leaves that comment out. After the `[]` of a "!!seq" or
//     "!!omap" tag, the comment stays before a colon too, as in "{? !!seq
//     [] # c\n : 1}", because go-yaml refuses that key either way. A line
//     comment of a tag above an anchor stays after the tag, as in "[!!seq
//     # c\n  &y [1]]". Go-yaml refuses a document where the tag of a
//     collection, such as "!!seq" or "!!map", sits above its anchor in a
//     flow collection, with or without the comment. Under the `?` of an
//     explicit key in a flow collection, the comment ends the line of the
//     `?`. The tag then moves to the line of its node, as in "{? #
//     c\n    !!str text : 1}". For an alias outside an implicit key, the
//     text keeps the line comment of the name of the anchor that the alias
//     writes out. Go-yaml leaves those comments out, and the line breaks
//     that they hold, when the text holds comments. So "a: !!seq # c\n  -
//     1" gives "a: !!seq   - 1", which the parser refuses. Go-yaml also
//     leaves out the comment of the name of the anchor inside a flow
//     collection and in a key.
//   - The text that the decoder hands an unmarshaler writes the comment of
//     the name of the anchor of an alias where the alias starts. That
//     holds inside a flow collection and under the `?` of an explicit key.
//     The flow text of the anchor then starts the next line at the column
//     of the alias. So "x: &x # c\n  - 1\nv:\n  a: [*x]" gives "a: [ #
//     c\n    [1]]" for v. When the alias stands in the flow text of an
//     outer alias, the flow text of its anchor takes the column of the
//     outer alias if that column lies further right. So "x: &x # c\n  -
//     1\ny: &y\n- *x\nv:\n  - - - a: [*y]" gives "- - - a: [[ #
//     c\n          [1]]]". The line stays indented past the block node
//     that holds the outer alias. When the alias starts a line after a
//     comment, the comment of the anchor name takes the indent of the
//     alias. The flow text of an anchor keeps the `?` of an explicit key
//     that holds such a comment, as in "{? # c\n    [1]: 1}". An implicit
//     key sits on one line, so the text leaves that comment out of an
//     implicit key.
//   - The text that the decoder hands an unmarshaler keeps the line
//     comment of a tag in the flow text of an anchor. It also keeps the
//     line comment of the name of each anchor inside it. An alias writes
//     that text inside a flow collection and under the `?` of an explicit
//     key. The comment follows the tag or the name, and the node starts
//     the next line at the column of the alias. So "x: &x !!seq # c\n  -
//     1\nv:\n  a: [*x]" gives "a: [!!seq # c\n    [1]]" for v, and "x:
//     &x\n  - &y # c\n    - 1\nv:\n  a: [*x]" gives "a: [[&y #
//     c\n    [1]]]". When the alias stands in the flow text of an outer
//     alias, the node takes the column of the outer alias if that column
//     lies further right. So the line stays indented past the block node
//     that holds the outer alias, which the parser requires. Under the `?`
//     of an explicit key, the parser reads a scalar only on the line of
//     its props. So there the comment ends the line of the `?`, and the
//     props move to the line of the scalar, as in "? # c\n  !!str text".
//     The flow text of an explicit key of a mapping inside the anchor does
//     the same, as in "{? # c\n    &y text: 1}". An implicit key sits on
//     one line, so the text leaves the comment out of an implicit key.
//   - The text that the decoder hands an unmarshaler writes an anchor that
//     follows a tag in the place of the tag. It writes the tag in the
//     place of the anchor. The blanks, line breaks, and comments around
//     the two stay. So "v: !t &x 1" gives v the text "&x !t 1". The
//     scanner copy in internal/yamlscan types the scalar after a tag and
//     an anchor by the tag. So it reads the string "1". Go-yaml reads a
//     tag other than a secondary scalar tag before an anchor as a tag
//     without content, so it reads "!t &x 1" as the integer 1. The flow
//     text of an alias writes the anchor first too. The text of an
//     explicit key writes it first on the line of the node.
//   - The text that the decoder hands an unmarshaler writes a tag right
//     before its plain scalar when a comment stands between the two in the
//     text that the copy writes otherwise. Tags that go-yaml reserves,
//     such as "!!str", stay in place. An anchor after the tag takes the
//     place of the tag, and the lines keep their comments. So "v: !t &x #
//     c\n  1" gives v the text "&x # c\n  !t 1", and "v: !t # c\n  1"
//     gives "# c\n  !t 1". The scanner copy types the scalar by the tag,
//     so it reads the string "1". Go-yaml types a plain scalar by a tag
//     that it does not reserve only when the tag comes right before the
//     scalar. So it reads the text "!t # c\n  1" as the integer 1. The
//     flow text of an alias writes the tag before the scalar too, as in
//     "[&x # c\n    !t 1]". The text writes a verbatim core tag, and a tag
//     such as "!e!int" under "%TAG !e! tag:yaml.org,2002:", as its "!!"
//     shorthand, which go-yaml reserves. So such a tag stays in place.
//     Under a %TAG line that gives the "!!" handle a custom prefix, such a
//     tag keeps its text. A str tag in such a form then moves before any
//     plain scalar, such as "1" or "true". The copy reads that scalar as a
//     string by the tag. Go-yaml reads a scalar that the parse types, such
//     as an integer, without the tag as the copy reads it. So other core
//     tags in such a form stay in place above such a scalar. Above a plain
//     string they move as any other tag does.
//   - The text that the decoder hands an unmarshaler writes an anchor that
//     follows a !!map, !!set, !!seq, or !!omap tag in the place of the
//     tag. It writes the tag in the place of the anchor, as it does after
//     any other tag. So "k: !!seq &k\n  - 1" gives "k: &k !!seq\n  - 1",
//     and "k: !!map # c\n  &k {a: 1}" gives "k: &k # c\n  !!map {a: 1}".
//     The parse reads the tag as the parent of the anchor. Go-yaml refuses
//     a collection tag before an anchor with "could not find map" or
//     "value is not allowed in this context". It reads the swapped text as
//     the document reads it. An empty sequence that a "!!seq" or "!!omap"
//     tag holds before the ":" of a key keeps a blank between the tag and
//     the ":", as in "{? &x !!seq : c}" for "{? !!seq &x : c}". Go-yaml
//     reads a ":" that touches a tag into the tag. For any other empty
//     sequence that the parser gives the anchor after such a tag, the text
//     writes `[]` after the tag, as it does after "&x !!seq". So "{a:
//     !!seq &x , b: c}" gives "{a: &x !!seq [] , b: c}", and "v: {!!seq
//     &x}" gives "v: {&x !!seq []:}". Without `[]`, the tag touches the
//     ":" of such a key, and the copy reads the key as a null. Under a
//     %TAG line that gives the "!!" handle a custom prefix, the text
//     leaves out such a tag in its verbatim form, as the entry about tags
//     under such a line describes. The text then writes `[]` after the
//     name of the anchor, and before the ":" of a key it keeps a blank
//     after the `[]`. So "{!<tag:yaml.org,2002:seq> &x}" gives "{ &x
//     []:}", and "{!<tag:yaml.org,2002:seq> &x : c}" gives "{ &x [] : c}".
//     Without `[]`, the anchor alone reads as a null. An anchor without a
//     node after such a tag holds a null. In a block collection, the text
//     keeps the tag, the anchor, and their comments in the order of the
//     document, without "null", as in "k: !!seq &k" before the next key.
//     The parser refuses "null" under a !!map or a !!set tag. Go-yaml
//     reads "k: &k !!map" above the next key as the mapping of the tag.
//     Go-yaml refuses the text of the copy, because it refuses the anchor
//     after the tag. In a flow collection, the text leaves out a !!map or
//     a !!set tag over such an anchor and writes "null" in its place, as
//     in "[&x null ]" for "[!!map &x ]". Go-yaml reads that text as the
//     document reads it.
//   - YAML defines the "!!str" and "!!null" tags for scalars. So a mapping
//     or a sequence under either tag fails, under an anchor or through an
//     alias too. The error is a [*github.com/goccy/go-yaml.TypeError], as
//     under "!!int". Its source type is a map or a slice. Its target type
//     is string under "!!str" and nil under "!!null". The check reads the
//     nodes under the tag, not the decoded value. So "!!str" over an alias
//     of a "!!binary" scalar still reads the print of its bytes. Go-yaml
//     reads such a collection under "!!str" as its print, such as
//     "map[a:1]", and under "!!null" as null. A `<<` merge key still
//     merges a mapping under either tag.
//   - A map whose key type is a pointer to a type that decodes itself,
//     such as map[*K]int where *K has UnmarshalYAML, decodes each key as a
//     map[*string]int does. A key that holds a value decodes through the
//     unmarshaler into a new value, and the map holds a pointer to it. A
//     plain null key gives a nil pointer, and an alias key takes the
//     pointer of the key of its anchor. An explicit key decodes the node
//     under its "?". A null under an anchor or a tag gives the unmarshaler
//     its text, as for a pointer value of that type. Go-yaml fails at the
//     first key with "cannot convert "string" type to "ptr" type".
//   - The text that the decoder hands an unmarshaler for the single pair
//     of a flow sequence starts each line of the pair past the column of
//     the first token of the pair. A flow collection lets a line start
//     left of that column, as in "m: [? &y\n   !t a\n  : b]". Go-yaml
//     takes the indent of that column off each line of the text. Such a
//     line then starts at column 0 and reads as a key of its own, as in "?
//     \n&y !t a\n: b". The copy moves the lines between the first line and
//     the colon line right by one count of spaces. It moves the lines
//     after the colon line by another. So the text of that pair is "? \n
//     &y !t a\n: b". The lines of each group keep their place relative to
//     each other. So a block collection that an alias in the pair writes
//     out keeps its entries. A colon on a line of its own starts at the
//     column of the `?`.
//   - An alias in the value of such a pair can write out a block scalar
//     with an indentation indicator. The copy puts the content of the
//     scalar at the indicator past the column of the pair, with the spaces
//     that start its lines in the value. So "a: &a |1\n  x\nm: [? k\n  :
//     *a]" gives "? k\n: |1\n  x\n". Go-yaml gives "? k\n: |1\nx\n", which
//     the parser refuses. A header on a line of its own starts past the
//     column of the pair, and the content still counts the indicator from
//     that column. The line comment of the alias follows the indicator, as
//     in "k: |1 # c\n  x\n" for "a: &a |1\n  x\nm: [k: *a # c\n  ]".
//   - An alias in a block collection can write out a block scalar with an
//     indentation indicator in the text that the decoder hands an
//     unmarshaler. The copy puts the content of the scalar at the
//     indicator past the column of that collection, with the spaces that
//     start its lines in the value. So "a: &a |1\n  x\nm:\n- k: *a" gives
//     the entry "k: |1\n  x\n". Go-yaml keeps the columns of the anchor
//     and adds the indent of the line of the alias. It gives "k: |1\nx\n",
//     which the parser refuses. A header on a line of its own starts past
//     the column of the collection. The text of the node of such an anchor
//     that the decoder reads in place of an alias counts the indicator
//     from the start of the text. So the document "a:\n  b: &a
//     |1\n    x\nm:\n- *a" gives the entry "|1\n  x\n", where go-yaml
//     gives "|1\nx\n".
//   - The text of an anchor ends with the indent of the line after the
//     anchor. Go-yaml keeps that indent at an alias in a block collection.
//     A block scalar at the end of the anchor then reads the indent as a
//     line of its content. The copy leaves it out. So "m:\n  - &a
//     |1\n     x\n  - *a" gives the sequence the text "- &a |1\n   x\n-
//     |1\n   x\n", which reads "  x\n" twice. A scalar with keep chomping
//     reads the line of the indent as one more line break. The copy gives
//     "m:\n  - &a |+\n     x\n\n  - *a\n  - 1\n" the text "- &a
//     |+\n   x\n\n- |+\n     x\n\n- 1\n". Go-yaml gives "- &a
//     |+\n   x\n\n- |+\n     x\n\n  \n- 1", which reads the alias as
//     "x\n\n\n".
//   - The text that the decoder hands an unmarshaler for a node after an
//     anchor takes the indent of the token before the anchor off the start
//     of each line. Go-yaml takes off the column of the first token of the
//     node. The header of a block scalar lies past its content, so go-yaml
//     takes off spaces that belong to the value. The decoder reads the
//     entry of "a: &a |+\n  x\n   \nm:\n  - *a\n" as the node of the
//     anchor. The copy gives it the text "|+\n  x\n   \n", which reads
//     "x\n \n" as the document does. Go-yaml gives "|+\nx\n\n", which
//     reads "x\n\n". A more indented line keeps its place too. So the copy
//     gives "|\n  x\n    y\n" for "a: &a |\n  x\n    y\nm:\n  - *a\n", and
//     go-yaml gives "|\nx\ny\n". A comment that ends the line of the
//     anchor does not change the indent. So the copy gives the same text
//     for "a: &a # c\n    |+\n  x\n   \nm:\n  - *a\n". The node of an
//     explicit key takes the indent of its "?". The value of a key with an
//     anchor or a tag takes the column of the first of those properties.
//     So "? &a |+\n  x\n   \n: v\nm:\n  - *a\n" and "&k k: &a
//     |+\n  x\n   \nm:\n  - *a\n" give the same text too. The lines of a
//     flow collection after an anchor keep the spaces past that indent as
//     well.
//   - Some nodes after an anchor have no key, `?`, dash, or `---` right
//     before the anchor, as at the root. The unmarshaler text of such a
//     node takes the column of the anchor off the start of each line. When
//     the first token of the node sits further left, its column comes off
//     in place of the column of the anchor. The text of the node without
//     the anchor takes off the column of its first token in the same way.
//     Go-yaml takes off the column of the first token of the node in both
//     cases. So the copy gives "&x |\n  a\n   b\n" the text
//     "|\n  a\n   b\n", which reads "a\n b\n" as the document does.
//     Go-yaml gives "|\na\nb\n", which it refuses.
//   - The text that the decoder hands an unmarshaler keeps the indent of a
//     value after a line comment that ends the line of the key or the
//     dash. It keeps that indent after comment lines between them and the
//     value too. It also keeps it after a `---` on the line of the value,
//     and under the `?` or the `:` of an explicit key. Go-yaml takes the
//     indent there from the first token of the value or from the key
//     before the `:`. So it takes too many spaces off each line of the
//     value. The copy gives "v: # c\n  |\n  lit\n" and "? v\n: |\n  lit\n"
//     the text "|\n  lit\n", and it gives `--- |\n  a\n   b\n` the text
//     "|\n  a\n   b\n". Go-yaml gives "|\nlit\n" and "|\na\nb\n", which it
//     refuses.
//   - Go-yaml's parser refuses a tag that ends the line of the `?` of an
//     explicit key above its node, as in "? !t\n  a\n: b", and it reads "?
//     !t\n  a" with the tag on a null key. The text that the decoder hands
//     an unmarshaler writes such a tag on the line of the node, as in "?
//     \n !t a\n: b" for "m: [? !t\n  a\n  : b]". An anchor after the tag
//     that ends its own line moves with the tag, and the text writes the
//     anchor first. Go-yaml keeps the tag on the line of the `?`. The text
//     moves such a tag in an explicit key inside a flow collection too, as
//     in "{? \n    !!str text : 1}" for "a: {? !!str\n      text : 1}".
//     The parser reads the tag on the line of the `?` there, but go-yaml
//     refuses that layout or reads another key from it. The lines that
//     held the tag and the anchor stay, so the text keeps the line count
//     of the key. A comment line between the tag and such an anchor stays
//     above the node, as in "? \n  # c\n\n  &k !t a" for "? !t\n  #
//     c\n  &k\n  a".
//   - Go-yaml's lexer writes the line break that ends a tag into the text
//     of the tag and into the text of the token after it. Go-yaml's
//     formatter writes both into the text that the decoder hands an
//     unmarshaler, as in "k: !!str\n\n  a" for the value of "v:\n  k:
//     !!str\n    a". The parser copy in internal/yamlparse leaves that
//     line break out of the text of the tag. So the text keeps the line
//     count of the document, as in "k: !!str\n  a". The snippet of an
//     error then shows each line below the tag with its own number.
//     Go-yaml's snippet shows an empty line below the tag. For an explicit
//     key, the value of "v:\n  ? !!str\n    a\n  : x" gets the text "?
//     \n  !!str a\n: x", and "v:\n  ? !!map\n    a: 1\n  : x" gets "?
//     !!map\n  a: 1\n: x".
//   - An anchor before a secondary scalar tag without content writes the
//     default value of the tag after the tag in such a text, as in "? &y
//     !!null null\n: b", also for an explicit key without a colon. The
//     parser groups an anchor only with a scalar on its line, so it
//     refuses "? &y !!null\n: b". An anchor of a null key without a colon
//     writes "null" after its name, as in "? \n &y null\n:" for "m: [?
//     &y\n   !t\n  ]". The parser refuses an anchor right before a colon
//     on the next line.
//   - Under a "%TAG !!" directive with a custom prefix, a mapping or a
//     sequence under a "!!" tag decodes as it does without the tag, also
//     under an anchor or through an alias. So "!!x [a]" decodes as [a].
//     Only a scalar under such a tag reads as a string, and a null reads
//     as "" into every target, also into a pointer. Go-yaml's parser
//     panics on such a tag without content and refuses a collection after
//     it. Go-yaml's decoder reads every value under such a tag as its
//     print, such as "[a]" for a sequence.
//   - The text that the decoder hands an unmarshaler writes `""` after a
//     "!!" tag of an explicit key without a node under a "%TAG !!"
//     directive with a custom prefix, as in "? !!int \"\"\n: 1". An anchor
//     of such a key goes before the tag, as in "? &x !!int \"\"\n: 1". The
//     decoder reads that key as "". Go-yaml's parser reads the token after
//     such a tag as its string, and it panics when no token follows the
//     tag in the key. It panics on a "!!" tag other than the name of a
//     core scalar type, such as "!!seq", whatever follows the tag. So the
//     text leaves such a tag out, as in "? \"\"\n: 1". Go-yaml reads a
//     colon alone after such a key in a flow sequence as the value ":". So
//     such a key without a value gets "null" after its colon there, as in
//     "[? !!int \"\"\n  : null]". An alias of such a null writes the
//     anchor and the tag of the null with `""` after them, as in "b: &x
//     !!int \"\"", in place of "b: &x null" or "b: !!int".
//   - The same text writes `""` after such a "!!" tag without a node in
//     the other places of a node, as in "a: !!int \"\"" and "[!!int
//     \"\"]". These places include a value, an entry of a sequence, and an
//     implicit key. An anchor of such a node goes before the tag, as in "-
//     &x !!int \"\"". Go-yaml reads "a: !!int\nb: 1" as {a: "b", b: 1},
//     and it reads "[null]" and "&x null : 1" with a null in place of "".
//     It refuses a scalar after a tag other than the name of a core scalar
//     type. So the text writes `""` alone in place of such a tag, as in
//     "a: \"\"".
//   - Under a "%TAG !!" directive with a custom prefix, the text that the
//     decoder hands an unmarshaler leaves out a tag such as "!t" of an
//     explicit key without a node. It leaves out every tag of such a key
//     other than a "!!" tag. The text writes "null" after the anchor of
//     the key. So "? !t\t&x\n: 1" gives "? \t&x null\n: 1", and "? !t\n:
//     1" gives "? null\n: 1". Under a string tag, such as
//     "!<tag:yaml.org,2002:str>", the text writes `""` in place of "null",
//     because the decoder reads the key as "". An alias of such a key
//     writes the same anchor and scalar, as in "b: &x null". Go-yaml reads
//     the token after every tag as its string under a "%TAG !!" directive,
//     whatever the prefix of the directive and the handle of the tag. So
//     it reads "? !t null" as the key "null" in place of a null, and it
//     panics on "? !t\n: 1".
//   - The same text leaves out such a tag of a node without content in the
//     other places of a node too. These places include a value, an entry
//     of a sequence, and an implicit key. The text writes "null" in place
//     of the tag. In a value and an entry of a sequence, it writes `""` in
//     place of a string tag. So "a: !t" gives "a: null", "-
//     !<tag:yaml.org,2002:str>" gives "- \"\"", and "!t : 1" gives "null :
//     1". Go-yaml panics on "a: !t" and refuses "!t : 1" under a "%TAG !!"
//     directive.
//   - Under the same directive, an implicit key under a tag with a default
//     value, such as "!<tag:yaml.org,2002:str>", keeps the tag and gets
//     the default value after it. So "!<tag:yaml.org,2002:str> : 1" gives
//     "!<tag:yaml.org,2002:str> \"\" : 1". Go-yaml reads the ":" after the
//     bare tag as the string of the tag, so it refuses
//     "!<tag:yaml.org,2002:str> : 1".
//   - The text that the decoder hands an unmarshaler writes `""` in place
//     of a string tag of an explicit key without a node when the tag is
//     not spelled "!!str", as in "? \"\"\n: 1" for "?
//     !<tag:yaml.org,2002:str>\n: 1" under "%TAG !! tag:a,2000:". The
//     decoder reads that key as "". Go-yaml reads such a tag without
//     content as a null, so it reads the key as null. It reads "? !!str\n:
//     1" with the key "", so the text keeps that tag. In block context,
//     the text writes "!<tag:yaml.org,2002:str>", and "!e!str" under "%TAG
//     !e! tag:yaml.org,2002:", as "!!str" when no %TAG line declares "!!".
//     So "? !<tag:yaml.org,2002:str>\n: 1" gives "? !!str\n: 1". A key
//     with an anchor under any string tag, "!!str" too, writes `""` after
//     the anchor in place of the tag, as in "? &x \"\"\n: 1" for "? &x
//     !<tag:yaml.org,2002:str>\n: 1". Go-yaml refuses an anchor of a key
//     without content. An alias that the decoder follows to such a key
//     with the tag before the anchor writes `""` after the anchor too. So
//     the alias of "v: *x" after "? !!str &x\n: 1" gives v the text "&x
//     \"\"". Go-yaml reads "&x null" as a null.
//   - The same text writes `""` in place of a string tag of a value or an
//     entry of a sequence without a node, in every spelling of the tag. So
//     "a: !<tag:yaml.org,2002:str>" gives "a: \"\"", and "- &x !e!str"
//     gives "- &x \"\"". Go-yaml reads such a tag without content as a
//     null unless the tag is spelled "!!str". It reads "!!str" without
//     content as "" only at the end of the text, and it refuses "a:
//     !!str\nb: 1" and "- !!str\n- 1". So "a: !!str\nb: 1" gives "a:
//     \"\"\nb: 1". An alias of a null under a string tag in any spelling,
//     "!!str" included, writes `""` after the anchor of the null and
//     leaves out the tag. So the alias of "b: *x" gives "b: \"\"", and the
//     alias of "[*x]" gives "[\"\"]". The alias needs this under "!!str"
//     too. Without it, the alias in a flow collection writes "null" in
//     place of the tag of the anchor, as in "[null]". Go-yaml reads that
//     "null" as a null.
//   - Inside a flow collection, the same text writes `""` in place of such
//     a tag of a value or an entry without content, so
//     "[!<tag:yaml.org,2002:str>, b]" gives "[\"\", b]", and "{k: &x
//     !e!str}" gives "{k: &x \"\"}". The parser gives the tag the value
//     `""` there. Go-yaml's scanner ends a tag at a "," inside a flow
//     collection, also inside the "<>" of a verbatim tag. So go-yaml
//     refuses "[!<tag:yaml.org,2002:str> \"\"]". An anchor after the tag
//     goes first, as in "[&x \"\"]". An explicit key in a flow sequence
//     loses such a tag too, so "[? !<tag:yaml.org,2002:str>]" gives "[{?
//     \"\" :}]".
//   - An alias inside a flow collection writes the block collection of its
//     anchor in flow style. The decoder reads a null that the document
//     leaves out as "" under a string tag in any spelling, and under a
//     "!!" tag of a %TAG line with a custom prefix. Such a null key or
//     value in that collection gets `""` after its anchor in place of the
//     tag. So "a: [*r]" after "x: &r\n  ? !!str &x\n  : 1" gives a the
//     text "[{&x \"\": 1}]". Go-yaml reads that key in "[{&x null: 1}]" as
//     the string "null", but the decoder reads it as "".
//   - The text that the decoder hands an unmarshaler writes the shorthand
//     of a verbatim core tag, so "a: !<tag:yaml.org,2002:int> 3" gives "a:
//     !!int 3" and "[!<tag:yaml.org,2002:int> 3]" gives "[!!int 3]". It
//     writes the shorthand of a tag that names a core tag through the
//     prefix of its %TAG handle too. So "a: !e!int 3" under "%TAG !e!
//     tag:yaml.org,2002:" gives the %TAG line, "---", and "a: !!int 3".
//     Go-yaml reads a verbatim tag and a tag of a named handle as a local
//     tag. So it reads the text of the mapping in either form as {a: "3"}.
//     Go-yaml's scanner ends a tag at a "," inside a flow collection, also
//     inside the "<>" of a verbatim tag. So go-yaml refuses the verbatim
//     text of the sequence. The text of an alias writes the shorthand too,
//     as in "[{k: !!str 3}]". A string tag of a value or an entry without
//     content still gets `""` in place of the tag, as in "a: \"\"" and
//     "[\"\"]". A string tag of a block key without content gets the
//     shorthand, as in "? !!str\n: 1", and go-yaml reads that key as "".
//     An implicit key with its colon on the line of the tag also gets `""`
//     after the shorthand, as in "!!str \"\" : 1". A key whose value is a
//     block scalar keeps the bare tag, as in "!!str : |". When a %TAG line
//     gives the "!!" handle a custom prefix, the shorthand names another
//     tag. So there the tag keeps its text. Go-yaml then refuses the
//     verbatim text inside a flow collection, and it reads the value as a
//     string outside one. It refuses the text of a tag of a named handle,
//     because that text has more than one %TAG line.
//   - Inside a flow collection, the text that the decoder hands an
//     unmarshaler writes a verbatim tag outside the core schema that holds
//     a "," as a shorthand. The text declares a handle, such as "!t1!",
//     whose prefix is the tag up to its last "," or "!". The rest of the
//     tag follows the handle. So "[!<tag:example.com,2000:x> foo]" gives
//     the text "%TAG !t1! tag:example.com," and "---", then "[!t1!2000:x
//     foo]". YAML reads that shorthand as the verbatim tag. Tags of one
//     prefix share a handle. Go-yaml refuses a text with more than one
//     directive line. So in a document with a %TAG directive, the tag
//     keeps its verbatim text. Go-yaml refuses the text as it refuses the
//     verbatim tag. Go-yaml refuses the text of tags of two prefixes too.
//     A tag keeps its verbatim text when nothing follows its last "," or
//     "!", as in "!<tag:a,>". It also keeps it when the prefix starts with
//     a character other than an ASCII letter, a digit, or "!". It keeps it
//     as well when the prefix or the rest holds a character outside the
//     letters and digits of ASCII and "-#;/?:@&=+$_.~*'()%,!", such as
//     "]". The anchor of an alias key outside a flow collection keeps the
//     verbatim tag too. Go-yaml reads it there.
//   - A value under a "!!timestamp" tag or text in a [time.Time] reads
//     every form of the YAML timestamp type. So a zone reads after a time
//     that a space separates from the date, and a zone of hours only or
//     with a one-digit hour reads too. Spaces and tabs before any zone
//     read as well, as in "2001-12-14 21:59:43.10 -5", the "space
//     separated" example of the type. A time after "T" without a zone and
//     a fraction point without digits read too. A time without a zone
//     reads as UTC. Go-yaml reads these forms as the zero time.
//   - The text that the decoder hands an unmarshaler writes "null" in
//     place of the empty key of a pair in a block mapping. The "null"
//     stands at the line and the column of the colon, as in "a: b\nnull:
//     1" for "v:\n  a: b\n  : 1". Go-yaml writes an empty text for the
//     key. It reads a colon without a key on its line only at the start of
//     the text. The whitespace before "null" comes from the text that the
//     formatter keeps for the colon. So "null" follows a "-" or the colon
//     of an explicit key on its line, as in "- null: 1" and "? a\n: null:
//     1".
//   - The text that the decoder hands an unmarshaler writes the colon of a
//     plain implicit key of a flow mapping right after the key, except for
//     a `<<` key. The document can put that colon on a later line, as in
//     "{a\n  : 1}". Go-yaml refuses a plain key whose colon is on a later
//     line.
//   - The text that the decoder hands an unmarshaler writes the colon of
//     an implicit key of a flow mapping with a line comment before the
//     blanks that come before that comment. So "{a # c\n  : 1}" gives "{a:
//     # c\n   1}", and "{'a' # c\n  : 1}" gives "{'a': # c\n   1}". The
//     value starts its line at the indent of the colon line. A `<<` key
//     keeps the comment on its line and the colon on the line below.
//     Go-yaml writes the colon of a plain key right before the "#", as in
//     "{a :# c\n 1}". The parser refuses a comment that does not follow
//     white space. After a quoted key, go-yaml writes the value at the
//     start of its line. Under a block node, the parser refuses that line,
//     as in "a: {'j': # c\n2}".
//   - A line comment can end the line of the tag of an implicit flow key
//     whose anchor or node stands on the line below. With CommentToMap,
//     the text that the decoder hands an unmarshaler writes such a key on
//     one line. The comment follows the colon with a blank before its "#".
//     So "{!t # t\n  &x : c}" gives "{  &x null: # t\n      c}", and
//     "{!!str # c\n   a: x}" gives "{!!str    a: # c\n     x}". A tag
//     before the empty sequence that the parser gives "!!seq" or "!!omap"
//     keeps a blank before the colon. So "{!!seq # t\n  &x : c}" gives
//     "{&x   !!seq : # t\n      c}". The parser refuses a comment that
//     does not follow white space, and it reads "!!seq:" as a tag of that
//     name.
//   - When comment lines stand between a scalar key of a flow mapping and
//     its colon, the text that the decoder hands an unmarshaler writes the
//     colon right after the key. A `<<` key is the exception. The comment
//     lines follow the colon and the line comment of the key. The value
//     starts its line at the indent of the colon line. So "{a\n  # c\n  :
//     1}" gives "{a:\n  # c\n   1}". The parser gives those lines to the
//     value as its head comment, and go-yaml writes them after the value.
//   - Comment lines can stand right before the colon of an empty key of a
//     flow collection. The text that the decoder hands an unmarshaler then
//     writes the "null" of the key at the column of the colon. So "[\n  #
//     c\n  : a]" gives "[\n  # c\n  {null: a}]". Go-yaml writes the "null"
//     at the start of its line. Under a block node, the parser refuses
//     that line.
//   - The text that the decoder hands an unmarshaler writes the colon
//     after an explicit key of a block mapping at the column where the
//     document puts it. A line comment, or spaces or a tab, at the end of
//     the line of the key keeps that column too.
//   - In the text that the decoder hands an unmarshaler, the comment on
//     the line of the `?` of an explicit key follows the `?`. The key
//     starts on the next line. Go-yaml writes the comment of the key after
//     the colon. The comment then moves the value to the next line, and a
//     key in a sequence item fails to parse. A comment at the end of the
//     key text becomes a line of a block scalar key. In a flow collection
//     under a block node, the line of the value falls left of that node,
//     and the parser refuses it. For "v:\n  a: {? # c\n    j: 2}\n", the
//     decoder gives v the text "a: {? # c\n  j: 2}". A key of a flow
//     mapping without a colon gets ": null" on its line, as in "a: {? #
//     c\n  j: null}". In a flow sequence, go-yaml refuses a value left of
//     the `?`. So a key of a flow sequence without a colon stays on the
//     line of the `?`. The comment follows its null, and the token after
//     the key keeps its column, as in "a: [k, ?    j: null # c\n   ]". In
//     a flow collection, the colon of the key can share the line of the
//     `?`, as in "v:\n  a: {? j: # c\n    2}\n". The parser gives the
//     comment after that colon to the key too, but the comment stays after
//     the colon, and v gets the text "a: {? j: # c\n  2}".
//   - The text that the decoder hands an unmarshaler writes the comment
//     lines above an alias before the value of its anchor, as in "-\n  #
//     c\n  *x". The value follows on the line of the alias. Go-yaml drops
//     those lines and the line break before them, so the value joins the
//     line of the dash.
//   - The text that the decoder hands an unmarshaler keeps the line
//     comment after an alias when it writes the value of the anchor. It
//     keeps the line break of the comment too. The comment follows the
//     last line of the value, or the header of a block scalar, the tag,
//     the dash, or the colon before a block value, as in "- | # d\n  lit".
//     Under the `?` of an explicit key in a flow mapping, the colon line
//     keeps the indent of the colon, as in "{? z # d\n  : 1}". For a key
//     in a flow collection without a colon, the text writes the colon and
//     the null before the comment, as in "[? z : null # d\n]". The flow
//     text of an anchor and an implicit key of a flow mapping leave the
//     comment out, because each sits on one line. The explicit key of a
//     pair with a colon in a flow sequence keeps it, as in "[a, {? z #
//     d\n  : 1}]" for "[a, ? *x # d\n  : 1]". The text writes the pair in
//     braces, because go-yaml refuses the colon line of "[a, ? z # d\n  :
//     1]". Go-yaml drops the comment and its line break. When the anchor
//     holds a quoted scalar or a flow collection, the next entry then
//     joins the line of the value. So for "v:\n  k: *x # d\n  j: e" with x
//     the value "[a]", go-yaml gives v the text "k: [a]  j: e". That text
//     does not parse.
//   - A verbatim tag of the YAML core schema, such as
//     "!<tag:yaml.org,2002:int>", converts its value as its shorthand,
//     such as "!!int", does. So "a: !<tag:yaml.org,2002:int> 3" decodes as
//     {a: 3} and "a: !<tag:yaml.org,2002:binary> aGk=" as the bytes "hi".
//     Go-yaml reads a verbatim tag as a local tag, so it decodes both
//     values as strings.
//   - A tag that names a tag of the YAML core schema through the prefix of
//     its %TAG handle, such as "!e!int" under "%TAG !e!
//     tag:yaml.org,2002:", converts its value as that tag does. The parser
//     gives such a tag the directive, and the decoder resolves the tag
//     through it. So "a: !e!int 3" decodes as {a: 3}. Go-yaml reads such a
//     tag as a local tag, so it decodes the value as the string "3".
//   - An alias of an anchor that comes after a tag, as in "!!str &k 5",
//     reads the tag too, as an alias of "&k !!str 5" does. YAML puts the
//     tag and the anchor on one node, but the parser puts such an anchor
//     under the tag. So the decoder binds the anchor to the tag, and with
//     [ResolveAlias] it keys the anchor by the tag. A resolver must then
//     bind each alias of the anchor to the tag. The text that the decoder
//     hands an unmarshaler for such an alias starts at the place of the
//     tag, with the blanks before the alias. Go-yaml reads the alias as
//     the node under the anchor without the tag, so "q: *k" decodes to the
//     int 5.
//   - The text that the decoder hands an unmarshaler writes "null" after
//     the dash of an empty sequence item and before the comment on the
//     line of the dash. So "- a\n- # c\n- b" gives the text "- a\n- null #
//     c\n- b". Go-yaml writes that "null" after the comment, where it
//     starts the next line and joins the next entry.
//   - The text that the decoder hands an unmarshaler keeps the blanks
//     between a key that holds only a tag and its colon on the same line.
//     It writes a space for each tab, so "!!str\t : 1" gives "!!str
//     \"\"  : 1". The text also keeps a blank between such a tag and its
//     default value, as in "!!null null  : 1". The scanner gives those
//     blanks to the colon. Go-yaml reads a ":" or a default value that
//     touches a tag into the tag, as in "!!str: 1" or "!!int0: 1".
//   - Some implicit block keys hold only a secondary scalar tag, and the
//     colon of the key follows the tag on its line. The text that the
//     decoder hands an unmarshaler writes the default value of the tag
//     after the tag of such a key. So "!!str : 1" gives "!!str \"\" : 1",
//     and "!<tag:yaml.org,2002:str> : 1" gives the same text, and "!!null
//     : 1" gives "!!null null : 1". Go-yaml reads the bare tag of such a
//     key only in the last pair of its mapping. It refuses "!!str : 1\nb:
//     2" and "!!int : 1\nb: 2". It reads "!!str \"\" : 1\nb: 2" as {"": 1,
//     b: 2}. A key whose value is a block scalar keeps the tag alone, as
//     in "!!str : |" or "!!null : # c\n  |". Go-yaml refuses a tagged key
//     with content before a block scalar, as in "!!str \"\" : |", and it
//     reads that bare tag before another pair. The parse gives the default
//     value of a tag such as "!!null" the text "null" with no blank ahead
//     when the node holds a comment. The text leaves that value out of
//     these keys, because go-yaml refuses "!!null null: # c\n  |". Such a
//     key before a block scalar keeps the tag alone after an anchor as
//     well, and the text leaves out the anchor. So "&x !!str : |" and
//     "!<tag:yaml.org,2002:str> &x : |" both give "!!str : |", and "&x
//     !!null : |" and "!!null &x : |" both give "!!null : |". Go-yaml
//     refuses every key with an anchor and a scalar before a block scalar,
//     as in "&x \"\" : |", "&x !!int 0 : |", and "&x a: |". It also
//     refuses "&x !!str : |\nb: 2". The text writes each alias of the
//     anchor as the node of the anchor, so no alias in the text names the
//     anchor. The text of an alias of the anchor stands in a value. So it
//     keeps the default value of the tag after the tag, as in "&x !!str
//     \"\"" for "!!str &x : |" and "!!null null" for "&x !!null : |".
//   - The text that the decoder hands an unmarshaler leaves out the anchor
//     of an implicit block key that holds a scalar without a tag. It does
//     so when the value of the key is a block scalar. So "&x a: |\n  x\nb:
//     2" gives "a: |\n  x\nb: 2", and "&x \"\" : >" gives "\"\": >". A key
//     without content holds a null, so "&x : |" gives "null: |". A custom
//     tag before such an anchor drops out with it, so "!t &x : |\n  x\nc:
//     3" gives "null : |\n  x\nc: 3". Go-yaml refuses "&x null : |" as
//     well. Under a "%TAG !!" directive with a custom prefix, the decoder
//     reads such a key after a "!!" tag as "", so "!!t &x : |" gives "\"\"
//     : |". Go-yaml refuses "&x \"\" : |" and "!!t \"\" : |". The value
//     can also be an alias whose anchor is a block scalar, as in "&x a:
//     *s". The text writes the anchor of such an alias in its place.
//     Go-yaml refuses such a key with its anchor, also as the only pair of
//     its mapping. The text writes each alias of the anchor as the node of
//     the anchor, so no alias in the text names the anchor. Go-yaml
//     refuses "!!str a: |" without the anchor as well. So a key with a tag
//     and a scalar keeps its anchor and its tag, as in "&x !!str a: |" and
//     "!!str &x a: |". Another entry of this list covers the text of such
//     a key. A collection tag before the anchor tags the mapping of the
//     key, so "!!map &x a: |" gives "!!map\n  a: |".
//   - The text that the decoder hands an unmarshaler writes a `?` before a
//     custom tag of an implicit block key without content. It does so when
//     the tag stands right before the colon of the key on its line. The
//     colon starts the next line at the column of the key, so "!t : 1\nc:
//     3" gives "? !t\n: 1\nc: 3", and "- !t : 1" gives "- ? !t\n  : 1".
//     Go-yaml refuses "!t : 1" with or without another pair, and it reads
//     "? !t\n: 1\nc: 3" as {null: 1, c: 3}, as the decoder does. The lines
//     of the value keep their columns, because the parser reads them
//     against the column of the key. Go-yaml also refuses "&x !t : 1" and
//     "? &x !t\n: 1". So the text leaves out an anchor before such a tag,
//     as in "? !t\n: 1" for "&x !t : 1", and it writes each alias of the
//     anchor as "null". Go-yaml reads the lines after a bare custom tag
//     into its value, so it reads "c: !t \nd: 3" as {c: {d: 3}}. Under a
//     "%TAG !!" directive with a custom prefix, the key does not take a
//     `?`. Go-yaml reads the "null" that takes the place of the tag there,
//     as in "null : 1\nc: 3" and "&x null : 1\nc: 3".
//   - The text that the decoder hands an unmarshaler leaves out the tag of
//     an alias that the decoder reads as if the tag were not there. That
//     is every tag other than a secondary scalar tag, such as "!!int" or
//     "!!str", and a "!!" tag of a "%TAG !!" directive with a custom
//     prefix. So "a: &x 1\nc: !u *x" gives "a: &x 1\nc: 1", and an alias
//     of an empty anchor gives "c: null". Go-yaml and this decoder read
//     "c: !u 1" as the string "1". They read "c: !u null" as the string
//     "null". They refuse "c: !u !!int 1", the text of an alias of an
//     anchor with a tag of its own. The line comment of the tag stays. The
//     text of an alias under a tag that the decoder honors writes that tag
//     in place of the tags of the anchor, for the same reason. So "a: &x
//     !t 1\nc: !!int *x" gives "a: &x !t 1\nc: !!int 1". The same holds on
//     an implicit key, as in "!!int 1 : 3", and inside a flow collection.
//     It holds too through an anchor whose node is an alias under a tag
//     that the decoder reads as the alias alone. So "b: &y !t *x\nc: !!int
//     *y" gives "c: !!int 1". Go-yaml resolves a plain scalar after a
//     string tag, so it reads "c: !!str null" as {c: ""} and "c: !!str
//     0x10" as {c: "16"}. So after such a tag, the text writes the string
//     that the decoder reads for the alias double-quoted. "a: &x !t
//     null\nc: !!str *x" gives "c: !!str \"null\"", and "a: &x !!int
//     0x10\nc: !!str *x" gives "c: !!str \"16\"". Under a core tag of
//     nulls, integers, floats, bools, or binary data, that string holds
//     the value that the tag converts the scalar to. So "a: &x !!bool
//     yes\nc: !!str *x" gives "c: !!str \"true\"", and "a: &x !!float
//     1e3\nc: !!str *x" gives "c: !!str \"1000\"". A null under the tag of
//     nulls, or a null that the document leaves out under the tag of
//     strings, gives "c: !!str \"\"". A written null under the tag of
//     strings gives its text, so "a: &x !!str null" gives "c: !!str
//     \"null\"". The same holds for a block scalar, so "a: &x !!binary
//     |\n  aGk=\nc: !!str *x" gives "c: !!str \"[104 105]\"". It holds
//     after a "!!" tag of a %TAG directive with a custom prefix too,
//     except over binary data. The decoder reads an alias of binary data
//     under such a tag as the bytes. So the text leaves out the tag, as it
//     does for an alias of a collection. The text still keeps both tags in
//     two cases, and this decoder refuses that text. One case is an anchor
//     that is an alias under a core tag, as in "b: &y !!str *x\nc: !!int
//     *y". The other is a string tag over an anchor that holds a timestamp
//     tag, as in "a: &x !!timestamp 2001-12-14\nc: !!str *x". After a "!!"
//     tag of a %TAG directive with a custom prefix, go-yaml refuses that
//     text too. An anchor before the tag stays too, so the text of "c: &y
//     !u *x" keeps "&y" before the 1. The decoder honors a "!!" tag of a
//     "%TAG !!" directive with a custom prefix only on a scalar. Go-yaml
//     refuses such a tag before a collection. So the text of an alias of a
//     collection leaves out that tag too. Under "%TAG !! tag:x,2000:", "a:
//     &x [1]\nc: !!u *x" gives "a: &x [1]\nc: [1]".
//   - Some empty keys of a block mapping have a tag or an anchor on a line
//     above their colon. The text that the decoder hands an unmarshaler
//     keeps the indent of the colon of such a key. So
//     "v:\n  a:\n    !t\n   : b" gives v the text "a:\n  !t\n null: b".
//     Go-yaml refuses such a document. The text of a node starts at the
//     column of its mapping, so a colon left of that column starts its
//     line in the text. When the text starts at the tag and the colon
//     stands left of the tag, the lines of the mapping lose the indent of
//     the colon and keep their own. So "v: !t\n : 1\n b:\n  c: 1" gives v
//     the text "!t\nnull: 1\nb:\n c: 1". Under a %TAG line that gives the
//     "!!" handle a custom prefix, the text leaves out the tag of the
//     mapping and keeps the line of the tag. The entry about tags under
//     such a line gives the reason. Under "%TAG !! tag:x,2000:",
//     "v:\n  a:\n    !t\n   : b" gives v the text "a:\n  \n null: b" after
//     the %TAG line.
//   - Under a %TAG line that gives the "!!" handle a custom prefix, the
//     text that the decoder hands an unmarshaler leaves out the tag of
//     each collection. It does so in block and in flow style, after an
//     anchor, and inside a flow collection. It writes each "!!" tag other
//     than a secondary scalar tag, such as "!!int" or "!!str", in its
//     verbatim form. Go-yaml reads the token after any tag as its string
//     under such a line. It reads the tag together with that token only
//     when the token is a flow scalar on the line of the tag. Among the
//     "!!" tags, it does so only for the names of the secondary scalar
//     tags. So under "%TAG !! tag:x,2000:" go-yaml refuses "!t\n  a: 1",
//     "!t [1]", "&a !t [1]", "[!t [1]]", and "c: !!u 1". Above the empty
//     key of a block mapping, it reads the "null" of the key as the string
//     of the tag. It refuses the colon after that string. The decoder
//     reads a collection under a tag as the collection. It reads a scalar
//     under "!!u" as a string. So "v: !t\n  a: 1" gives v the text "a: 1"
//     after the %TAG line. "v:\n  c: !!u 1" gives "c: !<tag:x,2000:u> 1",
//     which go-yaml and the decoder read as {c: "1"}. A tag of the core
//     string type keeps its place on a collection, because the decoder
//     reads a collection under it as a string. The line of a left-out tag
//     stays, with its indent and its line comment, so the text keeps its
//     line count. Go-yaml refuses "c: !t\n  1" too. So a tag on a line
//     above its scalar moves to the line of the scalar, after any anchor.
//     That text gives "c:\n  !t 1" with its line count. A tag on a line
//     above an alias of a scalar moves in the same way, so with x
//     anchoring 1, "c: !!u\n  *x" gives "c:\n  !<tag:x,2000:u> 1".
//     Go-yaml's scanner ends a tag at a "," inside a flow collection, also
//     inside the "<>" of a verbatim tag. So there a "!!" tag keeps its
//     text when its verbatim form holds a ",", and go-yaml refuses the
//     text in either form. Go-yaml reads the indicator of a block scalar
//     after a tag as the string of the tag. It reads "c: !<tag:x,2000:u>
//     |\n  x" as {c: "|"}, and it refuses "c: !!u |\n  x". The decoder
//     reads a block scalar under a tag outside the core schema as the same
//     string without the tag. So where the text writes a block scalar, it
//     leaves out such a tag before the scalar, or before an alias of it,
//     as in "c: |\n  x". Inside a flow collection and on the key of an
//     alias, the text writes such a scalar double-quoted after the
//     verbatim form. Go-yaml reads every scalar after a tag as a string
//     under such a line. So it reads a block scalar under a core tag other
//     than "!!str", such as "c: !<tag:yaml.org,2002:binary>
//     |\n  aGVsbG8=", as {c: "|"}, and no text reads as the decoder reads
//     that scalar. The decoder reads an alias of a null under a "!!" tag
//     of such a line as "", and go-yaml and the decoder read "c:
//     !<tag:x,2000:u> null" as {c: "null"}. So the text of such an alias
//     writes `""`, as in "c: \"\"". The decoder reads an alias of an
//     integer, a float, or a bool under such a tag as the string of its
//     value. So with x anchoring 0x10, "c: !!u\n  *x" gives
//     "c:\n  !<tag:x,2000:u> \"16\"".
//   - The text that the decoder hands an unmarshaler writes the colon of a
//     key of a flow mapping whose text ends its line at the column where
//     the document puts it. So "v: {!!str\n  : 1}" gives the text "v:
//     {!!str \"\"\n  : 1}", "v: {!t\n  : 1}" gives "v: {null\n  : 1}", and
//     "v: {? a # c\n  : 1}" gives "v: {? a # c\n  : 1}". Go-yaml writes
//     that colon at the start of its line. Under a block node, a reader
//     that checks the indent of a flow collection refuses that text.
//   - The implicit key of a pair without a colon in a flow mapping can end
//     its line. The text that the decoder hands an unmarshaler then writes
//     the colon on the line of that key, after a blank. So "v:
//     {!!str\n  ,}" gives the text "v: {!!str \"\" :}", and "v: {!t\n  }"
//     gives "v: {null :  }". The text drops the blanks before the line
//     break of the key, because go-yaml refuses a tab before the colon.
//     Go-yaml writes that colon at the start of the next line. Under a
//     block node, a reader that checks the indent of a flow collection
//     refuses that line. With the colon on its line, go-yaml reads a plain
//     "<<" key as a merge key. So such a key, alone or under an anchor,
//     keeps its line break. The text writes the indent of the token after
//     such a key before the colon, so "v: {<< \n  }" gives "v: {<<
//     \n  :  }". The line comment of a plain "<<" key stays on the line of
//     the key, and the colon starts the next line. So "v: {<< # c\n  }"
//     gives "v: {<< # c\n  : null  }", where go-yaml writes "v: {<< :# c\n
//     null# c\n  }". A key with content whose anchor or tag writes its
//     line comment keeps that comment on its line too. The colon starts
//     the next line at the column of the token after the key. So "v: {&x a
//     # c\n  }" gives "v: {&x a # c\n  : null  }". Go-yaml writes the
//     colon at the start of the line. A key that spans lines keeps the
//     comment of its last line the same way, so "v: {&x a\n  b # c\n  }"
//     gives "v: {&x \"a b\" # c\n  : null  }".
//   - The text that the decoder hands an unmarshaler writes the later
//     lines of the value of an anchor past the block node that holds its
//     alias. Go-yaml indents those lines by the indent of the line of the
//     alias. On a line such as "- - a: *x", that indent lies left of the
//     mapping of "a". For "x: &x [1,\n  2]\nv:\n  - - a: *x", go-yaml
//     gives v the text "- - a: [1,\n  2]", which the parser refuses. The
//     decoder gives "- - a: [1,\n     2]". In the text of go-yaml, a line
//     of a block collection there either does not parse or reads as an
//     entry of an outer collection.
//   - The text that the decoder hands an unmarshaler keeps the blanks
//     between a "-" or a `?` and an explicit key on the same line. For
//     "w:\n  - ? k\n    : 1", go-yaml gives w the text "-? k\n  : 1", and
//     the parser refuses it. The decoder gives "- ? k\n  : 1". Go-yaml
//     writes "??" in place of "? ?" in the same way.
//   - Some explicit keys have a node that starts on a later line of the
//     text, and the document does not put a blank after their `?`. The
//     text that the decoder hands an unmarshaler writes a space after the
//     `?` of such a key. Without CommentToMap, the text leaves out a line
//     comment after the `?`. Go-yaml's lexer reads a `?` that ends its
//     line as a plain scalar. For "v:\n  - ? # c\n      ? a\n" and for
//     "v:\n  - ? \n      ? a\n", the decoder gives v the text "- ? \n    ?
//     a\n    :\n  :". The space also follows the `?` of a null key that
//     holds only a tag or an anchor, so for "v:\n  ? # c\n    !!str\n  :
//     1\n", the decoder gives v the text "? \n  !!str\n: 1". With
//     CommentToMap, the text moves a line comment after the `?` to a later
//     line. The node of any other key with such a comment then keeps its
//     own line. A key without a colon in a flow sequence is the exception,
//     and it stays on the line of its `?`. For "v:\n  ? # c\n    ?
//     b\n    ? a\n", the decoder gives v the text "? \n  ? b\n  :\n  ?
//     a\n  :\n: # c". On the line of the `?`, the first line of the node
//     keeps its indent in the document. The lines after it lose the indent
//     of the text, as in "?    ? b\n  :\n  ? a", and the parser refuses
//     that text.
//   - With CommentToMap, the text that the decoder hands an unmarshaler
//     writes the line comment of the first "-" of a block sequence once,
//     after the "-". The parser gives that comment to the sequence and to
//     the entry of the "-", and go-yaml writes it for each. So for
//     "v:\n  - - # c\n      a: 1", go-yaml gives v the text "- # c\n- #
//     c\n    a: 1", which reads as [null, {a: 1}]. The decoder gives "- -
//     # c\n    a: 1".
//   - The text that the decoder hands an unmarshaler writes the comment
//     lines above an anchored or tagged value before the anchor or the
//     tag, as in "-\n  # d\n  &x b". A tag below such lines keeps its line
//     comment. Go-yaml leaves out the comment lines and the line break
//     that ends the line before them. So the anchor or the tag joins the
//     line of the "-" or the colon. It also leaves out the line comment of
//     such a tag, and with it the line break after the tag.
//   - The text that the decoder hands an unmarshaler writes "null" after
//     the dash of an empty sequence item that ends the document. The
//     "null" comes before the blanks, the line breaks, and the comment
//     that end the line of the dash. So `"v:\n  - a\n  -\n"` gives v the
//     text "- a\n- null\n". The scanner copy puts the line breaks that end
//     the input in the dash token. Go-yaml's formatter writes the "null"
//     after them, at the start of the next line, where the parser refuses
//     it.
//   - An anchor on a "<<" merge key, as in "&x <<: {a: 1}", names the key,
//     so each alias of it reads the string "<<". The parser copy puts such
//     an anchor on the key, where go-yaml's parser puts it on the mapping.
//     Go-yaml's decoder reads a merge key node as null. It records the
//     anchor of a key only when it decodes the key, and a merge does not
//     decode its key. So with the tree of the parser copy, go-yaml's
//     decoder refuses the alias in "m:\n  &x <<: {a: 1}\nn: *x" with
//     "could not find alias".
//   - The parser copy can give the line comment after the ":" of a key to
//     a node of the value below the key, as in "a: # c\n  b". The text
//     that the decoder hands an unmarshaler still writes that comment
//     right after the ":". The text of the value of such a key leaves the
//     comment out, also when an alias writes out that value. The text of a
//     block scalar writes the comments that the parser copy moves from the
//     block scalar to its value, after the indicator. So the text stays as
//     go-yaml writes it from the tree of go-yaml's parser, where the key
//     holds the comment.
//   - The parser copy moves some comments of the value of a pair to the
//     foot comment of the pair, as
//     [go.jacobcolvin.com/niceyaml/internal/yamlparse.ValueComment]
//     describes. Those are the comments after the first of a scalar, a
//     flow collection, a block scalar without the keep indicator "+", or
//     the name of an alias. The text that the decoder hands an unmarshaler
//     writes them where the document has them, also above the ":" of an
//     explicit key. The [CommentToMap] option files them as comments of
//     the value. So both stay as the decoder gives them from a tree where
//     the value holds those comments.
//   - The text that the decoder hands an unmarshaler writes the empty
//     lines at the end of a block scalar with the keep indicator "+"
//     without spaces. The parse of internal/docparse gives those lines the
//     indentation of the scalar, so that go-yaml's printer writes them. So
//     the text of such a scalar does not depend on whether a key or a
//     comment line follows the scalar.
//   - The text that the decoder hands an unmarshaler writes in braces each
//     pair of a flow sequence that the document writes without them, as in
//     "[{a: 1}]". The text keeps the document column of each line below a
//     colon, and the value of such a pair can start left of its key. It
//     does so in the document, or because the text before the key on its
//     line is wider than in the document. Go-yaml's parser reads a value
//     of such a pair that starts left of its key as no value, and then
//     refuses the value. It reads a flow mapping without that rule.
//   - In a flow collection, the text that the decoder hands an unmarshaler
//     writes a plain scalar on several lines as a double-quoted scalar on
//     one line, as in {a: "b c"}. The text keeps the document column of
//     each later line. Go-yaml's scanner ends a plain scalar at a line
//     that starts at or left of the last key or "?" that it read, also
//     inside a flow collection.
//   - Under [ResolveAlias], the decoder keeps whether the node that an
//     alias reads holds a mapping or a sequence under its tags, anchors,
//     and aliases. A "!!str" or "!!null" tag refuses such a node, and the
//     check of that tag stops at a node that it read before. Consider a
//     chain of n anchors, where each holds a tag over an alias of the one
//     before, as in "a1: &a1 !!str *a0". The decode of such a chain takes
//     time that grows with n. With go-yaml's walk, that time grows with
//     the square of n.
//   - In a flow collection, the text that the decoder hands an unmarshaler
//     writes a plain key that starts with ":" as a double-quoted scalar,
//     as in {":b":}. Go-yaml's lexer reads that ":" as the value indicator
//     in a flow mapping. The text writes each pair of a flow sequence in
//     braces. So the key of such a pair takes the quotes too, as in
//     [{":b": c}]. The text writes a space for each tab of the blanks
//     right after a scalar that it quotes in a flow collection, so "{:b\t:
//     c}" gives "{\":b\" : c}". Go-yaml refuses a tab between a quoted key
//     and its colon.
//   - The text that the decoder hands an unmarshaler writes "null" for an
//     empty implicit key in a flow collection, as in "[{null: 1}]" for "[:
//     1]". The text keeps the indent of the lines after that key.
//     Go-yaml's parser refuses a ":" right after the "{", the "[", or a
//     "," of a flow collection.
//   - The text that the decoder hands an unmarshaler writes a plain "<<"
//     key under a tag as a double-quoted scalar, as in "!!str \"<<\": x"
//     for "!!str <<: x". The scanner copy reads a "<<" after a tag other
//     than "!" or "!!merge" as a string. The text of an alias key whose
//     anchor holds a plain "<<" quotes it too, as in "\"<<\": y" for the
//     "*a : y" of "x: &a <<". The same holds under a tag, as in "!t *a :
//     y". Go-yaml reads "<<:" as a merge key after a tag, and in place of
//     an alias. It refuses that merge key after a core scalar tag with
//     "unexpected scalar value". After any other tag, it merges a mapping
//     value and refuses a string value. Before a block scalar, the key
//     leaves out a str tag, as in "\"<<\": |" for "!!str <<: |". The same
//     holds for a str tag in the anchor of an alias key, as in "*a : |"
//     for "x: &a !!str <<". Go-yaml refuses a tagged key there with "value
//     is not allowed in this context". The text keeps any other tag, and
//     it writes the quoted "<<" under a `?`, as in "? !t \"<<\" #\n: |"
//     for "!t <<: |". An entry of this list on quoted keys under such a
//     tag covers that text. An explicit key outside a flow collection
//     keeps its plain "<<", as in "? !!str <<". Go-yaml reads that "<<" as
//     a string, and it refuses a quoted explicit key before a block
//     scalar.
//   - The text that the decoder hands an unmarshaler writes a quoted
//     explicit key of a block mapping before a block scalar as an implicit
//     key. The text of "? \"a\"\n: |\n  x" is "\"a\": |\n  x". Go-yaml
//     counts the indent of a block scalar from the column of a quoted key
//     right before its colon. So it reads the content as a new value under
//     the `?`, and it refuses that value with "value is not allowed in
//     this context". The implicit key leaves out the anchors and the str
//     tag of the key, which go-yaml refuses there. An alias key writes the
//     quoted scalar of its anchor. A key on several lines becomes a
//     double-quoted key on one line, because go-yaml refuses an implicit
//     key on several lines. Comments between the `?` and the key move to
//     their own lines above the key, as in "# c\n\"a\": |" for "? #
//     c\n  \"a\"\n: |". The same holds for a comment after the props of
//     the key, as in "? &k # c\n  \"a\"", and for a comment line between
//     the props and the key, as in "? &k\n  # c\n  \"a\"", and for
//     comments after both the `?` and a prop on the next line, as in "#
//     c\n# d\n\"a\": |" for "? # c\n  !!str # d\n  \"a\"\n: |". A comment
//     between the key and the colon keeps the explicit key, which go-yaml
//     reads. A key under any other tag keeps the explicit key and its
//     props. An empty comment follows such a key, as in "? !t 'a' #\n: |",
//     because go-yaml reads that layout. Another entry of this list covers
//     a "!!" tag of such a key.
//   - The text that the decoder hands an unmarshaler writes a "!!" tag
//     outside the secondary scalar tags in its verbatim form on an
//     explicit scalar key of a block mapping. So "? !!foo a\n: x" gives "?
//     !<tag:yaml.org,2002:foo> a\n: x". Go-yaml refuses the "!!" form
//     there with "mapping value is not allowed in this context", also with
//     a quoted key, a comment after the key, or a block scalar for the
//     value. It reads the verbatim form as the decoder reads the "!!"
//     form. The same holds for an alias key whose anchor holds such a tag.
//     It also holds for a key without a colon, as in "? !!foo a". A key of
//     a flow collection keeps the "!!" form, and so does a collection key.
//     Go-yaml refuses either key under the verbatim form too. A "!!merge"
//     tag keeps its "!!" form, because go-yaml reads the verbatim form as
//     a "<<" string key that does not merge. The next entry of this list
//     covers the "<<" key under that tag. A key without a node keeps the
//     "!!" form too, as in "? !!foo\n: x", which go-yaml reads. Go-yaml
//     refuses such a key with an anchor under any tag, as in "? !!foo
//     &k\n: x", as the entry for an explicit key without a node describes.
//   - The text that the decoder hands an unmarshaler writes an explicit
//     "<<" merge key of a block mapping as an implicit key. So "? <<\n:
//     {a: 1}" gives "<<: {a: 1}". The key keeps its props, as in "&m <<"
//     for "? &m <<", "! <<" for "? ! <<", and "!!merge <<" for "? !!merge
//     <<". The scanner copy reads such a "<<" as a merge key. Go-yaml
//     reads a "<<" as a merge key only when the colon follows it on its
//     line. So it reads the explicit key as the string key "<<", or it
//     refuses the key under "!!merge" with "could not find merge key". The
//     ParseBytes of internal/yamlparse reads the key as a merge key, as
//     the scanner copy does. An explicit alias key whose anchor holds a
//     "<<" string writes the "<<" double-quoted, as in "? \"<<\"\n: y" for
//     "x: &a <<\nv:\n  ? *a\n  : y", so each parse reads a string key.
//     Go-yaml refuses such a key before a block scalar. Comments between
//     the `?` and the colon move to their own lines above the key, as in
//     "# c\n<<: {a: 1}" for "? # c\n  <<\n: {a: 1}". A block collection
//     that starts on the line of the colon moves to the next line, as in
//     "<<:\n  a: 1\n  b: 2" for "? <<\n: a: 1\n  b: 2". The props of such
//     a collection stay after the colon, and the collection keeps its
//     column, as in "<<: !!map\n        a: 1" for "? <<\n: !!map a: 1".
//     The props of the first key of the collection go with the key, as in
//     "<<:\n  !!str a: 1" for "? <<\n: !!str a: 1". A collection tag that
//     the text leaves out under a %TAG line of the "!!" handle does not
//     stay after the colon, so the colon of "? <<\n:
//     !<tag:yaml.org,2002:map> a: 1" ends its line. In a flow collection,
//     the key keeps its `?`, and the colon joins the line of the "<<", as
//     in "{? <<: {a: 1}}" for "{? <<\n  : {a: 1}}". Comments between the
//     `?` and the colon move in front of the props of the key there, as in
//     "{? # c\n  <<: {a: 1}}" for "{? <<\n  # c\n  : {a: 1}}". So an
//     UnmarshalJSON method gets the merged mapping, as in {"a": 1} for
//     "v:\n  ? <<\n  : {a: 1}". An alias key whose anchor holds the string
//     "<<" keeps its explicit key, as in "? <<\n: y" for the "? !t *a" of
//     "x: &a <<", and so does a "<<" under a local tag. Both read as a
//     string. Go-yaml refuses an anchored "<<" merge key before another
//     entry of its block mapping, as in "&m <<: {a: 1}\nb: 2", with "value
//     is not allowed in this context". It refuses such a key after another
//     entry, as in "b: 2\n&m <<: {a: 1}", with "non-map value is
//     specified". It refuses an anchored merge key of a flow mapping with
//     "could not find anchor value". The decoder reads each of these texts
//     as the document reads it.
//   - The text that the decoder hands an unmarshaler writes each tag and
//     anchor of an implicit flow key on the line of the node of the key.
//     So "{!!str\n  a: x}" gives "{\n  !!str a: x}", and "{&a\n  !!str a:
//     x}" gives "{\n  &a !!str a: x}". The lines that held the props stay
//     with their comments, so the text keeps its line count. Go-yaml
//     refuses a tag or an anchor of a flow key on a line above the node
//     with "could not find flow map content".
//   - The text that the decoder hands an unmarshaler writes an implicit
//     key with a tag and a plain scalar before a block scalar as an
//     explicit key, as in "? !!str a\n: |" for "!!str a: |". The key keeps
//     its tag and its anchor, as in "? &x !!str a". Go-yaml refuses a key
//     with props and content before a block scalar with "value is not
//     allowed in this context". It reads the key under a `?`. There it
//     refuses a "!!" tag outside the secondary scalar tags, so such a tag
//     takes its verbatim form, as in "? !<tag:yaml.org,2002:foo> a" for
//     "!!foo a: |". Go-yaml refuses a quoted key under a `?` before a
//     block scalar too. So a quoted key under a str tag leaves out the tag
//     and its anchors instead, as in "'a': |" for "&x !!str 'a': |". A
//     quoted key under another tag goes under a `?` with its props, and an
//     empty comment follows it, as in "? !t 'a' #\n: |" for "!t 'a': |".
//     The tag can change the value of the key, so the text keeps it.
//     Go-yaml refuses such a key under a `?` before a block scalar. But a
//     comment after the key ends the count of the indent of the block
//     scalar. So go-yaml reads that text as the decoder reads the pair.
//   - The text that the decoder hands an unmarshaler writes the first key
//     of a block mapping on the line after the collection tag of the
//     mapping. It does so when the value of the key is a block scalar. The
//     decoder reads "!!map a: |\n  x" with the tag on the mapping, as
//     go-yaml reads "!!map a: x". Go-yaml refuses that layout before a
//     block scalar with "value is not allowed in this context". So "!!map
//     a: |\n    x" gives "!!map\n  a: |\n    x", and "- &m !!set a: |"
//     gives "- &m !!set\n  a: |". The key starts its line at the column of
//     the first prop of the mapping. The decoder counts the indentation
//     indicator of the block scalar from that column. The scanner reads a
//     plain "<<" right after the tag as a string, but the decoder and
//     go-yaml read it at the start of a line as a merge key. So that key
//     takes quotes, as in "!!map\n  \"<<\": |" for "!!map <<: |".
//   - The text that the decoder hands an unmarshaler writes the comment
//     lines above a scalar or a block scalar before the value. Go-yaml
//     writes them after the value, so the text can fail to parse or read
//     as a wrong value. The copy gives the document "v:\n  k:\n    #
//     d\n    b\n  j: e\n" a text equal to the document. Go-yaml gives
//     "v:\n  k:    b\n  \n    # d\nj: e\n", which moves j out of v. For
//     the value of "v:\n  a:\n    # d\n    |\n    x\n", the copy gives
//     "a:\n  # d\n  |\n  x\n". Go-yaml gives "a:    |\n\n  # d\n  x\n",
//     which reads a as "\n# d\nx\n". The line comment of such a scalar
//     stays at the end of the value. A tag or an anchor that ends the line
//     of a `?` above such comment lines moves to the line of the node,
//     after the comment lines. So the copy gives "? &k\n  # c\n  a\n: x"
//     the text "? \n  # c\n  &k a\n: x".
//   - The text that the decoder hands an unmarshaler keeps the line
//     comment of the scalar or block scalar node of an explicit key that
//     stands below comment lines. Go-yaml's parser gives those comment
//     lines to the node and drops its line comment, and go-yaml leaves
//     that comment out of the text. The parser copy keeps that comment
//     after the comment lines, except on the header line of a block
//     scalar. So the copy gives the value of "v: [?\n    # c\n    a #
//     d\n  : 1]\n" the text "[{? \n    # c\n    a # d\n  : 1}]", where the
//     colon keeps its own line. In a flow sequence, the comment of a key
//     that a colon follows goes after the key and not after the entry. So
//     the empty value of "[?\n  # c\n  a # d\n  :]" reads as null in the
//     text too. A key without a colon ends its entry. The comment follows
//     the null of the entry after a blank, also when the key has props. So
//     the copy gives the value of "v: [? &k\n    # c\n    a # d\n  ]\n"
//     the text "[{? \n    # c\n    &k a : null # d\n  }]".
//   - Some flow collections stand below comment lines, as the node of an
//     explicit key or as the entry of a block sequence. The text that the
//     decoder hands an unmarshaler keeps the line comment of such a
//     collection. Go-yaml's parser gives those comment lines to the
//     collection and drops its line comment, and go-yaml leaves that
//     comment out of the text. The parser copy keeps that comment after
//     the comment lines. So the copy gives the value of "v:\n  ?\n    #
//     c\n    [a] # d\n  : 1\n" the text "? \n  # c\n  [a] # d\n: 1". The
//     comment of a key that a colon follows goes after the key, also in a
//     flow sequence. In a block sequence, the comment ends the line of the
//     collection, so the next entry starts a line of its own. The copy
//     gives the value of `"v:\n  -\n    # c\n    [a] # d\n  - b\n"` the
//     text "-\n  # c\n  [a] # d\n- b".
//   - The parser copy keeps the line comment of a node below comment lines
//     after those lines, in one comment group, as in "a:\n  # d\n  b # e".
//     Under CommentToMap, the decoder splits such a group by line. The
//     comments above the token of the node form a head comment. The
//     comments on or after that line form one line comment at the path of
//     the node. So the copy files " d" as the head comment of $.a and " e"
//     as its line comment. Go-yaml's parser drops " e". The text that the
//     decoder hands an unmarshaler for an explicit key without a colon in
//     a flow collection takes the line comment of the key from that group.
//   - Some anchors have a node that starts on a later line but prints on
//     the line of the anchor outside a flow collection. The parser copy
//     gives the comment after such an anchor to the anchor, in place of
//     the name of the anchor. Under CommentToMap, the decoder files that
//     comment as a line comment at the path of the node, as in "a: &x #
//     l\n  1". It does so for an anchor after a tag too. The line comments
//     of a scalar or a flow mapping under the anchor, and of each tag and
//     anchor between, join it. So "a: &x # l\n  1 # m" gives the line
//     comment " l" and " m". A sequence files its comments at its own
//     entries. Go-yaml's decoder does not read the comment of the name, so
//     it leaves the comment out. The text that the decoder hands an
//     unmarshaler writes the comments of the anchor on its line after the
//     name, as it writes the comment of the name.
//   - A map key of a type that decodes itself reaches its unmarshaler as a
//     value of that type does, past its `?` and each anchor and through
//     each alias. A tag stays whole with the node under it. Go-yaml hands
//     the unmarshaler the whole key, with its anchor, its `?`, or its
//     alias. So an [encoding.TextUnmarshaler] key under a `?` decodes,
//     where go-yaml fails. A key that the decoder reads through an alias
//     counts against [AliasBudget] as an alias value does. Each node that
//     its unmarshaler reads counts, and so does the text that the decoder
//     writes for it.
//
// The files that sync.sh does not write stand in for the parts of go-yaml
// that the copy needs outside those files. The decode options are copies
// of go-yaml's, because go-yaml's options set the unexported fields of
// go-yaml's own Decoder. The Unmarshal and NodeToValue functions are
// copies of go-yaml's too. The comment, map, validator, and unmarshaler
// types are aliases of go-yaml's types. So a type that implements an
// unmarshaler interface of go-yaml decodes itself through the copy. The
// errors package builds go-yaml's error types, so [errors.As] to a
// [*github.com/goccy/go-yaml.TypeError] matches an error of the copy.
//
// A decode of the copy does not call the functions that
// [github.com/goccy/go-yaml.RegisterCustomUnmarshaler] registers, because
// go-yaml keeps them in unexported package state. Give a decode the
// [CustomUnmarshaler] option instead.
package yamldecode
