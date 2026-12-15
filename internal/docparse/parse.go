package docparse

import (
	"errors"
	"math"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/preamble"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Result is what [Parse] gives of a stream of tokens. It is also what
// [Fail] gives of a stream that the caller refuses before the parse.
type Result struct {
	// File holds the documents of the runs that parsed, with the
	// stand-ins of the runs that did not, in file order. The file of
	// Fail holds one stand-in for the whole stream.
	File *ast.File
	// Index maps each copy of a token that Parse hands the parser to the
	// index of the token in the input. It is empty in a Result of Fail,
	// which does not copy any token.
	Index map[*token.Token]int
	// Each stand-in among the Docs of File. The map is nil when every run
	// parsed.
	standIns map[*ast.DocumentNode]standIn
	// Tokens holds the copies of the input that Parse hands the parser,
	// each at the index of its own token. It is nil in a Result of Fail.
	Tokens token.Tokens
	// Failures holds each run that did not parse, in file order. Fail
	// holds the whole stream as one run.
	Failures []Failure
}

// Failure is a run of tokens that did not parse. The parser rejected the
// run or panicked on it, or the run failed before the parser read it. A
// run past a limit of [ParseLimits] fails that way, and so does the
// stream of [Fail]. A run also fails when it holds a "-" right after an
// anchor or a tag on its line, or a "-" that starts an entry inside a
// flow collection. It fails as well when a plain scalar inside a flow
// collection starts with a "-" right before a flow indicator, as in
// "[-]". So does a plain scalar there that holds a flow indicator, as in
// "[a}]". So does the name of an anchor or an alias that holds a flow
// indicator, as in "[&x} 1]". So does a block scalar in a flow
// collection, as in "[x, |\n  a\n]". The parser refuses the "-" after an
// anchor, but it takes the others. A run with a "-" that starts a line
// right below a plain scalar in a flow collection fails too, when the
// parser takes the run. The parser refuses a run with a second key in a
// single pair of a flow sequence, as in "[a: b\n c: d]".
type Failure struct {
	// Err is the error of the run, or nil after a panic. It is the error
	// that the parser returned, or the error that the caller handed
	// [Fail]. A run past the byte limit has a [*SizeError], and a run past
	// the depth limit has a [*DepthError]. A run that holds a character
	// that YAML does not allow has a [*CharacterError]. Err can also be the
	// [*yaml.SyntaxError] that [misreadError] returns. The error of the
	// parser for a second key in a single pair of a flow sequence matches
	// [ErrFlowPair] and unwraps to a [*yaml.SyntaxError]. The error of
	// [misreadError] also takes the place of a panic.
	Err error
	// Panic is the value the parser panicked with, or nil.
	Panic any
	// Stack is the stack of the goroutine at the panic, as [debug.Stack]
	// formats it.
	Stack []byte
	// Run holds the tokens of the run.
	Run token.Tokens
}

// standIn describes a node that stands in the file for tokens that did
// not parse, in place of the nodes of those tokens. [Result.fail] puts one
// in the file for each token group of a run that did not parse, and [Fail]
// puts in one for a whole stream.
type standIn struct {
	// The token that gives the stand-in its place in the file. It is nil
	// when the tokens of the stand-in do not carry a position.
	anchor *token.Token
	// The index in Failures of the run, for a stand-in that stands for a
	// document. It is -1 for one that stands for the comments and
	// directives above a header, which the parser gives a node of their
	// own.
	failure int
}

// Parse parses tks, a stream of tokens, with [yamlparse.ParseComments] and
// opts. It hands the parser the copies of the tokens that
// [tokens.ForParser] makes. The caller shares tks, and the copies keep tks
// untouched while the parser relinks comment tokens. After the parser
// returns, each copy takes back the Origin and position of its own token.
// The parser reads each anchor after a collection tag before the tag, as
// [AnchorsFirst] moves it. Result.Tokens keeps the order of tks.
//
// Go-yaml's printer drops the empty lines at the end of a block scalar.
// A scalar with the keep indicator "+" reads each of them as a line break
// of its value. So in the copy of the content of such a scalar, each of
// those lines takes the indentation of the scalar. The printed file then
// reads as tks reads. Before a key or a comment line, the printer can
// write a blank line that stands for the last of those lines. That line
// then stays without spaces. A scalar at column 0 keeps its Origin,
// because a space there makes a line of content.
//
// A scalar with the keep indicator can end at a line of content that
// holds only spaces, without an empty line after it. The printer measures
// the gap after such a line from the first line of the content, so it
// writes a blank line there too. That blank line reads as one more line
// break of the value. So the copy of the key or the comment after such a
// scalar links back to the content through a stub token, as
// [blankline.Drop] adds it. The printer then does not write the blank
// line.
//
// Each run of documents parses on its own, so a run the parser rejects
// costs the file only its own documents. [Result.File] holds stand-ins in
// their place, and [Result.Failures] holds the run.
func Parse(tks token.Tokens, opts ...yamlparse.Option) *Result {
	return ParseLimits(tks, Limits{Bytes: math.MaxInt, Depth: math.MaxInt}, opts...)
}

// Limits bounds each run of documents that [ParseLimits] parses. A limit
// of [math.MaxInt] does not bound anything.
type Limits struct {
	// Bytes is the most bytes of text that a run can hold, as [Runs]
	// counts them.
	Bytes int
	// Depth is the most levels that a document can nest, as [TooDeep]
	// counts them.
	Depth int
	// Printable makes a run fail when it holds a character that YAML
	// does not allow, as [Unprintable] finds it. The zero value turns the
	// check off.
	Printable bool
}

// ParseLimits is [Parse] with limits on each run of documents. A run that
// holds more bytes than limits allows fails with a [*SizeError] in place
// of a parse. The time and memory of the parser grow faster than the text
// of a run, so the parser never reads such a run. A run that holds a
// document past the depth limit fails with a [*DepthError] in place of a
// parse. The memory of the parser grows with the square of the depth, so
// the parser never reads such a run either. With [Limits.Printable], a
// run that holds a character that YAML does not allow fails with a
// [*CharacterError] in place of a parse. The check reads every token of
// the run, so its error wins over the error of the parser. The byte limit
// goes first, then the depth limit, then the character check.
func ParseLimits(tks token.Tokens, limits Limits, opts ...yamlparse.Option) *Result {
	return parse(tks, limits, yamlparse.ParseComments, opts)
}

// ParseWithoutComments is [Parse] without the comments of tks, as
// yaml.Unmarshal parses a text. The mode of the parser decides only
// whether it reads the comment tokens, so a stream without a comment
// parses as Parse parses it.
func ParseWithoutComments(tks token.Tokens, opts ...yamlparse.Option) *Result {
	return parse(tks, Limits{Bytes: math.MaxInt, Depth: math.MaxInt}, 0, opts)
}

// parse parses tks in mode, as [ParseLimits] describes.
func parse(
	tks token.Tokens,
	limits Limits,
	mode yamlparse.Mode,
	opts []yamlparse.Option,
) *Result {
	copies := tokens.ForParser(tks)

	index := make(map[*token.Token]int, len(copies))
	for i, tk := range copies {
		index[tk] = i
	}

	r := &Result{File: &ast.File{Docs: []*ast.DocumentNode{}}, Index: index, Tokens: copies}

	// Tks holds no nil tokens, so each copy sits at the index of its own
	// token.
	defer func() {
		for i, tk := range copies {
			tk.Origin = tks[i].Origin

			// Clone gives each copy a Position of its own, so the write
			// leaves the token of tks alone.
			if tk.Position != nil && tks[i].Position != nil {
				*tk.Position = *tks[i].Position
			}
		}

		keepEmptyLines(r.File)
	}()

	// ForParser trims the Origin of a copy, so the size counts the tokens
	// of tks.
	for _, sized := range sizedRuns(splitDocumentRuns(copies), tks) {
		run := sized.Tokens

		if sized.Size > limits.Bytes {
			r.fail(Failure{Err: &SizeError{Token: sizeToken(run), Limit: limits.Bytes}, Run: run})

			continue
		}

		if at, deep := TooDeep(run, limits.Depth); deep {
			r.fail(Failure{Err: &DepthError{Token: at, Limit: limits.Depth}, Run: run})

			continue
		}

		if limits.Printable {
			// ForParser trims the Origin of a copy, so the check reads the
			// tokens of tks.
			originals := make(token.Tokens, len(sized.Tokens))
			for i, tk := range sized.Tokens {
				originals[i] = tks[index[tk]]
			}

			bad := Unprintable(originals)
			if bad != nil {
				r.fail(Failure{Err: bad, Run: run})

				continue
			}
		}

		f, failure := parseRun(dropStrandedComments(AnchorsFirst(run)), mode, opts)

		// The run fails with its first error in file order. The error of
		// the parser thus wins when it binds before the token of the misread.
		// Any error of the parser wins over the error of a "-" right below
		// a plain scalar, because the parser names the token that it
		// refuses on the line of the key there.
		entryErr, yields := misreadError(run)

		switch {
		case entryErr == nil, r.bindsBefore(failure, entryErr.Token):
		case yields && failure != nil && failure.Err != nil:
		default:
			failure = &Failure{Err: entryErr}
		}

		if failure == nil {
			nullEmptyAnchors(f)

			r.File.Docs = append(r.File.Docs, f.Docs...)

			continue
		}

		failure.Run = run

		r.fail(*failure)
	}

	// The parser makes one empty document of an empty file but none of a
	// stream of "..." markers alone. That stream gets one too, which the
	// first marker ends, so it decodes to the zero value as an empty file
	// does, although YAML holds no document there.
	if len(r.File.Docs) == 0 {
		doc := ast.Document(nil, nil)

		if i := slices.IndexFunc(
			copies,
			func(tk *token.Token) bool { return tk.Type == token.DocumentEndType },
		); i >= 0 {
			doc.End = copies[i]
		}

		r.File.Docs = append(r.File.Docs, doc)
	}

	return r
}

// Fail returns the [Result] of tks, a stream that fails whole with err
// before any parse, such as one past a byte limit. The parser does not read
// tks, so the file does not hold a node for each document of the stream.
// The file holds one stand-in, which carries err. The Result does not hold
// any copy of tks.
//
// [Result.Documents] gives the document of that stand-in every token of
// tks when every token has a position, as the tokens of [tokens.Tokenize]
// do. Documents places a document by the positions of its tokens. The
// document might thus lack tokens of a stream that holds a token without
// a position.
func Fail(tks token.Tokens, err error) *Result {
	in := standIn{failure: 0}

	if i := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk != nil && tk.Position != nil }); i >= 0 {
		in.anchor = tks[i]
	}

	node := ast.Document(nil, nil)

	return &Result{
		File:     &ast.File{Docs: []*ast.DocumentNode{node}},
		Index:    map[*token.Token]int{},
		standIns: map[*ast.DocumentNode]standIn{node: in},
		Failures: []Failure{{Err: err, Run: tks}},
	}
}

