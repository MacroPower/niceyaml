package yamlparse

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
)

// lex returns the tokens of go-yaml's lexer for src, with the line
// breaks repaired as [countBreaksOnce] repairs them. The "#" of each
// comment counts in the offsets, as [countCommentMarks] counts it.
func lex(src string) token.Tokens {
	return countCommentMarks(countBreaksOnce(src, lexer.Tokenize(src)))
}

// countCommentMarks returns tks, the tokens of go-yaml's lexer, with the
// offset of each token raised by one for each comment before it.
//
// The lexer moves past the "#" that opens a comment without counting it
// in the offset. So it gives each token after a comment an offset one too
// low, and one more too low for each later comment. For "# c\nb: 1", the
// lexer gives the key b the offset 4, but the b is the fifth character of
// the input. The lexer gives each comment the offset of its "#", so the
// offset of a comment moves only by the comments before it.
//
// A comment on the header line of a block scalar, as in "a: | # c", is
// the exception. The lexer already counts past that comment, and it gives
// the tokens after it offsets that are too high. So countCommentMarks
// leaves such a comment out of the count.
func countCommentMarks(tks token.Tokens) token.Tokens {
	comments := 0

	for _, tk := range tks {
		tk.Position.Offset += comments

		if tk.Type == token.CommentType && !blockHeader(tk.Prev) {
			comments++
		}
	}

	return tks
}

// blockHeader reports whether tk is the header of a block scalar, the "|"
// or ">" with its indicators.
func blockHeader(tk *token.Token) bool {
	return tk != nil && (tk.Type == token.LiteralType || tk.Type == token.FoldedType)
}

// countBreaksOnce returns tks, the tokens of go-yaml's lexer for src,
// with each CRLF that ends a comment or that stands in a quoted scalar
// counted as one line break. It also counts the line breaks that the
// lexer skips after a double-quoted scalar, in the cases that
// [skippedBreaks] and [quoteBreaks] name.
//
// The lexer ends a comment at its first "\r" or "\n", and it writes that
// character into the Origin of the comment. For a comment that a CRLF
// ends, it then reads the "\n" as a line break of its own. It counts a
// line for the "\r" and one more for the "\n". It writes the "\n" at the
// start of the Origin of the next token. So for "a: # c\r\nb: 1", the
// comment holds " # c\r", the key holds "\nb", and the lexer places the
// key on the third line. The Origin of a "?" or a ":" holds only that
// indicator, so the lexer drops the "\n" before such a token.
//
// CountBreaksOnce writes the "\n" into the Origin of the comment, and it
// leaves it out of the start of the Origin of the next token. The tokens
// then hold the CRLF in the comment, as for a comment that a "\n" alone
// ends. A comment that a "\r" alone ends keeps its reading. So when the
// Origin of the next token does not start with the "\n",
// countBreaksOnce finds the line of the comment in src. It then changes
// the comment only when that line ends with the text of the comment and
// a CRLF.
//
// The lexer also counts two line breaks for each CRLF in a quoted
// scalar, as [quoteBreaks] describes. So it places the key z of
// "a: 'a\r\n  b'\r\nz: 1" on the fourth line.
//
// The lexer skips a rune after a double-quoted scalar for some tabs in
// the scalar, as [quoteBreaks] describes. When it skips a line break and
// only blanks follow on the next line, it reads that line as the rest of
// the line of the scalar. So it places the key c of
// "a: \"t\tb\"\n\nc: 1" on the second line, and the Origin of c holds
// only one "\n".
//
// The lexer counts those lines twice in the line of an error inside a
// quoted scalar too, as [faultBreaks] describes.
//
// CountBreaksOnce numbers the line of each token one lower for each line
// that the lexer counted twice before the token, and one higher for each
// line break that the lexer skipped before the token, as
// [skippedBreaks] counts them. It leaves the offsets alone, because the
// lexer counts each rune of such a CRLF once in the offsets, and it
// counts each skipped rune too.
func countBreaksOnce(src string, tks token.Tokens) token.Tokens {
	lines := srcLines{src: src}
	// The lines that the lexer counted twice, up to the token.
	extra := 0
	// The offset in src right after the last double-quoted scalar that
	// quoteBreaks found in src.
	after := 0
	// The line of src where that scalar ends, and the count of the runes
	// by which the lexer numbers the columns of that line too high.
	aheadLine, ahead := 0, 0

	for _, tk := range tks {
		tk.Position.Line -= extra

		if tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
			columnAhead := 0
			if tk.Position.Line == aheadLine {
				columnAhead = ahead
			}

			read := quoteBreaks(tk, &lines, after, columnAhead)
			if read.end >= 0 {
				after = read.end

				// A scalar that ends on the line where the last one ended
				// does not move the columns of that line.
				if line := lines.line(read.end - 1); line != aheadLine {
					aheadLine, ahead = line, read.ahead
				}
			}

			extra += read.breaks - skippedBreaks(src, read, tk.Next)

			continue
		}

		if tk.Type == token.InvalidType {
			breaks := faultBreaks(tk, &lines)
			tk.Position.Line -= breaks
			extra += breaks

			continue
		}

		if tk.Type != token.CommentType || !strings.HasSuffix(tk.Origin, "\r") {
			continue
		}

		switch {
		case tk.Next != nil && strings.HasPrefix(tk.Next.Origin, "\n"):
			tk.Next.Origin = tk.Next.Origin[1:]
		case !lines.crlfAt(tk.Position.Line, strings.TrimLeft(tk.Origin, " \t\r\n")):
			continue
		}

		tk.Origin += "\n"
		extra++
	}

	return tks
}

