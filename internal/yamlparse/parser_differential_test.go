package yamlparse_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// outcome holds what a parse returns, or the value of its panic.
type outcome struct {
	file  *ast.File
	err   error
	panic any
}

// parseOf runs parse on src and returns its outcome.
func parseOf(parse func(src string) (*ast.File, error), src string) outcome {
	var out outcome

	func() {
		defer func() {
			if p := recover(); p != nil {
				out = outcome{panic: p}
			}
		}()

		out.file, out.err = parse(src)
	}()

	return out
}

// summary is a short form of an outcome for the report of a test that
// finds two outcomes apart.
type summary struct {
	Panic string
	Err   string
	Docs  []string
	// The path of each node of the documents, in the order of a walk.
	Paths []string
	// The text of each tag of the documents that has a %TAG directive, in
	// the order of a walk.
	Directives []string
	// The text of the foot comment of each flow collection of the
	// documents, in the order of a walk. The text of a document leaves
	// those comments out.
	FlowFeet []string
}

// pathCollector collects the path of each node that a walk visits, the
// text of each tag with a %TAG directive, and the text of the foot comment
// of each flow collection.
type pathCollector struct {
	paths      *[]string
	directives *[]string
	flowFeet   *[]string
}

// Visit implements [ast.Visitor]. A walk visits the nil body of an
// empty document too.
func (c pathCollector) Visit(n ast.Node) ast.Visitor {
	if n == nil || reflect.ValueOf(n).IsNil() {
		return nil
	}

	*c.paths = append(*c.paths, n.GetPath())

	switch nn := n.(type) {
	case *ast.TagNode:
		if nn.Directive != nil {
			*c.directives = append(*c.directives, nn.Start.Value)
		}

	case *ast.MappingNode:
		if nn.IsFlowStyle && nn.FootComment != nil {
			*c.flowFeet = append(*c.flowFeet, nn.FootComment.String())
		}

	case *ast.SequenceNode:
		if nn.IsFlowStyle && nn.FootComment != nil {
			*c.flowFeet = append(*c.flowFeet, nn.FootComment.String())
		}
	}

	return c
}

// lexRepaired returns the tokens of go-yaml's lexer for src as
// [yamlparse.ParseBytes] reads them. It reads the runes that the lexer
// skips after a double-quoted scalar. It writes the line break that ends
// a tag once, and it reads each CRLF that ends a comment or that stands
// in a quoted scalar as one line break. It counts the "#" of each comment
// and each rune of each tag in the positions. For some tabs in a
// double-quoted scalar, the lexer skips a rune after the scalar without
// reading it. So lexRepaired lexes src again with a space after such a
// scalar for each skipped rune past the blanks after the closing quote,
// until the lexer skips only blanks. It then takes the spaces out of the
// positions of the later tokens. It counts the line breaks that the
// lexer skips before a blank line instead, as skippedLines counts them.
// The lexer writes the line break after a tag into the Origin of the
// tag and again at the start of the Origin of the token after the tag.
// For a comment that a CRLF ends, and for each CRLF in a quoted scalar,
// the lexer counts a line for the "\r" and one more for the "\n". It counts
// those lines in the line of an error at a fault inside a quoted scalar
// too. After a "\\" that escapes a CRLF in a double-quoted scalar, it
// numbers the columns of the next line two too high, and one too high
// after a "\\" before a "\r" alone. It leaves the "#" of each comment
// out of the offsets of the later tokens, apart from a comment on the
// header line of a block scalar. It miscounts the offsets around each
// block scalar, as blockOffsets describes. LexRepaired repairs those
// offsets first, because blockOffsets reads the Origins of the lexer. It
// counts one rune fewer than each tag holds, in the offsets of the later
// tokens and in the columns of the later tokens on the line of the tag.
// LexRepaired counts the tags last, as ParseBytes does, so quoteCRLFs
// reads the columns of the lexer. The lexer also drops each tab inside the
// text of a plain scalar from its value, so lexRepaired puts those tabs
// back, as plainTabs describes. The lexer skips the column of most such
// tabs, so lexRepaired counts the skipped tabs in the positions first, as
// plainTabPositions describes. Before that, it takes the blanks that end
// the first line of the text of a plain scalar out of the position of the
// scalar, as lineEndBlanks describes. The lexer skips the column of a tab
// before a token too. So lexRepaired then counts those tabs in the
// columns, as blankTabColumns describes. Without the repairs, the tokens
// of the two parses differ after each such tag, comment, scalar, and tab,
// and the errors of the two parses differ in turn. So the stock parses of
// the lexer tokens read these tokens, as go-yaml's ParseBytes reads the
// tokens of the lexer. TestParseBytes_TagLineBreakOnce,
// TestParseBytes_CommentCRLF, TestParseBytes_QuoteCRLF,
// TestParseBytes_QuoteTabSkippedRunes, TestParseBytes_CommentOffset,
// TestParseBytes_BlockScalarOffset, TestParseBytes_TagOffset,
// TestParseBytes_PlainScalarTabPosition,
// TestParseBytes_PlainScalarLineEndBlanks, and
// TestParseBytes_BlankTabPosition record the tokens of the copy and of
// go-yaml.
func lexRepaired(src string) token.Tokens {
	// The offset of each run of spaces in the input, and its length.
	var pads [][2]int

	for {
		tks, pad := lexPadded(padInput(src, pads), pads)
		if pad[1] == 0 {
			return blankTabColumns(src, plainTabs(plainTabPositions(src, lineEndBlanks(src, tks))))
		}

		pads = append(pads, pad)
	}
}

// padInput returns src with a run of spaces at the offset of each of
// pads. The offsets count the spaces of the runs before them.
func padInput(src string, pads [][2]int) string {
	for _, pad := range pads {
		src = src[:pad[0]] + strings.Repeat(" ", pad[1]) + src[pad[0]:]
	}

	return src
}

// lexPadded returns the tokens of go-yaml's lexer for src with the
// repairs of lexRepaired. Src holds the spaces of pads. The lexer can
// skip runes after a double-quoted scalar that no pad follows. LexPadded
// then returns the offset after that scalar and the count of the runes,
// and no tokens.
func lexPadded(src string, pads [][2]int) (token.Tokens, [2]int) {
	tks := blockOffsets(lexer.Tokenize(src))
	lines := strings.SplitAfter(src, "\n")
	extra, comments := 0, 0
	// The offset in src after the last double-quoted scalar that
	// quoteCRLFs found in src.
	after := 0
	// The scalars that the lexer skips runes after, with the line of each
	// scalar, the spaces of its pad, and the columns too many that the
	// lexer counts after it on that line.
	padded := map[*token.Token][3]int{}
	// The count of the pads that the lexer skipped.
	skipped := 0
	// The line where the lexer numbers the columns too high, and the
	// count of the columns too many.
	shiftLine, shift := 0, 0

	for _, tk := range tks {
		tk.Position.Line -= extra
		tk.Position.Offset += comments

		if tk.Type == token.InvalidType {
			count := faultCRLFs(tk, src)
			tk.Position.Line -= count.crlfs
			extra += count.crlfs

			if count.shift > 0 {
				shiftLine, shift = tk.Position.Line, count.shift
			}
		}

		if tk.Position.Line == shiftLine {
			tk.Position.Column -= shift
		}

		header := tk.Prev != nil &&
			(tk.Prev.Type == token.LiteralType || tk.Prev.Type == token.FoldedType)
		if tk.Type == token.CommentType && !header {
			comments++
		}

		switch {
		case tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType:
			count := quoteCRLFs(tk, src, after)
			if count.shift > 0 {
				shiftLine, shift = tk.Position.Line+count.lines-count.crlfs, count.shift
			}

			if count.end >= 0 {
				after = count.end
			}

			if count.skip > 0 {
				if breaks := skippedLines(src[count.end:], count.skip, tk.Next); breaks > 0 {
					count.crlfs -= breaks
				} else {
					// The lexer skips the blanks after the closing quote,
					// and the pad holds a space for each skipped rune past
					// them.
					pad := [2]int{count.end, count.skip}
					for pad[1] > 0 && (src[pad[0]] == ' ' || src[pad[0]] == '\t') {
						pad = [2]int{pad[0] + 1, pad[1] - 1}
					}

					next := [2]int{}
					if skipped < len(pads) {
						next = pads[skipped]
					}

					switch {
					case next[1] > 0 && next[0] >= count.end && next[0]-count.end+next[1] == count.skip:
						pad = next
						skipped++

					case pad[1] > 0:
						return nil, pad
					}

					end := count.end
					line := 1 + strings.Count(src[:end], "\n") +
						strings.Count(src[:end], "\r") - strings.Count(src[:end], "\r\n")
					padded[tk] = [3]int{line, pad[1], count.lineSkip - count.skip + pad[1]}
				}
			}

			extra += count.crlfs

		case tk.Type == token.TagType && tk.Next != nil:
			text := strings.TrimSuffix(strings.TrimSuffix(tk.Origin, "\n"), "\r")
			if text != tk.Origin && strings.HasPrefix(tk.Next.Origin, tk.Origin[len(text):]) {
				tk.Origin = text
			}

		case tk.Type == token.CommentType && strings.HasSuffix(tk.Origin, "\r"):
			if tk.Next != nil && strings.HasPrefix(tk.Next.Origin, "\n") {
				tk.Next.Origin = tk.Next.Origin[1:]
			} else if !crlfLine(lines, tk.Position.Line, strings.TrimLeft(tk.Origin, " \t\r\n")) {
				continue
			}

			tk.Origin += "\n"
			extra++
		}
	}

	spaces, lineSpaces, line := 0, 0, 0

	for _, tk := range tks {
		if tk.Position.Line != line {
			lineSpaces = 0
		}

		tk.Position.Offset -= spaces
		tk.Position.Column -= lineSpaces

		if pad, ok := padded[tk]; ok {
			if pad[0] != line {
				line, lineSpaces = pad[0], 0
			}

			spaces += pad[1]
			lineSpaces += pad[2]
		}
	}

	tags, lineTags := 0, 0
	line = 0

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

	return tks, [2]int{}
}

