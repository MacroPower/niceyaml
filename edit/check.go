package edit

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/datapath"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// begin starts the calls of an Apply that messages name label, or the
// edit of a type field. [Doc.endCalls] ends them.
func (d *Doc) begin(label string) {
	d.label = label

	d.plain = mapkey.NewPlain()
	if t := d.index; t != nil && t.keys != nil {
		t.keys.Share(d.plain)
	}

	d.beginZones()
}

// endCalls ends the calls that [Doc.begin] started. It drops the state that
// the calls kept for the calls after them, such as the offsets of the runes
// of the lines of the text. It drops the indexes of the parses too, but the
// reader of the keys of the current parse. The calls of
// a later Apply read none of that state, and the state holds the parses of
// the texts that the calls left.
func (d *Doc) endCalls() {
	d.callErr = nil
	d.plain = nil
	d.lastEdit = nil
	d.model, d.zones, d.zoneKeys, d.groups = nil, nil, nil, nil
	d.firsts, d.runes = originFirsts{}, runeOffsets{}
	d.callStart = state{}

	t := d.index
	d.index, d.other = nil, nil

	if t != nil && t.node == d.node && t.keys != nil {
		d.index = &parseIndex{node: t.node, root: t.root, keys: t.keys}
	}
}

// endCall ends one call of a [Func] on the node n, and takes err, the
// error that the Func returned. It returns the problem that fails the
// Apply. A call can record a problem that fails the Apply whatever the
// Func returns. Such a problem matches [ErrEngine], or the check after a
// write found it. It can also be the problem of a Set that waited, or the
// error of the context of the Apply, as [Doc.replay] records them. That
// problem came before err, so endCall returns
// it. Otherwise endCall binds err at n and returns it, or returns nil for
// a nil err.
func (d *Doc) endCall(n *Node, err error) error {
	// A Set that waits can fail the Apply before the error of the Func.
	if err != nil {
		d.settle()
	}

	callErr := d.callErr
	d.callErr = nil

	switch {
	case callErr != nil:
		return callErr
	case err != nil:
		return n.bind(err)
	default:
		return nil
	}
}

// check checks the text after the calls of an Apply return. The text must
// keep the limits of the Source of the user's text, as [Doc.limitProblem]
// describes. The text must decode, as [Doc.decodeProblem] describes, and
// go-yaml's parser must take it, as [Doc.parseProblem] describes. It must
// hold the values of the model of the calls, as [Doc.checkModel]
// describes. Go-yaml's decoder alone must read those values too, as
// [Doc.ownDecodeProblem] describes.
// The text of start is the text that the Apply found. The parses of
// [Doc.parseFinal] run beside the checks that do not read them, the check
// of the model among them. The problem that check returns is the first in
// the order of this description.
func (d *Doc) check(ctx context.Context, start state) error {
	d.checking = true
	defer func() { d.checking = false }()

	parsed := d.parseFinal(start.cur)

	err := d.limitProblem(start.cur)

	var (
		read     any
		modelErr error
	)

	if err == nil {
		read, err = d.decodeProblem(ctx)
	}

	if err == nil {
		modelErr = d.checkModel()
	}

	final := parsed()
	if err != nil {
		return err
	}

	err = d.parseProblem(final)
	if err != nil {
		return err
	}

	if modelErr != nil {
		return modelErr
	}

	return d.ownDecodeProblem(ctx, read, start)
}

// finalParse holds the problems of go-yaml's parses of the current text
// that [Doc.parseFinal] makes.
type finalParse struct {
	// The problem of the parse without the comments of the text, as
	// yaml.Unmarshal parses it.
	plain error
	// The problem of the parse with the comments of the text, as
	// [yamlparse.ParseComments] parses it. Only a text below an emptied root
	// takes that parse.
	comments error
	// The tokens that the parses read, as [parserTokens] gives them, each
	// at the index of the token of the current parse that it stands for.
	tokens token.Tokens
	// The root of the current text, when a removal emptied it.
	root emptiedRoot
}

// emptiedRoot holds the "{}" or "[]" that a removal wrote for the root that
// it emptied, as [Doc.emptiedRoot] finds it.
type emptiedRoot struct {
	// The call that wrote the "{}" or "[]", such as a Remove. It is empty
	// for any other root.
	by string
	// The bytes of the "{}" or "[]" in the current text.
	s span
}

// parseFinal starts go-yaml's parses of the current text when it differs
// from start, the text before the calls. Each parse reads the text with its
// tail, as the parser reads the document in its file. One parse leaves out
// the comments of the text, as yaml.Unmarshal does. A second parse keeps
// them, as [yamlparse.ParseComments] does, for the problem that
// [Doc.emptiedRootProblem] gives. That parse runs only when the first takes
// the text, the text holds a comment, and a removal emptied the root, as
// [Doc.emptiedRoot] tells. Both read the tokens that [parserTokens] gives,
// one parse after the other. Those are the tokens of one pass of go-yaml's
// lexer, as yaml.Unmarshal reads them. They are the tokenizer's tokens in a
// text where the lexer moves or drops tokens other than a tag that ends the
// text. They are the tokenizer's tokens as well in a text where the lexer
// reads a tab after a tag into the tag. The same holds where the lexer
// reads a tab after the name of an anchor or an alias into the name. It
// holds as well where the lexer reads a tab between the words of a
// directive into one word, as in "%TAG\t!!\ttag:x:". It holds as well
// where the lexer opens a quoted scalar at a quote inside a directive, as
// in "%FOO a 'x", or refuses a "@" or a "`" there. It
// holds as well where the lexer cuts a plain scalar of a flow collection at
// a line, or reads a key on such a line into the scalar. It holds as well
// where the lexer reads the rest of a plain scalar as a folded block after
// a line that opens with "-", as in "a: b\n  -c #x\n". It holds as well
// where the lexer drops a tab inside a plain scalar from its value. It
// holds as well where the lexer keeps the line break above the last line of
// a folded block, as in "a: >\n  x\n  y". That line holds one rune and ends
// the text. It holds as well where the lexer drops the spaces that end the
// last line of a block scalar under the strip indicator, and the spaces or
// tabs at the end of the text, as in "a: |-\n  x \n" and "a: |\n  x\t". It
// holds as well where the lexer reads a "..." as a document end marker
// when a rune other than a blank follows it, as in "...x". It holds as
// well where the lexer reads a block scalar with keep chomping
// that holds no line as "\n", as in "x: |+\n". It holds as well where the
// lexer refuses a line after a block scalar with keep chomping that holds
// empty lines alone or no line, as in "x: |+\n\nb: 1\n" and
// "x: |+\nb: 1\n". It holds as well where the lexer refuses a key after a
// tab in a flow collection, as in "{\tb: 2}". It holds as well where the
// lexer refuses a tab in the blanks that open a blank or comment line
// inside a block collection, as in "a: 1\n\t\nb: 2". It holds as well where
// the lexer reads the "<<" key of "<<\t: *a" as a string key. It holds as
// well where the lexer reads the "<<" key of "<<:\t*a" as a string key. It
// holds as well where the lexer reads the explicit "<<" key of
// "? <<\n: *a" as a string key. It holds as well where the lexer refuses the
// ":" after a tab after a quoted scalar, as in "'a'\t: 1". It holds as well
// where the lexer refuses the ":" after a tab after a flow collection, as in
// "{[a]\t: 1}". It holds as
// well where the lexer ends a plain value or a block scalar below an implicit
// key with a tag or an anchor at the column of the key's scalar, as in
// "&k a: b\n  c" and "&k a: |\n  x".
// It holds as well where the lexer refuses the text of a root block scalar
// that starts in column 1, as in "|\nfoo\n". It holds as well where the
// lexer counts the indentation indicator of a root block from column 0, as
// in "!!str |2\n   x\n". It holds as well where the lexer ends the value of
// an alias key, or of an empty key with a tag or an anchor, at the column
// of the last key or indicator before the key, or at no column, as in
// "*x : b\nc: d" and "a:\n  !!str : |2\n     x\n". It holds as well where
// the lexer ends the value of a flow collection key of a block mapping at
// the column of a key inside the collection, or at no column, as in
// "{a: b}: |2\n   x\n", "[a]: |2\n   x\n", and "[a]: b\nc: d".
// It holds as well where the lexer ends the value of an empty key right
// after a "-" or a "?" on its line at the column of that indicator, as in
// "- : |2\n    x\n", "- : b\n  c: d", and "? : b\n  c: d".
// It holds as well where the lexer keeps the indent state of a document
// after a "..." marker, as in "a: 1\n...\n!!str |\nfoo\n". The lexer then
// ends a root scalar of the next document at a line at or left of the last
// indicator of the document before. It holds as well where the lexer
// refuses an empty line, or a line of spaces, that ends both a block scalar
// with an indentation indicator and the text, as in "a: |2\n  x\n\n". It
// holds as well where the lexer reads the blank lines after a block scalar
// without text under clip or strip chomping as text of the next token, as
// in "? |\n\n: 1\n" and "a: |\n\n# c\nb: 1\n". It holds as well where the
// lexer reads a CRLF inside a quoted scalar as two line breaks, as in
// "a: \"b\r\n  c\"".
// The parser changes only the links between the tokens, which it does not
// read, so the second parse reads the tokens as the first read them. The
// parses run beside the checks of [Doc.check]. The function that
// parseFinal returns waits for them. A panic of the lexer or the parser
// comes back as the problem of the parse, as [parseTokens] gives it.
// The parses take a key that the text repeats. The parse of the edits
// already reads the keys as the Source does.
func (d *Doc) parseFinal(start string) func() finalParse {
	if d.cur == start {
		return func() finalParse { return finalParse{} }
	}

	done := make(chan finalParse, 1)
	text, tks := d.cur+d.tail, d.tokens()
	root := d.emptiedRoot()

	go func() {
		r := finalParse{root: root}

		defer func() {
			if p := recover(); p != nil {
				r.plain = &parserPanicError{value: p}
			}

			done <- r
		}()

		r.tokens = parserTokens(text, tks)
		r.plain = parseTokens(r.tokens, 0)

		// The mode of the parser decides only whether it reads the comment
		// tokens, so it reads tokens without a comment the same in both.
		if r.plain == nil && root.by != "" &&
			slices.ContainsFunc(r.tokens, func(tk *token.Token) bool { return tk.Type == token.CommentType }) {
			r.comments = parseTokens(r.tokens, yamlparse.ParseComments)
		}
	}()

	return func() finalParse { return <-done }
}

