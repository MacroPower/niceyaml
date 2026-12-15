package yamlparse

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// tokenize returns the tokens of go-yaml's lexer for src. A "?" that a
// line break or the end of src follows becomes a key indicator in them
// wherever YAML reads it as one.
//
// A plain scalar starts with "?" only when a character of the scalar
// follows it, and a line break is not such a character. So YAML reads a
// "?" before a line break as the indicator of an explicit key, as in
// "?\n  a: 1". Go-yaml's lexer reads that "?" as a plain scalar, but it
// reads a "?" before a space as an indicator. The scanner of
// internal/yamlscan reads each such "?" as YAML does. So tokenize lexes
// src with a space after each "?" that the scanner reads as a key
// indicator before a line break or the end of src. The lexer leaves that
// space out of the Origins of its tokens. The offset of each token after
// the space counts it, so tokenize takes one from that offset for each
// space before the token.
//
// The scanner reads src as runes, and it reads each byte that is not
// valid UTF-8 as the rune U+FFFD. So an Origin can hold more bytes than
// the text of src that it stands for, and tokenize finds that text rune
// by rune.
//
// The lexer can still read a "?" that takes a space as text of a
// scalar, as under an empty implicit key in ": |\n?\n  x". The space
// then stands in the text of the scalar. So when the lexer does not read
// each such "?" as a key indicator, tokenize returns the tokens of the
// lexer for src.
func tokenize(src string) token.Tokens {
	var (
		sb strings.Builder
		// The place of each "?" that takes a space, in the order of src.
		keys []token.Position
		// The bytes of src that the tokens so far stand for, and the bytes
		// before the end of the text that sb holds.
		off, done int
	)

	for _, tk := range yamlscan.Tokenize(src) {
		// The byte of src after the first "?" of the Origin, or 0.
		end := 0

		for _, r := range tk.Origin {
			got, size := utf8.DecodeRuneInString(src[off:])
			if size == 0 || got != r {
				// The Origins no longer follow src, so they do not tell
				// where a "?" stands in it.
				end = -1

				break
			}

			off += size

			if r == '?' && end == 0 {
				end = off
			}
		}

		if end < 0 || tk.Type == token.InvalidType {
			// The tokens after a fault, or after the Origins leave src,
			// do not tell where YAML reads a key indicator.
			break
		}

		// Besides the "?", the Origin of a key indicator holds only blanks
		// and line breaks.
		if tk.Type != token.MappingKeyType || end == 0 ||
			end < len(src) && src[end] != '\n' && src[end] != '\r' {
			continue
		}

		sb.WriteString(src[done:end])
		sb.WriteByte(' ')

		done = end

		keys = append(keys, *tk.Position)
	}

	if len(keys) == 0 {
		return lexer.Tokenize(src)
	}

	sb.WriteString(src[done:])

	tks := lexer.Tokenize(sb.String())

	// Each "?" that takes a space ends its line. So the lexer reads it as
	// a key indicator when the last token that starts on its line is a
	// key indicator. The lexer counts the columns after a tag one short,
	// so tokenize does not compare columns.
	spaces := 0
	for i, tk := range tks {
		tk.Position.Offset -= spaces

		if len(keys) > 0 && tk.Type == token.MappingKeyType &&
			tk.Position.Line == keys[0].Line &&
			(i+1 == len(tks) || tks[i+1].Position.Line > tk.Position.Line) {
			spaces++
			keys = keys[1:]
		}
	}

	if len(keys) > 0 {
		// The lexer did not read each "?" that takes a space as a key
		// indicator, such as a "?" on a line of a block scalar. The text
		// of a token then holds the space, so tokenize keeps the reading
		// of the lexer.
		return lexer.Tokenize(src)
	}

	return tks
}

