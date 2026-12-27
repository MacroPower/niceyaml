package edit

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// goyamlError is a problem of the engine with the value of a Set, such as
// a refusal of the tokenizer or the parser of niceyaml of the YAML that a
// marshaler writes. It matches errEncoder, so the Set fails with
// [ErrEngine].
type goyamlError struct {
	err error
}

// goyamlProblem returns the problem of the engine that format describes,
// as a [*goyamlError].
func goyamlProblem(format string, args ...any) error {
	return &goyamlError{err: fmt.Errorf(format, args...)}
}

// Error returns the message of e.
func (e *goyamlError) Error() string {
	return e.err.Error()
}

// Unwrap returns the error behind e.
func (e *goyamlError) Unwrap() error {
	return e.err
}

// Is reports whether target is errEncoder.
func (e *goyamlError) Is(target error) bool {
	return target == errEncoder
}

// misreadProblem returns the problem of f, a misread of go-yaml in a text.
// The message names the text as what and then as that, as in "the YAML
// that the MarshalYAML method of T writes" and "that YAML". The problem is
// a [*goyamlError] of a [*misreadError], so its detail says what to write.
func misreadProblem(f misreadFound, what, that string) error {
	return &goyamlError{err: &misreadError{
		msg: fmt.Sprintf("go-yaml misreads %s: in %s, %s", what, that, f.msg),
		fix: f.fix,
	}}
}

// refusal returns the words of err, a refusal of a parser or a tokenizer
// of a text, with the place where the refusal binds. The words name the
// text as text, as in "found an invalid key for this map at 2:1 of that
// YAML" for the text "that YAML".
func refusal(err error, text string) string {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return err.Error()
	}

	pos := syntax.Token.Position

	return fmt.Sprintf("%s at %d:%d of %s", syntax.Message, pos.Line, pos.Column, text)
}

