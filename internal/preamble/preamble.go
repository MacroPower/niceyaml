// Package preamble holds the rule for where the preamble of a YAML
// document ends and its content begins.
//
// The preamble is the run of tokens before the first token of content. It
// holds comments, the "---" and "..." markers, and the tokens of each
// directive line, such as a %YAML or %TAG line. Package docparse and the
// schema directive scan both find the end of the preamble with [Len], so
// they agree on which comments come before content.
//
//	content := tks[preamble.Len(tks):]
package preamble

import "github.com/goccy/go-yaml/token"

// Len returns the number of tokens at the start of tks before the first
// token of content. Comments, the "---" and "..." markers, and the tokens
// of each directive line, such as a %YAML or %TAG line, count as preamble.
// A nil token does not end the preamble, so the number includes it. A
// stream without content is all preamble.
//
// The lexer splits a directive line into a directive token and the tokens
// that hold its value. Those value tokens have the types of content
// tokens, so Len counts every token on the line of a directive as
// preamble. The first token with a position on another line ends the
// directive line.
//
// A comment or a marker without a position counts as preamble and does not
// end the directive line. A directive token without a position also counts
// as preamble, but it ends the directive line before it. Len does not know
// the line of that token, so it counts the value tokens after it as
// content. Every other token without a position counts as content, because
// Len cannot tell whether it is on the directive line.
func Len(tks token.Tokens) int {
	inDirective, directiveLine := false, 0

	for i, tk := range tks {
		if tk == nil {
			continue
		}

		if tk.Type == token.DirectiveType {
			inDirective = tk.Position != nil
			if inDirective {
				directiveLine = tk.Position.Line
			}

			continue
		}

		if inDirective && tk.Position != nil {
			if tk.Position.Line == directiveLine {
				continue
			}

			inDirective = false
		}

		switch tk.Type {
		case token.CommentType, token.DocumentHeaderType, token.DocumentEndType:
			continue

		default:
			return i
		}
	}

	return len(tks)
}