// blockOffsets returns tks, the tokens of go-yaml's lexer, with the
// offsets around each block scalar counted from the Origins. The lexer
// leaves the "|" or the ">" of a header out of the offsets of the later
// tokens. Before a comment on the header line, it counts the bytes of the
// Origin of the header a second time instead. It places the text of the
// scalar by the runes of its value, which leaves out the indents. The
// Origins of the header, of the comment, and of the text join to the
// input, so blockOffsets places the comment and the text by the runes of
// those Origins. The lexer also adds the header to the column of the
// comment, so blockOffsets counts that column from the column of the
// header. It numbers the line and the column of the text from the header
// by the runes of the Origins too, as [originLines] counts them.
func blockOffsets(tks token.Tokens) token.Tokens {
	shift := 0

	for i := 0; i < len(tks); i++ {
		tk := tks[i]
		tk.Position.Offset += shift

		if tk.Type != token.LiteralType && tk.Type != token.FoldedType {
			continue
		}

		header := tk.Position.Offset
		origin := strings.TrimLeft(tk.Origin, " \t\r\n")
		runes := utf8.RuneCountInString(origin)
		line, column := originLines(tk.Position.Line, tk.Position.Column, origin)
		shift++

		if i+1 < len(tks) && tks[i+1].Type == token.CommentType {
			i++
			shift -= len(tk.Origin)
			tks[i].Position.Offset = header + runes
			tks[i].Position.Column = tk.Position.Column + runes
			runes += utf8.RuneCountInString(tks[i].Origin)
			line, column = originLines(line, column, tks[i].Origin)
		}

		if i+1 < len(tks) && tks[i+1].Type == token.StringType {
			text := strings.TrimLeft(tks[i+1].Origin, " \t\r\n")
			if text != "" {
				i++
				lead := tks[i].Origin[:len(tks[i].Origin)-len(text)]
				tks[i].Position.Offset = header + runes + len(lead)
				tks[i].Position.Line, tks[i].Position.Column = originLines(line, column, lead)
			}
		}
	}

	return tks
}

// plainTabs returns tks with the tabs inside the text of each plain
// scalar in its value, along with the type of go-yaml for that value. The
// lexer keeps those tabs in the Origin alone. PlainTabs reads the Origin
// of each scalar line by line, as YAML folds it. It changes a scalar only
// when that reading without the tabs gives the value of the lexer. It
// leaves out the text of a block scalar, the name of an anchor or an
// alias, and the words of a directive.
func plainTabs(tks token.Tokens) token.Tokens {
	directiveLine := -1

	for _, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		switch tk.Type {
		case token.StringType, token.NullType, token.BoolType, token.IntegerType,
			token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType,
			token.FloatType, token.InfinityType, token.NanType, token.MergeKeyType:
		default:
			continue
		}

		if tk.Position.Line == directiveLine || tk.Prev != nil &&
			slices.Contains(
				[]token.Type{token.LiteralType, token.FoldedType, token.AnchorType, token.AliasType},
				tk.Prev.Type,
			) {
			continue
		}

		value := readPlain(tk.Origin)
		if value == tk.Value || readPlain(strings.ReplaceAll(tk.Origin, "\t", "")) != tk.Value {
			continue
		}

		typed := token.New(value, tk.Origin, tk.Position)
		tk.Type, tk.CharacterType, tk.Indicator, tk.Value = typed.Type, typed.CharacterType, typed.Indicator, value
	}

	return tks
}

// lexerPlainScalar reports whether go-yaml's lexer reads tk as a plain
// scalar outside the line of a directive. The lexer also gives plain
// scalar types to the text of a block scalar and to the name of an anchor
// or an alias, so lexerPlainScalar leaves those out. The lexer links the
// text of a block scalar to the comment after its header, so
// lexerPlainScalar looks past comments for the header.
func lexerPlainScalar(tk *token.Token) bool {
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

	return prev == nil || !slices.Contains(
		[]token.Type{token.LiteralType, token.FoldedType, token.AnchorType, token.AliasType},
		prev.Type,
	)
}

