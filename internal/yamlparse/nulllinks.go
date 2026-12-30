package yamlparse

import (
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
)

// keepStreamLinks links the tokens of tks to each other and to before and
// after, the tokens around tks in the stream of the caller, past each
// token that the parse inserted. The parser can append a null at the end
// of tks, as for the empty value of "a:". It then makes the null the Next
// of the last token. It can insert a null before the first token, as for
// the empty key of ": a", and make it the Prev of that token. It can also
// insert a null between two tokens of tks, as for "a:\nb: 1". The parse
// leaves those links in the stream, whether it fails or not.
//
// The package internal/docparse parses a stream run by run. Take a stream
// of the line "a:", a document header, and the line "b: [". The run "a:"
// parses first, and the parser appends a null to it. The snippet of the
// error in "b: [" walks back into "a:" and then forward from there. When
// the Next of "a:" is that null, the walk stops there. The snippet then
// shows "1 | a: null" and leaves out the line of the error.
//
// KeepStreamLinks makes the header the Next of "a:" again, so the snippet
// shows the lines of the input. The decoder reads the text of a node in a
// later document through the same links. That text then holds the lines of
// the node. For the value of x in the document "x:\n  b: 1" after the
// document "a:", it holds "b: 1".
//
// KeepStreamLinks links a token to the token after it in tks only when one
// of the two still points at the other. The other link then points at a
// token that tks does not hold.
//
// KeepStreamLinks changes the links only when tks is a part of a longer
// stream, where before or after is not nil. At an end of the stream, it
// gives the first token a nil Prev or the last token a nil Next. It keeps
// the links of a parse of the whole stream as go-yaml leaves them.
func keepStreamLinks(tks token.Tokens, before, after *token.Token) {
	if len(tks) == 0 || before == nil && after == nil {
		return
	}

	tks[0].Prev = before
	tks[len(tks)-1].Next = after

	in := make(map[*token.Token]bool, len(tks))
	for _, tk := range tks {
		in[tk] = true
	}

	for i := range len(tks) - 1 {
		tk, next := tks[i], tks[i+1]
		if tk.Next != nil && !in[tk.Next] && next.Prev == tk {
			tk.Next = next
		}

		if next.Prev != nil && !in[next.Prev] && tk.Next == next {
			next.Prev = tk
		}
	}
}

// skipInsertedTokens links the tokens that the snippet of the syntax error
// of err shows past each token that the parser inserts as it reads tks.
// The snippet then shows the lines of the input around each such token.
// SkipInsertedTokens takes each token that is missing from tks, the tokens
// of the parse, as an inserted token. It finds the tokens around that
// token in tks.
//
// The parse can read tks as a part of a longer stream of tokens, as
// internal/docparse does for each run of documents. Before and after are
// the tokens around tks in that stream, or nil at an end of the stream.
// They stand in the input, so skipInsertedTokens does not take them as
// inserted tokens.
//
// SkipInsertedTokens repairs only the links of the tokens of tks.
// [keepStreamLinks] links the tokens of an earlier parse of a part of the
// stream past the tokens that the earlier parse inserted.
//
// The parser inserts the implicit null of an empty node, as for the empty
// value of "- a: # c\n  b". It also inserts the value of a tag without
// content, such as the text "null" for "!!null" and the empty text for
// "!!str".
//
// Go-yaml's snippet walks back from the token of the error through the
// Prev links. It then shows the tokens from there on through the Next
// links.
//
// The parser inserts some tokens without a Prev. It makes the inserted
// token the Prev of the token after it, but the Next of the token before
// still points past the inserted token. So the walk back stops at the
// inserted token. The snippet then shows its text, such as " null", which
// does not stand in the input, in the place of the lines before. It also
// numbers each later line from the line of the inserted token.
//
// The parser can insert two tokens in a row, as for the empty key and the
// empty value of "?". So skipInsertedTokens gives each token whose Prev is
// an inserted token the token before it in tks as its Prev, when the Next
// of that earlier token is the token. When the token is the first token of
// tks, it takes before as its Prev. The walk back then continues to
// before, or stops at the token when before is nil.
//
// An error can stand at an inserted token without a Prev, as for the
// second empty key of "x:\n  : a\n  : b". The snippet then starts at that
// token, and it shows " null: b". So skipInsertedTokens gives such a token
// the token before the token after it in tks as its Prev, in the same way.
// The snippet then shows the lines of the input, with the caret at the
// place of the inserted token. When the inserted token stands before the
// first token of tks, the snippet still starts at the inserted token.
//
// The parser appends some nulls at the end of the tokens, as for the empty
// value of "[a: \n", whose "]" is missing. It makes the null the Next of
// the token before it. The snippet then reaches the null and shows " null"
// on a line below the input. It also stops at the null, which does not
// have a Next. So skipInsertedTokens links each token whose Next is an
// inserted token forward to the token after it in tks, when the Prev of
// that later token still points back. The snippet then shows the lines of
// the input after the inserted token, such as a comment or a later
// document.
//
// At the end of tks, the token takes after as its Next. The snippet then
// continues to the lines after tks, or ends at the token when after is
// nil.
//
// The parser changes the links of the tokens of the caller as it reads
// them, and skipInsertedTokens changes them further after a failed parse.
func skipInsertedTokens(tks token.Tokens, before, after *token.Token, err error) {
	var syntax *errors.SyntaxError

	if !errors.As(err, &syntax) || syntax.Token == nil {
		return
	}

	index := make(map[*token.Token]int, len(tks))
	for i, tk := range tks {
		index[tk] = i
	}

	inserted := func(tk *token.Token) bool {
		if tk == nil || tk == before || tk == after {
			return false
		}

		_, ok := index[tk]

		return !ok
	}

	errTk := syntax.Token
	head := errTk

	if inserted(errTk) && errTk.Prev == nil && errTk.Next != nil {
		if i, ok := index[errTk.Next]; ok && i > 0 && tks[i-1].Next == errTk.Next {
			errTk.Prev = tks[i-1]
		}
	}

	for tk := errTk; tk != nil; tk = tk.Prev {
		head = tk

		prev := tk.Prev
		if !inserted(prev) {
			continue
		}

		i, ok := index[tk]

		switch {
		case !ok:
		case i == 0:
			tk.Prev = before
		case tks[i-1].Next == tk:
			tk.Prev = tks[i-1]
		}
	}

	// The snippet shows the tokens from the start of the walk back on. So
	// the links forward from there take the same repair as the links from
	// the token of the error.
	for tk := head; tk != nil; tk = tk.Next {
		next := tk.Next
		if !inserted(next) {
			continue
		}

		i, ok := index[tk]
		if !ok {
			continue
		}

		switch {
		case i+1 == len(tks):
			tk.Next = after
		case tks[i+1].Prev == tk:
			tk.Next = tks[i+1]
		}
	}
}
