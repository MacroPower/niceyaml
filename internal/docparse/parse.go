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

	"go.jacobcolvin.com/niceyaml/internal/preamble"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Result is what [Parse] gives of a stream of tokens. It is also what
// [Fail] gives of a stream that the caller refuses before the parse.
type Result struct {
	// File holds the documents of the runs that parsed, with the stand-ins
	// of the runs that did not, in file order. The file of Fail holds one
	// stand-in for the whole stream.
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
// run past a limit of [ParseLimits] fails that way, and so does the stream
// of [Fail]. The parser refuses each run that holds an invalid token
// before it reads the run. [tokens.Tokenize] reports each token that the
// parser misreads as such a token, as the docs of [TagSequenceMessage]
// through [FlowBlockScalarMessage] describe. So the first invalid token of
// a run fails it, also before a token that the parser refuses. The parser
// refuses a run with a second key in a single pair of a flow sequence, as
// in "[a: b\n c: d]".
type Failure struct {
	// Err is the error of the run, or nil after a panic. It is the error
	// that the parser returned, or the error that the caller handed
	// [Fail]. A run past the byte limit has a [*SizeError], and a run past
	// the depth limit has a [*DepthError]. A run that holds a character
	// that YAML does not allow has a [*CharacterError]. The error of the
	// parser for a second key in a single pair of a flow sequence matches
	// [ErrFlowPair] and unwraps to a [*yaml.SyntaxError]. The error of an
	// invalid token whose message has a sentinel, such as
	// [TagSequenceMessage], matches that sentinel, such as
	// [ErrTagSequence], and unwraps to a [*yaml.SyntaxError].
	Err error
	// Panic is the value the parser panicked with, or nil.
	Panic any
	// Stack is the stack of the goroutine at the panic, as [debug.Stack]
	// formats it.
	Stack []byte
	// Run holds the tokens of the run.
	Run token.Tokens
}

// standIn describes a node that stands in the file for tokens that did not
// parse, in place of the nodes of those tokens. [Result.fail] puts one in
// the file for each token group of a run that did not parse. [Fail] puts
// in one for a whole stream.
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
// Result.Tokens keeps the order of tks.
//
// Go-yaml's printer drops the empty lines at the end of a block scalar. A
// scalar with the keep indicator "+" reads each of them as a line break of
// its value. So in the copy of the content of such a scalar, each of those
// lines takes the indentation of the scalar. The printed file then reads
// as tks reads. Before a key or a comment line, the printer can write a
// blank line that stands for the last of those lines. That line then stays
// without spaces. A scalar at column 0 keeps its Origin, because a space
// there makes a line of content.
//
// A scalar with the keep indicator can end at a line of content that holds
// only spaces, without an empty line after it. The printer measures the
// gap after such a line from the first line of the content, so it writes a
// blank line there too. That blank line reads as one more line break of
// the value. So the copy of the key or the comment after such a scalar
// links back to the content through a stub token, as [blankline.Drop] adds
// it. The printer then does not write the blank line.
//
// Go-yaml's printer writes a flow collection value of a deeper indent
// level than its key on a line of its own. For an explicit key of a block
// mapping, that line can put the collection at or left of the node of the
// key. YAML reads a collection there as a key without a ":". So the copy
// of the first token of such a value takes the indent level of the "?".
// The printer then writes the value after the ":", as it writes a scalar.
// The value keeps its level when the printed key ends in a comment, and
// when the pair stands inside the node of another explicit key. It also
// keeps its level when the pair has a comment after its ":" and the value
// starts right of the node on the last printed line of the key. The
// printer keeps that comment only when the value sits on a line of its
// own.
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
	// Printable makes a run fail when it holds a character that YAML does
	// not allow, as [Unprintable] finds it. The zero value turns the check
	// off.
	Printable bool
}