// marshaledYAML returns the problem of doc, the YAML that the marshaler of
// v writes, or nil when the encoder reads one value from it. Name names
// the marshaler, as in "MarshalYAML method". Err is the error of the
// marshaler. The encode then fails with that error, so marshaledYAML
// returns nil for a non-nil Err.
//
// The check parses doc as the encoder parses it, with
// [yamlencode.ParseDocument], so it refuses a text exactly when the parse
// of the encoder refuses it. Both take a tag with a named handle that no
// %TAG directive of doc declares, because the document of the edit can
// declare the handle. The check of the edited text refuses a handle that
// the document does not declare. Text of more than one document is the
// problem of the marshaler, because a value is one node, and the problem
// says so. So is a mapping that repeats a key. So is a "-" right after an
// anchor or a tag on its line, and so is a "-" that starts an entry inside
// a flow collection. So is a plain scalar there that starts with a "-"
// right before a flow indicator, and so is one that holds a flow
// indicator. So is a "?" in a flow collection right before a ",", a "]",
// or a "}", as in "{x: [1, ?]}". The finder refuses such a "?", and the
// parse of the encoder takes it. So is a line of a flow collection that
// does not pass the indent of the block node that holds the collection. So
// is a line of a quoted scalar that does not pass the indent of the block
// node that holds the scalar. So is a block scalar header that does not
// pass the indent of the block node that holds the scalar. So are the name
// of an anchor or an alias that holds a flow indicator and a block scalar
// in a flow collection. So is a "&" or a "*" without a name, as in
// "x: & 1". So is a plain implicit key of a flow sequence on a line below
// its tag or anchor, as in "[&x\na: b]". So is a leading blank line of a
// block scalar with more spaces than its first content line, as in
// "|\n   \n  foo\n". So is a "#" that no white space precedes outside a
// plain scalar, as in "[a,#c]". So is a verbatim tag that does not match
// the production "!<" ns-uri-char+ ">" of YAML, as in "!<a b" and "[!<a>x,
// y]", or that names neither a local tag nor a URI, as in "!<!> a". So is
// a tag shorthand that does not match the production c-ns-shorthand-tag of
// YAML, as in "!café a". So is a key on a line that continues a plain
// scalar in a flow collection, as [refusesCutKey] finds it. So is a plain
// implicit key of a flow sequence on a line above its ":", as in "[1\n:
// b]" and "[a\n: b]". So is a key in the value of a flow mapping entry, as
// in "{x: a: b, y: c}", "{x: \"a\": b, y: c}", "{x: a\n: b}", and "{x: ?
// \"a\" : b, y: c}". So is a ":" after the plain value of a pair in a flow
// sequence, as in "[a: b:]". [refusesValueKey] finds both of them. So is a
// second key of a single pair of a flow sequence, as in "[a: b\n c: d]".
// The parser refuses such a key with an error that matches
// [docparse.ErrFlowPair]. So is an entry right of the key of a single pair
// of a flow collection, on a line below the value of the pair. The text
// "[a: 'b'\n   c: d]" holds such an entry, as [refusesFlowEntry] finds it.
// So is an entry of a flow collection without a "," before it, right after
// a quoted scalar, a flow collection, an alias, or a plain scalar that a
// comment ends. The text "[x # c\n y]" holds such an entry, as
// [refusesMissingComma] finds it. So is a line outside every flow
// collection below such a whole node, right of the key or the "-" that
// holds the node. The text "a: 'b'\n c" holds such a line, as
// [refusesBelowWholeValue] finds it. So is a "%" that opens a plain
// scalar, as in "[%x]" and "x: %y". YAML does not allow any of them.
//
// A directive of the text is go-yaml's problem, because the encoder
// refuses it, as [directiveProblem] tells. Each other problem is the
// engine's, and it matches errEncoder. A panic of the parser is such a
// problem. So is a refusal of the parse that the marshaler is not at fault
// for. So is text that does not hold a value, such as a comment alone. So
// is a refusal of the finder of a text that the parse takes, because the
// finder reads the comments that the parse leaves out. A comment ends a
// plain scalar in the parse too, so the parse, and not the finder, refuses
// an entry without a "," after a comment. The message of a refusal of the
// parse or of the finder names the reader of niceyaml that refuses the
// text, as [refuser] names it. After those checks, marshaledYAML returns
// the instances that the finder finds in the text, as valueInstances finds
// them, such as an anchor or an alias.
func marshaledYAML(v reflect.Value, name string, doc []byte, err error) ([]instance, error) {
	if err != nil {
		return nil, nil //nolint:nilerr // The encode fails with the error of the marshaler.
	}

	who := fmt.Sprintf("the %s of %T", name, v.Interface())
	typ := fmt.Sprintf("%T", v.Interface())

	_, err = yamlencode.ParseDocument(doc)
	if err != nil {
		return nil, refusedYAML(who, typ, doc, err)
	}

	// The finder reads the text as it reads the user's text, so its words
	// name the places of the text of the marshaler.
	enc, err := encodedDoc(string(doc))
	if err != nil {
		return nil, goyamlProblem("%s refuses the YAML that %s writes, with its comments: %s",
			refuser(err), who, refusal(err, "that YAML"))
	}

	return enc.valueInstances(typ), nil
}

