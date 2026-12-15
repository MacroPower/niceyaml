package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// countBlankTabs returns tks, the tokens of go-yaml's lexer for src after
// the other passes of [tokenize], with each tab in the blanks before a
// token counted in the columns.
//
// The lexer moves through such a tab without counting a column for it
// when the tab stands past the column that it keeps from the last mapping
// key, "-", or "?". It still counts the tab in the offset. So it gives
// the token after the tab, and each later token on its line, a column one
// too low for each such tab. For "k:\ta # c", the lexer puts the scalar a
// at column 3 and the comment at column 5. CountBlankTabs puts them at
// columns 4 and 6, as the scanner of internal/yamlscan does. It counts a
// tab that opens a line before a flow collection in the same way, as in
// "\t[a]".
//
// CountBlankTabs moves only a token on a line that holds a tab. Before
// the first token that it moves on a line, it keeps the column of a
// token when src holds the text of the token there. The lowest column of
// a token moves it as far as the last token that the pass moved on the
// line. A column fits the token when it is the lowest column or higher,
// when src holds the first line of the text of the Origin of the token
// there, and when the move does not exceed the tabs of the line before
// the column. The pass tries these columns in order:
//
//  1. The column that the offset of the token and the runes of src
//     before its line give. The offsets of the tokens count each rune of
//     src.
//  2. The first column that fits from the lowest column, through the
//     blanks of src. The lexer gives some tokens an offset that is too
//     high, such as a plain scalar before a space, and the pass places
//     those tokens here.
//
// When neither fits, the pass keeps the column of a token whose text src
// holds at that column. It moves each other token to its lowest column,
// so the columns of the line stay in order. CountBlankTabs counts the
// tabs of a line from the token before on the line, so its time grows
// with the length of src.
func countBlankTabs(src string, tks token.Tokens) token.Tokens {
	if !strings.Contains(src, "\t") {
		return tks
	}

	var (
		lines = newTabLines(src)
		// A second cursor over the same lines for the lexer columns of the
		// tokens, which do not decrease on a line. The lookups of a lexer
		// column then never move the cursor of lines back to the start of
		// the line.
		lexLines = *lines
		// The line of the last token, and the columns that the pass added
		// to the last token that it moved on that line.
		line, shift int
		// The offset in src of the start of the line that the pass counts
		// the tabs of, the offset up to which it counted them, and the
		// tabs from the start of that line to that offset.
		start, counted, tabs = -1, 0, 0
	)

	// TabsTo returns the tabs of the line that starts at from up to the
	// offset at in src.
	tabsTo := func(from, at int) int {
		if start != from || counted > at {
			start, counted, tabs = from, from, 0
		}

		tabs += strings.Count(src[counted:at], "\t")
		counted = at

		return tabs
	}

	for _, tk := range tks {
		n := tk.Position.Line
		if n != line {
			line, shift = n, 0
		}

		text := originLine(tk.Origin)
		if !lines.hasTab(n) || text == "" {
			continue
		}

		from, lineText, _ := lines.text(n)
		low := tk.Position.Column + shift

		lowAt, ok := lines.column(n, low)
		if !ok {
			continue
		}

		// After a tab that the lexer skips, the lexer column falls in the
		// blanks before the token. So when src holds the text at the lexer
		// column of a token before the first move on the line, the token
		// keeps its column.
		if shift == 0 && strings.HasPrefix(src[lowAt:], text) {
			continue
		}

		lowTabs := tabsTo(from, lowAt)
		column := 0

		if c := tk.Position.Offset - lines.runes[n-1]; c >= low {
			if at, ok := lines.column(n, c); ok && strings.HasPrefix(src[at:], text) &&
				tabsTo(from, at) >= c-tk.Position.Column {
				column = c
			}
		}

		// The blanks before the token in src stand between the lowest
		// column that it can move to and its place.
		if column == 0 {
			column = blanksColumn(src, text, tk.Position.Column, low, lowAt, from+len(lineText), lowTabs)
		}

		if column == 0 {
			column = low

			if at, ok := lexLines.column(n, tk.Position.Column); ok && strings.HasPrefix(src[at:], text) {
				column = tk.Position.Column
			}
		}

		if column > tk.Position.Column {
			shift = column - tk.Position.Column
			tk.Position.Column = column
		}
	}

	return tks
}

// blanksColumn returns the first column from c, the column of the offset
// at in src, where src holds text, the first line of the text of a token
// at the column from. Tabs counts the tabs of the line before at, and the
// move from from must not exceed the tabs before the column. BlanksColumn
// moves through the spaces and the tabs of src before end, the end of the
// line. It returns 0 when it reaches another rune or end first.
func blanksColumn(src, text string, from, c, at, end, tabs int) int {
	for ; at < end; c, at = c+1, at+1 {
		if strings.HasPrefix(src[at:], text) && tabs >= c-from {
			return c
		}

		switch src[at] {
		case '\t':
			tabs++
		case ' ':
		default:
			return 0
		}
	}

	return 0
}

// originLine returns the first line of the text of origin, the Origin of
// a token, without the blanks around it.
func originLine(origin string) string {
	text := strings.TrimLeft(origin, " \t\r\n")
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}

	return strings.TrimRight(text, " \t")
}
