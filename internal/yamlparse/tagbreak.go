package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// dropTagBreaks returns tks, the tokens of go-yaml's lexer, with each line
// break that the lexer writes twice left out of the Origin of the tag
// that ends with it.
//
// The lexer ends a tag at a line break and writes that line break into
// the Origin of the tag. It then reads the same line break again, and it
// writes it at the start of the Origin of the token after the tag. So
// for "k: !!str\n  a", the tag holds " !!str\n" and the scalar holds
// "\n  a". The text that the Origins join to then holds one more line
// than src. The formatter of internal/yamldecode writes the text of a
// node from those Origins. The snippet of an error counts the line breaks
// of the Origins to number its lines.
//
// The token after the tag holds the line break only when its Origin keeps
// the text before the token. The Origin of a "?" or a ":" holds only that
// indicator, and the line break then stands in the tag alone. So
// dropTagBreaks leaves the line break out of the tag only when the Origin
// of the next token starts with it. The Origin of the tag then ends before
// the line break, as for a tag that a space ends. The tokens of
// internal/yamlscan hold each line break once.
func dropTagBreaks(tks token.Tokens) token.Tokens {
	for _, tk := range tks {
		if tk.Type != token.TagType || tk.Next == nil {
			continue
		}

		// The lexer ends a tag at its first line break. So the Origin of
		// a tag holds one at most, such as the "\r" of a "\r\n".
		text := strings.TrimSuffix(strings.TrimSuffix(tk.Origin, "\n"), "\r")
		if text != tk.Origin && strings.HasPrefix(tk.Next.Origin, tk.Origin[len(text):]) {
			tk.Origin = text
		}
	}

	return tks
}

// countTagRunes returns tks, the tokens of go-yaml's lexer, with each
// tag counted in full in the offsets and the columns of the later tokens.
//
// The lexer counts one rune fewer than each tag holds. So it gives each
// token after a tag an offset one too low, and one more too low for each
// later tag. It also gives each later token on the line of the tag a
// column one too low. For "a: !!str x\nb: 1", the lexer gives the scalar
// x the offset 9 and the column 9. The x is the tenth rune of the input,
// though. The lexer gives the key b the offset 11. A tag that a line
// break ends lowers the offsets of the tokens after it too. The lexer
// counts the columns of the next line in full.
func countTagRunes(tks token.Tokens) token.Tokens {
	var (
		tags int
		// The tags before the token on its line, and that line.
		lineTags, line int
	)

	for _, tk := range tks {
		if tk.Position.Line != line {
			line, lineTags = tk.Position.Line, 0
		}

		tk.Position.Offset += tags
		tk.Position.Column += lineTags

		if tk.Type == token.TagType {
			tags++
			lineTags++
		}
	}

	return tks
}