// quoteBreaks returns what go-yaml's lexer read of tk, a quoted scalar of
// the lexer. The count of the breaks holds the CRLFs in tk that the lexer
// counted as two line breaks. For a double-quoted scalar that quoteBreaks
// finds in the source, the result also holds the offset right after the
// closing quote, the count of the runes after that quote that the lexer
// skips, and the count of the runes by which the lexer numbers the
// columns of the line of that quote too high. For any other scalar, the
// offset is -1 and the counts are 0. Lines finds the source of tk, and
// the scalar starts at offset from of the source or later. Ahead is the
// count of the runes by which the lexer numbers the column of tk too
// high.
//
// In a quoted scalar, the lexer counts a line for each "\r" and for each
// "\n" of the text, so it counts two lines for a CRLF. It counts one line
// for a CRLF that a "\\" escapes in a double-quoted scalar, as in
// "\"a\\\r\n  b\"". The Origin of the token holds the blanks and the
// line breaks before the scalar, which the lexer counts as other tokens
// count them. So quoteBreaks counts the CRLFs from the quote that opens
// the scalar on.
//
// The Origin of a double-quoted scalar does not hold the "x", the "u",
// or the "U" of a "\\x", a "\\u", or a "\\U" escape, or the runes that
// the lexer takes as its digits. The lexer does not check those runes,
// so a "\\" can stand among them. So the Origin of "\"\\x41\\\r\n b\""
// reads as an escaped "\\" before a CRLF, and in "\"\\x5\\\r\n b\"" the
// "\\" before the CRLF is a digit of the escape. QuoteBreaks reads the
// escapes in the source of the scalar instead, as [doubleQuoteBreaks]
// reads them. It tries each quote on the line of tk as the opening quote
// of the scalar, from offset from and from the column of tk on. When the
// source after none of them matches the Origin, quoteBreaks reads the
// escapes in the Origin, as [originBreaks] reads them. A quote earlier on
// the line can match too, such as a quote inside an earlier scalar with
// the same text. So quoteBreaks skips each quote before the column of
// tk, and countBreaksOnce passes the offset after the last scalar that
// quoteBreaks found as from.
//
// The lexer numbers the column of tk too high when tk follows, on its
// line, the end of an earlier double-quoted scalar whose last line break
// is an escaped CR, as in "k: [\"a\\\r\n  b\", \"t\tb\tc\"\r\n\r\n ]". At
// an escaped CR, the lexer goes on to the next line and then counts the
// runes of the escape after the "\\" in the column. So it numbers each
// later column of that line two runes high after a "\\\r\n" and one rune
// high after a "\\\r". QuoteBreaks takes the column of tk ahead runes
// lower, and countBreaksOnce passes that count as ahead. So that
// countBreaksOnce learns where such a scalar ends, quoteBreaks reads the
// source of each double-quoted scalar whose Origin holds a "\r".
//
// The lexer moves one rune further in the input than in the scalar for
// each tab of a double-quoted scalar that some rune other than a blank
// follows on its line. A tab that a quote follows right away does not
// move it, and neither does a tab at the start of a line of the scalar.
// The lexer then goes on past the closing quote with that many runes
// skipped. So it skips one rune after the scalar for each such tab, as in
// "\"t\tb\"". QuoteBreaks reads the source of each double-quoted scalar
// whose Origin holds a tab too.
func quoteBreaks(tk *token.Token, lines *srcLines, from, ahead int) doubleQuote {
	quote := byte('\'')
	if tk.Type == token.DoubleQuoteType {
		quote = '"'
	}

	start := strings.IndexByte(tk.Origin, quote)
	if start < 0 {
		return doubleQuote{end: -1}
	}

	text := tk.Origin[start+1:]
	if quote == '\'' || !strings.Contains(text, "\r") && !strings.Contains(text, "\t") {
		return doubleQuote{breaks: strings.Count(text, "\r\n"), end: -1}
	}

	lineFrom, line, ok := lines.text(tk.Position.Line)

	// The lexer numbers the column of the opening quote right, or one
	// rune low after a tag on the line, once the column is taken ahead
	// runes lower.
	first := max(0, from-lineFrom)
	if column, ok := runesLen(line, max(0, tk.Position.Column-1-ahead)); ok {
		first = max(first, column)
	}

	for i := first; ok && i < len(line); i++ {
		if line[i] != '"' {
			continue
		}

		if read, ok := doubleQuoteBreaks(lines.src, lineFrom+i+1, text, false); ok {
			return read
		}
	}

	return doubleQuote{breaks: originBreaks(text), end: -1}
}

