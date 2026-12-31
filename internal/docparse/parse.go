package docparse

import (
	"errors"
	"math"
	"runtime/debug"
	"slices"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/preamble"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Result is what [Parse] returns for a stream of tokens. [Fail] returns
// one for a stream that the caller refuses before the parse.
type Result struct {
	// File holds the documents of the runs that parsed and the stand-ins
	// of the runs that did not, in file order. In a Result of Fail, it
	// holds one stand-in for the whole stream.
	File *ast.File
	// Index maps each copy of a token that Parse passes to the parser to
	// the index of the token in the input. It is empty in a Result of
	// Fail, because Fail does not copy tokens.
	Index map[*token.Token]int
	// The stand-ins among the Docs of File. The map is nil when every run
	// parsed.
	standIns map[*ast.DocumentNode]standIn
	// Tokens holds the copies of the input that Parse passes to the
	// parser, each at the index of its own token. It is nil in a Result of
	// Fail.
	Tokens token.Tokens
	// Failures holds each run that did not parse, in file order. In a
	// Result of Fail, it holds the whole stream as one run.
	Failures []Failure
}

// Failure is a run of tokens that did not parse. The parser refused the
// run or panicked on it, or the run failed before the parser read it. A
// run past a limit of [ParseLimits] fails before the parser reads it, and
// so does the stream of [Fail].
//
// The parser refuses each run that holds an invalid token before it reads
// the run. So the first invalid token of a run fails the run, even when
// the parser refuses an earlier token. For each token that the parser
// misreads, [tokens.Tokenize] reports an invalid token. The docs of the
// message constants, such as [TagSequenceMessage], describe those tokens.
//
// The parser also refuses a run with a second key in a single pair of a
// flow sequence, as in "[a: b\n c: d]".
type Failure struct {
	// Err is the error of the run, or nil after a panic. It is the error
	// that the parser returned, or the error that the caller passed to
	// [Fail]. A run past the byte limit has a [*SizeError], and a run past
	// the depth limit has a [*DepthError]. A run that fails the check of
	// [Limits.Printable] has a [*CharacterError].
	//
	// The error of the parser for a second key in a single pair of a flow
	// sequence matches [ErrFlowPair]. The error of an invalid token whose
	// message has a sentinel matches that sentinel. For example, the error
	// with [TagSequenceMessage] matches [ErrTagSequence]. Each error that
	// matches one of these sentinels unwraps to a [*yaml.SyntaxError].
	Err error
	// Panic is the value the parser panicked with, or nil.
	Panic any
	// Stack is the stack of the goroutine at the panic, as [debug.Stack]
	// formats it.
	Stack []byte
	// Run holds the tokens of the run.
	Run token.Tokens
}

// standIn describes a node that the file holds in place of the nodes of
// tokens that did not parse. [Result.fail] adds one to the file for each
// token group of a run that did not parse. [Fail] adds one for a whole
// stream.
type standIn struct {
	// The token that gives the stand-in its place in the file. It is nil
	// when the tokens of the stand-in do not carry a position.
	anchor *token.Token
	// The index in Failures of the run, for a stand-in that carries the
	// failure of the run. It is -1 for each other stand-in, such as one
	// for the comments and directives above a header. The parser gives
	// those comments and directives a node of their own.
	failure int
}

// Parse parses tks, a stream of tokens, with [yamlparse.ParseComments] and
// opts. Each run of documents parses on its own, so a run that the parser
// refuses does not affect the documents of other runs. [Result.File] holds
// stand-ins in place of the documents of such a run, and [Result.Failures]
// holds the run.
//
// Parse passes the parser the copies of the tokens that [tokens.ForParser]
// makes, because the parser relinks comment tokens and the caller shares
// tks. After the parser returns, each copy takes back the Origin and
// position of its own token. [Result.Tokens] keeps the order of tks. Parse
// then changes some copies, because go-yaml's printer writes some block
// scalars and some values of explicit keys as text that reads as another
// value.
//
// # Empty Lines
//
// Go-yaml's printer drops the empty lines at the end of a block scalar. A
// scalar with the keep indicator "+" reads each of them as a line break of
// its value. So in the copy of the content of such a scalar, each of those
// lines takes the indentation of the scalar. Before a key or a comment
// line, the printer can write a blank line that stands for the last of
// those lines. That last line then does not take the indentation. A scalar
// whose content is not indented keeps its Origin, because a space there
// makes a line of content. The printer thus drops the empty lines of that
// scalar.
//
// A scalar with the keep indicator can end at a line of content that holds
// only spaces, without an empty line after it. The printer measures the
// gap after such a line from the first line of the content, so it writes a
// blank line there too. That blank line reads as one more line break of
// the value. So the copy of the key or the comment after such a scalar
// links back to the content through a stub token that [blankline.Drop]
// adds. The printer then does not write the blank line.
//
// # Explicit Keys
//
// Go-yaml's printer writes a flow collection value of a deeper indent
// level than its key on a line of its own. For an explicit key of a block
// mapping, that line can put the collection at or left of the node of the
// key. YAML reads a collection there as a key without a ":". So the copy
// of the first token of such a value takes the indent level of the "?".
// The printer then writes the value after the ":", as it writes a scalar.
//
// The value keeps its level in these cases:
//
//   - The printed key ends in a comment.
//   - The pair is inside the node of another explicit key.
//   - The pair has a comment after its ":", and the value starts right of
//     the node on the last printed line of the key. The printer keeps that
//     comment only when the value is on a line of its own.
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
	// Printable makes a run fail when it holds a character that YAML does
	// not allow, as [Unprintable] finds it. When Printable is false,
	// ParseLimits does not check the characters.
	Printable bool
}