// parserTokens returns the tokens of text, a text that the tokenizer reads
// as tks, that go-yaml's parser reads in the check of the text. Those are
// the tokens of a pass of go-yaml's lexer over text, as yaml.Unmarshal
// reads it, when [linesUp] tells that each of them stands at the index of
// the token of tks that holds its text. The parser then refuses text where
// yaml.Unmarshal refuses it, as for a token that the lexer misplaces. The
// exception is an explicit key of a flow sequence that lacks its value,
// which [parseTokens] reads with a null. The lexer's tokens line up with
// tks below a tag without a value and before a tag that ends the text,
// where the lexer reads the constructs otherwise than the tokenizer but
// places each token as the tokenizer does. Otherwise the lexer moves or
// drops other tokens, as after a double-quoted scalar after which it skips
// a line break. It also drops tokens where it reads a tab after a tag into
// the tag, or a tab after the name of an anchor or an alias into the name.
// It drops them as well where it reads a tab between the words of a
// directive into one word, as in "%TAG\t!!\ttag:x:". It opens a quoted
// scalar at a quote inside a directive, as in "%FOO a 'x", and it refuses
// a "@" or a "`" there as a reserved character. It cuts a plain
// scalar that continues on a later line of a flow collection into more
// tokens, as in "{a: b\n - c}". It reads a key on such a line into the
// scalar, as in "{a: b\n    c: d}". It reads the rest of a plain scalar as
// a folded block after a line that opens with "-". So it keeps the spaces
// that end the line "  -c  " of "a: b\n  -c  \n  d", and it reads the
// comment of "a: b\n  -c #x\n" into the scalar. It drops a tab inside a
// plain scalar from the value, as in "a: b\tc". It reads a "?" before a line break as a
// plain scalar, as in "[?\n]" and "?\n". It keeps the line break above the
// last line of a folded block, as in "a: >\n  x\n  y". That line holds one
// rune and ends the text. It drops the spaces that end the
// last line of a block scalar under the strip indicator, and the spaces or
// tabs at the end of the text, as in "a: |-\n  x \n" and "a: |\n  x\t". It
// reads a "..." as a document end marker when a rune other than a blank
// follows it, as in "...x". It reads a "]" right after a tag in a flow
// collection into the tag, and it refuses a "}" there, as in "[!t]" and
// "{a: !t}". It ends a verbatim tag at a "," in a flow collection, as in
// "[!<tag:yaml.org,2002:str> x]", and go-yaml's parser refuses the scalar
// after that ",". It reads a block scalar with keep chomping that holds no
// line as "\n", as in "x: |+\n". It
// refuses a line after a block scalar with keep chomping that holds empty
// lines alone or no line, as in "x: |+\n\nb: 1\n" and "x: |+\nb: 1\n". It
// refuses a key after a tab in a flow collection, as in "{\tb: 2}". It
// refuses a tab in the blanks that open a blank or comment line inside a
// block collection, as in "a: 1\n\t\nb: 2". It reads the "<<" key of
// "<<\t: *a" as a string key. It reads the "<<" key of "<<:\t*a" as a
// string key. It reads the explicit "<<" key of "? <<\n: *a" as a string
// key. It refuses the ":" after a tab after a quoted scalar, as in
// "'a'\t: 1". It refuses the ":" after a tab after a flow collection, as in
// "{[a]\t: 1}". It ends a plain value or a block scalar below an implicit key
// with a tag or an anchor at the column of the key's scalar. So it cuts the
// value of "&k a: b\n  c" in two, and it empties the block scalar of
// "&k a: |\n  x". It refuses the text of a root block scalar that starts in
// column 1, as in "|\nfoo\n". It counts the indentation indicator of a
// root block from column 0, as in "!!str |2\n   x\n". It ends the value
// of an alias key, or of an empty key with a tag or an anchor, at the
// column of the last key or indicator before the key, or at no column. So
// it reads the block of "a:\n  !!str : |2\n     x\n" as "   x\n", and it
// folds "c" into the value of "*x : b\nc: d". It ends the value of a flow
// collection key of a block mapping at the column of a key inside the
// collection, or at no column. So it reads the block of
// "{a: b}: |2\n   x\n" as "x\n" and that of "[a]: |2\n   x\n" as "  x\n",
// and it folds "c" into the value of "[a]: b\nc: d". It ends the value of
// an empty key right after a "-" or a "?" on its line at the column of
// that indicator. So it reads the block of "- : |2\n    x\n" as "  x\n",
// and it folds "c" into the value of "- : b\n  c: d" and of
// "? : b\n  c: d". It keeps the indent state of a document after a "..."
// marker. So it reads an empty string before "foo" in
// "a: 1\n...\n!!str |\nfoo\n", and it cuts the scalar of
// "a:\n  b: 1\n...\nfoo\n bar\n" into "foo" and "bar". It refuses an
// empty line, or a line of spaces, that ends both a block scalar with an
// indentation indicator and the text, as in "a: |2\n  x\n\n". It reads the
// blank lines after a block scalar without text under clip or strip
// chomping as text of the next token. So it reads a second key "\n" in
// "? |\n\n: 1\n", and it puts a string "\n" in front of the comment line
// of "a: |\n\n# c\nb: 1\n". It reads a CRLF inside a quoted scalar as two
// line breaks, so it reads "b\nc" in "a: \"b\r\n  c\"". ParserTokens then
// returns the copies of tks that
// [tokens.ForParser] makes. Either way, each token stands at the index of
// the token of tks that holds its text. A panic of the lexer reaches the
// caller.
func parserTokens(text string, tks token.Tokens) token.Tokens {
	if lexedTks := lexerTokens(text); linesUp(lexedTks, tks) {
		return lexedTks
	}

	return tokens.ForParser(tks)
}

// lexerTokens returns the tokens of a pass of go-yaml's lexer over text, as
// the tokenizer reads it, with each invalid byte read as [utf8.RuneError]
// and without a byte order mark at the start.
func lexerTokens(text string) token.Tokens {
	text, _ = bom.Drop(lexed(text))

	return lexer.Tokenize(text)
}

// sameTokens reports whether go-yaml's lexer reads a text as the tokenizer
// does. LexedTks holds the tokens of a pass of the lexer over the text, and
// tks holds the tokens of the tokenizer. The two read the text alike when
// their tokens hold the same types and values in the same order. The
// tokenizer reads some constructs as YAML does, where the lexer reads them
// otherwise, as [tokens.Tokenize] lists them. A double-quoted scalar after
// which the lexer skips a line break counts as such a construct even when
// the types and the values match, as [skipsLineBreak] tells. The lexer then
// moves each token after the scalar, so go-yaml's parser can refuse a text
// that YAML reads.
func sameTokens(lexedTks, tks token.Tokens) bool {
	if skipsLineBreak(tks) {
		return false
	}

	return slices.EqualFunc(lexedTks, tks, func(a, b *token.Token) bool {
		return a.Type == b.Type && a.Value == b.Value
	})
}

// linesUp reports whether each token of lexedTks, the tokens of a pass of
// go-yaml's lexer over a text, stands at the index of the token of tks,
// the tokens of the tokenizer over the text, that holds its text. The
// tokens at each index must hold the same value and the same type. The
// lexer types a key below a tag without a value as a string, so a string
// of the lexer also lines up with a scalar of another type, such as an
// integer. The lexer drops a tag that ends the text, so tks can hold one
// more token than lexedTks, a final tag. A double-quoted scalar after
// which the lexer skips a line break does not line up, as
// [skipsLineBreak] tells, because the lexer moves each later token.
func linesUp(lexedTks, tks token.Tokens) bool {
	if skipsLineBreak(tks) {
		return false
	}

	if n := len(lexedTks); len(tks) == n+1 && tks[n].Type == token.TagType {
		tks = tks[:n]
	}

	return slices.EqualFunc(lexedTks, tks, func(a, b *token.Token) bool {
		return a.Value == b.Value &&
			(a.Type == b.Type || a.Type == token.StringType && typedScalar(b.Type))
	})
}

// typedScalar reports whether t is the type of a plain scalar that a
// resolver reads as a value other than a string, such as an integer.
func typedScalar(t token.Type) bool {
	switch t {
	case token.NullType, token.BoolType, token.IntegerType, token.BinaryIntegerType,
		token.OctetIntegerType, token.HexIntegerType, token.FloatType,
		token.InfinityType, token.NanType:
		return true
	default:
		return false
	}
}