// refusedYAML returns the problem of doc, the YAML that who, the marshaler
// of a value of the type typ, writes. Err is the refusal of
// [yamlencode.ParseDocument] of doc. The problem is that of the marshaler
// or the engine's, as [marshaledYAML] describes.
func refusedYAML(who, typ string, doc []byte, err error) error {
	if directive, ok := errors.AsType[*yamlencode.DirectiveError](err); ok {
		return directiveProblem(directive.Directive, who, typ)
	}

	switch {
	case errors.Is(err, yamlencode.ErrParserPanic):
		return goyamlProblem("the parser of niceyaml panicked on the YAML that %s writes: %v", who, err)
	case errors.Is(err, yamlencode.ErrNoNode):
		return goyamlProblem("the parser of niceyaml reads no value from the YAML that %s writes: %q", who,
			cut(string(doc)))

	case errors.Is(err, yamlencode.ErrDocuments):
		return fmt.Errorf("%s writes more than one document, but a value is one node of YAML", who)
	}

	problem := refusedProblem(err, who)
	if problem != nil {
		return problem
	}

	// The tokenizer cuts a plain scalar of a flow collection at a line
	// that holds a key where YAML refuses the scalar as that key. The
	// parse also refuses a second key of a single pair of a flow sequence
	// and an entry right of the key of such a pair below its value. It
	// refuses an entry right after a whole node without a "," between
	// them. It refuses a plain implicit key of a flow sequence on a line
	// above its ":", as in "[1\n: b]". It refuses a key in the value of a
	// flow mapping entry, as in "{x: a: b, y: c}" and "{x: ? \"a\" : b, y:
	// c}", and a ":" after the plain value of a pair in a flow sequence,
	// as in "[a: b:]". Outside every flow collection, it refuses a line
	// below a whole node, as in "a: 'b'\n c". A refusal of any of them is
	// the problem of the marshaler.
	if errors.Is(err, docparse.ErrFlowPair) || refusesCutKey(doc, err) || refusesMissingComma(doc, err) ||
		refusesKeyBreak(err) || refusesValueKey(err) || refusesFlowEntry(doc, err) ||
		refusesBelowWholeValue(doc, err) {
		return fmt.Errorf("%s writes YAML that YAML does not allow: %s", who, refusal(err, "that YAML"))
	}

	// YAML does not allow a mapping that repeats a key, so a refusal of
	// such a text is the problem of the marshaler. The finder takes a
	// repeated key. But it can refuse another token of the text that YAML
	// does not allow, and that refusal is the problem of the marshaler
	// too. Such a token can be a "?" in a flow collection right before a
	// ",", a "]", or a "}", which the parse of the encoder takes.
	//
	// The finder reads the text as it reads the user's text, so its words
	// name the places of the text of the marshaler.
	d, ferr := encodedDoc(string(doc))

	problem = refusedProblem(ferr, who)
	if problem != nil {
		return problem
	}

	if ferr == nil {
		if key, repeats := d.repeatedKey(); repeats {
			return fmt.Errorf("%s writes a mapping that repeats the key %s, which YAML does not allow",
				who, cut(key))
		}
	}

	return goyamlProblem("%s refuses the YAML that %s writes: %s", refuser(err), who,
		refusal(err, "that YAML"))
}

// refuser names the reader of niceyaml that refuses a text with err, a
// refusal of a parse of the text by the copies of go-yaml's scanner and
// parser. Go-yaml can take such a text, as it takes "a: |\n  x\n\t" and
// "{, a: 1}", so refuser never names go-yaml. A parse refuses a text at
// its first invalid token, which the tokenizer of niceyaml reports, before
// the parser reads the text. So refuser names the tokenizer of niceyaml
// for the refusal of an invalid token, and the parser of niceyaml for each
// other refusal.
func refuser(err error) string {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if ok && syntax.Token != nil && syntax.Token.Type == token.InvalidType {
		return "the tokenizer of niceyaml"
	}

	return "the parser of niceyaml"
}