// fail records f, a run that did not parse. It adds a stand-in to the
// file for each token group of the run, as [SplitGroups] splits it. The
// documents of the run thus keep their places and tokens. The
// stand-in of a group that [isDocumentGroup] reports carries f. Any other
// stand-in folds into a document, as a node that the parser separates
// from its document does. A run without a document group carries f on its
// first group, so f always names a document.
func (r *Result) fail(f Failure) {
	r.Failures = append(r.Failures, f)

	failure := len(r.Failures) - 1

	var groups []token.Tokens

	for _, group := range SplitGroups(f.Run) {
		groups = append(groups, group)
	}

	// A run without tokens still gets one stand-in to carry f.
	if len(groups) == 0 {
		groups = []token.Tokens{nil}
	}

	holdsDocument := slices.ContainsFunc(groups, isDocumentGroup)

	if r.standIns == nil {
		r.standIns = map[*ast.DocumentNode]standIn{}
	}

	for i, group := range groups {
		in := standIn{failure: -1}

		if j := slices.IndexFunc(group, func(tk *token.Token) bool { return tk.Position != nil }); j >= 0 {
			in.anchor = group[j]
		}

		node := ast.Document(nil, nil)

		if isDocumentGroup(group) || !holdsDocument && i == 0 {
			in.failure = failure

			// SplitGroups starts a group at each header, so a header
			// is the first token of its group.
			if len(group) > 0 && group[0].Type == token.DocumentHeaderType {
				node.Start = group[0]
			}
		}

		r.File.Docs = append(r.File.Docs, node)
		r.standIns[node] = in
	}
}

// parseRun parses run, one run of [splitDocumentRuns], in mode with opts,
// with the copy of go-yaml's parser in internal/yamlparse. It returns the
// [Failure] of a run the parser rejects or panics on. The
// deferred function that recovers a panic takes the stack, so the stack
// still holds the frames of the parser.
func parseRun(run token.Tokens, mode yamlparse.Mode, opts []yamlparse.Option) (*ast.File, *Failure) {
	var (
		f       *ast.File
		failure *Failure
	)

	func() {
		defer func() {
			p := recover()
			if p == nil {
				return
			}

			failure = &Failure{Panic: p, Stack: debug.Stack()}
		}()

		var err error

		f, err = yamlparse.Parse(run, mode, opts...)
		if err != nil {
			failure = &Failure{Err: err}
		}
	}()

	return f, failure
}

// TagSequenceMessage is the message of the [*yaml.SyntaxError] of a "-"
// right after a tag on its line, which fails the run of the "-".
const TagSequenceMessage = "sequence entries are not allowed after tag on the same line"

// AnchorSequenceMessage is the message of the [*yaml.SyntaxError] of a
// "-" right after an anchor on its line, which fails the run of the "-".
// It matches the message of the go-yaml parser for that "-".
const AnchorSequenceMessage = "sequence entries are not allowed after anchor on the same line"

