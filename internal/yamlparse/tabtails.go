package yamlparse

import (
	"slices"
	"strings"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
)

// snippetContext is the number of lines that go-yaml's snippet shows
// before and after the lines of the token of the error.
const snippetContext = 3

// handOnTabTails moves the token of the syntax error of err onto clones of
// the tokens that the snippet of the error reads. Some tokens on the lines
// that the snippet shows above its caret end with a line break and blanks
// that hold a tab. When the text of the next token starts on the line of
// those blanks, the clone of such a token hands the blanks to the front of
// the next clone.
//
// The scanner of internal/yamlscan can end a token with the tabs that open
// the next line, as the invalid token "b\n\t" of "\na: |\n\tb\n\tc\n"
// ends.
//
// Go-yaml's snippet trims spaces and line breaks from the end of the last
// token above the caret. It shows them with the token after it. But it
// keeps tabs there. So it shows the tab of that line above the caret.
// Below the caret, it then shows the rest of the line again with the same
// number. The snippet of the clones shows each line once.
//
// The snippet shows each line of the token of the error above the caret,
// the line of its own tail too. So that token keeps its tail. The tokens
// below the caret join into lines whatever Origin holds the blanks.
//
// Go-yaml's snippet walks the Prev links back from the token of the error
// to the first token on the lines of context before it. It then walks the
// Next links forward from there, and from the last token above the caret.
// The parser does not keep those links in step around its implicit nulls.
// So handOnTabTails looks for such tokens along the Next links from the
// first token of the snippet and from the token of the error.
//
// It clones only the tokens of those walks, through the lines of context
// after the token of the error. A link between two of those tokens joins
// their clones, and the other links of the clones point to the tokens of
// the caller. So the parse leaves the Origins of the tokens of the caller
// as they are. An error without such a token keeps its token.
func handOnTabTails(err error) {
	var syntax *errors.SyntaxError

	if !errors.As(err, &syntax) || syntax.Token == nil || syntax.Token.Position == nil {
		return
	}

	errTk := syntax.Token
	last := lastCaretLine(errTk)

	first := errTk
	for first.Prev != nil && onLines(first.Prev, errTk.Position.Line-snippetContext, last) {
		first = first.Prev
	}

	var movers []*token.Token

	for _, start := range []*token.Token{first, errTk.Next} {
		for tk := start; onLines(tk, 0, last); tk = tk.Next {
			if tk != errTk && tabTail(tk) != "" && !slices.Contains(movers, tk) {
				movers = append(movers, tk)
			}
		}
	}

	if len(movers) == 0 {
		return
	}

	clones := map[*token.Token]*token.Token{}

	add := func(tk *token.Token) {
		if _, ok := clones[tk]; !ok {
			clones[tk] = tk.Clone()
		}
	}

	for tk := errTk; tk != first; tk = tk.Prev {
		add(tk)
	}

	add(first)

	for _, start := range []*token.Token{first.Next, errTk.Next} {
		for tk := start; onLines(tk, 0, last+snippetContext); tk = tk.Next {
			add(tk)
		}
	}

	for _, tk := range movers {
		add(tk.Next)
	}

	for _, clone := range clones {
		if c, ok := clones[clone.Prev]; ok {
			clone.Prev = c
		}

		if c, ok := clones[clone.Next]; ok {
			clone.Next = c
		}
	}

	for _, tk := range movers {
		clone := clones[tk]
		tail := tabTail(tk)

		clone.Origin = strings.TrimSuffix(clone.Origin, tail)
		clone.Next.Origin = tail + clone.Next.Origin
	}

	syntax.Token = clones[errTk]
}

// onLines reports whether tk starts on a line between from and to,
// inclusive.
func onLines(tk *token.Token, from, to int) bool {
	return tk != nil && tk.Position != nil && tk.Position.Line >= from && tk.Position.Line <= to
}

// lastCaretLine returns the last line that go-yaml's snippet shows above
// its caret for an error at tk. That line holds the end of the Origin of
// tk, apart from a line break and spaces that end the Origin.
func lastCaretLine(tk *token.Token) int {
	text := strings.TrimLeft(tk.Origin, "\r\n")
	line := tk.Position.Line + strings.Count(text, "\n") + strings.Count(text, "\r") - strings.Count(text, "\r\n")

	if end := strings.TrimRight(text, " "); strings.HasSuffix(end, "\n") || strings.HasSuffix(end, "\r") {
		line--
	}

	return line
}

// tabTail returns the blanks after the last line break of the Origin of tk
// when they hold a tab and the text of the next token starts on their
// line. It returns "" for every other token.
func tabTail(tk *token.Token) string {
	if tk.Next == nil {
		return ""
	}

	cut := strings.LastIndexAny(tk.Origin, "\r\n")
	if cut < 0 {
		return ""
	}

	tail := tk.Origin[cut+1:]
	if strings.Trim(tail, " \t") != "" || !strings.Contains(tail, "\t") {
		return ""
	}

	next := strings.TrimLeft(tk.Next.Origin, " \t")
	if strings.HasPrefix(next, "\r") || strings.HasPrefix(next, "\n") {
		return ""
	}

	return tail
}