// lineEndBlanks returns tks, the tokens of go-yaml's lexer for src, with
// each plain scalar placed at its first rune when blanks end the first
// line of its text. When the text of a plain scalar reaches a line break,
// the lexer places the scalar back from the line break by the runes of its
// text without the blanks before the line break. So it gives the scalar a
// column and an offset one too high for each space among those blanks,
// and for each tab whose column it counts. A scalar that another token
// follows on its line, such as a key before its ":", ends before the
// blanks, so lineEndBlanks leaves it alone. LineEndBlanks leaves each tab
// whose column the lexer skips in the offset, for plainTabPositions. The
// lexer skips the last tabs of a line, and its offset exceeds its column
// by the skipped tabs of the line, so lineEndBlanks counts them from that
// excess.
func lineEndBlanks(src string, tks token.Tokens) token.Tokens {
	breaks := regexp.MustCompile(`\r\n|\r|\n`)
	lines := breaks.Split(src, -1)

	// The runes of src before each line.
	before := make([]int, len(lines))
	for i, loc := range breaks.FindAllStringIndex(src, -1) {
		before[i+1] = utf8.RuneCountInString(src[:loc[1]])
	}

	directiveLine := -1

	for i, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		n := tk.Position.Line

		// A line break ends each line before the last line of src.
		if n == directiveLine || n < 1 || n >= len(lines) || !lexerPlainScalar(tk) {
			continue
		}

		// A token after the scalar on its line ends its text before the
		// line break.
		if i+1 < len(tks) && tks[i+1].Position.Line <= n {
			continue
		}

		first := breaks.Split(strings.TrimLeft(tk.Origin, " \t\r\n"), 2)[0]
		first = strings.TrimRight(first, " \t")

		text := strings.TrimRight(lines[n-1], " \t")
		blanks := lines[n-1][len(text):]

		if first == "" || blanks == "" || !strings.HasSuffix(text, first) {
			continue
		}

		skipped := 0
		if tabs := strings.Count(blanks, "\t"); tabs > 0 {
			all := tk.Position.Offset - tk.Position.Column - before[n-1]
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

// plainTabPositions returns tks, the tokens of go-yaml's lexer for src,
// with each tab inside the text of a plain scalar counted in the
// positions. The lexer counts a column for such a tab only when the tab
// stands at or before the column that it keeps from the last mapping key,
// "-", or "?" before the tab. It skips the column of each other such tab,
// but it counts the tab in the offset and in the IndentNum of its line.
// Along a line, the lexer skips the last tabs from some tab on. So
// plainTabPositions takes the skipped tabs on the first line of the
// scalar out of its offset and its IndentNum. It counts them from the
// offset of the lexer. It adds the skipped tabs on the last line of the
// scalar to the columns of the later tokens on that line, and it takes
// them out of their IndentNum. It counts them from the IndentNum of the
// next token. The skipped tabs that open a later line of the scalar stay
// in the IndentNum. PlainTabPositions reads the tabs from the lines of
// src, with the blanks after the text on each line, because the Origin
// of the scalar leaves out the blanks that end a line.
func plainTabPositions(src string, tks token.Tokens) token.Tokens {
	breaks := regexp.MustCompile(`\r\n|\r|\n`)
	lines := breaks.Split(src, -1)

	// The runes of src before each line.
	before := make([]int, len(lines))
	for i, loc := range breaks.FindAllStringIndex(src, -1) {
		before[i+1] = utf8.RuneCountInString(src[:loc[1]])
	}

	// The tabs of a line of a scalar from rune col of line n, counted from
	// one, through the blanks after the text of the line. Text is the text
	// of the scalar on that line. The second count leaves out the blanks
	// that open the text. With skip, the text starts after the blanks at
	// col, because the lexer does not count a column for a tab between two
	// tokens, as in "k:\ta\tb". The third result counts those blanks.
	lineTabs := func(n, col int, text string, skip bool) (int, int, int, bool) {
		if n < 1 || n > len(lines) || col < 1 {
			return 0, 0, 0, false
		}

		runes := []rune(lines[n-1])
		if col > len(runes) {
			return 0, 0, 0, false
		}

		rest := string(runes[col-1:])

		blanks := 0
		if skip {
			blanks = len(rest) - len(strings.TrimLeft(rest, " \t"))
			rest = rest[blanks:]
		}

		text = strings.TrimRight(text, " \t")

		if !strings.HasPrefix(rest, text) {
			return 0, 0, 0, false
		}

		after := len(rest[len(text):]) - len(strings.TrimLeft(rest[len(text):], " \t"))
		held := rest[:len(text)+after]

		return strings.Count(held, "\t"), strings.Count(strings.TrimLeft(held, " \t"), "\t"), blanks, true
	}

	// The skipped tabs of the last line n of a scalar, with the text text,
	// and the skipped tabs of that line after the first rune of text. The
	// lexer counts the spaces that open the line and each skipped tab
	// before next in the IndentNum of next. Only the tokens after the
	// scalar on that line need the counts.
	lastTabs := func(n int, text string, next *token.Token) (int, int, bool) {
		if next == nil || next.Position.Line != n {
			return 0, 0, true
		}

		tabs, inner, _, ok := lineTabs(n, 1, text, false)
		if !ok {
			return 0, 0, false
		}

		spaces := strings.Count(lines[n-1][:len(lines[n-1])-len(strings.TrimLeft(lines[n-1], " \t"))], " ")

		skipped := next.Position.IndentNum - spaces
		if skipped < 0 || skipped > tabs {
			return 0, 0, false
		}

		return skipped, min(skipped, inner), true
	}

	directiveLine := -1
	line, columns, indents := 0, 0, 0

	for i, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		if tk.Position.Line != line {
			line, columns, indents = tk.Position.Line, 0, 0
		}

		tk.Position.Column += columns
		tk.Position.IndentNum -= indents

		if tk.Position.Line == directiveLine || !lexerPlainScalar(tk) {
			continue
		}

		texts := breaks.Split(strings.TrimLeft(tk.Origin, " \t\r\n"), -1)
		for len(texts) > 1 && strings.Trim(texts[len(texts)-1], " \t") == "" {
			texts = texts[:len(texts)-1]
		}

		tabs, _, blanks, ok := lineTabs(tk.Position.Line, tk.Position.Column, texts[0], true)
		if !ok {
			continue
		}

		first := min(tk.Position.Offset-before[tk.Position.Line-1]-tk.Position.Column-blanks, tabs)
		if first < 0 {
			continue
		}

		lastColumns, lastIndents := first, first

		if len(texts) > 1 {
			lastLine := tk.Position.Line + len(texts) - 1

			var next *token.Token

			if i+1 < len(tks) {
				next = tks[i+1]
			}

			lastColumns, lastIndents, ok = lastTabs(lastLine, texts[len(texts)-1], next)
			if !ok {
				continue
			}

			line, columns, indents = lastLine, 0, 0
		}

		tk.Position.Offset -= first
		tk.Position.IndentNum -= first
		columns += lastColumns
		indents += lastIndents
	}

	return tks
}

// blankTabColumns returns tks, the tokens of go-yaml's lexer for src
// after the other repairs of lexRepaired, with each tab before a token
// counted in the columns. The lexer moves through such a tab without a
// column when the tab stands past the column that it keeps from the last
// mapping key, "-", or "?". But it counts the tab in the offset. So
// blankTabColumns moves a token on a line with a tab to a column where
// src holds the first line of the text of its Origin. The move must not
// exceed the tabs of the line before that column. Each token on a line
// moves at least as far as the last token that blankTabColumns moved on
// that line. Before the first token that it moves on a line,
// blankTabColumns keeps the column of a token whose text src holds
// there. It first tries the column of the offset of the token on its
// line. Then it tries each column from the lowest that the token can
// move to through the blanks after that column. Then it keeps the column
// of a token whose text src holds there, and otherwise it moves the
// token as far as the last token that it moved on the line.
func blankTabColumns(src string, tks token.Tokens) token.Tokens {
	breaks := regexp.MustCompile(`\r\n|\r|\n`)
	lines := breaks.Split(src, -1)

	// The runes of src before each line.
	before := make([]int, len(lines))
	for i, loc := range breaks.FindAllStringIndex(src, -1) {
		before[i+1] = utf8.RuneCountInString(src[:loc[1]])
	}

	line, shift := 0, 0

	for _, tk := range tks {
		n := tk.Position.Line
		if n != line {
			line, shift = n, 0
		}

		text := []rune(strings.TrimLeft(tk.Origin, " \t\r\n"))
		if i := slices.IndexFunc(text, func(r rune) bool { return r == '\r' || r == '\n' }); i >= 0 {
			text = text[:i]
		}

		text = []rune(strings.TrimRight(string(text), " \t"))
		if n < 1 || n > len(lines) || !strings.Contains(lines[n-1], "\t") || len(text) == 0 {
			continue
		}

		runes := []rune(lines[n-1])
		from := tk.Position.Column
		fits := func(c int) bool {
			return c >= 1 && c+len(text)-1 <= len(runes) &&
				string(runes[c-1:c-1+len(text)]) == string(text) &&
				strings.Count(string(runes[:c-1]), "\t") >= c-from
		}

		if shift == 0 && fits(from) {
			continue
		}

		low := from + shift
		column := 0

		if c := tk.Position.Offset - before[n-1]; c >= low && fits(c) {
			column = c
		}

		for c := low; column == 0 && c <= len(runes); c++ {
			if fits(c) {
				column = c
			} else if runes[c-1] != ' ' && runes[c-1] != '\t' {
				break
			}
		}

		if column == 0 {
			column = low
			if fits(from) {
				column = from
			}
		}

		if column > from {
			shift = column - from
			tk.Position.Column = column
		}
	}

	return tks
}

// readPlain returns the value of a plain scalar with the Origin origin.
// A run of line breaks between two lines of text reads as a space when
// it holds one break. Otherwise it reads as a "\n" for each break past
// the first.
func readPlain(origin string) string {
	var text []string

	gaps := []int{0}

	for _, line := range regexp.MustCompile(`\r\n|\r|\n`).Split(origin, -1) {
		line = strings.Trim(line, " \t")
		switch {
		case line != "":
			text = append(text, line)
			gaps = append(gaps, 0)

		case len(text) > 0:
			gaps[len(text)]++
		}
	}

	var sb strings.Builder

	for i, line := range text {
		if i > 0 {
			if gaps[i] == 0 {
				sb.WriteString(" ")
			} else {
				sb.WriteString(strings.Repeat("\n", gaps[i]))
			}
		}

		sb.WriteString(line)
	}

	return sb.String()
}

// originLines returns the line and the column after s, for s that starts
// at line and column. A "\n", a "\r\n", and a bare "\r" each start the
// next line. OriginLines counts the lines of each Origin on its own, as
// the lexer counts them, so lexRepaired then counts a CRLF that ends a
// comment once.
func originLines(line, column int, s string) (int, int) {
	cr := false

	for _, r := range s {
		switch {
		case r == '\n' && cr:
		case r == '\n', r == '\r':
			line, column = line+1, 1
		default:
			column++
		}

		cr = r == '\r'
	}

	return line, column
}

// quoteCount holds what the lexer reads of the text of a quoted scalar.
type quoteCount struct {
	// The CRLFs that no "\\" escapes.
	crlfs int
	// The line breaks that the lexer counts.
	lines int
	// The columns that the lexer counts too many on the last line of the
	// text, after a "\\" before a "\r".
	shift int
	// The offset in the source right after the closing quote, or -1.
	end int
	// The count of the runes after the closing quote that the lexer
	// skips.
	skip int
	// The count of the runes of skip that come from tabs on the last
	// line of the text.
	lineSkip int
}

// quoteCRLFs returns the count of the CRLFs that tk, a quoted scalar of
// the lexer, holds after its opening quote, apart from each CRLF that a
// "\\" escapes in a double-quoted scalar. It also returns the count of
// the lines and the column shift of the scalar, as quoteCount holds
// them. Src is the input of the lexer. The Origin of tk leaves out the
// letter of a "\\x", a "\\u", or a "\\U" escape and the runes that the
// lexer takes as its digits, which can hold a "\\". So quoteCRLFs reads
// the escapes in the source, from each quote on the line of tk whose
// source matches the Origin, as quoteEscapes reads them. A quote inside
// an earlier scalar on the line with the same text matches too. So
// quoteCRLFs skips each quote before the column of tk and each quote
// before offset after. When the source after none of them matches, it
// reads the escapes in the Origin. The lexer numbers the column of tk
// too high when an earlier double-quoted scalar ends on the line with
// an escaped CR as its last line break, and lexRepaired lowers that
// column first. For a double-quoted scalar that it finds in the source,
// quoteCRLFs also returns the offset in src after the closing quote. It
// returns the count of the runes there that the lexer skips as well.
// Otherwise it returns an offset of -1.
func quoteCRLFs(tk *token.Token, src string, after int) quoteCount {
	quote := "'"
	if tk.Type == token.DoubleQuoteType {
		quote = "\""
	}

	_, text, ok := strings.Cut(tk.Origin, quote)
	if !ok {
		return quoteCount{end: -1}
	}

	if quote == "'" || !strings.Contains(text, "\r") && !strings.Contains(text, "\t") {
		return quoteCount{crlfs: strings.Count(text, "\r\n"), end: -1}
	}

	from, ok := lineStart(src, tk.Position.Line)
	// The opening quote stands at the column of tk or later, because the
	// lexer numbers that column right, or one rune low after a tag on the
	// line. LexRepaired lowers the column that the lexer numbers too high
	// after an escaped CR.
	for range tk.Position.Column - 1 {
		if from < len(src) && src[from] != '\r' && src[from] != '\n' {
			_, size := utf8.DecodeRuneInString(src[from:])
			from += size
		}
	}

	for i := from; ok && i < len(src) && src[i] != '\r' && src[i] != '\n'; i++ {
		if src[i] != '"' || i < after {
			continue
		}

		if count, ok := quoteEscapes(src[i+1:], text, false); ok {
			count.end += i + 1

			return count
		}
	}

	return originCRLFs(text)
}

// faultCRLFs returns the count of the CRLFs that tk, an Invalid token of
// the lexer, holds after the opening quote of a quoted scalar, when the
// lexer raised tk at a fault inside that scalar. It leaves out each CRLF
// that a "\\" escapes in a double-quoted scalar. It returns 0 for each
// other Invalid token, which includes the token of a scalar without its
// closing quote. It also returns the count of the lines and the column
// shift up to the fault, as quoteCount holds them. Src is the input of
// the lexer. The Position of tk is the place of the fault, so faultCRLFs reads the escapes in the source from
// each quote of each line where the lexer counts the lines to the fault,
// as quoteEscapes reads them. When the source after none of them
// matches, it reads the escapes in the Origin.
func faultCRLFs(tk *token.Token, src string) quoteCount {
	quotes := `"`

	switch {
	case tk.Error == "found unexpected document separator":
		quotes = `'"`
	case tk.Error == "tab character cannot be used for indentation in single-quoted text":
		quotes = "'"
	case tk.Error == "tab character cannot be used for indentation in double-quoted text",
		strings.HasPrefix(tk.Error, "found unknown escape character"),
		strings.Contains(tk.Error, "surrogate"),
		strings.HasPrefix(tk.Error, "not enough length for escaped"):
	default:
		return quoteCount{end: -1}
	}

	start := strings.IndexAny(tk.Origin, quotes)
	if start < 0 {
		return quoteCount{end: -1}
	}

	text := tk.Origin[start+1:]
	if tk.Origin[start] == '\'' || !strings.Contains(text, "\r") {
		return quoteCount{crlfs: strings.Count(text, "\r\n"), end: -1}
	}

	fault := tk.Position.Line
	for open := fault; open >= max(1, fault-len(text)); open-- {
		from, ok := lineStart(src, open)
		for i := from; ok && i < len(src) && src[i] != '\r' && src[i] != '\n'; i++ {
			if src[i] != '"' {
				continue
			}

			if count, ok := quoteEscapes(src[i+1:], text, true); ok && open+count.lines == fault {
				count.end = -1

				return count
			}
		}
	}

	return originCRLFs(text)
}

// originCRLFs returns the count of the CRLFs in text, the Origin of a
// double-quoted scalar after its opening quote, that no "\\" escapes,
// with the count of the lines and the column shift, as quoteCount holds
// them, and an offset of -1. It reads each "\\" and the rune after it as
// an escape, and a "\\" before a CRLF as an escape of the CRLF.
func originCRLFs(text string) quoteCount {
	count := quoteCount{end: -1}

	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '\\' && strings.HasPrefix(text[i+1:], "\r\n"):
			count.lines, count.shift = count.lines+1, 2
			i += 2

		case text[i] == '\\' && i+1 < len(text) && (text[i+1] == '\r' || text[i+1] == '\n'):
			count.lines, count.shift = count.lines+1, strings.Count(text[i+1:i+2], "\r")
			i++

		case text[i] == '\\':
			i++
		case strings.HasPrefix(text[i:], "\r\n"):
			count.crlfs, count.lines, count.shift = count.crlfs+1, count.lines+2, 0
			i++

		case text[i] == '\r' || text[i] == '\n':
			count.lines, count.shift = count.lines+1, 0
		}
	}

	return count
}