// FlowSequenceMessage is the message of the [*yaml.SyntaxError] of a "-"
// that starts a sequence entry inside a flow collection, which fails the
// run of the "-".
const FlowSequenceMessage = "sequence entries are not allowed in a flow collection"

// FlowIndicatorMessage is the message of the [*yaml.SyntaxError] of a
// plain scalar that starts with a "-" right before a flow indicator, as
// in "[-]", which fails the run of the "-".
const FlowIndicatorMessage = "a plain scalar cannot start with a \"-\" before a flow indicator"

// FlowScalarMessage is the message of the [*yaml.SyntaxError] of a plain
// scalar inside a flow collection that holds a flow indicator, as in
// "[a}]", which fails the run of the scalar.
const FlowScalarMessage = "a plain scalar in a flow collection cannot hold a flow indicator"

// NameIndicatorMessage is the message of the [*yaml.SyntaxError] of the
// name of an anchor or an alias that holds a flow indicator, as in
// "[&x} 1]", which fails the run of the name.
const NameIndicatorMessage = "the name of an anchor or an alias cannot hold a flow indicator"

// FlowBlockScalarMessage is the message of the [*yaml.SyntaxError] of a
// literal or a folded block scalar inside a flow collection, as in
// "[x, |\n  a\n]", which fails the run of the scalar.
const FlowBlockScalarMessage = "a flow collection cannot hold a block scalar"

// FlowIndentMessage is the message of the [*yaml.SyntaxError] of a line of
// a flow collection that does not pass the indent of the block node that
// holds the collection. YAML requires each line of the collection to pass
// that indent. [tokens.Tokenize] reports the first character of such a
// line as an invalid token with this message, or the quoted scalar that
// spans the line.
const FlowIndentMessage = "a line of a flow collection must be indented past the block node that holds it"

// FlowKeyMessage is the message of the [*yaml.SyntaxError] of a "?" right
// before a ",", a "]", or a "}" inside a flow collection, as in "[?]" and
// "{x: ?}". YAML reads such a "?" neither as the indicator of an explicit
// key nor as the start of a plain scalar. [tokens.Tokenize] reports the
// "?" as an invalid token with this message.
const FlowKeyMessage = `a "?" in a flow collection cannot stand right before ",", "]", or "}"`

// SplitKeyMessage is the message of the [*yaml.SyntaxError] of a plain
// implicit key of a flow sequence on a line below its tag or anchor, as in
// "[&x\na: b]". YAML keeps the tags and anchors of such a key on the line
// of the key. [tokens.Tokenize] reports the key and its ":" as an invalid
// token with this message.
const SplitKeyMessage = "an implicit key of a flow sequence cannot stand below its tag or anchor"

// FlowValueKeyMessage is the message of the [*yaml.SyntaxError] of an
// implicit key in the value of a flow mapping entry. YAML does not let such
// a value hold a key. [tokens.Tokenize] reports a plain value and its ":"
// as an invalid token with this message, as in "{x: a: b, y: c}". The
// parser copy refuses each other such key at the first token of the value,
// as in "{x: \"a\": b, y: c}" and "{x: 'a'\n: b}".
const FlowValueKeyMessage = "a value of a flow mapping cannot hold an implicit key"

// FlowExplicitKeyMessage is the message of the [*yaml.SyntaxError] of an
// explicit key in the value of a flow mapping entry, as in
// "{x: ? \"a\" : b, y: c}". YAML does not let such a value hold a key. The
// parser copy refuses the value at its first token.
const FlowExplicitKeyMessage = "a value of a flow mapping cannot hold an explicit key"

// PairValueKeyMessage is the message of the [*yaml.SyntaxError] of a ":"
// before a "," or a "]" after the plain value of a pair in a flow
// sequence, as in "[a: b:]". YAML reads such a ":" as an indicator, so it
// makes a key of the value, and the value of a pair cannot hold a key.
// [tokens.Tokenize] reports the value and its ":" as an invalid token with
// this message.
const PairValueKeyMessage = "a value of a pair in a flow sequence cannot hold an implicit key"

// KeyBreakMessage is the message of the [*yaml.SyntaxError] of an implicit
// key of a flow collection on a line above its ":", as in "[1\n: b]". The
// key of a flow mapping entry can stand there, but YAML keeps each other
// implicit key and its ":" on one line. The parser copy refuses such a key
// of a pair in a flow sequence at the first token of the key, as in
// "[a\n: b]" and "[1\n: b]". That token is the tag or the
// anchor when the key has one, as in "[&x a\n: b]". The parser copy
// refuses such a key in the value of a flow mapping entry with
// [FlowValueKeyMessage] instead, as in "{x: a\n: b}".
const KeyBreakMessage = "map key definition includes an implicit line break"

// QuoteIndentMessage is the message of the [*yaml.SyntaxError] of a quoted
// scalar outside a flow collection with a line that does not pass the
// indent of the block node that holds the scalar, as in "key: 'a\nb'".
// YAML requires each line of such a scalar after the first to pass that
// indent. [tokens.Tokenize] reports such a scalar as an invalid token with
// this message.
const QuoteIndentMessage = "a line of a quoted scalar must be indented past the block node that holds it"

// InvalidVerbatimTagMessage starts the message of the [*yaml.SyntaxError]
// of a tag that starts with "!<" and does not match the production
// "!<" ns-uri-char+ ">" of YAML, as in "a: !<a b", or that names neither
// a local tag nor a URI, as in "- !<!> a" or "a: !<$:?> b". The message
// goes on with the quoted tag, as in `found invalid verbatim tag "!<a"`.
// [tokens.Tokenize] reports such a tag as an invalid token with that
// message.
const InvalidVerbatimTagMessage = "found invalid verbatim tag"

// InvalidTagMessage starts the message of the [*yaml.SyntaxError] of a tag
// shorthand that does not match the production c-ns-shorthand-tag of YAML,
// as in "a: !café 1", "a: !e!a!b 1", or "a: !! 1". The message goes on
// with the quoted tag, as in `found invalid tag "!café"`. It also starts
// the message of a tag that holds a "{" or a "}" outside a flow collection,
// which goes on with "character" and the quoted rune. [tokens.Tokenize]
// reports each such tag as an invalid token with such a message.
const InvalidTagMessage = "found invalid tag"

// HeaderIndentMessage is the message of the [*yaml.SyntaxError] of a block
// scalar header at or left of the column of the key, "?", or "-" that
// holds the scalar, as in "key:\n|\n x". YAML requires a block scalar to
// pass the indent of the block node that holds it. [tokens.Tokenize]
// reports such a header line as an invalid token with this message.
const HeaderIndentMessage = "a block scalar header must be indented past the block node that holds it"

