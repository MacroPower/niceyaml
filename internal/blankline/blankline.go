package blankline

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/nilness"
)

// After returns each token that the go-yaml printer writes a blank line
// after when it prints node. The printer checks the first token of each
// key of a mapping. It also checks the token of each comment that it
// writes on a line of its own. Such a comment sits above a block mapping,
// or above or after an entry of a mapping or a block sequence. It writes a
// blank line before a checked token by the rule of [blankBefore]. The map
// holds the token that the rule measures from, which the printer writes
// before that blank line. Only the nodes that the printer writes hold
// checked tokens. So After finds the blank lines of node alone, even where
// the source holds a key after node.
func After(node ast.Node) map[*token.Token]bool {
	blank := blankLines{}
	if !nilness.IsNil(node) {
		ast.Walk(blank, node)
	}

	return blank
}

// blankLines is an [ast.Visitor] that finds the tokens of [After].
type blankLines map[*token.Token]bool

// Visit implements [ast.Visitor].
func (b blankLines) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingNode:
		if !n.IsFlowStyle && len(n.Values) > 0 {
			b.comments(n.Comment)
		}

	case *ast.MappingValueNode:
		if !nilness.IsNil(n.Key) {
			b.check(n.Key.GetToken())
		}

		b.comments(n.Comment)
		b.comments(n.FootComment)

	case *ast.SequenceNode:
		if n.IsFlowStyle || len(n.Values) == 0 {
			break
		}

		b.comments(n.Comment)

		if len(n.ValueHeadComments) == len(n.Values) {
			for i, c := range n.ValueHeadComments {
				if n.Values[i] != nil {
					b.comments(c)
				}
			}
		}

		b.comments(n.FootComment)
	}

	return b
}

// comments checks the token of each comment of group.
func (b blankLines) comments(group *ast.CommentGroupNode) {
	if group == nil {
		return
	}

	for _, c := range group.Comments {
		if c != nil {
			b.check(c.Token)
		}
	}
}

// check adds the token that tk measures from when the printer writes a
// blank line before tk.
func (b blankLines) check(tk *token.Token) {
	if prev, ok := blankBefore(tk); ok {
		b[prev] = true
	}
}

// blankBefore reports whether the go-yaml printer writes a blank line
// before tk, the first token of a key or the token of a comment. It copies
// the rule of the printer, and it returns the token that the rule measures
// from. That token is the token before tk, or the token before the "-"
// before tk. The printer writes the blank line when tk sits two or more
// lines after that token. When tk follows a "-", the printer first
// subtracts the line breaks inside the text of tk. It also subtracts the
// line breaks inside the text of a string that it measures from. After a
// null, it writes the blank line only when the text of the null holds a
// line break.
func blankBefore(tk *token.Token) (*token.Token, bool) {
	if tk == nil || tk.Prev == nil {
		return nil, false
	}

	prev := tk.Prev

	var skipped int

	if prev.Type == token.SequenceEntryType {
		skipped = strings.Count(strings.TrimRight(tk.Origin, "\n"), "\n")
		if prev.Prev != nil {
			prev = prev.Prev
		}
	}

	gap := tk.Position.Line - prev.Position.Line - 1
	if gap <= 0 {
		return prev, false
	}

	if prev.Type == token.StringType {
		skipped += strings.Count(strings.TrimRight(strings.TrimSpace(prev.Origin), "\n"), "\n")
	}

	if prev.Type == token.NullType || prev.Type == token.ImplicitNullType {
		return prev, strings.Contains(prev.Origin, "\n")
	}

	return prev, gap > skipped
}