// refusedProblem returns the problem of the marshaler that who names, or
// nil. It returns the problem when err is a refusal of a token in the YAML
// of the marshaler that YAML does not allow, by [yamlencode.ParseDocument]
// or by the finder. The tokenizer reports each such token as an invalid
// token, and both parses refuse the text at the first of them.
//
// The error of [yamlencode.ParseDocument] matches a sentinel of docparse
// for each of these tokens:
//
//   - A "-" right after an anchor or a tag on its line.
//   - A "-" that starts an entry inside a flow collection.
//   - A plain scalar in a flow collection that starts with a "-" right
//     before a flow indicator.
//   - A plain scalar in a flow collection that holds a flow indicator.
//   - The name of an anchor or an alias that holds a flow indicator.
//   - A block scalar in a flow collection.
//
// The message of the refusal names each other such token:
//
//   - A line of a flow collection or of a quoted scalar that does not pass
//     the indent of the block node that holds the collection or the
//     scalar.
//   - A block scalar header that does not pass the indent of the block
//     node that holds the scalar.
//   - A plain implicit key of a flow sequence on a line below its tag or
//     anchor, as in "[&x\na: b]".
//   - A leading blank line of a block scalar with more spaces than its
//     first content line, as in "|\n   \n  foo\n".
//   - A "#" that no white space precedes outside a plain scalar, as in
//     "[a,#c]".
//   - A "&" or a "*" without the name of an anchor or an alias, as in "a:
//     & 1" and "[*]".
//   - A "%" that the scanner reads as a directive in a flow collection, as
//     in "[%x]".
//   - A "%" that opens a plain scalar outside a flow collection, as in "x:
//     %y".
//   - A verbatim tag that does not match the production "!<" ns-uri-char+
//     ">" of YAML, as in "!<a b", or that names neither a local tag nor a
//     URI, as in "!<!> a".
//   - A tag shorthand that does not match the production
//     c-ns-shorthand-tag of YAML, as in "!café a" and "!t\x01 a".
//   - A "?" in a flow collection right before a ",", a "]", or a "}", as
//     in "[?]". The finder refuses it, but the parse of the encoder takes
//     it.
//
// YAML does not allow any of them, so the refusal is the problem of the
// marshaler.
func refusedProblem(err error, who string) error {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return nil
	}

	var what string

	switch {
	case errors.Is(err, docparse.ErrAnchorSequence):
		what = `a "-" on the line of an anchor`
	case errors.Is(err, docparse.ErrTagSequence):
		what = `a "-" on the line of a tag`
	case errors.Is(err, docparse.ErrFlowSequence):
		what = `a "-" in a flow collection`
	case errors.Is(err, docparse.ErrFlowIndicator):
		what = `a "-" before a flow indicator`
	case errors.Is(err, docparse.ErrFlowScalar):
		what = "a plain scalar that holds a flow indicator in a flow collection"
	case errors.Is(err, docparse.ErrNameIndicator):
		what = "the name of an anchor or an alias that holds a flow indicator"
	case errors.Is(err, docparse.ErrFlowBlockScalar):
		what = "a block scalar in a flow collection"
	case syntax.Message == docparse.FlowKeyMessage:
		what = `a "?" before a flow indicator`
	case syntax.Message == docparse.FlowIndentMessage:
		what = "a line of a flow collection that does not pass the indent of the block node of the collection"
	case syntax.Message == docparse.QuoteIndentMessage:
		what = "a line of a quoted scalar that does not pass the indent of the block node of the scalar"
	case syntax.Message == docparse.HeaderIndentMessage:
		what = "a block scalar header that does not pass the indent of the block node of the scalar"
	case syntax.Message == docparse.SplitKeyMessage:
		what = "an implicit key of a flow sequence on a line below its tag or anchor"
	case syntax.Message == docparse.SpaceOnlyIndentMessage:
		what = "a leading blank line of a block scalar with more spaces than its first content line"
	case syntax.Message == docparse.CommentSpaceMessage:
		what = `a "#" that no white space precedes`
	case syntax.Message == docparse.NamelessMessage:
		what = `a "&" or a "*" without a name`
	case syntax.Message == docparse.FlowDirectiveMessage:
		what = "a directive in a flow collection"
	case syntax.Message == docparse.PercentMessage:
		what = `a plain scalar that starts with a "%"`

	// The message of a malformed tag goes on with the tag, or with
	// "character" and the rune that the tag must not hold.
	case strings.HasPrefix(syntax.Message, docparse.InvalidVerbatimTagMessage+" "),
		strings.HasPrefix(syntax.Message, docparse.InvalidTagMessage+" "):
		what = "a malformed tag"
	default:
		return nil
	}

	pos := syntax.Token.Position

	return fmt.Errorf("%s writes %s at %d:%d of that YAML, which YAML does not allow",
		who, what, pos.Line, pos.Column)
}