// ParseLimits is [Parse] with limits on each run of documents. It makes
// these checks in order before the parser reads a run, and the parser does
// not read a run that fails one:
//
//  1. A run that holds more bytes than limits allows fails with a
//     [*SizeError]. The time and memory of the parser grow faster than the
//     text of a run.
//  2. A run that holds a document past the depth limit fails with a
//     [*DepthError]. The memory of the parser grows with the square of the
//     depth.
//  3. With [Limits.Printable], a run that holds a character that YAML does
//     not allow fails with a [*CharacterError]. This check reads every
//     token of the run, so the run fails with this error even when the
//     parser refuses an earlier token.
func ParseLimits(tks token.Tokens, limits Limits, opts ...yamlparse.Option) *Result {
	return parse(tks, limits, yamlparse.ParseComments, opts)
}

// ParseWithoutComments is [Parse] without the comments of tks, as
// yaml.Unmarshal parses a text. The mode of the parser decides only
// whether the parser reads the comment tokens. So a stream without
// comments parses as Parse parses it.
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

	// Tks does not hold nil tokens, so each copy sits at the index of its
	// own token.
	defer func() {
		for i, tk := range copies {
			tk.Origin = tks[i].Origin

			// ForParser gives each copy a Position of its own, so the
			// write does not change the token of tks.
			if tk.Position != nil && tks[i].Position != nil {
				*tk.Position = *tks[i].Position
			}
		}

		keepEmptyLines(r.File)
		levelExplicitKeyValues(r.File)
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

		f, failure := parseRun(run, mode, opts)

		if failure == nil {
			r.File.Docs = append(r.File.Docs, f.Docs...)

			continue
		}

		failure.Run = run

		r.fail(*failure)
	}

	// The parser returns one empty document for an empty file, but none
	// for a stream of "..." markers alone. Such a stream gets one here,
	// and its first marker ends the document. So the stream decodes to the
	// zero value as an empty file does, although it does not hold a
	// document in YAML.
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

// Fail returns the [Result] of tks, a stream that the caller refuses with
// err before any parse, such as one past a byte limit. The parser does not
// read tks, so the file does not hold a node for each document of the
// stream. It holds one stand-in, which carries err. The Result does not
// hold copies of the tokens of tks.
//
// [Result.Documents] gives the document of that stand-in every token of
// tks when every token has a position, as the tokens of [tokens.Tokenize]
// do. Documents places a document by the positions of its tokens. The
// document might thus lack tokens of a stream that holds a token without a
// position.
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

