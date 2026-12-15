package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// uncountLineEndBlanks returns tks, the tokens of go-yaml's lexer for src,
// with each plain scalar placed at its first rune when blanks end the
// first line of its text. Scalars holds the plain scalars that
// [plainScalars] returns for the tokens of the lexer.
//
// When the text of a plain scalar reaches a line break, the lexer places
// the scalar back from the line break by the runes of its text. It leaves
// out the blanks between the text and the line break, but it counts each
// space among them in the column and the offset. It counts each tab among
// them in the offset, and in the column too when it counts the column of
// the tab, as [countPlainTabs] describes. So it gives the scalar a column
// and an offset one too high for each space and each counted tab. For
// "k: a \nz: 1", it places the scalar a at the column 5 and the offset 5.
// UncountLineEndBlanks places it at the column 4 and the offset 4, as the
// scanner of internal/yamlscan does. It leaves each tab whose column the
// lexer skips in the offset, so countPlainTabs counts that tab with the
// other skipped tabs of the line.
//
// Along a line, the lexer skips the columns of the last tabs from some tab
// on. The blanks that end the line hold its last tabs. The lexer offset
// exceeds the column by the skipped tabs of the line, so
// uncountLineEndBlanks counts them from that excess. It leaves a scalar
// as the lexer reads it in three cases. In the first, another token, such
// as a ":", a ",", or a comment, follows the scalar on its line, so the
// text of the scalar ends before the line break. In the second, the text
// of the first line of its Origin does not end the text of its line in
// src. In the third, the lexer offset falls short of its column.
func uncountLineEndBlanks(src string, tks token.Tokens, scalars map[*token.Token]bool) token.Tokens {
	var (
		lines = &srcLines{src: src}
		// The runes before each line, built when a tab ends a line of
		// text.
		runes *tabLines
	)

	for i, tk := range tks {
		if !scalars[tk] {
			continue
		}

		n := tk.Position.Line

		// A token after the scalar on its line, such as a ":", a ",", or
		// a comment, ends the text of the scalar before the line break.
		if i+1 < len(tks) && tks[i+1].Position.Line <= n {
			continue
		}

		_, text, ok := lines.text(n)
		// The last line of src has no line break, and the lexer places a
		// scalar that ends it by the runes of its buffer.
		if !ok || n >= len(lines.starts) {
			continue
		}

		first := strings.TrimLeft(tk.Origin, " \t\r\n")
		if i := strings.IndexAny(first, "\r\n"); i >= 0 {
			first = first[:i]
		}

		first = strings.TrimRight(first, " \t")

		trimmed := strings.TrimRight(text, " \t")
		if first == "" || len(trimmed) == len(text) || !strings.HasSuffix(trimmed, first) {
			continue
		}

		blanks := text[len(trimmed):]

		skipped := 0
		if tabs := strings.Count(blanks, "\t"); tabs > 0 {
			if runes == nil {
				runes = newTabLines(src)
			}

			all := tk.Position.Offset - tk.Position.Column - runes.runes[n-1]
			if all < 0 {
				continue
			}

			skipped = min(tabs, all)
		}

		tk.Position.Column -= len(blanks) - skipped
		tk.Position.Offset -= len(blanks) - skipped
	}

	return tks
}
