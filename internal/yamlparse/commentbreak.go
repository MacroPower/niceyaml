package yamlparse

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
)

// lex returns the tokens of go-yaml's lexer for src, with the offsets,
// the lines, and the columns that [lexLines] repairs. The tokens hold the
// error that [tabAfterEscapedCRs] finds for a tab after an escaped CR.
// The "#" of each comment counts in the offsets, as [countCommentMarks]
// counts it.
func lex(src string) token.Tokens {
	tks, crs := lexLines(src)

	return countCommentMarks(tabAfterEscapedCRs(src, tks, crs))
}

// maxLexPasses is the count of the passes of go-yaml's lexer after which
// [lexLines] stops the search for pads.
const maxLexPasses = 8

// lexLines returns the tokens of go-yaml's lexer for src, with the text
// that the lexer skips after a double-quoted scalar read, as [padQuotes]
// describes. LexLines repairs the lines and the columns as
// [countBreaksOnce] repairs them. The offsets around each block scalar
// count the runes of src, and a comment on the header line of a block
// scalar takes the column of its "#", as [countBlockHeaders] counts
// them. That pass also places the text of each block scalar on its line
// and column. LexLines also returns the escapes that countBreaksOnce
// finds, at their offsets in src.
//
// LexLines lexes src at most maxLexPasses times. When the search for pads
// does not end by then, lexLines keeps the reading of the lexer for src.
func lexLines(src string) (token.Tokens, crEscapes) {
	var pads []quotePad

	// The offsets of the guessed pads that the lexer did not skip.
	wrong := map[int]bool{}

	// The count of the pads that lexLines kept after the last pass that
	// did not find a pad again.
	kept := 0

	for range maxLexPasses {
		input := padQuotes(src, pads)
		tks := countBlockHeaders(lexer.Tokenize(input))
		skips, crs := countBreaksOnce(input, tks)

		more, j, ok := addPads(src, pads, skips)

		switch {
		case ok && len(more) == len(pads):
			crs.at = unpadOffsets(crs.at, pads)

			return dropPads(input, tks, skips), crs

		case ok:

		case pads[j].guess:
			wrong[pads[j].at] = true

		case len(more) <= kept:
			// The pass kept no more pads than the last pass that dropped
			// one, so the lexer read the text before a pad in another way.
			return lexPlain(src)

		default:
			kept = len(more)
		}

		pads = guessPads(src, more, wrong)
	}

	return lexPlain(src)
}

// lexPlain returns the tokens of go-yaml's lexer for src without pads,
// with the repairs of [countBreaksOnce], and the escapes that
// countBreaksOnce finds.
func lexPlain(src string) (token.Tokens, crEscapes) {
	tks := countBlockHeaders(lexer.Tokenize(src))
	_, crs := countBreaksOnce(src, tks)

	return tks, crs
}

// quotePad is a run of spaces that [lexLines] writes after a
// double-quoted scalar, in the input of go-yaml's lexer.
type quotePad struct {
	// The offset in the source where the spaces go.
	at int
	// The count of the spaces.
	size int
	// Whether [guessPads] guessed the pad.
	guess bool
}

