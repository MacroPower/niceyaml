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
// so does the stream of [Fail]. A run with an invalid token does too, as
// the Invalid Tokens section of the package documentation describes.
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
// position of its own token. [Result.Tokens] keeps the order of tks.
//
// Parse then changes the Origin, the Prev link, or the indent level of
// some copies. Without the change, go-yaml's printer writes some block
// scalars and some values of explicit keys as text that reads as another
// value. The functions keepEmptyLines and levelExplicitKeyValues describe
// the changes. The printer still drops the empty lines at the end of a
// block scalar with the keep indicator "+" whose content is not indented.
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
// right after a tag on its line, as in "a: !t - 1". The error matches
// [ErrTagSequence].
const TagSequenceMessage = "sequence entries are not allowed after tag on the same line"

// AnchorSequenceMessage is the message of the [*yaml.SyntaxError] of a
// "-" right after an anchor on its line, as in "a: &x - 1". The error
// matches [ErrAnchorSequence].
const AnchorSequenceMessage = "sequence entries are not allowed after anchor on the same line"

// FlowSequenceMessage is the message of the [*yaml.SyntaxError] of a
// "-" that starts a sequence entry inside a flow collection, as in
// "[- 1]". The error matches [ErrFlowSequence].
const FlowSequenceMessage = "sequence entries are not allowed in a flow collection"

// FlowIndicatorMessage is the message of the [*yaml.SyntaxError] of a
// plain scalar that starts with a "-" right before a flow indicator, as
// in "[-]". The error matches [ErrFlowIndicator].
const FlowIndicatorMessage = "a plain scalar cannot start with a \"-\" before a flow indicator"

// FlowScalarMessage is the message of the [*yaml.SyntaxError] of a
// plain scalar inside a flow collection that holds a flow indicator, as
// in "[a}]". The error matches [ErrFlowScalar].
const FlowScalarMessage = "a plain scalar in a flow collection cannot hold a flow indicator"

// NameIndicatorMessage is the message of the [*yaml.SyntaxError] of the
// name of an anchor or an alias that holds a flow indicator, as in
// "[&x} 1]". The error matches [ErrNameIndicator].
const NameIndicatorMessage = "the name of an anchor or an alias cannot hold a flow indicator"

// FlowBlockScalarMessage is the message of the [*yaml.SyntaxError] of a
// block scalar inside a flow collection, as in "[x, |\n  a\n]". The
// error matches [ErrFlowBlockScalar].
const FlowBlockScalarMessage = "a flow collection cannot hold a block scalar"

// FlowIndentMessage is the message of the [*yaml.SyntaxError] of a line
// of a flow collection that does not pass the indent of the block node
// that holds the collection, as in "key: [a\n]".
const FlowIndentMessage = "a line of a flow collection must be indented past the block node that holds it"

// FlowKeyMessage is the message of the [*yaml.SyntaxError] of a "?"
// right before a ",", a "]", or a "}" inside a flow collection, as in
// "[?]".
const FlowKeyMessage = `a "?" in a flow collection cannot stand right before ",", "]", or "}"`

// SplitKeyMessage is the message of the [*yaml.SyntaxError] of a plain
// implicit key of a flow sequence on a line below its tag or anchor, as
// in "[&x\na: b]".
const SplitKeyMessage = "an implicit key of a flow sequence cannot stand below its tag or anchor"

// SpaceOnlyIndentMessage is the message of the [*yaml.SyntaxError] of a
// block scalar with a leading blank line that holds more spaces than
// its first content line, as in "a: |\n   \n  foo\n".
const SpaceOnlyIndentMessage = "invalid number of indent is specified after space only"

// FlowValueKeyMessage is the message of the [*yaml.SyntaxError] of an
// implicit key in the value of a flow mapping entry, as in
// "{x: a: b, y: c}".
const FlowValueKeyMessage = "a value of a flow mapping cannot hold an implicit key"

// FlowExplicitKeyMessage is the message of the [*yaml.SyntaxError] of
// an explicit key in the value of a flow mapping entry, as in
// "{x: ? \"a\" : b, y: c}".
const FlowExplicitKeyMessage = "a value of a flow mapping cannot hold an explicit key"

// PairValueKeyMessage is the message of the [*yaml.SyntaxError] of a
// ":" before a "," or a "]" after the plain value of a pair in a flow
// sequence, as in "[a: b:]".
const PairValueKeyMessage = "a value of a pair in a flow sequence cannot hold an implicit key"

// KeyBreakMessage is the message of the [*yaml.SyntaxError] of the
// implicit key of a pair in a flow sequence on a line above its ":", as
// in "[a\n: b]".
const KeyBreakMessage = "map key definition includes an implicit line break"

// QuoteIndentMessage is the message of the [*yaml.SyntaxError] of a
// quoted scalar outside a flow collection, as in "key: 'a\nb'". A line
// of that scalar does not pass the indent of the block node that holds
// the scalar.
const QuoteIndentMessage = "a line of a quoted scalar must be indented past the block node that holds it"

// InvalidVerbatimTagMessage starts the message of the
// [*yaml.SyntaxError] of an invalid tag that starts with "!<", as in
// "a: !<a b". The quoted tag follows, as in
// `found invalid verbatim tag "!<a"`.
const InvalidVerbatimTagMessage = "found invalid verbatim tag"

// InvalidTagMessage starts the message of the [*yaml.SyntaxError] of an
// invalid tag that does not start with "!<", as in "a: !café 1". The
// quoted tag follows, as in `found invalid tag "!café"`. For a "{" or a
// "}" in a tag outside a flow collection, the word "character" and the
// quoted rune follow instead, as in `found invalid tag character '{'`.
const InvalidTagMessage = "found invalid tag"

// HeaderIndentMessage is the message of the [*yaml.SyntaxError] of a
// block scalar header that does not pass the indent of the block node
// that holds the scalar, as in "key:\n|\n x".
const HeaderIndentMessage = "a block scalar header must be indented past the block node that holds it"

// CommentSpaceMessage is the message of the [*yaml.SyntaxError] of a
// "#" outside a plain scalar right after a rune other than a space, a
// tab, or a line break, as in "[a,#c]".
const CommentSpaceMessage = "a comment must follow white space"

// NamelessMessage is the message of the [*yaml.SyntaxError] of a "&" or
// a "*" without the name of an anchor or an alias right after it, as in
// "a: & 1".
const NamelessMessage = "an anchor or an alias needs a name"

// FlowDirectiveMessage is the message of the [*yaml.SyntaxError] of a
// "%" that opens a directive inside a flow collection, as in "[%x]".
const FlowDirectiveMessage = "a flow collection cannot hold a directive"

// PercentMessage is the message of the [*yaml.SyntaxError] of a "%"
// that opens a plain scalar outside a flow collection, as in "a: %x".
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