// fail records f, a run that did not parse. It adds a stand-in to the file
// for each token group that [SplitGroups] cuts from the run. The documents
// of the run thus keep their places and tokens. The stand-in of a group
// that [isDocumentGroup] reports carries f. Any other stand-in folds into
// a document, as a node that the parser separates from its document does.
// When no group of the run holds a document, the stand-in of the first
// group carries f, so at least one document always names f.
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

			// SplitGroups starts a group at each header, so a header is
			// the first token of its group.
			if len(group) > 0 && group[0].Type == token.DocumentHeaderType {
				node.Start = group[0]
			}
		}

		r.File.Docs = append(r.File.Docs, node)
		r.standIns[node] = in
	}
}

// parseRun parses run, one run of [splitDocumentRuns], in mode with opts.
// It uses the copy of go-yaml's parser in internal/yamlparse. It returns
// the [Failure] of a run that the parser refuses or panics on. The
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
			failure = &Failure{Err: refusal(err)}
		}
	}()

	return f, failure
}

// TagSequenceMessage is the message of the [*yaml.SyntaxError] of a "-"
// right after a tag on its line, as in "a: !t - 1". [tokens.Tokenize]
// reports the "-" as an invalid token with this message, and the error of
// the run matches [ErrTagSequence].
const TagSequenceMessage = "sequence entries are not allowed after tag on the same line"

// AnchorSequenceMessage is the message of the [*yaml.SyntaxError] of a "-"
// right after an anchor on its line, as in "a: &x - 1". [tokens.Tokenize]
// reports the "-" as an invalid token with this message, and the error of
// the run matches [ErrAnchorSequence]. The message is the same as the
// message of the go-yaml parser for that "-".
const AnchorSequenceMessage = "sequence entries are not allowed after anchor on the same line"

// FlowSequenceMessage is the message of the [*yaml.SyntaxError] of a "-"
// that starts a sequence entry inside a flow collection, as in "[- 1]".
// [tokens.Tokenize] reports the "-" as an invalid token with this message,
// and the error of the run matches [ErrFlowSequence].
const FlowSequenceMessage = "sequence entries are not allowed in a flow collection"

// FlowIndicatorMessage is the message of the [*yaml.SyntaxError] of a
// plain scalar that starts with a "-" right before a flow indicator, as in
// "[-]". [tokens.Tokenize] reports the "-" as an invalid token with this
// message, and the error of the run matches [ErrFlowIndicator].
const FlowIndicatorMessage = "a plain scalar cannot start with a \"-\" before a flow indicator"

// FlowScalarMessage is the message of the [*yaml.SyntaxError] of a plain
// scalar inside a flow collection that holds a flow indicator, as in
// "[a}]". [tokens.Tokenize] reports the scalar as an invalid token with
// this message, and the error of the run matches [ErrFlowScalar].
const FlowScalarMessage = "a plain scalar in a flow collection cannot hold a flow indicator"

// NameIndicatorMessage is the message of the [*yaml.SyntaxError] of the
// name of an anchor or an alias that holds a flow indicator, as in "[&x}
// 1]". [tokens.Tokenize] reports the "&" or the "*" of the name as an
// invalid token with this message, and the error of the run matches
// [ErrNameIndicator].
const NameIndicatorMessage = "the name of an anchor or an alias cannot hold a flow indicator"

// FlowBlockScalarMessage is the message of the [*yaml.SyntaxError] of a
// literal or a folded block scalar inside a flow collection, as in "[x,
// |\n  a\n]". [tokens.Tokenize] reports the header of the scalar as an
// invalid token with this message, and the error of the run matches
// [ErrFlowBlockScalar].
const FlowBlockScalarMessage = "a flow collection cannot hold a block scalar"

// FlowIndentMessage is the message of the [*yaml.SyntaxError] of a line of
// a flow collection that does not pass the indent of the block node that
// holds the collection. YAML requires each line of the collection to pass
// that indent. [tokens.Tokenize] reports an invalid token with this
// message. That token is the first character of such a line, or the quoted
// scalar that the line continues.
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