// padQuotes returns src with the spaces of each of pads written in at
// its offset. Pads are in the order of their offsets.
//
// For some tabs in a double-quoted scalar, go-yaml's lexer skips one
// rune after the closing quote, as [quoteBreaks] describes. It never
// reads that rune. So it loses the "," of "[\"t\tb\", c]" and the ":" of
// "{\"t\tb\": 1}", and it refuses both inputs. It loses the "]" of
// "[\"t\tb\"]" too. It loses the line break of "a: \"t\tb\"\nd: 2" and
// reads d as text on the line of the scalar, so it refuses the input. It
// loses the "y" of "a: \"\t\tx\"y", which YAML refuses.
//
// So [lexLines] writes a space after such a scalar for each rune that the
// lexer skips there, as [padAt] places the spaces. The lexer skips the
// spaces and reads the text after them as it reads the text after a
// scalar without such tabs. [dropPads] then takes the spaces out of the
// positions of the tokens. The lexer also skips each blank right after
// the closing quote, and lexLines writes no space for those runes. The
// lexer reads a tab there in another way than YAML. It refuses the tab
// of "\"ab\"\t: 1" before the ":", for example, but it reads
// "\"a\tb\"\t: 1", because it skips that tab.
//
// The lexer reads the line breaks that it skips before a blank line as
// it reads them without a skip, apart from the lines of the later
// tokens. [countBreaksOnce] counts those line breaks, as [skippedBreaks]
// describes, and lexLines writes no spaces for them. The lexer refuses a
// tab on a line of its own, so it reads "k: \"a\tb\"\n\t\nz: 1" only
// because it skips the line break before the tab.
//
// LexLines finds the scalars in the tokens of the lexer, as
// [countBreaksOnce] finds them. The runes that the lexer skips can hide a
// later scalar from that search, such as a scalar on the line after a
// skipped line break, or a scalar whose opening quote the lexer skips. So
// lexLines lexes src again with the pads that it found, until the search
// finds no more scalars. For each scalar whose opening quote the lexer
// skips, lexLines guesses the pad, as [guessPads] guesses it. So the
// scalars of "[\"a\tb\tc\",\"a\tb\tc\"]" take one more lex, not one each.
//
// A pad can also change how the lexer reads the text after it. In
// "k: [\"a\tb\"]\nj: x {\"c\td\"}", the lexer skips the "]". So it reads
// the second line in the flow sequence, and it skips a rune after the
// scalar "\"c\td\"". With the pad after "\"a\tb\"", the lexer reads the
// "]", and it reads "x {\"c\td\"}" as a plain scalar. The pad after the
// second scalar then stands in the plain scalar. So when the search does
// not find a pad again, lexLines keeps the pads before it, as [addPads]
// returns them. LexLines then lexes src again. The lexer reads the text
// before a pad in the same way in each pass that keeps the pads before
// it. So each pass that drops a pad keeps more pads than the last pass
// that dropped one. Each such pad takes one more lex.
func padQuotes(src string, pads []quotePad) string {
	if len(pads) == 0 {
		return src
	}

	var sb strings.Builder

	done := 0

	for _, pad := range pads {
		sb.WriteString(src[done:pad.at])
		sb.WriteString(strings.Repeat(" ", pad.size))

		done = pad.at
	}

	sb.WriteString(src[done:])

	return sb.String()
}

// padAt returns the offset in src of the pad after a double-quoted
// scalar that ends at offset end of src, and the count of the spaces of
// the pad. The lexer skips skip runes after the scalar. The pad follows
// the blanks right after the scalar, and it holds a space for each
// skipped rune past them, as [padQuotes] describes.
func padAt(src string, end, skip int) (int, int) {
	blanks := min(blanksEnd(src, end)-end, skip)

	return end + blanks, skip - blanks
}

// addPads returns pads with a pad for each scalar of skips that no pad
// follows yet and that needs one, as [padAt] places it. Skips are the
// scalars that the lexer skips runes after in the input that pads went
// into, as [countBreaksOnce] returns them. AddPads writes the spaces of
// the pad of each scalar into skips, or 0 for a scalar without a pad.
//
// AddPads reports false when a pad does not follow one of skips. It also
// reports false when the lexer skips a count of runes after a pad other
// than the count of its spaces. It then returns only the pads before the
// first such pad, with a pad for each scalar of skips before it, and the
// index of that pad in pads.
func addPads(src string, pads []quotePad, skips []quoteSkip) ([]quotePad, int, bool) {
	var (
		more []quotePad
		// The spaces of the pads before pads[j].
		shift int
		j     int
	)

	for i := range skips {
		at, size := padAt(src, skips[i].end-shift, skips[i].skip)
		skips[i].pad = size

		if j < len(pads) && pads[j].at <= at {
			if pads[j].at != at || pads[j].size != size {
				return more, j, false
			}

			more = append(more, quotePad{at: at, size: size})
			shift += size
			j++

			continue
		}

		if size > 0 {
			more = append(more, quotePad{at: at, size: size})
		}
	}

	return more, j, j == len(pads)
}

