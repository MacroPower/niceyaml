package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// keepPlainTabs returns tks, the tokens of go-yaml's lexer, with each tab
// inside the text of a plain scalar kept in its value.
//
// The lexer puts such a tab in the Origin of the scalar but not in its
// value. So it reads "k: a\tb" as {k: "ab"}, and "k: 1\t2" as {k: 12}.
// YAML keeps the tab, as the scanner of internal/yamlscan does.
//
// KeepPlainTabs folds the Origin of each plain scalar with a tab in it,
// as YAML folds a plain scalar. The fold without the tabs must give the
// value of the lexer. The token then takes the fold with the tabs as its
// value, along with the type that go-yaml gives that value. So the
// scalars above read as "a\tb" and "1\t2". Other tokens keep their
// values, such as the text of a block scalar and the name of an anchor or
// an alias. The words of a directive keep their values too.
func keepPlainTabs(tks token.Tokens) token.Tokens {
	// The line of the last directive. The tokens after a directive on its
	// line are its words.
	directiveLine := -1

	for _, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		if tk.Position.Line == directiveLine || !plainScalar(tk) || !strings.Contains(tk.Origin, "\t") {
			continue
		}

		if foldPlain(strings.ReplaceAll(tk.Origin, "\t", "")) != tk.Value {
			continue
		}

		value := foldPlain(tk.Origin)
		if value == tk.Value {
			continue
		}

		typed := token.New(value, tk.Origin, tk.Position)
		tk.Type = typed.Type
		tk.CharacterType = typed.CharacterType
		tk.Indicator = typed.Indicator
		tk.Value = value
	}

	return tks
}

// plainScalar reports whether the lexer reads tk as a plain scalar. The
// lexer also gives plain scalar types to the text of a block scalar and
// to the name of an anchor or an alias. PlainScalar leaves those out. The
// lexer links the text of a block scalar to the comment after its header,
// so plainScalar looks past comments for the header.
func plainScalar(tk *token.Token) bool {
	switch tk.Type {
	case token.StringType, token.NullType, token.BoolType, token.IntegerType,
		token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType,
		token.FloatType, token.InfinityType, token.NanType, token.MergeKeyType:
	default:
		return false
	}

	prev := tk.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}

	if prev == nil {
		return true
	}

	switch prev.Type {
	case token.LiteralType, token.FoldedType, token.AnchorType, token.AliasType:
		return false
	default:
		return true
	}
}

// foldPlain returns the value of a plain scalar from its Origin. It drops
// the blanks around the text of each line. It also drops each empty line
// before the first line of text or after the last. A single line break
// between two lines of text folds to a space. Each empty line between
// them stands for a "\n". A "\r\n", a "\r", and a "\n" each end a line.
func foldPlain(origin string) string {
	origin = strings.ReplaceAll(origin, "\r\n", "\n")
	origin = strings.ReplaceAll(origin, "\r", "\n")

	var (
		sb strings.Builder
		// The empty lines since the last line of text.
		empty int
		// Whether a line of text came before.
		text bool
	)

	for line := range strings.SplitSeq(origin, "\n") {
		line = strings.Trim(line, " \t")
		if line == "" {
			empty++

			continue
		}

		if text {
			if empty == 0 {
				sb.WriteByte(' ')
			} else {
				sb.WriteString(strings.Repeat("\n", empty))
			}
		}

		sb.WriteString(line)

		text, empty = true, 0
	}

	return sb.String()
}

// plainScalars returns each plain scalar of tks, the tokens of go-yaml's
// lexer, outside the lines of directives. The passes of [tokenize] change
// the types of some tokens, so [countPlainTabs] reads the scalars of the
// lexer from plainScalars.
func plainScalars(tks token.Tokens) map[*token.Token]bool {
	scalars := map[*token.Token]bool{}
	directiveLine := -1

	for _, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		if tk.Position.Line != directiveLine && plainScalar(tk) {
			scalars[tk] = true
		}
	}

	return scalars
}

