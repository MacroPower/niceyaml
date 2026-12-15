package yamlparse

import (
	"slices"
	"strings"

	"github.com/goccy/go-yaml/token"
)

// doubleQuoteTab is the error of go-yaml's lexer for a tab that indents a
// line of a double-quoted scalar.
const doubleQuoteTab = "tab character cannot be used for indentation in double-quoted text"

// unclosedDoubleQuote is the error of go-yaml's lexer for a double-quoted
// scalar that lacks its closing quote.
const unclosedDoubleQuote = "could not find end character of double-quoted text"

// crEscapes holds the escapes of a "\r" in the double-quoted scalars that
// [countBreaksOnce] finds in its input. The scalars include those that
// the lexer stops at a fault.
type crEscapes struct {
	// The offset in the input of the "\\" of each escape, in order.
	at []int
	// The index of the token of the scalar of each escape.
	token []int
	// Whether a tab stands among the blanks that open a line after one of
	// the escapes.
	tab bool
}

// add appends the escapes of a "\r" that read holds. Read is what the
// lexer read of the scalar of the token at index i.
func (crs *crEscapes) add(read doubleQuote, i int) {
	for _, at := range read.crs {
		crs.at = append(crs.at, at)
		crs.token = append(crs.token, i)
	}

	crs.tab = crs.tab || read.tab
}

// unclosedEscapes returns what go-yaml's lexer read of tk, as
// [doubleQuote] describes, when tk is the Invalid token of a
// double-quoted scalar that lacks its closing quote. It returns a zero
// result for each other token. Lines finds the source of tk.
//
// The Origin of such a token holds the scalar up to the end of the input.
// UnclosedEscapes finds the opening quote after the token before tk, as
// [openingQuote] finds it. It takes the quote when the source after it
// matches the Origin of tk. The lexer places the token at the opening
// quote, so [faultBreaks] leaves the token alone.
func unclosedEscapes(tk *token.Token, lines *srcLines) doubleQuote {
	if tk.Error != unclosedDoubleQuote {
		return doubleQuote{}
	}

	start := strings.IndexByte(tk.Origin, '"')
	if start < 0 {
		return doubleQuote{}
	}

	quote, ok := openingQuote(tk.Prev, lines)
	if !ok {
		return doubleQuote{}
	}

	read, ok := doubleQuoteBreaks(lines.src, quote+1, tk.Origin[start+1:], matchFault)
	if !ok {
		return doubleQuote{}
	}

	return read
}

// tabAfterEscapedCRs returns tks, the tokens of go-yaml's lexer for src as
// [lexLines] repairs them, with the error that the lexer raises for
// the LF form of each escaped CR. Crs holds the escapes of a "\r" in the
// double-quoted scalars of src.
//
// The lexer refuses a tab among the blanks that open a line of a
// double-quoted scalar when the tab does not pass the column of the node
// that holds the scalar. After a "\\" that escapes a CRLF, it numbers the
// columns of the next line two too high, as [doubleQuote] describes. So
// it accepts the tab of "a: \"x\\\r\n\ty\"", but it refuses the tab of
// "a: \"x\\\n\ty\"" at [2:1]. After a "\\" before a "\r" alone, it
// numbers those columns one too high.
//
// The lexer keeps the column of that node to itself. So when a tab
// follows an escape of a "\r" that way, tabAfterEscapedCRs lexes src
// again with a "\\" before a LF in the place of each escape of crs. The
// lexer can refuse such a tab there, as the first error of the tokens.
// TabAfterEscapedCRs then takes the tokens of that reading from the error
// on. It lexes them from the input with only the escapes before the tab
// in their LF form. So the tokens after the error hold the text of src.
// The Origin of the error holds the escapes as src holds them. The offset
// of each of these tokens counts the "\n" of each such CRLF.
//
// The lexer goes on past such a tab in src. So the tokens of src can hold
// a double-quoted scalar at the error, or the error of a later fault in
// that scalar. Such a fault can be an unknown escape, or the end of the
// input before the closing quote.
//
// TabAfterEscapedCRs keeps tks when the tokens of the two readings differ
// in type before the error. It also keeps tks when the error is not at a
// double-quoted scalar of tks or at a scalar whose escapes crs holds.
func tabAfterEscapedCRs(src string, tks token.Tokens, crs crEscapes) token.Tokens {
	if !crs.tab {
		return tks
	}

	lf, _ := lexLines(escapeLF(src, crs.at))

	i := 0
	for i < len(lf) && lf[i].Type != token.InvalidType {
		i++
	}

	if i == len(lf) || i >= len(tks) || lf[i].Error != doubleQuoteTab {
		return tks
	}

	if tks[i].Type != token.DoubleQuoteType && !slices.Contains(crs.token, i) {
		return tks
	}

	for j := range i {
		if lf[j].Type != tks[j].Type {
			return tks
		}
	}

	// The escapes of the scalars before the error, and of the scalar of
	// the error up to the tab.
	n := 0
	for n < len(crs.at) && crs.token[n] < i {
		n++
	}

	_, text, _ := strings.Cut(tks[i].Origin, `"`)
	_, lfText, _ := strings.Cut(lf[i].Origin, `"`)

	size, escapes, ok := escapesBefore(text, lfText)
	if !ok {
		return tks
	}

	at := crs.at[:n+escapes]
	tail, _ := lexLines(escapeLF(src, at))

	if len(tail) <= i || tail[i].Error != doubleQuoteTab {
		return tks
	}

	crlfs := 0

	for _, a := range at {
		if strings.HasPrefix(src[a+1:], "\r\n") {
			crlfs++
		}
	}

	for _, tk := range tail[i:] {
		tk.Position.Offset += crlfs
	}

	fault := tail[i]
	fault.Origin = fault.Origin[:strings.IndexByte(fault.Origin, '"')+1] + text[:size]
	fault.Value = fault.Origin

	fault.Prev = nil
	if i > 0 {
		fault.Prev = tks[i-1]
		tks[i-1].Next = fault
	}

	return append(tks[:i:i], tail[i:]...)
}

// escapeLF returns src with a "\\" before a LF in the place of the escape
// of a "\r" at each offset of at. The escape holds the "\r", and the "\n"
// of a CRLF.
func escapeLF(src string, at []int) string {
	var sb strings.Builder

	done := 0

	for _, a := range at {
		sb.WriteString(src[done:a])
		sb.WriteString("\\\n")

		done = a + 2
		if strings.HasPrefix(src[done:], "\n") {
			done++
		}
	}

	sb.WriteString(src[done:])

	return sb.String()
}

// escapesBefore returns the length of the prefix of text that lf holds.
// Lf writes each escape of a "\r" in that prefix in its LF form, as
// [escapeLF] writes it. EscapesBefore also returns the count of those
// escapes. Text and lf hold the Origin of a
// double-quoted scalar after its opening quote. EscapesBefore reports
// false when text does not hold such a prefix.
func escapesBefore(text, lf string) (int, int, bool) {
	i, escapes := 0, 0

	for j := 0; j < len(lf); {
		switch {
		case strings.HasPrefix(lf[j:], "\\\n") && strings.HasPrefix(text[i:], "\\\r\n"):
			i, j = i+3, j+2
			escapes++

		case strings.HasPrefix(lf[j:], "\\\n") && strings.HasPrefix(text[i:], "\\\r"):
			i, j = i+2, j+2
			escapes++

		case i < len(text) && text[i] == lf[j]:
			i, j = i+1, j+1

		default:
			return 0, 0, false
		}
	}

	return i, escapes, true
}