// CommentSpaceMessage is the message of the [*yaml.SyntaxError] of a "#"
// that a rune other than a space, a tab, or a line break precedes outside a
// plain scalar, as in "[a,#c]". YAML opens a comment only after white space.
// [tokens.Tokenize] reports such a "#" and the rest of its line as an
// invalid token with this message.
const CommentSpaceMessage = "a comment must follow white space"

// ErrFlowPair matches the error of a key that follows a single pair in a
// flow sequence without a "," between them, as in "[a: b\n c: d]". The
// parser in internal/yamlparse refuses such a key, and its error unwraps
// to a [*yaml.SyntaxError].
var ErrFlowPair = yamlparse.ErrFlowPair

// misreadError returns the syntax error of the first token of run that
// the go-yaml parser can misread, or nil. Such a token is a "-", a plain
// scalar, an anchor or an alias, or the header of a block scalar. The "-"
// starts a block sequence where YAML does not hold one, starts a plain
// scalar that YAML refuses, or starts a line right below a plain scalar in
// a flow collection. The plain scalar holds a flow indicator inside a flow
// collection. The name of the anchor or the alias holds a flow indicator.
// The block scalar sits inside a flow collection. It reports whether
// the token is a "-" that starts a line right below a plain scalar.
//
// YAML puts a line break between the properties of a block sequence and
// its first "-". The parser refuses a "-" right after an anchor on its
// line, as in "a: &x - 1". It takes one right after a tag, and it reads
// "a: !t - 1" as {a: [1]}. The error of the "-" after the tag has
// [TagSequenceMessage]. The error of the "-" after the anchor has
// [AnchorSequenceMessage], the message of the parser.
//
// A flow collection does not hold a block sequence, and a plain scalar
// does not start with a "-" that a space follows. The parser reads
// "[- 1]" as [[1]] and "{a: - 1}" as {a: [1]}. The error of that "-" has
// [FlowSequenceMessage]. A "-" right after an anchor or a tag on its line
// inside a flow collection keeps the message of the anchor or the tag. So
// "[&x - 1]" fails as the parser fails it.
//
// Inside a flow collection, a plain scalar starts with a "-" only when a
// character other than a space, a line break, or a flow indicator follows
// the "-". The go-yaml lexer reads a "-" right before a ",", a "]", or a
// "}" as a plain scalar, so the parser reads "[-]" as ["-"] and "{a: -}"
// as {a: "-"}. The error of that "-" has [FlowIndicatorMessage], also
// after a tag. A "-" right before a ":" starts a plain scalar, so "{-: 1}"
// holds the key "-". The name "-" of an anchor or an alias is not a plain
// scalar.
//
// YAML ends a plain scalar inside a flow collection at each flow
// indicator, so such a scalar does not hold one. The go-yaml lexer ends
// the scalar at a "]" only inside a flow sequence and at a "}" only
// inside a flow mapping, as its counts of the open collections tell. So
// the parser reads "[a}]" as ["a}"] and "{a: b]}" as {a: "b]"}. The error
// of that scalar has [FlowScalarMessage], and it binds at the start of the
// scalar. The lexer reads a "-" right before such an indicator into the
// scalar too, as in "[-}]". The name of an anchor or an alias is not a
// plain scalar.
//
// YAML does not allow a flow indicator in the name of an anchor or an
// alias, inside a flow collection or outside one. The go-yaml lexer ends
// such a name at a ",", a "[", or a "{" only inside a flow collection, and
// at a "]" or a "}" as it ends a plain scalar there. Outside a flow
// collection it reads each flow indicator into the name. So the parser
// reads "[&x} 1, *x}]" as [1, 1] and "a: &x, 1" as {a: 1}. The error of
// such a name has [NameIndicatorMessage], and it binds at the "&" of the
// anchor or the "*" of the alias.
//
// A "-" that starts a line right below a plain scalar in a flow
// collection continues that scalar when the line passes the indent of the
// block node that holds the collection. [tokens.Tokenize] then reads the
// "-" into the scalar. The tokenizer reports a "-" at a line that does not
// pass that indent as an invalid token, as in "key: [a\n- c]". So the
// "-" gets a token of its own below a plain scalar only at a line that
// holds the key of a ":", as in "{a: b\n - c: d}", because YAML refuses a
// scalar on more than one line as such a key. YAML refuses the text, and
// so does the parser. The error of such a "-" has [FlowSequenceMessage],
// and the run takes the error of the parser in its place when the parser
// refuses the run.
//
// YAML allows a literal or a folded block scalar only in block context,
// so a flow collection does not hold one. The go-yaml parser takes one as
// an entry of a flow sequence or as a value of a flow mapping, so it reads
// "[x, >\n  a\n]" as ["x", "a\n"]. The error of such a scalar has
// [FlowBlockScalarMessage], and it binds at the header of the scalar.
//
// The run fails with this error unless the parser refuses a token before
// the token of the error. The error of a "-" binds at the "-".
func misreadError(run token.Tokens) (*yaml.SyntaxError, bool) {
	// The number of flow collections open at the token.
	depth := 0

	for i, tk := range run {
		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++

		case token.SequenceEndType, token.MappingEndType:
			depth--

		case token.SequenceEntryType:
			if i > 0 && run[i-1].Type == token.TagType && sameLine(run[i-1], tk) {
				return &yaml.SyntaxError{Message: TagSequenceMessage, Token: tk}, false
			}

			// The name of the anchor sits between the "&" and the "-".
			if i > 1 && run[i-2].Type == token.AnchorType && sameLine(run[i-2], tk) {
				return &yaml.SyntaxError{Message: AnchorSequenceMessage, Token: tk}, false
			}

			if depth > 0 && belowPlain(run, i) {
				return &yaml.SyntaxError{Message: FlowSequenceMessage, Token: tk}, true
			}

			if depth > 0 {
				return &yaml.SyntaxError{Message: FlowSequenceMessage, Token: tk}, false
			}

		case token.LiteralType, token.FoldedType:
			if depth > 0 {
				return &yaml.SyntaxError{Message: FlowBlockScalarMessage, Token: tk}, false
			}

		case token.AnchorType, token.AliasType:
			if i+1 < len(run) && run[i+1].Type == token.StringType &&
				strings.ContainsAny(run[i+1].Value, flowIndicators) {
				return &yaml.SyntaxError{Message: NameIndicatorMessage, Token: tk}, false
			}

		case token.StringType:
			// The string is the name of the anchor or the alias.
			if depth <= 0 || i > 0 && (run[i-1].Type == token.AnchorType || run[i-1].Type == token.AliasType) {
				continue
			}

			if strings.ContainsAny(tk.Value, flowIndicators) {
				return &yaml.SyntaxError{Message: FlowScalarMessage, Token: tk}, false
			}

			if tk.Value != "-" || !beforeFlowIndicator(run, i) {
				continue
			}

			return &yaml.SyntaxError{Message: FlowIndicatorMessage, Token: tk}, false

		default:
		}
	}

	return nil, false
}