// skipsLineBreak reports whether go-yaml's lexer skips a line break after a
// double-quoted scalar of tks, the tokens of the tokenizer over a text. The
// lexer skips one rune after the closing quote for each tab of the scalar
// that [lexerSkips] counts. The text after the closing quote is the rest of
// the Origin of the scalar, which holds the blanks after that quote, and the
// Origins of the tokens after it. A skipped "\r" whose "\n" the lexer reads
// next does not count, because the line break stays.
func skipsLineBreak(tks token.Tokens) bool {
	for i, tk := range tks {
		if tk.Type != token.DoubleQuoteType {
			continue
		}

		_, text, ok := strings.Cut(tk.Origin, `"`)
		end := strings.LastIndexByte(text, '"')

		if !ok || end < 0 {
			continue
		}

		n := lexerSkips([]rune(text[:end]))
		if n == 0 {
			continue
		}

		after := []rune(text[end+1:])
		for _, next := range tks[i+1:] {
			if len(after) > n {
				break
			}

			after = append(after, []rune(next.Origin)...)
		}

		for j, r := range after[:min(n, len(after))] {
			if r == '\n' || r == '\r' && (j+1 == len(after) || after[j+1] != '\n') {
				return true
			}
		}
	}

	return false
}

// lexerSkips returns the number of runes that go-yaml's lexer skips after
// the closing quote of a double-quoted scalar whose text between its quotes
// is raw. The lexer skips one rune for each tab that the closing quote does
// not follow right away. It skips that rune only when a rune other than a
// space or a tab follows the tab on its line, and the closing quote counts
// as such a rune. A tab in the indentation of a line, or one that a
// backslash escapes, does not count.
func lexerSkips(raw []rune) int {
	n := 0
	lineStart := false

	for k := 0; k < len(raw); k++ {
		switch c := raw[k]; {
		case c == '\n' || c == '\r':
			lineStart = true

		case lineStart && (c == ' ' || c == '\t'):

		case c == '\\':
			lineStart = false

			if k+1 < len(raw) {
				k++
				lineStart = raw[k] == '\n' || raw[k] == '\r'
			}

		case c == '\t':
			if k+1 < len(raw) && !blanksToBreak(raw[k+1:]) {
				n++
			}

		default:
			lineStart = false
		}
	}

	return n
}

// blanksToBreak reports whether rest, the text of a double-quoted scalar
// after a rune, holds only spaces and tabs up to a line break. Rest without
// a line break ends at the closing quote, which is not a blank.
func blanksToBreak(rest []rune) bool {
	for _, r := range rest {
		switch r {
		case ' ', '\t':
		case '\n', '\r':
			return true
		default:
			return false
		}
	}

	return false
}

// parseTokens returns the problem of go-yaml's parse of tks in mode, or nil
// when the parser takes tks. The parser reads each anchor after a
// collection tag before the tag, as [docparse.AnchorsFirst] moves it. The
// parse of a Source reads the tokens the same way, and with the same
// parser, the copy of go-yaml's parser in internal/yamlparse. A panic of
// the parser comes back as a [*parserPanicError].
func parseTokens(tks token.Tokens, mode yamlparse.Mode) error {
	var err error

	func() {
		defer func() {
			if p := recover(); p != nil {
				err = &parserPanicError{value: p}
			}
		}()

		_, err = yamlparse.Parse(
			docparse.AnchorsFirst(tks),
			mode,
			yamlparse.AllowDuplicateMapKey(),
		)
	}()

	return err //nolint:wrapcheck // The problem of the check names the parser.
}

// parserPanicError is the error of a panic of go-yaml's lexer or parser on
// the current text.
type parserPanicError struct {
	value any
}

// Error names the parser and the value of the panic.
func (e *parserPanicError) Error() string {
	return fmt.Sprintf("parser panicked: %v", e.value)
}

// decodeProblem returns the problem of the current text when it does not
// decode, or nil. The decode of the user's text can fail too, as on an
// alias of an anchor that the alias lies inside. The user's text then
// holds the problem. Otherwise go-yaml's decoder refuses the current text,
// or it panics on it. The problem names go-yaml's decoder, and it binds at
// the token where the decoder refused the text, under the path of that
// place in the user's text. Without such a token, it binds at the root.
// When go-yaml's parser drops text of the current text from its tree, the
// problem names that text too. Without a problem, decodeProblem returns
// the value that the decode reads.
func (d *Doc) decodeProblem(ctx context.Context) (any, error) {
	held := d.capture
	d.capture = &capture{}

	read, err := d.node.Decode[any](ctx, niceyaml.WithSelfValidation(false))

	placed := *d.capture
	d.capture = held

	if err == nil {
		return read, nil
	}

	userErr := d.userDecode(ctx)
	if userErr != nil {
		return nil, userErr
	}

	cause := decoderPanicked(err)
	if !holdsPanic(err) {
		cause = fmt.Errorf("%w: %w", errDecoderRefuses, err)
	}

	if bound, ok := errors.AsType[*niceyaml.SourceError](err); ok {
		if rng, ok := bound.Range(); ok {
			s := site{at: rng, writer: placed.writerAt(rng)}
			opts := []niceyaml.ErrorOption{niceyaml.AtRange(rng)}

			if path, _, ok := hook.SitePath(d.user, rng.Start, false); ok {
				s.path = path
				opts = append(opts, niceyaml.AtPath(path))
			}

			opts = append(opts, niceyaml.WithDetails(d.callDetails(s)...))
			problem := d.user.Bind(d.engineProblem(cause, opts...))
			d.record(problem)

			return nil, problem //nolint:wrapcheck // The binding is the problem of the edit.
		}
	}

	if refusal, ok := errors.AsType[yaml.Error](err); ok {
		if tk := refusal.GetToken(); tk != nil && tk.Position != nil {
			return nil, d.engineAtToken(tk, cause)
		}
	}

	return nil, d.bug(d.rootNode(), cause)
}

// ownDecodeProblem returns the problem of the current text when it differs
// from start, the text that the Apply found, and go-yaml's decoder alone, as
// yaml.Unmarshal decodes the text, reads other values than read, the decode
// of the current text. That decode binds each alias as the resolver binds
// it, and go-yaml's decoder binds some aliases of reused anchor names
// otherwise. The two read a text alike unless go-yaml's own binding by
// name can read it otherwise, as [hook.DecodeChanges] tells, so only such a
// text takes the decode alone. A text that the decoder alone refuses does
// not count. Nor does a text that go-yaml's lexer reads otherwise than the
// tokenizer, as [Doc.lexedAlike] tells, or a text whose `<<` merge keys
// go-yaml's decoder alone might read otherwise, as [Doc.mergesApart]
// tells. Other values count only when the
// decoder alone reads start as the decode reads it, as [Doc.readsAlike]
// tells. Where the two read start apart, the edits follow the decode. The
// problem matches [ErrEngine] and names go-yaml's decoder. It binds at the
// first place that the two read apart, as [Doc.apartAt] finds it.
func (d *Doc) ownDecodeProblem(ctx context.Context, read any, start state) error {
	if d.cur == start.cur || !hook.DecodeChanges(d.node) {
		return nil
	}

	own, err := hook.OwnDecode(ctx, d.node, d.cur+d.tail)
	if err != nil || sameReading(own, read) || !d.lexedAlike() || d.mergesApart() {
		return nil //nolint:nilerr // A refusal of go-yaml's decoder alone does not count.
	}

	if _, alike := d.readsAlike(ctx, start); !alike {
		return nil
	}

	a := d.apartAt(own, read)
	reads, meant := shownApart(a.own, a.read)
	cause := fmt.Errorf("go-yaml's decoder reads %s as %s when yaml.Unmarshal decodes the edited text, not %s",
		a.path, reads, meant)

	return d.engineAtToken(astnode.StartToken(a.node), cause)
}

// readsAlike reports whether go-yaml's decoder alone, as yaml.Unmarshal
// decodes the text, takes start, the text that the Apply found, and whether
// it reads start as the decode of that text reads it. The text reads alike
// only when both decodes take it.
func (d *Doc) readsAlike(ctx context.Context, start state) (bool, bool) {
	own, err := hook.OwnDecode(ctx, start.node, start.cur+d.tail)
	if err != nil {
		return false, false
	}

	read, err := start.node.Decode[any](ctx, niceyaml.WithSelfValidation(false))

	return true, err == nil && sameReading(own, read)
}

// ownApart reports whether go-yaml's decoder alone, as yaml.Unmarshal
// decodes the text, refuses the current text or reads other values than
// the decode of the text. A refusal counts when the decoder alone takes the
// text that the Apply found, and other values count when it reads that text
// alike, as [Doc.readsAlike] tells. Neither counts in a text that go-yaml's
// lexer reads otherwise than the tokenizer, as [Doc.lexedAlike] tells, or in
// a text whose merge keys it might read otherwise, as [Doc.mergesApart]
// tells.
func (d *Doc) ownApart(ctx context.Context) bool {
	if !hook.DecodeChanges(d.node) {
		return false
	}

	read, err := d.node.Decode[any](ctx, niceyaml.WithSelfValidation(false))
	if err != nil {
		return false
	}

	own, err := hook.OwnDecode(ctx, d.node, d.cur+d.tail)
	if err == nil && sameReading(own, read) || !d.lexedAlike() || d.mergesApart() {
		return false
	}

	start := d.callStart
	if d.model != nil {
		start = d.model.start
	}

	takes, alike := d.readsAlike(ctx, start)

	return takes && (err != nil || alike)
}

