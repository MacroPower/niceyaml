package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// countBlockHeaders returns tks, the tokens of go-yaml's lexer, with the
// offsets around the header of each block scalar counted from the
// Origins of the tokens. It counts the column of a comment on the header
// line from those Origins too, and it places the text of each block
// scalar on its line and column.
//
// The lexer moves past the "|" or the ">" of a header without counting it
// in the offset. So it gives each token after the header an offset one
// too low. For "a: |\n  x\nb: 1", the lexer gives the key b the offset 9,
// but the b is the tenth rune of the input. A comment on the header line,
// as in "a: | # c", moves the offsets the other way. The lexer counts the
// Origin of the header a second time before the comment. So it gives the
// comment and each later token an offset too high by the bytes of that
// Origin. It also adds the header to the column of the comment. So it can
// give the comment a column too high, such as 7 for the comment of
// "a: | # c". CountBlockHeaders gives the comment the column of the header
// and the runes from the header to the "#", which is 6 there.
//
// The lexer places the text of a block scalar by counting back from the
// end of the scalar by the runes of its value. The value leaves out the
// indents and keeps the line breaks that chomping drops, so that count
// lands on another rune. CountBlockHeaders gives the text the offset of
// its first rune that is not a blank or a line break, as the scanner of
// internal/yamlscan does. The Origins of the header, of the comment on its
// line, and of the text join to the input. So the offset of the text is
// the offset of the header and the runes from the header to that rune.
// A block scalar without text keeps the offset of the token after it,
// which the lexer already gives it.
//
// The lexer also numbers the column of the text by a search for its value
// in its Origin. The search fails for text of several lines, for folded
// text, and for text that a CRLF ends, so the lexer gives such text the
// column 0 when a token follows the scalar. Under an indentation
// indicator, the lexer numbers the column from the first rune of the
// value, which can be an indent. It numbers the line back from the end of
// the scalar by the line breaks of the value. So it gives text that a
// document marker ends the line of that marker. When the scalar ends the
// input, the lexer counts the line and the column back from the end of
// the input. So it gives the text of "a: |\n  x\n  y\n" the third line
// and the column 4. CountBlockHeaders numbers the line and the column of
// that same first rune from the position of the header, as [blockLines]
// counts them.
//
// CountBlockHeaders reads the Origin of each header as the lexer writes
// it, so it runs before any pass that changes an Origin.
func countBlockHeaders(tks token.Tokens) token.Tokens {
	// The move of the offset of each later token.
	shift := 0

	for i := 0; i < len(tks); i++ {
		tk := tks[i]
		tk.Position.Offset += shift

		if !blockHeader(tk) {
			continue
		}

		header := tk.Position.Offset
		// The runes of the input from the "|" or the ">" up to the next
		// token.
		origin := strings.TrimLeft(tk.Origin, " \t\r\n")
		runes := utf8.RuneCountInString(origin)
		line, column := blockLines(tk.Position.Line, tk.Position.Column, origin)
		shift++

		if i+1 < len(tks) && tks[i+1].Type == token.CommentType {
			i++
			shift -= len(tk.Origin)
			tks[i].Position.Offset = header + runes
			tks[i].Position.Column = tk.Position.Column + runes
			runes += utf8.RuneCountInString(tks[i].Origin)
			line, column = blockLines(line, column, tks[i].Origin)
		}

		if i+1 >= len(tks) || tks[i+1].Type != token.StringType {
			continue
		}

		text := tks[i+1]
		trimmed := strings.TrimLeft(text.Origin, " \t\r\n")

		if trimmed == "" {
			continue
		}

		i++
		indent := text.Origin[:len(text.Origin)-len(trimmed)]
		text.Position.Offset = header + runes + utf8.RuneCountInString(indent)
		text.Position.Line, text.Position.Column = blockLines(line, column, indent)
	}

	return tks
}

// blockLines returns the line and the column after s, for s that starts
// at line and column. A "\n", a "\r\n", and a bare "\r" in s each move to
// column 1 of the next line, and any other rune moves one column to the
// right.
//
// BlockLines counts the lines of each Origin on its own, as go-yaml's
// lexer counts them. So a "\r" that ends the Origin of a comment and a
// "\n" that starts the next Origin count as two lines. [countBreaksOnce]
// then counts that CRLF once in the line of the text.
func blockLines(line, column int, s string) (int, int) {
	cr := false

	for _, r := range s {
		switch {
		case r == '\n' && cr:
			// The "\r" before it moved to the next line.
		case r == '\n', r == '\r':
			line, column = line+1, 1
		default:
			column++
		}

		cr = r == '\r'
	}

	return line, column
}