// flowIndicators holds the flow indicators of YAML. A plain scalar inside
// a flow collection does not hold any of them.
const flowIndicators = ",[]{}"

// beforeFlowIndicator reports whether a flow indicator follows the plain
// scalar "-" at run[i] inside a flow collection. The go-yaml lexer ends
// that scalar only at a flow indicator or at a ":" right after the "-".
// It gives a "-" that a space, a line break, or the end of the text
// follows a token of the sequence entry type.
func beforeFlowIndicator(run token.Tokens, i int) bool {
	return i+1 >= len(run) || run[i+1].Type != token.MappingValueType
}

// belowPlain reports whether the "-" at run[i] starts a line right below
// a plain scalar.
func belowPlain(run token.Tokens, i int) bool {
	if i == 0 {
		return false
	}

	prev := run[i-1]
	if !plainScalar(prev.Type) || prev.Position == nil || run[i].Position == nil ||
		prev.Position.Line >= run[i].Position.Line {
		return false
	}

	// The name of an anchor or an alias is not a plain scalar.
	return i == 1 || run[i-2].Type != token.AnchorType && run[i-2].Type != token.AliasType
}

// plainScalar reports whether t is the type of a token of a plain scalar.
func plainScalar(t token.Type) bool {
	switch t {
	case token.StringType, token.NullType, token.BoolType, token.IntegerType,
		token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType,
		token.FloatType, token.InfinityType, token.NanType:
		return true
	default:
		return false
	}
}

// isDocumentGroup reports whether group, a token group of [SplitGroups],
// holds a YAML document. A group holds one when it opens with a "---"
// header or holds content. A group of comments, directives, and "..."
// markers alone does not hold one.
func isDocumentGroup(group token.Tokens) bool {
	if len(group) > 0 && group[0].Type == token.DocumentHeaderType {
		return true
	}

	return preamble.Len(group) < len(group)
}

// splitDocumentRuns cuts tks into runs that each parse on their own. The
// createDocumentTokens step of the go-yaml parser
// (v1.19.3-0.20260407131736-edee2f91616c) takes quadratic time over the
// documents of one run. A run ends after each marker that a token on a
// later line follows, and before each header that follows a token other
// than a comment. A header stays in the run of a directive or an anchor
// without a value before it, because the parser rejects a run that ends in
// either.
func splitDocumentRuns(tks token.Tokens) []token.Tokens {
	var (
		runs  []token.Tokens
		start int
		// Whether a directive follows the last header.
		directive bool
	)

	// The indexes of the last two tokens that are not comments.
	prev, prevprev := -1, -1

	for i, tk := range tks {
		if tk.Type == token.CommentType {
			continue
		}

		if prev >= 0 {
			last := tks[prev]

			switch {
			case last.Type == token.DocumentEndType && startsBelow(tk, last):
				// The comments on lines below the marker open the next run.
				cut := i
				for cut > prev+1 && startsBelow(tks[cut-1], last) {
					cut--
				}

				runs = append(runs, tks[start:cut])
				start = cut

			case tk.Type == token.DocumentHeaderType && last.Type != token.DocumentEndType:
				anchored := last.Type == token.AnchorType ||
					prevprev >= 0 && tks[prevprev].Type == token.AnchorType

				if last.Type == token.DocumentHeaderType || !directive && !anchored {
					runs = append(runs, tks[start:i])
					start = i
				}
			}
		}

		switch tk.Type {
		case token.DirectiveType:
			directive = true

		case token.DocumentHeaderType:
			directive = false

		default:
		}

		prevprev, prev = prev, i
	}

	return append(runs, tks[start:])
}

// dropStrandedComments returns run without the whole-line comments that
// make the go-yaml parser reject or misread valid YAML. The decoder reads
// YAML without its comments.
//
// It drops the comments before a ":", ",", "]", or "}", and where a flow
// mapping expects a key. Outside a flow collection, it keeps the comments
// between a tag and a ":", and the comments before a ":" that starts an
// empty key in a block mapping. It also keeps the comments before the ":" of an
// explicit key that neither ends in an anchor nor holds a ":" outside a
// flow collection, unless the value after that ":" is a scalar, a flow
// collection, or a block scalar header that ends in a line comment. Below
// a "&" without a name, it keeps every comment. Outside a flow collection,
// [breaksAnchor] decides below an anchor without a value.
// Outside a flow collection, the comments between the name of an anchor
// and a ":" below it do not drop for the ":" when no ":" or "?" stands
// before the anchor on its line. The parser takes that anchor as a
// property of the mapping. The ":" of an explicit key still drops them.
// The dropped comments stay among the tokens of the input, where
// [SplitGroups] still hands them to their documents.
func dropStrandedComments(run token.Tokens) token.Tokens {
	kept := make(token.Tokens, 0, len(run))

	s := scan{run: run}

	for i := 0; i < len(run); {
		if run[i].Type != token.CommentType {
			s.read(i)

			kept = append(kept, run[i])

			i++

			continue
		}

		next := i
		for next < len(run) && run[next].Type == token.CommentType {
			next++
		}

		stranded := s.drops(i, next)

		for j := i; j < next; j++ {
			if stranded && startsBelow(run[j], s.last) {
				continue
			}

			kept = append(kept, run[j])
		}

		i = next
	}

	return kept
}

// scan holds what [dropStrandedComments] has read of run so far.
type scan struct {
	// The last two tokens other than comments that hold text.
	last, beforeLast *token.Token
	run              token.Tokens
	// The types of the "[" and "{" tokens of the flow collections that
	// hold the scan, the innermost last.
	flows []token.Type
	// The index of the last anchor in run.
	anchor int
	// Whether the document the scan is in has shown a directive that
	// awaits its header.
	directive bool
}

// read reads run[i], a token other than a comment.
func (s *scan) read(i int) {
	tk := s.run[i]

	if s.directive && tk.Type != token.DocumentHeaderType && tk.Type != token.DocumentEndType {
		// The name and the parameters of a directive are not content of
		// the document.
		return
	}

	switch tk.Type {
	case token.DocumentHeaderType, token.DocumentEndType:
		s.directive, s.flows = false, s.flows[:0]

	case token.DirectiveType:
		s.directive = true

	case token.SequenceStartType, token.MappingStartType:
		s.flows = append(s.flows, tk.Type)

	case token.SequenceEndType, token.MappingEndType:
		if len(s.flows) > 0 {
			s.flows = s.flows[:len(s.flows)-1]
		}

	case token.AnchorType:
		s.anchor = i

	default:
	}

	if strings.Trim(tk.Origin, " \t\r\n") != "" {
		s.beforeLast, s.last = s.last, tk
	}
}

