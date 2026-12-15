package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// countBlockHeaders returns tks, the tokens of go-yaml's lexer, with the
// offsets around the header of each block scalar counted from the
// Origins of the tokens. It counts the column of a comment on the header
// line from those Origins too.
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
		runes := utf8.RuneCountInString(strings.TrimLeft(tk.Origin, " \t\r\n"))
		shift++

		if i+1 < len(tks) && tks[i+1].Type == token.CommentType {
			i++
			shift -= len(tk.Origin)
			tks[i].Position.Offset = header + runes
			tks[i].Position.Column = tk.Position.Column + runes
			runes += utf8.RuneCountInString(tks[i].Origin)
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
		lead := utf8.RuneCountInString(text.Origin[:len(text.Origin)-len(trimmed)])
		text.Position.Offset = header + runes + lead
	}

	return tks
}
