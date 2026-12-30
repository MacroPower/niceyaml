package yamlparse

import (
	"slices"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
)

// moveValueComments moves comments off the value of each pair of a block
// mapping below node, as [ValueComment] describes.
func moveValueComments(node ast.Node) {
	if node == nil {
		return
	}

	ast.Walk(valueCommentMover{}, node)
}

// valueCommentMover is an [ast.Visitor] that moves comments off the value
// of each pair of a block mapping that it visits, as [ValueComment]
// describes.
type valueCommentMover struct{}

// Visit implements [ast.Visitor].
func (m valueCommentMover) Visit(n ast.Node) ast.Visitor {
	// A flow collection holds only flow collections, and the parse does
	// not move the comments of a pair in a flow collection.
	switch v := n.(type) {
	case *ast.MappingNode:
		if v.IsFlowStyle {
			return nil
		}

	case *ast.SequenceNode:
		if v.IsFlowStyle {
			return nil
		}
	}

	pair, ok := n.(*ast.MappingValueNode)
	if !ok || pair.IsFlowStyle {
		return m
	}

	holder := commentHolder(pair.Value)
	if holder == nil {
		return m
	}

	g := holder.GetComment()
	if g == nil || len(g.Comments) < 2 {
		return m
	}

	// The parse moves only the comments that ValueComment finds again, so
	// every reader of the tree sees the same comments of the scalar.
	found := movedComments(holder, g.Comments[0].Token)
	if !slices.EqualFunc(found, g.Comments[1:], func(tk *token.Token, c *ast.CommentNode) bool {
		return c.Token == tk
	}) {
		return m
	}

	moved := g.Comments[1:]
	g.Comments = g.Comments[:1:1]

	if pair.FootComment != nil {
		pair.FootComment.Comments = append(moved, pair.FootComment.Comments...)
		return m
	}

	foot := &ast.CommentGroupNode{BaseNode: &ast.BaseNode{}, Comments: moved}
	foot.SetPath(pair.Key.GetPath())

	pair.FootComment = foot

	return m
}

// commentHolder returns the node of value, the value of a pair, whose
// comments the parse moves, or nil when the parse does not move any. It
// looks through the anchors and the tags of value. Below them, the node is
// a scalar, a flow collection, a block scalar, or the name of an alias.
func commentHolder(value ast.Node) ast.Node {
	for value != nil {
		switch n := value.(type) {
		case *ast.AnchorNode:
			value = n.Value
		case *ast.TagNode:
			value = n.Value
		case *ast.AliasNode:
			if n.Value == nil {
				return nil
			}

			return n.Value

		default:
			if movable(value) {
				return value
			}

			return nil
		}
	}

	return nil
}

// movable reports whether n is a scalar, a flow collection, or a block
// scalar without the keep indicator "+". Go-yaml writes such a node with
// its comment group after it. It writes the moved comments of a block
// scalar after its content. A comment line there ends the block scalar, so
// the value loses the blank lines that "+" keeps.
func movable(n ast.Node) bool {
	switch v := n.(type) {
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
		*ast.NullNode, *ast.InfinityNode, *ast.NanNode:
		return true
	case *ast.SequenceNode:
		return v.IsFlowStyle
	case *ast.MappingNode:
		return v.IsFlowStyle
	case *ast.LiteralNode:
		return v.Start == nil || !strings.Contains(v.Start.Value, "+")
	}

	return false
}