// SpaceOnlyIndentMessage is the message of the [*yaml.SyntaxError] of a
// block scalar with a leading blank line that holds more spaces than its
// first content line, as in "a: |\n   \n  foo\n". YAML refuses such a
// line. [tokens.Tokenize] reports the blank lines and the first rune of
// the content as an invalid token with this message. The message is the
// same as the message of go-yaml's scanner, which refuses only some of
// those texts.
const SpaceOnlyIndentMessage = "invalid number of indent is specified after space only"

// FlowValueKeyMessage is the message of the [*yaml.SyntaxError] of an
// implicit key in the value of a flow mapping entry. YAML does not let
// such a value hold a key. [tokens.Tokenize] reports a plain value and its
// ":" as an invalid token with this message, as in "{x: a: b, y: c}". The
// parser refuses each other such key at the first token of the value, as
// in "{x: \"a\": b, y: c}" and "{x: 'a'\n: b}".
const FlowValueKeyMessage = "a value of a flow mapping cannot hold an implicit key"

// FlowExplicitKeyMessage is the message of the [*yaml.SyntaxError] of an
// explicit key in the value of a flow mapping entry, as in "{x: ? \"a\" :
// b, y: c}". YAML does not let such a value hold a key. The parser refuses
// the value at its first token.
const FlowExplicitKeyMessage = "a value of a flow mapping cannot hold an explicit key"

// PairValueKeyMessage is the message of the [*yaml.SyntaxError] of a ":"
// before a "," or a "]" after the plain value of a pair in a flow
// sequence, as in "[a: b:]". YAML reads such a ":" as an indicator that
// makes a key of the value, and the value of a pair cannot hold a key.
// [tokens.Tokenize] reports the value and its ":" as an invalid token with
// this message.
const PairValueKeyMessage = "a value of a pair in a flow sequence cannot hold an implicit key"

// KeyBreakMessage is the message of the [*yaml.SyntaxError] of an implicit
// key of a flow collection on a line above its ":", as in "[1\n: b]". The
// key of a flow mapping entry can stand there, but YAML keeps each other
// implicit key and its ":" on one line.
//
// The parser refuses such a key of a pair in a flow sequence at the first
// token of the key, as in "[a\n: b]". That token is the tag or the anchor
// when the key has one, as in "[&x a\n: b]". The parser refuses such a key
// in the value of a flow mapping entry with [FlowValueKeyMessage] instead,
// as in "{x: a\n: b}".
const KeyBreakMessage = "map key definition includes an implicit line break"

// QuoteIndentMessage is the message of the [*yaml.SyntaxError] of a quoted
// scalar outside a flow collection, as in "key: 'a\nb'". YAML requires
// each line of such a scalar after the first to pass the indent of the
// block node that holds the scalar. [tokens.Tokenize] reports a scalar
// with a line that does not pass that indent as an invalid token with this
// message.
const QuoteIndentMessage = "a line of a quoted scalar must be indented past the block node that holds it"

// InvalidVerbatimTagMessage starts the message of the [*yaml.SyntaxError]
// of an invalid tag that starts with "!<". Some of these tags do not match
// the production "!<" ns-uri-char+ ">" of YAML, as in "a: !<a b". Others
// do not name a local tag or a URI, as in "- !<!> a" and "a: !<$:?> b".
// The quoted tag follows in the message, as in `found invalid verbatim tag
// "!<a"`. [tokens.Tokenize] reports such a tag as an invalid token with
// that message.
const InvalidVerbatimTagMessage = "found invalid verbatim tag"

// InvalidTagMessage starts the message of the [*yaml.SyntaxError] of an
// invalid tag shorthand, as in "a: !café 1", "a: !e!a!b 1", and
// "a: !! 1". Such a shorthand does not match the production
// c-ns-shorthand-tag of YAML. The quoted tag follows in the message, as in
// `found invalid tag "!café"`.
//
// InvalidTagMessage also starts the message of a tag that holds a "{" or a
// "}" outside a flow collection, as in "a: !a{b 1". The word "character"
// and the quoted rune follow in that message, as in `found invalid tag
// character '{'`. [tokens.Tokenize] reports each of these tags as an
// invalid token with its message.
const InvalidTagMessage = "found invalid tag"

