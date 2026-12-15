package yamlparse

import (
	"strings"
	"unicode/utf8"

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
