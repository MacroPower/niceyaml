package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
)

// propsKey is the implicit key of a block mapping that holds only anchors
// and tags, or an alias, as in "&x : a", "!t : a", "- &x !t : a", and
// "- *x : a". Tokenize lexes placeholder, a plain scalar, in the place of
// its properties and its alias.
type propsKey struct {
	// Placeholder holds an "x" for each rune of the properties and the
	// alias, and their blanks.
	placeholder string
	// The bytes of src that the properties and the alias span, from the
	// first rune of the first token to the last rune of the last.
	start, end int
	// The byte of src at the ":" of the pair.
	colon int
	// The line of the key and the ":".
	line int
}

// scanned is a token of the scanner of internal/yamlscan, with the byte of
// src where its text starts, after the blanks and the line breaks of its
// Origin.
type scanned struct {
	tk   *token.Token
	text int
}

// propertyKeys returns each implicit key of a block mapping in tks, the
// tokens of the scanner of internal/yamlscan for src, that holds only
// anchors and tags, or an alias after any such properties. The key stands
// on the line of the ":" of the pair, and it starts its line or follows a
// "-".
func propertyKeys(src string, tks []scanned) []propsKey {
	var (
		keys  []propsKey
		depth int
	)

	for i, s := range tks {
		switch s.tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			if depth > 0 {
				depth--
			}

		case token.DocumentHeaderType, token.DocumentEndType:
			depth = 0
		case token.MappingValueType:
			if depth > 0 {
				break
			}

			first := keyProperties(tks, i)
			if first == i || tks[first].text < 0 || s.text < tks[first].text || src[s.text] != ':' {
				break
			}

			start := tks[first].text
			end := start + len(strings.TrimRight(src[start:s.text], " \t"))

			if strings.ContainsAny(src[start:end], "\r\n") {
				break
			}

			keys = append(keys, propsKey{
				placeholder: placeholder(src[start:end]),
				start:       start,
				end:         end,
				colon:       s.text,
				line:        s.tk.Position.Line,
			})

		default:
			// The token does not open or close a flow collection.
		}
	}

	return keys
}

// keyProperties returns the index of the first token of the anchors, the
// tags, and the alias right before the ":" at index colon of tks, on the
// line of the ":". The alias, if any, stands right before the ":". It
// returns colon when no property or alias stands there, or when a token
// other than a "-" stands before them on their line.
func keyProperties(tks []scanned, colon int) int {
	line := tks[colon].tk.Position.Line
	first := colon

	// The name of an alias follows its "*".
	if first >= 2 && tks[first-1].tk.Type == token.StringType && tks[first-1].tk.Position.Line == line &&
		tks[first-2].tk.Type == token.AliasType && tks[first-2].tk.Position.Line == line {
		first -= 2
	}

	for first > 0 {
		tk := tks[first-1].tk
		if tk.Position.Line != line {
			break
		}

		if tk.Type == token.TagType {
			first--

			continue
		}

		// The name of an anchor follows its "&".
		if tk.Type == token.StringType && first >= 2 &&
			tks[first-2].tk.Type == token.AnchorType && tks[first-2].tk.Position.Line == line {
			first -= 2

			continue
		}

		break
	}

	if first == colon {
		return colon
	}

	if first > 0 {
		before := tks[first-1].tk
		if before.Position.Line == line && before.Type != token.SequenceEntryType {
			return colon
		}
	}

	return first
}

// placeholder returns s with an "x" in the place of each rune that is not
// a blank. The lexer reads each byte of s that is not valid UTF-8 as one
// rune, and so does placeholder.
func placeholder(s string) string {
	var sb strings.Builder

	for s != "" {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]

		if r == ' ' || r == '\t' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('x')
		}
	}

	return sb.String()
}

// splicePropertyKeys returns tks with the tokens of the properties and the
// alias of each of keys in the place of its placeholder. Tks holds the
// tokens of the lexer for a text with the placeholder of each of keys in
// the place of its properties and its alias, and src holds them.
// SplicePropertyKeys reports false when tks lacks the placeholder of one
// of keys in front of a ":".
//
// The lexer counts the columns and the offsets after a tag one short. The
// placeholder does not hold a tag, so the tokens after it count them in
// full. SplicePropertyKeys lexes the key and the ":" on their own. It
// moves each token after the placeholder by the count that the lexer then
// gives the ":". So each token keeps the place that the lexer gives
// it in src. The move of a column ends at the end of the line of the ":".
func splicePropertyKeys(src string, tks token.Tokens, keys []propsKey) (token.Tokens, bool) {
	if len(keys) == 0 {
		return tks, true
	}

	var (
		out token.Tokens
		// The move of the offset of each later token, and of the column of
		// each later token on line.
		offShift, colShift, line int
	)

	for i, tk := range tks {
		if tk.Position.Line != line {
			line, colShift = tk.Position.Line, 0
		}

		tk.Position.Offset += offShift
		tk.Position.Column += colShift

		if len(keys) > 0 && tk.Position.Line > keys[0].line {
			// The lexer did not read the placeholder as a key.
			return nil, false
		}

		if len(keys) == 0 || tk.Type != token.StringType || tk.Position.Line != keys[0].line ||
			tk.Value != keys[0].placeholder || i+1 == len(tks) || tks[i+1].Type != token.MappingValueType {
			out.Add(tk)

			continue
		}

		props, colon := propertyTokens(src, tk, keys[0])
		if props == nil {
			return nil, false
		}

		next := tks[i+1].Position
		offShift += colon.Offset - (next.Offset + offShift)
		colShift += colon.Column - (next.Column + colShift)

		out.Add(props...)

		keys = keys[1:]
	}

	return out, len(keys) == 0
}

// propertyTokens returns the tokens of the properties and the alias of
// key, which the lexer read as the placeholder ph, and the place that the
// lexer gives the ":" after them. It lexes the key and the ":" from src on
// their own. It then puts them at the place of ph. The first token takes
// the line break and the blanks before ph. It returns nil when the lexer
// reads another token than an anchor, a tag, an alias, or the name of an
// anchor or an alias before the ":".
func propertyTokens(src string, ph *token.Token, key propsKey) ([]*token.Token, *token.Position) {
	tks := lexer.Tokenize(src[key.start : key.colon+1])

	n := len(tks) - 1
	if n < 1 || tks[n].Type != token.MappingValueType {
		return nil, nil
	}

	for j, tk := range tks[:n] {
		switch {
		case tk.Type == token.AnchorType, tk.Type == token.TagType, tk.Type == token.AliasType:
		case tk.Type == token.StringType && j > 0 &&
			(tks[j-1].Type == token.AnchorType || tks[j-1].Type == token.AliasType):
		default:
			return nil, nil
		}
	}

	for _, tk := range tks {
		pos := *tk.Position
		pos.Line = ph.Position.Line
		pos.Column += ph.Position.Column - 1
		pos.Offset += ph.Position.Offset - 1
		pos.IndentNum = ph.Position.IndentNum
		pos.IndentLevel = ph.Position.IndentLevel
		tk.Position = &pos
	}

	lead := len(ph.Origin) - len(strings.TrimLeft(ph.Origin, " \t\r\n"))
	tks[0].Origin = ph.Origin[:lead] + tks[0].Origin

	return tks[:n], tks[n].Position
}
