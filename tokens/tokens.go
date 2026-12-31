package tokens

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/internal/reposition"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// Tokenize returns the token stream for the given YAML source. The tokens
// that the go-yaml parser reads have the types and values that the go-yaml
// lexer gives them, except where the lexer misreads YAML. Tokenize reads
// some of those constructs as YAML does, so a decode of the stream can
// differ from [github.com/goccy/go-yaml.Unmarshal] of the same text.
//
// Tokenize does not return an error. A token of [token.InvalidType] marks
// text that Tokenize refuses, such as a tab that indents a key, and its
// Error field holds the reason. A parse of the stream fails at that token.
// A "---" or "..." marker closes every flow collection that is still open.
// So an unclosed "[" does not change how later documents read.
//
// The go-yaml parser rejects some valid documents in this stream. Hand it
// the stream that [ForParser] returns.
//
// # Origins
//
// The Origins of the tokens join to the source without the byte order
// marks that Tokenize drops. Each byte of the source that is not valid
// UTF-8 becomes U+FFFD in the Origins. The whitespace between two tokens
// usually opens the Origin of the later token. One Origin holds both runes
// of a CRLF.
//
// Tokenize drops a UTF-8 byte order mark where YAML allows one. YAML
// allows a mark at the start of a line before the content of a document,
// and in front of a "---" or "..." marker.
//
// # Positions
//
// Every token's Line, Column, and Offset count from 1 and name the rune of
// the joined Origins where its text starts. The text of a token is its
// Origin without the whitespace around it. Columns and offsets count
// runes, and a CRLF is one line break. An invalid token also sits where
// its text starts, which can be before the rune at fault.
//
// A token without text, such as the empty content of a block scalar, sits
// where the next text starts. When text does not follow it, the token sits
// at the end of the last line.
//
// A source of whitespace alone gives one token that holds the whole text,
// at line 1, column 1. [IsPlaceholder] reports whether a token is that
// one.
func Tokenize(src string) token.Tokens {
	src, _ = bom.Drop(src)

	return yamlscan.Tokenize(src)
}

// IsPlaceholder reports whether tk is the token that [Tokenize] makes for
// a source of whitespace alone. The go-yaml parser reads that token as a
// string, but such a source does not hold a value. So a decoder that wants
// to agree with [github.com/goccy/go-yaml.Unmarshal] treats the token as
// empty.
func IsPlaceholder(tk *token.Token) bool {
	// Tokenize makes the placeholder as the only token of its stream. So a
	// token with a neighbor, such as the blank content of a block scalar,
	// is not one.
	if tk == nil || tk.Type != token.StringType || tk.Origin != tk.Value || tk.Prev != nil || tk.Next != nil {
		return false
	}

	return strings.Trim(tk.Origin, " \t\r\n") == ""
}

// ForParser returns clones of tks for the go-yaml parser to read. The
// parser rejects some valid documents in a stream from [Tokenize], such as
// one with a tab on a blank line above its first key. A clone can differ
// from its token in the whitespace of its Origin and in its position, so
// read both from tks.
//
// The parser relinks Next and Prev when it moves comment tokens, and the
// clones take that change in place of tks. The clones link to each other
// and not to any token outside the result. ForParser drops nil tokens.
//
// The parse of the clones gives the tree of the go-yaml parser, not the
// tree of [go.jacobcolvin.com/niceyaml.Source.File]. The go-yaml parser
// rejects some comments that Source.File accepts, such as the comment line
// in "? A\n# c\n: b".
func ForParser(tks token.Tokens) token.Tokens {
	result := make(token.Tokens, 0, len(tks))

	shaped := false

	// The last clone that is not a comment. A clone of whitespace alone
	// that follows a block scalar header, with only comments between them,
	// is the content of that scalar. Tokenize places it where the next text
	// starts. When that text is a comment, the parser attaches the comment
	// to the scalar, as if the two shared a line. So the clone moves to the
	// line after the header, where the go-yaml lexer places it. An invalid
	// token keeps its position, because the error of the parser names it.
	var lastBody *token.Token

	for _, clone := range clones(tks) {
		if !shaped && strings.Trim(clone.Origin, " \t\r\n") != "" {
			clone.Origin = bareLeadingLines(clone.Origin)
			shaped = true
		}

		if blockHeader(lastBody) && clone.Type != token.InvalidType && clone.Origin != "" &&
			strings.Trim(clone.Origin, " \t\r\n") == "" {
			placeAfter(clone, result[len(result)-1])
		}

		if clone.Type != token.CommentType {
			lastBody = clone
		}

		result.Add(clone)
	}

	// Clone copies Next and Prev, and Add rewires only the links between
	// clones, so sever the links that the ends keep to tokens outside tks.
	if len(result) > 0 {
		result[0].Prev = nil
		result[len(result)-1].Next = nil
	}

	return result
}