// quoteFaults holds the quotes that open a scalar for each error that
// go-yaml's lexer raises at a fault inside a quoted scalar.
var quoteFaults = map[string]string{
	"found unexpected document separator":                                       `'"`,
	"tab character cannot be used for indentation in single-quoted text":        `'`,
	"tab character cannot be used for indentation in double-quoted text":        `"`,
	"not enough length for escaped UTF-16 character":                            `"`,
	"not enough length for escaped UTF-16 surrogate pair":                       `"`,
	"found unexpected character after high surrogate for UTF-16 surrogate pair": `"`,
	"found unexpected low surrogate after high surrogate":                       `"`,
	"not enough length for escaped UTF-32 character":                            `"`,
}

// faultBreaks returns the count of the CRLFs in tk that the lexer counted
// as two line breaks. Tk is an Invalid token that the lexer raised at a
// fault inside a quoted scalar. FaultBreaks returns 0 for each other
// Invalid token. Lines finds the source of tk.
//
// The lexer stops a quoted scalar at a fault, such as a document marker
// that opens a line of the scalar or a tab that indents one. The Origin
// of the Invalid token holds the scalar up to the fault, and the Position
// of the token is the place of the fault. So the lexer counts each CRLF
// of the scalar twice in the line of the token too, and the error of
// "'a\r\n...\r\n'" names the third line. A scalar that lacks its
// closing quote runs to the end of the input, and the lexer places its
// Invalid token at the opening quote. FaultBreaks returns 0 for such a
// token.
//
// For a double-quoted scalar, faultBreaks reads the escapes in the
// source, as [quoteBreaks] reads them. The Position of tk does not name
// the opening quote, so faultBreaks finds that quote after the token
// before tk, as [openingQuote] finds it. It takes the quote when the
// source after it matches the Origin of tk and the lexer counts the lines
// from that quote to the line of tk. Otherwise faultBreaks reads the
// escapes in the Origin, as [originBreaks] reads them. So faultBreaks
// reads the source of the scalar once.
func faultBreaks(tk *token.Token, lines *srcLines) int {
	quotes, ok := quoteFaults[tk.Error]
	if !ok && strings.HasPrefix(tk.Error, "found unknown escape character ") {
		quotes, ok = `"`, true
	}

	start := strings.IndexAny(tk.Origin, quotes)
	if !ok || start < 0 {
		return 0
	}

	text := tk.Origin[start+1:]
	if tk.Origin[start] == '\'' || !strings.Contains(text, "\r\n") {
		return strings.Count(text, "\r\n")
	}

	if quote, ok := openingQuote(tk.Prev, lines); ok {
		read, matched := doubleQuoteBreaks(lines.src, quote+1, text, true)
		if matched && lines.line(quote)+read.counted == tk.Position.Line {
			return read.breaks
		}
	}

	return originBreaks(text)
}

