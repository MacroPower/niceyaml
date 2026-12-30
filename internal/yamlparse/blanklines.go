package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
)

// bareBlankLines moves the token of the syntax error of err onto clones of
// the tokens it links to. In the clone of the first token that holds text,
// each blank line in front of the text keeps only its line break.
//
// The scanner of internal/yamlscan gives the blank lines above the first
// text of the input to the token of that text, as in "\t\na\n: 1". The
// snippet of go-yaml's error trims spaces and line breaks from the front
// of the first token it shows, but not tabs. So it shows a tab line with
// the line number of the token, and it numbers each later line one too
// high. When the error stands at that token, it also puts the caret under
// the line below the token. The snippet of the clones shows the text on
// its own line, as the tokens of go-yaml's lexer show it.
//
// The clones run along the Prev links from the token of the error back to
// the first token. Their Prev links point to each other, so the parse
// leaves the Origins of the tokens of the caller as they are. An error
// whose tokens do not hold such a tab keeps its token. So does an error
// whose Prev links skip the first token that holds text.
func bareBlankLines(err error) {
	var syntax *errors.SyntaxError

	if !errors.As(err, &syntax) || syntax.Token == nil {
		return
	}

	head := syntax.Token
	for head.Prev != nil {
		head = head.Prev
	}

	text := head
	for text != nil && strings.Trim(text.Origin, " \t\r\n") == "" {
		text = text.Next
	}

	if text == nil {
		return
	}

	bare := bareLeadingLines(text.Origin)
	if bare == text.Origin {
		return
	}

	// Go-yaml's snippet walks the Prev links back from the token of the
	// error, so the clones follow those links. The parser does not keep
	// the Prev and Next links of its tokens in step around the tokens that
	// it inserts. SkipInsertedTokens repairs the links that the snippet
	// follows, but the Next links from the first token can still miss the
	// token of the error. The Prev links from that token reach the first
	// token. Each clone keeps its Next link, so the snippet reads the same
	// tokens forward.
	var errTk, later *token.Token

	reached := false

	for tk := syntax.Token; tk != nil; tk = tk.Prev {
		clone := tk.Clone()

		if tk == text {
			clone.Origin = bare
			reached = true
		}

		if later == nil {
			errTk = clone
		} else {
			later.Prev = clone
		}

		later = clone
	}

	if !reached {
		return
	}

	syntax.Token = errTk
}

// bareLeadingLines returns origin with each blank line in front of its
// text cut down to its line break. It keeps the indentation of the line
// that the text starts on. It returns an Origin that does not hold text as
// it is.
func bareLeadingLines(origin string) string {
	text := strings.TrimLeft(origin, " \t\r\n")
	if text == "" {
		return origin
	}

	lead := origin[:len(origin)-len(text)]
	cut := strings.LastIndexAny(lead, "\r\n") + 1

	breaks := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return r
		}

		return -1
	}, lead[:cut])

	return breaks + lead[cut:] + text
}