// ValueComment returns the comment group of n with the comments that the
// parse moved off n, in the order of the document. For any other node, it
// returns the comment group of n.
//
// Go-yaml writes some values of a pair of a block mapping after the ":".
// These are a scalar, a flow collection, a block scalar, any of them under
// anchors and tags, and an alias. It writes the comment group of the node
// or of the name of the alias after it. It writes each comment of the
// group after the first on a line of its own, at column 0.
//
// A block sequence cuts the indent of its item off each line of the item
// after the first. So it cuts the "#" off each of those comments when the
// node holds them. The tree that go-yaml's parser gives for
// "- b:\n    # t\n    # u\n    1" prints "- b: 1 # t\n  u". Its tree of a
// block scalar prints the cut comments above the content.
//
// The parse with comments thus keeps the first comment of such a group
// with the node. It moves the others to the foot comment of the pair,
// ahead of the comments of that foot comment. Go-yaml writes the foot
// comment of a pair at the column of its key, so the tree prints "- b: 1 #
// t\n  # u". The parse moves the comments of a pair with an implicit or an
// explicit key outside a flow collection. It leaves the comments of a
// block scalar with the keep indicator "+" in place. Moved comments print
// after the content of the scalar, and a comment line there ends the blank
// lines that it keeps.
//
// The moved comments are the comment lines between the ":" and the node,
// after the first comment. The comment on the last line of a scalar comes
// after them. A flow collection moves the comment after its opening
// bracket and the comment after its closing bracket in place of that last
// one. Anchors and tags can stand between the ":" and those comment lines.
// The first comment can stand on the line of the ":" without a comment
// line below it. The moved comment is then only the comment on the line of
// the scalar.
//
// The first comment can also stand between an explicit key and its ":".
// The moved comments are then the comment lines after it, above and below
// the ":". The comments after the node follow them. The "?" of the key
// holds the comment on the line of the ":". An anchor, a tag, or an alias
// value keeps all the comment lines between an explicit key and its ":".
// The parse does not move any of them.
//
// The first comment of a flow collection can be the comment after its
// opening bracket. The moved comment is then the comment after its closing
// bracket, as in "- a: [ # c\n    b] # e".
//
// ValueComment finds the moved comments through the tokens of the parse,
// so a reader of the node does not need its pair. The comment on the line
// of an anchor or a tag belongs to that anchor or tag, so ValueComment
// does not take it.
func ValueComment(n ast.Node) *ast.CommentGroupNode {
	g := n.GetComment()
	if !movable(n) || g == nil || len(g.Comments) != 1 {
		return g
	}

	moved := movedComments(n, g.Comments[0].Token)
	if len(moved) == 0 {
		return g
	}

	restored := &ast.CommentGroupNode{
		BaseNode: &ast.BaseNode{},
		Comments: make([]*ast.CommentNode, 0, 1+len(moved)),
	}

	restored.Comments = append(restored.Comments, g.Comments[0])
	for _, tk := range moved {
		restored.Comments = append(restored.Comments, ast.Comment(tk))
	}

	restored.SetPath(g.GetPath())

	return restored
}

// movedComments returns the tokens of the comments that [ValueComment]
// takes as moved off n, a node whose first comment is first.
//
// The tokens between the ":" and first are anchors, tags, and the comment
// lines above them. The tokens between first and n are anchors and tags,
// and then comment lines. A comment line above an anchor or a tag, and the
// comment on its line, belong to that anchor or tag. A block scalar holds
// the comments between the ":" and its header when none follows the ":" on
// its line. Otherwise its value holds all but the first.
//
// First can also stand between an explicit key and its ":". Only comment
// lines stand between first and that ":" then. The tokens after the ":"
// follow the same rules, and the key holds the comment on the line of the
// ":". When first follows the opening bracket of a flow collection,
// movedComments returns the comment after its closing bracket, as
// bracketComments finds it.
//
// A scalar keeps the comment on its last line after first, in one group,
// as [setHeadComment] keeps it. So that comment is the last moved one. A
// flow collection keeps the comments after its brackets the same way. A
// block scalar does not keep the comment on its header line.
func movedComments(n ast.Node, first *token.Token) []*token.Token {
	tok := n.GetToken()
	if tok == nil || tok.Position == nil || first.Position.Offset == tok.Position.Offset {
		return nil
	}

	if first.Position.Offset > tok.Position.Offset {
		return bracketComments(n, first)
	}

	colon := valueColon(first)

	// First can stand between an explicit key and its ":". The comment
	// lines up to the ":" follow it then.
	above := colon == nil

	_, literal := n.(*ast.LiteralNode)
	if !above && literal && first.Position.Line == colon.Position.Line {
		return nil
	}

	// The "*" of an alias stands before the name that holds the comments.
	start := tok
	if prev := tok.Prev; prev != nil && prev.Type == token.AliasType {
		start = prev
	}

	var (
		moved []*token.Token
		last  *token.Token
	)

	for t := first.Next; t != start; t = t.Next {
		switch {
		case t == nil:
			return nil
		case above && t.Type == token.CommentType:
			moved = append(moved, t)
		case above && t.Type == token.MappingValueType:
			// The key holds the comment on the line of the ":".
			above = false
			last = t

		case above:
			return nil
		case t.Type == token.CommentType:
			// The comment on the line of an anchor or a tag belongs to it.
			if last != nil && last.Position.Line == t.Position.Line {
				continue
			}

			moved = append(moved, t)

		case len(moved) != 0 || !property(t) && t.Type != token.AnchorType:
			return nil
		default:
			last = t
		}
	}

	if above {
		return nil
	}

	if !literal {
		if next := lineComment(tok); next != nil {
			moved = append(moved, next)
		}
	}

	if end := flowEnd(n); end != nil {
		if next := lineComment(end); next != nil {
			moved = append(moved, next)
		}
	}

	return moved
}