// openingQuote returns the offset in the source of the opening quote of
// a double-quoted scalar. Prev is the token that the lexer read before
// the scalar, and a nil prev stands for the start of the source. Lines
// finds the source of prev. OpeningQuote takes the first rune after prev
// that is not a blank or a line break, and it reports false when that
// rune is not a double quote.
//
// The lexer writes into the Origin of a token the blanks and the line
// breaks before the token, and then the text of the token. So the Origin
// of the scalar starts where the Origin of prev ends. The line of prev
// counts each line break once. Its column names the start of the text of
// prev, or a column before it. The lexer numbers the column of each token
// after a tag on the same line one rune low. So the anchor name x of
// "!t &x" stands at column 7 instead of 8. OpeningQuote takes the first
// match of the text of the Origin of prev on the line of prev from that
// column on. It reports false when the line does not hold the text. The
// Origin of a quoted scalar leaves out the digits of each escape, for
// example.
func openingQuote(prev *token.Token, lines *srcLines) (int, bool) {
	i := 0

	if prev != nil {
		from, ok := lines.column(prev.Position.Line, prev.Position.Column)
		if !ok {
			return 0, false
		}

		text := strings.TrimLeft(prev.Origin, " \t\r\n")
		if !strings.HasPrefix(lines.src[from:], text) {
			// The column of prev runs low after a tag on its line, so
			// search the rest of the line for the text of prev.
			start, line, _ := lines.text(prev.Position.Line)
			end := min(start+len(line)+len(text), len(lines.src))

			at := strings.Index(lines.src[from:end], text)
			if at < 0 {
				return 0, false
			}

			from += at
		}

		i = from + len(text)
	}

	for i < len(lines.src) && strings.IndexByte(" \t\r\n", lines.src[i]) >= 0 {
		i++
	}

	return i, i < len(lines.src) && lines.src[i] == '"'
}

// doubleQuote holds what go-yaml's lexer reads of a quoted scalar in its
// input, as [quoteBreaks] and [doubleQuoteBreaks] read it.
type doubleQuote struct {
	// The count of the CRLFs in the scalar that the lexer counts as two
	// line breaks.
	breaks int
	// The count of the line breaks that the lexer counts in the scalar.
	counted int
	// The offset in the input right after the closing quote.
	end int
	// The count of the runes after the closing quote that the lexer
	// skips.
	skip int
	// The count of the runes by which the lexer numbers the columns too
	// high on the line of the closing quote.
	ahead int
}