// refusesCutKey reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at a key that the
// tokenizer cut from a plain scalar of a flow collection. The tokenizer
// cuts the scalar where YAML refuses it as the key of a ":", as in "{x:
// y\n    z: w}". The tokens of the cut lines start each line right below a
// plain scalar. The last of them is the key, which a "?" can open. The
// tokenizer refuses a "-" that opens such a line, so the parse fails at
// that "-" and [refusedProblem] names it. The refusal binds at the key
// when it falls at a token from the first cut line up to the ":".
func refusesCutKey(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	at := syntax.Token.Position.Offset
	tks := tokens.Tokenize(string(doc))
	depth := 0

	for i, tk := range tks {
		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}

		if depth <= 0 || !plainToken(tk) {
			continue
		}

		// Walk the cut lines below the scalar to the ":" of the key.
		j := i
		for j+1 < len(tks) && tks[j+1].Position.Line > tks[j].Position.Line {
			k := j + 1
			if tks[k].Type == token.MappingKeyType && k+1 < len(tks) &&
				tks[k+1].Position.Line == tks[k].Position.Line {
				k++
			}

			if !plainToken(tks[k]) {
				break
			}

			j = k
		}

		if j > i && j+1 < len(tks) && tks[j+1].Type == token.MappingValueType &&
			at >= tks[i+1].Position.Offset && at <= tks[j+1].Position.Offset {
			return true
		}
	}

	return false
}

// refusesMissingComma reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at an entry of a
// flow collection that follows a whole node without a "," between them.
// The texts "[x # c\n y]" and "[\"a\"\n b]" hold such an entry. The
// message of the refusal asks for a "," or the end of the collection. The
// refusal falls at a token that starts a node, as [startsNode] reports it.
// The token before it, past every comment, ends a whole node, as
// [endsWholeNode] reports it. YAML can fold the next line into a plain
// scalar, so a plain scalar ends a whole node here only when a comment
// follows it. A "-" or a ":" does not start a node, so the check does not
// match a refusal at one of them.
func refusesMissingComma(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	if syntax.Message != "',' or ']' must be specified" && syntax.Message != "',' or '}' must be specified" {
		return false
	}

	at := syntax.Token.Position
	tks := tokens.Tokenize(string(doc))
	depth := 0

	for i, tk := range tks {
		if tk.Position != nil && tk.Position.Line == at.Line && tk.Position.Column == at.Column {
			return depth > 0 && startsNode(tk) && endsWholeNode(tks[:i])
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}
	}

	return false
}

// refusesKeyBreak reports whether err, the refusal of
// [yamlencode.ParseDocument] of a text, binds at an implicit key of a flow
// collection on a line above its ":". The key lies outside the key of a
// flow mapping entry, as in "[1\n: b]" and "['a'\n: b]". YAML keeps such a
// key and its ":" on one line. The copies of go-yaml give the message of
// the refusal, [docparse.KeyBreakMessage], to such a key alone.
func refusesKeyBreak(err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)

	return ok && syntax.Message == docparse.KeyBreakMessage
}