// ParseLimits is [Parse] with limits on each run of documents. A run that
// holds more bytes than limits allows fails with a [*SizeError] in place
// of a parse. The time and memory of the parser grow faster than the text
// of a run, so the parser never reads such a run. A run that holds a
// document past the depth limit fails with a [*DepthError] in place of a
// parse. The memory of the parser grows with the square of the depth, so
// the parser never reads such a run either. With [Limits.Printable], a run
// that holds a character that YAML does not allow fails with a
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

	// Tks does not hold nil tokens, so each copy sits at the index of its
	// own token.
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

		f, failure := parseRun(dropStrandedComments(run), mode, opts)

		if failure == nil {
			r.File.Docs = append(r.File.Docs, f.Docs...)

			continue
		}

		failure.Run = run

		r.fail(*failure)
	}

	// The parser makes one empty document of an empty file but none of a
	// stream of "..." markers alone. That stream gets one too, which the
	// first marker ends. So it decodes to the zero value as an empty file
	// does, although YAML does not hold a document there.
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
// before any parse, such as one past a byte limit. The parser does not
// read tks, so the file does not hold a node for each document of the
// stream. The file holds one stand-in, which carries err. The Result does
// not hold any copy of tks.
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
// for each token group of the run, as [SplitGroups] splits it. The
// documents of the run thus keep their places and tokens. The stand-in of
// a group that [isDocumentGroup] reports carries f. Any other stand-in
// folds into a document, as a node that the parser separates from its
// document does. A run without a document group carries f on its first
// group, so f always names a document.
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

// parseRun parses run, one run of [splitDocumentRuns], in mode with opts,
// with the copy of go-yaml's parser in internal/yamlparse. It returns the
// [Failure] of a run the parser rejects or panics on. The deferred
// function that recovers a panic takes the stack, so the stack still holds
// the frames of the parser.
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
// the run matches [ErrAnchorSequence]. The message matches the message of
// the go-yaml parser for that "-".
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

// SpaceOnlyIndentMessage is the message of the [*yaml.SyntaxError] of a
// block scalar with a leading blank line that holds more spaces than its
// first content line, as in "a: |\n   \n  foo\n". YAML refuses such a
// line. [tokens.Tokenize] reports the blank lines and the first rune of
// the content as an invalid token with this message. It matches the
// message of go-yaml's scanner, which refuses only some of those texts.
const SpaceOnlyIndentMessage = "invalid number of indent is specified after space only"

// FlowValueKeyMessage is the message of the [*yaml.SyntaxError] of an
// implicit key in the value of a flow mapping entry. YAML does not let
// such a value hold a key. [tokens.Tokenize] reports a plain value and its
// ":" as an invalid token with this message, as in "{x: a: b, y: c}". The
// parser copy refuses each other such key at the first token of the value,
// as in "{x: \"a\": b, y: c}" and "{x: 'a'\n: b}".
const FlowValueKeyMessage = "a value of a flow mapping cannot hold an implicit key"

// FlowExplicitKeyMessage is the message of the [*yaml.SyntaxError] of an
// explicit key in the value of a flow mapping entry, as in "{x: ? \"a\" :
// b, y: c}". YAML does not let such a value hold a key. The parser copy
// refuses the value at its first token.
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
// of a pair in a flow sequence at the first token of the key, as in "[a\n:
// b]" and "[1\n: b]". That token is the tag or the anchor when the key has
// one, as in "[&x a\n: b]". The parser copy refuses such a key in the
// value of a flow mapping entry with [FlowValueKeyMessage] instead, as in
// "{x: a\n: b}".
const KeyBreakMessage = "map key definition includes an implicit line break"

// QuoteIndentMessage is the message of the [*yaml.SyntaxError] of a quoted
// scalar outside a flow collection, as in "key: 'a\nb'". The scalar has a
// line that does not pass the indent of the block node that holds it. YAML
// requires each line of such a scalar after the first to pass that indent.
// [tokens.Tokenize] reports such a scalar as an invalid token with this
// message.
const QuoteIndentMessage = "a line of a quoted scalar must be indented past the block node that holds it"