// mergesApart reports whether go-yaml's decoder alone might read a `<<`
// merge key of the current text otherwise than the decode of the text. The
// decode reads the merge keys in the order of YAML's merge spec, as
// [mergeReader.spec] reads them. Go-yaml's decoder reads them in the order
// of the text, as [mergeReader.text] reads them. So mergesApart reports
// true for a mapping in which the two orders keep another entry for some
// key, as in "{a: 2, <<: *s}" where s holds a. The two read
// "{<<: *s, a: 2}" alike, because both keep the own entry of a. It also
// reports true for a key that has no name. So does a merge key whose
// sources the resolver cannot read, such as an alias of a reference
// document. Such a merge key can bring in any key.
func (d *Doc) mergesApart() bool {
	r := d.node.DocumentResolver()
	names := d.decodedKeys()

	mr := mergeReader{
		r: r,
		name: func(key ast.Node) (string, bool) {
			if name, ok := names(key); ok {
				return name, true
			}

			return r.KeyName(key)
		},
		texts: map[ast.Node]*mergeKept{},
		specs: map[ast.Node]*mergeKept{},
	}

	for _, mm := range d.mergeMappings() {
		text, spec := mr.text(mm.m), mr.spec(mm.m)
		if !text.ok || !spec.ok || !maps.Equal(text.kept, spec.kept) {
			return true
		}
	}

	return false
}

// mergeReader reads which entry a decode keeps for each key of a mapping,
// with the entries that the mapping brings in through its `<<` merge keys,
// as [Doc.mergesApart] compares them.
type mergeReader struct {
	r *paths.Resolver
	// Name returns the name of a key as a decode reads it, and reports
	// false for a key without one.
	name keyNamer
	// The reads of the mappings in each order, by the content of each
	// mapping.
	texts, specs map[ast.Node]*mergeKept
}

// mergeKept is the entry that a decode keeps for each key of a mapping,
// in one order. Ok is false when the read cannot tell, because a key has
// no name or the sources of a merge key do not resolve.
type mergeKept struct {
	kept map[string]*ast.MappingValueNode
	ok   bool
}

// text reads m in the order of the text, as go-yaml's decoder reads it.
// Each entry sets its key, and each merge key sets every key that each of
// its sources keeps, in the order of the sources. So the later entry in the
// text wins.
func (mr *mergeReader) text(m ast.Node) *mergeKept {
	return mr.read(m, mr.texts, func(out *mergeKept, entries []*ast.MappingValueNode) bool {
		for _, e := range entries {
			if !astnode.IsMergeKey(e.Key) {
				name, ok := mr.name(e.Key)
				if !ok {
					return false
				}

				out.kept[name] = e

				continue
			}

			sources, err := datapath.MergeSources(mr.r, e)
			if err != nil {
				return false
			}

			for _, src := range sources {
				read := mr.text(src)
				if !read.ok {
					return false
				}

				maps.Copy(out.kept, read.kept)
			}
		}

		return true
	})
}

// spec reads m in the order of YAML's merge spec, as the decode of the
// text reads it. The own entries of m come first, from the last one back,
// and then each merge key and each of its sources in order. The first
// entry that sets a key wins.
func (mr *mergeReader) spec(m ast.Node) *mergeKept {
	return mr.read(m, mr.specs, func(out *mergeKept, entries []*ast.MappingValueNode) bool {
		for _, e := range slices.Backward(entries) {
			if astnode.IsMergeKey(e.Key) {
				continue
			}

			name, ok := mr.name(e.Key)
			if !ok {
				return false
			}

			if _, held := out.kept[name]; !held {
				out.kept[name] = e
			}
		}

		for _, e := range entries {
			if !astnode.IsMergeKey(e.Key) {
				continue
			}

			sources, err := datapath.MergeSources(mr.r, e)
			if err != nil {
				return false
			}

			for _, src := range sources {
				read := mr.spec(src)
				if !read.ok {
					return false
				}

				for name, kept := range read.kept {
					if _, held := out.kept[name]; !held {
						out.kept[name] = kept
					}
				}
			}
		}

		return true
	})
}

// read returns the read of m in reads, or reads m with fill and keeps the
// read there. A mapping that the walk reaches again inside its own read
// reads as one that the walk cannot tell.
func (mr *mergeReader) read(
	m ast.Node, reads map[ast.Node]*mergeKept,
	fill func(out *mergeKept, entries []*ast.MappingValueNode) bool,
) *mergeKept {
	m = astnode.Content(m)
	if read, ok := reads[m]; ok {
		return read
	}

	out := &mergeKept{kept: map[string]*ast.MappingValueNode{}}
	reads[m] = out

	entries, _ := astnode.Entries(m)
	out.ok = fill(out, entries)

	return out
}

// lexedAlike reports whether go-yaml's lexer reads the current text as the
// tokenizer reads it in the current parse, as [sameTokens] tells. Go-yaml's
// decoder alone reads the text through the lexer. It then reads a text
// where the two differ otherwise than the decode of the text does.
func (d *Doc) lexedAlike() bool {
	return sameTokens(lexerTokens(d.cur+d.tail), d.tokens())
}

// sameReading reports whether a and b, two decodes into any, hold equal
// values, as [sameValue] compares them, with each integer compared by its
// value. Go-yaml's decoder reads an integer under an !!int tag as an int,
// and the decode of the text reads it as an integer without a tag.
func sameReading(a, b any) bool {
	return sameValue(byValue(a), byValue(b))
}

// byValue returns v, a decode into any, with each integer as an int64, or
// as a uint64 past the range of an int64.
func byValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = byValue(e)
		}

		return out

	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = byValue(e)
		}

		return out

	case int:
		return int64(x)

	case uint64:
		if x <= math.MaxInt64 {
			return int64(x)
		}
	}

	return v
}

// apart is the first place of the current text that go-yaml's decoder
// alone reads otherwise than the decode of the text, as [Doc.apartAt]
// finds it.
type apart struct {
	// The values of the place in the two decodes.
	own, read any
	// The node of the text where the walk to the place stopped.
	node ast.Node
	// The path of the place.
	path paths.Path
}

// apartAt returns the first place of the current text where own, go-yaml's
// decoder alone, reads otherwise than read, the decode of the text. It
// walks the text from the root as the decode reads it, through each `<<`
// merge key to the entry that the decode reads, as [Doc.entryRead] finds
// it. An alias, and a mapping that the two read with other keys, stop the
// walk.
func (d *Doc) apartAt(own, read any) apart {
	a := apart{own: own, read: read, node: d.node.AST(), path: paths.Doc()}

	for node, seen := a.node, map[ast.Node]bool{}; !astnode.IsNil(node) && !seen[node]; {
		seen[node] = true

		switch x := node.(type) {
		case *ast.AnchorNode:
			node = x.Value

			continue

		case *ast.TagNode:
			node = x.Value

			continue
		}

		a.node = node

		next, ok := d.apartStep(&a, node)
		if !ok {
			return a
		}

		node = next
	}

	return a
}

// apartStep moves a from node, the content of its place, to the first
// value inside node that the two decodes of a read apart. It reports false
// when the walk stops at node.
func (d *Doc) apartStep(a *apart, node ast.Node) (ast.Node, bool) {
	switch own := a.own.(type) {
	case map[string]any:
		read, ok := a.read.(map[string]any)
		if !ok {
			return nil, false
		}

		return d.apartEntry(a, node, own, read)

	case []any:
		read, ok := a.read.([]any)
		seq, isSeq := node.(*ast.SequenceNode)

		if !ok || !isSeq || len(read) != len(own) || len(seq.Values) != len(own) {
			return nil, false
		}

		for i := range own {
			if !sameReading(own[i], read[i]) {
				a.path, a.own, a.read = a.path.Index(i), own[i], read[i]

				return seq.Values[i], true
			}
		}
	}

	return nil, false
}

// apartEntry moves a from node, a mapping, to the value of the first key
// that the two decodes of a read apart, own and read, as [Doc.apartAt]
// describes. It reports false when the walk stops at node.
func (d *Doc) apartEntry(a *apart, node ast.Node, own, read map[string]any) (ast.Node, bool) {
	keys := slices.Sorted(maps.Keys(read))

	for _, k := range keys {
		ov, inOwn := own[k]
		if inOwn && sameReading(ov, read[k]) {
			continue
		}

		if !inOwn {
			return nil, false
		}

		e, ok := d.entryRead(node, k)
		if !ok {
			return nil, false
		}

		name, _ := d.node.DocumentResolver().KeyName(e.Key)
		a.path, a.own, a.read = a.path.Child(name), ov, read[k]

		return e.Value, true
	}

	return nil, false
}

// entryRead returns the entry of node, a mapping, that the decode of the
// text reads for the key name. It asks the resolver of the text for a
// mapping that holds a merge key, as [paths.Resolver.Entry] reads it. It
// reports false when the decode reads no such entry.
func (d *Doc) entryRead(node ast.Node, name string) (*ast.MappingValueNode, bool) {
	entries, _ := astnode.Entries(node)
	names := d.decodedKeys()

	var last *ast.MappingValueNode

	merges := false

	for _, e := range entries {
		if astnode.IsMergeKey(e.Key) {
			merges = true

			continue
		}

		if k, ok := names(e.Key); ok && k == name {
			last = e
		}
	}

	if !merges {
		return last, last != nil
	}

	e, err := d.node.DocumentResolver().Entry(node, name)
	if err != nil {
		return nil, false
	}

	return e, true
}

