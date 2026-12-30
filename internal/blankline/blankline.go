package blankline

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/nilness"
)

// After returns each token that the go-yaml printer writes a blank line
// after when it prints node.
//
// The printer checks the first token of each key of a mapping. It also
// checks the token of each comment that it writes on a line of its own.
// Such a comment sits above a block mapping or a block sequence, or above
// or after an entry of a mapping or a block sequence. The rule of
// [blankBefore] decides whether the printer writes a blank line before a
// checked token. The map holds the token that the rule measures from, which
// the printer writes before that blank line.
//
// After checks only the tokens that node holds. So it leaves out the blank
// line before a key that follows node in the source.
func After(node ast.Node) map[*token.Token]bool {
	blank := map[*token.Token]bool{}

	for _, c := range checks(node) {
		if c.blank {
			blank[c.from] = true
		}
	}

	return blank
}

// Drop rewrites node so that the go-yaml printer does not write the blank
// line that [After] finds after each token of tks.
//
// For each such blank line, Drop puts a stub token on the Prev chain,
// between the token of tks and the checked token after the blank line. The
// stub sits on the line directly above the checked token, so the printer
// measures from the stub and does not find a gap. The stub does not belong
// to a node, and the Next chain does not reach it, so the printer does not
// write it. Its text is empty, and it links back to the token of tks. The
// excerpt of a go-yaml error follows Prev, so it still reaches the lines
// above the stub.
func Drop(node ast.Node, tks map[*token.Token]bool) {
	for _, c := range checks(node) {
		if !c.blank || !tks[c.from] || c.link.Prev != c.from {
			continue
		}

		c.link.Prev = &token.Token{
			Type: token.SpaceType,
			Position: &token.Position{
				Line:   c.tk.Position.Line - 1,
				Column: 1,
				Offset: c.link.Position.Offset,
			},
			Prev: c.from,
			Next: c.link,
		}
	}
}

// check is one check of the go-yaml printer for a blank line before a
// token.
type check struct {
	// Tk is the checked token.
	tk *token.Token
	// From is the token that the printer measures the gap from.
	from *token.Token
	// Link is the token whose Prev is from: tk, or the "-" before tk.
	link *token.Token
	// Blank reports whether the printer writes the blank line.
	blank bool
}

// checks returns a [check] for each token of node that the printer checks,
// as [After] describes them. It leaves out the first token of the source,
// because the printer does not measure a gap before it.
func checks(node ast.Node) []check {
	var v checker

	if !nilness.IsNil(node) {
		ast.Walk(&v, node)
	}

	return v
}

// checker is an [ast.Visitor] that collects the result of [checks].
type checker []check

// Visit implements [ast.Visitor].
func (v *checker) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingNode:
		if !n.IsFlowStyle && len(n.Values) > 0 {
			v.comments(n.Comment)
		}

	case *ast.MappingValueNode:
		if !nilness.IsNil(n.Key) {
			v.check(n.Key.GetToken())
		}

		v.comments(n.Comment)
		v.comments(n.FootComment)

	case *ast.SequenceNode:
		if n.IsFlowStyle || len(n.Values) == 0 {
			break
		}

		v.comments(n.Comment)

		if len(n.ValueHeadComments) == len(n.Values) {
			for i, c := range n.ValueHeadComments {
				if n.Values[i] != nil {
					v.comments(c)
				}
			}
		}

		v.comments(n.FootComment)
	}

	return v
}

// comments checks the token of each comment of group.
func (v *checker) comments(group *ast.CommentGroupNode) {
	if group == nil {
		return
	}

	for _, c := range group.Comments {
		if c != nil {
			v.check(c.Token)
		}
	}
}

// check adds the check of tk when the printer measures a gap before tk.
func (v *checker) check(tk *token.Token) {
	if from, link, blank := blankBefore(tk); from != nil {
		*v = append(*v, check{tk: tk, from: from, link: link, blank: blank})
	}
}

// blankBefore reports whether the go-yaml printer writes a blank line
// before tk, the first token of a key or the token of a comment. It copies
// the rule of the printer. It also returns the token that the rule measures
// from, and the token whose Prev links to it. Both are nil when no token
// comes before tk.
//
// The rule measures from the token before tk. When that token is a "-" that
// follows another token, the rule measures from the other token instead.
// The printer counts the lines between the token that it measures from and
// tk. It writes the blank line when the count is more than zero after it
// subtracts these line breaks:
//
//   - When tk follows a "-", the line breaks before and inside the text of
//     tk.
//   - When the rule measures from a string, the line breaks inside the text
//     of that string.
//
// After a null, the printer does not subtract line breaks. It then writes
// the blank line only when the count is more than zero and the text of the
// null holds a line break.
func blankBefore(tk *token.Token) (*token.Token, *token.Token, bool) {
	if tk == nil || tk.Prev == nil {
		return nil, nil, false
	}

	link, prev := tk, tk.Prev

	var skipped int

	if prev.Type == token.SequenceEntryType {
		skipped = strings.Count(strings.TrimRight(tk.Origin, "\n"), "\n")
		if prev.Prev != nil {
			link, prev = prev, prev.Prev
		}
	}

	gap := tk.Position.Line - prev.Position.Line - 1
	if gap <= 0 {
		return prev, link, false
	}

	if prev.Type == token.StringType {
		skipped += strings.Count(strings.TrimRight(strings.TrimSpace(prev.Origin), "\n"), "\n")
	}

	if prev.Type == token.NullType || prev.Type == token.ImplicitNullType {
		return prev, link, strings.Contains(prev.Origin, "\n")
	}

	return prev, link, gap > skipped
}