// InvalidVerbatimTagMessage starts the message of the [*yaml.SyntaxError]
// of an invalid tag that starts with "!<". Such a tag does not match the
// production "!<" ns-uri-char+ ">" of YAML, as in "a: !<a b". Or it names
// neither a local tag nor a URI, as in "- !<!> a" or "a: !<$:?> b". The
// message goes on with the quoted tag, as in `found invalid verbatim tag
// "!<a"`. [tokens.Tokenize] reports such a tag as an invalid token with
// that message.
const InvalidVerbatimTagMessage = "found invalid verbatim tag"

// InvalidTagMessage starts the message of the [*yaml.SyntaxError] of an
// invalid tag shorthand, as in "a: !café 1", "a: !e!a!b 1", or "a: !! 1".
// Such a shorthand does not match the production c-ns-shorthand-tag of
// YAML. The message goes on with the quoted tag, as in `found invalid tag
// "!café"`. It also starts the message of a tag that holds a "{" or a "}"
// outside a flow collection. That message goes on with "character" and the
// quoted rune. [tokens.Tokenize] reports each such tag as an invalid token
// with such a message.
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
// that opens a directive inside a flow collection, as in "[%x]". A flow
// collection does not hold a directive. [tokens.Tokenize] reports the "%"
// as an invalid token with this message.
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

	// The sentinel of the message of each invalid token of
	// [tokens.Tokenize] that has one, keyed by that message.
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
// message that has a sentinel, as [refusalSentinels] maps it. It reads as
// its [*yaml.SyntaxError] and unwraps to it, so the message and the place
// of the error stay those of the syntax error. It matches its sentinel.
type refusalError struct {
	err      error
	sentinel error
}

// refusal returns err, the error of the parser for a run, as a
// [*refusalError] when it is a [*yaml.SyntaxError] whose message has a
// sentinel. It returns each other error as it is.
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
// documents of one run. A run ends after each marker that a token on a
// later line follows. It also ends before each header that follows a token
// other than a comment. A header stays in the run of a directive before
// it, because the parser rejects a run that ends in a directive.
func splitDocumentRuns(tks token.Tokens) []token.Tokens {
	var (
		runs  []token.Tokens
		start int
		// Whether a directive follows the last header.
		directive bool
	)

	// The index of the last token that is not a comment.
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

// dropStrandedComments returns run without the whole-line comments that
// make the go-yaml parser reject or misread valid YAML. The decoder reads
// YAML without its comments.
//
// It drops the comments before a ":" outside a flow collection, and it
// keeps every comment inside one. It keeps the comments between a tag and
// a ":", and the comments before a ":" that starts an empty key in a block
// mapping. It also keeps the comments before the ":" of an explicit key
// that neither ends in an anchor nor holds a ":" outside a flow
// collection. It drops them when the value after that ":" is a block
// scalar header that ends in a line comment. Outside a flow collection,
// the comments between the name of an anchor and a ":" below it do not
// drop for the ":" when no ":" or "?" stands before the anchor on its
// line. The parser takes that anchor as a property of the mapping. The ":"
// of an explicit key still drops them. The dropped comments stay among the
// tokens of the input, where [SplitGroups] still hands them to their
// documents.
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

		stranded := s.drops(next)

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

	default:
	}

	if strings.Trim(tk.Origin, " \t\r\n") != "" {
		s.beforeLast, s.last = s.last, tk
	}
}