// drops reports whether the comments at run[i:next] drop when they sit
// on lines of their own.
func (s *scan) drops(i, next int) bool {
	run := s.run

	// A "&" with no name ends the content.
	bare := s.last != nil && s.last.Type == token.AnchorType

	// The name of an anchor ends the content when the anchor has no
	// value.
	anchored := s.beforeLast != nil && s.beforeLast.Type == token.AnchorType

	// Whether the comments close the document.
	closes := next == len(run) ||
		run[next].Type == token.DocumentHeaderType || run[next].Type == token.DocumentEndType

	// The parser takes a comment before a ":" as a key. Outside a flow
	// collection, it does not when the ":" follows a tag, ends an explicit
	// key, starts an empty key, or follows an anchor that is a property of
	// its mapping. The anchor at the end of an explicit key is not a
	// property of a mapping. The comments before the ":" of an explicit key
	// also drop when the key ends in an anchor or when the value has a line
	// comment that they would take the place of.
	stranded := next < len(run) && run[next].Type == token.MappingValueType &&
		(len(s.flows) > 0 || s.last == nil ||
			s.last.Type != token.TagType &&
				(anchored || !endsExplicitKey(run, next) || endsInLineComment(run, next))) &&
		(len(s.flows) > 0 || endsExplicitKey(run, next) || !mappingAnchor(run, next)) &&
		(len(s.flows) > 0 || !emptyKeyColon(run, next))

	switch {
	case bare:
		// Without the comments, the parser would take the token below
		// them as the name of the anchor.
		return false

	case len(s.flows) > 0:
		return stranded || next < len(run) && endsFlowEntry(run[next]) ||
			startsFlowKey(s.last, s.flows[len(s.flows)-1])

	case anchored:
		// The first comment on a line of its own, past any comment on
		// the line where the last token starts.
		below := i
		for below < next && !startsBelow(run[below], s.last) {
			below++
		}

		return stranded || below < next && !closes && breaksAnchor(run, s.anchor, below, next)

	default:
		return stranded
	}
}

// AnchorsFirst returns tks with each anchor that follows a collection tag
// moved before that tag, together with its name. YAML takes the tag and
// the anchor of a node in either order. So "!!map &x {a: b}" holds the
// mapping {a: b} under the anchor x. The go-yaml parser wants the
// collection right after a !!map, !!set, !!seq, or !!omap tag, and it
// refuses the text. It reads "&x !!map {a: b}" as YAML does. [Parse] hands
// the parser each run with the anchors first. The parser thus reads both
// orders the same way. The comments between the tag and the anchor stay
// after the tag.
//
// An anchor stays after the tag when it holds a key on its own line, as in
// "!!map\n&x a: b". There the tag belongs to the mapping and the anchor
// belongs to the key a, and the parser reads them that way. A "&" without
// a name stays after the tag too. The parser takes the token after a "&"
// as its name, even past a comment, so a moved "&" takes the tag as its
// name. Each token keeps its position. AnchorsFirst returns tks itself
// when it does not move an anchor.
//
// In a document under a "%TAG !!" directive with a custom prefix, an
// anchor stays after a "!!" tag. There "!!map" names a tag of that prefix,
// and the parser reads it as it reads "!!x", which takes the anchor in
// either order. A verbatim tag of the YAML core schema, such as
// "!<tag:yaml.org,2002:map>", names its tag in full, so its anchor moves
// under that directive too. A tag whose %TAG handle maps to the prefix of
// the YAML core schema names a collection tag too, such as "!e!map" when
// a directive gives "!e!" the prefix "tag:yaml.org,2002:".
func AnchorsFirst(tks token.Tokens) token.Tokens {
	var (
		moved     token.Tokens
		secondary secondaryTagScope
		handles   yamlscan.TagHandles
	)

	for i := 0; i < len(tks); i++ {
		secondary.track(tks, i)
		handles.Track(tks[i])

		if tks[i].Type != token.TagType || !collectionTag(handles.Tag(tks[i].Value)) ||
			secondary.active && strings.HasPrefix(tks[i].Value, "!!") {
			continue
		}

		at := nextBody(tks, i)

		if at+1 >= len(tks) || tks[at].Type != token.AnchorType ||
			!anchorName(tks[at], tks[at+1]) || holdsKey(tks, at) {
			continue
		}

		if moved == nil {
			moved = slices.Clone(tks)
		}

		// The tag and the comments after it go right after the name.
		copy(moved[i+2:at+2], tks[i:at])

		moved[i], moved[i+1] = tks[at], tks[at+1]

		i = at + 1
	}

	if moved == nil {
		return tks
	}

	return moved
}

// secondaryTagScope tracks the "%TAG !!" directive with a custom prefix
// that governs the tokens of a stream, as the parser copy in
// internal/yamlparse tracks it. Create instances with the zero value.
type secondaryTagScope struct {
	// Pending reports whether a directive before the next "---" gives "!!"
	// a custom prefix.
	pending bool
	// Active reports whether such a directive governs the current
	// document.
	active bool
}

// track updates s at tks[i]. A "%TAG !!" directive sets the pending flag,
// unless its prefix is "tag:yaml.org,2002:", the default prefix of "!!".
// The next "---" makes the pending flag active, and the "---" or the "..."
// after it ends the document that the directive governs.
//
//	%TAG !! tag:a,2000:
//	---
//	!!map &x : 1 <= active
//	---
//	!!map &x {a: 1} <= not active
func (s *secondaryTagScope) track(tks token.Tokens, i int) {
	tk := tks[i]

	switch tk.Type {
	case token.DirectiveType:
		if i+3 < len(tks) && tks[i+1].Value == "TAG" && tks[i+2].Value == "!!" &&
			sameLine(tks[i+2], tk) && sameLine(tks[i+3], tk) {
			s.pending = tks[i+3].Value != "tag:yaml.org,2002:"
		}

	case token.DocumentHeaderType:
		s.active = s.pending
		s.pending = false

	case token.DocumentEndType:
		s.active = false

	default:
	}
}

// anchorName reports whether name is the name of the anchor at amp. The
// name is not a comment, and it starts on the line of the "&", right after
// it. The parser takes the token after a "&" as its name, even when a
// comment or a line break comes between them.
func anchorName(amp, name *token.Token) bool {
	return name.Type != token.CommentType && sameLine(name, amp) &&
		name.Position.Column == amp.Position.Column+1
}

// collectionTag reports whether name, the resolved name of a tag, is a
// name that the go-yaml parser reserves for a collection: !!map, !!set,
// !!seq, or !!omap.
func collectionTag(name token.ReservedTagKeyword) bool {
	switch name {
	case token.MappingTag, token.SetTag, token.SequenceTag, token.OrderedMapTag:
		return true

	default:
		return false
	}
}