// skippedLines returns the count of the line breaks in the first skip
// runes of after, the source after a double-quoted scalar, that the lexer
// skips. It counts them only when they hold a line break and nothing but
// blanks and line breaks, and when only blanks follow them on their last
// line. A "\r" before a "\n" that the lexer reads does not count. When
// it counts them, it writes the skipped line breaks at the start of the
// Origin of next, if that Origin starts with a line break.
func skippedLines(after string, skip int, next *token.Token) int {
	size := 0
	for range skip {
		if size < len(after) {
			_, w := utf8.DecodeRuneInString(after[size:])
			size += w
		}
	}

	skipped, tail := after[:size], after[size:]

	rest := tail
	if i := strings.IndexAny(rest, "\r\n"); i >= 0 {
		rest = rest[:i]
	}

	if strings.Trim(skipped, " \t\r\n") != "" || !strings.ContainsAny(skipped, "\r\n") ||
		strings.Trim(rest, " \t") != "" {
		return 0
	}

	breaks := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return r
		}

		return -1
	}, skipped)

	if next != nil && strings.IndexAny(next.Origin, "\r\n") == 0 {
		next.Origin = breaks + next.Origin
	}

	return len(breaks) - strings.Count(breaks+tail[:min(1, len(tail))], "\r\n")
}

// quoteEscapes returns the count of the CRLFs that no "\\" escapes in the
// double-quoted scalar whose text, after its opening quote, opens src,
// with the count of the lines and the column shift that the lexer counts
// in the text, as quoteCount holds them. It also returns the offset in
// src right after the closing quote. It returns the
// count of the runes after that quote that the lexer skips as well. It
// reports false when the lexer writes an Origin other than origin for
// that text. When partial is true, origin ends at a fault of the lexer,
// and quoteEscapes reads src up to the end of origin. The lexer takes the
// 2 runes after a "\\x" as its digits when 3 runes follow the "\\", the 4
// runes after a "\\u", or 10 for a high surrogate, and the 8 runes after
// a "\\U", without checking them. It leaves the blanks after a tab out of
// the Origin when only blanks follow the tab on its line and another rune
// stands before the tab there. When another rune follows such a tab on
// its line, and a quote does not follow it right away, the lexer skips a
// rune after the closing quote.
func quoteEscapes(src, origin string, partial bool) (quoteCount, bool) {
	count, lineStart := quoteCount{}, false

	for i := 0; i < len(src); {
		// At a fault, the Origin ends at the line break before the fault,
		// at the fault, or with the "\\" of an escape that the lexer
		// rejects.
		if partial && (origin == "" || origin == "\\" && src[i] == '\\') {
			return quoteCount{crlfs: count.crlfs, lines: count.lines, shift: count.shift}, true
		}

		kept, n := src[i:i+1], 1

		switch c := src[i]; {
		case c == '"':
			count.end = i + 1

			return count, !partial && origin == `"`

		case c == '\\' && strings.HasPrefix(src[i+1:], "\r\n"):
			kept, n, lineStart = src[i:i+3], 3, true
			count.lines, count.shift, count.lineSkip = count.lines+1, 2, 0

		case c == '\\' && i+1 < len(src) && strings.IndexByte("xuU", src[i+1]) >= 0:
			digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[src[i+1]]
			runes := []rune(src[i+2:])
			if src[i+1] == 'u' && len(runes) >= 4 {
				if v := hexValue(runes[:4]); v >= 0xD800 && v <= 0xDBFF {
					digits = 10
				}
			}

			switch {
			case len(runes) >= digits:
				kept, n = "\\", 2+len(string(runes[:digits]))
			case src[i+1] == 'x':
				kept, n = src[i:i+2], 2
			default:
				return quoteCount{}, false
			}

			lineStart = false

		case c == '\\' && i+1 < len(src):
			kept, n = src[i:i+2], 2

			lineStart = src[i+1] == '\r' || src[i+1] == '\n'
			if lineStart {
				count.lines, count.shift = count.lines+1, strings.Count(src[i+1:i+2], "\r")
				count.lineSkip = 0
			}

		case strings.HasPrefix(src[i:], "\r\n"):
			kept, n, lineStart = "\r\n", 2, true
			count.crlfs, count.lines, count.shift = count.crlfs+1, count.lines+2, 0
			count.lineSkip = 0

		case c == '\r' || c == '\n':
			lineStart = true
			count.lines, count.shift, count.lineSkip = count.lines+1, 0, 0

		case c == '\t' && !lineStart:
			rest := src[i+1:]
			if end := strings.IndexAny(rest, "\r\n"); end >= 0 {
				rest = rest[:end]
			}

			switch {
			case strings.Trim(rest, " \t") == "":
				n += len(rest)
			case rest[0] != '"':
				count.skip++
				count.lineSkip++
			}

		case c != ' ' && c != '\t':
			_, n = utf8.DecodeRuneInString(src[i:])
			kept, lineStart = src[i:i+n], false
		}

		var ok bool

		if origin, ok = strings.CutPrefix(origin, kept); !ok {
			return quoteCount{}, false
		}

		i += n
	}

	return quoteCount{crlfs: count.crlfs, lines: count.lines, shift: count.shift}, partial && origin == ""
}

// hexValue returns the value of digits, as the lexer reads hex digits
// without checking them.
func hexValue(digits []rune) int {
	v := 0

	for _, r := range digits {
		switch {
		case r >= 'A' && r <= 'F':
			v = v<<4 + int(r-'A') + 10
		case r >= 'a' && r <= 'f':
			v = v<<4 + int(r-'a') + 10
		default:
			v = v<<4 + int(r-'0')
		}
	}

	return v
}

// lineStart returns the offset in src of the start of line n, counted
// from one. A "\r" alone ends a line too.
func lineStart(src string, n int) (int, bool) {
	line := 1

	for i := 0; i < len(src) && line < n; i++ {
		if src[i] == '\n' || src[i] == '\r' && !strings.HasPrefix(src[i+1:], "\n") {
			line++
			if line == n {
				return i + 1, true
			}
		}
	}

	return 0, n == 1
}

// crlfLine reports whether line n of the text that lines cuts after each
// "\n", counted from one, ends with text and a "\n". A "\r" alone ends a
// line too.
func crlfLine(lines []string, n int, text string) bool {
	end, ok := lineEnd(lines, n)

	return ok && strings.HasSuffix(end, text+"\n")
}

// lineEnd returns the cut of lines that ends line n, counted from one,
// for a line that a "\n" or the end of the text ends. It reports false
// for a line that a "\r" alone ends, and for a line past the end.
func lineEnd(lines []string, n int) (string, bool) {
	line := 1

	for _, l := range lines {
		crs := strings.Count(l, "\r") - strings.Count(l, "\r\n")
		if n <= line+crs {
			return l, n == line+crs
		}

		line += crs + 1
	}

	return "", false
}

// summarize returns the summary of out.
func summarize(out outcome) summary {
	s := summary{}
	if out.panic != nil {
		s.Panic = fmt.Sprint(out.panic)
	}

	if out.err != nil {
		s.Err = out.err.Error()
	}

	if out.file != nil {
		for _, doc := range out.file.Docs {
			s.Docs = append(s.Docs, doc.String())
			ast.Walk(pathCollector{paths: &s.Paths, directives: &s.Directives, flowFeet: &s.FlowFeet}, doc)
		}
	}

	return s
}

// patchedInput names the patch of the copy that changes the reading of an
// input of the corpus, and the readings where the two parses differ.
type patchedInput struct {
	// The patch that changes the reading.
	patch string
	// The parses differ only on the tokens of the scanner of
	// internal/yamlscan. Both parsers read the tokens of go-yaml's lexer
	// alike.
	scannerOnly bool
	// The parses differ only on the tokens of go-yaml's lexer. Both
	// parsers read the tokens of the scanner of internal/yamlscan alike.
	lexerOnly bool
	// The parses differ only in the readings that keep the comments of the
	// input. Both parsers read the input alike without its comments.
	commentsOnly bool
	// The parses differ only in the readings that drop the comments of the
	// input. Both parsers read the input alike with its comments.
	plainOnly bool
	// The copy parses the input in each reading where the parses differ.
	parses bool
	// The parses return the same tree and the same text of the error. They
	// differ only in the tokens that the error links to.
	tokensOnly bool
}