// countPlainTabs returns tks, the tokens of go-yaml's lexer for src, with
// each tab inside the text of a plain scalar counted in the positions.
// Scalars holds the plain scalars that [plainScalars] returns for the
// tokens of the lexer.
//
// The lexer counts a column for such a tab only when the tab stands at or
// before the column that the lexer keeps from the last mapping key, "-",
// or "?" before the tab. It skips the column of each other such tab, but
// it counts the tab in the offset and in the indent of the line. It places
// the scalar by the runes that it counts. So it gives the scalar an offset
// one too high for each skipped tab on its first line, and it adds those
// tabs to the IndentNum of the scalar. It gives each later token on the
// last line of the scalar a column one too low for each skipped tab of the
// scalar on that line. It adds those tabs to the IndentNum of the token
// too. The tabs that follow the text on a line count too, such as the tab
// of "[a\t, b]". For "[a\tb, c\td]", the lexer gives the scalar c\td the
// offset 8 and the column 6. CountPlainTabs gives it the offset 7 and the
// column 7, as the scanner of internal/yamlscan does. The skipped tabs
// that open a later line of the scalar count in the columns. They stay in
// the IndentNum, because the scanner counts them in the indent of that
// line. In "a:\n  b: c\nd\t: e\n", the lexer counts the column of the tab
// after d, so countPlainTabs leaves the tokens as the lexer reads them.
//
// Along a line, the columns of the lexer grow, so the lexer skips the
// last tabs of the line from some tab on. CountPlainTabs finds the tabs
// in src, because the lexer leaves the blanks that end a line of the
// scalar out of its Origin. It takes the count of the skipped tabs on the
// first line of the scalar from the offset of the lexer, which counts
// them. It takes the count on the last line from the IndentNum of the
// next token on that line. It finds the scalar at its line and column,
// past the blanks there. The lexer does not count a column for a tab
// between two tokens either. So the column of a scalar after such a tab
// names a blank before its text, as in "k:\ta\tb". CountPlainTabs leaves
// a scalar as the lexer reads it when the text of src there differs from
// the Origin. It also leaves the scalar when the count of its last line
// falls outside the tabs of that line. It reads only the scalars whose
// first or last line holds a tab. It finds each scalar from the one
// before it on its line, so its time grows with the length of src.
func countPlainTabs(src string, tks token.Tokens, scalars map[*token.Token]bool) token.Tokens {
	if !strings.Contains(src, "\t") {
		return tks
	}

	var (
		lines = newTabLines(src)
		// The line of the last token, and the columns and the indents
		// that the lexer misses before the token on that line.
		line, columns, indents int
	)

	for i, tk := range tks {
		if tk.Position.Line != line {
			line, columns, indents = tk.Position.Line, 0, 0
		}

		tk.Position.Column += columns
		tk.Position.IndentNum -= indents

		if !scalars[tk] {
			continue
		}

		var next *token.Token

		if i+1 < len(tks) {
			next = tks[i+1]
		}

		tabs, ok := plainTabsIn(lines, tk, next)
		if !ok {
			continue
		}

		tk.Position.Offset -= tabs.first
		tk.Position.IndentNum -= tabs.first

		if tabs.lines > 0 {
			line, columns, indents = tk.Position.Line+tabs.lines, 0, 0
		}

		columns += tabs.columns
		indents += tabs.indents
	}

	return tks
}

// scalarTabs counts the tabs of a plain scalar that go-yaml's lexer
// skips in the columns. [countPlainTabs] reads it.
type scalarTabs struct {
	// The skipped tabs on the first line of the scalar.
	first int
	// The line breaks before the last line of text of the scalar.
	lines int
	// The skipped tabs of the scalar on its last line of text.
	columns int
	// The skipped tabs of the scalar on its last line of text after the
	// first rune of text on that line.
	indents int
}

// tabLines finds the lines of a source and the places of its columns for
// [countPlainTabs]. Create instances with [newTabLines].
type tabLines struct {
	srcLines
	// Whether each line of the source, counted from zero, holds a tab.
	tabs []bool
	// The runes of the source before each line, counted from zero.
	runes []int
	// The line and the column of the last place that column found, both
	// counted from one, and the offset of that place in its line.
	lastLine, lastColumn, lastOffset int
}

// newTabLines creates a new [tabLines] for src.
func newTabLines(src string) *tabLines {
	l := &tabLines{src: src}
	l.cut()

	l.tabs = make([]bool, len(l.starts))
	l.runes = make([]int, len(l.starts))

	for n := range l.tabs {
		_, text, _ := l.text(n + 1)
		l.tabs[n] = strings.Contains(text, "\t")

		if n > 0 {
			l.runes[n] = l.runes[n-1] + utf8.RuneCountInString(src[l.starts[n-1]:l.starts[n]])
		}
	}

	return l
}

// hasTab reports whether line n of the source, counted from one, holds a
// tab.
func (l *tabLines) hasTab(n int) bool {
	return n >= 1 && n <= len(l.tabs) && l.tabs[n-1]
}