// skippedBreaks returns the count of the line breaks that go-yaml's lexer
// skipped after a double-quoted scalar. Read holds what the lexer read of
// the scalar in src, as [quoteBreaks] describes. The scalar ends at offset
// read.end of src, and the lexer skipped the next read.skip runes. Next is
// the token after the scalar.
//
// SkippedBreaks counts the skipped runes only when they hold a line break
// and nothing but blanks and line breaks. It also checks that only blanks
// follow them up to the next line break or the end of src. The lexer then
// reads the tokens after them as it reads them when it skips nothing,
// apart from the line numbers. A "\r" that the lexer skipped before a
// "\n" that it read does not count, because the lexer counts that "\n".
//
// SkippedBreaks writes the skipped line breaks at the start of the Origin
// of next when that Origin starts with a line break. The Origin then
// holds the line breaks before next as when the lexer skips nothing. The
// Origin of a "?" or a ":" holds only that indicator, so it stays as it
// is.
//
// Otherwise, skippedBreaks returns 0, and the tokens keep the reading of
// the lexer. Skipped blanks change nothing. A line after a skipped line
// break that holds other text reads as the rest of the line of the
// scalar, as in "a: \"t\tb\"\nc: 1", and skipped text other than
// blanks is lost, as in "[\"t\tb\"]".
func skippedBreaks(src string, read doubleQuote, next *token.Token) int {
	end := read.end
	if read.skip == 0 || end < 0 {
		return 0
	}

	n, ok := runesLen(src[end:], read.skip)
	if !ok {
		n = len(src) - end
	}

	skipped := src[end : end+n]
	if strings.Trim(skipped, " \t\r\n") != "" || !strings.ContainsAny(skipped, "\r\n") {
		return 0
	}

	if rest := blanksEnd(src, end+n); rest < len(src) && src[rest] != '\r' && src[rest] != '\n' {
		return 0
	}

	var breaks strings.Builder

	lines := 0

	for i := end; i < end+n; i++ {
		switch {
		case src[i] == '\n':
			lines++
		case src[i] == '\r' && !strings.HasPrefix(src[i+1:], "\n"):
			lines++
		case src[i] != '\r':
			continue
		}

		breaks.WriteByte(src[i])
	}

	if next != nil && (strings.HasPrefix(next.Origin, "\n") || strings.HasPrefix(next.Origin, "\r")) {
		next.Origin = breaks.String() + next.Origin
	}

	return lines
}

// doubleQuoteBreaks returns what go-yaml's lexer reads of the
// double-quoted scalar whose text starts at offset i of src, after the
// opening quote. It reads src as the lexer reads it, and it reports false
// when the lexer would write an Origin other than origin for the text up
// to the closing quote. When partial is true, origin holds the text up to
// a fault of the lexer, and doubleQuoteBreaks reads src up to the end of
// origin. The result then holds the counts of the line breaks up to the
// fault, and an offset of 0.
//
// The lexer reads a "\\" before a CRLF as an escape of the CRLF. It takes
// the next 2 runes after a "\\x" as the digits of the escape, and it
// reads the "x" of a "\\x" that fewer than 3 runes follow as a letter.
// It takes the next 4 runes after a "\\u", or the next 10 for a high
// surrogate, which a "\\u" and a low surrogate follow. It takes the next
// 8 runes after a "\\U". It leaves the blanks after a tab out of the
// Origin when only blanks follow the tab on its line and some other rune
// stands before the tab on that line. When some other rune follows such a
// tab on its line, the lexer skips a rune after the closing quote, unless
// a quote follows the tab right away.
func doubleQuoteBreaks(src string, i int, origin string, partial bool) (doubleQuote, bool) {
	breaks, skip := 0, 0
	// The line breaks that the lexer counts.
	counted := 0
	// The runes by which the lexer numbers the columns of the current line
	// too high.
	ahead := 0
	// Whether only blanks stand between the last line break and i.
	lineStart := false
	// The offset of the first rune after the last tab that is not a
	// blank. A run of tabs and spaces shares it.
	blanks := 0

	for i < len(src) {
		if partial && origin == "" {
			return doubleQuote{breaks: breaks, counted: counted}, true
		}

		c := src[i]
		// The text that the lexer writes into the Origin for the rune at
		// i, and the length of the text of src that it reads.
		kept, n := src[i:i+1], 1

		switch {
		case c == '"':
			read := doubleQuote{breaks: breaks, counted: counted, end: i + 1, skip: skip, ahead: ahead}

			return read, !partial && origin == `"`

		case c == '\\':
			kept, n = escape(src[i:])
			if n == 0 {
				// At a fault, the Origin ends with the "\\" of the escape
				// that the lexer rejects.
				return doubleQuote{breaks: breaks, counted: counted}, partial && origin == "\\"
			}

			lineStart = strings.HasPrefix(kept, "\\\r") || kept == "\\\n"
			if lineStart {
				counted++
				// At an escaped CR, the lexer goes on to the next line and
				// then counts the runes after the "\\" in the column.
				ahead = 0
				if kept != "\\\n" {
					ahead = len(kept) - 1
				}
			}

		case c == '\r' || c == '\n':
			if strings.HasPrefix(src[i:], "\r\n") {
				kept, n = "\r\n", 2
				breaks++
			}

			counted += n
			lineStart = true
			ahead = 0

		case c == '\t' && !lineStart:
			if blanks <= i {
				blanks = blanksEnd(src, i+1)
			}

			switch {
			case blanks == len(src) || src[blanks] == '\r' || src[blanks] == '\n':
				n = blanks - i
			case src[i+1] != '"':
				skip++
			}

		case c != ' ' && c != '\t':
			_, n = utf8.DecodeRuneInString(src[i:])
			kept = src[i : i+n]
			lineStart = false
		}

		var ok bool

		origin, ok = strings.CutPrefix(origin, kept)
		if !ok {
			return doubleQuote{}, false
		}

		i += n
	}

	return doubleQuote{breaks: breaks, counted: counted}, partial && origin == ""
}

