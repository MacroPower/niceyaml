package yamlscan

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// tagSequenceMessage is the message of the invalid token of a "-" right
// after a tag on its line.
// niceyaml: upstream does not have this constant.
const tagSequenceMessage = "sequence entries are not allowed after tag on the same line"

// anchorSequenceMessage is the message of the invalid token of a "-" right
// after an anchor on its line. It matches the message of the parser of
// go-yaml for that "-".
// niceyaml: upstream does not have this constant.
const anchorSequenceMessage = "sequence entries are not allowed after anchor on the same line"

// flowSequenceMessage is the message of the invalid token of a "-" that
// starts a sequence entry inside a flow collection.
// niceyaml: upstream does not have this constant.
const flowSequenceMessage = "sequence entries are not allowed in a flow collection"

// flowIndicatorMessage is the message of the invalid token of a plain
// scalar inside a flow collection that is a "-" right before a flow
// indicator.
// niceyaml: upstream does not have this constant.
const flowIndicatorMessage = "a plain scalar cannot start with a \"-\" before a flow indicator"

// flowScalarMessage is the message of the invalid token of a plain scalar
// inside a flow collection that holds a flow indicator.
// niceyaml: upstream does not have this constant.
const flowScalarMessage = "a plain scalar in a flow collection cannot hold a flow indicator"

// nameIndicatorMessage is the message of the invalid token of the "&" or
// the "*" of a name that holds a flow indicator.
// niceyaml: upstream does not have this constant.
const nameIndicatorMessage = "the name of an anchor or an alias cannot hold a flow indicator"

// flowBlockScalarMessage is the message of the invalid token of the header
// of a block scalar inside a flow collection.
// niceyaml: upstream does not have this constant.
const flowBlockScalarMessage = "a flow collection cannot hold a block scalar"

// flowDirectiveMessage is the message of the invalid token of the "%" of a
// directive inside a flow collection.
// niceyaml: upstream does not have this constant.
const flowDirectiveMessage = "a flow collection cannot hold a directive"

// flowIndicators holds the flow indicators of YAML. A plain scalar inside
// a flow collection does not hold any of them, and neither does the name
// of an anchor or an alias.
const flowIndicators = ",[]{}"