// refusesValueKey reports whether err, the refusal of
// [yamlencode.ParseDocument] of a text, binds at a key in the value of a
// flow collection. The value is that of a flow mapping entry, as in "{x:
// a: b, y: c}", "{x: \"a\": b, y: c}", and "{x: ? \"a\" : b, y: c}", or
// the plain value of a pair of a flow sequence before a ":", as in "[a:
// b:]". YAML does not let either value hold a key. The copies of go-yaml
// give the messages of the refusal, [docparse.FlowValueKeyMessage],
// [docparse.FlowExplicitKeyMessage], and [docparse.PairValueKeyMessage],
// to such a key alone.
func refusesValueKey(err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)

	return ok && (syntax.Message == docparse.FlowValueKeyMessage ||
		syntax.Message == docparse.FlowExplicitKeyMessage ||
		syntax.Message == docparse.PairValueKeyMessage)
}

// flowEntryMessage is the message of the refusal of a token right of the
// key of a single pair after the value of the pair.
const flowEntryMessage = "value is not allowed in this context. map key-value is pre-defined"

// refusesFlowEntry reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at an entry of a
// flow collection on a line below the value of a single pair. The entry
// stands right of the key of the pair, as in "[a: 'b'\n   c: d]". YAML
// holds one value in such a pair, so the entries lack a ",". The parser
// refuses the entry because a token right of the key follows a whole
// value. The check requires a flow collection around the refused token,
// because the parser refuses some block text that YAML allows with the
// same message.
func refusesFlowEntry(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	if syntax.Message != flowEntryMessage {
		return false
	}

	at := syntax.Token.Position
	depth := 0

	for _, tk := range tokens.Tokenize(string(doc)) {
		if tk.Position == nil || tk.Position.Line > at.Line ||
			tk.Position.Line == at.Line && tk.Position.Column >= at.Column {
			break
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}
	}

	return depth > 0
}

// documentBodyMessage is the message of the refusal of a token after the
// root node of a document.
const documentBodyMessage = "value is not allowed in this context"

// refusesBelowWholeValue reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at a token on a line
// below a whole node. The token sits outside every flow collection, as in
// "a: 'b'\n c" and "a: [b]\n c". YAML does not continue a whole node onto
// the next line, so the token has no place in the text. The token before
// the refused token, past every comment, ends the whole node: a quoted
// scalar, a "]" or a "}", or the name of an alias. YAML can fold the next
// line into a plain scalar. So a plain scalar ends a whole node only when
// a comment follows it on its line. The content of a block scalar and the
// name of an anchor are not such plain scalars. A block scalar header and
// a tag do not end a node either, because their node goes on below them.
// The parser refuses some block text that YAML allows with the same
// messages, such as text below a block scalar that the scanner ends too
// early. So the check requires a whole node before the refused token.
func refusesBelowWholeValue(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	if syntax.Message != flowEntryMessage && syntax.Message != documentBodyMessage {
		return false
	}

	at := syntax.Token.Position
	tks := tokens.Tokenize(string(doc))
	depth := 0

	for i, tk := range tks {
		if tk.Position != nil && tk.Position.Line == at.Line && tk.Position.Column == at.Column {
			return depth == 0 && endsWholeLine(tks[:i], at.Line)
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}
	}

	return false
}

// endsWholeLine reports whether the last token of tks, past every comment,
// sits on a line above line and ends a whole node. Such a token is a
// quoted scalar, a "]" or a "}", the name of an alias, or a plain scalar
// that a comment follows on its line. The name of an anchor and the
// content of a block scalar are not such plain scalars.
func endsWholeLine(tks token.Tokens, line int) bool {
	last := lastNode(tks, len(tks))
	if last < 0 || tks[last].Position == nil || tks[last].Position.Line >= line {
		return false
	}

	tk := tks[last]

	switch tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType, token.SequenceEndType, token.MappingEndType:
		return true
	default:
	}

	if !plainToken(tk) {
		return false
	}

	if before := lastNode(tks, last); before >= 0 {
		switch tks[before].Type {
		case token.AliasType:
			return true
		case token.AnchorType, token.LiteralType, token.FoldedType:
			return false
		default:
		}
	}

	next := last + 1

	return next < len(tks) && tks[next].Position != nil && tks[next].Position.Line == tk.Position.Line
}