// patchedInputs holds each input of the corpus where a patch of the copy
// reads the tokens otherwise than go-yaml's parser, by its path under the
// corpus directory. The other readings of each input match. The patch test
// records how the copy reads each of them.
var patchedInputs = map[string]patchedInput{
	// "?\n}": go-yaml's lexer reads the "?" as a plain scalar key without
	// a ":". Go-yaml gives that entry the path of the mapping. The copy
	// reads the "?" as the indicator of an explicit key without a node,
	// from the tokens of the scanner and in ParseBytes, as patch 147 has
	// it. Patch 121 also gives the node of the explicit key
	// "? Explicit: entry" the path of the key.
	"suite/spec-example-7-16-flow-mapping-entries.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// "[!t,": the copy gives the tag a null before the ",", and then it
	// refuses the sequence without its "]". Go-yaml refuses the ",".
	"ny/6401140fde24c3b3.yaml": {
		patch: "09-properties-without-content-in-flow",
	},
	// "[!t]": the scanner of internal/yamlscan ends the tag at the "]",
	// and the copy gives the tag a null. Go-yaml refuses the "]". Go-yaml's
	// lexer reads the "]" into the tag, so both parses refuse its tokens.
	"ny/c48f78e6fb5fa6fd.yaml": {
		patch:       "09-properties-without-content-in-flow",
		scannerOnly: true,
		parses:      true,
	},
	// "[ : empty key ]": the copy reads a ":" after the "[" of a flow
	// sequence as a pair with an empty key. Go-yaml refuses the ":".
	"suite/empty-implicit-key-in-single-pair-flow-sequences.yaml": {
		patch:  "11-empty-key-in-flow-sequence",
		parses: true,
	},
	// "? - Detroit Tigers\n  - Chicago cubs\n:": the copy reads the block
	// sequence as the node of an explicit key in a block mapping, and the
	// ":" at the column of the "?" as the ":" of that key. Go-yaml refuses
	// the ":" after the flow sequence of the second key.
	"suite/spec-example-2-11-mapping-between-sequences.yaml": {
		patch:  "34-block-sequence-key-in-block-mapping",
		parses: true,
	},
	// "complex1:\n  ? - a\n": the copy reads the block sequence as the
	// node of the explicit key. Go-yaml refuses the "-" of the first key.
	"suite/various-combinations-of-explicit-block-mappings.yaml": {
		patch:  "34-block-sequence-key-in-block-mapping",
		parses: true,
	},
	// "? # lala\n - seq1\n: # lala": the copy reads the block sequence
	// below the "?" as the node of the key. Go-yaml refuses the "-".
	"suite/various-trailing-comments.yaml": {
		patch:  "34-block-sequence-key-in-block-mapping",
		parses: true,
	},
	// The same key as in the other input.
	"suite/various-trailing-comments-1-3.yaml": {
		patch:  "34-block-sequence-key-in-block-mapping",
		parses: true,
	},
	// "?\n- a\n- b\n:": the copy reads the "?" before a line break as the
	// indicator of an explicit key, and the block sequence at the column
	// of the "?" as the node of the key. Go-yaml refuses the "-" in the
	// tokens of the scanner. Go-yaml's lexer reads the "?" as a plain
	// scalar, and go-yaml refuses the "-" after it.
	"suite/zero-indented-sequences-in-explicit-mapping-keys.yaml": {
		patch:  "34-block-sequence-key-in-block-mapping",
		parses: true,
	},
	// Spec example 8.19 holds the explicit key of the compact mapping
	// "earth: blue". The copy reads that mapping as the node of the key,
	// and the ":" at the column of the "?" as the ":" of that key. Go-yaml
	// reads earth as the node of the key, and it refuses the ":" after
	// blue.
	"suite/spec-example-8-19-compact-block-mappings.yaml": {
		patch:  "45-compact-mapping-key-in-block-mapping",
		parses: true,
	},
	// "{a: [b, c], [d, e]: f}": the copy reads a flow collection at the
	// start of an entry of a flow mapping as a key. Go-yaml refuses the
	// ":" after the collection.
	"suite/flow-sequence-in-flow-mapping.yaml": {
		patch:  "20-flow-collection-implicit-key",
		parses: true,
	},
	// "{ &a [a, &b b]: *b, *a: [c, *b, d]}": the copy reads the anchored
	// flow sequence as a key, as in a flow mapping without the anchor.
	"suite/aliases-in-flow-objects.yaml": {
		patch:  "20-flow-collection-implicit-key",
		parses: true,
	},
	// "[ a, [ [[b,c]]: d, e]]: 23": a ":" follows a flow collection at
	// the start of an entry of a flow sequence on its line. The copy reads
	// the collection as the key of a single pair. Go-yaml refuses the ":".
	"suite/nested-implicit-complex-keys.yaml": {
		patch:  "20-flow-collection-implicit-key",
		parses: true,
	},
	// "[ {JSON: like}:adjacent ]": the scanner of internal/yamlscan reads
	// the ":" right after the flow mapping as an indicator. The copy reads
	// the mapping as the key of a single pair. Go-yaml's lexer reads
	// ":adjacent" as a plain scalar, so both parses refuse its tokens.
	"suite/single-pair-implicit-entries.yaml": {
		patch:       "20-flow-collection-implicit-key",
		scannerOnly: true,
		parses:      true,
	},
	// "? Key\n# comment\n: value": the copy reads the ":" after the comment
	// line as the ":" of the explicit key, as it does without comments.
	// Go-yaml groups the comment line with the ":" as a key, and it
	// refuses the comment line.
	//
	// The copy also gives the node of the explicit key the path of the
	// key, and go-yaml gives it the path of the mapping. That reading
	// shows in every reading of the input, so the entry names its patch,
	// and patch 23 still changes the readings with comments.
	"suite/explicit-key-and-value-seperated-by-comment.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// "? A\n# c\n: 1": the same reading as in the input of the suite.
	"ny/9736b3ac0e4cd8e8.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// "%YAML 1.3 # Attempt parsing\n          # with a warning\n" before
	// the document header: the copy gives the comment line to the
	// directive node. Go-yaml refuses the comment line.
	"suite/spec-example-6-14-yaml-directive.yaml": {
		patch:        "27-comment-lines-after-directive",
		commentsOnly: true,
		parses:       true,
	},
	// The directive of the input gives "!yaml!" the prefix of the YAML core
	// schema, "tag:yaml.org,2002:". So the copy gives the tag "!yaml!str"
	// the directive. Go-yaml leaves it nil.
	"suite/spec-example-6-16-tag-directive.yaml": {
		patch:  "72-tag-directive-core-handle",
		parses: true,
	},
	// "%FOO  bar baz # ...\n              # with a warning.\n" before the
	// document header: the same reading as in the input of example 6.14.
	"suite/spec-example-6-13-reserved-directives.yaml": {
		patch:        "27-comment-lines-after-directive",
		commentsOnly: true,
		parses:       true,
	},
	// The same text as in the other input of example 6.13, with the
	// scalar on a line below the document header.
	"suite/spec-example-6-13-reserved-directives-1-3.yaml": {
		patch:        "27-comment-lines-after-directive",
		commentsOnly: true,
		parses:       true,
	},
	// "%YAML 1.2\n# c\n" before the document header: the same reading as
	// in the input of example 6.14.
	"ny/1126d43c976ba9c5.yaml": {
		patch:        "27-comment-lines-after-directive",
		commentsOnly: true,
		parses:       true,
	},
	// "? \n# c\n  a\n: 1": the copy gives the comment line to the scalar
	// of the explicit key, as its head comment. Go-yaml groups the "?"
	// with the comment line, and it refuses the comment line as the node
	// of the key.
	//
	// The copy also gives the scalar of the explicit key the path of the
	// key, and go-yaml gives it the path of the mapping. That reading
	// shows in every reading of the input, so the entry names its patch,
	// and patch 37 still changes the readings with comments.
	"ny/7952023a4fa65a49.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// "[a]: v": the copy reads a flow collection that starts a block entry
	// as the implicit key of a pair of a block mapping when a ":" follows
	// it on its line. Go-yaml refuses the ":" after the collection.
	"ny/1e5a93634464f8bb.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// The same text as in the other input, without the final line break.
	"goyaml/3fd0de88da7b0cb1.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// "{a: b}: v": the same reading, with a flow mapping as the key.
	"goyaml/f8863b72013c3c7a.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// "[flow]: block": the same reading as in "[a]: v".
	"suite/implicit-flow-mapping-key-on-one-line.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// "&mapping\n&key [ &item a, b, c ]: value": the anchor on the line
	// of the collection anchors the key, and the anchor on the line above
	// anchors the mapping.
	"suite/mapping-key-and-flow-sequence-item-anchors.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// "{ first: Sammy, last: Sosa }:": the flow mapping is the key of a
	// pair whose value is the block mapping below it.
	"suite/spec-example-6-12-separation-spaces.yaml": {
		patch:  "44-flow-collection-implicit-key-in-block-mapping",
		parses: true,
	},
	// "[a]: b\nc: d": the scanner of internal/yamlscan ends the value of
	// the first pair at the line break, and the copy reads two pairs.
	// Go-yaml's lexer folds "c" into the value "b c" and then reads the
	// ":" after it. The copy refuses the line of "c" at the column of the
	// key, and go-yaml refuses the ":" after the collection.
	"ny/9e265f25b7ca24dc.yaml": {
		patch: "44-flow-collection-implicit-key-in-block-mapping",
	},
	// "? &a a\n: &b b\n: *a": the copy reads the second ":" as the
	// start of a pair with an empty key, so it reads {a: b, null: a}.
	// Go-yaml reads "&b b" as the key of that ":", so it nests the second
	// pair in the value of the first. Patch 121 also gives the node of the
	// explicit key "? &a a" the path of the key.
	"suite/aliases-in-explicit-block-mapping.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// "'q' \n: 1": the copy refuses the quoted key on a line above its
	// ":". Go-yaml reads the key, because its check of the line looks only
	// at a plain scalar or at a line break inside the quotes.
	"ny/b19cdf44f3b22706.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "a: 1\n'q'  \n: 2": the same reading of the quoted key as in
	// ny/b19cdf44f3b22706.yaml, after a pair.
	"ny/6a40a4b8edc886da.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "\"q\" \n: 1": the same reading as in ny/b19cdf44f3b22706.yaml,
	// with a double-quoted key.
	"ny/5a1f79439c62fb9e.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "\"q\"\n  \n: 1": the same reading as in ny/5a1f79439c62fb9e.yaml,
	// with a blank line between the key and its ":".
	"ny/5474bec4fa055caf.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "\"q\"\t\n: 1": the same reading as in ny/5a1f79439c62fb9e.yaml,
	// with a tab after the key.
	"ny/0e5f3b89044ca6f0.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "- \"q\" \n  : 1": the same reading as in ny/5a1f79439c62fb9e.yaml,
	// in an entry of a block sequence.
	"ny/f821d07268313811.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "''\n\n:": the copy refuses the empty quoted key two lines above its
	// ":". Go-yaml reads the key with a null value.
	"ny/e0f0ad04b0abc752.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "x\nx\n<<: *an": the scanner of internal/yamlscan reads the lines
	// before the ":" as the merge key "<<" at 1:1, and the copy refuses
	// that key on a line above its ":". Go-yaml reads "<<: *an" from those
	// tokens. Go-yaml's lexer puts the merge key at its "<<", on the line
	// of its ":", but the origin of the key starts at the lines above it.
	// So the end of the key falls below the ":". The copy then reads the
	// ":" as the start of a pair with an empty key, and it refuses that
	// ":". Go-yaml reads "<<: *an" from those tokens too.
	"ny/1969605d538f4b9b.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "x\n*a\n\n<<: *an": the same reading as in
	// ny/1969605d538f4b9b.yaml.
	"ny/20c58616970d86e2.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "  text\n<<: *an": the same reading as in ny/1969605d538f4b9b.yaml.
	"ny/7ded788bd03ad325.yaml": {
		patch: "42-implicit-key-above-colon-in-block-mapping",
	},
	// "---\n# Empty\n...\n%YAML 1.2\n---\n": without comments, the "..."
	// follows the header. The copy reads the directive as a document of
	// its own. Go-yaml loses the marker and reads the directive into the
	// empty document.
	"suite/spec-example-9-6-stream.yaml": {
		patch:     "49-header-then-marker",
		plainOnly: true,
		parses:    true,
	},
	// The same reading as in spec-example-9-6-stream.yaml.
	"suite/spec-example-9-6-stream-1-3.yaml": {
		patch:     "49-header-then-marker",
		plainOnly: true,
		parses:    true,
	},
	// `%YAML 1.2\n%YAML 1.2\n---`: the copy refuses the second %YAML
	// directive. Go-yaml refuses the first directive.
	"suite/duplicate-yaml-directive.yaml": {
		patch: "50-directives-before-header",
	},
	// "...\n|\n%!PS-Adobe-2.0": the copy reads the block scalar after the
	// marker as a bare document. Go-yaml refuses it with "unexpected end
	// content". Go-yaml's lexer refuses the block scalar before the parse
	// reaches the marker.
	"suite/spec-example-9-3-bare-documents.yaml": {
		patch:       "51-scalar-after-document-end",
		scannerOnly: true,
		parses:      true,
	},
	// "a: {foo,bar}": the copy gives each entry without a ":" the path of
	// its key, as in "$.a.foo". Go-yaml gives the pair, the key, and the
	// null of such an entry the path of the mapping, "$.a".
	"goyaml/2c94c324cc55393a.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// "a: {foo}": the same reading as in goyaml/2c94c324cc55393a.yaml.
	"goyaml/6b1b7c8282fb6109.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// "http://foo.com,": the same reading as in
	// goyaml/2c94c324cc55393a.yaml.
	"suite/flow-mapping-separate-values.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// "{ single line, a: b}": the same reading as in
	// goyaml/2c94c324cc55393a.yaml.
	"suite/multiline-plain-flow-mapping-key-without-value.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// `{ "single line", a: b}`: the same reading as in
	// goyaml/2c94c324cc55393a.yaml.
	"suite/multiline-doublequoted-flow-mapping-key-without-value.yaml": {
		patch:  "53-colonless-entry-path-in-flow-mapping",
		parses: true,
	},
	// "---\n---\n": the copy reads the second header as a document of its
	// own. Go-yaml drops every token from the second header on.
	"suite/two-document-start-markers.yaml": {
		patch:  "57-header-after-header",
		parses: true,
	},
	// "---\n---\na: 1\n": the same reading as in the input of the suite.
	"ny/34091abb69d904e5.yaml": {
		patch:  "57-header-after-header",
		parses: true,
	},
	// "b: |\n   y\n---\n---\nlast: 1\n": the same reading as in the input
	// of the suite.
	"ny/5c95945c4f944c7d.yaml": {
		patch:  "57-header-after-header",
		parses: true,
	},
	// "Flow style: [    # Leading spaces" and "    ]             #
	// indentation.": the copy keeps the comment after the "[" and the
	// comment after the "]" in the comment group of the sequence.
	// Go-yaml keeps only the comment after the "]".
	"suite/spec-example-6-1-indentation-spaces.yaml": {
		patch:        "60-comment-after-flow-collection-end",
		commentsOnly: true,
		parses:       true,
	},
	// "p: !!str &k [1]\n# l\nq: 1\n": the copy reads the comment line and
	// q after the anchored sequence. Go-yaml skips the token group after
	// the value of the anchor, so it loses q without comments and the
	// comment line with comments.
	"ny/fccc10290a40407c.yaml": {
		patch:  "63-anchored-value-under-scalar-tag",
		parses: true,
	},
	// "- !!str\n-\n  !!null : a": the copy gives the tag of the first
	// entry a null. Go-yaml refuses the second "-" as the content of the
	// tag.
	"suite/tags-on-empty-scalars.yaml": {
		patch:  "64-empty-scalar-tag-in-block-collection",
		parses: true,
	},
	// "plain key: in-line value\n: # Both empty": the copy reads a ":"
	// without a key on its line as the start of a pair with an empty key.
	// Go-yaml reads the value above the ":" as its key, and it refuses
	// that key.
	"suite/spec-example-8-18-implicit-block-mapping-entries.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// ":\n\n\n": the same reading, with a ":" that opens the input.
	// Go-yaml refuses the ":" without a key before it.
	"suite/empty-lines-at-end-of-document.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// "#\n:": the same reading as in
	// suite/empty-lines-at-end-of-document.yaml, below a comment line.
	"ny/1759d1d4afebb610.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// "#\n \n:": the same reading, below a comment line and a blank line.
	"ny/dde5befc79ff10a3.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// "- : v": the same reading in an entry of a block sequence. Go-yaml
	// refuses the "-" as the key of the ":".
	"ny/12624694697c1d72.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// "a: {x: y}\n\n: v": the same reading after a flow mapping. Go-yaml
	// refuses the "}" as the key of the ":".
	"ny/1585554339838b0d.yaml": {
		patch:  "68-empty-key-in-block-mapping",
		parses: true,
	},
	// ": a\n: b": the copy reads two pairs with an empty key, and it
	// refuses the second null key as a repeat of the first. Go-yaml
	// refuses the ":" without a key before it.
	"suite/block-mapping-with-missing-keys.yaml": {
		patch: "68-empty-key-in-block-mapping",
	},
	// "]\n\n:": the copy reads the ":" as the start of a pair with an
	// empty key, and it refuses the "]" before it. Go-yaml refuses the
	// "]" as the key of the ":".
	"ny/f7ed80b67e4b45f2.yaml": {
		patch: "68-empty-key-in-block-mapping",
	},
	// "s: 'q\nr'\n\n: v": go-yaml's lexer reads the quoted value of s,
	// and the copy reads the ":" below it as the start of a pair with an
	// empty key. Go-yaml reads the quoted value as the key of the ":",
	// and it refuses that key. The scanner of internal/yamlscan refuses
	// the second line of the quoted value, so both parsers refuse its
	// tokens.
	"ny/36c2dde75f778a01.yaml": {
		patch:     "68-empty-key-in-block-mapping",
		lexerOnly: true,
		parses:    true,
	},
	// "key:    # Comment\n  value": the copy gives the comment after the
	// ":" to the value, so the tree prints "key: value # Comment".
	// Go-yaml gives it to the key and prints "key # Comment: value".
	"suite/spec-example-6-9-separated-comment.yaml": {
		patch:        "78-colon-comment-above-value",
		commentsOnly: true,
		parses:       true,
	},
	// "key:    # Comment\n        # lines\n  value": the same reading,
	// with the comment line after the comment of the ":". The tree prints
	// "key: value # Comment\n# lines".
	"suite/spec-example-6-11-multi-line-comments.yaml": {
		patch:        "78-colon-comment-above-value",
		commentsOnly: true,
		parses:       true,
	},
	// "a\n# c\n": the copy gives the comment line after the scalar at the
	// root to the document node. Go-yaml refuses the comment line.
	"ny/b8ae8e9591c40959.yaml": {
		patch:        "79-comment-lines-after-root",
		commentsOnly: true,
		parses:       true,
	},
	// "  a: &x\n# c\n---\nb: 1\n": the indented mapping at the root takes
	// the comment line left of its key as the foot comment of a. Go-yaml
	// refuses the comment line.
	"ny/ef59714cc57ebfad.yaml": {
		patch:        "79-comment-lines-after-root",
		commentsOnly: true,
		parses:       true,
	},
	// "|\n \n  \n  literal\n   \n  \n  text\n\n # Comment\n": the copy
	// gives the comment line after the block scalar at the root to the
	// document node. Go-yaml refuses the comment line.
	"suite/spec-example-8-8-literal-content.yaml": {
		patch:        "79-comment-lines-after-root",
		commentsOnly: true,
		parses:       true,
	},
	// The same text as in the other input of example 8.8, after a
	// document header.
	"suite/spec-example-8-8-literal-content-1-3.yaml": {
		patch:        "79-comment-lines-after-root",
		commentsOnly: true,
		parses:       true,
	},
	// The same reading after the folded block scalar of example 8.10,
	// which "\n# Comment\n" ends.
	"suite/spec-example-8-10-folded-lines-8-13-final-empty-lines.yaml": {
		patch:        "79-comment-lines-after-root",
		commentsOnly: true,
		parses:       true,
	},
	// "&a a: &b b\n*b : *a": the copy gives an alias key the path segment
	// "*" and its anchor name, as in "$.*b". Go-yaml gives every alias key
	// an empty segment, as in "$.". The copy also gives the name node of
	// the alias that path, where go-yaml gives it the path of the mapping,
	// as patch 192-alias-key-name-path does.
	"suite/aliases-in-implicit-block-mapping.yaml": {
		patch:  "88-alias-key-text",
		parses: true,
	},
	// "top3: &node3 \n  *alias1 : scalar3": the same reading as in
	// suite/aliases-in-implicit-block-mapping.yaml.
	"suite/whitespace-around-colon-in-mappings.yaml": {
		patch:  "88-alias-key-text",
		parses: true,
	},
	// "&a a : 1\n*a : 2": the same reading as in
	// suite/aliases-in-implicit-block-mapping.yaml.
	"ny/3048d181981dddf7.yaml": {
		patch:  "88-alias-key-text",
		parses: true,
	},
	// "{a: &a c, *a : b}": the same reading as in
	// suite/aliases-in-implicit-block-mapping.yaml.
	"goyaml/d82eadd34b9b2f0a.yaml": {
		patch:  "88-alias-key-text",
		parses: true,
	},
	// "- &SMALL { r: 1 }\n...\n- # Explicit keys\n  x: 1": the copy gives
	// the comment after each later "-" to the item as a head comment.
	// Four anchored maps come first, so "# Explicit keys", "# Merge one
	// map", "# Merge multiple maps", and "# Override" each follow a later
	// "-". Go-yaml drops them from the tree.
	"goyaml/7f6a1638438c2464.yaml": {
		patch:        "96-comment-after-later-dash",
		commentsOnly: true,
		parses:       true,
	},
	// "{ \"foo\" # comment\n  :bar }": the copy keeps "# comment" on the
	// key above its ":". Go-yaml drops it.
	"suite/colon-and-adjacent-value-after-comment-on-next-line.yaml": {
		patch:        "111-line-comment-of-implicit-key-above-colon",
		commentsOnly: true,
		parses:       true,
	},
	// "? Explicit key # Empty value": the copy gives the node of an
	// explicit key, the nodes under its tags and anchors, and their
	// comment groups the path of the key, as in "$.explicit key". Go-yaml
	// gives them the path of the mapping. The patch
	// 235-block-scalar-key-text also gives the block scalar key "? |" a
	// path through its content, as in "$.block key\n". Go-yaml gives it a
	// path through its header, "$.|".
	"suite/spec-example-8-17-explicit-block-mapping-entries.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// "? B" after a line of a tab and CRLF line breaks: the same reading
	// as in suite/spec-example-8-17-explicit-block-mapping-entries.yaml. Go-yaml's lexer reads the
	// line of the tab as an invalid token, so both parses refuse its
	// tokens.
	"ny/3606467de975f606.yaml": {
		patch:       "121-explicit-key-node-path",
		scannerOnly: true,
		parses:      true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"goyaml/d4b693c5ef548338.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/05131ed99662cb97.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/15073285c9c7368b.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/1c1cb3fce6604339.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/218d9d61e4aee2ab.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/29dd72565d7d4877.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/2b6b162e9da9f850.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/2fccac8c8b0e07b6.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/45f3550587c4a637.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/47780019a4eecf6c.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/4b906b5ef8845156.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml. The
	// patch 235-block-scalar-key-text also gives the block scalar key a
	// path through its content, "$.k\n". Go-yaml gives it a path through
	// its header, "$.|".
	"ny/4b96efdd06e73ca9.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/5be663be9e160c2b.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/5c2bb1967f83a728.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/6d743d6620bbee8f.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/7b070e19357c30d5.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/9162f05c5477b86e.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/a6d51f15108631a9.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml. In the
	// parse with comments, patch 238 also gives the anchor a null, where
	// go-yaml reads the comment line as the content of the anchor.
	"ny/ad056cd16aee4c4e.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/add29c1487280e5f.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/bcf8c787794037e8.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/bfb2a1e9d8ff6496.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/d9db0c1c54820afb.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/e21be6b8a800dccf.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"ny/febdc5e9a7eb16de.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/block-mapping-with-missing-values.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/block-mapping-with-multiline-scalars.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/key-with-anchor-after-missing-explicit-mapping-value.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/mixed-block-mapping-explicit-to-implicit.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/mixed-block-mapping-implicit-to-explicit.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/spec-example-2-25-unordered-sets.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/spec-example-5-3-block-structure-indicators.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/spec-example-6-2-indentation-indicators.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/spec-example-7-20-single-pair-explicit-entry.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/tags-for-root-objects.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"suite/tags-in-explicit-mapping.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"testdata/1-full.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// The same reading as in
	// suite/spec-example-8-17-explicit-block-mapping-entries.yaml.
	"testdata/3-full-modified.yaml": {
		patch:  "121-explicit-key-node-path",
		parses: true,
	},
	// "a: &x\n# c\nb": the anchor ends the line of the ":", and "b" stands
	// at the column of the key. The copy gives the anchor a null, and it
	// refuses "b" with "non-map value is specified". Go-yaml reads "b" as
	// the value of the anchor.
	"ny/13648572540db01e.yaml": {
		patch: "132-node-at-key-column-below-empty-properties",
	},
	// "a: &x\n# c\n[1]": the same reading as in ny/13648572540db01e.yaml,
	// with a flow sequence at the column of the key.
	"ny/01792abbac23032e.yaml": {
		patch: "132-node-at-key-column-below-empty-properties",
	},
	// "key: &x\n!!map\n  a: b": the tag stands at the column of the key,
	// below the anchor. The copy gives the anchor a null, and it refuses
	// the tag with "non-map value is specified". Go-yaml refuses the tag
	// with "tag is not allowed in this context". Both errors stand at 2:1.
	"suite/node-anchor-not-indented.yaml": {
		patch: "132-node-at-key-column-below-empty-properties",
	},
	// "[ a, b, c,#invalid\n]": the copy gives the comment after the last
	// "," to the sequence as its foot comment, and go-yaml drops it. The
	// scanner of internal/yamlscan refuses a "#" right after the ",", so
	// both parsers refuse its tokens.
	"suite/invalid-comment-after-comma.yaml": {
		patch:        "134-line-comment-after-trailing-comma",
		lexerOnly:    true,
		commentsOnly: true,
		parses:       true,
	},
	// "--- !prefix!B": the %TAG directive of the input declares "!prefix!"
	// only for the first document. The copy refuses the undeclared handle
	// of the second document, and go-yaml reads a local tag.
	"suite/tag-shorthand-used-in-documents-but-only-defined-in-the-first.yaml": {
		patch: "148-undeclared-tag-handle",
	},
	// "price: !custom!price {": no %TAG directive declares "!custom!". The
	// copy refuses the handle, and go-yaml reads a local tag.
	"ny/cb85043a9d497e51.yaml": {
		patch: "148-undeclared-tag-handle",
	},
	// "t: !custom!i18n": no %TAG directive declares "!custom!". The copy
	// refuses the handle, and go-yaml reads a local tag.
	"ny/befd26836f610d40.yaml": {
		patch: "148-undeclared-tag-handle",
	},
	// "-\n  &c : &a\n-\n  ? &d\n-\n  ? &e\n  : &a": the copy gives the
	// anchor "&a" at the end of the input a null. Go-yaml refuses the
	// anchor there.
	"suite/anchors-on-empty-scalars.yaml": {
		patch:  "254-anchor-without-value-at-end-of-document",
		parses: true,
	},
	// "%YAML 1.2\n: value": both parsers refuse the directive at the same
	// token, with the same text. The token of the ":" that the error of the
	// copy links to holds the line break before the ":". Go-yaml's lexer
	// leaves that line break out of its tokens.
	"ny/e284f554753e6a11.yaml": {
		patch:      "181-value-indicator-indent-in-error-snippet",
		lexerOnly:  true,
		tokensOnly: true,
	},
	// "key1: &alias value1\n&b *alias : value2": both parsers refuse the
	// alias key at the same token. The snippet of the error of the copy
	// keeps the space before the ":". Go-yaml's lexer leaves that space
	// out of its tokens.
	"suite/anchor-and-alias-as-mapping-key.yaml": {
		patch:     "181-value-indicator-indent-in-error-snippet",
		lexerOnly: true,
	},
	// "\nv:\n- A\n- 1\n- B:\n - 2\n - 3": both parsers refuse the "-" of
	// "- 2" at the same token. The snippet of the error of the copy shows
	// the lines above it. The parser inserts the null of the empty value
	// of "B:" without a link to the token before it. So go-yaml shows
	// " null" in the place of those lines.
	"goyaml/326de6e75f001687.yaml": {
		patch:     "186-implicit-null-in-error-snippet",
		lexerOnly: true,
	},
	// "{\n  ? Foo :,\n  : bar,\n}": the copy reads the ":" after the ","
	// as a pair with an empty key. Go-yaml refuses the ":".
	"suite/spec-example-7-3-completely-empty-flow-nodes.yaml": {
		patch:  "212-empty-key-in-flow-mapping",
		parses: true,
	},
	// "{\n key: value, : empty key\n}" and "{ : }": the copy reads
	// the ":" after the "," and the ":" after the "{" as pairs with empty
	// keys. Go-yaml refuses the first of them.
	"suite/empty-keys-in-block-and-flow-mapping.yaml": {
		patch:  "212-empty-key-in-flow-mapping",
		parses: true,
	},
	// "{\t: \n---": the copy reads the ":" after the "{" as a pair with an
	// empty key, and then it refuses the mapping without its "}". Go-yaml
	// refuses the ":". Go-yaml's lexer refuses the tab in both parses.
	"ny/0178c627e2b5cd81.yaml": {
		patch:       "212-empty-key-in-flow-mapping",
		scannerOnly: true,
	},
	// "- !t\n\t\n- b": the copy gives the tag a null, and the second "-"
	// starts the next item. Go-yaml reads the second item as the content
	// of the tag. Go-yaml's lexer reads the tab line into the tag, and both
	// parsers read its tokens alike.
	"ny/75c827e2c44ff94e.yaml": {
		patch:       "238-empty-properties-before-outer-node",
		scannerOnly: true,
		parses:      true,
	},
	// "a: &x\n# c\nb: 1": in the parse with comments, the copy gives the
	// anchor a null, and b starts the next entry. Go-yaml reads the comment
	// line as the content of the anchor, so it reads the entry of b as the
	// value of a. Without comments, go-yaml gives the anchor a null too.
	"ny/6c5eb9b31b1bd94f.yaml": {
		patch:        "238-empty-properties-before-outer-node",
		commentsOnly: true,
		parses:       true,
	},
	// "m:\n  a: &x\n  # c\nb: 1": the same reading as in
	// ny/6c5eb9b31b1bd94f.yaml, with the next key left of the key of the
	// anchor.
	"ny/68f1cdc51e87c69b.yaml": {
		patch:        "238-empty-properties-before-outer-node",
		commentsOnly: true,
		parses:       true,
	},
	// "a: &x # c\n# d\nb: 1": the same reading as in
	// ny/6c5eb9b31b1bd94f.yaml, with a line comment after the anchor.
	"ny/c1ebab148aa1258d.yaml": {
		patch:        "238-empty-properties-before-outer-node",
		commentsOnly: true,
		parses:       true,
	},
	// "- &x\n# c\n- 1": the same reading as in ny/6c5eb9b31b1bd94f.yaml,
	// for an item. Go-yaml reads the second item as the content of the
	// anchor.
	"ny/5b42df8ab17fe0ff.yaml": {
		patch:        "238-empty-properties-before-outer-node",
		commentsOnly: true,
		parses:       true,
	},
	// "- a: &x\n  # c\n  b: 1": the same reading as in
	// ny/6c5eb9b31b1bd94f.yaml, in a mapping of an item.
	"ny/5a610df472ec8972.yaml": {
		patch:        "238-empty-properties-before-outer-node",
		commentsOnly: true,
		parses:       true,
	},
	// "- &x\n# c\na": the copy gives the anchor a null, and then it
	// refuses the scalar after the sequence at the root, as YAML does.
	// Go-yaml reads the comment line or the scalar as the content of the
	// anchor.
	"ny/f61ee3cf6573fb65.yaml": {
		patch: "238-empty-properties-before-outer-node",
	},
	// "k: 'a\n    b' # c": the copy reads the comment on the last line of
	// the quoted scalar as its line comment. Go-yaml reads it as a comment
	// line below the scalar.
	"ny/2d5984415a8f4b5f.yaml": {
		patch:        "230-line-comment-after-scalar-on-several-lines",
		commentsOnly: true,
		parses:       true,
	},
	// "plain: a\n       b # end of scalar\n       c": both parsers refuse
	// the "c" at [4:8]. The copy has read the comment as the line comment
	// of "a b", so its message ends with "map key-value is pre-defined".
	"suite/trailing-comment-in-multiline-plain-scalar.yaml": {
		patch:        "230-line-comment-after-scalar-on-several-lines",
		commentsOnly: true,
	},
	// "m:\n  a: &x\n# c\n    1": in the parse with comments, the copy
	// gives the anchor the scalar 1, as the parse without comments does.
	// Go-yaml gives the anchor a null below the comment left of the key,
	// and it refuses the scalar.
	"ny/48ee51c182366bae.yaml": {
		patch:        "248-comment-line-below-anchor-without-value",
		commentsOnly: true,
		parses:       true,
	},
	// "m:\n  a: &x\n# c\n  - 1": the same reading as in
	// ny/48ee51c182366bae.yaml, with a sequence at the column of the key.
	"ny/a63857c0ecb4f434.yaml": {
		patch:        "248-comment-line-below-anchor-without-value",
		commentsOnly: true,
		parses:       true,
	},
	// "a: &x\n# c": in the parse with comments, the copy gives the anchor
	// a null past the comment line, as patch 263 has it. Go-yaml takes the
	// comment line as the value of the anchor. In the parse without
	// comments, the copy gives the anchor at the end of the input a null
	// too, as patch 254 has it, and go-yaml refuses the anchor.
	"ny/3ac74c8d67448f17.yaml": {
		patch:  "263-comment-lines-after-anchor-without-value",
		parses: true,
	},
	// "  a:\n    &x\n# c\n---\nb: 1": in the parse without comments, the
	// copy gives the anchor before the "---" a null. Go-yaml refuses the
	// anchor there. With comments, the copy gives the anchor a null too,
	// and it files the comment line as the foot comment at $.a. Go-yaml
	// takes the comment line as the value of the anchor.
	"ny/745ffc637e427ef9.yaml": {
		patch:  "263-comment-lines-after-anchor-without-value",
		parses: true,
	},
	// "key: [ word1\n#  xxx\n  word2 ]": in the parse with comments, the
	// copy reads the comment line before the "," that the sequence lacks,
	// so it refuses "word2" at [3:3]. Go-yaml refuses the comment at
	// [2:1].
	"suite/missing-comma-in-flow.yaml": {
		patch:        "252-comment-lines-in-flow-collection",
		commentsOnly: true,
	},
	// "[ word1\n# comment\n, word2]": in the parse with comments, the
	// copy gives the comment line before the "," to the next entry as its
	// head comment. Go-yaml refuses the comment.
	"suite/comment-in-flow-sequence-before-comma.yaml": {
		patch:        "252-comment-lines-in-flow-collection",
		commentsOnly: true,
		parses:       true,
	},
	// "a: [1\n# c\n, 2]": the same reading as in
	// suite/comment-in-flow-sequence-before-comma.yaml. The scanner of
	// internal/yamlscan refuses the "," at the column of the key, so both
	// parsers refuse its tokens.
	"ny/d92333b25b54bada.yaml": {
		patch:        "252-comment-lines-in-flow-collection",
		lexerOnly:    true,
		commentsOnly: true,
		parses:       true,
	},
	// "a: {b: 1,\n# c\n  d: 2}": in the parse with comments, the copy
	// gives the comment line after the "," to the next pair as its head
	// comment. Go-yaml refuses the comment where it wants a key.
	"ny/8e7780abe08c613f.yaml": {
		patch:        "252-comment-lines-in-flow-collection",
		commentsOnly: true,
		parses:       true,
	},
	// "{a: 1\n# c\n}": in the parse with comments, the copy gives the
	// comment line before the "}" to the mapping as its foot comment.
	// Go-yaml refuses the comment.
	"ny/6016231db3ae3e9e.yaml": {
		patch:        "252-comment-lines-in-flow-collection",
		commentsOnly: true,
		parses:       true,
	},
	// "\t\nb: 1": in the tokens of the scanner of internal/yamlscan, the
	// first key takes the blank line above it, and that line holds a tab.
	// The copy trims the tab with the other blanks before it counts the
	// line breaks of the key. Go-yaml counts the break of the blank line
	// as a break inside the key, and it refuses the key. Go-yaml's lexer
	// leaves the tab out of the key, so both parsers read its tokens.
	"ny/c50819e17d634c2e.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// "\t\r\nb: 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/1c5edc70e9beffd6.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// "\t\r\n \r\nb: 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/0375c20211cebc97.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// "\n\t\nb: 2": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/6b48ec8f31c91a92.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// " \t\nb: 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/872722ee0232765c.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// " \t\na: 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/8b0f7e814e6b754b.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// " \t \n  b: 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/9dcacc49a7541c04.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
	// "\t\n\"b\": 1": the same reading as in ny/c50819e17d634c2e.yaml.
	"ny/b86757fad4ca2b41.yaml": {
		patch:       "321-tab-blank-line-above-key",
		scannerOnly: true,
		parses:      true,
	},
}

// TestParse_Corpus parses each input of the corpus of internal/yamlscan
// with the copy and with go-yaml's parser. Both parses read the same
// tokens, from go-yaml's lexer or from the scanner of internal/yamlscan,
// in each mode and with each option of the parser. The copy returns the
// same tree, the same error, and the same panic as go-yaml's parser,
// except in the readings of patchedInputs. The test checks that those
// parses still differ, so each entry of patchedInputs stays needed.
func TestParse_Corpus(t *testing.T) {
	t.Parallel()

	corpus := filepath.Join("..", "yamlscan", "testdata", "corpus")

	files, err := filepath.Glob(filepath.Join(corpus, "*", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	// Each key must name an input of the corpus, so that its entry exempts
	// that input.
	for rel := range patchedInputs {
		require.FileExists(t, filepath.Join(corpus, filepath.FromSlash(rel)))
	}

	// Each parse reads tokens of its own, because a parse links the tokens
	// that it reads.
	readings := map[string]struct {
		stock, copy func(src string) (*ast.File, error)
		// The parse reads the tokens of the scanner of internal/yamlscan.
		scanner bool
		// The parse keeps the comments of the input.
		comments bool
	}{
		"lexer tokens": {
			stock: func(src string) (*ast.File, error) { return parser.Parse(lexRepaired(src), 0) },
			copy:  func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"lexer tokens with comments": {
			stock: func(src string) (*ast.File, error) {
				return parser.Parse(lexRepaired(src), parser.ParseComments)
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens with comments": {
			stock: func(src string) (*ast.File, error) {
				return parser.Parse(yamlscan.Tokenize(src), parser.ParseComments)
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			scanner:  true,
			comments: true,
		},
		"scanner tokens with repeated keys": {
			stock: func(src string) (*ast.File, error) {
				return parser.Parse(yamlscan.Tokenize(src), 0, parser.AllowDuplicateMapKey())
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0, yamlparse.AllowDuplicateMapKey())
			},
			scanner: true,
		},
	}

	for _, file := range files {
		name := filepath.ToSlash(file)

		rel, err := filepath.Rel(corpus, file)
		require.NoError(t, err)

		rel = filepath.ToSlash(rel)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := os.ReadFile(file)
			require.NoError(t, err)

			for reading, tc := range readings {
				want := parseOf(tc.stock, string(src))
				got := parseOf(tc.copy, string(src))

				if in, ok := patchedInputs[rel]; ok && (tc.scanner || !in.scannerOnly) &&
					(!tc.scanner || !in.lexerOnly) && (tc.comments || !in.commentsOnly) && (!tc.comments || !in.plainOnly) {
					if in.parses {
						require.NoError(t, got.err, "%s: %s", reading, in.patch)
					}

					if in.tokensOnly {
						assert.Equal(t, summarize(want), summarize(got), "%s: %s", reading, in.patch)

						same := reflect.DeepEqual(want, got) //nolint:govet // The tokens of the errors must differ.
						assert.False(t, same, "%s: %s", reading, in.patch)

						continue
					}

					assert.NotEqual(t, summarize(want), summarize(got), "%s: %s", reading, in.patch)

					continue
				}

				// The error of each parse holds the token where the parser
				// stopped, so the test compares the whole value.
				if reflect.DeepEqual(want, got) { //nolint:govet // The tokens of the errors must match.
					continue
				}

				// The summaries can match where a field of a node or a token
				// differs, so the test fails on its own.
				assert.Equal(t, summarize(want), summarize(got), reading)
				assert.Fail(t, "the parses differ", reading)
			}
		})
	}
}