// drops reports whether the comments that end at run[next] drop when they
// sit on lines of their own.
func (s *scan) drops(next int) bool {
	run := s.run

	// The name of an anchor ends the content when the anchor has no value.
	anchored := s.beforeLast != nil && s.beforeLast.Type == token.AnchorType

	// Outside a flow collection, the parser takes a comment before a ":"
	// as a key. It does not when the ":" follows a tag, ends an explicit
	// key, starts an empty key, or follows an anchor that is a property of
	// its mapping. The anchor at the end of an explicit key is not a
	// property of a mapping. The comments before the ":" of an explicit
	// key also drop when the key ends in an anchor. They drop as well
	// above a block scalar header with a line comment, because they take
	// the place of that comment. The parser reads every comment line
	// inside a flow collection.
	return len(s.flows) == 0 && next < len(run) && run[next].Type == token.MappingValueType &&
		(s.last == nil ||
			s.last.Type != token.TagType &&
				(anchored || !endsExplicitKey(run, next) || endsInLineComment(run, next))) &&
		(endsExplicitKey(run, next) || !mappingAnchor(run, next)) &&
		!emptyKeyColon(run, next)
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

// endsExplicitKey reports whether the ":" at run[colon], outside a flow
// collection, ends the explicit key of a block mapping. That ":" stands at
// the column of the "?" of its key, and no token other than a comment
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

	// The depth of the flow collections that hold run[k], counted from the
	// ":".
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

// endsInLineComment reports whether the value of the ":" at run[colon] is
// the header of a block scalar that ends in a line comment. The parser
// gives the comment lines before the ":" of an explicit key to the value
// as its head comment. On the header line of a block scalar, that head
// comment takes the place of the line comment, as in "? [a]\n# c\n: | #
// v\n  b". A scalar, a flow collection, or an alias keeps both comments.
func endsInLineComment(run token.Tokens, colon int) bool {
	end := nextBody(run, colon)
	if end+1 >= len(run) || run[end+1].Type != token.CommentType {
		return false
	}

	if run[end].Type != token.LiteralType && run[end].Type != token.FoldedType {
		return false
	}

	before, after := run[end].Origin, run[end+1].Origin

	return !strings.ContainsAny(before[len(strings.TrimRight(before, " \t\r\n")):], "\r\n") &&
		!strings.ContainsAny(after[:len(after)-len(strings.TrimLeft(after, " \t\r\n"))], "\r\n")
}

// emptyKeyColon reports whether the ":" at run[next] starts a pair with an
// empty key in a block mapping, past the comments before it. Such a ":" can
// start the node of an explicit key, as opensExplicitKeyNode reports. The
// function reports false when a "?" can take the ":" as the end of its key.
// It also reports false when a node stands before the comments alone on its
// line at the column of the ":", or right after a "-" there. The parser
// takes such a node as the key of the ":". It also reports false below an
// anchor without a value that follows a ":" at another column. The parser
// reads the ":" at run[next] correctly there only without the comments.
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

	if opensExplicitKeyNode(run, next) {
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
	if k > 0 && run[k-1].Type == token.AnchorType {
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

// opensExplicitKeyNode reports whether the ":" at run[next] stands right of
// the column of a "?" with only comments, tags, and anchors between the
// two, as in "?\n# c\n  : a" and "? &x\n# c\n  : a". The ":" then starts
// the node of that explicit key, a mapping whose first key is empty.
func opensExplicitKeyNode(run token.Tokens, next int) bool {
	k := next - 1
	for k >= 0 {
		switch {
		case run[k].Type == token.CommentType || run[k].Type == token.TagType:
			k--

		case k > 0 && run[k-1].Type == token.AnchorType:
			// The name of an anchor follows its "&".
			k -= 2

		default:
			return run[k].Type == token.MappingKeyType && run[k].Position != nil &&
				run[k].Position.Column < run[next].Position.Column
		}
	}

	return false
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

		case start > 1 && (run[start-2].Type == token.AnchorType || run[start-2].Type == token.AliasType):
			start -= 2

		default:
			return start
		}
	}

	return start
}

// mappingAnchor reports whether the last token before the comments that
// end at run[next] is the name of an anchor with no ":" or "?" before it
// on its line. The parser takes such an anchor above a ":" as a property
// of the block mapping that the ":" starts.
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

// startsBelow reports whether tk starts on a line below the line where a
// comment is the line comment of mark. It reports false when mark is nil
// or either token does not have a position.
func startsBelow(tk, mark *token.Token) bool {
	return mark != nil && tk.Position != nil && mark.Position != nil &&
		tk.Position.Line > lineCommentLine(mark)
}

// lineCommentLine returns the line of a comment that is the line comment
// of tk. A plain or quoted scalar on several lines takes the comment on
// its last line, as the parser reads it. Every other token takes the
// comment on the line where it starts. So does the content of a block
// scalar, as the parser copy reads it. The position of tk must not be nil.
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