// engineAtToken returns err as the problem of a bug in the engine, bound at
// the bytes of tk, a token of the current text, as [Doc.engineAtOffset]
// binds them. A token without bytes, such as the null of an entry without
// a value, binds at the byte where the text places it. The Apply records
// the problem.
func (d *Doc) engineAtToken(tk *token.Token, err error) error {
	s, ok := d.tokenSpan(tk)
	if !ok {
		off := d.offset(position.NewFromToken(tk))
		s = span{start: off, end: off}
	}

	return d.engineAtOffset(s.start, s.end-s.start, err)
}

// parseProblem returns the problem of the current text when go-yaml's
// parser refuses it, or panics on it, in the parse of final that leaves out
// the comments. The problem matches [ErrEngine], and it names go-yaml's
// parser. It binds at the token where the parser refused the text, as
// [Doc.parsedAt] places it, or at the root for a panic. The edits read a
// parse that keeps the comments, and that parse leaves out each comment
// that makes the parser refuse or misread valid YAML. So a refusal of the
// text with its comments fails the Apply only below an emptied root, as
// [Doc.emptiedRootProblem] tells.
func (d *Doc) parseProblem(final finalParse) error {
	if final.plain == nil {
		return d.emptiedRootProblem(final)
	}

	cause := fmt.Errorf("%w: %w", errRefusedWithoutComments, final.plain)

	var tk *token.Token

	if refusal, ok := errors.AsType[yaml.Error](final.plain); ok {
		cause, tk = fmt.Errorf("%w: %s", errRefusedWithoutComments, refusal.GetMessage()), refusal.GetToken()
	}

	if at, ok := d.parsedAt(final.tokens, tk); ok {
		return d.engineAtToken(at, cause)
	}

	return d.bug(d.rootNode(), cause)
}

// emptiedRootProblem returns the problem of the current text when go-yaml's
// parser refuses it with its comments at a comment below the "{}" or "[]"
// of an emptied root. The parse of final that keeps the comments gives the
// refusal, and [Doc.emptiedRoot] finds the root. Go-yaml's parser refuses
// a comment line below a flow collection at the root, as in "{}" and
// "# c". The removal leaves the comment lines after the lines of the root
// where they are, so the layout of the document decides the problem, and
// the document is at fault for it.
// The problem names the call that wrote the "{}" or "[]", such as a Remove
// or an Update, and it binds at the root. EmptiedRootProblem returns nil for
// any other refusal and for a text that the parser takes.
func (d *Doc) emptiedRootProblem(final finalParse) error {
	refusal, ok := errors.AsType[yaml.Error](final.comments)
	if !ok || final.root.by == "" {
		return nil
	}

	if tk := refusal.GetToken(); tk == nil || tk.Type != token.CommentType {
		return nil
	}

	return d.fail(d.rootNode(), "%s %s, after which a comment line goes below the %q at the root, and "+
		"go-yaml's parser refuses a comment line below a flow collection at the root",
		d.subject(), final.root.by, d.cur[final.root.s.start:final.root.s.end])
}

// emptiedRoot returns the "{}" or "[]" of the root of the current text when
// a removal wrote it for the root that it emptied. It returns an
// emptiedRoot without a call for any other root, and for a root that a
// later call wrote again.
func (d *Doc) emptiedRoot() emptiedRoot {
	root := astnode.Content(d.node.AST())

	switch x := root.(type) {
	case *ast.MappingNode:
		if !x.IsFlowStyle || len(x.Values) > 0 {
			return emptiedRoot{}
		}

	case *ast.SequenceNode:
		if !x.IsFlowStyle || len(x.Values) > 0 {
			return emptiedRoot{}
		}

	default:
		return emptiedRoot{}
	}

	s, ok := d.nodeSpan(root)
	if !ok {
		return emptiedRoot{}
	}

	o := d.originAt(s.start)
	if o >= 0 || o == math.MinInt || d.notes[-1-o].emptiedBy == "" {
		return emptiedRoot{}
	}

	return emptiedRoot{by: d.notes[-1-o].emptiedBy, s: s}
}

// parsedAt returns the token of the current parse that tk stands for.
// Go-yaml's parser names tk in a refusal of copies, the tokens that
// [parserTokens] gives for the current text, each at the index of the
// token of the current parse that holds its text. A token that the parser
// made, such as the null of an empty value, stands for the last token of
// copies that starts at or before it. It reports false when it does not
// find such a token.
func (d *Doc) parsedAt(copies token.Tokens, tk *token.Token) (*token.Token, bool) {
	if tk == nil || tk.Position == nil {
		return nil, false
	}

	i := slices.Index(copies, tk)
	for j := len(copies) - 1; i < 0 && j >= 0; j-- {
		if copies[j].Position != nil && copies[j].Position.Offset <= tk.Position.Offset {
			i = j
		}
	}

	tks := d.tokens()
	if i < 0 || i >= len(tks) || tks[i].Position == nil {
		return nil, false
	}

	return tks[i], true
}

// limitProblem returns the problem of the current text when it differs
// from start, the text before the calls, and breaks a limit of the Source
// of the user's text. The edits read the text through a Source without the
// limits, so the check reads the limits after the last call. The byte
// limit counts the bytes of the whole file, with the current text in place
// of the document and the other documents as the user wrote them. The
// document byte limit counts the bytes of the run of
// documents that holds the document, as [Doc.runSize] counts them. A run
// is a part of the file. The check counts the run only when the whole
// file holds more bytes than the document byte limit. The problem of
// either byte limit binds where a problem at the path $ binds.
// The depth limit counts the levels of the document. Its problem binds at
// the token that opens the first level past the limit, at the site that
// [Doc.bindAt] gives the token. Each problem is the [*niceyaml.LimitError]
// that the Source gives such a text, and it matches [niceyaml.ErrLimit].
// The user's text keeps the limits, so [niceyaml.IsInvalid] does not
// report the problem.
func (d *Doc) limitProblem(start string) error {
	if d.cur == start {
		return nil
	}

	src := d.user.Source()
	bytes, docBytes, depth := src.ByteLimit(), src.DocumentByteLimit(), src.DepthLimit()

	var problem error

	if size := len(src.Text()) - (d.end - d.start) + len(d.cur); size > bytes {
		problem = d.bindOwn(niceyaml.Unchecked(&niceyaml.LimitError{Kind: niceyaml.LimitBytes, Max: bytes},
			niceyaml.AtPath(paths.Doc())))
	} else if size > docBytes && d.runSize() > docBytes {
		limit := &niceyaml.LimitError{Kind: niceyaml.LimitDocumentBytes, Max: docBytes}
		problem = d.bindOwn(niceyaml.Unchecked(limit, niceyaml.AtPath(paths.Doc())))
	} else if tk, deep := docparse.TooDeep(d.src.Tokens(), depth); deep && tk.Position != nil {
		problem = d.bindAt(d.offset(position.NewFromToken(tk)), 1, func(opts ...niceyaml.ErrorOption) error {
			return niceyaml.Unchecked(&niceyaml.LimitError{Kind: niceyaml.LimitDepth, Max: depth}, opts...)
		})
	}

	return problem
}

// runSize returns the number of bytes of the run of documents that holds
// the current text. It counts as a load of the file counts, with the
// current text in place of the document. The load cuts the file into the
// runs of [docparse.Runs] and checks each run against the document byte
// limit. A run can hold the comments below a "..." marker at the end of
// the document before. A document that parses together with the document
// before it shares a run with that document.
//
// The count tokenizes a window of the file around the document, so its
// cost does not grow with the other documents of the file. The window
// opens at the start of the document before and closes at the start of
// the second document after. A run at the start of the window can go on
// before it. The window then opens one document earlier, and the count
// starts again. [New] refuses a document that ends with an anchor without
// a value, so the run ends before the document after it.
func (d *Doc) runSize() int {
	src := d.user.Source()
	text := src.Text()
	docs := src.AllDocuments()
	i := d.user.DocumentIndex()

	// The window holds the documents from first up to the second after
	// the document, exclusive.
	first := i - 1

	end := len(text)
	if i+2 < len(docs) {
		if off, ok := src.Offset(position.New(docs[i+2].Span().Start, 0)); ok {
			end = lineStart(text, off)
		}
	}

	for {
		open, line := 0, 0
		if first > 0 {
			line = docs[first].Span().Start
			if off, ok := src.Offset(position.New(line, 0)); ok {
				open = off
			} else {
				line = 0
			}
		}

		window := text[open:d.start] + d.cur + text[d.end:end]
		runs := docparse.Runs(tokens.Tokenize(window))

		// The lines of the window count from the line it opens at, and the
		// document opens at its base line.
		r := slices.IndexFunc(runs, func(run docparse.Run) bool {
			return slices.ContainsFunc(run.Tokens, func(tk *token.Token) bool {
				return tk.Type != token.CommentType && position.NewFromToken(tk).Line >= d.base-line
			})
		})

		switch {
		case r < 0:
			return 0
		case r == 0 && open > 0:
			first--
		default:
			return runs[r].Size
		}
	}
}

// printableProblem returns the problem of the current text when it differs
// from start, the text before a call, and holds a character that a call
// wrote and that YAML does not allow in a text, as [printable] tells. A
// character of the user's text that a call kept at its place or moved does
// not count. The double quotes that the edit writes for a key keep a byte
// that is not UTF-8 as it is, so the problem of such a byte names the edit
// as its writer. The problem of another character names go-yaml's
// encoder, which writes each character of a tag as it is. The problem
// matches [ErrEngine], and it binds at the byte or the character.
func (d *Doc) printableProblem(start string) error {
	if d.cur == start {
		return nil
	}

	for off := 0; off < len(d.cur); {
		r, size := utf8.DecodeRuneInString(d.cur[off:])

		if what, ok := unprintableAt(d.cur, off); ok && !d.userText(off, size) {
			reason := unprintableError(what)
			if r == utf8.RuneError && size <= 1 {
				reason = invalidByteError(what)
			}

			return d.engineAtOffset(off, size, reason)
		}

		off += size
	}

	return nil
}