// refuseMisreads turns each token of tks that YAML refuses, but that the
// scan takes, into an invalid token. The go-yaml parser misreads each of
// them, except the "%" of a flow collection, which it refuses itself. The
// token keeps its Origin and its position, and its Value becomes its
// Origin, as in the other invalid tokens of the scan. Such a token is one
// of these:
//
//   - A "-" right after a tag or an anchor on its line, as in "a: !t - 1"
//     and "a: &x - 1". YAML puts a line break between the properties of a
//     block sequence and its first "-". The go-yaml parser reads "a: !t -
//     1" as {a: [1]}.
//   - A "-" that starts a sequence entry inside a flow collection, as in
//     "[- 1]". A flow collection does not hold a block sequence. The
//     parser reads "[- 1]" as [[1]]. The "-" can open a line that holds a
//     key right below a plain scalar, where the scan cuts the scalar at
//     that line. A "-" right after a tag or an anchor on its line keeps
//     the message of the tag or the anchor, as in "[&x - 1]".
//   - A plain scalar "-" right before a flow indicator inside a flow
//     collection, as in "[-]". A plain scalar starts with a "-" only
//     before a character of the scalar. The parser reads "[-]" as ["-"]. A
//     "-" right before a ":" starts a plain scalar, as in "{-: 1}".
//   - A plain scalar inside a flow collection that holds a flow indicator,
//     as in "[a}]" and "[-}]". YAML ends such a scalar at each flow
//     indicator. The scan ends it at a "]" only inside a flow sequence and
//     at a "}" only inside a flow mapping. So the parser reads "[a}]" as
//     ["a}"].
//   - The "&" or "*" of a name that holds a flow indicator, as in "[&x}
//     1]" and "a: &x, 1". YAML does not allow a flow indicator in such a
//     name. Outside a flow collection, the scan reads each flow indicator
//     into the name. Inside one, it reads a "]" or a "}" into the name as
//     it reads one into a plain scalar. So the parser reads "a: &x, 1" as
//     {a: 1}.
//   - The header of a block scalar inside a flow collection, as in "[x,
//     |\n  a\n]". YAML allows a block scalar only in block context. The
//     parser reads "[x, >\n  a\n]" as ["x", "a\n"].
//   - The "%" of a directive inside a flow collection, as in "[%x]". A
//     flow collection does not hold a directive, and a plain scalar does
//     not start with a "%". The parser refuses the "%" too, but the text
//     after it scans as content, and the scan can refuse a token there, as
//     in "{% @ %}". A parse fails at its first invalid token, so the pass
//     refuses the "%", which comes before the "@".
//
// The name of an anchor or an alias is not a plain scalar, and neither is
// the content of a block scalar. A "---" or "..." marker closes the flow
// collections that its document leaves open, as the scan closes them. So
// does the invalid "]" or "}" of a line at or left of the indent of the
// block node that holds its collection. The pass reads the type that each
// token has from the scan. So a token that it refuses does not change how
// it reads the tokens after it.
// niceyaml: upstream does not have this function.
func refuseMisreads(tks token.Tokens) {
	refused := make([]string, len(tks))

	// The flow sequences and the flow mappings open at the token, as the
	// scan counts them. The scan counts a "]" that it reads where no flow
	// sequence is open, so seqs can fall below 0.
	seqs, maps := 0, 0

	for i, tk := range tks {
		var prev token.Type

		if i > 0 {
			prev = tks[i-1].Type
		}

		inFlow := seqs > 0 || maps > 0

		switch tk.Type {
		case token.DocumentHeaderType, token.DocumentEndType:
			seqs, maps = 0, 0

		case token.SequenceStartType:
			seqs++

		case token.MappingStartType:
			maps++

		case token.SequenceEndType:
			seqs--

		case token.MappingEndType:
			maps--

		// A "]" or "}" at or left of the indent of the block node that
		// holds its collection still closes the collection, as
		// scanFlowIndent closes it. The token can hold the blanks and the
		// line break after the bracket.
		case token.InvalidType:
			bracket := strings.TrimRight(tk.Origin, " \t\r\n")

			switch {
			case tk.Error != flowIndentMessage:
			case strings.HasSuffix(bracket, "]") && seqs > 0:
				seqs--
			case strings.HasSuffix(bracket, "}") && maps > 0:
				maps--
			}

		case token.SequenceEntryType:
			switch {
			case prev == token.TagType && sameLine(tks[i-1], tk):
				refused[i] = tagSequenceMessage

			// The name of the anchor sits between the "&" and the "-".
			case i > 1 && tks[i-2].Type == token.AnchorType && sameLine(tks[i-2], tk):
				refused[i] = anchorSequenceMessage
			case inFlow:
				refused[i] = flowSequenceMessage
			}

		case token.LiteralType, token.FoldedType:
			if inFlow {
				refused[i] = flowBlockScalarMessage
			}

		case token.DirectiveType:
			if inFlow {
				refused[i] = flowDirectiveMessage
			}

		case token.AnchorType, token.AliasType:
			if i+1 < len(tks) && tks[i+1].Type == token.StringType &&
				strings.ContainsAny(tks[i+1].Value, flowIndicators) {
				refused[i] = nameIndicatorMessage
			}

		case token.StringType:
			if !inFlow || prev == token.AnchorType || prev == token.AliasType ||
				prev == token.LiteralType || prev == token.FoldedType {
				continue
			}

			switch {
			case strings.ContainsAny(tk.Value, flowIndicators):
				refused[i] = flowScalarMessage

			// The scan ends the plain scalar "-" only at a flow indicator
			// or at a ":" right after it.
			case tk.Value == "-" && (i+1 >= len(tks) || tks[i+1].Type != token.MappingValueType):
				refused[i] = flowIndicatorMessage
			}

		default:
		}
	}

	for i, msg := range refused {
		if msg == "" {
			continue
		}

		tk := tks[i]
		tk.Type = token.InvalidType
		tk.CharacterType = token.CharacterTypeInvalid
		tk.Indicator = token.NotIndicator
		tk.Value = tk.Origin
		tk.Error = msg
	}
}

// sameLine reports whether a and b start on the same line. It reports
// false when either token does not have a position.
func sameLine(a, b *token.Token) bool {
	return a.Position != nil && b.Position != nil && a.Position.Line == b.Position.Line
}
