package yamlparse

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
)

// propsKey is the implicit key of a block mapping that holds only anchors
// and tags, or an alias, as in "&x : a", "!t : a", "- &x !t : a", and
// "- *x : a", or nothing at all, as in ": a" and "- : a". Tokenize lexes
// placeholder, a plain scalar, in the place of its properties and its
// alias, or right before the ":" of an empty key.
type propsKey struct {
	// Placeholder holds an "x" for each rune of the properties and the
	// alias, and their blanks. It holds one "x" for an empty key.
	placeholder string
	// The bytes of src that the properties and the alias span, from the
	// first rune of the first token to the last rune of the last. Both
	// stand at the ":" for an empty key.
	start, end int
	// The byte of src at the ":" of the pair.
	colon int
	// The line of the key and the ":".
	line int
}

// empty reports whether k is an empty key, as in ": a".
func (k propsKey) empty() bool {
	return k.start == k.end
}

// withoutEmptyKeys returns the keys of keys that are not empty. When no
// key of keys is empty, it returns nil, so that tokenize drops each
// placeholder.
func withoutEmptyKeys(keys []propsKey) []propsKey {
	kept := slices.DeleteFunc(slices.Clone(keys), propsKey.empty)
	if len(kept) == len(keys) || len(kept) == 0 {
		return nil
	}

	return kept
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
// "-". It also returns each ":" of a block mapping that starts its line or
// follows a "-" or a "?" on its line, as the empty key of the pair. Such a
// ":" can also take the value of an explicit key on an earlier line. The
// lexer then reads the same tokens, with the column of the ":" for the
// value.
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
			if first == i {
				if s.text >= 0 && src[s.text] == ':' && emptyKeyStartsLine(src, s.text) {
					keys = append(keys, propsKey{
						placeholder: "x",
						start:       s.text,
						end:         s.text,
						colon:       s.text,
						line:        s.tk.Position.Line,
					})
				}

				break
			}

			if tks[first].text < 0 || s.text < tks[first].text || src[s.text] != ':' {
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

// emptyKeyStartsLine reports whether only blanks, and "-" and "?"
// indicators that a blank follows, stand before the byte at of src on its
// line.
func emptyKeyStartsLine(src string, at int) bool {
	for i := at - 1; i >= 0; i-- {
		switch src[i] {
		case '\n', '\r':
			return true
		case ' ', '\t':
		case '-', '?':
			if src[i+1] != ' ' && src[i+1] != '\t' {
				return false
			}

		default:
			return false
		}
	}

	return true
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

		props, colon, ok := propertyTokens(src, tk, keys[0])
		if !ok {
			return nil, false
		}

		next := tks[i+1].Position
		offShift += colon.Offset - (next.Offset + offShift)
		colShift += colon.Column - (next.Column + colShift)

		out.Add(props...)

		// An empty key at the start of src leaves the ":" first. Add
		// links each later token back to the token before it in out.
		if len(out) == 0 {
			tks[i+1].Prev = nil
		}

		keys = keys[1:]
	}

	return out, len(keys) == 0
}

// propertyTokens returns the tokens of the properties and the alias of
// key, which the lexer read as the placeholder ph, and the place that the
// lexer gives the ":" after them. It lexes the key and the ":" from src on
// their own. It then puts them at the place of ph. The first token takes
// the line break and the blanks before ph. An empty key has no tokens, so
// the line break and the blanks before its placeholder drop out, as the
// lexer drops them before a ":" that starts its line. PropertyTokens
// reports false when the lexer reads another token than an anchor, a tag,
// an alias, or the name of an anchor or an alias before the ":".
func propertyTokens(src string, ph *token.Token, key propsKey) ([]*token.Token, *token.Position, bool) {
	tks := lexer.Tokenize(src[key.start : key.colon+1])

	n := len(tks) - 1
	if n < 0 || tks[n].Type != token.MappingValueType {
		return nil, nil, false
	}

	for j, tk := range tks[:n] {
		switch {
		case tk.Type == token.AnchorType, tk.Type == token.TagType, tk.Type == token.AliasType:
		case tk.Type == token.StringType && j > 0 &&
			(tks[j-1].Type == token.AnchorType || tks[j-1].Type == token.AliasType):
		default:
			return nil, nil, false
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

	if n == 0 {
		return nil, tks[n].Position, true
	}

	lead := len(ph.Origin) - len(strings.TrimLeft(ph.Origin, " \t\r\n"))
	tks[0].Origin = ph.Origin[:lead] + tks[0].Origin

	return tks[:n], tks[n].Position, true
}
