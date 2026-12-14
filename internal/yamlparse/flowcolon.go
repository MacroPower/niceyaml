package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// flowLevel is the state of the open flow collection at one depth, for
// cutKeyColons.
type flowLevel struct {
	// Seq reports a flow sequence, as opposed to a flow mapping.
	seq bool
	// Key reports a "?" in the current entry.
	key bool
	// Colon reports a ":" in the current entry.
	colon bool
}

// cutKeyColons returns tks, the tokens of go-yaml's lexer, with each ":"
// that ends an explicit key of a flow sequence as a token of its own.
//
// YAML ends a plain scalar of a flow collection before a ":" that a ",",
// a "]", or a "}" follows, and that ":" is an indicator. Go-yaml's lexer
// reads it that way in a flow mapping, but in a flow sequence it keeps
// the ":" in the plain scalar. So it reads "[? A:]" with the key "A:".
// It also reads such a ":" after a quoted key, a flow collection key, or a
// line break as the plain scalar ":", as in "[? 'a':]" and "[? A\n:]".
//
// CutKeyColons reads the entries of a flow sequence that a "?" opens, up
// to the ":" of the entry. In them, it cuts a ":" that a "," or a "]"
// follows from the end of a plain scalar into a ":" token, as in
// "[? A:]". It turns a plain scalar that holds only that ":" into a ":"
// token, as in "[? 'a':]".
// The text before the ":" takes the type that its value gives it, so the
// key of "[? 1:]" is an integer. The name of an anchor or an alias keeps
// its ":", as YAML reads it. The scanner of internal/yamlscan already
// reads each such ":" as an indicator.
func cutKeyColons(tks token.Tokens) token.Tokens {
	var (
		out    token.Tokens
		levels []flowLevel
	)

	for i, tk := range tks {
		var top *flowLevel

		if n := len(levels); n > 0 {
			top = &levels[n-1]
		}

		switch tk.Type {
		case token.SequenceStartType:
			levels = append(levels, flowLevel{seq: true})
		case token.MappingStartType:
			levels = append(levels, flowLevel{})
		case token.SequenceEndType, token.MappingEndType:
			if top != nil {
				levels = levels[:len(levels)-1]
			}

		case token.CollectEntryType:
			if top != nil {
				*top = flowLevel{seq: top.seq}
			}

		case token.MappingKeyType:
			if top != nil {
				top.key = true
			}

		case token.MappingValueType:
			if top != nil {
				top.colon = true
			}

		case token.DocumentHeaderType, token.DocumentEndType:
			levels = nil
		case token.StringType:
			if top == nil || !top.seq || !top.key || top.colon || i+1 >= len(tks) {
				break
			}

			if prev := tks[i-1]; prev.Type == token.AnchorType || prev.Type == token.AliasType {
				// Tk is the name of the anchor or the alias.
				break
			}

			if cut := cutKeyColon(tk, tks[i+1]); cut != nil {
				out.Add(cut...)

				top.colon = true

				continue
			}

		default:
			// The token does not change the state of the flow collection.
		}

		out.Add(tk)
	}

	return out
}

// cutKeyColon returns the tokens that take the place of tk, a plain scalar
// in an explicit key of a flow sequence. It cuts the ":" that ends the
// text of tk when next, a "," or a "]", follows right after it. A scalar
// that holds only that ":" becomes a ":" token. It returns nil when tk
// keeps its text.
func cutKeyColon(tk, next *token.Token) []*token.Token {
	if next.Type != token.SequenceEndType && next.Type != token.CollectEntryType ||
		!strings.HasPrefix(next.Origin, next.Value) ||
		!strings.HasSuffix(tk.Value, ":") || !strings.HasSuffix(tk.Origin, ":") {
		return nil
	}

	pos := *next.Position
	pos.Column--
	pos.Offset--
	pos.IndentNum = tk.Position.IndentNum
	pos.IndentLevel = tk.Position.IndentLevel
	colon := token.MappingValue(&pos)
	value := strings.TrimRight(strings.TrimSuffix(tk.Value, ":"), " \t")
	if value == "" {
		colon.Origin = tk.Origin
		colon.Position = tk.Position

		return []*token.Token{colon}
	}

	text := token.New(value, strings.TrimSuffix(tk.Origin, ":"), tk.Position)

	return []*token.Token{text, colon}
}