// unprintableError returns the reason of a text that holds what, the words
// that name a character that YAML does not allow in a text, as
// [unprintableAt] names it. Go-yaml's encoder writes each character of a
// tag as it is.
func unprintableError(what string) error {
	return fmt.Errorf("go-yaml's encoder writes %s as it is, and YAML does not allow that in a text", what)
}

// invalidByteError returns the reason of a text that a call wrote and that
// holds what, the words that name a byte that is not UTF-8, as
// [unprintableAt] names it. The encoder refuses a string that is not
// UTF-8, so the edit writes such a byte as it is only in the double quotes
// of [doubleQuoted].
func invalidByteError(what string) error {
	return fmt.Errorf("the edit writes %s and YAML does not allow that in a text", what)
}

// unprintableIn returns the words that name the first character of text
// that YAML does not allow in a text, as [unprintableAt] names it.
func unprintableIn(text string) (string, bool) {
	for off := 0; off < len(text); {
		if what, ok := unprintableAt(text, off); ok {
			return what, true
		}

		_, size := utf8.DecodeRuneInString(text[off:])
		off += size
	}

	return "", false
}

// invalidByteIn returns the words that name the first byte of text that
// UTF-8 does not allow, as [unprintableAt] names it.
func invalidByteIn(text string) (string, bool) {
	for off := 0; off < len(text); {
		r, size := utf8.DecodeRuneInString(text[off:])
		if r == utf8.RuneError && size <= 1 {
			return unprintableAt(text, off)
		}

		off += size
	}

	return "", false
}

// unprintableAt returns the words that name the character of text at off,
// as in "U+0001", when YAML does not allow it in a text, as [printable]
// tells. A byte that is not UTF-8 counts too.
func unprintableAt(text string, off int) (string, bool) {
	r, size := utf8.DecodeRuneInString(text[off:])
	utf := r != utf8.RuneError || size > 1

	switch {
	case !utf:
		return fmt.Sprintf("the byte %#x, which is not UTF-8,", text[off]), true
	case !printable(r):
		return fmt.Sprintf("%U", r), true
	}

	return "", false
}

// userText reports whether the size bytes of the current text at off hold
// the bytes of the user's text that their origins give.
func (d *Doc) userText(off, size int) bool {
	o := d.origin[off]
	if o < 0 || o+size > len(d.orig) || d.orig[o:o+size] != d.cur[off:off+size] {
		return false
	}

	for i := range size {
		if d.origin[off+i] != o+i {
			return false
		}
	}

	return true
}

// printable reports whether r is a character that YAML allows in a text,
// the c-printable set of YAML 1.2.
func printable(r rune) bool {
	switch {
	case r == '\t', r == '\n', r == '\r', r == 0x85:
		return true
	case r < 0x20, r >= 0x7f && r < 0xa0:
		return false
	default:
		return r <= 0xd7ff || r >= 0xe000 && r <= 0xfffd || r >= 0x10000 && r <= utf8.MaxRune
	}
}

// engineAtOffset returns err as the problem of a bug in the engine, bound
// at the size bytes of the current text at off, under the path of that
// place. The Apply records the problem.
func (d *Doc) engineAtOffset(off, size int, err error) error {
	problem := d.bindAt(off, size, func(opts ...niceyaml.ErrorOption) error {
		return d.engineProblem(err, opts...)
	})
	d.record(problem)

	return problem
}

// bindAt returns the problem that problem makes with the options of the
// site of the size bytes of the current text at off, as [Doc.bindSite]
// binds it. That is the site that [Doc.site] gives the bytes. A key binds
// as [Doc.keyPlace] gives its site, where [niceyaml.Node.PathAt] reads the
// bytes as a part of a key.
func (d *Doc) bindAt(off, size int, problem func(opts ...niceyaml.ErrorOption) error) error {
	s := span{start: off, end: off + max(size, 1)}
	at := d.site(s, false)

	if path, ok := d.node.PathAt(d.curPos(off)); ok {
		if path.IsKey() {
			at = d.keyPlace(s)
		}
	}

	return d.bindSite(at, problem)
}

// bindSite returns the problem that problem makes with the options of s, a
// site of the user's text. The problem binds at s under the path of s,
// with the details that name calls, as [Doc.callDetails] gives them for
// s.
func (d *Doc) bindSite(s site, problem func(opts ...niceyaml.ErrorOption) error) error {
	bound := d.user.Bind(problem(
		niceyaml.AtPath(s.path),
		niceyaml.AtRange(s.at),
		niceyaml.WithDetails(d.callDetails(s)...),
	))

	return bound //nolint:wrapcheck // The binding is the problem of the edit.
}

// The reasons of the problems of [Doc.parseProblem], of [Doc.parse], and
// of [Doc.decodeProblem].
var (
	errRefusedWithoutComments = errors.New("go-yaml's parser refuses the edited text without its comments")
	errParserRefuses          = errors.New("go-yaml's parser refuses the edited text")
	errParserPanicked         = errors.New("go-yaml's parser panicked on the edited text")
	errDecoderRefuses         = errors.New("go-yaml's decoder refuses the edited text")
)

// userDecode returns the error of a decode of the user's text, or nil when
// that text decodes. The error binds in the user's text. The user's text
// is not at fault for a panic of the decoder of go-yaml, so the problem of
// such a panic matches [ErrEngine], and the Apply records it. Either
// takes the details that name calls at its site, as [Doc.callDetails]
// gives them.
func (d *Doc) userDecode(ctx context.Context) error {
	_, err := d.user.Decode[any](ctx, niceyaml.WithSelfValidation(false),
		niceyaml.OverrideTypeRules(d.cfg.typeRules...))
	if err == nil {
		return nil
	}

	var details []error

	if rng, ok := boundRange(err); ok {
		bound, _ := errors.AsType[*niceyaml.SourceError](err)
		path, _ := bound.Path()
		details = d.callDetails(site{path: path, at: rng})
	}

	opts := append(boundAt(err), niceyaml.WithDetails(details...))
	problem := err

	switch {
	case holdsPanic(err):
		problem = d.user.Bind(d.engineProblem(decoderPanicked(err), opts...))
	case len(details) > 0:
		problem = d.user.Bind(niceyaml.Locate(err, opts...))
	}

	d.record(problem)

	return problem //nolint:wrapcheck // The error binds in the user's text.
}

// holdsPanic reports whether err holds a panic that a decode of niceyaml
// recovered.
func holdsPanic(err error) bool {
	p, ok := errors.AsType[*niceyaml.PanicError](err)

	return ok && p != nil
}

// decoderPanicked returns err, the error of a decode, with a message that
// names the decoder of go-yaml when err holds a panic of the decode.
func decoderPanicked(err error) error {
	if p, ok := errors.AsType[*niceyaml.PanicError](err); ok {
		return &decodePanicError{value: p.Value, err: err}
	}

	return err
}

// decodePanicError is the error of a decode on which the decoder of go-yaml
// panicked.
type decodePanicError struct {
	value any
	err   error
}

// Error names the decoder of go-yaml and the value of the panic.
func (e *decodePanicError) Error() string {
	return fmt.Sprintf("go-yaml's decoder panicked: %v", e.value)
}

// Unwrap returns the error of the decode.
func (e *decodePanicError) Unwrap() error {
	return e.err
}

// DetachErrors returns a copy of e with the error of the decode detached by
// detach. When the decoder panicked with an error, the copy holds that
// error detached too. [niceyaml.Detach] calls it.
func (e *decodePanicError) DetachErrors(detach func(error) error) error {
	c := *e
	c.err = detach(e.err)

	if v, ok := e.value.(error); ok {
		c.value = detach(v)
	}

	return &c
}

// boundAt returns the options that bind a problem at the path and the
// range of err, a bound error of a decode, or none.
func boundAt(err error) []niceyaml.ErrorOption {
	rng, ok := boundRange(err)
	if !ok {
		return nil
	}

	bound, _ := errors.AsType[*niceyaml.SourceError](err)
	path, _ := bound.Path()

	return []niceyaml.ErrorOption{niceyaml.AtPath(path), niceyaml.AtRange(rng)}
}

// boundRange returns the range of err, a bound error of a decode. It
// reports false for an error without one.
func boundRange(err error) (position.Range, bool) {
	bound, ok := errors.AsType[*niceyaml.SourceError](err)
	if !ok {
		return position.Range{}, false
	}

	return bound.Range()
}

// sameValue reports whether a and b, two values of a decode into any, are
// deeply equal. Unlike [reflect.DeepEqual], it takes a NaN as equal to a
// NaN, because a text that writes .nan reads back as a NaN. It takes -0 apart
// from 0, because a decode names them apart as keys.
func sameValue(a, b any) bool {
	return sameReflected(reflect.ValueOf(a), reflect.ValueOf(b))
}

