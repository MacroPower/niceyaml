package yamlparse

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// keepPlainTabs returns tks, the tokens of go-yaml's lexer, with each tab
// inside the text of a plain scalar kept in its value.
//
// The lexer puts such a tab in the Origin of the scalar but not in its
// value. So it reads "k: a\tb" as {k: "ab"}, and "k: 1\t2" as {k: 12}.
// YAML keeps the tab, as the scanner of internal/yamlscan does.
//
// KeepPlainTabs folds the Origin of each plain scalar with a tab in it,
// as YAML folds a plain scalar. The fold without the tabs must give the
// value of the lexer. The token then takes the fold with the tabs as its
// value, along with the type that go-yaml gives that value. So the
// scalars above read as "a\tb" and "1\t2". Other tokens keep their
// values, such as the text of a block scalar and the name of an anchor or
// an alias. The words of a directive keep their values too.
func keepPlainTabs(tks token.Tokens) token.Tokens {
	// The line of the last directive. The tokens after a directive on its
	// line are its words.
	directiveLine := -1

	for _, tk := range tks {
		if tk.Type == token.DirectiveType {
			directiveLine = tk.Position.Line
		}

		if tk.Position.Line == directiveLine || !plainScalar(tk) || !strings.Contains(tk.Origin, "\t") {
			continue
		}

		if foldPlain(strings.ReplaceAll(tk.Origin, "\t", "")) != tk.Value {
			continue
		}

		value := foldPlain(tk.Origin)
		if value == tk.Value {
			continue
		}

		typed := token.New(value, tk.Origin, tk.Position)
		tk.Type = typed.Type
		tk.CharacterType = typed.CharacterType
		tk.Indicator = typed.Indicator
		tk.Value = value
	}

	return tks
}

// plainScalar reports whether the lexer reads tk as a plain scalar. The
// lexer also gives plain scalar types to the text of a block scalar and
// to the name of an anchor or an alias. PlainScalar leaves those out.
func plainScalar(tk *token.Token) bool {
	switch tk.Type {
	case token.StringType, token.NullType, token.BoolType, token.IntegerType,
		token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType,
		token.FloatType, token.InfinityType, token.NanType, token.MergeKeyType:
	default:
		return false
	}

	if tk.Prev == nil {
		return true
	}

	switch tk.Prev.Type {
	case token.LiteralType, token.FoldedType, token.AnchorType, token.AliasType:
		return false
	default:
		return true
	}
}

// foldPlain returns the value of a plain scalar from its Origin. It drops
// the blanks around the text of each line. It also drops each empty line
// before the first line of text or after the last. A single line break
// between two lines of text folds to a space. Each empty line between
// them stands for a "\n". A "\r\n", a "\r", and a "\n" each end a line.
func foldPlain(origin string) string {
	origin = strings.ReplaceAll(origin, "\r\n", "\n")
	origin = strings.ReplaceAll(origin, "\r", "\n")

	var (
		sb strings.Builder
		// The empty lines since the last line of text.
		empty int
		// Whether a line of text came before.
		text bool
	)

	for line := range strings.SplitSeq(origin, "\n") {
		line = strings.Trim(line, " \t")
		if line == "" {
			empty++

			continue
		}

		if text {
			if empty == 0 {
				sb.WriteByte(' ')
			} else {
				sb.WriteString(strings.Repeat("\n", empty))
			}
		}

		sb.WriteString(line)

		text, empty = true, 0
	}

	return sb.String()
}