// holdsKey reports whether the anchor at tks[at] holds a key that starts
// on its line, as in "&x a: 1". The node of the anchor follows its name
// and any other tag or anchor on the line. The key is a scalar, an alias,
// or a flow collection, and a ":" follows it.
func holdsKey(tks token.Tokens, at int) bool {
	// The name of the anchor follows its "&".
	j := nextBody(tks, at+1)

	for j < len(tks) && sameLine(tks[j], tks[at]) &&
		(tks[j].Type == token.TagType || tks[j].Type == token.AnchorType) {
		if tks[j].Type == token.AnchorType {
			j = nextBody(tks, j)
		}

		j = nextBody(tks, j)
	}

	if j >= len(tks) || !sameLine(tks[j], tks[at]) {
		return false
	}

	switch t := tks[j].Type; t {
	case token.SequenceStartType, token.MappingStartType:
		j = flowEnd(tks, j)

	case token.AliasType:
		// The name of the alias follows its "*".
		j = nextBody(tks, j)

	default:
	}

	j = nextBody(tks, j)

	return j < len(tks) && tks[j].Type == token.MappingValueType
}

// nextBody returns the index of the first token after tks[i] that is not a
// comment, or len(tks) when every token after tks[i] is a comment.
func nextBody(tks token.Tokens, i int) int {
	i++
	for i < len(tks) && tks[i].Type == token.CommentType {
		i++
	}

	return i
}

// flowEnd returns the index of the "]" or "}" that closes the flow
// collection that the "[" or "{" at tks[start] opens, or len(tks) when the
// collection does not close.
func flowEnd(tks token.Tokens, start int) int {
	depth := 0

	for j := start; j < len(tks); j++ {
		switch tks[j].Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++

		case token.SequenceEndType, token.MappingEndType:
			depth--
			if depth == 0 {
				return j
			}

		default:
		}
	}

	return len(tks)
}

// nullEmptyAnchors puts a null in place of each comment that the parser
// took as the value of an anchor of file. The null has the token type and
// position of the implicit null that the parser gives an anchor without a
// value. Without the null, the go-yaml decoder rejects the comment in a
// typed target and gives a pointer a value for it.
func nullEmptyAnchors(file *ast.File) {
	for _, doc := range file.Docs {
		astnode.Inspect(doc, func(node ast.Node) bool {
			anchor, ok := node.(*ast.AnchorNode)
			if !ok || astnode.HasContent(anchor.Value) {
				return node.Type() != ast.CommentType
			}

			var pos *token.Position

			if anchor.Start != nil && anchor.Start.Position != nil {
				p := *anchor.Start.Position
				p.Column++
				pos = &p
			}

			tk := token.New("null", " null", pos)
			tk.Type = token.ImplicitNullType
			anchor.Value = ast.Null(tk)

			return true
		})
	}
}

// endsFlowEntry reports whether tk is a ",", "]", or "}", which ends an
// entry or a collection in flow style.
func endsFlowEntry(tk *token.Token) bool {
	switch tk.Type {
	case token.CollectEntryType, token.SequenceEndType, token.MappingEndType:
		return true

	default:
		return false
	}
}

// endsExplicitKey reports whether the ":" at run[colon], outside a flow
// collection, ends the explicit key of a block mapping. That ":" stands
// at the column of the "?" of its key, and no token other than a comment
// starts at that column between them. It skips the tokens inside a flow
// collection, so the "?" of "{? A}" never pairs with a ":" on a later
// line. It reports false for a key that holds a ":" outside a flow
// collection, as in "? - a: b". The parser refuses such a key at another
// token when it reads the comments.
func endsExplicitKey(run token.Tokens, colon int) bool {
	at := run[colon].Position
	if at == nil {
		return false
	}

	// The depth of the flow collections that hold run[k], counted from
	// the ":".
	depth := 0

	for k := colon - 1; k >= 0; k-- {
		tk := run[k]

		switch tk.Type {
		case token.SequenceEndType, token.MappingEndType:
			depth++

		case token.SequenceStartType, token.MappingStartType:
			depth--

		case token.MappingValueType:
			if depth == 0 {
				return false
			}

		default:
		}

		if depth != 0 || tk.Type == token.CommentType || tk.Position == nil || tk.Position.Column != at.Column {
			continue
		}

		return tk.Type == token.MappingKeyType
	}

	return false
}

// endsInLineComment reports whether a comment ends the line where the
// value of the ":" at run[colon] ends, when that value is a scalar, a flow
// collection, or the header of a block scalar. The parser gives the
// comment lines before the ":" of an explicit key to the value as its head
// comment. That head comment takes the place of the line comment of such
// a value, as in "? [j]\n# c\n: 2 # v". An alias keeps both comments.
func endsInLineComment(run token.Tokens, colon int) bool {
	end := nextBody(run, colon)
	if end >= len(run) {
		return false
	}

	switch run[end].Type {
	case token.AnchorType, token.TagType, token.AliasType, token.SequenceEntryType, token.MappingKeyType,
		token.MappingValueType, token.DocumentHeaderType, token.DocumentEndType, token.DirectiveType:
		return false

	case token.SequenceStartType, token.MappingStartType:
		end = flowEnd(run, end)

	default:
	}

	if end+1 >= len(run) || run[end+1].Type != token.CommentType {
		return false
	}

	before, after := run[end].Origin, run[end+1].Origin

	return !strings.ContainsAny(before[len(strings.TrimRight(before, " \t\r\n")):], "\r\n") &&
		!strings.ContainsAny(after[:len(after)-len(strings.TrimLeft(after, " \t\r\n"))], "\r\n")
}

// startsFlowKey reports whether tk is the "{" or a "," of a flow mapping,
// which a key follows. A token of type flow opens the innermost flow
// collection around tk. It reports false when tk is nil.
func startsFlowKey(tk *token.Token, flow token.Type) bool {
	if tk == nil || flow != token.MappingStartType {
		return false
	}

	return tk.Type == token.MappingStartType || tk.Type == token.CollectEntryType
}

// breaksAnchor reports whether the comments between the named anchor at
// run[at] and the node at run[next] change the value the parser gives the
// anchor. It reports false when a token it compares does not have a
// position. The parseMapValue and parseSequenceValue steps of the parser
// give a null value to an anchor right after a "-" or a key's ":". They
// do so when the first whole-line comment, at run[below], starts left of
// the "-" or key.
func breaksAnchor(run token.Tokens, at, below, next int) bool {
	comment, tk := run[below], run[next]
	if comment.Position == nil || tk.Position == nil {
		return false
	}

	// The index of the "-" or the start of the key.
	holder, mapping := anchorHolder(run, at)
	if holder < 0 || run[holder].Position == nil {
		return false
	}

	var (
		col   = run[holder].Position.Column
		entry = tk.Type == token.SequenceEntryType
		// Whether the parser gives the anchor a null value with the
		// comments in the tree.
		null = comment.Position.Column < col
	)

	switch {
	case tk.Position.Column > col, mapping && entry && tk.Position.Column == col:
		return null

	case null:
		return false

	case tk.Position.Column < col:
		return true

	case mapping:
		return startsKey(run, next)

	default:
		return entry
	}
}