// sameReflected reports whether a and b are deeply equal, with a NaN equal
// to a NaN.
func sameReflected(a, b reflect.Value) bool {
	if !a.IsValid() || !b.IsValid() {
		return a.IsValid() == b.IsValid()
	}

	if a.Type() != b.Type() {
		return false
	}

	switch a.Kind() {
	case reflect.Float32, reflect.Float64:
		x, y := a.Float(), b.Float()

		return x == y && math.Signbit(x) == math.Signbit(y) || math.IsNaN(x) && math.IsNaN(y)

	case reflect.Interface, reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}

		return sameReflected(a.Elem(), b.Elem())

	case reflect.Slice, reflect.Array:
		if a.Kind() == reflect.Slice && a.IsNil() != b.IsNil() || a.Len() != b.Len() {
			return false
		}

		for i := range a.Len() {
			if !sameReflected(a.Index(i), b.Index(i)) {
				return false
			}
		}

		return true

	case reflect.Map:
		if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
			return false
		}

		for it := a.MapRange(); it.Next(); {
			v := b.MapIndex(it.Key())
			if !v.IsValid() || !sameReflected(it.Value(), v) {
				return false
			}
		}

		return true

	default:
		return reflect.DeepEqual(a.Interface(), b.Interface())
	}
}

// liesIn reports whether node, a node of the current text, lies inside
// outer.
func (d *Doc) liesIn(node, outer ast.Node) bool {
	t := d.tree()

	for n, ok := t.parent[node]; ok; n, ok = t.parent[n] {
		if n == outer {
			return true
		}
	}

	return false
}

// rebased returns path with the path that to gives for its first k
// selectors in place of them.
func rebased(path paths.Path, k int, to func(head paths.Path) paths.Path) paths.Path {
	sels := slices.Collect(path.Selectors())

	return to(path.Prefix(k)).Append(sels[k:]...)
}

// shown returns v, a value of a decode into any, as a message shows it on
// one line, in the flow style of YAML. A null shows as null, and each
// string comes in double quotes, so its line breaks show as "\n". So does
// each string in a mapping or a sequence, the keys included. A mapping
// shows its entries in the order of their keys.
func shown(v any) string {
	var b strings.Builder

	writeShown(&b, reflect.ValueOf(v))

	return b.String()
}

// shownCut returns v as [shown] shows it, with "..." in place of the bytes
// past maxShown.
func shownCut(v any) string {
	return cut(shown(v))
}

// shownApart returns a and b, two values that a message names as apart,
// as [shownCut] shows them. Where the two show alike, as the integer 5 and
// the float 5 do, each scalar takes the word for its type.
func shownApart(a, b any) (string, string) {
	x, y := shownCut(a), shownCut(b)
	if x == y {
		x, y = typeWord(a)+x, typeWord(b)+y
	}

	return x, y
}

// typeWord returns the words for the type of v, a scalar of a decode into
// any, that come before it in a message, as in "the float 5", or nothing
// for a collection.
func typeWord(v any) string {
	switch reflect.ValueOf(v).Kind() {
	case reflect.Invalid:
		return "the null "
	case reflect.Bool:
		return "the boolean "
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "the integer "
	case reflect.Float32, reflect.Float64:
		return "the float "
	case reflect.String:
		return "the string "
	default:
		return ""
	}
}

// writeShown writes v to b as [shown] shows it.
func writeShown(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("null")

	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("null")

			return
		}

		writeShown(b, v.Elem())

	case reflect.String:
		b.WriteString(strconv.Quote(v.String()))

	case reflect.Float32, reflect.Float64:
		switch f := v.Float(); {
		case math.IsNaN(f):
			b.WriteString(".nan")
		case math.IsInf(f, 1):
			b.WriteString(".inf")
		case math.IsInf(f, -1):
			b.WriteString("-.inf")
		default:
			b.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
		}

	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(x, y reflect.Value) int {
			return strings.Compare(shown(x.Interface()), shown(y.Interface()))
		})

		b.WriteByte('{')

		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}

			writeShown(b, k)
			b.WriteString(": ")
			writeShown(b, v.MapIndex(k))
		}

		b.WriteByte('}')

	case reflect.Slice, reflect.Array:
		// Go-yaml's decoder reads a !!binary scalar as bytes.
		if bytes, ok := reflect.TypeAssert[[]byte](v); ok {
			b.WriteString("!!binary " + base64.StdEncoding.EncodeToString(bytes))

			return
		}

		b.WriteByte('[')

		for i := range v.Len() {
			if i > 0 {
				b.WriteString(", ")
			}

			writeShown(b, v.Index(i))
		}

		b.WriteByte(']')

	default:
		// Go-yaml's decoder reads a !!timestamp scalar as a time.
		if t, ok := reflect.TypeAssert[time.Time](v); ok {
			b.WriteString(t.Format(time.RFC3339Nano))

			return
		}

		fmt.Fprint(b, v.Interface())
	}
}

// rootNode returns a node on the root, which binds a problem of the whole
// text.
func (d *Doc) rootNode() *Node {
	return &Node{d: d, path: paths.Doc()}
}

// placeRange returns the site where an error at p, the place of n, binds,
// as [Doc.placeOfSite] gives it, under the path that the user's text spells
// there. The error binds at the value of a scalar, and at the key or the
// "-" of a collection. An empty value has no token, so an error there binds
// at the place of the value. The path is that of the entry or the item of
// the key or the "-", or $ for the root.
func (d *Doc) placeRange(n *Node, p *place) site {
	s := d.placeOfSite(p)

	if n.path.IsRoot() {
		s.path, s.writer = paths.Doc(), nil
	} else {
		s.path = d.holderSite(p).path
	}

	return s
}

// placeOfSite returns the site where an error at p, a place of the current
// text, binds. That is the site of its value, as [Doc.valueSite] gives it,
// or the site that [Doc.tokenlessSite] gives for a value without a token.
// The root has no key or "-", so an error at the root binds at its first
// key or item, under the path $.
func (d *Doc) placeOfSite(p *place) site {
	s, ok := d.valueSite(p)
	if !ok {
		s, _ = d.tokenlessSite(p.path)
	}

	if p.root {
		s.path, s.writer = paths.Doc(), nil
	}

	return s
}

// holderSite returns the site of the key or the "-" of p, an entry or an
// item, as [Doc.site] gives it, at the token that [Doc.holderToken] gives.
func (d *Doc) holderSite(p *place) site {
	start := d.holderToken(p)

	end := start + 1
	if ks, _, ok := d.keySpan(p); ok {
		end = ks.end
	}

	// A mapping that the user wrote without braces in a flow sequence
	// starts at its first key, and the site of the item names the item.
	bare := p.seq != nil && p.seq.IsFlowStyle && isBareMapping(astnode.Content(p.value))

	s := d.site(span{start: start, end: end}, bare)
	s.inKey = s.inKey && !bare

	return s
}

// holderToken returns the offset of the key or the "-" of p, an entry or
// an item. That token is the text of the key without its anchors, its tags,
// and the "?" of an explicit key, the "-" of an item of a block sequence,
// or the first byte of an item of a flow sequence.
func (d *Doc) holderToken(p *place) int {
	if ks, _, ok := d.keySpan(p); ok {
		return ks.start
	}

	if start, ok := d.startOf(p); ok {
		return start
	}

	return d.valueStart(p)
}

// aliasText returns the text of the alias that node, a value or a key as the
// text writes it, holds under its tags and its anchors, such as "*x".
func aliasText(node ast.Node) string {
	alias := node

	for unwrapped := false; !unwrapped; {
		switch x := alias.(type) {
		case *ast.TagNode:
			alias = x.Value
		case *ast.AnchorNode:
			alias = x.Value
		default:
			unwrapped = true
		}
	}

	name, _ := astnode.Name(alias)
	if a, ok := alias.(*ast.AliasNode); ok {
		name, _ = astnode.Name(a.Value)
	}

	return "*" + name
}

// checkModel returns the problem of the text after the last call when it
// does not hold the values of the model. The problem binds where the text
// differs from the model first, and it names the call after which the text
// first differed there. It shows a bug in the engine or a misread of
// go-yaml, so the problem matches [ErrEngine].
func (d *Doc) checkModel() error {
	x := d.model
	if x == nil {
		return nil
	}

	if x.synced != d.node {
		d.alignModel(x)
	}

	if len(x.diffs) == 0 {
		return nil
	}

	return d.diffProblem(x, d.firstDiff(x))
}

// diffProblem returns the problem of df, a place where the current text
// differs from x, as [Doc.checkModel] describes it. The message names the
// call after which the text first differed there. The model of the calls
// cannot hold the values of a user's text that does not decode. The
// problem of such a text is the error of its decode, as a read gives it.
//
//nolint:contextcheck // The decode of the user's text reads no state that a context carries.
func (d *Doc) diffProblem(x *model, df *diff) error {
	err := d.userDecode(context.Background())
	if err != nil {
		return err
	}

	node, path := d.diffPlace(df)
	msg := d.describeDiff(x, df, path)

	if call := x.since[df.id()]; call > 0 && call <= len(x.calls) {
		msg += fmt.Sprintf(", after %s %s", d.subject(), x.calls[call-1].named)
	}

	problem := errors.New(msg)

	// An extra or a missing entry binds at its key: in the current text for
	// an extra entry, and in the text that the Apply found for a missing
	// one. An extra entry whose key a call wrote binds at the mapping that
	// holds it, as a missing entry that a call created does.
	at := path

	switch df.kind {
	case diffExtra:
		if s, ok := d.nodeSpan(df.e.entry.Key); ok && d.userWrote(s.start) {
			node, at = df.e.entry.Key, path.Child(df.e.pathName())
		}

	case diffMissing:
		at = path.Child(df.e.pathName())
	default:
	}

	var bound error

	v, err := d.node.At(at)
	s, ok := d.nodeSpan(node)

	switch key, held := d.startKey(x, df); {
	case held:
		bound = d.bindSite(key, func(opts ...niceyaml.ErrorOption) error { return d.engineProblem(problem, opts...) })

	case ok && !at.IsRoot() && (err != nil || astnode.Content(v.AST()) != astnode.Content(node)):
		// The path selects another value, as when a later entry of its key
		// hides the entry, so the problem binds at the node. So does an
		// extra entry, at its key.
		bound = d.bindOwn(d.engineProblem(problem, niceyaml.AtPath(at), niceyaml.AtRange(
			position.NewRange(d.curPos(s.start), d.curPos(s.end)),
		)))

	default:
		bound = d.engineAt(at, problem)
	}

	d.record(bound)

	return bound //nolint:wrapcheck // The binding is the problem of the edit.
}