// escape returns the text that go-yaml's lexer writes into the Origin for
// the escape that opens s, and the length of the text of s that it
// reads, as [doubleQuoteBreaks] describes. It returns a length of 0 for
// an escape that the lexer rejects.
func escape(s string) (string, int) {
	if len(s) < 2 {
		return "", 0
	}

	switch s[1] {
	case '0', 'a', 'b', 't', 'n', 'v', 'f', 'r', 'e', ' ', '"', '/', '\\', 'N', '_', 'L', 'P', '\t', '\n':
		return s[:2], 2
	case '\r':
		if strings.HasPrefix(s[2:], "\n") {
			return s[:3], 3
		}

		return s[:2], 2

	case 'x':
		if n, ok := runesLen(s[1:], 3); ok {
			return s[:1], 1 + n
		}

		return s[:2], 2

	case 'u':
		n, ok := runesLen(s[1:], 5)
		if ok && hexValue(s[2:1+n]) >= 0xD800 && hexValue(s[2:1+n]) <= 0xDBFF {
			n, ok = runesLen(s[1:], 11)
		}

		if ok {
			return s[:1], 1 + n
		}

	case 'U':
		if n, ok := runesLen(s[1:], 9); ok {
			return s[:1], 1 + n
		}
	}

	return "", 0
}

// runesLen returns the length in bytes of the first n runes of s. It
// reports false when s holds fewer than n runes.
func runesLen(s string, n int) (int, bool) {
	size := 0

	for range n {
		if size >= len(s) {
			return 0, false
		}

		_, w := utf8.DecodeRuneInString(s[size:])
		size += w
	}

	return size, true
}

// blanksEnd returns the offset of the first rune of src at offset i or
// later that is not a space or a tab, or the length of src when only
// blanks follow i.
func blanksEnd(src string, i int) int {
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}

	return i
}

// hexValue returns the value of the hex digits of s, as go-yaml's lexer
// reads them. The lexer does not check the digits, so a rune that is not
// a hex digit adds its distance from "0".
func hexValue(s string) int {
	sum := 0

	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'F':
			sum = sum<<4 + int(r-'A') + 10
		case r >= 'a' && r <= 'f':
			sum = sum<<4 + int(r-'a') + 10
		default:
			sum = sum<<4 + int(r-'0')
		}
	}

	return sum
}