// column returns the offset in the source of the rune at column c of line
// n, both counted from one, as [srcLines.column] does. It counts the runes
// from the last place that it found when that place stands on line n at
// column c or before. So a pass that finds the places of a line in order
// reads each rune of the line once.
func (l *tabLines) column(n, c int) (int, bool) {
	from, text, ok := l.text(n)
	if !ok || c < 1 {
		return 0, false
	}

	start, runes := 0, c-1
	if l.lastLine == n && l.lastColumn <= c {
		start, runes = l.lastOffset, c-l.lastColumn
	}

	size, ok := runesLen(text[start:], runes)
	if !ok || start+size >= len(text) {
		return 0, false
	}

	l.lastLine, l.lastColumn, l.lastOffset = n, c, start+size

	return from + start + size, true
}

// plainTabsIn returns the tabs of tk, a plain scalar, in the source of
// lines that the lexer skips in the columns. Next is the token after tk,
// or nil. PlainTabsIn counts the blanks after the text of each line of
// the scalar in the source. It reports false in these cases:
//   - Neither the first line nor the last line of the scalar holds a tab.
//   - The text of the source differs from the Origin of tk.
//   - The lexer offset of tk falls short of the place of its text.
//   - The count of the last line falls outside the tabs of that line.
func plainTabsIn(lines *tabLines, tk, next *token.Token) (scalarTabs, bool) {
	origin := strings.TrimLeft(tk.Origin, " \t\r\n")
	origin = strings.ReplaceAll(origin, "\r\n", "\n")
	texts := strings.Split(strings.ReplaceAll(origin, "\r", "\n"), "\n")

	last := len(texts) - 1
	for last > 0 && strings.Trim(texts[last], " \t") == "" {
		last--
	}

	if !lines.hasTab(tk.Position.Line) && !lines.hasTab(tk.Position.Line+last) {
		return scalarTabs{}, false
	}

	at, ok := lines.column(tk.Position.Line, tk.Position.Column)
	if !ok {
		return scalarTabs{}, false
	}

	// The column of the lexer can name the blanks before the text, after
	// a tab that it does not count.
	from := blanksEnd(lines.src, at)

	start, text, _ := lines.text(tk.Position.Line)

	tabs, ok := lineTabs(text[from-start:], texts[0])
	if !ok {
		return scalarTabs{}, false
	}

	// The offset of the lexer counts the skipped tabs, but the column
	// does not. The blanks after the column are one byte each. The lexer
	// also counts the spaces that end the first line of a scalar in both.
	// So where uncountLineEndBlanks leaves a scalar as the lexer reads it,
	// the offset can exceed the tabs of the line. The lexer then skips
	// each tab of the line.
	offset := lines.runes[tk.Position.Line-1] + tk.Position.Column + from - at

	first := min(tk.Position.Offset-offset, tabs)
	if first < 0 {
		return scalarTabs{}, false
	}

	skipped := scalarTabs{first: first, columns: first, indents: first}
	if last == 0 {
		return skipped, true
	}

	skipped.lines, skipped.columns, skipped.indents = last, 0, 0

	// Only the tokens after the scalar on its last line need the count of
	// that line.
	if next == nil || next.Position.Line != tk.Position.Line+last {
		return skipped, true
	}

	_, text, ok = lines.text(tk.Position.Line + last)
	if !ok {
		return scalarTabs{}, false
	}

	tabs, ok = lineTabs(text, texts[last])
	if !ok {
		return scalarTabs{}, false
	}

	trimmed := strings.TrimLeft(text, " \t")
	inner, _ := lineTabs(trimmed, strings.TrimLeft(texts[last], " \t"))

	// The IndentNum of the lexer counts the spaces that open the line and
	// each skipped tab before the token.
	columns := next.Position.IndentNum - strings.Count(text[:len(text)-len(trimmed)], " ")
	if columns < 0 || columns > tabs {
		return scalarTabs{}, false
	}

	skipped.columns, skipped.indents = columns, min(columns, inner)

	return skipped, true
}

// lineTabs returns the tabs of the text of a line of a plain scalar, from
// the Origin of the scalar, and of the blanks after it on that line of
// src. Line holds the rest of the line of src from the start of the text.
// LineTabs reports false when line does not start with the text.
func lineTabs(line, text string) (int, bool) {
	text = strings.TrimRight(text, " \t")
	if !strings.HasPrefix(line, text) {
		return 0, false
	}

	end := len(text) + len(line[len(text):]) - len(strings.TrimLeft(line[len(text):], " \t"))

	return strings.Count(line[:end], "\t"), true
}