// keepKeyIndents puts the blanks and the line breaks before each "?" that
// the lexer reads as a key indicator in front of the Origin of the "?",
// in the tokens that the snippet of err shows. It finds them in src, the
// text that the Origins of those tokens join to.
//
// The Origin of any other token of the lexer holds the blanks and the
// line breaks before the token. The Origin of a "?" holds only the "?",
// and no other token holds the text before it, as in "k:\n  ? A". The
// snippet of an error counts the line breaks of the Origins to number its
// lines. So without that text, the snippet shows the "?" on the line
// above, and it numbers each later line one too low.
//
// ParseBytes calls keepKeyIndents only after the parse fails, because the
// formatter of internal/yamldecode writes the text of a parsed node from
// the Origins of the lexer. The snippet starts at the token of err and
// walks back through Prev and forward through Next. An error can hold a
// copy of the tokens before its line, so keepKeyIndents follows the same
// links from the token of err.
//
// The parser inserts the token of an implicit null without a Prev at
// times, as for the empty value of "a: \nk:". The walk back then
// stops at that null, so the first token that keepKeyIndents reaches need
// not stand at the start of src. KeepKeyIndents skips each null, because
// the text " null" of a null does not stand in src. It finds the place of
// the first token that the lexer read from the offset of that token.
//
// The lexer leaves other text out of its Origins as well, such as the
// space before the ":" of "\"a\" : b" and the blanks after "---". When an
// Origin does not match the text of src at its place, keepKeyIndents
// finds the place of the next token from its offset in the same way.
//
// KeepKeyIndents stops at a token that the lexer could not read, such as
// the tab of "a\n \t\n". The tokens after it follow a fault of the lexer,
// so keepKeyIndents leaves them as the lexer read them, as tokenize does.
//
// The lexer drops the blanks before each line break from the Origin of a
// token, as in "k: \n  b". So keepKeyIndents drops them from the text that
// it puts in front of a "?". The snippet numbers the text before the first
// line break of its first token with the line of that token, so blanks
// there push each row of the snippet one line down.
func keepKeyIndents(src string, err error) {
	var yerr yaml.Error

	if !errors.As(err, &yerr) || yerr.GetToken() == nil {
		return
	}

	var tks []*token.Token

	for tk := yerr.GetToken(); tk != nil; tk = tk.Prev {
		tks = append(tks, tk)
	}

	slices.Reverse(tks)

	for tk := yerr.GetToken().Next; tk != nil; tk = tk.Next {
		tks = append(tks, tk)
	}

	var (
		off      int
		anchored bool
	)

	for _, tk := range tks {
		if tk.Type == token.InvalidType {
			return
		}

		if tk.Type == token.ImplicitNullType {
			continue
		}

		key := tk.Type == token.MappingKeyType && tk.Origin == "?"

		if !anchored {
			// The offset of a token counts the runes of src before its
			// first character, from one. The Origin holds the blanks and
			// the line breaks before that character, except for a "?",
			// whose blanks and line breaks keepKeyIndents takes from src.
			start, ok := runeOffset(src, tk.Position.Offset-1)
			if !ok {
				continue
			}

			if key {
				off = len(strings.TrimRight(src[:start], " \t\r\n"))
			} else {
				off = start - (len(tk.Origin) - len(strings.TrimLeft(tk.Origin, " \t\r\n")))
			}

			if off < 0 {
				continue
			}

			anchored = true
		}

		origin := tk.Origin

		if key {
			end := len(src) - len(strings.TrimLeft(src[off:], " \t\r\n"))
			if end > off && end < len(src) && src[end] == '?' {
				tk.Origin = trimLineEnds(src[off:end]) + tk.Origin
				off = end
			}
		}

		for _, r := range origin {
			got, size := utf8.DecodeRuneInString(src[off:])
			if size == 0 || got != r {
				anchored = false

				break
			}

			off += size
		}
	}
}

// trimLineEnds drops the blanks before each line break of s, which is a
// "\n" or a "\r\n".
func trimLineEnds(s string) string {
	lines := strings.SplitAfter(s, "\n")

	for i, line := range lines {
		if body, ok := strings.CutSuffix(line, "\r\n"); ok {
			lines[i] = strings.TrimRight(body, " \t") + "\r\n"
		} else if body, ok := strings.CutSuffix(line, "\n"); ok {
			lines[i] = strings.TrimRight(body, " \t") + "\n"
		}
	}

	return strings.Join(lines, "")
}

// runeOffset returns the byte of src after the first n runes of src, and
// whether src holds n runes. The lexer reads each byte of src that is not
// valid UTF-8 as one rune.
func runeOffset(src string, n int) (int, bool) {
	off := 0

	for ; n > 0; n-- {
		if off >= len(src) {
			return 0, false
		}

		_, size := utf8.DecodeRuneInString(src[off:])
		off += size
	}

	return off, true
}