// HeaderIndentMessage is the message of the [*yaml.SyntaxError] of a block
// scalar header at or left of the column of the key, "?", or "-" that
// holds the scalar, as in "key:\n|\n x". YAML requires a block scalar to
// pass the indent of the block node that holds it. [tokens.Tokenize]
// reports such a header line as an invalid token with this message.
const HeaderIndentMessage = "a block scalar header must be indented past the block node that holds it"

// CommentSpaceMessage is the message of the [*yaml.SyntaxError] of a "#"
// that a rune other than a space, a tab, or a line break precedes outside
// a plain scalar, as in "[a,#c]". YAML opens a comment only after white
// space. [tokens.Tokenize] reports such a "#" and the rest of its line as
// an invalid token with this message.
const CommentSpaceMessage = "a comment must follow white space"

// NamelessMessage is the message of the [*yaml.SyntaxError] of a "&" or a
// "*" without the name of an anchor or an alias right after it, as in
// "a: & 1" and "[*]". [tokens.Tokenize] reports the "&" or the "*" as an
// invalid token with this message.
const NamelessMessage = "an anchor or an alias needs a name"

// FlowDirectiveMessage is the message of the [*yaml.SyntaxError] of a "%"
// that opens a directive inside a flow collection, as in "[%x]". YAML does
// not allow a directive there. [tokens.Tokenize] reports the "%" as an
// invalid token with this message.
const FlowDirectiveMessage = "a flow collection cannot hold a directive"

// PercentMessage is the message of the [*yaml.SyntaxError] of a "%" that
// opens a plain scalar outside a flow collection, as in "a: %x". YAML does
// not let a plain scalar start with a "%", and a directive starts in the
// first column of its line. [tokens.Tokenize] reports the "%" as an
// invalid token with this message.
const PercentMessage = "a plain scalar cannot start with a \"%\""

var (
	// ErrFlowPair matches the error of a key that follows a single pair in
	// a flow sequence without a "," between them, as in "[a: b\n c: d]".
	// The parser in internal/yamlparse refuses such a key, and its error
	// unwraps to a [*yaml.SyntaxError].
	ErrFlowPair = yamlparse.ErrFlowPair

	// ErrTagSequence matches the error of a run that holds a "-" right
	// after a tag on its line, which has [TagSequenceMessage].
	ErrTagSequence = errors.New("a sequence entry follows a tag on its line")

	// ErrAnchorSequence matches the error of a run that holds a "-" right
	// after an anchor on its line, which has [AnchorSequenceMessage].
	ErrAnchorSequence = errors.New("a sequence entry follows an anchor on its line")

	// ErrFlowSequence matches the error of a run that holds a "-" that
	// starts a sequence entry inside a flow collection, which has
	// [FlowSequenceMessage].
	ErrFlowSequence = errors.New("a sequence entry stands in a flow collection")

	// ErrFlowIndicator matches the error of a run that holds a plain
	// scalar that starts with a "-" right before a flow indicator, which
	// has [FlowIndicatorMessage].
	ErrFlowIndicator = errors.New("a plain scalar starts with a \"-\" before a flow indicator")

	// ErrFlowScalar matches the error of a run that holds a plain scalar
	// inside a flow collection that holds a flow indicator, which has
	// [FlowScalarMessage].
	ErrFlowScalar = errors.New("a plain scalar in a flow collection holds a flow indicator")

	// ErrNameIndicator matches the error of a run that holds the name of
	// an anchor or an alias that holds a flow indicator, which has
	// [NameIndicatorMessage].
	ErrNameIndicator = errors.New("the name of an anchor or an alias holds a flow indicator")

	// ErrFlowBlockScalar matches the error of a run that holds a block
	// scalar inside a flow collection, which has [FlowBlockScalarMessage].
	ErrFlowBlockScalar = errors.New("a flow collection holds a block scalar")

	// The sentinel of each message of an invalid token that has one, by
	// message.
	refusalSentinels = map[string]error{
		TagSequenceMessage:     ErrTagSequence,
		AnchorSequenceMessage:  ErrAnchorSequence,
		FlowSequenceMessage:    ErrFlowSequence,
		FlowIndicatorMessage:   ErrFlowIndicator,
		FlowScalarMessage:      ErrFlowScalar,
		NameIndicatorMessage:   ErrNameIndicator,
		FlowBlockScalarMessage: ErrFlowBlockScalar,
	}
)