// valueColon returns the ":" before tk, when only anchors, tags, and
// comments stand between them. It returns nil otherwise.
func valueColon(tk *token.Token) *token.Token {
	colon := tk.Prev
	for colon != nil && (property(colon) || colon.Type == token.CommentType) {
		colon = colon.Prev
		if colon != nil && colon.Type == token.AnchorType {
			colon = colon.Prev
		}
	}

	if colon == nil || colon.Type != token.MappingValueType {
		return nil
	}

	return colon
}

// bracketComments returns the comment after the closing bracket of n, a
// flow collection after a ":", on the line of that bracket. First must be
// the comment right after the opening bracket of n, on its line. It
// returns nil otherwise.
func bracketComments(n ast.Node, first *token.Token) []*token.Token {
	end := flowEnd(n)

	start := n.GetToken()
	if end == nil || first.Prev != start || first.Position.Line != start.Position.Line ||
		valueColon(start) == nil {
		return nil
	}

	next := lineComment(end)
	if next == nil {
		return nil
	}

	return []*token.Token{next}
}

// flowEnd returns the closing bracket of n, a flow collection, or nil for
// any other node.
func flowEnd(n ast.Node) *token.Token {
	switch v := n.(type) {
	case *ast.SequenceNode:
		if v.IsFlowStyle {
			return v.End
		}

	case *ast.MappingNode:
		if v.IsFlowStyle {
			return v.End
		}
	}

	return nil
}

// lineComment returns the comment after tk, the token of a scalar or a
// bracket, on the last line of tk. It returns nil when no comment stands
// there.
func lineComment(tk *token.Token) *token.Token {
	next := tk.Next
	if next == nil || next.Type != token.CommentType {
		return nil
	}

	line := tk.Position.Line

	switch tk.Type {
	case token.StringType, token.SingleQuoteType, token.DoubleQuoteType:
		line += lineend.CountBreaks(strings.Trim(tk.Origin, " \t\r\n"))
	default:
	}

	if next.Position.Line != line {
		return nil
	}

	return next
}

// property reports whether tk is a tag or the name of an anchor.
func property(tk *token.Token) bool {
	return tk.Type == token.TagType || tk.Prev != nil && tk.Prev.Type == token.AnchorType
}

// ValueFootComment returns the foot comment of pair without the comments
// that the parse moved there from the value of pair, as [ValueComment]
// describes. It returns nil when the foot comment holds only those.
func ValueFootComment(pair *ast.MappingValueNode) *ast.CommentGroupNode {
	foot := pair.FootComment
	if foot == nil {
		return nil
	}

	holder := commentHolder(pair.Value)
	if holder == nil {
		return foot
	}

	g := holder.GetComment()
	if g == nil || len(g.Comments) != 1 {
		return foot
	}

	moved := movedComments(holder, g.Comments[0].Token)
	if len(moved) == 0 {
		return foot
	}

	cms := make([]*ast.CommentNode, 0, len(foot.Comments))
	for _, c := range foot.Comments {
		if !slices.Contains(moved, c.Token) {
			cms = append(cms, c)
		}
	}

	if len(cms) == len(foot.Comments) {
		return foot
	}

	if len(cms) == 0 {
		return nil
	}

	rest := &ast.CommentGroupNode{BaseNode: &ast.BaseNode{}, Comments: cms}
	rest.SetPath(foot.GetPath())

	return rest
}