// guessPads returns pads with a guessed pad for each double-quoted
// scalar whose opening quote the lexer skips in the place of a pad of
// pads. It guesses a pad for a scalar whose quote the lexer skips in the
// place of a guessed pad too. Only blanks, line breaks, and the
// indicators ",:[]{}?-" stand before such a quote among the skipped
// runes. GuessPads reads each such scalar in src, as
// [doubleQuoteBreaks] reads it, and places its pad as [padAt] places it.
// Wrong holds the offsets of the guessed pads that the lexer did not
// skip, and guessPads does not guess them again.
//
// The lexer reads the text after the skipped quote in another way, so
// the search of [countBreaksOnce] does not find the scalar. Without the
// guess, each such scalar takes one more lex. GuessPads reads each
// scalar of "[\"a\tb\tc\",\"a\tb\tc\"]" after the first, because the lexer
// skips the ",\"" after each scalar.
func guessPads(src string, pads []quotePad, wrong map[int]bool) []quotePad {
	more := slices.Clone(pads)

	padded := make(map[int]bool, len(pads))
	for _, pad := range pads {
		padded[pad.at] = true
	}

	for _, pad := range pads {
		for {
			quote, ok := hiddenQuote(src, pad)
			if !ok {
				break
			}

			read, ok := doubleQuoteBreaks(src, quote+1, "", matchNone)
			if !ok || read.skip == 0 || blankBreaks(src, read.end, read.skip) {
				break
			}

			at, size := padAt(src, read.end, read.skip)
			if size == 0 || wrong[at] || padded[at] {
				break
			}

			pad = quotePad{at: at, size: size, guess: true}
			padded[at] = true

			more = append(more, pad)
		}
	}

	slices.SortFunc(more, func(a, b quotePad) int {
		return cmp.Compare(a.at, b.at)
	})

	return more
}

// hiddenQuote returns the offset of the first double quote among the
// runes of src that go-yaml's lexer skips in the place of pad. It reports
// false when a rune other than a blank, a line break, or one of the
// indicators ",:[]{}?-" stands before that quote, or when the runes hold
// no double quote.
func hiddenQuote(src string, pad quotePad) (int, bool) {
	n, ok := runesLen(src[pad.at:], pad.size)
	if !ok {
		n = len(src) - pad.at
	}

	for i := pad.at; i < pad.at+n; i++ {
		switch {
		case src[i] == '"':
			return i, true
		case strings.IndexByte(" \t\r\n,:[]{}?-", src[i]) < 0:
			return 0, false
		}
	}

	return 0, false
}

// unpadOffsets returns at, offsets in the input that pads went into, as
// offsets in the source, in place. At is in order.
func unpadOffsets(at []int, pads []quotePad) []int {
	// The spaces of the pads before pads[j].
	shift, j := 0, 0

	for k, a := range at {
		for j < len(pads) && pads[j].at+shift < a {
			shift += pads[j].size
			j++
		}

		at[k] = a - shift
	}

	return at
}