// startKey returns the site of the key of the entry that df finds missing,
// as [Doc.entrySite] gives it in the text that the Apply found. It reports
// false for any other difference, and for an entry that a call created.
func (d *Doc) startKey(x *model, df *diff) (site, bool) {
	e := df.e
	if df.kind != diffMissing || e == nil || e.entry == nil {
		return site{}, false
	}

	// The key lies in the text that the Apply found, so its offsets read
	// that text.
	now := d.save()
	d.show(x.start)

	defer d.show(now)

	if _, ok := d.nodeSpan(e.entry.Key); !ok {
		return site{}, false
	}

	return d.entrySite(e.entry), true
}

// firstDiff returns the first difference of the current text from x: of
// the differences that the earliest call made, the first in the text.
func (d *Doc) firstDiff(x *model) *diff {
	first, call, at := x.diffs[0], x.since[x.diffs[0].id()], d.diffOffset(x.diffs[0])

	for _, df := range x.diffs[1:] {
		c, off := x.since[df.id()], d.diffOffset(df)
		if c < call || c == call && off < at {
			first, call, at = df, c, off
		}
	}

	return first
}

// diffOffset returns the offset in the current text where df lies, or
// the length of the text when df does not lie at a node of the text. An
// extra entry lies at its key, and an alias at the alias. A missing entry,
// and a merge key that the text lacks, lie at the end of the mapping.
func (d *Doc) diffOffset(df *diff) int {
	nodes := []ast.Node{df.t.node, d.edgeNode(df.at)}

	switch df.kind {
	case diffExtra:
		nodes = []ast.Node{d.edgeNode(df.e)}
	case diffAlias:
		nodes = []ast.Node{d.edgeNode(df.at)}
	case diffValue, diffTag, diffMissing, diffItems, diffMerges, diffShared:
	}

	for _, n := range nodes {
		if astnode.IsNil(n) {
			continue
		}

		s, ok := d.nodeSpan(n)

		switch {
		case !ok:
		case df.kind == diffMissing || df.kind == diffMerges:
			return s.end
		default:
			return s.start
		}
	}

	return len(d.cur)
}

// edgeNode returns the node of the text that e, an edge of the text,
// holds, or nil.
func (d *Doc) edgeNode(e *edge) ast.Node {
	switch {
	case e == nil:
		return nil
	case e.entry != nil:
		return e.entry
	default:
		return e.at
	}
}

// diffPlace returns the node of the current text where df lies and the
// path that names its place. The path selects the value by names and
// indexes, with a `<<` merge key as a name. An extra or a missing entry
// lies at its mapping, and an alias that reads another value lies at the
// alias. When no such path selects the value, as for a value in a key,
// the path is that of a value that holds it. The node is nil when df does
// not lie in the current text.
func (d *Doc) diffPlace(df *diff) (ast.Node, paths.Path) {
	var at ast.Node

	if df.at != nil {
		at = df.at.at
	}

	nodes := []ast.Node{df.t.node, at}
	if df.kind == diffAlias {
		nodes = []ast.Node{at}
	}

	for _, n := range nodes {
		if path, ok := d.valuePath(n); ok {
			return n, path
		}
	}

	return nil, paths.Doc()
}

// valuePath returns the path that names the place of n, a value of the
// current text, as [Doc.diffPlace] describes it.
func (d *Doc) valuePath(n ast.Node) (paths.Path, bool) {
	if astnode.IsNil(n) {
		return paths.Path{}, false
	}

	path, ok := d.pathIn(d.node.AST(), n)
	if !ok {
		return paths.Path{}, false
	}

	return paths.Doc().Join(path), true
}

// describeDiff returns what go-yaml reads at path, the place of df, in the
// current text, where x holds another value. Go-yaml's parser and decoder
// read the text, so the message names go-yaml.
func (d *Doc) describeDiff(x *model, df *diff, path paths.Path) string {
	switch df.kind {
	case diffMissing:
		return fmt.Sprintf("go-yaml reads no value at %s", path.Child(df.e.pathName()))

	case diffExtra:
		return fmt.Sprintf("go-yaml reads %s as %s, where the edits leave no value",
			path.Child(df.e.pathName()), shownValue(df.e.val))

	case diffItems:
		return fmt.Sprintf("go-yaml reads %s with %s, not %s",
			path, countItems(len(df.t.edges)), countItems(len(df.m.edges)))

	case diffMerges:
		return fmt.Sprintf("go-yaml reads %s with %s, not %s",
			path, countMerges(len(mergesOf(df.t))), countMerges(len(mergesOf(df.m))))

	case diffShared:
		// The value of the model pairs with the text where the text writes
		// it, unless the alignment did not reach that place.
		if own := df.m.own; own != nil && own.seen == x.epoch && own.mate != nil {
			if shared, ok := d.valuePath(own.mate.val.node); ok {
				return fmt.Sprintf("go-yaml reads a copy at %s in place of an alias of %s", path, shared)
			}
		}

		return fmt.Sprintf("go-yaml reads a copy at %s in place of an alias", path)

	case diffAlias:
		name := aliasText(df.at.at)

		return fmt.Sprintf("go-yaml reads another value at %s through %s", path, name)

	case diffTag:
		tag := x.text.tag
		if df.at != nil {
			tag = df.at.tag
		}

		return fmt.Sprintf("go-yaml reads the tag %q at %s, not %q", tag, path, df.e.tag)

	case diffValue:
	}

	read, meant := shownValues(df.t, df.m)

	return fmt.Sprintf("go-yaml reads %s as %s, not %s", path, read, meant)
}

// countMerges returns n merge keys in words, as a message counts them.
func countMerges(n int) string {
	if n == 1 {
		return "1 merge key"
	}

	return fmt.Sprintf("%d merge keys", n)
}

// The most bytes of a value that a message shows. It shows "..." in place
// of the rest.
const maxShown = 200

// shownValue returns v as a message shows it, on one line. A scalar shows
// as [shown] shows the value that a decode reads. A collection shows as
// the text writes it, with the value of each alias in place of the alias,
// and with each `<<` merge key as an entry of its mapping. A mapping shows
// its entries in the order of their keys. The message shows at most
// maxShown bytes of v, so a value that aliases share shows no more than
// that.
func shownValue(v *value) string {
	var b strings.Builder

	writeValue(&b, v)

	return b.String()
}

// writeValue writes v to b as [shownValue] shows it.
func writeValue(b *strings.Builder, v *value) {
	if b.Len() >= maxShown {
		b.WriteString("...")

		return
	}

	switch v.kind {
	case vScalar, vReference:
		s := shown(v.sc.get())
		if room := maxShown - b.Len(); len(s) > room {
			s = strings.ToValidUTF8(s[:room], "") + "..."
		}

		b.WriteString(s)

	case vSequence:
		b.WriteByte('[')

		for i, e := range v.edges {
			if i > 0 {
				b.WriteString(", ")
			}

			writeValue(b, e.val)

			if b.Len() >= maxShown && i < len(v.edges)-1 {
				b.WriteString(", ...")

				break
			}
		}

		b.WriteByte(']')

	case vMapping:
		entries := slices.Clone(v.edges)
		slices.SortStableFunc(entries, func(x, y *edge) int { return strings.Compare(entryLabel(x), entryLabel(y)) })

		b.WriteByte('{')

		for i, e := range entries {
			if i > 0 {
				b.WriteString(", ")
			}

			b.WriteString(entryLabel(e))
			b.WriteString(": ")
			writeValue(b, e.val)

			if b.Len() >= maxShown && i < len(entries)-1 {
				b.WriteString(", ...")

				break
			}
		}

		b.WriteByte('}')
	}
}

// shownValues returns t and m, two values of the models that a message
// names as apart, as [shownValue] shows them. Where two scalars show
// alike, as the integer 5 and the float 5 do, each takes the word for its
// type, as [shownApart] gives it.
func shownValues(t, m *value) (string, string) {
	x, y := shownValue(t), shownValue(m)
	if x == y && t.kind != vSequence && t.kind != vMapping && m.kind != vSequence && m.kind != vMapping {
		x, y = typeWord(t.sc.get())+x, typeWord(m.sc.get())+y
	}

	return x, y
}

// pathName returns the name that a path selects e, an entry of a mapping,
// by, or the key of e when no path selects it.
func (e *edge) pathName() string {
	if e.name != "" {
		return e.name
	}

	return e.key
}

// entryLabel returns the key of e, an entry of a mapping, as a message
// shows it: "<<" for a merge key, and the name in double quotes for any
// other key.
func entryLabel(e *edge) string {
	if e.merge {
		return "<<"
	}

	return keyLabel(e.key)
}

// keyLabel returns k, a key of the model, as a message shows it: the name
// in double quotes, or the text of a key that does not decode, which
// [keyText] marks.
func keyLabel(k string) string {
	return strconv.Quote(strings.TrimPrefix(k, "\x00"))
}