// refusalError is the error of a run that the parser refuses with a
// message that has a sentinel in [refusalSentinels]. It matches that
// sentinel. It has the message of its [*yaml.SyntaxError] and unwraps to
// it, so a caller can read the place of the error from the syntax error.
type refusalError struct {
	err      error
	sentinel error
}

// refusal returns err, the error of the parser for a run, as a
// [*refusalError] when it is a [*yaml.SyntaxError] whose message has a
// sentinel. It returns any other error unchanged.
func refusal(err error) error {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok {
		return err
	}

	sentinel, ok := refusalSentinels[syntax.Message]
	if !ok {
		return err
	}

	return &refusalError{err: err, sentinel: sentinel}
}

// Error returns the message of the syntax error of e.
func (e *refusalError) Error() string {
	return e.err.Error()
}

// Unwrap returns the syntax error of e.
func (e *refusalError) Unwrap() error {
	return e.err
}

// Is reports whether target is the sentinel of e.
func (e *refusalError) Is(target error) bool {
	return target == e.sentinel
}

// DetachErrors returns a copy of e around the error that detach makes of
// its syntax error, as the Detach function of niceyaml calls it.
func (e *refusalError) DetachErrors(detach func(error) error) error {
	return &refusalError{err: detach(e.err), sentinel: e.sentinel}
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
// documents of one run.
//
// A run ends after each "..." marker that a token other than a comment
// follows on a later line. A comment on the line of the marker ends the
// run with it. A run also ends before each "---" header that follows a
// token other than a comment. A header after a directive does not end the
// run, because the parser refuses a run that ends in a directive.
func splitDocumentRuns(tks token.Tokens) []token.Tokens {
	var (
		runs  []token.Tokens
		start int
		// Whether a directive follows the last header.
		directive bool
	)

	// The index of the last token that is not a comment, or -1.
	prev := -1

	for i, tk := range tks {
		if tk.Type == token.CommentType {
			continue
		}

		if prev >= 0 {
			last := tks[prev]

			switch {
			case last.Type == token.DocumentEndType && startsBelow(tk, last):
				// The comments on lines below the marker open the next
				// run.
				cut := i
				for cut > prev+1 && startsBelow(tks[cut-1], last) {
					cut--
				}

				runs = append(runs, tks[start:cut])
				start = cut

			case tk.Type == token.DocumentHeaderType && last.Type != token.DocumentEndType:
				if last.Type == token.DocumentHeaderType || !directive {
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

		prev = i
	}

	return append(runs, tks[start:])
}

// startsBelow reports whether tk starts below the line that
// [lineCommentLine] returns for mark. It reports false when mark is nil or
// when either token does not have a position.
func startsBelow(tk, mark *token.Token) bool {
	return mark != nil && tk.Position != nil && mark.Position != nil &&
		tk.Position.Line > lineCommentLine(mark)
}

// lineCommentLine returns the line on which a comment is the line comment
// of tk. For a plain or quoted scalar on several lines, that is its last
// line, as the parser reads it. For every other token, it is the line
// where the token starts. The content of a block scalar does not take a
// line comment, and lineCommentLine returns the line of its position. The
// position of tk must not be nil.
func lineCommentLine(tk *token.Token) int {
	switch tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType:
	case token.StringType:
		// Skip the comment tokens between a block scalar header and its
		// content.
		prev := tk.Prev
		for prev != nil && prev.Type == token.CommentType {
			prev = prev.Prev
		}

		if prev != nil && (prev.Type == token.LiteralType || prev.Type == token.FoldedType) {
			return tk.Position.Line
		}

	default:
		return tk.Position.Line
	}

	return textEndLine(tk)
}