// dropPads returns tks, the tokens of go-yaml's lexer for src, with the
// spaces of each pad of [padQuotes] taken out of their positions. Each
// of skips is a scalar of tks that the lexer skips runes after in src,
// with the spaces of its pad. The lexer counts those spaces in the
// offsets of the later tokens.
//
// The lexer moves its column one further for each tab of a scalar that
// it skips a rune for, and each line break of the scalar starts the
// column again. It does not count the skipped runes in the columns. So
// the columns of the later tokens on the line of the closing quote run
// high by the tabs on that line, and low by the skipped runes. For
// "{\"a\tb\nc\": 1}", the lexer places the ":" at its column in src. For
// "{\"a\tb\nc\"\t: 1}", it places the ":" one column left of its column
// in src, because it skips the tab without a pad.
func dropPads(src string, tks token.Tokens, skips []quoteSkip) token.Tokens {
	if len(skips) == 0 {
		return tks
	}

	lines := srcLines{src: src}

	// The spaces of the pads before the token, the line of the last
	// scalar of skips, and the columns too many of the tokens after it on
	// that line.
	spaces, line, columns := 0, 0, 0
	k := 0

	for _, tk := range tks {
		if tk.Position.Line != line {
			columns = 0
		}

		tk.Position.Offset -= spaces
		tk.Position.Column -= columns

		if k < len(skips) && skips[k].tk == tk {
			if at := lines.line(skips[k].end); at != line {
				line, columns = at, 0
			}

			spaces += skips[k].pad
			columns += skips[k].lineSkip - skips[k].skip + skips[k].pad
			k++
		}
	}

	return tks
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
// the exception. The lexer counts the whole header line, with the "#" of
// that comment, in the offsets. So countCommentMarks leaves such a comment
// out of the count, and [countBlockHeaders] repairs the offsets around it.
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

// quoteSkip is a double-quoted scalar that go-yaml's lexer skips runes
// after, as [countBreaksOnce] finds it.
type quoteSkip struct {
	// The token of the scalar.
	tk *token.Token
	// The offset in the source right after the closing quote.
	end int
	// The count of the runes after the closing quote that the lexer
	// skips.
	skip int
	// The count of those runes that come from tabs on the line of the
	// closing quote.
	lineSkip int
	// The count of the spaces of the pad after the scalar, as [addPads]
	// writes it.
	pad int
}

// countBreaksOnce changes tks, the tokens of go-yaml's lexer for src, so
// that each CRLF that ends a comment or that stands in a quoted scalar
// counts as one line break. It returns each double-quoted scalar of tks
// that the lexer skips runes after, as [quoteBreaks] finds it in src,
// apart from the scalars of [skippedBreaks]. It numbers each column after
// a CRLF that a "\\" escapes in a double-quoted scalar from the start of
// its line.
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
// The lexer counts those lines twice in the line of an error inside a
// quoted scalar too, as [faultBreaks] describes.
//
// CountBreaksOnce numbers the line of each token one lower for each line
// that the lexer counted twice before the token. It leaves the offsets
// alone, because the lexer counts each rune of such a CRLF once in the
// offsets.
//
// After a "\\" that escapes a CRLF in a double-quoted scalar, the lexer
// numbers the columns of the next line two too high, as [doubleQuote]
// describes. So it numbers the column of each later token on that line
// two too high, and the column of an error at a fault on that line. The
// error of the unknown escape of "a: \"\\\r\n\\q\"" names column 4, but
// the "q" stands at column 2. CountBreaksOnce numbers the column of each
// token on such a line two lower, and one lower after a "\\" before a
// "\r" alone. It does so before it reads a quoted scalar on that line,
// so [quoteBreaks] starts its search at the right column.
//
// The lexer skips runes after a double-quoted scalar for some tabs in
// the scalar, as [quoteBreaks] describes. When it skips a line break, it
// places each later token one line too high. CountBreaksOnce counts the
// line breaks that the lexer skips before a blank line, as
// [skippedBreaks] counts them. For each other skipped line break, the
// lexer also numbers the columns of the later tokens on the next line
// from the start of the line of the scalar. So countBreaksOnce searches
// for a later scalar on the line below the line of the lexer, and from
// the column of the scalar on that line. It leaves the lines of the
// tokens as the lexer numbers them, because [lexLines] lexes src again
// with the skipped runes read.
//
// CountBreaksOnce also returns each escape of a "\r" in the
// double-quoted scalars that quoteBreaks, faultBreaks, or
// [unclosedEscapes] finds in src.
func countBreaksOnce(src string, tks token.Tokens) ([]quoteSkip, crEscapes) {
	lines := srcLines{src: src}
	crs := crEscapes{}
	// The lines that the lexer counted twice, up to the token.
	extra := 0
	// The offset in src right after the last double-quoted scalar that
	// quoteBreaks found in src.
	after := 0
	// The line breaks that the lexer skipped before the token.
	var skipped lexerSkips

	// The line where the lexer numbers the columns too high, and the
	// count of the columns too many.
	shiftLine, shift := 0, 0

	var skips []quoteSkip

	for i, tk := range tks {
		raw := tk.Position.Line
		tk.Position.Line -= extra

		if tk.Type == token.InvalidType {
			// The lexer places an Invalid token at a fault inside a quoted
			// scalar, so the line breaks of the scalar up to the fault move
			// the token too.
			read := faultBreaks(tk, &lines)
			tk.Position.Line -= read.breaks
			extra += read.breaks

			if read.shift > 0 {
				shiftLine, shift = tk.Position.Line, read.shift
			}

			crs.add(read, i)
			crs.add(unclosedEscapes(tk, &lines), i)
		}

		if tk.Position.Line == shiftLine {
			tk.Position.Column -= shift
		}

		if tk.Type == token.InvalidType {
			continue
		}

		if tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
			n, column := skipped.place(&lines, tk, raw)

			read := quoteBreaks(tk, n, column, &lines, after)
			extra += read.breaks

			crs.add(read, i)

			if read.shift > 0 {
				shiftLine, shift = tk.Position.Line+read.counted-read.breaks, read.shift
			}

			if read.end < 0 {
				continue
			}

			after = read.end

			if n := skippedBreaks(src, read, tk.Next); n > 0 {
				extra -= n
			} else if read.skip > 0 {
				skips = append(skips, quoteSkip{
					tk: tk, end: read.end, skip: read.skip, lineSkip: read.lineSkip,
				})
				skipped.add(&lines, read, raw)
			}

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

	return skips, crs
}

// quoteBreaks returns what go-yaml's lexer read of tk, a quoted scalar of
// the lexer. The count of the breaks holds the CRLFs in tk that the lexer
// counted as two line breaks. For a double-quoted scalar that quoteBreaks
// finds in the source, the result also holds the offset right after the
// closing quote and the count of the runes after that quote that the
// lexer skips. For any other scalar, the offset is -1 and the count is 0.
// Lines finds the source of tk. The scalar starts on line n of the
// source, counted from one, at offset from of the source or later. It
// starts at the given column of that line or later, counted from one.
// The result holds the columns that the lexer counts too many on the
// last line of the scalar too, as [doubleQuote] describes.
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
// reads them. It tries each quote on line n as the opening quote of the
// scalar, from offset from and from the column on. When the
// source after none of them matches the Origin, quoteBreaks reads the
// escapes in the Origin, as [originBreaks] reads them. A quote earlier on
// the line can match too, such as a quote inside an earlier scalar with
// the same text. So quoteBreaks skips each quote before the column, and
// countBreaksOnce passes the column of tk as the column and the offset
// after the last scalar that quoteBreaks found as from.
//
// The lexer moves one rune further in the input than in the scalar for
// each tab of a double-quoted scalar that some rune other than a blank
// follows on its line. A tab that a quote follows right away does not
// move it, and neither does a tab at the start of a line of the scalar.
// The lexer then goes on past the closing quote with that many runes
// skipped. So it skips one rune after the scalar for each such tab, as in
// "\"t\tb\"". QuoteBreaks reads the source of each double-quoted scalar
// whose Origin holds a "\r" or a tab.
//
// A double-quoted scalar whose last line break is an escaped CR starts
// its last line at a column that the lexer numbers too high, as
// [doubleQuote] describes. So a token after that scalar on the line gets
// a column that runs high too, and countBreaksOnce lowers it before it
// passes tk to quoteBreaks.
func quoteBreaks(tk *token.Token, n, column int, lines *srcLines, from int) doubleQuote {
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

	lineFrom, line, ok := lines.text(n)

	// The column of the opening quote is right, or one rune low after a
	// tag on the line. CountBreaksOnce lowers the column that the lexer
	// numbers too high after an escaped CR.
	first := max(0, from-lineFrom)
	if at, ok := runesLen(line, column-1); ok {
		first = max(first, at)
	}

	for i := first; ok && i < len(line); i++ {
		if line[i] != '"' {
			continue
		}

		if read, ok := doubleQuoteBreaks(lines.src, lineFrom+i+1, text, matchWhole); ok {
			return read
		}
	}

	return originBreaks(text)
}

// quoteFaults holds the quotes that open a scalar for each error that
// go-yaml's lexer raises at a fault inside a quoted scalar.
var quoteFaults = map[string]string{
	"found unexpected document separator":                                `'"`,
	"tab character cannot be used for indentation in single-quoted text": `'`,
	doubleQuoteTab: `"`,
	"not enough length for escaped UTF-16 character":                            `"`,
	"not enough length for escaped UTF-16 surrogate pair":                       `"`,
	"found unexpected character after high surrogate for UTF-16 surrogate pair": `"`,
	"found unexpected low surrogate after high surrogate":                       `"`,
	"not enough length for escaped UTF-32 character":                            `"`,
}

// faultBreaks returns what go-yaml's lexer read of tk up to the fault,
// as [doubleQuote] describes, with an offset of -1. Tk is an Invalid
// token that the lexer raised at a fault inside a quoted scalar.
// FaultBreaks returns zero counts for each other Invalid token. Lines
// finds the source of tk.
//
// The lexer stops a quoted scalar at a fault, such as a document marker
// that opens a line of the scalar or a tab that indents one. The Origin
// of the Invalid token holds the scalar up to the fault, and the Position
// of the token is the place of the fault. So the lexer counts each CRLF
// of the scalar twice in the line of the token too, and the error of
// "'a\r\n...\r\n'" names the third line. A scalar that lacks its
// closing quote runs to the end of the input, and the lexer places its
// Invalid token at the opening quote. FaultBreaks returns zero counts
// for such a token.
//
// For a double-quoted scalar, faultBreaks reads the escapes in the
// source, as [quoteBreaks] reads them. The Position of tk does not name
// the opening quote, so faultBreaks finds that quote after the token
// before tk, as [openingQuote] finds it. It takes the quote when the
// source after it matches the Origin of tk and the lexer counts the lines
// from that quote to the line of tk. Otherwise faultBreaks reads the
// escapes in the Origin, as [originBreaks] reads them. So faultBreaks
// reads the source of the scalar once.
func faultBreaks(tk *token.Token, lines *srcLines) doubleQuote {
	quotes, ok := quoteFaults[tk.Error]
	if !ok && strings.HasPrefix(tk.Error, "found unknown escape character ") {
		quotes, ok = `"`, true
	}

	start := strings.IndexAny(tk.Origin, quotes)
	if !ok || start < 0 {
		return doubleQuote{end: -1}
	}

	text := tk.Origin[start+1:]
	if tk.Origin[start] == '\'' || !strings.Contains(text, "\r") {
		return doubleQuote{breaks: strings.Count(text, "\r\n"), end: -1}
	}

	if quote, ok := openingQuote(tk.Prev, lines); ok {
		read, matched := doubleQuoteBreaks(lines.src, quote+1, text, matchFault)
		if matched && lines.line(quote)+read.counted == tk.Position.Line {
			read.end = -1

			return read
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
//
// After a "\\" before a "\r" in a double-quoted scalar, the lexer counts
// the line break. It then counts the "\r", and the "\n" of a CRLF, as
// runes of the new line. So it numbers the column of each rune of that
// line one too high for the "\r" and one more for the "\n". It numbers
// the column of each token after the scalar on that line the same way. A
// "\\" before a "\n" alone, and a line break that no "\\" escapes, start
// the new line at column 1.
type doubleQuote struct {
	// The offset in the input of the "\\" of each escape of a "\r", in
	// order.
	crs []int
	// The count of the CRLFs in the scalar that the lexer counts as two
	// line breaks.
	breaks int
	// The count of the line breaks that the lexer counts in the scalar.
	counted int
	// The columns that the lexer counts too many on the last line of the
	// scalar.
	shift int
	// The offset in the input right after the closing quote.
	end int
	// The count of the runes after the closing quote that the lexer
	// skips.
	skip int
	// The count of the runes of skip that come from tabs on the last
	// line of the scalar.
	lineSkip int
	// Whether a tab stands among the blanks that open a line after an
	// escape of a "\r".
	tab bool
}

// skippedBreaks returns the count of the line breaks that go-yaml's lexer
// skipped after a double-quoted scalar. Read holds what the lexer read of
// the scalar in src, as [quoteBreaks] describes. The scalar ends at offset
// read.end of src, and the lexer skipped the next read.skip runes. Next is
// the token after the scalar.
//
// SkippedBreaks counts the skipped runes only when [blankBreaks] reports
// true for them. The lexer then reads the tokens after them as it reads
// them when it skips nothing, apart from the line numbers. So it places
// the key c of "a: \"t\tb\"\n\nc: 1" on the second line, and the Origin
// of c holds only one "\n". A "\r" that the lexer skipped before a "\n"
// that it read does not count, because the lexer counts that "\n".
//
// SkippedBreaks writes the skipped line breaks at the start of the Origin
// of next when that Origin starts with a line break. The Origin then
// holds the line breaks before next as when the lexer skips nothing. The
// Origin of a "?" or a ":" holds only that indicator, so it stays as it
// is. Otherwise, skippedBreaks returns 0.
func skippedBreaks(src string, read doubleQuote, next *token.Token) int {
	end := read.end
	if read.skip == 0 || end < 0 || !blankBreaks(src, end, read.skip) {
		return 0
	}

	n, ok := runesLen(src[end:], read.skip)
	if !ok {
		n = len(src) - end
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

// blankBreaks reports whether the skip runes of src after offset end
// hold a line break and nothing but blanks and line breaks, and only
// blanks follow them up to the next line break or the end of src.
func blankBreaks(src string, end, skip int) bool {
	n, ok := runesLen(src[end:], skip)
	if !ok {
		n = len(src) - end
	}

	skipped := src[end : end+n]
	if strings.Trim(skipped, " \t\r\n") != "" || !strings.ContainsAny(skipped, "\r\n") {
		return false
	}

	rest := blanksEnd(src, end+n)

	return rest == len(src) || src[rest] == '\r' || src[rest] == '\n'
}

// skippedLines returns the count of the line breaks that go-yaml's lexer
// skips after a double-quoted scalar of src. Read holds what the lexer
// reads of the scalar, as [quoteBreaks] describes. The scalar ends at
// offset read.end of src, and the lexer skips the next read.skip runes.
// A "\r" that the lexer skips before a "\n" does not count, because the
// "\n" ends the line.
func skippedLines(src string, read doubleQuote) int {
	n, ok := runesLen(src[read.end:], read.skip)
	if !ok {
		n = len(src) - read.end
	}

	lines := 0

	for i := read.end; i < read.end+n; i++ {
		if src[i] == '\n' || src[i] == '\r' && !strings.HasPrefix(src[i+1:], "\n") {
			lines++
		}
	}

	return lines
}

// lexerSkips holds the line breaks that go-yaml's lexer skips after
// double-quoted scalars, up to a token of the lexer, for
// [countBreaksOnce].
type lexerSkips struct {
	// The count of the line breaks.
	breaks int
	// The line of the lexer that holds the text after the last of the
	// line breaks, or 0.
	blind int
	// The offset in the source where the lexer starts to number the
	// columns of line blind.
	from int
}

// place returns the line of the source, counted from one, that holds
// tk, a token of the lexer whose line the lexer numbered as raw. Tk
// stands after the line breaks of s. Place also returns the column of tk
// on that line. It counts the line breaks of s in the line. When tk
// stands on line blind, it takes the runes of the source before that line
// from offset from on out of the column. Lines finds the source.
func (s *lexerSkips) place(lines *srcLines, tk *token.Token, raw int) (int, int) {
	n, column := tk.Position.Line+s.breaks, tk.Position.Column
	if raw != s.blind {
		return n, column
	}

	if start, _, ok := lines.text(n); ok && start > s.from {
		column -= utf8.RuneCountInString(lines.src[s.from:start])
	}

	return n, column
}

// add adds the line breaks that the lexer skips after a double-quoted
// scalar to s. Read holds what the lexer reads of the scalar, as
// [quoteBreaks] describes, and the lexer numbered the line of the scalar
// as raw. Lines finds the source.
//
// When the lexer skips a line break, it reads the next line as more text
// of the line of the scalar. So it numbers the columns of the next line
// from the start of the line of the closing quote. A scalar can start on
// line blind and hold only text without a line break. That line of the
// lexer then starts where it started before.
func (s *lexerSkips) add(lines *srcLines, read doubleQuote, raw int) {
	n := skippedLines(lines.src, read)
	if n == 0 {
		return
	}

	if raw != s.blind || read.counted > 0 {
		s.from, _, _ = lines.text(lines.line(read.end - 1))
	}

	s.breaks += n
	s.blind = raw + read.counted
}

// quoteMatch names how [doubleQuoteBreaks] checks the text of a
// double-quoted scalar against an Origin of go-yaml's lexer.
type quoteMatch int

const (
	// MatchWhole checks the text up to the closing quote.
	matchWhole quoteMatch = iota
	// MatchFault checks the text up to a fault of the lexer, where the
	// Origin ends.
	matchFault
	// MatchNone does not check the text, and it reads the text up to the
	// closing quote.
	matchNone
)

// doubleQuoteBreaks returns what go-yaml's lexer reads of the
// double-quoted scalar whose text starts at offset i of src, after the
// opening quote. It reads src as the lexer reads it, and it reports false
// when the lexer would write an Origin other than origin for the text up
// to the closing quote. When match is matchFault, origin holds the text
// up to a fault of the lexer, and doubleQuoteBreaks reads src up to the
// end of origin. The result then holds the counts of the line breaks up
// to the fault, and an offset of 0. When match is matchNone,
// doubleQuoteBreaks reports false only when the lexer finds no closing
// quote.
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
func doubleQuoteBreaks(src string, i int, origin string, match quoteMatch) (doubleQuote, bool) {
	partial := match == matchFault

	read := doubleQuote{}
	// Whether only blanks stand between the last line break and i.
	lineStart := false
	// The offset of the first rune after the last tab that is not a
	// blank. A run of tabs and spaces shares it.
	blanks := 0

	for i < len(src) {
		if partial && origin == "" {
			return read, true
		}

		c := src[i]
		// The text that the lexer writes into the Origin for the rune at
		// i, and the length of the text of src that it reads.
		kept, n := src[i:i+1], 1

		switch {
		case c == '"':
			read.end = i + 1

			return read, match == matchNone || !partial && origin == `"`

		case c == '\\':
			kept, n = escape(src[i:])
			if n == 0 {
				// At a fault, the Origin ends with the "\\" of the escape
				// that the lexer rejects.
				return read, partial && origin == "\\"
			}

			switch {
			case strings.HasPrefix(kept, "\\\r"):
				// The lexer counts the "\r" and the "\n" after the "\\" as
				// columns of the new line.
				read.counted++
				read.shift = n - 1
				read.lineSkip = 0
				read.crs = append(read.crs, i)
				lineStart = true

			case kept == "\\\n":
				read.counted++
				read.shift = 0
				read.lineSkip = 0
				lineStart = true

			default:
				lineStart = false
			}

		case c == '\r' || c == '\n':
			if strings.HasPrefix(src[i:], "\r\n") {
				kept, n = "\r\n", 2
				read.breaks++
			}

			read.counted += n
			read.shift = 0
			read.lineSkip = 0
			lineStart = true

		case c == '\t' && !lineStart:
			if blanks <= i {
				blanks = blanksEnd(src, i+1)
			}

			switch {
			case blanks == len(src) || src[blanks] == '\r' || src[blanks] == '\n':
				n = blanks - i
			case src[i+1] != '"':
				read.skip++
				read.lineSkip++
			}

		case c == '\t' && read.shift > 0:
			// Only blanks stand before the tab on its line, and an escape
			// of a "\r" ends the line before.
			read.tab = true

		case c != ' ' && c != '\t':
			_, n = utf8.DecodeRuneInString(src[i:])
			kept = src[i : i+n]
			lineStart = false
		}

		if match != matchNone {
			var ok bool

			origin, ok = strings.CutPrefix(origin, kept)
			if !ok {
				return doubleQuote{}, false
			}
		}

		i += n
	}

	return read, partial && origin == ""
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

// originBreaks returns what go-yaml's lexer read of text, the Origin of
// a double-quoted scalar after its opening quote, as [doubleQuote]
// describes, with an offset of -1. It reads each "\\" and the rune after
// it as an escape, and a "\\" before a CRLF as an escape of the CRLF.
func originBreaks(text string) doubleQuote {
	read := doubleQuote{end: -1}

	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '\\' && strings.HasPrefix(text[i+1:], "\r\n"):
			read.counted++
			read.shift = 2
			i += 2

		case text[i] == '\\' && strings.HasPrefix(text[i+1:], "\r"):
			read.counted++
			read.shift = 1
			i++

		case text[i] == '\\':
			if strings.HasPrefix(text[i+1:], "\n") {
				read.counted++
				read.shift = 0
			}

			i++

		case strings.HasPrefix(text[i:], "\r\n"):
			read.breaks++
			read.counted += 2
			read.shift = 0
			i++

		case text[i] == '\r' || text[i] == '\n':
			read.counted++
			read.shift = 0
		}
	}

	return read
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
