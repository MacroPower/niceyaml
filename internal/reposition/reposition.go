// Package reposition shifts the positions of a token stream in place, so a
// stream cut from a longer one counts its lines from 1.
//
// [go.jacobcolvin.com/niceyaml/tokens.ResetPositions] clones a stream and
// shifts the clones with this package. A caller that holds the only
// reference to a stream, such as the stream that
// [go.jacobcolvin.com/niceyaml/tokens.Tokenize] returns, can shift it
// without cloning it.
package reposition

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
)

// Reset shifts the positions of the tokens of tks as
// [go.jacobcolvin.com/niceyaml/tokens.ResetPositions] shifts those of its
// clones. It returns the tokens in order and drops nil tokens. The Next
// and Prev of the tokens link them to each other and not to any token
// outside the result.
//
// Reset changes the tokens and the slice of tks in place, and the result
// shares the memory of tks. So pass it a stream that nothing else reads,
// such as the stream that
// [go.jacobcolvin.com/niceyaml/tokens.Tokenize] returns.
func Reset(tks token.Tokens) token.Tokens {
	if len(tks) == 0 {
		return tks
	}

	// The anchor is the first token that holds text, or the first empty
	// token when no token holds text. Its position and the whitespace
	// before that position give the position where the joined Origins
	// start. A stream whose tokens all hold whitespace alone has no
	// anchor, so every token moves to where the lexer starts a fresh
	// stream.
	startLine, startCol, startOffset := 1, 1, 1

	var (
		ws     strings.Builder
		anchor *token.Token
		lead   string
	)

	for _, tk := range tks {
		if tk == nil || tk.Position == nil {
			continue
		}

		// An empty token shares the position of the text after it. The
		// whitespace that opens the Origin of that text comes before this
		// position, and ws does not hold it yet. So an empty token anchors
		// the shift only when no token holds text.
		if tk.Origin == "" {
			if anchor == nil {
				anchor, lead = tk, ws.String()
			}

			continue
		}

		// The position names the rune where the text starts, after the
		// whitespace and line breaks that open the Origin. A token whose
		// Origin holds whitespace alone does not anchor the shift, but its
		// whitespace still comes before the text of the anchor.
		trimmed := strings.TrimLeft(tk.Origin, " \t\r\n")
		if trimmed == "" {
			ws.WriteString(tk.Origin)

			continue
		}

		// Join the whitespace before counting it, so a "\r" that ends one
		// Origin and a "\n" that opens the next count as one CRLF break.
		anchor, lead = tk, ws.String()+tk.Origin[:len(tk.Origin)-len(trimmed)]

		break
	}

	if anchor != nil {
		lastLine := lead[strings.LastIndexAny(lead, "\r\n")+1:]

		startLine = anchor.Position.Line - lineend.CountBreaks(lead)
		startCol = anchor.Position.Column - len(lastLine)
		startOffset = anchor.Position.Offset - len(lead)
	}

	// Each token lands at or before its index in tks, so the result can
	// reuse the memory of tks.
	result := tks[:0]

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		switch {
		case tk.Position == nil:
		case anchor == nil:
			tk.Position.Line, tk.Position.Column, tk.Position.Offset = 1, 1, 1
		default:
			tk.Position.Line = tk.Position.Line - startLine + 1
			if tk.Position.Line == 1 {
				tk.Position.Column = tk.Position.Column - startCol + 1
			}

			tk.Position.Offset = tk.Position.Offset - startOffset + 1
		}

		result.Add(tk)
	}

	clear(tks[len(result):])

	// When the caller cut tks before the end of a longer stream, the last
	// token still links to a token after it. The tokens without text that
	// end tks then share the position of text that tks does not hold.
	if len(result) > 0 && result[len(result)-1].Next != nil {
		endTrailing(result)
	}

	// Add rewires only the links between the tokens of the result, so the
	// first and last token can still link to tokens outside it. Remove
	// those links so the result stands alone.
	if len(result) > 0 {
		result[0].Prev = nil
		result[len(result)-1].Next = nil
	}

	return result
}

// endTrailing moves the tokens that follow the last text of tks to the end
// of the last line of the joined Origins, before its final line ending.
// [go.jacobcolvin.com/niceyaml/tokens.Tokenize] places a token without
// text there when it follows the last text of a source.
//
// The lines, columns, and offsets of tks must count from 1 at the start of
// the joined Origins. Tokens with nil positions keep them. When none of
// the tokens holds text, endTrailing does not move any token.
func endTrailing(tks token.Tokens) {
	last := -1

	for i, tk := range tks {
		if tk.Position != nil && strings.Trim(tk.Origin, " \t\r\n") != "" {
			last = i
		}
	}

	if last < 0 || last == len(tks)-1 {
		return
	}

	var sb strings.Builder

	for _, tk := range tks {
		sb.WriteString(tk.Origin)
	}

	text := lineend.Trim(sb.String())
	line, col := lineend.Advance(1, 1, text)
	offset := utf8.RuneCountInString(text) + 1

	for _, tk := range tks[last+1:] {
		if tk.Position != nil {
			tk.Position.Line, tk.Position.Column, tk.Position.Offset = line, col, offset
		}
	}
}