// startsKey reports whether a key of a block mapping starts at run[at],
// the first token on its line. A key starts there when that token is a
// "?" or a ":", or when a ":" follows it on its line. A "[" or "{" before
// that ":" makes the line a flow collection, which the parser does not
// read as a key, so startsKey reports false for it.
func startsKey(run token.Tokens, at int) bool {
	if run[at].Type == token.MappingKeyType {
		return true
	}

	for j := at; j < len(run) && sameLine(run[j], run[at]); j++ {
		switch run[j].Type {
		case token.MappingValueType:
			return true

		case token.SequenceStartType, token.MappingStartType:
			return false

		default:
		}
	}

	return false
}

// anchorHolder returns the index of the "-" that the anchor at run[at]
// directly follows on its line, or of the start of the key whose ":" it
// directly follows there, as [keyStart] finds it. The boolean reports
// whether the anchor follows a key. It returns -1 when the anchor does
// not follow either.
func anchorHolder(run token.Tokens, at int) (int, bool) {
	i := at - 1
	if i < 0 || !sameLine(run[i], run[at]) {
		return -1, false
	}

	switch run[i].Type {
	case token.SequenceEntryType:
		return i, false

	case token.MappingValueType:
		return keyStart(run, i), true

	default:
		return -1, false
	}
}

// keyStart returns the index of the token where the key of the ":" at
// run[colon] starts on its line. That token is the first token past any
// "-", "?", or ":", which might be an anchor or a tag. Outside a flow
// collection, the parser reads a key and its ":" after a "?" as a pair of
// a compact mapping, the node of the explicit key, as in "? \n  a: &x".
// The pair can also stand on the line of the "?". So the key starts past
// the "?". The function returns the "?" when the ":" directly follows it.
// It returns -1 when the ":" does not follow a token of a key on its line.
func keyStart(run token.Tokens, colon int) int {
	start := -1

	for k := colon - 1; k >= 0 && sameLine(run[k], run[colon]); k-- {
		switch run[k].Type {
		case token.MappingKeyType:
			if start < 0 {
				return k
			}

			return start

		case token.SequenceEntryType, token.MappingValueType, token.DocumentHeaderType:
			return start

		default:
		}

		start = k
	}

	return start
}

// emptyKeyColon reports whether the ":" at run[next] starts a pair with an
// empty key in a block mapping, past the comments before it. It reports
// false when a "?" can take the ":" as the end of its key, and when a node
// alone on its line at the column of the ":", or right after a "-" there,
// stands before the comments. The parser takes such a node as the key of
// the ":". It also reports false below an anchor without a value that
// follows a ":" at another column. The parser reads the ":" at run[next]
// correctly there only without the comments.
func emptyKeyColon(run token.Tokens, next int) bool {
	if next == len(run) || run[next].Type != token.MappingValueType || run[next].Position == nil {
		return false
	}

	k := next - 1
	for k >= 0 && run[k].Type == token.CommentType {
		k--
	}

	if k < 0 {
		return true
	}

	colon := run[next].Position.Column

	// Walk back to the first token that starts its line at the column of
	// the ":" or left of it. A "?" on the way can take the ":".
	for j := k; j >= 0; j-- {
		tk := run[j]
		if tk.Type == token.CommentType || tk.Position == nil || tk.Position.Column > colon {
			continue
		}

		if tk.Type == token.MappingKeyType {
			return false
		}

		p := j - 1
		for p >= 0 && run[p].Type == token.CommentType {
			p--
		}

		if p < 0 || !sameLine(run[p], tk) {
			break
		}
	}

	// Below an anchor without a value after a ":" on its line, the parser
	// reads a ":" right or left of that ":" correctly only without the
	// comments.
	if k > 0 && run[k-1].Type == token.AnchorType && anchorName(run[k-1], run[k]) {
		a := k - 1
		for a > 0 && sameLine(run[a-1], run[a]) &&
			(run[a-1].Type == token.TagType || run[a-1].Type == token.AnchorType) {
			a--
		}

		if a > 0 && sameLine(run[a-1], run[a]) && run[a-1].Type == token.MappingValueType &&
			run[a-1].Position != nil && run[a-1].Position.Column != colon {
			return false
		}
	}

	switch run[k].Type {
	case token.MappingValueType, token.SequenceEntryType, token.DocumentHeaderType,
		token.SequenceEndType, token.MappingEndType:
		return true

	case token.MappingKeyType:
		return false

	default:
	}

	start := nodeStart(run, k)
	if run[start].Position == nil {
		return false
	}

	if run[start].Position.Column != colon {
		return true
	}

	p := start - 1
	if p < 0 || !sameLine(run[p], run[start]) {
		return false
	}

	// The parser takes a node right after a "-" as the key of the ":",
	// whatever stands before that "-".
	return run[p].Type != token.SequenceEntryType
}

// nodeStart returns the index of the first token of the node that ends at
// run[end] on the line where the node starts. That token is the first tag,
// anchor, or alias before the node, or run[end] itself.
func nodeStart(run token.Tokens, end int) int {
	start := end

	for start > 0 && sameLine(run[start-1], run[start]) {
		prev := run[start-1]

		switch {
		case prev.Type == token.TagType || prev.Type == token.AnchorType || prev.Type == token.AliasType:
			start--

		case start > 1 && (run[start-2].Type == token.AnchorType || run[start-2].Type == token.AliasType) &&
			anchorName(run[start-2], prev):
			start -= 2

		default:
			return start
		}
	}

	return start
}

// mappingAnchor reports whether the last token before the comments that
// end at run[next] is the name of an anchor with no ":" or "?" before it on
// its line. The parser takes such an anchor above a ":" as a property of
// the block mapping that the ":" starts.
func mappingAnchor(run token.Tokens, next int) bool {
	k := next - 1
	for k >= 0 && run[k].Type == token.CommentType {
		k--
	}

	if k < 1 || run[k-1].Type != token.AnchorType {
		return false
	}

	for j := k - 2; j >= 0 && sameLine(run[j], run[k-1]); j-- {
		if run[j].Type == token.MappingValueType || run[j].Type == token.MappingKeyType {
			return false
		}
	}

	return true
}

// sameLine reports whether a and b start on the same line. It reports
// false when either token does not have a position.
func sameLine(a, b *token.Token) bool {
	return a.Position != nil && b.Position != nil && a.Position.Line == b.Position.Line
}

// startsBelow reports whether tk starts on a line below the line mark
// starts on. It reports false when mark is nil or either token does not
// have a position.
func startsBelow(tk, mark *token.Token) bool {
	return mark != nil && tk.Position != nil && mark.Position != nil &&
		tk.Position.Line > mark.Position.Line
}

// bindsBefore reports whether failure holds an error of the parser that
// binds at a token before tk, a token of the run of failure. A failure
// after a panic, and an error without a token of the run, do not bind
// before any token.
func (r *Result) bindsBefore(failure *Failure, tk *token.Token) bool {
	var yamlErr yaml.Error

	if failure == nil || !errors.As(failure.Err, &yamlErr) {
		return false
	}

	at, ok := r.Index[yamlErr.GetToken()]

	return ok && at < r.Index[tk]
}