// lastNode returns the index of the last token of tks before end that is
// not a comment, or -1 when every such token is a comment.
func lastNode(tks token.Tokens, end int) int {
	i := end - 1
	for i >= 0 && tks[i].Type == token.CommentType {
		i--
	}

	return i
}

// startsNode reports whether tk, a token of a flow collection, starts a
// node. Such a token is a scalar, a "[" or a "{", the "?" of an explicit
// key, an alias, an anchor, or a tag.
func startsNode(tk *token.Token) bool {
	switch tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType, token.SequenceStartType, token.MappingStartType,
		token.MappingKeyType, token.AliasType, token.AnchorType, token.TagType:
		return true
	default:
		return plainToken(tk)
	}
}

// endsWholeNode reports whether the last token of tks, past every comment,
// ends a whole node. Such a token is a quoted scalar, a "]" or a "}", or
// the name of an alias. YAML can fold the next line into a plain scalar,
// so a plain scalar ends a whole node only when a comment follows it. The
// tokenizer splits an alias into its "*" and the plain scalar of its name.
func endsWholeNode(tks token.Tokens) bool {
	comment := false

	i := len(tks) - 1
	for i >= 0 && tks[i].Type == token.CommentType {
		comment = true
		i--
	}

	if i < 0 {
		return false
	}

	switch tk := tks[i]; tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType, token.SequenceEndType, token.MappingEndType:
		return true
	default:
		alias := i > 0 && tks[i-1].Type == token.AliasType

		return plainToken(tk) && (comment || alias)
	}
}

// plainToken reports whether tk is the token of a plain scalar.
func plainToken(tk *token.Token) bool {
	return tk.Position != nil && (tk.Type == token.StringType || typedScalar(tk.Type))
}

// directiveProblem returns the problem of dir, a directive of the YAML
// that who, the marshaler of a value of the type typ, writes. Go-yaml's
// parser reads a directive as a document of its own, and the encoder
// refuses YAML with a directive, before or after its value. The problem is
// a [*goyamlError] of a [*misreadError], so its detail tells the author of
// the program to return the YAML without directives.
func directiveProblem(dir *ast.DirectiveNode, who, typ string) error {
	name, _ := astnode.Name(dir.Name)
	at := ""

	if tk := dir.Start; tk != nil && tk.Position != nil {
		at = fmt.Sprintf(" at %d:%d of that YAML", tk.Position.Line, tk.Position.Column)
	}

	return &goyamlError{err: &misreadError{
		msg: fmt.Sprintf("the YAML that %s writes holds the directive %%%s%s, and the "+
			"encoder refuses YAML with a directive", who, name, at),
		fix: fmt.Sprintf("return the YAML of %s without directives", typ),
	}}
}

// repeatedKey returns the text of the first key of the current text that
// repeats a key before it in its mapping, as go-yaml's decoder reads each
// key alone into any. It reports false when no mapping repeats a key, as
// for the keys 1.0 and "1.0", which the decoder reads as a float and a
// string.
func (d *Doc) repeatedKey() (string, bool) {
	var key string

	plain := d.keyReader().Plain()

	d.inspect(func(n ast.Node) bool {
		m, ok := n.(*ast.MappingNode)
		if !ok || key != "" {
			return key == ""
		}

		var seen []any

		for _, e := range m.Values {
			node := ast.Node(e.Key)
			if explicit, ok := node.(*ast.MappingKeyNode); ok {
				node = explicit.Value
			}

			if astnode.IsNil(node) {
				continue
			}

			k, err := plain.Value(node)
			if err != nil {
				continue
			}

			if slices.ContainsFunc(seen, func(s any) bool { return reflect.DeepEqual(s, k) }) {
				key, _ = astnode.ScalarText(e.Key)

				return false
			}

			seen = append(seen, k)
		}

		return true
	})

	return key, key != ""
}
