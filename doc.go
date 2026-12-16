// Package niceyaml provides utilities for working with YAML documents. It
// builds on [yaml] and [charm.land/lipgloss/v2].
//
// It styles the YAML tokens directly and in one pass, rather than through
// several distinct styling systems.
//
// It also provides an alternative implementation of go-yaml's source
// annotations for errors, and adapters for JSON schema validation.
//
// # Usage
//
// Parse YAML into a [Source], then use a
// [go.jacobcolvin.com/niceyaml/printer.Printer] to render it with syntax
// highlighting:
//
//	source := niceyaml.NewSourceFromString(yamlContent)
//	p := printer.New()
//	lipgloss.Println(p.Print(source.View()))
//
// [NewSourceFromFile] reads a file from disk, and [NewSourceFromFS] reads
// one from an [fs.FS], such as an [embed.FS]. [NewSourceFromReader] reads
// from any [io.Reader], such as standard input.
//
// A Source binds the errors it returns to itself, so they show users
// exactly where the problem is:
//
//	file, err := source.File()
//	if err != nil {
//		// FormatError prints the message and a plain-text excerpt of
//		// the YAML. The excerpt marks the problematic location and
//		// shows two lines of context. err.Error() is the message and
//		// position alone.
//		log.Print(niceyaml.FormatError(err))
//	}
//
// # Architecture
//
// The module separates a YAML document from its rendering, and each part
// lives in a package of its own.
//
// [Source], in this package, is the file. It owns the tokens from go-yaml
// and parses them lazily into an abstract syntax tree (AST), which
// [Source.File] returns. [Source.Documents] returns the root [Node] of
// each YAML document in the file. The Source binds the errors that it and
// its Nodes produce to itself. [Node.Bind] binds an error from any other
// code to the document of the Node, and [Source.Bind] binds one to the
// document that holds its location.
//
// The Source keeps the text it read. [Source.Text] returns that text byte
// for byte, [Source.Offset] converts a position in its lines to a byte
// offset in the text, and [Source.PositionAt] converts a byte offset back.
// A program that replaces a scalar on one line can splice the text at
// those offsets. The [go.jacobcolvin.com/niceyaml/edit] package renames
// keys and sets, moves, and removes values, and it keeps every byte that
// an edit does not change.
//
// [line.Lines] is the content. It holds the tokens line by line, and it
// never changes. [line.View] is one rendering of that content. It shares
// the lines and carries the decoration of the rendering. Annotations hold
// error messages and diff headers, flags mark inserted and deleted lines,
// and overlays apply style spans for highlighting. A Source returns its
// lines from [Source.Lines] and a fresh view over them from [Source.View].
//
// The decoration that a caller adds to one view does not reach the Source
// or any other view, and taking a view does not copy the content.
// [Node.View] is the same view, sliced to the lines of one document, with
// the line numbers they have in the file. Every index and range that a
// view takes is in the coordinates of its lines, and a slice keeps those
// coordinates. The ranges that a
// [go.jacobcolvin.com/niceyaml/finder.Finder] or [Node.Ranges] returns
// therefore apply alike to a view of the whole source and to a slice of
// it.
//
// A view does not have to hold a YAML document. Diffs, for example,
// interleave lines from two revisions and are plain [line.View] values.
//
// [go.jacobcolvin.com/niceyaml/printer.Printer] renders a [line.View] with
// syntax highlighting through lipgloss. It supports word wrapping,
// annotation rendering, and customizable gutters, such as line numbers and
// diff markers. [go.jacobcolvin.com/niceyaml/diff.Differ] compares two
// [line.Sequence] values, each a [line.Lines] or a [line.View], and
// [go.jacobcolvin.com/niceyaml/finder.Finder] searches one.
//
// Themes from [go.jacobcolvin.com/niceyaml/style/theme] provide color
// palettes. Without one, [go.jacobcolvin.com/niceyaml/printer.Printer]
// renders with the dark palette of
// [go.jacobcolvin.com/niceyaml/style.Default], which also returns a
// palette for a light terminal.
//
// # Options
//
// Every constructor of the module takes functional options. Each option
// that sets a value in place of a default keeps that default on a nil
// argument. An interface that holds a nil pointer or a nil func counts as
// nil too. A program that builds a value only on some condition thus
// passes it as it is:
//
//	var gutter printer.Gutter
//	if numbered {
//		gutter = printer.LineNumberGutter()
//	}
//
//	p := printer.New(printer.WithGutter(gutter)) // the default gutter otherwise
//
// Turning a feature off takes a named function or option, such as
// [go.jacobcolvin.com/niceyaml/printer.NoGutter] or
// [go.jacobcolvin.com/niceyaml/finder.Exact], so the off state is visible
// at the call site. The exception is an option whose value is a security
// boundary, such as [go.jacobcolvin.com/niceyaml/schema.WithAccess]. A nil
// there is a bug, such as the result of an ignored error, and the option
// panics rather than fail open.
//
// A check is a value that helps decide whether a document passes, such as
// a [Validator], a matcher, a schema resolver, or the function of
// [WithValueCheck]. A skipped check lets a document pass without the check
// that the program meant to run, so the module rejects a nil check
// everywhere. The function that gets a nil check panics and names itself
// in the message, as [WithValidator], [Node.Validate], and
// [go.jacobcolvin.com/niceyaml/schema.When] do. The options of
// [go.jacobcolvin.com/niceyaml/manifest.NewRegistry] report a nil check
// through the error of NewRegistry instead, beside the other mistakes of
// its options.
//
// A program that checks only on some condition passes a check that passes
// every document, such as the result of [NoValidator] or
// [go.jacobcolvin.com/niceyaml/schema.AcceptAll]. A function that only
// drops warnings, such as the function of
// [go.jacobcolvin.com/niceyaml/manifest.WithWarningFilter], is not a
// check, and the option adds nothing for a nil function.
//
// Every integer limit option, such as [WithByteLimit] or
// [go.jacobcolvin.com/niceyaml/schema.WithLoadLimit], follows one rule. A
// positive limit sets the limit, and a limit of zero or less keeps the
// limit as it is. A program thus passes a field of a configuration as it
// is, and an unset field keeps the default. [NoLimit] turns the check off,
// so the off state is visible at the call site. Given more than once, the
// last option with a positive limit wins.
//
// # Lines
//
// A YAML token can span several lines, as block scalars and multiline
// strings do, but diffing, printing, and searching are much simpler line
// by line. [line.NewLines] splits each multiline token at its line
// boundaries into one part per line. Each part keeps a reference to the
// original token it came from, and [line.Lines.Tokens] reverses the split.
//
// A [Source] splits its tokens this way in its constructor. [Source.Lines]
// returns the result, and [Source.View] returns a view to decorate:
//
//	view := source.View()
//	view.AddOverlay(kind.GenericError, errorRange)
//	view.BlendOverlay(kind.GenericHighlight, matches...)
//	lipgloss.Println(p.Print(view))
//
// The lines hold every token that the module returns, from
// [Source.Tokens], [line.Lines.TokenAt], [line.Line.Tokens], or
// [line.Line.Token]. Treat those tokens as read-only, and call
// [token.Token.Clone] before you modify one. A copy of a token, such as
// one from the [*ast.File] that [Source.File] parses, matches the original
// by its type, value, origin, and position. A token from a node thus finds
// its lines as the original does. The [line] package documents the view
// and its metadata in full.
//
// # Documents
//
// A [Source] holds one YAML file, which is a stream of text with one or
// more documents in it. Its constructor lexes the text. The Source parses
// the tokens the first time a caller asks for the tree or a document,
// through [Source.File], [Source.Documents], or any method that reads
// them. Every later call returns the same tree, the same Nodes, and the
// same errors.
//
// The comments and the %YAML or %TAG directives above a "---" header
// belong to the document below them. The comments after a "..." marker
// belong to the next document. When a document does not follow the marker,
// they belong to the last document. [Node.Preamble] returns the comments
// and directives above the content of a document. A file that opens with a
// license header thus holds one document.
//
// Each document parses on its own, so a YAML syntax error fails only the
// document that holds it. The [Node] of a document that did not parse
// keeps its place among the documents of the file. [Node.Err] returns the
// error of its parse, and so do the methods that Node.Err lists, such as
// [Node.Decode] and [Node.Validate]. [Node.AST] returns nil for it, and
// [Node.View] renders its lines as it renders those of any document.
//
// The scanner can find a syntax error after the first character of a
// token's text, in that text or in the whitespace and line breaks that end
// the token. Such an error names that first character, and not the
// character of the fault. So a tab that indents line 5 of "a:
// |\n  x\n  y\n  z\n\t\n" fails at 2:3, the "x", and yaml.Unmarshal
// reports 5:1. When the token holds only whitespace, the error names the
// start of the next text, or the end of the last line when no text
// follows, as [tokens.Tokenize] places such a token. So "a: |\n\t\n" fails
// at 2:2, after the tab, and "a: |\n\t\nb: 1\n" fails at 3:1, the "b".
//
// The scanner can also find a syntax error in the character right after
// the end of a token, past the whitespace and line breaks that end it. A
// bad escape and a "---" or "..." line inside a quoted scalar give such an
// error. The parse of a Source names the character of the fault for these
// errors, as yaml.Unmarshal does, so "a: \"xyz \\q\"" fails at 1:10, the
// "q". Lines count as [tokens.Tokenize] counts them, so a CRLF is one line
// break. The error of a "---" line inside a quoted scalar names the header
// of the next document, so [Source.DocumentAt] of its position returns
// that document. The error stays bound to the document that holds the
// scalar.
//
// YAML puts a line break between the tag of a block sequence and its first
// "-". Go-yaml's parser refuses a "-" on the line of an anchor, as in "a:
// &x - 1", but it takes one on the line of a tag. So yaml.Unmarshal reads
// "a: !t - 1" as {a: [1]}. The parse of a Source refuses that "-" as it
// refuses the one after an anchor. The document fails with a syntax error
// at the "-", and a line break after the tag fixes it.
//
// A flow collection does not hold a block sequence, and YAML does not
// start a plain scalar there with a "-" and a space. Go-yaml's parser
// takes such a "-" as the start of a block sequence, so yaml.Unmarshal
// reads "[- 1]" as [[1]] and "{a: - 1}" as {a: [1]}. The parse of a Source
// refuses that "-" too. The document fails with a syntax error at the "-".
// The text "[[1]]" holds the nested sequence that the parser reads from
// "[- 1]". A "-" right after an anchor or a tag on its line inside a flow
// collection fails with the error of the anchor or the tag, as in "[&x -
// 1]".
//
// Inside a flow collection, a "-" right before a space, a line break, or a
// flow indicator does not start a plain scalar in YAML. The go-yaml lexer
// reads a "-" right before a ",", a "]", or a "}" as the plain scalar "-",
// so yaml.Unmarshal reads "[-]" as ["-"] and "{a: -}" as {a: "-"}. The
// parse of a Source refuses that "-" with a syntax error at the "-". A
// quoted "-" holds the string that the parser reads. A "-" right before a
// ":" starts a plain scalar, so "{-: 1}" holds the key "-".
//
// YAML ends a plain scalar inside a flow collection at each flow
// indicator, so such a scalar does not hold a ",", a "[", a "]", a "{", or
// a "}". The go-yaml lexer reads a "}" inside a flow sequence and a "]"
// inside a flow mapping into the scalar. So yaml.Unmarshal reads "[a}]" as
// ["a}"] and "{a: b]}" as {a: "b]"}. The parse of a Source refuses that
// scalar with a syntax error at the start of the scalar. A quoted scalar
// holds any flow indicator, as in "['a}']". Outside a flow collection, a
// plain scalar holds a flow indicator after its first character, as in "a:
// b}".
//
// The name of an anchor or an alias does not hold a flow indicator in
// YAML, inside a flow collection or outside one. The go-yaml lexer reads a
// "}" inside a flow sequence and a "]" inside a flow mapping into the
// name. Outside a flow collection, it reads each flow indicator into the
// name. So yaml.Unmarshal reads "[&x} 1, *x}]" as [1, 1] and "a: &x, 1" as
// {a: 1}. The parse of a Source refuses such a name with a syntax error at
// the "&" of the anchor or the "*" of the alias.
//
// Inside a flow collection, a ",", a "]", or a "}" ends the name of an
// anchor or an alias, and a ":" after it reads as after any other flow
// indicator. The go-yaml lexer reads a ":" after such a "]" or "}" as a
// plain scalar, so yaml.Unmarshal refuses "{K: &X A, ? [*X]: 1}". It reads
// the ":" after such a "," into the next key, so yaml.Unmarshal refuses
// "{K: &X A, L: *X,M: 1}". The parse of a Source reads the first text as
// {K: A, [A]: 1}, as it reads "{K: &X A, ? [*X ]: 1}". It reads the second
// text as {K: A, L: A, M: 1}.
//
// YAML allows a literal or a folded block scalar only in block context, so
// a flow collection does not hold one. Go-yaml's parser takes one as an
// entry of a flow sequence or as a value of a flow mapping. So
// yaml.Unmarshal reads "[x, >\n  a\n]" as ["x", "a\n"]. The parse of a
// Source refuses such a scalar with a syntax error at its header, the "|"
// or the ">". A quoted scalar in a flow collection can span lines, as in
// "[x, 'a\n  b']".
//
// YAML opens a comment only after white space. A "#" right after the
// chomping or indentation indicator of a block scalar header stays in the
// header. Go-yaml reads that "#" as the start of a comment, so
// yaml.Unmarshal reads "a: >-#c\n  x\n" as {a: x}. The parse of a Source
// refuses that header with a syntax error at its indicator, the "|" or the
// ">". A header that ends the input keeps its last rune, so "a: |#" and
// "a: >-x" without a line break are invalid headers. Go-yaml drops that
// rune and reads both as {a: ""}.
//
// A "#" right after a ",", a "[", a "]", a "{", a "}", a closing quote, or
// the ":" of a JSON-like key does not open a comment either, because no
// white space precedes it. Go-yaml reads a comment there, so
// yaml.Unmarshal reads "[a,#c\n]" as [a] and "key: \"v\"#c" as {key: v}.
// The parse of a Source refuses each with a syntax error at the "#". A "#"
// inside a plain scalar stays text, as in "[a#c]".
//
// YAML reads a line of a flow collection only when the spaces that open
// the line pass the indent of the block node that holds the collection.
// Go-yaml's parser does not check that indent, so yaml.Unmarshal reads
// "key: [a\n]" as {key: [a]}. It reads a "-" at such a line after an
// explicit key as a sequence entry, so it reads "key: {? A\n- B}" as {key:
// {A: [B]}}. The parse of a Source refuses such a line with a syntax error
// at the first character of the line. Where the line continues a quoted
// scalar, the error points at the scalar. A comment line is not part of
// the collection, so it can start at any column.
//
// Outside a flow collection, YAML checks each line of a quoted scalar
// after the first. It reads the line only when the spaces that open it
// pass the indent of the block node that holds the scalar. Go-yaml's
// parser does not check that indent, so yaml.Unmarshal reads "key: 'a\nb'"
// as {key: "a b"}. The parse of a Source refuses such a scalar with a
// syntax error at the scalar. A quoted scalar that is the root node of its
// document can hold its lines at any indent.
//
// Outside a flow collection, YAML indents a block scalar past the block
// node that holds it. Go-yaml's parser reads a block scalar header at the
// column of its key, so yaml.Unmarshal reads "a:\n  b:\n  |\n   foo\n" as
// {a: {b: "foo\n"}}. The parse of a Source refuses a header at or left of
// the column of the key, "?", or "-" that holds the scalar with a syntax
// error at the header. A tag or an anchor before the header on its line
// starts the node, so the parse refuses "a:\n&x |\n foo\n" too. A header
// that opens its document holds the root node, which can start in
// column 1.
//
// YAML reads an explicit key in a flow sequence as a mapping of one pair,
// and a key without a value holds null. Go-yaml's parser refuses that key
// when the pair lacks a value, so yaml.Unmarshal refuses "[? A]" and "[?
// A: ]". The parse of a Source reads each as [{A: null}], as the parser
// reads "{? A}" as {A: null}. The go-yaml lexer reads a ":" right after a
// flow collection and before a "," or a "]" as a plain scalar, so
// yaml.Unmarshal also refuses "[? {A: B}:]". The parse of a Source reads
// it as [{{A: B}: null}].
//
// The value of a quoted key in a flow sequence can start right after its
// ":", as in "[? 'A':B]" and "['A':B]". The go-yaml lexer reads the ":"
// and the text after it as a plain scalar. So yaml.Unmarshal reads the
// first text as [{A: ":B"}], and it refuses the second. The parse of a
// Source reads both as [{A: B}]. It reads "[? {A: B}:C]" as [{{A: B}: C}]
// too, where yaml.Unmarshal refuses the text.
//
// An implicit key of a flow sequence and its ":" stand on one line. So the
// parse of a Source refuses "['A'\n: B]" and "['A' # C\n: B]". The go-yaml
// lexer reads that ":" as an indicator, so yaml.Unmarshal reads the text
// as [{A: B}]. The same holds for an alias implicit key. So the parse of a
// Source refuses "[&X A,\n*X\n: B]", which yaml.Unmarshal reads as [A, {A:
// B}]. The parse of a Source also refuses a quoted implicit key that spans
// lines, as in "['A\n B': C]", which yaml.Unmarshal reads as [{A B: C}].
// The tags and anchors of a quoted implicit key of a flow sequence stand
// on the line of the key too. So the parse of a Source refuses "[&X\n'A':
// B]", which yaml.Unmarshal reads as [{A: B}]. The same holds for a plain
// implicit key. So the parse of a Source refuses "[&X\nA: B]" and "[!T\nA:
// B]", which yaml.Unmarshal reads as [{A: B}]. A plain implicit key with a
// tag or an anchor stands on the line of its ":" too. So the parse of a
// Source refuses "[&X A\n: B]" and "[!T A # C\n: B]", which yaml.Unmarshal
// reads as [{A: B}]. The same holds for a plain implicit key that names a
// number, a boolean, or a null. So the parse of a Source refuses "[1\n:
// B]", "[true\n: B]", and "[~\n: B]", which yaml.Unmarshal reads as [{1:
// B}], [{true: B}], and [{null: B}]. An explicit key can stand on a line
// above its ":", as in "[? 'A'\n: B]".
//
// An implicit key of a block mapping and its ":" stand on one line too,
// whatever the type and the properties of the key. So the parse of a
// Source refuses "!T A\n: B", "'A'\n: B", and "1\n: B", which
// yaml.Unmarshal reads as {A: B}, {A: B}, and {1: B}. A tag or an anchor
// alone on a line above the ":" is not a key, as the paragraph on an empty
// key of a block mapping says.
//
// An implicit key of a flow mapping can stand on a line below its tags and
// anchors. YAML separates the properties of a node in a flow mapping from
// its content with blanks, and those blanks can span lines. Go-yaml's
// parser refuses such a key, so yaml.Unmarshal refuses "{&X\nA: B}",
// "{!T\n'A': B}", and "{&X\nA}". The parse of a Source reads them as it
// reads "{&X A: B}", "{!T 'A': B}", and "{&X A}". Comment lines can stand
// between the properties and the key.
//
// An implicit key of a flow mapping can stand on a line above its ":".
// YAML lets the blanks between such a key and its ":" span lines.
// Go-yaml's parser refuses a plain key there, so yaml.Unmarshal refuses
// "{A\n: B}" and "[{A # C\n: B}]". The parse of a Source reads them as {A:
// B} and [{A: B}]. Both parses read a quoted key or a number key on a line
// above its ":", as in "{'A'\n: B}" and "{1\n: B}".
//
// The value of a flow mapping entry cannot hold a key. Go-yaml's parser
// reads a quoted, alias, or explicit key there as a nested mapping. So
// yaml.Unmarshal reads "{X: 'A': B, Y: C}" as {X: {A: B}, Y: C}. The parse
// of a Source refuses such a value with a syntax error at its first token.
//
// A flow collection can be the implicit key of a pair in a flow
// collection, as in "{[A]: B}" and "[{A: B}: C]". Go-yaml's parser refuses
// the ":" after the "]" or the "}", so yaml.Unmarshal refuses both texts.
// The parse of a Source reads them as {[A]: B} and [{{A: B}: C}], as it
// reads the explicit keys "{? [A]: B}" and "[? {A: B}: C]". In a flow
// mapping, such a key without a ":" holds null, as in "{[A]}". The key of
// a single pair in a flow sequence, its tags and anchors, and its ":"
// stand on one line. So the parse of a Source refuses "[[A]\n: B]". The
// value of that pair can start right after the ":", as in "[[A]:B]".
//
// A flow collection can also be the implicit key of a pair of a block
// mapping, as in "[A]: B" and "- {A: B}: C". Go-yaml's parser refuses the
// ":" after the "]" or the "}", so yaml.Unmarshal refuses both texts. The
// parse of a Source reads them as {[A]: B} and [{{A: B}: C}]. The key
// starts its line, follows a "-", or follows the ":" of an explicit key
// that opens its line, as in "? A\n: [B]: C".
//
// YAML limits an implicit key to one line. So the tags and anchors of a
// flow collection key, the collection, and the ":" stand on one line. Tags
// and anchors on a line above the key belong to the mapping, as "&M" does
// in "&M\n&K [A]: B". The parse of a Source refuses "[A]\n: B" and "[A,\n
// B]: C", where the key spans lines. A block mapping cannot start on the
// line of a key or of a document header. So the parse of a Source also
// refuses `A: [B]: C`, `[A]: B: C`, and `--- [A]: B`. Block context wants
// a blank after the ":", so the parse of a Source refuses "[A]:B" too.
//
// Comment lines can stand between a flow collection key of a flow mapping
// and its tags and anchors, as in "{&X\n# C\n[A]: B}". In a flow
// collection, they can also stand between the "?" or the properties of an
// explicit key and its flow collection, as in "{? &X\n# C\n[A]: B}". In a
// flow sequence, they can stand in front of the flow collection key of a
// single pair, as in "[X,\n# C\n[A]: B]" and "[X,\n# C\n? [A]: B]".
// Go-yaml's parser refuses each of these texts, and so does
// yaml.Unmarshal.
//
// The parse of a Source names every repeated key by its node. So the error
// of "{[A]: 1, [A]: 2}" reads `mapping key "[A]" already defined`. The
// error of "A: &X B\n*X : 1\n*X : 2" names the key "*X". Go-yaml names a
// repeated key by its first token, as "?" in "{? A: 1, ? A: 2}" and "*"
// for an alias key. The parse of a Source compares alias keys by the names
// of their anchors. So it reads "x: &X A\ny: &Y B\nm: {*X : 1, *Y : 2}"
// with m as {A: 1, B: 2}. Go-yaml gives every alias key the same empty
// text, so yaml.Unmarshal refuses that text with `mapping key "*" already
// defined`. The parse of a Source also refuses a repeated key of a flow
// mapping that no ":" follows, as in "{A, A}" and "{A: 1, A}".
// Yaml.Unmarshal reads both texts as {A: null}.
//
// The parse of a Source compares a block scalar key by its content,
// whatever its header. So it reads "? |\n  A\n: 1\n? |\n  B\n: 2" as
// {"A\n": 1, "B\n": 2}, and yaml.Unmarshal refuses that text with `mapping
// key "?" already defined`. The parse of a Source refuses "? |\n  A\n:
// 1\n? >\n  A\n: 2" with `mapping key "A\n" already defined`, and
// yaml.Unmarshal reads that text as {"A\n": 2}.
//
// An explicit key in a block mapping can hold a flow collection, as in "?
// [A]\n: B". Go-yaml's parser refuses the ":" after the "]" or the "}", so
// yaml.Unmarshal refuses that text and "? &X {A: B}\n: C". The parse of a
// Source reads them as {[A]: B} and {{A: B}: C}. Without a ":",
// yaml.Unmarshal reads "? !!map {A: B}" as {null: {A: B}}, where the parse
// of a Source reads {{A: B}: null}. The collection can start on the line
// of the "?", or on a later line right of the "?", as in "? \n  [A]\n: B".
// The ":" of the key stands on a later line than the end of the
// collection. A ":" on the line of the collection makes the collection the
// first key of a compact mapping. So the parse of a Source reads "? [A]:
// B" as a key that holds the mapping {[A]: B}, as YAML does, and
// yaml.Unmarshal refuses that text.
//
// The value of an explicit key in a block mapping takes its indent from
// the ":", as in "? \"K\"\n: |\n  V". Go-yaml takes the indent from the
// quote of the key, so yaml.Unmarshal refuses that text. The parse of a
// Source reads it as {K: "V\n"}.
//
// In a block mapping, the value of an implicit key ends at the column of
// the first tag or anchor in front of the key. Go-yaml ends the value at
// the column of the key's scalar. So yaml.Unmarshal refuses "&X A: B\n  C"
// and "&X A: |\n  V", and the parse of a Source reads them as {A: "B C"}
// and {A: "V\n"}.
//
// An explicit key in a block mapping can hold a block sequence, as in `? -
// A\n  - B\n: C` and `? \n- A\n: B`. Go-yaml's parser refuses the "-", so
// yaml.Unmarshal refuses these texts. The parse of a Source reads them as
// {[A, B]: C} and {[A]: B}. A tag on the line of the "?" can tag a
// sequence at the column of the "?". Go-yaml's parser reads that tag as
// the tag of a null key, so yaml.Unmarshal reads "? !T\n- A" as {null:
// [A]}, and it refuses "? !T\n- A\n: B". The parse of a Source reads them
// as {[A]: null} and {[A]: B}.
//
// An explicit key in a block mapping can hold a compact mapping, as in "?
// A: B\n: C" and "? A: B". Go-yaml's parser reads A as the key and B as
// its value, so yaml.Unmarshal reads "? A: B" as {A: B} and refuses "? A:
// B\n: C". The parse of a Source reads them as {{A: B}: C} and {{A: B}:
// null}. The first key of the compact mapping can be a << merge key. So
// the parse of a Source reads "? <<: {A: 1}\n: C" as {{A: 1}: C}, and
// yaml.Unmarshal refuses that text. It reads "? <<: {A: 1}" as {A: 1}, and
// the parse of a Source reads it as {{A: 1}: null}.
//
// An explicit key in a block mapping can hold a block mapping whose first
// key is an explicit key, as in "? ? A\n: B". Go-yaml's parser refuses the
// inner "?", so yaml.Unmarshal refuses that text. The parse of a Source
// reads it as {{A: null}: B}. The node of the inner key can be a compact
// mapping whose first key is a flow collection, as in "? ? [A]: B", and
// yaml.Unmarshal refuses that text too. The parse of a Source reads it as
// {{{[A]: B}: null}: null}. A tag or an anchor on the line of the outer
// "?" belongs to the mapping below it. Go-yaml's parser reads the tag as
// the tag of a null key, so yaml.Unmarshal reads "? !T\n  ? A\n: B" as
// {null: {A: B}}. It refuses "? &X\n  ? A\n: B" with "could not find
// anchor value". The parse of a Source reads both texts as {{A: null}: B}.
//
// An explicit key in a flow collection can lack its node, and the key then
// holds null. Go-yaml's parser refuses a "?" that a ":", a ",", or the end
// of the collection follows. So yaml.Unmarshal refuses "[? ]", "{? }", and
// "{? : B}". The parse of a Source reads them as [{null: null}], {null:
// null}, and {null: B}.
//
// An explicit key in a block mapping can lack its node too. The key lacks
// a node when only comments follow its "?". It also lacks one when the
// next line starts left of the column of the "?", or at that column with a
// token other than a "-". Go-yaml's parser refuses such a key, so
// yaml.Unmarshal refuses "? " and "? \n: B". It reads "? \nA: B" as {A:
// B}. The parse of a Source reads them as {null: null}, {null: B}, and
// {null: null, A: B}.
//
// The node of an explicit key in a block mapping can hold an anchor and no
// content, with or without tags on the line of the "?". Go-yaml's parser
// does not find the node of the anchor, so yaml.Unmarshal refuses "?
// &X\nA: B" and "? &X\n: B". It reads "? !T &X\nA: B" with the anchor X on
// the null value of the key. The parse of a Source reads the three texts
// as {null: null, A: B}, {null: B}, and {null: null, A: B}. It puts the
// anchor X on the null key.
//
// The anchors and tags of such a key can also stand on lines below the
// "?", right of its column. YAML reads "? !T\n  &X\nA: B" as {null: null,
// A: B}, but yaml.Unmarshal reads it as {null: {A: B}}, with the anchor X
// on the value of the key. It refuses "? &X\n  !T\nA: B" and "?
// !T\n  &X\n: B". The parse of a Source reads the three texts as {null:
// null, A: B}, {null: null, A: B}, and {null: B}. It puts the anchor X and
// the tag !T on the null key.
//
// The node of an explicit key in a block mapping can span lines. Its ":"
// must then stand on a later line than the end of the node. YAML reads a
// ":" on the last line of the node as the colon of an implicit key inside
// the node. An implicit key must stand on one line. The yaml.Unmarshal
// function reads "? A\n  B: C" as {"A B": C}, and the parse of a Source
// refuses it. Both read "? A\n  B\n: C" as {"A B": C}.
//
// The value of an explicit key in a block mapping follows a ":". A line
// comment, a comment line, or a quoted scalar ends the node of the key.
// YAML then refuses a node on a later line right of the "?" when no ":"
// stands before it. The yaml.Unmarshal function reads that node as the
// value of the key. It reads "? A # C\n  [1]" as {A: [1]} and "? 'A'\n  B"
// as {A: B}. The parse of a Source refuses both texts with a syntax error
// at the node.
//
// A "?" before a line break starts an explicit key too. A plain scalar
// starts with "?" only when a character of the scalar follows it, and a
// line break is not such a character. The go-yaml lexer reads that "?" as
// a plain scalar, so yaml.Unmarshal reads "[?\n]" as ["?"] and "?\n" as
// "?". It refuses "{?\n: B}" and "?\n: B". The parse of a Source reads
// them as [{null: null}], {null: null}, {null: B}, and {null: B}. Where no
// key can start, the parse of a Source refuses such a "?". No key starts
// in a flow collection after a ":" or an anchor, right after the ":" of a
// block pair, or right after the "---" of a document header. So the parse
// refuses "{A: ?\n}", "[&A ?\n]", and "A: ?\n", which yaml.Unmarshal reads
// as {A: "?"}, ["?"], and {A: "?"}. Outside a flow collection, no key
// starts after an anchor or a tag on its line either. YAML does not let a
// block collection start on the line of the properties of its node. So the
// parse refuses `A: &X ?\n` and `--- &X ?\n`. The yaml.Unmarshal function
// reads them as {A: "?"} and "?". The parse also refuses a "?" with a node
// there, as in "A: &X ? B", which yaml.Unmarshal reads as {A: {B: null}}.
// Inside a flow collection, the parse of a Source refuses a "?" right
// before a ",", a "]", or a "}", as in "[?]" and "{x: ?}", which
// yaml.Unmarshal reads as ["?"] and {x: "?"}. Such a "?" starts neither a
// key nor a plain scalar.
//
// In a block mapping, a key can lack its ":". A scalar, an alias, or a
// flow collection on a line below such a key, at the column of the key,
// does not hold the value of the key. It does not hold the value either
// when nothing but a comment follows the ":" on its line. YAML reads such
// a node as the start of a new entry, so the node must be a key with a
// ":". A "-" at that column holds the value only after a ":", as in "A:\n-
// B". So yaml.Unmarshal reads "A:\nB" as {A: B} and "? A\n- B" as {A:
// [B]}, and the parse of a Source refuses both texts with a syntax error
// at the node.
//
// A tag or an anchor without content leaves the value of a key empty in
// the same way. The properties can end the line of the ":", stand on later
// lines right of the column of the key, or follow the tag of an explicit
// key without a ":", as in "? !T &X". A scalar, an alias, a flow
// collection, or a block scalar on a later line at the column of the key
// then starts a new entry. So yaml.Unmarshal reads "A: &X\nB" as {A: B},
// and the parse of a Source refuses the text with a syntax error at B. The
// same holds for "A: !T\nB" and "A: !!seq\n[B]". A "-" at that column
// holds the value after a ":", so "A: &X\n- B" reads as {A: [B]}.
//
// A single pair in a flow sequence can lack its value too. Go-yaml's
// parser refuses the pair when a "," or a "]" follows its ":", so
// yaml.Unmarshal refuses "[A: ]" and "[A: , B]". The go-yaml lexer keeps a
// ":" right before a "," or a "]" in the plain scalar, so yaml.Unmarshal
// reads "[A:]" as ["A:"]. The parse of a Source reads each of these pairs
// as {A: null}.
//
// The key of a single pair in a flow sequence can be empty, and the key
// then holds null. Go-yaml's parser refuses a ":" right after the "[" or a
// "," of the sequence, so yaml.Unmarshal refuses "[: B]" and "[A, : ]".
// The go-yaml lexer reads such a ":" before a "," or a "]" as a plain
// scalar, so yaml.Unmarshal reads "[:]" as [":"]. The parse of a Source
// reads them as [{null: B}], [A, {null: null}], and [{null: null}]. The
// key of a pair in a flow mapping can be empty as well. Go-yaml's parser
// refuses a ":" right after the "{" or a "," of the mapping. So
// yaml.Unmarshal refuses "{: B}" and "{A: B, : C}", and the parse of a
// Source reads them as {null: B} and {A: B, null: C}. The key of a pair in
// a block mapping can be empty too, when no key stands before its ":" on
// its line. The parse of a Source reads ": B" and "A: B\n: C" as {null: B}
// and {A: B, null: C}, and yaml.Unmarshal refuses both texts. Tags and
// anchors alone on lines above such a ":" belong to the mapping that it
// starts, as YAML reads them. So the parse of a Source reads "!T\n: B" and
// "&X\n: B" as {null: B} with the tag or the anchor on the mapping. The
// yaml.Unmarshal function refuses both texts. A secondary scalar tag
// cannot tag a mapping, so the parse of a Source refuses "!!str\n: B",
// which yaml.Unmarshal reads as {"": B}. Properties after an earlier pair
// cannot belong to the mapping, so the parse of a Source refuses "A:
// 1\n!T\n: B" as well.
//
// A ":" right before a "," or a "]" ends the plain value of a pair in a
// flow sequence too. YAML then refuses the text, because the value of a
// pair cannot hold an implicit key. The go-yaml lexer keeps that ":" in
// the value, so yaml.Unmarshal reads "[A: B:]" as [{A: "B:"}]. The parse
// of a Source refuses the text with a syntax error at the value, as it
// refuses "{X: [A: B:]}". A ":" that another character follows stays in
// the value, so "[A: B:C]" reads as [{A: "B:C"}]. A plain value cannot
// start with a ":" that a "," or a "]" follows. The go-yaml lexer reads
// such a ":" as the value, so yaml.Unmarshal reads "[A: :]" as [{A: ":"}].
// The parse of a Source refuses the text, as it refuses "{A: :}".
//
// The value of a pair in a flow sequence can start on a line below its
// key, left of the column of the key. The column of an explicit key is the
// column of its "?". YAML ignores that column, but go-yaml's parser gives
// the key a null there and refuses the value as an entry without a ",". At
// the column of the key, the parser also refuses a tag or a flow mapping.
// So yaml.Unmarshal refuses "[A:\nB]", "[A:\n !T B]", and "{X: [? A\n B:
// C]}". The parse of a Source reads them as [{A: B}], [{A: !T B}], and {X:
// [{"A B": C}]}.
//
// A tag or an anchor in a flow collection can stand for an empty value, an
// empty entry of a flow sequence, or the empty node of an explicit key. In
// most of these positions, go-yaml's parser reads a "," or a closing
// bracket after that tag or anchor as its node. So yaml.Unmarshal refuses
// "[A: &X]", "{A: &X, B: C}", "[&X]", "{A: !T }", and "[? &X ]". The parse
// of a Source reads them as [{A: null}], {A: null, B: C}, [null], {A:
// null}, and [{null: null}]. It puts the anchor X or the tag !T on the
// null. A "!!str" or "!!binary" tag holds the default value of its type,
// so "{A: !!str }" reads as {A: ""}. A decode reads a null under either
// tag as that value, so "{A: !!binary }" and "A: !!binary" both read as
// empty bytes. Go-yaml refuses the null under "!!binary". A converting
// tag, that is "!!int", "!!float", "!!bool", or "!!timestamp", holds a
// null, as it does in a block collection, and a decode refuses that null.
// So a decode refuses "[!!int , 1]" and "{A: !!bool }", as YAML does.
// Go-yaml gives such a tag the default value of its type, so
// yaml.Unmarshal reads "[!!int , 1]" as [0, 1]. The empty node of an
// explicit key takes the same reading as a value. So a decode reads "{?
// !!str }" as {"": null}, and it refuses "{? !!bool }". Go-yaml gives both
// keys a null, which the "!!bool" tag refuses. The go-yaml lexer reads a
// "]" right after a tag into the tag, and it refuses a "}" there. So
// yaml.Unmarshal refuses "[A: !T]" and "{A: !T}", and the parse of a
// Source reads them as [{A: null}] and {A: null}.
//
// An anchor at the end of a document can stand for an empty value too.
// Go-yaml's parser refuses the anchor there, so yaml.Unmarshal refuses "A:
// &X", "- &X", and "&X". The parse of a Source reads them as {A: null},
// [null], and null, with the anchor X on the null. The same holds before a
// "---" header or a "..." marker, also past comment lines, as in "&X\n#
// C". A directive below the anchor needs a "..." marker first, as it does
// below a scalar or a collection. So the parse of a Source refuses
// `&X\n%YAML 1.2\n---`. YAML requires the anchor to stand right of the
// column of its key or its "-", so the parse of a Source refuses "A:\n&X"
// and "-\n&X".
//
// The empty node of an explicit key can stand before the ":" of its pair
// too. Go-yaml's parser refuses such a node with an anchor, or with a tag
// such as !T on the line of the ":". So yaml.Unmarshal refuses "{? &X
// !!str : 1}" and "{? !T : 1}", and the parse of a Source reads them as
// {"": 1} and {null: 1}. Go-yaml's parser gives a secondary scalar tag
// there a null, so yaml.Unmarshal reads "{? !!str : 1}" as {"": 1}. A
// converting tag holds a null there too, so a decode refuses "{? !!bool :
// 1}" as yaml.Unmarshal does. The parse of a Source refuses an anchor or a
// tag before the "?" of any pair in a flow collection, as in "[&X ? !!str
// : B]" and "[!T\n ? A : B]". For these texts, yaml.Unmarshal reads "[&X ?
// !!str : B]" with the tag on the key, and it reads "[!T\n ? A : B]" as
// [{A: B}].
//
// An implicit key in a flow collection can hold the same empty node before
// its ":", as in "{!T : A}", "{&X : A}", and "[&X : B]". The parse of a
// Source reads each key as it reads the explicit key "{? !T : A}". So it
// reads those texts as {null: A}, {null: A}, and [{null: B}]. Go-yaml's
// parser reads the ":" as the node of the tag or the anchor, so
// yaml.Unmarshal refuses each text. In a flow mapping, line breaks and
// comment lines can stand between the properties and the ":", as in
// "{!T\n# C\n: A}". The implicit key of a pair in a flow sequence must
// stand on the line of its ":", so the parse of a Source refuses "[!T\n:
// B]".
//
// An implicit key of a block mapping can hold the same empty node before
// its ":", as in "&X : A", "!T : A", and "- &X : A". The parse of a Source
// reads them as {null: A}, {null: A}, and [{null: A}]. A secondary scalar
// tag holds the default value of its type, so the parse reads "&X !!str :
// A\nB: *X" as {"": A, B: ""}. A converting tag holds a null there, so a
// decode refuses "!!int : A", which yaml.Unmarshal reads as {0: A}.
// Go-yaml's parser reads the ":" as the node of the tag or the anchor, so
// yaml.Unmarshal refuses "&X : A" and "!T : A". Its lexer folds the next
// line into the value of such a pair, so yaml.Unmarshal also refuses
// "!!null : A\nB: C". The parse of a Source reads that text as {null: A,
// B: C}. Properties on a line above the ":" belong to the mapping instead,
// as the paragraph on an empty key of a block mapping says.
//
// In a block collection, a secondary scalar tag can end its node without
// content, with or without an anchor before it. The tag then holds a null,
// as it does at the end of the document. So the parse of a Source reads "-
// &X !!str\n- A" as ["", A] and "A: !!null\nB: 1" as {A: null, B: 1}. An
// explicit key can hold an anchor and such a tag on one line, so the parse
// of a Source reads "? &X !!null\n: A" as {null: A}. Go-yaml's parser
// reads the next entry or key as the content of the tag. It also refuses
// the anchor of the explicit key, so yaml.Unmarshal refuses each text. A
// converting tag such as "!!int" refuses the null, so a decode refuses "A:
// !!int\nB: 1", as it refuses "A: !!int".
//
// Go-yaml's parser reads a key of an anchor and then a secondary scalar
// tag in a flow sequence, as in "[&X !!str : A]". But it puts the anchor
// on the single-pair mapping. The parse of a Source puts the anchor on the
// key, as it does for "[? &X !!str : A]". So the parse of a Source reads
// "[&X !!str : A, *X]" as [{"": A}, ""], and yaml.Unmarshal reads it as
// [{"": A}, {"": A}].
//
// The parse of a Source reads a key of a flow mapping that holds only
// anchors and tags, and neither a "?" nor a ":", as its explicit form. So
// it reads "{&X }" as {null: null} and "{!T , A}" as {null: null, A:
// null}, as it reads "{? &X }" and "{? !T , A}". A "!!str" or "!!binary"
// tag holds the default value of its type, so it reads "{!!str , A: B}" as
// {"": null, A: B}. A converting tag holds a null, which a decode refuses,
// so a decode refuses "{!!int , A: B}". Go-yaml's parser reads the ","
// into a key of a lone secondary scalar tag, so yaml.Unmarshal refuses the
// pair after it, and it refuses "{&X }" and "{!T , A}". When a ":" follows
// the anchor or the tag, as in "{&X : A}" and "{!T : A}", the parse of a
// Source reads the key as {null: A}, but yaml.Unmarshal refuses it.
//
// A tag right after a "?" at the end of its line tags the key on the line
// below. Go-yaml's parser reads that tag as the tag of a null key. So
// yaml.Unmarshal reads "[? !t\n A]" as [{null: A}], and it refuses "{?
// !t\n A: B}". The parse of a Source reads the key A with the tag !t in
// both texts, as it reads "[? !t A]", also when a comment follows the tag
// on its line. Comment lines can stand between the tag and the key. So the
// parse of a Source reads "[? !t\n # C\n A: B]" as [{A: B}], and
// yaml.Unmarshal reads it as [{null: null, A: B}]. In a block mapping, the
// key must stand right of the "?". Go-yaml's parser reads the tag there as
// the tag of a null key too, so yaml.Unmarshal reads "? !T\n  A" as {null:
// A}, and it refuses "? !T\n  A\n: B". The parse of a Source reads them as
// {A: null} and {A: B}. The key can also be a collection, as in `?
// !!seq\n  - A\n: B`, which the parse of a Source reads as {[A]: B}. It
// can be a compact mapping whose first key is a flow collection, as in "?
// !T\n  [A]: B\n: C". The parse of a Source reads that text as {!T {[A]:
// B}: C}, and yaml.Unmarshal refuses it.
//
// An anchor right after a "?" at the end of its line anchors the key on
// the line below. Go-yaml's parser refuses the anchor, so yaml.Unmarshal
// refuses "{? &X\n A: B}", "[? &X !T\n A]", and "? &X\n  A\n: B". The
// parse of a Source reads the key A with the anchor X in each text, as it
// reads "{? &X A: B}", also when a comment follows the anchor on its line.
// The key can carry a tag on its own line, as in "{? &X\n !T A: B}". A tag
// can also stand before or after the anchor. Go-yaml's parser reads a tag
// before the anchor as the tag of a null key, so yaml.Unmarshal reads "[?
// !T &X\n A]" as [{null: A}], and the parse of a Source reads it as [{A:
// null}]. In a block mapping, the key must stand right of the "?". When it
// is the key of a pair on its own line, the anchor anchors the mapping
// that the pair starts. So the parse of a Source reads "? &X\n  A: B\n: C"
// as {{A: B}: C}, and yaml.Unmarshal refuses it. The first key of that
// mapping can be a flow collection, as in "? &X\n  [A]: B\n: C", which the
// parse of a Source reads as {{[A]: B}: C} with the anchor on the mapping.
// A block sequence can also stand at the column of the "?", as in "? &X\n-
// A\n: B", which the parse of a Source reads as {[A]: B}. Before any other
// token at or left of the column of the "?", the explicit key has no node,
// so the anchor stands on a null key, as in "? &X\n: B". Comment lines can
// stand between the anchor and the key, so the parse of a Source reads "{?
// &X\n # C\n A}" as {A: null} and "? &X\n  # C\n  A\n: B" as {A: B}.
// Comment lines can also stand between a tag at the end of the line of the
// "?" and an anchor on a later line. So the parse of a Source reads "[?
// !T\n # C\n &X\n A: B]" as [{A: B}] and "? !T\n  # C\n  &X\n  A\n: B" as
// {A: B}.
//
// An anchor before a << merge key on its line anchors the key, as an
// anchor before any other key does. Go-yaml's parser anchors the mapping
// instead, and it refuses the anchor after a "?". So yaml.Unmarshal
// refuses "&X <<: {A: 1}\nB: 2" and "{? &X << : {A: 1}}", and it reads N
// in "M:\n  &X <<: {A: 1}\nN: *X" as {A: 1}. The parse of a Source reads
// the first two texts as {A: 1, B: 2} and {A: 1}, and it reads N as the
// string "<<". Where yaml.Unmarshal reads "M: &X <<: {A: 1}" as {M: {A:
// 1}}, the parse of a Source refuses that text, as both refuse "M: &X A:
// 1". An anchor at the end of the line of a "?" anchors a << on a later
// line too, when the << does not start a pair of a block mapping on its
// line. So the parse of a Source reads "? &X\n  <<\n: {A: 1}" and "{? &X\n
// << : {A: 1}}" as {A: 1}, and yaml.Unmarshal refuses both. In "? &X\n  <<
// : {A: 1}", the << starts a compact mapping, and the anchor names that
// mapping, as it does in "? &X\n  A: B". The parse of a Source reads that
// text as {{A: 1}: null}, and yaml.Unmarshal refuses it.
//
// YAML does not let an alias carry a tag or an anchor, and it gives a node
// one tag and one anchor at most. In a flow collection, the parse of a
// Source refuses the tag and the anchor of an explicit key before an alias
// or a second tag. The refusal holds for either order of the tag and the
// anchor, as in "{A: &Y B, ? &X\n !T !U *Y}", which go-yaml's parser
// refuses too. Go-yaml's parser reads a tag before the anchor as the tag
// of a null key. It puts the anchor on the node in the value of the pair.
// So yaml.Unmarshal reads "{A: &Y B, ? !T &X\n *Y}", "{A: &Y B, ? !T &X\n
// !U *Y}", and "{? !T &X !U A}" as {A: B, null: B}, {A: B, null: B}, and
// {null: A}, and the parse of a Source refuses them. In a block mapping,
// the parse of a Source also refuses a tag of an explicit key above an
// alias, with or without an anchor after the tag. So yaml.Unmarshal reads
// "M: &M X\n? !T\n  *M" as {M: X, null: X}, and the parse of a Source
// refuses it. In a block mapping and in a flow collection, it refuses them
// above a second anchor. So yaml.Unmarshal reads "M: &M X\n? !T
// &X\n  *M\n: C" as {M: X, null: {X: C}} and "? !T &X\n  &Y A\n: C" as
// {null: {A: C}}, and the parse of a Source refuses them.
//
// The parse of a Source also refuses a tag that follows a tag, as in
// "[!T\n !U A]", "[? !T !U A]", "{? !T\n !U A}", and "A: !T\n  !U B".
// Go-yaml's parser reads the first text as A with two tags and the fourth
// as B with two tags, and its decoder drops one tag of each. It reads the
// second text as a null key with two tags and the third as a null key with
// the tag !T. So yaml.Unmarshal reads the four texts as [A], [{null: A}],
// {null: A}, and {A: B}. Comments and one anchor can stand between the
// tags, as in "A: !T &X\n  !U B", which yaml.Unmarshal reads as {A: B}
// too. Outside a flow collection, a tag on a line of its own can tag a
// block mapping whose first key has a tag of its own. So the parse of a
// Source reads "!T\n!U A: B" and "!T &X\n!U A: B" as go-yaml does.
//
// Go-yaml reads a verbatim tag that does not match the production "!<"
// ns-uri-char+ ">" of YAML as a local tag. So yaml.Unmarshal reads "a:
// !<a b" as {a: b}. Such a tag lacks its ">", holds a rune that is not a
// URI character, or holds text after its ">", as in "a: !<a>x b". The
// parse of a Source refuses such a tag with a syntax error at its "!".
//
// YAML also requires a verbatim tag to name a local tag, which starts with
// "!", or a URI, which starts with a scheme and a ":". YAML does not
// resolve a verbatim tag, so "!<!>" names neither. Go-yaml reads "- !<!>
// a" and "- !<$:?> a" as ["a"], and "a: !<a> b" as {a: b}. The parse of a
// Source refuses each such tag with a syntax error at its "!". It reads
// "a: !<!a> b" and "a: !<tag:x> b" as {a: b}.
//
// Go-yaml also reads a tag shorthand that breaks the production
// c-ns-shorthand-tag of YAML as a local tag. Such a tag has a handle
// without a suffix, as "!!" does. Or its suffix holds a rune that is not a
// URI character, a "!", or a flow indicator, as "!café", "!e!a!b", and
// "!a,b" do. So yaml.Unmarshal reads "a: !café 1" as {a: "1"}. The parse
// of a Source refuses such a tag with a syntax error at its "!". A suffix
// can escape such a rune as "%" and two hex digits, as in "!a%21b".
//
// YAML takes the tag and the anchor of a node in either order. Go-yaml's
// parser wants the collection right after a !!map, !!set, !!seq, or !!omap
// tag, so yaml.Unmarshal refuses "a: !!map &x {b: c}". The parse of a
// Source reads it as it reads "a: &x !!map {b: c}", which holds the anchor
// x on the mapping {b: c}. An anchor below the tag that sits on a key, as
// in "a: !!map\n  &x b: c", stays on the key.
//
// A mapping of one pair in a flow sequence holds one key, so a "," comes
// before the key of the next pair. YAML requires each line of a flow
// collection to pass the indent of the block node that holds the
// collection, and it ignores any indent past that. But go-yaml's parser
// reads a key on a line below into the pair. So yaml.Unmarshal reads "[a:
// b\n c: d]" as [{a: b, c: d}], and it reads "[a:\n  c: d]" as [{a: {c:
// d}}]. The parse of a Source refuses each text with a syntax error at the
// key below, at any indent. The text "[a: b,\n c: d]" holds two pairs, as
// in [{a: b}, {c: d}].
//
// YAML reads a "..." at the start of a line as a document end marker only
// when a blank, a line break, or the end of the text follows it. Go-yaml's
// lexer reads the marker whatever follows it. So yaml.Unmarshal refuses
// "...x", reads "...x: 1" as {x: 1}, and reads "...#c" as null. The parse
// of a Source reads them as "...x", {"...x": 1}, and "...#c", as YAML
// does.
//
// YAML allows only "!", "!!", or "!" with one or more ASCII letters,
// digits, or "-" and a final "!" as the handle of a %TAG directive. A
// quoted scalar such as "!e!" is not a handle. Go-yaml's parser does not
// check the handle, so yaml.Unmarshal reads `%TAG !é! !x-\n---\na: 1\n` as
// {a: 1}. The parse of a Source refuses that text with a syntax error at
// the handle.
//
// The prefix of a %TAG directive is a local prefix, which starts with "!",
// or a global prefix, which YAML requires to be a URI prefix. The parse of
// a Source reads a global prefix only when it starts with a scheme and a
// ":", as "tag:x,2000:" does. Go-yaml does not check the prefix, so
// yaml.Unmarshal reads `%TAG !e! Foo/\n---\na: !e!x 1\n` as {a: "1"}. The
// parse of a Source refuses that text with a syntax error at the prefix.
// It also refuses a prefix with a rune that is not a URI character, and a
// quoted prefix, with a syntax error at the prefix. So it refuses `%TAG
// !e! Tag:a>b:\n---\na: !e!x 1\n`, which yaml.Unmarshal reads as {a: "1"}.
//
// YAML forbids a tag with a named handle such as "!e!" unless a %TAG
// directive of the same document declares the handle. A directive governs
// only the document after it. Go-yaml reads such a tag as a local tag, so
// yaml.Unmarshal reads "a: !e!int 3" as {a: "3"}. The parse of a Source
// refuses that text with a syntax error at the tag.
//
// A document that a directive follows, without a "..." marker that ends
// the document first, parses together with the document after the
// directive. A syntax error in either document thus fails both, and both
// return that one error. The two documents also share one count of the
// document byte limit of [WithDocumentByteLimit]. [Source.File] returns
// the errors of the documents that did not parse in one [*SourceError]
// bound to the Source, and [Bindings] yields the error of each document
// from it. Each syntax error matches [ErrSyntax], and each error of a
// document past a limit of the Source matches [ErrLimit]. A text that is
// not UTF-8 does not parse at all. The whole text is one document whose
// error matches [ErrEncoding]. A document that holds a character that YAML
// does not allow, such as U+0001 in "k: x\x01y", fails with an error that
// matches ErrSyntax and not ErrEncoding, because the text is UTF-8.
//
// A document without content is empty, as [Node.IsEmpty] reports. A
// trailing "---" leaves one, as in `name: x\n---\n`. So does a Helm
// template that renders to a comment alone, or to a "---" header with only
// comments below it. In a file that holds a document with content,
// [Source.Documents] skips every empty document, and so do
// [Source.Document], [Source.Decode], [Source.ValidateDocuments], and the
// path resolution of [Source.Bind]. Kubernetes manifests and the output of
// a Helm chart thus decode and validate as they are.
//
// [Source.AllDocuments] returns every document, and [Node.DocumentIndex]
// counts every document. A document below an empty one thus has an index
// larger than its place among the documents that Source.Documents returns.
//
// For a file without content, Source.Documents returns one empty document.
// Files without content include an empty file, a file of only whitespace
// or comments, and a stream of only "..." markers. A file of only empty
// documents is one too, and Source.Documents returns the first of those
// documents. The YAML spec does not find a document in a stream of markers
// alone. Niceyaml departs from the spec so that such a file reads as an
// empty file does. The empty document decodes to the zero value, and a
// schema that requires a mapping rejects it. [SkipEmpty] wraps a validator
// so that it passes an empty document, for a caller whose file might be
// empty as a whole.
//
// # Errors
//
// An [*Error] is what a check knows about a problem: a message, a
// location, and whether the document is at fault, but not the source. A
// validator builds one without holding the document. Binding the Error
// through a [Node] or a [Source] resolves the location against the text
// and produces a [*SourceError]. The message of a SourceError puts the
// position and the path in front of the text, as in "cfg.yaml:4:10:
// $.license: no such file". [Error.Error] returns the message alone. A
// wrapper such as [fmt.Errorf] can thus add context anywhere between the
// check and the binding, and the bound line keeps that context after the
// path.
//
// An error from a method of a [Node], such as [Node.DecodeAt], is bound
// already. A wrapper around it reads as the same wrapper inside the
// binding does. A [Validator] that adds "decode price:" to such an error
// with [fmt.Errorf] thus gets the row "cfg.yaml:4:3: $.price: decode
// price: not found". The row reads the same when the call joins that
// problem with others.
//
// [Problems] yields that problem with "not found" as its
// [ErrorTree.Message] and "decode price" as its [ErrorTree.Context] in
// both cases. A wrapper around several problems is a heading above them,
// and each of those problems reports the text of the wrapper as its
// context too. A report thus carries the same message and the same context
// for a problem, however many other problems the wrapper holds.
//
// The problem is an [*Error] or a binding. An error that holds neither,
// such as the error of [os.Open], is the exception. It keeps the text of
// each wrapper that shares its row in its message. Its context holds only
// the text of the headings above it, as [ErrorTree.Context] describes.
//
// In a join, the [SourceError.Message] of the binding that niceyaml builds
// around the wrapper holds "decode price: not found", and so does the mark
// in the excerpt. [errors.As] on a lone wrapper finds the binding inside
// it, whose message is "not found", so a report reads its fields from
// Problems. The message of the wrapper itself keeps the position behind
// the context, as [fmt.Errorf] wrote it.
//
// An [Invalid], [Unchecked], or [Locate] with a location around such an
// error does not move it, because the binding resolved its location in the
// document. The excerpt then marks the value that the method read, and the
// details of the options still show. A binding whose location did not
// resolve takes the location of the options instead. So does an error of
// another source, such as an included file, and its row then names both
// files.
//
// Each bound problem of a join keeps its own place, whether a source bound
// the whole join or that problem alone. The location of the options does
// not show on it, as [Locate] describes. An included file whose check
// returns several problems thus reads "inc.yaml:1:6: $.key: bad key" and
// "inc.yaml:2:7: $.port: bad port".
//
// Each error plays one of three roles. A problem is one thing wrong, such
// as an Error from [NewError]. A detail from [WithDetails] explains a
// problem, as its reasons or a related location do, and is never a problem
// of its own. A heading stands over several problems, as a join from
// [errors.Join], a summary from [NewSummary], or a wrapper around either
// does.
//
// Every reader follows these roles. [SourceError.Error] prints one line
// per problem, [Problems] yields one node per problem, and [errors.Is] and
// [errors.As] match problems and skip details. [Rebase] and a scoped
// [Node.Bind] give a location to each problem that does not carry one, and
// never to a heading or a detail:
//
//	conflict := niceyaml.NewError("port 80 conflicts", niceyaml.AtPath(portB),
//		niceyaml.WithDetails(niceyaml.NewError("first declared here", niceyaml.AtPath(portA))))
//
//	return niceyaml.NewSummary(fmt.Sprintf("%d violations", len(errs)), errs...)
//
// A location is a path from [AtPath], a position from [AtPosition], a
// range from [AtRange], or a path with a position or a range. A path names
// the value the error is about, and a position or a range names the
// characters at fault. An Error with both binds at the characters and
// names the path in its message without resolving it.
//
// A go-yaml error holds a token. [Node.Bind], [Source.Bind],
// [Node.Validate], and a decode each read that token, whether the error
// comes bare or inside wrappers. A go-yaml error at a token of the parse
// of the document, such as the [*yaml.TypeError] of [yaml.NodeToValue] on
// [Node.AST], binds at that token with the `$` path of its value. A
// go-yaml error at any other token does not carry a location. The tokens
// of another parse, such as the parse of the bytes that an UnmarshalYAML
// method decodes again, are such tokens. So are the tokens of
// [Source.Tokens] and [Node.Tokens], because the Source builds them apart
// from its parse. [AtToken] locates an [Error] at a token of
// Source.Tokens.
//
// A decode words each rejection of the decoder as the Decoding section
// describes. A bare go-yaml error from an UnmarshalYAML method at a token
// of the document is such a rejection. Every other go-yaml error takes its
// own message without the excerpt that go-yaml draws, so the message is
// one line. That message escapes each control character, as the message of
// a decode does. [errors.As] still finds the go-yaml error, and a program
// that prints that error itself prints the excerpt of go-yaml.
//
// Each wrapper above the go-yaml error takes the shorter, one-line text in
// its own message, whether [fmt.Errorf] builds it or its Unwrap method
// returns one error or several. The wrapper takes the shorter text only
// when its message copies the full text of go-yaml unchanged. Wrappers
// that rewrite that text, such as one that indents each line or one that
// quotes the text with %q, keep the excerpt of go-yaml in their messages.
//
// A join leaves each of its branches to a binding of its own and keeps the
// full text of go-yaml in its message. Such a join is an error from
// [errors.Join], or an error of a type of its own whose message lists the
// messages of its branches one per line. A wrapper that [fmt.Errorf]
// builds takes the shorter text even when its message lists its branches
// one per line. The binding of a wrapper above a join prints the shorter
// text of each go-yaml error in that join too.
//
// A path starts at one of two points, as in RFC 9535 JSONPath. A `$` path
// reads from the root of the document, and an `@` path reads from the
// [Node] that binds the error. A check for a type thus writes `@` paths
// from the value it checked. The binding puts the path of that Node in
// front, so every path that a [SourceError] reports starts at `$`. Each
// such path names the same value through any Node of the document.
//
// A path names a map key as the document spells it. [AtData] sets a path
// by the names of decoded data instead, which read from the binding Node
// as an `@` path does. The binding writes the path as the document spells
// it, so a check of decoded values names an entry by its decoded key.
//
// A heading can carry a location, such as a join that [Invalid] locates or
// a summary that [Error.With] locates. Such a heading gives its location
// to each problem below it that does not carry one. A problem with a
// location of its own keeps it, and a detail does not gain one. A lower
// heading that does not have a location takes the location and gives it to
// the problems below it. The nearest heading with a location wins. A
// [Rebase] between the heading and a problem points the problem at its
// base instead, so whichever of the two lies nearer the problem gives it
// its location.
//
// A join does not have a line of its own, so the location of a join shows
// only on the lines of the problems that take it:
//
//	return niceyaml.Invalid(errors.Join(sizeErr, keysErr), niceyaml.AtPath(licensePath))
//	// cfg.yaml:4:10: $.license: file is too large
//	// cfg.yaml:4:10: $.license: too many keys
//
// When every problem of the join carries a location of its own, the
// location of the join does not show.
//
// A located Error around a single located Error follows the same rule. The
// located Error nearest the problem wins, and its location stands whole,
// so a path above it does not join a range below it. A [Rebase] below the
// located Error points a problem without a location at its base, as it
// does for each problem of a join. A summary from [NewSummary] returns a
// lone problem as it is. When errs holds one violation at
// `$.license.owner` that no source bound, the result here still reports it
// at that path, as it does beside a second violation:
//
//	return niceyaml.Invalid(niceyaml.NewSummary(msg, errs...), niceyaml.AtPath(licensePath))
//
// A binding of another source, or a binding whose location did not
// resolve, follows the rule for bindings that [Locate] describes. Such a
// binding takes the location around it when it stands alone, and it keeps
// its own place as one problem of a join or a summary.
//
// [Error.With] replaces the location of the Error it is called on and of
// each located Error on its cause chain. The first heading on that chain
// ends it. Each problem of the heading keeps its own location or takes the
// location that With sets, so a located Error between the two does not
// show. A located heading below a [Rebase] on the chain keeps its
// location, on its own line and on the lines of its problems, as Rebase
// describes. A binding below whose location resolved keeps its location,
// as [Locate] describes. A caller that moves a single problem to a coarser
// place finds its Error with [errors.As] and calls With on it. A caller
// that wants a path beside the range of a helper's Error calls With on
// that Error, which keeps the range.
//
// The code that builds an error declares whether the document is at fault
// for it or the check could not run. A location never decides that
// question. [NewError] and [Invalid] declare a fault. [Unchecked] takes
// the same options, shows an I/O error at the value a check read, and
// declares that the check could not run. [Locate] takes the same options
// and adds the location to an error. It does not declare anything, so the
// fault stays with that error.
//
// The document is at fault for each problem that the parse reports with
// [ErrSyntax], and for each problem that a decode reports with
// [ErrDecode]. Any other error does not declare anything, and a wrapper is
// a fault only when the error it wraps is one. The error of a context that
// ended and a [PanicError] are never faults:
//
//	niceyaml.NewError("license file does not exist", niceyaml.AtPath(p)) // fault
//	niceyaml.Invalid(checkErr, niceyaml.AtPath(p))                       // fault
//	niceyaml.Unchecked(statErr, niceyaml.AtPath(p))                      // check could not run
//	niceyaml.Locate(nameErr, niceyaml.AtPath(p))                         // what nameErr declares
//
// A check is code of the caller that niceyaml runs against a document.
// Each [Validator], [SelfValidator], [SelfValidatorContext], UnmarshalYAML
// or UnmarshalText method, [CustomUnmarshaler] function, and
// [WithValueCheck] function is a check. When a check returns an error that
// does not declare anything, such as a plain I/O error, niceyaml presumes
// the document at fault for it. Such an error from an unmarshaler matches
// ErrDecode too. A check thus keeps its faults when it moves from one kind
// to another. [Node.Validate], [Source.ValidateDocuments], and the
// WithValidator step of a decode presume the fault for the result of a
// Validator. The decode presumes it for the result of each other check.
//
// The presumption covers only the result of a check that niceyaml runs.
// [Node.Bind] binds an error without it, because niceyaml did not run the
// code that returned the error. A direct call to [Validator.Check] does
// not add a presumption of its own. A Check that runs Node.Validate gets
// the presumption from that call. [Each] runs its validator that way, so a
// direct call to its Check presumes the fault for that validator.
//
// An Error from Unchecked on the cause chain of the error that a check
// returns turns the presumption off. An I/O error that a check wraps in
// Unchecked is thus not a fault, and it does not match ErrDecode. An Error
// from Locate leaves the presumption on. An Unchecked around a join turns
// the presumption off for each branch that it heads. An Unchecked in one
// branch turns it off for that branch alone, in a join or in a wrapper
// that has several %w verbs and heads several problems. A declared fault
// still holds anywhere on the chain, so NewError inside Unchecked and
// Unchecked inside Invalid are faults.
//
// When any branch of the result of a check matches [context.Canceled] or
// [context.DeadlineExceeded], niceyaml does not presume a fault for any of
// its branches, with Unchecked or without it. Only a branch that declares
// a fault, as one from NewError or Invalid does, stays a fault. The
// Cancellation section describes that rule. The same holds for the result
// of a check when any branch of it holds a [PanicError].
//
// A wrapper that [fmt.Errorf] builds with several %w verbs heads the
// branches that are problems, as a join does. Each other branch reads as a
// sentinel. The wrapper shows the text of a sentinel, but a sentinel is
// not a problem of its own.
//
// A branch is a problem when it carries a location or errors below it. So
// is a branch that holds an Error that declares a fault, declares that its
// check could not run, or marks a severity. These Errors come from calls
// such as NewError, [NewWarning], Invalid, Unchecked, and [AsErrors]. A
// wrapper with one such branch is that problem, so a sentinel in front of
// a warning leaves one warning:
//
//	return fmt.Errorf("%w: %w", ErrLegacy, niceyaml.NewWarning("legacy layout"))
//
// Readers cannot distinguish a plain error, such as one from [errors.New],
// from a sentinel, so a plain error beside a problem reads as a sentinel
// too. Return separate problems with [errors.Join], or build each with
// NewError, Invalid, or Unchecked. Invalid does not declare anything for
// the error of a context that ended. An Error from Invalid without a
// location around such an error thus reads as a sentinel as well. An Error
// from Locate without a location or details reads as the error it wraps
// does, so one around a plain error reads as a sentinel too.
//
// [IsInvalid] reports whether the document is at fault for every problem
// of an error. A caller reads the answer to pick a status code or an exit
// code. [ErrorTree.IsInvalid] asks the same of one row of a report. One
// problem that is not a fault makes IsInvalid report false for the whole
// error, and a heading or a detail does not decide anything. A
// [PanicError] is a bug in code, but a document can still trigger one in
// go-yaml. A public endpoint that answers such a document with a 4xx
// status thus tests for the PanicError before it asks IsInvalid.
//
// A plain I/O error beside violations in one wrapper with several %w verbs
// reads as a sentinel, so IsInvalid does not count it. IsInvalid counts it
// in a join of the two, and in the wrapper when Unchecked wraps the I/O
// error. A wrapper that is one problem does not declare a fault when a
// branch holds the error of a context that ended. Invalid does not declare
// a fault for that error either.
//
// A check that runs on a value inside a document reports `@` paths that
// read from that value. [Rebase] puts the path of the value in front of
// each `@` path in the tree of an error, details included. It also points
// each problem that does not carry a location at the value itself. A
// heading with a location inside the rebased error gives that location to
// the problems below it instead. A `$` path, a position, and a range stay
// as they are, and rebases compose. A decode rebases what every nested
// [SelfValidator], every nested [SelfValidatorContext], and every function
// from WithValueCheck returns.
//
// A [Node] from [Node.At] or [Node.Nodes] binds an error as a Rebase under
// its own path does. An error that a check binds through the Node of its
// value thus does not need a Rebase. A path names a map key as the
// document spells it, so a base that a program builds from a decoded key
// can miss. For example, the key 0x10 of a map[int]T decodes to 16, and a
// base with the key 16 misses it. [AtData] locates an error by the names
// of decoded data instead. The Node that binds the error writes the path
// as the document spells it, and a Rebase puts its base in front of the
// names.
//
// Binding resolves each location once. A check for a required field names
// a path to a value that the document does not hold. Such a path binds at
// the nearest node that the document holds along it, whatever selector
// misses. A mapping that lacks a key, a sequence too short for an index,
// and a null bind at the key of their entry. A scalar that a path tries to
// enter binds at its own text. A path that enters an alias the document
// cannot follow binds at the alias. One such alias refers to an anchor in
// a reference document. A [SelfValidator], a [SelfValidatorContext], or a
// function from WithValueCheck can return an error below a value that
// decodes itself. Such an error binds at that value when its path does not
// bind at any node of the document, such as a wildcard path.
// [SourceError.Nearest] reports the node in each case.
//
// Any other location that does not resolve costs the binding its position.
// A wildcard path, a path in a document without content, and a line past
// the end of the source are such locations. [SourceError.Unresolved] then
// returns the reason, such as [ErrOutOfRange] for a line that the source
// does not hold, or [ErrPathNeedsDocument] for a path without a single
// document to resolve in. Such a binding names its source in front of the
// message, and [FormatError] prints the reason in place of its excerpt.
//
// An error that is or wraps a [*SourceError] is already bound, unless an
// [*Error] above it carries a location, heads errors, or holds details.
// [Rebase] and every Bind method return a bound error as it is.
//
// The error that [BindValue] returns is the exception. BindValue binds an
// error about a value that did not come from a document, such as the body
// of a request. Its text names each path from that value, as in "$.port: 0
// is less than 1". It does not stand in a document, so a document can
// still place it.
//
// Rebase and every Bind method read that error as the error that BindValue
// built it from. A decode places it at the value whose Validate method,
// ValidateContext method, [Validator], or function from WithValueCheck
// returned it. A wrapper around it keeps its own text, after the position
// and the path. Placing it builds a new error and leaves the error from
// BindValue as it is:
//
//	err := engine.ValidateValue(cfg.Request)
//
//	return doc.Bind(niceyaml.Rebase(err, paths.Doc().Child("request")))
//
// # Error Presentation
//
// [FormatError] prints an error as plain text for a log. The message comes
// first, as a tree with a connector in front of each error below another.
// An excerpt of each source follows, with context lines around each
// location and carets under the offending columns. FormatError looks
// inside the wrappers and joins around every [SourceError], and its output
// does not hold escape sequences:
//
//	log.Print(niceyaml.FormatError(err))
//
// A logger formats an error itself. The %+v verb of an [*Error] or a
// [*SourceError] prints what FormatError prints, and [Error.LogValue] and
// [SourceError.LogValue] give a [log/slog] handler the tree without the
// excerpt. The %+v verb and the LogValue methods show at most
// [ErrorListLimit] problems and count the rest. An error with thousands of
// problems thus reaches a log as a short text, but FormatError renders
// every problem in its tree. [Source.File] and [Source.ValidateDocuments]
// return one SourceError for a file, however many of its documents fail,
// so the cap holds for the errors of a whole file. A program that wants a
// short report from FormatError, [NewErrorReport], or
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError] passes
// [WithProblemLimit]. The report then keeps the first problems of the tree
// and the headings above them, and it counts the rest in
// [ErrorReport.Omitted]. Its excerpts mark only the problems it keeps:
//
//	log.Print(niceyaml.FormatError(err, niceyaml.WithProblemLimit(50)))
//
// The LogValue methods give every error one string, so a log store reads
// the attribute of an error as text. A program that wants the fields of
// each problem in a structured log logs the nodes that [Problems] yields
// under a key of its own. A JSON handler writes each node through
// [ErrorTree.MarshalJSON]. Unlike the string from LogValue, the slice
// holds every problem that Problems yields, each with all of its details.
// A document with thousands of problems thus logs one large record. A
// program that logs errors from untrusted input caps the slice itself, for
// example at [ErrorListLimit] problems:
//
//	problems := slices.Collect(niceyaml.Problems(err))
//	problems = problems[:min(len(problems), niceyaml.ErrorListLimit)]
//	logger.Error("decode", slog.Any("err", err), slog.Any("problems", problems))
//
// An excerpt shows lines of the source to whoever reads the log. A program
// that loads a file with secrets in it creates that [Source] with
// [WithExcerpts] set to false. Every renderer then prints the position,
// the path, and the message of an error that binds there, but not a line
// of the text. A program that writes a text itself, such as the values of
// its environment, creates that Source with [WithPositions] set to false.
// Every renderer then prints the path and the message of an error that
// binds there, but neither a position nor a line of the text.
//
// An excerpt bounds what one line adds to the output. A line longer than
// [DefaultExcerptWidth] columns shows a window of that many columns around
// each location that the excerpt marks on it. An excerpt marks at most
// [DefaultExcerptMarks] problems on one line, and a row below their carets
// counts the rest, as "and 15990 more on this line". A document minified
// onto one line thus adds at most that many windows and caret rows,
// however many problems the line holds. The tree still names every problem
// unless [WithProblemLimit] cuts it. For each renderer, [WithContextLines]
// sets the number of context lines, [WithExcerptWidth] sets that width,
// and [WithExcerptMarks] sets that number of marks.
//
// To build a report for another program to read, such as JSON lines, CI
// annotations, or editor diagnostics, a program walks [Problems]. Problems
// yields one node of the [ErrorTree] per problem, with its details below
// it. A row takes its fields from the node through [ErrorTree.Message],
// [ErrorTree.Context], [ErrorTree.Path], [ErrorTree.Name], and
// [ErrorTree.Position], rather than from its label. The position counts
// from 0, and [position.Position.OneBased] prints it counted from 1, as
// the row shows it. The message is that of the problem alone. The context
// is the text that each wrapper above the problem added, such as "decode
// price", whether the wrapper holds that problem alone or heads several. A
// tool that opens the file, such as an editor, reads [ErrorTree.FilePath]
// in place of the name. [errors.As] on the Err field of the node finds the
// typed error of that problem.
//
// A column counts runes. A language server converts each column with
// [Source.UTF16Column] before it publishes a diagnostic, because a client
// of the Language Server Protocol counts columns in UTF-16 code units.
// [Source.PositionAtUTF16] converts a cursor from the client back to a
// position.
//
// A report in JSON encodes each node. [ErrorTree.MarshalJSON] writes the
// message, the context, the name, the file path, and the path as its text.
// It writes [ErrorTree.Range] counted from 0, as every position in this
// module counts, and does not write the position. The row of a node counts
// from 1, so a problem that the row shows at 2:7 writes a range that
// starts at {"line":1,"col":6}. For a position from [AtPosition], the
// range starts at the content of the token, so a report that needs the
// exact position reads [ErrorTree.Position]:
//
//	enc := json.NewEncoder(w)
//	for problem := range niceyaml.Problems(err) {
//		if err := enc.Encode(problem); err != nil {
//			return err
//		}
//	}
//
// A terminal gets color from
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError], which takes
// the same options:
//
//	p := printer.New(printer.WithWrapWidth(width))
//	lipgloss.Fprintln(os.Stderr, p.PrintError(err, niceyaml.WithContextLines(3)))
//
// FormatError and PrintError both draw the [ErrorReport] that
// [NewErrorReport] builds. The report holds the tree, the excerpt of each
// source, and the bindings that get a reason in place of an excerpt. A
// custom renderer, such as one that writes HTML, draws the same report. It
// reads the row of each node in parts from [ErrorTree.Row], so it can
// style the location, the "warning:" label, and the path apart from the
// text. A renderer that draws plain text reads [ErrorTree.Label] instead.
//
// A bound error keeps its [Source] alive, with every line, token, and
// parse of the file, and so does its report. A program that holds errors
// after it drops their files passes each error through [Detach]. A check
// that prints the errors of every file at the end is one such program. The
// detached error keeps its messages, its locations, and a copy of the
// lines that its excerpts show, and it renders as the error did:
//
//	warnings := niceyaml.NewWarnings()
//	err := source.ValidateDocuments(warnings.Context(ctx), reg)
//	if report := warnings.Report(err); report != nil {
//		errs = append(errs, niceyaml.Detach(report))
//	}
//
// Report returns the warnings of a file that passes too, so the program
// calls it whether or not err is nil. [HasErrors] then tells the report of
// a file that failed from the report of one that only warns. Each file
// gets a collector of its own, because Report returns every warning that
// the collector holds.
//
// Of the lines of its file, a detached error keeps only the lines that its
// excerpts show. Those include the excerpt that go-yaml renders for each
// syntax error and decode error, a fixed number of lines around the token
// of the error. The memory that those lines take thus grows with the
// number of problems and with the context lines around each. It does not
// grow with the length of the file, with two exceptions. One line of a
// scalar that spans several lines carries the value of the whole scalar,
// and the copy of that line keeps that value. A syntax error in a quoted
// scalar with no closing quote keeps the rest of the source.
//
// The program detaches the whole error of a file once, after
// [Warnings.Report] adds the warnings of the collector. When the bindings
// of one source go through separate calls of Detach, they render as
// bindings of separate sources, each under an excerpt of its own. Such a
// binding in the error of a [Locate] result with a location reads as a
// live binding when its source binds the result, as Locate describes. A
// collector keeps the Source of each warning it holds alive until the
// program drops the collector.
//
// Detach rebuilds an error type of the program around detached bindings
// when the type has a DetachErrors method, as Detach describes. An error
// type without the method comes back as it is, and keeps the Source of
// each binding that it wraps.
//
// The marks of an error decorate a [line.View], so this package does not
// depend on the printer. [Annotate] marks every binding of an error on a
// view that holds lines of its source, such as the whole source, one
// document of it, or a diff against another revision. [line.View.Hunks]
// then keeps the marked lines with context around each:
//
//	view := source.View()
//	niceyaml.Annotate(err, view)
//	lipgloss.Println(p.Print(view.Hunks(2)))
//
// [SourceError.Excerpt] returns those hunks for one binding. [Node.Ranges]
// returns the ranges that an error at a path highlights. [Node.PathAt]
// returns the path of the node at a position, for a viewer that names the
// value under its cursor. [Node.PathOf] returns the path of a go-yaml node
// of the document, for an error at a node that a [paths.Resolver] lookup
// or a decode hands out.
//
// A unified diff shows each unchanged line as the line of the after
// revision. An error of the before revision thus marks only the lines that
// the diff deletes from it.
// [go.jacobcolvin.com/niceyaml/diff.Result.UnifiedRow] maps each line of
// the before revision to its row.
//
// # Warnings
//
// A problem is either an error or a warning, and a warning does not make a
// check fail. [NewWarning] takes the options of [NewError], so a warning
// carries a location and details and binds to a [Source] as an error does.
// The nearest severity mark on the cause chain of a problem decides its
// severity. NewWarning, [Node.Warn], [WarnValue], and [AsWarnings] mark a
// warning, [AsErrors] marks an error above each warning, and a problem
// without a mark is an error. AsWarnings keeps the type of the error it
// marks, so a check that warns with an error type of its own gives
// [errors.As] that type. [Invalid], [Unchecked], [Locate], [Rebase],
// [Node.Bind], and [fmt.Errorf] do not add a mark, so a warning stays a
// warning inside them. A warning among the details of an error leaves that
// error an error.
//
// Every reader distinguishes errors from warnings. [HasErrors] reports
// whether an error holds an error, and [IsInvalid] decides from the errors
// and skips the warnings. Each node of an [ErrorTree] reports its severity
// in its Warning field. [errors.Is] and [errors.As] match a warning as
// they match an error. Each renderer writes "warning:" after the position
// of a warning, where compilers put it. A heading that niceyaml writes
// counts each severity, as in "cafe.yaml: 2 errors, 1 warning":
//
//	cafe.yaml: 2 errors, 1 warning
//	|-- 2:1: $.curency~: unknown field "curency"
//	|-- 3:1: warning: $.legacyPricing~: deprecated field "legacyPricing"
//	`-- 4:1: $.wifi~: unknown field "wifi"
//
// A [Validator] reports each warning with Node.Warn and returns only its
// failures. A check that gets a context and not a Node reports each
// warning with [WarnValue] in the same way. Such checks include a function
// of [WithValueCheck], a ValidateContext method of a
// [SelfValidatorContext], and an engine that checks a decoded value, as
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] does. A nested
// call that gets that context, such as [SelfValidateValue], hands its
// warnings to that context too. A Validate method of a [SelfValidator]
// does not get a context, so it returns its warnings beside its errors.
// [Node.Validate], [Source.ValidateDocuments], the Decode methods of Node
// and Source, [Node.SelfValidate], [Source.SelfValidate], and
// [SelfValidateValue] collect the warnings of the checks they run. Each
// such call gives every warning to the [Warnings] collector on its
// context, whether the call passes or fails. Without a collector on the
// context, the call drops its warnings. A decode under [UnknownFieldsWarn]
// fails instead with an error that wraps [ErrNoWarnings], because nothing
// receives the warnings that the caller asked for. The call returns only
// its errors, so a call that returns nil passed, and [errors.Is] on its
// error does not match a warning.
//
// A decode stops at the first step that fails, as the Decoding section
// describes, so its collector gets the warnings of the steps that ran.
// When a [Validator] fails, the decoder and the Validate and
// ValidateContext methods do not run. When the decoder rejects the
// document, the Validate and ValidateContext methods do not run. Rules
// that apply to one call and must report beside the warnings of those
// methods go in functions of [WithValueCheck]. Those functions run in the
// step of the Validate and ValidateContext methods.
//
// The call returns a failure that does not hold a warning as the check
// wrote it. In a result that holds both, the call removes the warnings
// from the joins that [errors.Join] builds and from the wrappers of one %w
// verb that [fmt.Errorf] builds. It keeps those joins and wrappers. An
// error of another type that holds both keeps its type only through a
// WithoutWarnings method. The method returns the error without its
// warnings, as [WithoutWarnings] describes. The call looks for the method
// on the error that the check returns, on the branches of those joins, and
// on the errors that those wrappers wrap. It uses the result of the method
// only when that result holds an error and does not hold a warning. Any
// other error that holds both becomes the join of its errors. Such errors
// include a summary from [NewSummary], an error whose method returns nil
// or its receiver, and an error that [Node.Bind] has bound. That join
// drops the heading and the type of the error, so [errors.As] does not
// find that type.
//
// A [Validator] keeps the type of its failure without such a method. It
// reports its warnings with Node.Warn and returns a failure that holds
// only errors, which the call returns as the validator wrote it. A failure
// that the validator binds with Node.Bind and that still holds a warning
// loses its type, even with the method. A check without a [*Node] that
// reports its warnings with [WarnValue] keeps the type of its failure in
// the same way. A Validate method does not get a context. It returns its
// warnings beside its errors, so a type of its own that holds both needs
// the method.
//
// Each problem keeps its [ErrorTree.Context] through that split. A warning
// that the call removes from a wrapper still reports the text of that
// wrapper, and so does each error of such a join.
//
// A program that prints only the error of a call does not show its
// warnings. A renderer that lists the warnings between the errors, as a
// compiler does, asks [Warnings.Report] for one error that holds both:
//
//	warnings := niceyaml.NewWarnings()
//
//	config, err := doc.Decode[Config](warnings.Context(ctx), niceyaml.WithValidator(reg))
//	if err != nil {
//		return warnings.Report(err)
//	}
//
// When the call passes, its warnings stay in the collector, and
// [Warnings.Err] returns them.
//
// Wherever niceyaml reads a result to decide whether a check passed, a
// result in which every problem is a warning counts as a pass.
// [ChainValidator] thus continues to the next validator after a validator
// that gave only warnings. The decoder step reports each problem as an
// error, whatever it wraps, except the unknown fields that
// [UnknownFieldsWarn] reports as warnings. A value that decodes itself
// thus warns from its Validate or ValidateContext method rather than from
// its unmarshaler.
//
// A wrapper that [fmt.Errorf] builds with several %w verbs heads a warning
// and an Error from [NewError] beside it as two problems, as the Errors
// section describes. A plain error beside a warning in such a wrapper
// reads as a sentinel, so the wrapper is one warning, and a check that
// returns it passes. Join the plain error and the warning with
// [errors.Join], or build the error with NewError, to keep it an error.
//
// A program in strict mode turns each warning into an error by applying
// AsErrors to the report of the call:
//
//	warnings := niceyaml.NewWarnings()
//
//	config, err := doc.Decode[Config](warnings.Context(ctx), niceyaml.WithValidator(reg))
//	if strict {
//		err = niceyaml.AsErrors(warnings.Report(err))
//	}
//
// # Decoding
//
// [Source.Decode] decodes a file that holds one document, and
// [Source.Document] returns the root [Node] of that document.
// [Source.Documents] returns the root of each document of a file that
// holds several:
//
//	for _, doc := range source.Documents() {
//		config, err := doc.Decode[Config](ctx, niceyaml.WithValidator(reg))
//		if err != nil {
//			return err
//		}
//	}
//
// The Node of a document that did not parse returns the error of its parse
// from [Node.Decode]. A loop over the documents thus gets that error
// beside the errors of the documents that parsed.
// [Source.ValidateDocuments] validates every document and returns their
// errors in one [*SourceError]. The Documents section describes syntax
// errors and empty documents.
//
// [Node.Decode] returns a new value, and [Node.DecodeInto] fills one that
// the caller holds. A decode runs these steps in order, and the first step
// that fails ends it:
//
//  1. The target must be a non-nil pointer, or the decode returns an error
//     that wraps [ErrDecodeTarget]. A decode under [UnknownFieldsWarn]
//     must carry a [Warnings] collector on its context, or it returns an
//     error that wraps [ErrNoWarnings].
//  2. For a document that did not parse, the decode returns the error of
//     its parse.
//  3. A decode of a value that holds an alias fails with an error that
//     matches [ErrExcessiveAliasing] when nested aliases make a decode of
//     the document read far more than the document holds.
//     [Node.CheckAliasLimit] returns the same error. The Alias Limit
//     section names the value that a decode of a Node at an alias reads.
//  4. Each [Validator] from [WithValidator] checks the node, in the order
//     the caller gives them.
//  5. For a target that reads text, a decode of a value that holds an
//     alias also counts the text that the decoder writes out. It fails
//     with an error that matches [ErrExcessiveAliasing] when aliases make
//     up too much of that text. The type of the target reads text when any
//     type that a decode into it reaches reads text. Those types include
//     the types of its fields and elements, and the key and value types of
//     its maps.
//  6. The go-yaml decoder fills the target. It fails when the text that it
//     writes for the aliases of the values that read text passes the
//     document byte limit of the [Source]. It also fails when that text
//     nests past the depth limit, as the Limits section describes. The
//     error of either bound matches both [ErrExcessiveAliasing] and
//     [ErrLimit].
//  7. Every value in the result that implements [SelfValidator] or
//     [SelfValidatorContext] validates itself, and each function from
//     [WithValueCheck] or [WithNodeCheck] checks the values of its type.
//     [WithSelfValidation] set to false turns this step off, and
//     [WithSelfValidationOf] set to false skips the methods of one type.
//
// A field that the document leaves out keeps its value. A mapping merges
// into a struct field by field at every depth, and the document replaces a
// slice, an array, a map, or an interface value whole. A null leaves the
// target as it is, unless the target is a pointer or an interface. A null
// without a tag sets a pointer or an interface to nil. A null under a key
// leaves a struct field as it is too, unless the field is a pointer. The
// Defaults section describes the starting value of each value that a
// decode creates.
//
// A field, an element, or a map entry of type [ast.Node], or of a pointer
// to a node type of the go-yaml ast package, gets a node of the document.
// The node is the one that [Node.AST] returns for its place, and at an
// alias it is the content of the anchor. The node prints the text of the
// document, and [Node.DocumentResolver] resolves paths from it. A pointer
// to a node type gets the node under a tag when the tag holds a node of
// that type. A value of a node type that is not a pointer, such as
// [ast.MappingNode], gets a copy of the node of the document. The copy
// prints the text of the document, but it is not the node that [Node.AST]
// returns.
//
// The node that the decoder hands an UnmarshalYAML method is a node of the
// document too, and so is each node inside a type that decodes itself. A
// node inside an anchor of a reference document from [WithReferences] is a
// node of that reference document, which the resolver of the document does
// not know.
//
// A [DecodeOption] sets how one decode runs, and it applies only to the
// call that gets it. A setting that describes the documents, such as
// [WithReferences] or [WithAliasLimit], belongs to the [Source], which
// applies it to every decode and validation of them.
//
// A decode binds each alias to an anchor by the rule of
// [go.jacobcolvin.com/niceyaml/paths.Resolver], which the paths package
// describes. An alias reads the last anchor of its name before it, inside
// the decoded node or outside it. An anchor counts again where its value
// ends, so an alias after it reads it rather than an anchor of its name
// inside its value. An anchor on the value of a `<<` merge key counts for
// an alias elsewhere only when the document does not define another anchor
// of its name before the alias. At each merge key, the anchors inside each
// mapping that the merge key brings in count again. Each alias keeps the
// anchor that the rule binds it to, wherever a decode reads it. When the
// document does not define an anchor of that name before the alias, the
// alias reads one of a reference document.
//
// The decoder of goccy/go-yaml binds some aliases of reused anchor names
// otherwise, so yaml.Unmarshal reads some documents apart from a decode of
// niceyaml:
//
//   - An alias after an anchor on a merge value reads the last other
//     anchor of its name in go-yaml, even one after the alias. In "m: {<<:
//     &x {p: 1}}", "b: *x", and "c: &x 2", go-yaml reads b as 2, and
//     niceyaml reads b as {p: 1}.
//   - At a merge key, go-yaml looks up again each alias inside the mapping
//     that the merge key brings in. In "k1: &k 1", "b: &b {v: *k}", "k2:
//     &k 2", and "m: {<<: *b}", go-yaml reads m.v as 2, and niceyaml reads
//     m.v as 1.
//   - An alias inside the value of an anchor of its name reads null in
//     go-yaml, even after an inner anchor of that name. In "r1: &x0 {z1:
//     [&x0 d, *x0]}", go-yaml reads z1 as [d, null], and niceyaml reads z1
//     as [d, d].
//   - An alias key inside the value of its anchor reads that anchor in
//     go-yaml where a merge key brings it in. In "b: &b {*b : 1}" and "m:
//     {<<: *b}", go-yaml reads m as {"map[null:1]": 1}, and niceyaml reads
//     m as {null: 1}.
//
// A decode reads each `<<` merge key in the order of YAML's merge spec. A
// key of the mapping wins over a key that the merge brings in, before or
// after the merge key. An earlier source or merge key wins over a later
// one. The decoder of goccy/go-yaml lets the later entry in the text win.
// So in "s: &s {a: 1}" and "m: {a: 2, <<: *s}", yaml.Unmarshal reads m.a
// as 1, and niceyaml reads m.a as 2.
//
// The tokenizer of niceyaml reads some constructs as YAML does, where
// go-yaml's lexer reads them otherwise, as
// [go.jacobcolvin.com/niceyaml/tokens.Tokenize] lists them. So
// yaml.Unmarshal reads such a document apart from a decode of niceyaml
// too. In "b: !!str" without a final line break, go-yaml reads b as null,
// and niceyaml reads b as "". In "a: !t" and "  0x10: 1", go-yaml reads
// the key 0x10 under a as "0x10", and niceyaml reads it as 16. In "a:
// !t\t&x 1", go-yaml reads the tag "!t\t&x" on 1 without an anchor, and
// niceyaml reads the tag !t and the anchor x on 1. In "a: &x\t1", go-yaml
// reads the anchor x1 on an empty value, and niceyaml reads the anchor x
// on 1. Go-yaml refuses "&x \ta: 1" for the tab in front of the key, and
// niceyaml reads {a: 1}. Go-yaml refuses "a: 1\n\t\nb: 2" for the tab on
// the blank line, and niceyaml reads {a: 1, b: 2}. In
// "%TAG\t!!\ttag:example.com,2000:app/" followed by "!!int 1 - 3", go-yaml
// drops the directive and reads 0, and niceyaml reads "1 - 3". Go-yaml
// refuses "%FOO a 'x" followed by "---" and "a: 1", because it opens a
// quoted scalar at the quote. Niceyaml reads the quote as a rune of the
// directive, and it reads {a: 1}. Inside a flow collection, go-yaml cuts a
// "-" that starts a line out of the plain scalar on the line above. So it
// refuses `{a: b\n - c}` and reads `{? A\n - B}` as {A: [B]}. YAML folds
// the line into the scalar, so niceyaml reads `{a: "b - c"}` and `{"A -
// B": null}`. Outside a flow collection, go-yaml reads the rest of a plain
// scalar as a folded block after a line that opens with "-". So
// yaml.Unmarshal reads "a: b\n  -c #x\n" as {a: "b -c #x"} and "a:
// b\n  -c: d" as {a: "b -c: d"}, and it refuses "a: b\n    -c\n  -d".
// Niceyaml reads {a: "b -c"}, refuses the second, and reads {a: "b -c
// -d"}.
//
// Go-yaml's parser reads the lines after a tag on an empty value as the
// content of that value, but YAML reads them outside it. So go-yaml reads
// "a: !t" and "b: 1" as {a: {b: 1}}, and niceyaml reads {a: null, b: 1},
// as YAML does. Go-yaml reads the lines after an anchor on an empty item
// the same way, as in "r0:", "- &x0", and "r1: 1". It reads the lines
// after properties on a line below a key the same way too, as in "a:",
// "  &x !t", and "b: 1". Niceyaml gives such properties a null whenever
// the next node stands at or left of the column of the key or the "-". A
// "-" at the column of a key still starts the sequence of the key, as in
// "a: !t" and "- 1".
//
// The [TypeRule] values from [CustomUnmarshaler] and [JSONUnmarshalers]
// set how the types of the program read YAML, so a program gives them to
// the Source with [WithTypeRules]. Every decode of the documents then
// applies them, wherever it runs. That rule covers a decode inside a
// [Validator], the decode function that a CustomUnmarshaler function gets,
// and the map keys that [Node.SelfValidate] spells. It also covers a
// decode in code that did not build the Source, such as a library that the
// program passes the Source to. The rules of [OverrideTypeRules] in a call
// take precedence over them. So a call can replace or remove the function
// of a type and turn the JSON methods off. A program gives the rules of a
// Source from [NewSourceFromLayers] to [MergeTypeRules], as the Layers
// section describes. The [go.jacobcolvin.com/niceyaml/encoder.Marshaler]
// values set how the same types write YAML, for an encode and for the
// edits of the edit package.
//
// When the decoder rejects a value, the decode returns an error that
// matches [ErrDecode] and carries the `$` path of the value. Its message
// describes the document rather than the Go target:
//
//	config.yaml:3:11: $.servers[0].port: expected integer, got string
//
// The kinds that a message names are mapping, sequence, string, integer,
// float, boolean, null, timestamp, binary for a value under a !!binary
// tag, and duration for a [time.Duration]. The message for a number
// outside the range of its type reads "expected integer from 0 to 65535,
// got 70000". The rejection of a key, such as an unknown field, carries a
// path that ends in `~`. The error for a value of the wrong kind matches
// [ErrWrongKind]. The error for a number out of range matches
// [ErrOverflow], and the error for an unknown field matches
// [ErrUnknownField]. Each of them also matches ErrDecode.
//
// The path names the way that the decode read the value, and the position
// names where the document writes it, as for a schema error. A value
// inside an anchor that an alias or a `<<` merge key brings in thus
// reports the path through that alias or merge key, at the position of the
// anchor:
//
//	config.yaml:1:21: $.hours.open: expected integer, got string
//
// The decode of the anchor itself reports the path of the anchor. Where
// the path of a use selects another value, such as a later entry of the
// same key, the error reports the path where the document writes the
// value. So do the rejection of a map key and every rejection that the
// decode cannot tie to a use. A value of a reference document reports its
// path below the alias that reads it, as the References section describes.
// A value below one that a [CustomUnmarshaler] function decodes reports
// its path below that value, even through an alias. The function reads the
// value with each alias and each `<<` merge key written out.
//
// A `<<` merge key can write its source in place, as a mapping or a
// sequence of mappings. The path of a value there names the entry in the
// mapping that holds the merge key, as a path through the merge reads it.
// `server: {<<: {port: x}}` thus gives `$.server.port`. The path does not
// name the merge key or an index of a sequence there.
//
// Another entry of the key can take that path. Such an entry lies in the
// mapping that holds the merge key, or in an earlier source of the same
// merge key. The path then goes through the merge key instead, and through
// the index of the source in a sequence of sources. In a decode into
// map[string]map[string]int, `server: {<<: {port: x}, port: 1}` thus gives
// `$.server.<<.port`, and `server: {<<: [{port: 1}, {port: x}]}` gives
// `$.server.<<[1].port`.
//
// The decoder goes on past each value that it rejects, and the decode
// reports every problem together, in the order of the source:
//
//	app.yaml: 3 problems
//	app.yaml:1:1: $.replcas~: unknown field "replcas"
//	app.yaml:2:10: $.timeout: expected integer, got string
//	app.yaml:4:11: $.servers[0].port: expected integer, got string
//
// The error is a summary from [NewSummary] that heads one error per
// problem, and [ErrorTree.Problems] yields those errors. For a document
// with one problem, the decode returns that problem alone. A value that
// several aliases or `<<` merge keys read gives one problem for each use
// that the decoder rejects, each with the path of that use. Unknown fields
// under [UnknownFieldsReject] join the other problems.
//
// The decoder of a map stops at a key that it rejects, and at a `<<` merge
// key whose sources it rejects. It reports the problems of the entries
// before that key alone. The decoder also stops at a tag that does not
// convert its value, before it reads any value. A value validates itself
// only after the decoder accepts the document.
//
// A decode that fails calls each unmarshaler once. The decoder reports the
// problems below a value that decodes itself through the callback of the
// decoder, such as an UnmarshalYAML method that decodes into a second type
// with the same fields.
//
// The decoder returns the error of a value that decodes itself without a
// token of the source. Such a value has an unmarshaler method that the
// decoder calls, a function from [CustomUnmarshaler], or the type
// [time.Duration]. The decoder hands back the node of that value with its
// error, and the error binds at the path on which the decoder read the
// value:
//
//	config.yaml:7:14: $.servers[1].timeout: time: invalid duration "soon"
//
// An unmarshaler can return the error of its callback for a value inside
// its own, unchanged or wrapped in text of its own. When the error of the
// inner value carries a location, such as an `@` path, the error binds at
// the inner value. A wrapped problem that the decoder found below the
// inner value binds at the path on which the decoder read it, with the
// text of each wrapper. When the callback returned several problems, the
// text of the unmarshaler heads them at the value of the unmarshaler. Any
// other error of the unmarshaler binds at its own value. For a value
// inside an anchor of a reference document, the error binds at the alias
// that reads the anchor, as the References section describes.
//
// An `@` path in an [*Error] from an unmarshaler reads from the value of
// that unmarshaler. The error stays in the chain beside ErrDecode, unless
// it holds an Error from [Unchecked], as the Errors section describes. An
// error of an unmarshaler that holds the error of an ended context comes
// back as it is, without a location.
//
// The self-validation walk decodes map keys again to spell them. Each
// unmarshaler that such a decode runs gets a context without the
// [Warnings] collector of the call. The collector thus gets only the
// warnings that the unmarshalers hand to the context of the decoder step.
//
// The decode recovers a panic in the go-yaml decoder and in the
// unmarshalers it calls. A panic ends the decode, which returns the panic
// alone as an error that holds a [PanicError]. That error binds at the
// first token of the node. It does not match ErrDecode, and [IsInvalid]
// does not report it. The decode also recovers a panic in a Validator, in
// a Validate or ValidateContext method, and in a function from
// [WithValueCheck] or [WithNodeCheck]. It returns such a panic as the
// error of the check that panicked, so the error binds where an error of
// that check binds.
//
// A Source from [NewSourceFromLayers] runs these steps once on the merged
// document, as the Layers section describes.
//
// # Defaults
//
// [Node.Decode] starts from the value that [Source.Defaults] returns, and
// [Node.DecodeInto] starts from the value that the caller passes. A caller
// fills that value with Source.Defaults, or with [Source.DefaultsInto] for
// a type that it holds as a [reflect.Type]. A decode also creates values.
// It creates each element of a slice or an array, each key and value of a
// map, and the target of each pointer that the document fills. Each starts
// from the defaults of its type, which [TypeDefaults] sets:
//
//	var rules = []niceyaml.TypeRule{
//		niceyaml.TypeDefaults(func(s *CafeSpec) {
//			s.Seats = 20
//			s.Kitchen.Port = 9101
//		}),
//		niceyaml.TypeDefaults(func(p *Printer) {
//			p.Port = 9100
//		}),
//	}
//
// The defaults of a type start from its zero value, and each struct field
// takes the defaults of its own type. Then the function of the type runs,
// so a parent wins where its function writes. With these rules, each
// Printer defaults to port 9100, and the kitchen printer of a CafeSpec
// defaults to port 9101.
//
// A call takes the rules with [OverrideTypeRules], and a Source with
// [WithTypeRules]. Defaults on the Source reach every decode of its
// documents, such as the decode inside a [Validator] and one in a library
// that the program passes the Source to. Give defaults to the Source only
// when every such decode must see them. A [Validator] that checks whether
// the document writes a key reads a default as if the document wrote it. A
// step that writes decoded values back writes the defaults into the file.
// TypeDefaults[T](nil) in OverrideTypeRules removes the function of T
// alone, and each struct field of T still takes the defaults of its own
// type. A call that must see the document without the defaults of the
// Source removes the function of each type that its value holds. A rule
// about the value that a decode returns, defaults included, belongs in
// [WithValueCheck] or in a Validate method, which run on that value.
//
// A value that the decode creates starts from its defaults, as the
// Decoding section describes. A null element or map value holds the
// defaults of its type, and a null sets a pointer to nil. The target of a
// pointer that already points to a value, such as one that a function of
// TypeDefaults sets, starts from that value. The value it pointed to stays
// as it was.
//
// A struct field that an inline tag flattens can share its key with a
// field of the struct that holds the inline struct. The document then sets
// only the outer field, and the inline field keeps the value that it
// starts from. That start is its defaults, or the value that the target of
// [Node.DecodeInto] holds.
//
// A value that decodes itself, through an unmarshaler method or a
// [CustomUnmarshaler] function, starts from its defaults too. Its
// unmarshaler decides what to keep. The decode calls each unmarshaler
// once, on the value that it starts from.
//
// The go-yaml decoder can give the place of an alias the value that its
// anchor decoded to. The two places then share each map, slice, and
// pointer target inside that value. For example, the anchor of this
// document decodes into the api service of a map of service structs:
//
//	services:
//	  api: &common {env: {LOG: info}, retry: {codes: [500]}, hooks: [{codes: [1]}]}
//	  worker: *common
//
// The worker service then shares the env map, the retry target, and the
// hooks slice of the api service. A program that changes a decoded value
// in place must not assume that no other place holds the value.
//
// The place of an alias takes the value of its anchor when it starts from
// the value that the place of the anchor started from. The place then also
// shares each map, slice, and pointer target that the defaults of the
// place of the anchor set. A place that starts from another value decodes
// the anchor again from its own start. Such a place can be a struct field
// that the function of its parent sets, or one that the target of
// [Node.DecodeInto] holds.
//
// The decode compares the start of the place of the alias with a copy of
// the start of the place of the anchor, made before it decodes the anchor.
// A method that writes into the exported fields of its start thus leaves
// the comparison as it was. The copy shares the unexported fields of
// structs. A method that writes into an unexported map or pointer target
// of its start thus can make an alias after it decode the anchor again.
// Two funcs count as equal when they run the same code, such as two funcs
// from one function literal. Two NaN floats count as equal too.
//
// Two values of one type that the decode creates, such as two elements,
// count as places with one start. The decode does not call the function of
// the type to compare them. The api and worker services of that document
// thus share one retry target when TypeDefaults gives the type of the
// retry target a function.
//
// Places of two types start from one value only when both start from zero.
// A field of a map type with defaults thus decodes the anchor again at an
// alias whose anchor sits in a field of type map[string]any.
//
// For example, a document holds `s: &s {q: {codes: [1]}}` and `r: *s`, and
// it decodes into a struct whose field s comes before its field r. The
// function of that struct type sets the name and the labels map of s.q.
// The place r starts from zero, so the decode decodes the anchor again for
// r. The value at r then holds neither that name nor that map.
//
// The api and worker services of a second document merge one anchor:
//
//	x-common: &common {env: {LOG: info}, retry: {codes: [500]}, hooks: [{codes: [1]}]}
//	services:
//	  api: {<<: *common, image: api}
//	  worker: {<<: *common, image: worker}
//
// The two services get an env map, a retry target, and a hooks slice of
// their own, with TypeDefaults and without it. So do two services that are
// aliases of that anchor, as in `services: {api: *common, worker:
// *common}`.
//
// A panic in a function of TypeDefaults makes the decode return an error
// that holds a [PanicError].
//
// # Validation
//
// A [Validator] checks a node before the decode, as a JSON schema does. A
// [SelfValidator] checks a decoded value afterward, and so do a
// [SelfValidatorContext] and a function from [WithValueCheck] or
// [WithNodeCheck]. [Node.Validate] runs a Validator without decoding. A
// [go.jacobcolvin.com/niceyaml/schema.Schema] checks a node against one
// JSON schema, and a [go.jacobcolvin.com/niceyaml/schema.Registry] picks
// the schema for each document.
//
// [MultiValidator] runs several validators and reports every failure, so
// it suits independent rules. [ChainValidator] stops at the first
// validator that fails, so it suits a check that needs an earlier check to
// pass. A decode runs the validators of repeated WithValidator options as
// ChainValidator does:
//
//	err := source.ValidateDocuments(ctx, niceyaml.MultiValidator(schema, names))
//
// Every function that takes a Validator panics for a nil one, as the
// Options section describes. The Validator from [NoValidator] passes every
// node, so a program that validates only on some condition passes it where
// it does not have a check:
//
//	v := niceyaml.NoValidator()
//	if strict {
//		v = schema
//	}
//
//	err := source.ValidateDocuments(ctx, v)
//
// A validator writes its errors from the Node it gets, so an `@` path
// reads from that Node. The decode or the Node.Validate call that runs the
// validator binds the result as [Node.Bind] binds an error. An error that
// the validator bound itself comes back unchanged only when two conditions
// hold. The document is at fault for each of its problems already, and the
// error does not hold a warning. The call presumes the fault on any other
// bound error, as the Errors section describes.
//
// The validators of niceyaml bind their errors in [Validator.Check] the
// same way, at the Node that Check got. A validator can thus call Check of
// one of them on an element and return the result, and the error names the
// element. A type that the program writes can return its errors from Check
// unbound. A validator that returns such a result for an element reports
// it at the wrong value. A validator that runs a validator it did not
// write on a Node that it picks thus calls Validate on that Node, so the
// error binds there.
//
// [Each] runs a validator on every Node that a path selects, such as each
// element of a list. It binds each failure at the Node that its validator
// checked:
//
//	items := paths.Current().Child("items").IndexAll()
//	err := source.ValidateDocuments(ctx, niceyaml.MultiValidator(schema, niceyaml.Each(items, reserved)))
//
// A program passes a check of the decoded values of one type to the decode
// with [WithValueCheck]. WithValueCheck suits a rule that applies to one
// call. It also suits a check of a type from another package, because the
// program cannot add a Validate method to that type. A type that the
// program owns and whose check needs the context of the call implements
// SelfValidatorContext instead. The decode runs the function on every
// value of the type in the result, in the step where the values validate
// themselves:
//
//	allowed := niceyaml.WithValueCheck(func(ctx context.Context, p *netip.Prefix) error {
//		ok, err := tenant.Allows(ctx, *p)
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		if !ok {
//			return niceyaml.NewError("prefix not allowed")
//		}
//
//		return nil
//	})
//
//	cfg, err := doc.Decode[Config](ctx, niceyaml.WithValidator(schema), allowed)
//
// A validator that reads decoded data decodes the node itself with
// [Node.Decode], and a decode does not pass its options to the validators
// it runs. The decode of the validator still applies the rules of
// [WithTypeRules], which belong to the Source. A check that runs after
// Decode returns, such as one that runs its I/O in parallel, locates each
// finding with [AtData] and binds the findings with Node.Bind. The decoder
// respells some keys, so the key 0x10 sets the member 16. The binding
// reads the names of decoded data as the decoder does. A check of the data
// thus reports a finding where a schema reports a violation of the same
// value. A check that needs the path of a finding and not an error reads
// it from [Node.DataLocator].
//
// Every check follows one rule for the fault of the document, as the
// Errors section describes. When a validator, a Validate or
// ValidateContext method, or a function from WithValueCheck returns an
// error that does not declare anything, niceyaml presumes the document at
// fault for it. A check thus keeps its faults when it moves from one kind
// to another. A check that cannot run, such as one whose I/O fails, wraps
// its error in [Unchecked] so that [IsInvalid] does not report it:
//
//	allowed := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
//		ok, err := tenant.Allows(ctx, n.FilePath())
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		if !ok {
//			return errors.New("tenant may not deploy this file")
//		}
//
//		return nil
//	})
//
// A schema reports each violation as a fault. When the schema itself fails
// to load, its error comes inside Unchecked, so IsInvalid distinguishes
// the two. The presumption skips a result that matches [context.Canceled]
// or [context.DeadlineExceeded], as the Cancellation section describes. It
// skips a result that holds a [PanicError] too.
//
// A decode calls Validate on every value in the result that implements
// SelfValidator, and ValidateContext with the context of the call on every
// value that implements [SelfValidatorContext]. On a type that declares
// both methods, it calls ValidateContext alone. It then calls the
// functions from WithValueCheck for the type of the value, in the order
// the caller gives them. The values below a value validate first. Every
// check runs on every value of its type, whatever any other check returns,
// and the decode reports the failure of each check. A document with a
// problem at several depths thus reports all of them in one decode, the
// checks of a parent among them.
//
// A check therefore guards each precondition that it reads, because a
// check below it or before it might have failed. A Validate method returns
// nil when a field that it depends on is empty, and lets the check of that
// field report the problem:
//
//	func (d Database) Validate() error {
//		if len(d.Replicas) == 0 {
//			return nil
//		}
//
//		...
//	}
//
// A function from WithValueCheck that must not run on a value that fails
// its own Validate calls Validate first and returns nil when [HasErrors]
// reports an error in the result:
//
//	func(ctx context.Context, d *Database) error {
//		if niceyaml.HasErrors(d.Validate()) {
//			return nil
//		}
//
//		...
//	}
//
// The result of a Validate that only warns is not nil. A guard that tests
// it against nil thus skips the function on every value that only warns. A
// check that repeats a check below it reports a second error for the same
// problem, so each check reports only what it checks itself.
//
// A type that declares ValidateContext keeps a Validate for code outside
// niceyaml that calls that method, and that Validate calls ValidateContext
// with [context.Background]. A nested call that gets the context of
// ValidateContext, such as [SelfValidateValue], hands its warnings to that
// context. A ValidateContext hands each warning that it raises itself to
// that context with [WarnValue]. Such a ValidateContext returns nil for a
// value that passes, and so does that Validate. A guard of such a type
// calls ValidateContext with its own context and tests the result against
// nil. A ValidateContext that returns a warning beside its errors needs a
// guard that asks HasErrors instead.
//
// A Validate or ValidateContext that an embedded field promotes runs once,
// on that field. The walk counts only the methods that a type declares
// itself, not the ones it promotes. A struct that declares Validate and
// embeds a field that declares ValidateContext thus gets both, its own
// Validate and the ValidateContext of the field. A Validate or
// ValidateContext that an UnmarshalYAML method already called runs again
// in the decode, so it must be idempotent.
//
// The walk calls Validate and ValidateContext on every type that declares
// one of them, including a type of another module. The author of such a
// type might not know these rules. The method might also serve another
// purpose, such as a check that must run after the program provisions the
// value. [WithSelfValidationOf] set to false skips the methods of one type
// and keeps the rest of the walk, the functions of WithValueCheck for that
// type among them. A program that wants the check at its own time calls
// the method from such a function and wraps a failure that is not a fault
// of the document in [Unchecked]:
//
//	off := niceyaml.WithSelfValidationOf[vendor.Client](false)
//	client := niceyaml.WithValueCheck(func(ctx context.Context, c *vendor.Client) error {
//		c.Provision()
//
//		err := c.Validate()
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		return nil
//	})
//
//	cfg, err := doc.Decode[Config](ctx, off, client)
//
// Validate and each function write `@` paths, which read from the value,
// and the decode puts them under the path of the value in the document. An
// Hours under spec that reports @.close thus reports $.spec.hours.close.
// The path names a field by its yaml tag, its json tag, or its lowercased
// name, as [FieldKey] returns it. It names an element by its index and a
// map entry by its key as the document spells it. A map key validates at
// the path of its entry with a `~` after it, and a field that an inline
// tag flattens keeps the path of its struct.
//
// A struct field that the document leaves out validates too, with the
// value that the decode left in it, such as its zero value. A field that
// go-yaml never decodes, such as one tagged `yaml:"-"`, does not validate.
//
// A value that decodes itself validates as any other value does, and so
// does every value below it. Its fields do not have to mirror the
// document. An error below it whose path the document does not hold thus
// binds at the nearest node that the document holds along that path. That
// node can be the value itself or any node below it, such as the sequence
// that lacks an element or the scalar that the value parses.
// [SourceError.Nearest] names it. Every error below a slice, an array, or
// a map that decodes itself binds at that value.
//
// A Validate method gets only its value. A ValidateContext method and a
// function from WithValueCheck get the value and the context of the call.
// A check that needs the Node of its value, such as one that resolves a
// path beside the file or the layer that sets the value, uses
// [WithNodeCheck]. Its function gets the Node of each value of its type
// beside the value, or nil where the document does not hold the value.
//
// A path names a map key as the document spells it, and a check of decoded
// values knows only the decoded key. A check of the type of a map entry
// does not name the key, and the decode puts its paths under the key as
// the document spells it. Some checks name an entry of a map that they
// range over, such as a check of the parent of the map or of a map of
// builtin values. Such a check locates the entry with [AtData] by its
// decoded key. The decode reads those names from the value that the check
// saw and writes each key as the document spells it:
//
//	for k, p := range c.Ports {
//		if p.Name == "" {
//			return niceyaml.NewError("name is empty", niceyaml.AtData("ports", strconv.Itoa(k), "name"))
//		}
//	}
//
// [Node.SelfValidate] runs the self-validation step on its own, for a
// program whose library writes its environment or its flags into the
// value. The program decodes with [WithSelfValidation] set to false, lets
// the library fill the value, and then calls SelfValidate. SelfValidate
// runs only the functions of WithValueCheck and WithNodeCheck that it
// gets, so the program passes them to SelfValidate as well. A Validator
// does not see a value that the library sets this way. A program that
// keeps its constraints in a schema checks the final value with
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] and places the
// result with Node.Bind.
//
// The walk follows the value, and each error binds where its path resolves
// in the document. An error under a field or an element that the document
// lacks binds at the nearest node the document holds. That node can be the
// mapping that lacks the field or the sequence that lacks the element.
// [Source.SelfValidate] runs the step through the one document of a
// Source. An empty Source represents an optional file that does not exist.
//
// A check on a value that did not come from a document, such as the body
// of a request, does not have a line to report. [SelfValidateValue] runs
// the Validate or ValidateContext method of every value below such a
// value, and the functions of WithValueCheck and WithNodeCheck that it
// gets. It binds the result with [BindValue], so the text names each path,
// as in "$.close: closes before it opens". A caller that later learns
// where the value stands places the error there with [Rebase] and
// Node.Bind.
//
// # Scoped Nodes
//
// [Node.At] returns a Node scoped to the node that a path selects, and
// [Node.Nodes] returns one for each node that a path with wildcards
// selects. An `@` path resolves from the receiver, and a `$` path resolves
// from the root of the document. A path from [Node.Path] thus scopes the
// same node through any Node of the document. A path that selects the root
// gives the root itself, so a document has one Node at `$`. A function
// that takes the root, such as [go.jacobcolvin.com/niceyaml/edit.New],
// thus takes it. A function that needs the root refuses any other Node
// with an error that matches [ErrScopedNode].
//
// A scoped Node reads from its scope. [Node.PathAt] and [Node.NodeAt]
// answer for the positions inside the scope alone, and [Node.Document]
// returns the root, which answers for the whole document.
// [Node.DocumentResolver] belongs to the whole document and resolves a `$`
// path from its root. It does not have a current node, so it rejects an
// `@` path, where [Node.At] reads one from the Node.
//
// A path that ends at an alias scopes the alias, as the document writes
// it, whether the alias carries a tag and wherever its anchor lies.
// [Node.AST], [Node.Tokens], [Node.Span], [Node.View], and [Node.Range]
// describe the alias, and an error at the root of the scope binds there. A
// decode, [Node.Kind], and an `@` path below the Node read the content of
// the anchor. [Node.Target] returns the Node of that content, where the
// anchor defines it, and returns the receiver for a Node that is not at an
// alias:
//
//	c, err := doc.At(paths.Doc().Child("c")) // c: *x
//	if err != nil {
//		return err
//	}
//
//	base, err := c.Target() // the Node at $.base, where &x defines it
//
// The decode steps run on a scoped Node as they run on a document. Decode
// reads the one value, and a validator that the caller passes checks that
// node. An `@` path in an error from the validator, the decoder, a
// SelfValidator, or a SelfValidatorContext resolves from the node. The
// bound error carries it as a `$` path from the root. A check for a type
// thus reports the same lines whether the type is the whole document or a
// value inside one:
//
//	hours, err := doc.At(paths.Doc().Child("spec", "hours"))
//	if err != nil {
//		return err
//	}
//
//	h, err := hours.Decode[Hours](ctx, niceyaml.WithValidator(hoursSchema))
//
// A value at an alias reports other lines in one case. A decode of the
// Node at the alias binds a rejection of the whole value at the root of
// the Node, which is the alias. A decode of an enclosing Node binds the
// same rejection at the anchor, as the Decoding section describes. Both
// errors carry the path of the alias.
//
// A Node encodes as the value that it decodes to, so
// [go.jacobcolvin.com/niceyaml/encoder.Marshal] prints the nodes that a
// path selects. [Node.MarshalYAML] describes what the encode keeps of the
// node.
//
// [Node.Bind] binds the result of a check that the caller runs on the
// value, and it reads the `@` paths of that result from the node. A scoped
// Node binds a problem without a location at its value, as it binds an
// error with [AtPath] of [paths.Current]. A summary or a join is only a
// heading, and each problem below it binds on its own. A problem below a
// heading with a location binds at that location instead, and that
// location resolves from the node. A detail does not gain a location.
//
// The root of a document leaves a problem without a location as it is,
// because such a problem can be about the whole document. In a file of
// several documents, its message names the document and the first line of
// it. [SourceError.DocumentSpan] reports the lines of the document. A
// location does not declare anything, so [IsInvalid] reports a bound error
// only when it reports the error that the Node bound.
//
// [Node.Document] returns the root of the document. A validator that can
// check only a whole document, such as a
// [go.jacobcolvin.com/niceyaml/schema.Registry], refuses a scoped Node. A
// caller thus validates at the root and decodes the nodes below it without
// that validator. A decode of a scoped Node reports the path of each use
// inside the scope, as the Decoding section describes. An alias or a `<<`
// merge key of the document can bring in a value from an anchor outside
// the scope. Such a value thus reports a path inside the scope, at the
// position of the anchor. The Decoding section lists the rejections that
// keep the path where the document writes the value, such as the rejection
// of a map key. Such a rejection can report a path outside the scope. A
// value of a reference document reports its path below the alias that
// reads it, as the References section describes. That path lies inside the
// scope when the alias does. An alias inside an anchor of the document
// puts the path at the place where that anchor defines it, which can lie
// outside the scope. A value below one that a [CustomUnmarshaler] function
// decodes reports its path below that value, as the Decoding section
// describes.
//
// [Node.DecodeAt] scopes and decodes a value that the document must hold.
// [Node.DecodeIfPresent] scopes and decodes an optional value into a
// variable that holds the default. Both drop the Node, so an `@` path in a
// check that the caller runs on the value afterward resolves from the
// receiver. A caller that binds such errors scopes the Node with At, or
// moves them under the path with [Rebase] first.
//
// [Node.At] and [Node.DecodeAt] return an error that wraps
// [paths.ErrNotFound] for a path that does not select anything, and
// IsInvalid reports that error. The error carries the path and binds at
// the nearest node the document holds, as in "cfg.yaml:3:1: $.server.name:
// not found" for a key that the mapping at line 3 lacks. In a document
// without content, the error does not have a position, and it wraps
// [paths.ErrNoDocument] as well. A decode can return an error that matches
// paths.ErrNotFound for a node that is present, so the error of At alone
// tells whether a value is absent.
//
// # Cancellation
//
// The context of a call reaches every [Validator] that the call runs,
// every function from [CustomUnmarshaler], [WithValueCheck], and
// [WithNodeCheck], and every ValidateContext method of a
// [SelfValidatorContext]. A check that does remote work, such as resolving
// a schema reference, thus stops when the caller cancels the context. A
// Validate method of a [SelfValidator] does not get the context, so a type
// whose check does I/O implements SelfValidatorContext instead.
//
// The decoder checks the context after each few hundred nodes that it
// reads, so a deadline stops a decode in progress between nodes. The
// decode then returns the error of the context. A type that reads its own
// text, such as one with an UnmarshalText method, gets that text with each
// alias written out. The decoder does not check the context during that
// write, so a deadline does not stop it. A decode also checks the context
// before the decoder starts.
//
// An ended context stops each step that loops:
//
//   - The self-validation walk stops. It returns the error of the context
//     in place of the errors it found, and it gives the warnings it found
//     to the collector of the context.
//   - [MultiValidator] does not run another validator. It returns the
//     error of the context, or the error of the validator that saw the
//     context end.
//   - [Each] does not run its validator on another Node. It returns the
//     error of the context, or the error that its validator returned on
//     the Node where the context ended.
//   - [NewSourceFromLayers] returns the error of the context.
//   - [go.jacobcolvin.com/niceyaml/diff.Diff] and
//     [go.jacobcolvin.com/niceyaml/diff.Differ.Diff] stop the search for
//     the edits between two revisions, and return the error of the context
//     in place of a result.
//
// Only the context of the call stops these steps. A check can hold a
// deadline of its own, such as one that a function from WithValueCheck
// derives from its context, or the Timeout of a [net/http.Client]. The
// error of that deadline matches [context.DeadlineExceeded] when the
// context of the call is still live.
//
// The self-validation walk reports such an error as it reports any other
// error of a check, under the path of the value. It then validates the
// values that remain. MultiValidator and Each keep such an error beside
// the other failures of their run. A caller that wants the first timeout
// to stop the call cancels the context that it passed.
//
// Niceyaml does not presume the document at fault for the result of a
// check that matches [context.Canceled] or [context.DeadlineExceeded],
// whether the walk or [Node.Validate] runs the check. That rule reads the
// whole result, as [Invalid] does. One such branch in a join thus turns
// the presumption off for each problem of the join. An [Unchecked] around
// that branch does not keep the presumption for the other branches. A
// check that returns other problems beside a timeout should declare each
// of them with [NewError] or Invalid, and each declared problem stays a
// fault.
//
// The error of a context that ended matches [context.Canceled] or
// [context.DeadlineExceeded], but not [ErrDecode]. Invalid does not
// declare a fault for it, and [IsInvalid] does not report it. A binding
// does not give it a location, even through a scoped Node. The error of
// the context of a call thus names at most the source, as in "cfg.yaml:
// context canceled".
//
// # References
//
// The aliases of a document can name the anchors of another file, such as
// a file of shared defaults. The document then reads that file as a
// reference document through [WithReferences] on its Source. Every decode
// and every validation of the document reads the anchors of its reference
// documents, so a schema reads `server: *base` as the decode does. A
// program reads each reference file into a Source of its own, with
// [NewSourceFromFile], [NewSourceFromFS], or [NewSourceFromReader]. A
// program that keeps them in a directory picks the files and their order.
// The order decides which anchor wins when two of the files define the
// same name:
//
//	names, err := fs.Glob(fsys, "refs/*.yaml")
//	if err != nil {
//		return err
//	}
//
//	refs := make([]*niceyaml.Source, 0, len(names))
//
//	for _, name := range names {
//		ref, err := niceyaml.NewSourceFromFS(fsys, name)
//		if err != nil {
//			return err
//		}
//
//		refs = append(refs, ref)
//	}
//
//	source, err := niceyaml.NewSourceFromFile("app.yaml", niceyaml.WithReferences(refs...))
//
// These calls replace the ReferenceFiles, ReferenceDirs, RecursiveDir, and
// ReferenceReaders options of go-yaml, which a decode does not take.
//
// An alias reads an anchor of the reference documents only when its own
// document does not define an anchor of its name before it. When the
// reference documents define one anchor name more than once, the last of
// them in the text wins, even an anchor inside another anchor of that
// name. The reference documents go in the order that the caller gives
// them. So an anchor of a later one overrides an anchor of the same name
// in an earlier one. A Source among them puts its own reference documents
// ahead of its own text, so its own anchors override theirs.
//
// An alias inside a reference document reads only the anchors of the
// reference documents, whatever anchors the document that reads it
// defines. It reads the last anchor of its name by the same rule, even one
// after it or in a later reference document.
//
// A typed decode, a decode into an any value, and [NewSourceFromLayers]
// read each alias by the same rule.
//
// A decode reads the anchors of the reference documents that its aliases
// reach, and every anchor that an alias inside those anchors reaches. Its
// cost thus follows those anchors rather than the size of the reference
// documents, however many documents read them.
//
// A path resolves in the document itself. It selects an alias that reads a
// reference document as the alias, and it does not enter that alias.
// [Node.At] and [Node.Nodes] thus scope such an alias, and a decode or a
// validator of the scoped Node reads the anchor through the reference
// documents. [Node.Target] returns the Node of the anchor in its reference
// document. A path that enters the alias returns an error that wraps
// [go.jacobcolvin.com/niceyaml/paths.ErrReferenceAlias], and [IsInvalid]
// does not report that error. The error also wraps
// [go.jacobcolvin.com/niceyaml/paths.ErrAlias], and it binds at the alias
// under the path of the alias, as in "app.yaml:1:9: $.server: resolve
// $.server.port: alias reads a reference document: *base". Every read of a
// path that enters the alias returns it, such as At, Node.Nodes,
// [Node.DecodeAt], [Node.DecodeIfPresent], and [Node.Ranges].
//
// A `<<` merge key that reads such an alias brings in the names of the
// mapping of its anchor. A path through a name whose entry the merge key
// brings in returns the same error, because the value lies in the
// reference document. A path through a name that the mapping writes
// selects the entry of the mapping, before or after the merge key, because
// that entry wins over the merge key. A path through any other name
// selects nothing, as the go.jacobcolvin.com/niceyaml/paths package
// describes. A path also returns the error when the reference document
// merges an anchor that no reference document defines. A decode of the
// Node of the mapping reads the entries that the merge key brings in.
//
// A validator that reads a value below such an alias decodes the Node it
// gets, as [Each] hands it, rather than call Node.DecodeAt with a path
// through the alias:
//
//	price := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
//		item, err := n.Decode[Item](ctx)
//		if err != nil {
//			return err
//		}
//
//		if item.Price > 190 {
//			return niceyaml.NewError("too expensive", niceyaml.AtPath(paths.Current().Child("price")))
//		}
//
//		return nil
//	})
//
//	items := paths.Current().Child("items").IndexAll()
//	err := doc.Validate(ctx, niceyaml.Each(items, price))
//
// An Each path that goes below such an alias, such as `@.items[*].price`,
// returns the error before the validator runs on any Node. A rule for a
// value inside each element thus selects the element, as the example does,
// and reads below it in the validator.
//
// A decode of the scoped Node starts from the defaults of its type, as
// Node.Decode does. A decode of the document starts the value at such an
// alias from the defaults of its place. The defaults of a place can differ
// from the defaults of its type, such as for a field that the function of
// [TypeDefaults] for its parent sets. A validator that decodes the scoped
// Node thus might see a default that the decode of the document does not
// hold. Inside the anchor, each value that the decoder creates starts from
// the defaults of its type in both decodes, as the Defaults section
// describes.
//
// A [go.jacobcolvin.com/niceyaml/matcher.Content] or
// [go.jacobcolvin.com/niceyaml/matcher.Text] matcher whose path ends at
// such an alias reads the value through the decode, with the spelling and
// the quotes that the reference document gives it. A
// [go.jacobcolvin.com/niceyaml/matcher.Exists] matcher matches, because
// the path selects the alias. A matcher whose path enters the alias
// returns the error, so a registry does not route that document.
//
// An error whose path enters such an alias binds at the alias, because the
// document does not hold a line for the value. The price validator returns
// such an error for an item that the document writes as an alias:
//
//	app.yaml:2:5: $.items[0].price: too expensive
//
// [SourceError.Nearest] reports the path of that alias, and
// [SourceError.Unresolved] returns the error that wraps ErrReferenceAlias.
// A caller can thus distinguish this position from one at the value
// itself.
//
// A `<<` merge key that reads a reference document brings in the entries
// of a mapping there. A path through a key of the mapping that holds the
// merge key reads those entries as the decoder reads them. An entry of the
// mapping replaces the entry of its key that the merge key brings in,
// before or after the merge key, as YAML's merge spec reads it. An error
// at a key that the merge key brings in binds at the alias of the merge
// key. SourceError.Nearest then reports the path of the mapping that holds
// the merge key, and SourceError.Unresolved returns the error that wraps
// ErrReferenceAlias, as it does for an alias. An error at any other key
// binds as it does in a mapping without the merge key.
//
// The decoder rejects a value of the anchor with a token of the reference
// document. The decode binds that error at the alias that led the decoder
// to the token, and its path names the value below the alias. It binds as
// the error of the price validator binds, so SourceError.Nearest reports
// the path of the alias:
//
//	app.yaml:2:5: $.items[0].price: expected integer, got string
//
// A `<<` merge key brings in entries from a reference document, or from a
// mapping that it writes in place. For such an entry, the path names the
// entry in the mapping that holds the merge key, as a path through the
// merge reads it. The path does not name the merge key or an index of a
// sequence there, so `services: {<<: {q: *img}}` gives
// `$.services.q.port`. A merge key that reads an anchor of the document
// brings in the entries where the anchor defines them. The error then
// binds at the alias of the reference document inside the anchor, so
// `base: &b {q: *img}` with `services: {<<: *b}` gives `$.base.q.port`.
// Its path names the place of that alias in the anchor, as the Scoped
// Nodes section describes for an alias inside an anchor.
//
// Another entry of the key can take the path through the merge. Such an
// entry lies in the mapping that holds the merge key, or in an earlier
// source of the same merge key. The path then goes through the merge key
// instead, and through the index of the source in a sequence of sources.
// That path binds at the alias. `services: {<<: {q: *img}, q: {port: 1}}`
// thus gives `$.services.<<.q.port`, and `services: {<<: [{q: {port: 1}},
// {q: *img}]}` gives `$.services.<<[1].q.port`.
//
// Where the path through the merge key does not bind at the alias either,
// the error keeps the path through the merge and binds at the position of
// the alias. The error binds at the position of the alias without a path
// when the anchor reaches the value on two or more paths, such as through
// two aliases of one inner anchor.
//
// The decode finds that alias among the aliases of reference documents
// that it reads. When it reads one, the error binds there. When it reads
// several, the error binds at the alias whose anchor reaches the token.
// When no alias reaches the token, the error binds without a position.
//
// Two or more aliases can reach the token, such as two aliases of one
// anchor. The decoder reports the token once for each read, with the path
// of that read, and each error binds at the alias that its path passes. A
// later entry of the same key can take that path. The error then binds at
// the alias whose own path and the path of the token below its anchor
// spell the path of the read. When no alias does, the error binds without
// a position.
//
// The decoder returns the error of a value that decodes itself, such as a
// [time.Duration], without a token. The error binds at the path on which
// the decoder read the value, which passes the alias of the reference
// document:
//
//	app.yaml:2:4: $.w: time: invalid duration "soon"
//
// For a value inside the anchor, the path goes on to that value, as in
// `$.w.timeout`. An `@` path in the error reads from that value. A `<<`
// merge key that reads a reference document stands for each field whose
// entry it brings in. The error binds as an error at the path of the field
// binds.
//
// A reference document brings its anchors and its own reference documents.
// Its Source parses it once, with its [WithAllowDuplicateKeys],
// [WithByteLimit], [WithDocumentByteLimit], and [WithDepthLimit] options,
// and every Source that reads it shares the parse. A reference document
// that does not parse fails every decode of the Source that reads it, with
// the error of the parse. The type rules of its Source, defaults included,
// and its [WithAliasLimit] option do not reach any decode of a Source that
// reads it. A decode checks the keys of each mapping of the reference
// document that it reads. It applies the WithAllowDuplicateKeys option of
// the Source that decodes, and not the option of the Source of the
// reference.
//
// An encode of the AST of such a document writes each alias of a reference
// anchor as the alias, as in `server: *base`. The encode accepts that
// alias only when it gets the reference documents through
// [go.jacobcolvin.com/niceyaml/encoder.WithReferences], and a decode reads
// the output back with the same reference documents. A [Node] encodes as
// the value that it decodes to, so its output holds the content of the
// anchor in place of the alias.
//
// # Layers
//
// [NewSourceFromLayers] merges the documents of several files, such as a
// base file with the file of one environment over it, into one document.
// It returns a Source of the merged document. The layers go lowest first.
// Each layer resolves its own aliases and `<<` merge keys first, with the
// reference documents and the settings of its own Source. An alias thus
// reads the anchor of its own file, and the merged document does not hold
// an alias. A decode of the merged Source validates the merged document
// once, so a schema that requires a key passes when any layer sets it.
//
// A mapping merges into the mapping below it key by key, at every depth.
// The file of one environment thus changes one field of one service and
// keeps the rest of the base file. A sequence or a scalar replaces what
// lies below it whole, and so does a mapping over a sequence or a scalar.
// A sequence never merges element by element, and an empty sequence, as in
// `tags: []`, clears the one below it. An empty mapping keeps the mapping
// below it.
//
// A sequence replaces because the file of one environment then states its
// whole list. It can thus shorten or clear the list of the base file. A
// format whose lists grow from layer to layer instead names them with
// [MergeAppend], such as the plugins of a tool or the ports of each
// service:
//
//	merged, err := niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{base, prod},
//		niceyaml.MergeAppend(
//			paths.Doc().Child("plugins"),
//			paths.Doc().Child("services").ChildAll().Child("ports"),
//		),
//	)
//
// The sequence at each of those paths adds its elements to the sequence
// below it. The merged sequence thus holds the elements of the lowest
// layer first. Each path holds `.name` and `.*` selectors only, because
// the merge matches it against the keys of the mappings that merge.
//
// A layer cannot replace a sequence that appends. An empty sequence there
// keeps the elements below it. A written null still removes the key with
// every element below it, and a sequence of a higher layer then starts the
// sequence again.
//
// An untagged null that a layer writes as `null` or `~` removes its key
// and the value below it, at any depth:
//
//	# base.yaml                # prod.yaml
//	proxy:                     proxy: ~
//	  url: http://proxy:3128   env: {B: null}
//	env: {A: 1, B: 2}
//
// The merged document holds env.A alone. A null of a higher layer keeps
// the key removed, and a higher layer that sets a value there restores the
// key with only that value.
//
// A written null never adds its key. Where the layers below do not hold
// the key, the merged document lacks it too, at any depth of a mapping
// that the layer adds. A null of a higher layer keeps that key out as
// well, and a value of a higher layer sets it. The file of a user thus
// turns a default off with `proxy: ~`, and that line reads the same after
// the defaults gain or lose the key.
//
// The lowest layer that holds a value is the document that the layers
// above it change, so it keeps each null it writes. A merge of one layer
// thus holds what its file holds. A written null of a higher layer removes
// a null that a layer below holds under its key, written or not, as it
// removes any other value. In every layer, a written null stays inside a
// sequence, because an element never merges with an element of a layer
// below.
//
// A layer without content, such as a file of comments, does not hold a
// value. A layer with content holds one, even where its document is an
// empty mapping or a null, as in a file that holds only `{}` or `~`. A
// file above such a layer thus does not keep its written nulls.
//
// A null that a layer leaves unwritten keeps the value below it. A key
// that does not have anything after it holds such a null, and so does a
// tag without a value. A key whose entries are all commented out thus does
// not change anything. A null at the root of a layer keeps the document
// below it.
//
// An unwritten null also keeps a key out where a written null of a layer
// below removes the key or does not add it. It stays a null where no layer
// below holds a value or writes a null under its key. A layer above the
// lowest one thus sets a null with `proxy:`, and only there.
//
// Two keys are one key when a path selects them by the same name, as
// [go.jacobcolvin.com/niceyaml/paths.Resolver.KeyName] gives it. The keys
// 80 and "80" thus merge, but 80 and 0x50 stay apart. The merged document
// spells a key as the highest layer that holds a value under it does. A
// key that is a sequence or a mapping does not have a name, and the merge
// fails with [ErrUnnamedKey].
//
// The merged Source stands for one layer, which is the layer that
// [MergeAs] names or else the lowest layer. It holds the merged value as
// block-style YAML below the preamble of that layer. So a schema directive
// in the comments of that file names the schema of the merged document. It
// does not keep any other comment. Each scalar keeps the spelling of its
// layer, such as 0x10 or 1.50, except that a block scalar or a string of
// several lines becomes one double-quoted line.
//
// The merged text leaves out the %TAG directives of that preamble, because
// they do not govern the tags of the other layers. Each tag whose handle a
// %TAG directive of its own document declares takes its verbatim form. So
// `!e!y` becomes `!<tag:x,2000:y>` when a directive gives `!e!` the prefix
// `tag:x,2000:`, and each tag names in the merged text the tag that it
// names in its own document.
//
// The Source takes its name, its file path, and its file system from the
// Source of that layer. It also takes the type rules of that Source,
// unless a [MergeTypeRules] option sets them. Its text holds the values of
// every layer. The Source thus does not show an excerpt when the Source of
// a layer, or of a reference document that a layer reads, has excerpts
// off, by [WithExcerpts] or [WithPositions].
//
// That text is not a file of the program. [Node.View], [Node.Span],
// [Node.Ranges], and [Node.PathAt] read the merged lines, so a position
// from the file of a layer names whatever lies there in the merged text.
// Every Node of the document has the [Node.FilePath] and [Node.FS] of the
// layer that the Source stands for. [Node.Origin] returns the Node that
// holds a value in the file of its layer. [Source.Layers] returns the Node
// of each layer, so code that receives a Source from elsewhere can tell a
// merge from the text of a file. Such code, such as a tool that writes
// fixes back to disk or a [Validator] that compares the layers, tests
// len(src.Layers()) > 0.
//
// A program that embeds its defaults below the file of the user passes
// MergeAs with the Source of that file. It gives its type rules, such as
// the cidr [TypeRule] that [CustomUnmarshaler] shows, to [MergeTypeRules]:
//
//	merged, err := niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{defaults, user},
//		niceyaml.MergeAs(user),
//		niceyaml.MergeTypeRules(cidr),
//	)
//
// The directive of the file then picks the schema, and a
// [go.jacobcolvin.com/niceyaml/matcher.FilePath] matcher routes on the
// path of the file. The heading of an error names the file rather than the
// defaults. Every decode of the merged Source applies cidr, including the
// decode inside a [Validator].
//
// A merge without MergeTypeRules takes the rules that [WithTypeRules]
// gives the Source of the layer that the merged Source stands for. When
// the file that MergeAs names is missing, the merged Source stands for the
// lowest layer instead. Rules that a program gives to that file alone thus
// apply only when it exists. A program gives its rules to MergeTypeRules,
// or the same rules to the Source of every layer. Every decode of the
// merged Source then reads the types of the program the same way whichever
// files exist.
//
// A Node that [Node.Origin] returns decodes with the rules of its layer,
// defaults included. A program that decodes origins thus gives the same
// rules to the Source of every layer.
//
// Each error of the merged Source binds in the file of a layer and never
// in the merged text, so it names the line that a user edits:
//
//	base.yaml:3:9: $.server.port: port must be at least 1
//
// An error with a path binds in the highest layer whose document holds a
// value at that path, through the aliases and merge keys of that layer. A
// layer that leaves a null unwritten there does not hold a value. An error
// at a mapping that several layers hold binds in the highest of them whose
// Source reports positions, as [WithPositions] sets them. It binds in a
// layer with positions off only when no other layer holds the mapping. An
// error under a sequence binds in the layer that holds the sequence. An
// error with a position or a range in the merged text binds at the value
// that lies there.
//
// Several layers hold a sequence that [MergeAppend] names, and each
// element keeps the layer that wrote it. An error at an element or under
// one binds in that layer. An error at the sequence itself binds in the
// highest layer that holds the sequence, as an error at a mapping does. An
// error under an element stays in the layer of that element when it binds
// at a value above the element, such as a sequence that decodes itself. It
// stays there too when it binds at the key of such a value.
//
// An error for a path that every layer misses binds at the nearest node
// that a layer holds along the path, such as the key of the mapping that
// lacks a key. It binds in the layer whose node lies deepest along the
// path. Among several such layers, it binds in the highest that reports
// positions, as an error at the mapping does. An error at a key that a
// written null removes or does not add binds at that null, in the highest
// layer that writes one there. An error without a location binds without a
// position in the layer that the Source stands for, as in "base.yaml:
// quota service: connection refused".
//
// The bound error reports the [SourceError.Source], the
// [SourceError.Node], and the [SourceError.Path] that it has in the layer
// it binds in. A layer from [Node.At] holds its value under a path of its
// own file. An error at `$.server.port` thus reads
// `$.defaults.server.port` in a layer that holds the value under defaults.
// [Annotate] marks the error on a view of that layer but not on a view of
// the merged Source, and [SourceError.Excerpt] shows the lines of the
// layer.
//
// A layer holds each element of a sequence that MergeAppend names at the
// index the element has in its own file. An error at `$.plugins[2]` thus
// reads `$.plugins[0]` in the file whose first plugin it is. [Node.Origin]
// returns the Node at that path of the file.
//
// A merged Source is a layer like any other, and so is a Node of its
// document. A merge that holds one reads it as a file of the same text.
// That text lacks each key that a written null of its own layers removed
// or did not add, but the layer keeps the null. The null thus removes the
// key that a layer below the merged Source holds. The merge binds each
// error in the file that holds the value, so every error and every origin
// belongs to a document that a merge did not build. For an error at a
// mapping, a merged layer reports positions only where a layer inside it
// that reports positions holds the mapping. A nested merge thus binds as
// the flat merge of the same layers does.
//
// The decode fills the Go value from the merged document as the Decoding
// section describes. A default that the value holds thus survives where
// the layers leave a field out or remove it. Defaults that should merge
// key by key go in a layer of their own, such as an embedded file below
// the others.
//
// A nil layer does not add anything. [NewSourceFromFile] returns a nil
// Source for a file it could not read, so a program passes an optional
// file as it is after it checks the error. MergeAs with a nil Source keeps
// the lowest layer, so an optional file goes to MergeAs as it is too. A
// merge that skips every layer returns an empty Source without a name. A
// decode of it leaves the value as it was, and each error binds without a
// position, as in "$.servers[1].port: port is required".
//
// A layer that a program builds from its environment or its flags merges
// as a file does. It cannot set one element of a sequence. By default, the
// decode ignores a key that the target does not read, and
// [WithUnknownFields] reports such a key. The program writes the text of
// the layer, so a line and a column of that text name nothing the user can
// open. The program creates the Source of the layer with [WithPositions]
// set to false, one Source for each origin such as "environment" or
// "flags":
//
//	env := niceyaml.NewSourceFromBytes(data,
//		niceyaml.WithName("environment"), niceyaml.WithPositions(false))
//
// An error at a value that the layer sets binds in that layer without a
// position, as in "environment: $.server.port: expected integer, got
// string". The path names the key at fault. An error at a mapping that the
// layer shares with a file binds in the file, with its position and its
// excerpt. So does an error for a key that the mapping lacks, such as
// "app.yaml:2:1: $.server.host: host is required". It binds in the layer
// only when no file holds the mapping.
//
// [go.jacobcolvin.com/niceyaml/encoder.Marshal] writes a nil pointer field
// of a struct as `null`. A layer that a program encodes from a struct thus
// removes the value under each nil pointer whose field lacks the omitempty
// option. It does not set a null where the layers below lack the key.
// [WithPositions] set to false keeps the lines of the layer, and the
// secrets they hold, out of every excerpt. The merged text holds those
// lines too, so the merged Source has excerpts off.
//
// # Alias Limit
//
// A document of a few hundred bytes can nest aliases so that a reader that
// follows them reads far more than the document holds. The go-yaml decoder
// can take minutes on such a document, and a schema reads every use of
// every alias. A decode, a [go.jacobcolvin.com/niceyaml/schema.Schema],
// and a [go.jacobcolvin.com/niceyaml/matcher.Content] or
// [go.jacobcolvin.com/niceyaml/matcher.Text] matcher therefore refuse to
// read a value that holds an alias when the aliases of its document exceed
// the limit. The error matches [ErrExcessiveAliasing], and [IsInvalid]
// reports it, because the aliases of the document are the cause wherever
// the count runs. The error binds at the alias of the document that
// repeats the most nodes, as in "app.yaml:14:30: aliases expand the
// document past the alias limit". That alias can lie outside the node that
// the call reads.
//
// The value of a Node at a local alias without a tag that lies outside the
// content of its anchor is the content of the anchor. So the check weighs
// that content, not the alias. A decode of such a Node in a document past
// the limit thus passes when that content does not hold an alias. The
// value of a Node at a tagged alias is the tag, which holds the alias. The
// value of a Node at an alias that reads a reference document, or at an
// alias inside the content of its own anchor, is the alias itself. A
// decode of either Node fails in a document past the limit.
//
// A path through a mapping whose `<<` merge key reads a reference document
// finds its entry by reading the merge sources of that mapping, as the
// References section describes. A path reads those sources as it reads the
// merge sources of the document, so the count does not stop the read.
// While [WithAliasLimit] is on, the limit behind
// [go.jacobcolvin.com/niceyaml/paths.ErrExcessiveMerging] bounds it
// instead. When the merge reads of such a path stay within that limit, an
// error at the path binds in a document past the limit as it binds with
// the limit off.
//
// A path read applies the limits of its resolver, as
// [go.jacobcolvin.com/niceyaml/paths.WithAliasLimit] describes them.
// [Node.Nodes] and [Each] refuse a path whose selectors reach far more
// nodes through aliases than the document holds. [Node.At], [Node.Ranges],
// and Node.Nodes refuse a path whose key lookups read far more nodes under
// `<<` merge keys than the document holds. [IsInvalid] reports either
// error, because the aliases or the merge keys of the document cause it.
// The error binds to the Node of the call without a location.
//
// A walk that lists the children of each Node with [Node.Kind] and
// Node.Nodes follows every alias. But each call of Node.Nodes stays within
// the limits of its own path. Such a walk must call [Node.CheckAliasLimit]
// before it starts. The method returns the error that a decode of the Node
// into a type that does not read text returns for the limit. A validator
// that does not follow an alias can report on a document past the limit,
// so [Node.Validate] leaves the check to the validator. A decode runs the
// check before its validators, so a validator that [WithValidator] gives a
// decode does not run when the check fails. A decode into a type that
// reads text counts the text that the aliases write out after its
// validators, as the Decoding section describes. [Source.LimitsAliases]
// reports whether the limit applies to a Source.
//
// [WithAliasLimit] set to false turns the limit off for the documents of
// one Source, for input that the program trusts, such as a file it ships.
// It also turns off the bounds that the Limits section describes for the
// text that aliases write out, and the limits of a path read. One check
// stays on whatever the option says.
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] takes a Go
// value and does not take a Source. It refuses a value that shares its
// maps and slices past the limit, even one that a Source with the limit
// off decoded. [go.jacobcolvin.com/niceyaml/encoder.Encoder.Encode] does
// not take a Source either. It refuses an AST node or a marshaler's YAML
// whose aliases expand past the limit, unless the encode gets
// [go.jacobcolvin.com/niceyaml/encoder.WithAliasLimit] set to false. A
// program that encodes the AST of a Source passes the setting of that
// Source to the option. The Sets of
// [go.jacobcolvin.com/niceyaml/edit.Doc.Apply] encode their values with
// the setting of the Source of the edited document.
//
// The count reads through each alias that a reference document of
// [WithReferences] resolves. Such an alias counts what the anchor of its
// name holds there, through the aliases inside that anchor. A decode also
// reads each reference anchor that its aliases reach once. That read
// counts as the definition of an anchor counts in its own document, and it
// holds each anchor inside that anchor. A document thus gets the verdict
// that it gets with those anchors defined inside it. Defaults that a few
// aliases or `<<` merge keys share pass as they do in one file. An upload
// that repeats a large reference anchor many times fails, and the error
// binds at an alias of the upload:
//
//	upload.yaml:1:5: aliases expand the document past the alias limit
//
// The reference documents can define one anchor name more than once. The
// count then weighs the anchor of the name that the rule of the References
// section picks, the anchor that every decode reads for an alias of the
// name. One file that defines the same anchors reads each alias by the
// position of its anchors, so that file can get another verdict.
//
// Reference anchors that reach each other by name in a loop count as past
// the limit, so a document whose aliases reach the loop fails. An anchor
// that holds an alias of its own name, as in "m: &m {k: *m}", is a loop of
// one name. A decode takes the alias inside m as null and ends, whatever
// its target. The content that an alias of m stands for does not end. The
// count thus refuses a document whose aliases reach such an anchor,
// whatever reads the document. One file that defines the anchor reads the
// alias as null in every decode, so that file can pass.
//
// [WithAliasLimit] on the Source that reads the reference documents
// decides whether the count runs. The option on a reference Source does
// not change anything.
//
// [NewSourceFromLayers] expands each alias of a layer in full, so a layer
// must pass the limit as a decode into a type that reads text does. The
// document byte limit and the depth limit of the Source of each layer
// bound that text too, as the Limits section describes.
//
// # Limits
//
// The go-yaml parser takes time and memory that grow faster than the text
// of one document, so every [Source] bounds what it parses. By default, a
// Source reads at most 256 KiB from a file or a reader and parses at most
// 256 KiB of text. Each of its documents holds at most 256 KiB of text and
// nests at most 100 levels. [WithByteLimit], [WithDocumentByteLimit], and
// [WithDepthLimit] set other limits, and [NoLimit] turns the check off.
// [WithoutLimits] turns each check off, and a later option of one limit
// sets that limit again.
//
// The byte limit bounds the whole text, and the document byte limit bounds
// each document. The cost of a parse grows faster than the text of one
// document but in proportion to the number of documents. A program that
// reads a stream of many small documents, such as the output of a Helm
// render, thus raises the byte limit and keeps the document byte limit. A
// program that reads one large document raises both.
//
// A file or a reader past the byte limit fails as a file that does not
// read. A Source of a text that the program holds, as
// [NewSourceFromString] takes one, keeps a text past the byte limit with
// its tokens and its lines. A program thus renders, diffs, and searches
// such a text as it does any other. The parser does not read the text. The
// whole text is one document that fails as a document that does not parse,
// however many documents it holds.
//
// A document past the document byte limit fails as a document that does
// not parse, at its first token that is not a comment. A document past the
// depth limit fails the same way, at the token that opens its first level
// past the limit. The other documents of the Source still parse. Each
// error of a limit matches [ErrLimit] and not [ErrSyntax], and [IsInvalid]
// reports it.
//
// Each error of a limit holds a [*LimitError]. Its Kind names the option
// that sets the limit, and its Max holds the value of that option. A
// program that maps each limit to a setting of its own reads the Kind:
//
//	if le, ok := errors.AsType[*niceyaml.LimitError](err); ok {
//		switch le.Kind {
//		case niceyaml.LimitBytes:
//			return fmt.Errorf("%w (raise --byte-limit above %d)", err, le.Max)
//		case niceyaml.LimitDocumentBytes:
//			return fmt.Errorf("%w (raise --document-byte-limit above %d)", err, le.Max)
//		case niceyaml.LimitDepth:
//			return fmt.Errorf("%w (raise --depth-limit above %d)", err, le.Max)
//		}
//	}
//
// The go-yaml decoder writes the node of each value that reads text out as
// text, with each alias in full. Inside a flow collection, it writes the
// anchor of each alias in flow style, so the text reads as the value of
// the document. It writes an alias that is the key of a mapping entry in
// flow style too, because an implicit key sits on one line. In a document
// with a %TAG directive, the text starts with the %TAG lines of the
// document and a "---" line. So each tag in the text reads as the document
// reads it. The text leaves out a "%TAG !!" line with the prefix
// "tag:yaml.org,2002:", because each tag reads under that line as it reads
// without a directive. So a document with only that line gets the text of
// a document without a directive. Under a %TAG directive that gives the
// "!!" handle a custom prefix, go-yaml reads a tag only together with a
// flow scalar on the line of the tag. So there the text leaves out the tag
// of each collection, also after an anchor and inside a flow collection.
// The decoder reads the collection the same with the tag or without it.
// The text writes a "!!" tag in its verbatim form, unless the tag has the
// name of a core scalar tag such as "!!int". Go-yaml reads a tag of such a
// name in its shorthand. So "!!u 1" becomes "!<tag:x,2000:u> 1" when the
// directive gives the handle the prefix "tag:x,2000:". A tag on a line
// above its scalar moves to the line of the scalar, so "c: !t\n  1"
// becomes "c:\n  !t 1". The same holds for a tag on a line above an alias
// of a scalar. Go-yaml reads a block scalar after a tag as its indicator,
// such as "|". So where the text writes a block scalar, it leaves out a
// tag outside the core schema before it, and the decoder reads the block
// scalar as the same string. Inside a flow collection and on the key of an
// alias, the text writes such a scalar double-quoted after the verbatim
// tag. Inside a flow collection, go-yaml's scanner ends a tag at a ",",
// also inside a verbatim tag. So there a "!!" tag whose verbatim form
// holds a "," keeps its shorthand, and go-yaml refuses that text. Under
// such a directive, go-yaml reads every scalar after a tag as a string. So
// it reads a block scalar under a core tag other than "!!str", such as
// "!<tag:yaml.org,2002:binary>", as its indicator, and no text reads as
// the decoder reads that scalar. Go-yaml and the decoder refuse two tags
// on one node. So the text of an alias under a tag that the decoder honors
// writes that tag in place of the tags of the anchor. "a: &x !t 1\nc:
// !!int *x" gives "c: !!int 1". The same holds on an implicit key, inside
// a flow collection, and through an anchor of an alias under a tag outside
// the core schema. After a string tag, the text writes the string of the
// value double-quoted, because both readers resolve a plain scalar there.
// So "a: &x !t null\nc: !!str *x" gives "c: !!str \"null\"", and "a: &x
// !!int 0x10\nc: !!str *x" gives "c: !!str \"16\"". Under a core tag of
// nulls, integers, floats, bools, or binary data, that value is the one
// that the tag converts the scalar to. So "a: &x !!bool yes\nc: !!str *x"
// gives "c: !!str \"true\"", "a: &x !!float 1e3\nc: !!str *x" gives "c:
// !!str \"1000\"", and "a: &x !!null 1\nc: !!str *x" gives "c: !!str
// \"\"". The same holds for a block scalar, so "a: &x !!binary
// |\n  aGk=\nc: !!str *x" gives "c: !!str \"[104 105]\"". Under a "!!" tag
// of a %TAG directive with a custom prefix, the decoder reads an alias of
// a null as "", and the text writes `""` there. Under such a tag, the
// decoder reads an alias of binary data as the bytes. So the text leaves
// out the tag, as it does for an alias of a collection. The text still
// keeps both tags in two cases, and the decoder refuses that text. One
// case is an alias whose anchor is an alias under a core tag, as in "b: &y
// !!str *x\nc: !!int *y". The other is a string tag over an anchor that
// holds a timestamp tag, as in "a: &x !!timestamp 2001-12-14\nc: !!str
// *x". After a "!!" tag of a %TAG directive with a custom prefix, go-yaml
// refuses that text too. The decoder reads a number, a bool, an infinity,
// or a NaN under a string tag as the text that the document writes.
// Go-yaml reads the string of the value that it resolves. So the text
// writes such a scalar double-quoted when its text differs from the string
// of its value. Then "a: !!str 0x10" gives "a: !!str \"0x10\"", and the
// text of "a: !!str 1" stays the same. An alias can read an anchor of a
// reference document, whose tags read under the directives of that
// document. The text writes each such tag that names another tag under the
// %TAG lines of the text in its verbatim form. So when a %TAG directive of
// the reference document gives "!e!" the prefix "tag:x,2000:", "!e!x"
// becomes "!<tag:x,2000:x>". A [Source] reads such a text as the alias
// reads. Go-yaml reads a verbatim tag as a local tag. Inside a flow
// collection, its scanner ends a tag at a ",", also inside a verbatim tag.
// So there the text writes a verbatim tag with a "," as the shorthand of a
// handle that it declares. Then "[!<tag:x,2000:x> 1]" becomes "[!t1!2000:x
// 1]", and the text starts with a %TAG line that gives "!t1!" the prefix
// "tag:x,". Go-yaml refuses a text with more than one directive line. So
// in a document with a %TAG directive, the tag keeps its verbatim form,
// and go-yaml refuses the text. Types that read text include those with an
// UnmarshalText method or an UnmarshalYAML method that takes bytes, and
// those that a function of [CustomUnmarshaler] decodes. A target reads
// text when any type that a decode into it reaches reads text, such as one
// field of type [netip.Addr]. [NewSourceFromLayers] writes each layer out
// in its own way. The aliases of a small document can make that text far
// longer and deeper than the document, so the limits of the Source bound
// what the aliases add. The decoder and the merge count the text that they
// write for aliases, as they write it:
//
//   - The text that the aliases write stays within the document byte
//     limit. Each alias counts the bytes of its text with the indent of
//     each of its lines, less the bytes that the aliases inside it
//     counted. So each byte counts one time. The decoder counts the text
//     that it writes for the values that read text, and the whole text of
//     such a value that it reads through an alias. The merge counts the
//     text that it writes for the aliases of each layer, also for the
//     entries that a `<<` merge key of an alias brings in.
//   - The text of every alias stays within the depth limit. The decoder
//     counts the levels from the root of the text of each value that reads
//     text, and the merge counts them from the root of the layer.
//
// An alias that a reference document of [WithReferences] resolves writes
// the text of its anchor there, with the text of the aliases inside the
// anchor. Those aliases are not aliases of the document, so the error of
// such text binds at the alias of the document that reads the anchor.
//
// Such a decode or merge fails at the first alias whose text passes either
// bound. The error matches both [ErrLimit] and [ErrExcessiveAliasing], as
// in "app.yaml:30:5: aliases repeat more than 256 KiB of text". Its
// [*LimitError] names the document byte limit or the depth limit, and its
// Aliases field is true. The error binds at the outermost alias that the
// decoder or the merge was writing when the text passed the bound. The
// decoder applies the bounds as it fills the target, so a decode that
// fails at them can leave the target partly filled.
//
// A decode writes text only for the values that read text. So these bounds
// do not apply to an alias that a plain string field reads, or to a decode
// into a value that does not read text. The alias limit still applies.
//
// A [go.jacobcolvin.com/niceyaml/matcher.Content] matcher that decodes
// into a type that reads text applies the same bounds. [WithAliasLimit]
// set to false turns both bounds off with the alias limit.
// [WithDocumentByteLimit] or [WithDepthLimit] set to [NoLimit] turns off
// the bound that its limit sets.
//
// The merged text of NewSourceFromLayers skips both byte limits and the
// depth limit. It holds the content of its layers in block style, plus at
// most what the bounds let their aliases add. The text that a function of
// CustomUnmarshaler decodes skips the limits too, because it holds at most
// its node and what the bounds let the aliases there add.
//
// # Diffs
//
// [go.jacobcolvin.com/niceyaml/diff.Differ] computes line differences with
// an [go.jacobcolvin.com/niceyaml/diff/lcs.Algorithm]. The default,
// [go.jacobcolvin.com/niceyaml/diff/lcs.Hirschberg], is space-efficient
// for large files:
//
//	result, err := diff.Diff(ctx, original.Lines(), modified.Lines())
//	if err != nil {
//		return err
//	}
//
//	p := printer.New()
//	lipgloss.Println(p.Print(result.Unified()))
//	lipgloss.Println(p.Print(result.Hunks(3)))
//
// [go.jacobcolvin.com/niceyaml/diff.New] creates a reusable
// [go.jacobcolvin.com/niceyaml/diff.Differ] from options.
// [go.jacobcolvin.com/niceyaml/diff.WithLineKey] sets the key that the
// diff compares in place of the content of each line. A key that leaves
// out padding, comments, or quotes makes the diff ignore them. The diff
// shows each line as its revision wrote it:
//
//	d := diff.New(diff.WithLineKey(func(l *line.Line) string {
//		return strings.TrimRight(l.Content(), " \t")
//	}))
//	result, err := d.Diff(ctx, before.Lines(), after.Lines())
//
// Custom algorithms implement
// [go.jacobcolvin.com/niceyaml/diff/lcs.Algorithm], and
// [go.jacobcolvin.com/niceyaml/diff.WithAlgorithm] sets one. The algorithm
// aligns the lines by their keys.
//
// Inputs that share many lines in a different order take time close to the
// square of their length, even inside the byte limit of a Source. The
// context that a diff takes bounds that time, as the Cancellation section
// describes.
//
// [Source.Lines] is every line of the file. [Node.View] holds the lines
// that one document or node covers. A diff reads a view as it reads lines,
// so a diff of one document of a file that holds several compares only
// that document:
//
//	result, err := diff.Diff(ctx, before[1].View(), after[1].View())
//
// The gutter and the hunk headers of the diff show the line numbers of the
// file.
//
// Diff output is a [line.View] rather than a [Source], because the
// interleaved lines do not form a YAML document. It uses [line.Flag] to
// mark inserted and deleted lines and [line.Annotation] for the hunk
// headers of a unified diff.
//
// # Text Search
//
// [go.jacobcolvin.com/niceyaml/finder.Finder] locates strings within
// tokens and returns [position.Range] values for [line.View.AddOverlay]
// and [line.View.BlendOverlay].
//
// A search folds case and ignores diacritics by default. Options such as
// [go.jacobcolvin.com/niceyaml/finder.WithDiacriticFold] turn each
// built-in fold on or off, [go.jacobcolvin.com/niceyaml/finder.Exact]
// turns them all off, and [go.jacobcolvin.com/niceyaml/finder.WithFold]
// adds a fold of the caller's own:
//
//	idx := finder.New().Load(source.Lines())
//	view := source.View()
//	view.AddOverlay(kind.GenericHighlight, idx.Find("search term")...)
//	lipgloss.Println(p.Print(view))
//
// A Finder loads a [line.View] too and searches the lines it holds. The
// ranges are in the coordinates of the file, so a search of one document
// marks the view of that document:
//
//	view := doc.View()
//	view.AddOverlay(kind.GenericHighlight, finder.New().Load(view).Find("search term")...)
//
// # Dependencies
//
// niceyaml is a facade over go-yaml. The exported API names go-yaml types
// only where niceyaml wraps the document model rather than hiding it.
// Those types are the [*ast.File] and [*ast.DocumentNode] that a [Source]
// parses into, the [token.Tokens] it lexes, and the [ast.Node] and
// [*token.Token] that resolving a [paths.Path] returns. They also include
// the mapping, entry, sequence, anchor, and alias nodes that the lookups
// of a [paths.Resolver] return or name in a [paths.AliasError] or a
// [paths.Match]. Positions, ranges, lines, errors, and styles are
// niceyaml's own types, and [paths.Path.YAMLPath] converts to go-yaml's
// path type when a caller needs it.
//
// The error for text that the go-yaml parser rejects matches [ErrSyntax].
// So do the errors for a "-" right after a tag on its line, for a "-" that
// starts an entry inside a flow collection, and for a "-" there right
// before a flow indicator. So does the error for a plain scalar there that
// holds a flow indicator. So does the error for a line of a flow
// collection that does not pass the indent of the block node that holds
// the collection. So does the error for a quoted scalar with a line that
// does not pass the indent of the block node that holds the scalar. So
// does the error for a block scalar header that does not pass the indent
// of the block node that holds the scalar. So does the error for the name
// of an anchor or an alias that holds a flow indicator. So does the error
// for a "#" that no white space precedes outside a plain scalar. So does
// the error for a verbatim tag that does not match the production "!<"
// ns-uri-char+ ">" of YAML, as in "a: !<a b". So does the error for a
// verbatim tag that names neither a local tag nor a URI, as in "- !<!> a".
// So does the error for a tag shorthand that does not match the production
// c-ns-shorthand-tag of YAML, as in "a: !café 1". Go-yaml reads each such
// token, but niceyaml's tokenizer reports it as an invalid token. The
// error for YAML that parsed but does not decode matches [ErrDecode]. The
// errors for a value of the wrong kind, a number out of range, and an
// unknown field each match a sentinel of their own beside ErrDecode, as
// [ErrUnknownField] describes. A caller thus distinguishes these cases
// without naming go-yaml's error types. The package returns a panic in
// go-yaml, or in an unmarshaler that go-yaml calls, as a [PanicError] that
// does not match any of those sentinels.
//
// The go-yaml settings that niceyaml supports have named options, such as
// [WithAllowDuplicateKeys], [CustomUnmarshaler], or
// [go.jacobcolvin.com/niceyaml/encoder.WithIndent]. A parse and a decode
// take only named options, so niceyaml knows what each one changes and
// applies it to every decoder that a call runs. An option or a method that
// takes or yields a go-yaml value carries a YAML prefix. So a caller can
// see at the call site where the go-yaml dependency shows.
// [Node.YAMLComments] returns go-yaml's comment map,
// [go.jacobcolvin.com/niceyaml/encoder.WithYAMLComments] takes it, and a
// decode under [WithYAMLOrderedMaps] yields its ordered map. The encoder
// takes only named options too, because it rewrites the output of go-yaml
// and a go-yaml option that it cannot inspect can undo that work.
//
// A test in this package checks every exported declaration. It fails when
// a declaration names a go-yaml type outside the allowlist of the test. It
// also fails when a declaration names the comment map and its identifier
// lacks the YAML prefix.
//
// The [go.jacobcolvin.com/niceyaml/schema] package follows the same rule
// for the JSON Schema library it builds on.
// [go.jacobcolvin.com/niceyaml/schema.Compile] takes a schema document as
// bytes, and the options that pass the values of that library through
// carry a JSONSchema prefix, as in
// [go.jacobcolvin.com/niceyaml/schema.WithJSONSchemaOptions]. The same
// test enforces that rule.
//
// Rendering builds on lipgloss, and the
// [go.jacobcolvin.com/niceyaml/style] package exposes the lipgloss Style
// type directly because a theme is a set of lipgloss styles. The kinds of
// text that a rendering names, such as [kind.GenericError], live in
// [go.jacobcolvin.com/niceyaml/style/kind]. That package holds only names,
// so the [line], [go.jacobcolvin.com/niceyaml/diff], and
// [go.jacobcolvin.com/niceyaml/finder] packages mark content without
// depending on lipgloss. The [go.jacobcolvin.com/niceyaml/fangs] and
// [go.jacobcolvin.com/niceyaml/bubbles/yamlviewport] packages are adapters
// for the charm libraries they build on, and they expose the types of
// those libraries. Each is a module of its own, so bubbletea, fang, and
// cobra stay out of the dependencies of this module.
//
// Of the public packages of this module, only
// [go.jacobcolvin.com/niceyaml/printer],
// [go.jacobcolvin.com/niceyaml/style], and
// [go.jacobcolvin.com/niceyaml/style/theme] link lipgloss and the other
// charm libraries. A program that loads, decodes, or edits YAML without
// rendering it does not link them. A test of this module fails when
// another public package starts to link one.
package niceyaml