// originBreaks returns the count of the CRLFs in text, the Origin of a
// double-quoted scalar after its opening quote, that no "\\" escapes. It
// reads each "\\" and the rune after it as an escape.
func originBreaks(text string) int {
	breaks := 0

	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '\\' && strings.HasPrefix(text[i+1:], "\r\n"):
			i += 2
		case text[i] == '\\':
			i++
		case strings.HasPrefix(text[i:], "\r\n"):
			breaks++
			i++
		}
	}

	return breaks
}

// srcLines finds the lines of src. It cuts src into lines at the first
// call to one of its methods, so a pass over tokens that never calls one
// does not cut src.
type srcLines struct {
	src string
	// The text of src cut after each "\n".
	texts []string
	// The index in texts of the text that ends each line of src, counted
	// from zero, or -1 for a line that a "\r" alone ends.
	ends []int
	// The offset in src of the start of each line of src.
	starts []int
}

// crlfAt reports whether line n of src, counted from one, ends with
// text, the text of a comment up to its "\r", and a "\n".
func (l *srcLines) crlfAt(n int, text string) bool {
	end, ok := l.end(n)

	return ok && strings.HasSuffix(end, "\n") && strings.HasSuffix(end[:len(end)-1], text)
}

// text returns the offset in src of the start of line n, counted from
// one, and the text of the line without its line break. It reports false
// for a line past the end of src.
func (l *srcLines) text(n int) (int, string, bool) {
	if l.texts == nil {
		l.cut()
	}

	if n < 1 || n > len(l.starts) {
		return 0, "", false
	}

	from, end := l.starts[n-1], len(l.src)
	if n < len(l.starts) {
		// The line break that ends the line stands right before the
		// start of the next line, and a "\r" can stand before its "\n".
		end = l.starts[n] - 1
		if l.src[end] == '\n' && end > from && l.src[end-1] == '\r' {
			end--
		}
	}

	return from, l.src[from:end], true
}

// column returns the offset in src of the rune at column c of line n,
// both counted from one. It reports false for a place past the last rune
// of the line before its line break.
func (l *srcLines) column(n, c int) (int, bool) {
	from, text, ok := l.text(n)
	if !ok || c < 1 {
		return 0, false
	}

	size, ok := runesLen(text, c-1)
	if !ok || size >= len(text) {
		return 0, false
	}

	return from + size, true
}

// line returns the line of src, counted from one, that holds offset i of
// src.
func (l *srcLines) line(i int) int {
	if l.texts == nil {
		l.cut()
	}

	n, _ := slices.BinarySearch(l.starts, i+1)

	return n
}

// end returns the text of src that ends line n, counted from one, with
// the line break that ends it. It reports false for a line that a "\r"
// alone ends, and for a line past the end of src.
func (l *srcLines) end(n int) (string, bool) {
	if l.texts == nil {
		l.cut()
	}

	if n < 1 || n > len(l.ends) || l.ends[n-1] < 0 {
		return "", false
	}

	return l.texts[l.ends[n-1]], true
}

// cut fills texts, ends, and starts. A "\r" that a "\n" does not follow
// ends a line too, so one text can hold more than one line. Each such
// line ends inside its text, and ends holds -1 for it.
func (l *srcLines) cut() {
	l.texts = strings.SplitAfter(l.src, "\n")
	l.ends = make([]int, 0, len(l.texts))
	l.starts = make([]int, 1, len(l.texts))

	for i, text := range l.texts {
		crs := strings.Count(text, "\r") - strings.Count(text, "\r\n")
		for range crs {
			l.ends = append(l.ends, -1)
		}

		l.ends = append(l.ends, i)
	}

	for i := range len(l.src) {
		if l.src[i] == '\n' || l.src[i] == '\r' && !strings.HasPrefix(l.src[i+1:], "\n") {
			l.starts = append(l.starts, i+1)
		}
	}
}
