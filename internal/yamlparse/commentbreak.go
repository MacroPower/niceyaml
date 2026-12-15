package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
)

// lex returns the tokens of go-yaml's lexer for src, with each CRLF that
// ends a comment counted as one line break, as [joinCommentBreaks] counts
// it, and with the "#" of each comment counted in the offsets, as
// [countCommentMarks] counts it.
func lex(src string) token.Tokens {
	return countCommentMarks(joinCommentBreaks(src, lexer.Tokenize(src)))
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

// joinCommentBreaks returns tks, the tokens of go-yaml's lexer for src,
// with each CRLF that ends a comment read as one line break.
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
// JoinCommentBreaks writes the "\n" into the Origin of the comment, and it
// leaves it out of the start of the Origin of the next token. It numbers
// the line of each later token one lower for each such comment before the
// token. The tokens then hold the CRLF in the comment, as for a comment
// that a "\n" alone ends. A comment that a "\r" alone ends keeps its
// reading. So when the Origin of the next token does not start with the
// "\n", joinCommentBreaks finds the line of the comment in src. It then
// changes the comment only when that line ends with the text of the
// comment and a CRLF. The lexer counts the line breaks of other text
// twice too, such as a CRLF in a quoted scalar. The line of a comment
// after such text then does not match src, and joinCommentBreaks leaves
// a comment before a "?" or a ":" there as the lexer reads it.
//
// JoinCommentBreaks leaves the offsets alone, because the lexer counts
// the "\n" of such a CRLF in the offset of the next token.
func joinCommentBreaks(src string, tks token.Tokens) token.Tokens {
	lines := srcLines{src: src}
	// The lines that the lexer counted twice, up to the token.
	extra := 0

	for _, tk := range tks {
		tk.Position.Line -= extra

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

// srcLines finds the lines of src. It cuts src into lines at the first
// call to [srcLines.crlfAt], so a pass over tokens that never calls it
// does not cut src.
type srcLines struct {
	src string
	// The text of src cut after each "\n".
	texts []string
	// The index in texts of the text that ends each line of src, counted
	// from zero, or -1 for a line that a "\r" alone ends.
	ends []int
}

// crlfAt reports whether line n of src, counted from one, ends with
// text, the text of a comment up to its "\r", and a "\n".
func (l *srcLines) crlfAt(n int, text string) bool {
	if l.texts == nil {
		l.cut()
	}

	if n < 1 || n > len(l.ends) || l.ends[n-1] < 0 {
		return false
	}

	end := l.texts[l.ends[n-1]]

	return strings.HasSuffix(end, "\n") && strings.HasSuffix(end[:len(end)-1], text)
}

// cut fills texts and ends in one pass over src. A "\r" that a "\n"
// does not follow ends a line too, so one text can hold more than one
// line. Each such line ends inside its text, and ends holds -1 for it.
func (l *srcLines) cut() {
	l.texts = strings.SplitAfter(l.src, "\n")
	l.ends = make([]int, 0, len(l.texts))

	for i, text := range l.texts {
		crs := strings.Count(text, "\r") - strings.Count(text, "\r\n")
		for range crs {
			l.ends = append(l.ends, -1)
		}

		l.ends = append(l.ends, i)
	}
}