// clones returns a clone of each token of tks that is not nil, in order.
// Each clone is what [token.Token.Clone] makes: a copy of the token with a
// copy of its position. All the clones share one allocation, and all their
// positions share another, however many tokens tks holds.
func clones(tks token.Tokens) []*token.Token {
	n, positions := 0, 0

	for _, tk := range tks {
		if tk != nil {
			n++

			if tk.Position != nil {
				positions++
			}
		}
	}

	copies := make([]token.Token, n)
	posCopies := make([]token.Position, positions)
	out := make([]*token.Token, 0, n)

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		c := &copies[len(out)]
		*c = *tk

		if tk.Position != nil {
			posCopies[0] = *tk.Position
			c.Position = &posCopies[0]
			posCopies = posCopies[1:]
		}

		out = append(out, c)
	}

	return out
}

// blockHeader reports whether tk is the header of a literal or folded
// block scalar.
func blockHeader(tk *token.Token) bool {
	return tk != nil && (tk.Type == token.LiteralType || tk.Type == token.FoldedType)
}

// placeAfter moves tk to the rune that follows the text of prev. It counts
// from the rune that the position of prev names.
func placeAfter(tk, prev *token.Token) {
	if tk.Position == nil || prev.Position == nil {
		return
	}

	rest := strings.TrimLeft(prev.Origin, " \t\r\n")

	tk.Position.Line, tk.Position.Column = lineend.Advance(prev.Position.Line, prev.Position.Column, rest)
	tk.Position.Offset = prev.Position.Offset + utf8.RuneCountInString(rest)
}

// bareLeadingLines returns origin with each blank line in front of its
// text cut down to its line break. It keeps the indentation of the line
// that the text starts on. An Origin that does not hold text comes back as
// it is.
//
// The go-yaml parser trims spaces and line breaks from the start of a
// key's Origin. It rejects the key when a line break remains. So a tab on
// a blank line in front of the first key makes it reject valid YAML.
func bareLeadingLines(origin string) string {
	text := strings.TrimLeft(origin, " \t\r\n")
	if text == "" {
		return origin
	}

	lead := origin[:len(origin)-len(text)]
	cut := strings.LastIndexAny(lead, "\r\n") + 1

	breaks := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return r
		}

		return -1
	}, lead[:cut])

	return breaks + lead[cut:] + text
}

// TrimLineEnding returns s without its trailing line ending: "\n", "\r\n",
// or a bare "\r".
func TrimLineEnding(s string) string {
	return lineend.Trim(s)
}

// ResetPositions clones tks and shifts the positions of the clones, so a
// stream cut from a longer one counts its lines from 1. Such a stream can
// hold the tokens of one document from
// [go.jacobcolvin.com/niceyaml.Node.Tokens]. Each clone has the Line,
// Column, and Offset that [Tokenize] gives it in the text that the Origins
// of tks join to. A whole stream from Tokenize comes back as clones with
// the same positions.
//
// The clones link to each other through Next and Prev and not to any token
// outside the result, so the stream stands alone. Tokens with nil
// positions come back as clones with nil positions, and ResetPositions
// drops nil tokens.
func ResetPositions(tks token.Tokens) token.Tokens {
	if len(tks) == 0 {
		return tks
	}

	return reposition.Reset(clones(tks))
}
