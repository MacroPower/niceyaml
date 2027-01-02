package yamlparse

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/goccy/go-yaml/ast"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"github.com/goccy/go-yaml/token"
)

func newMappingNode(ctx *context, tk *Token, isFlow bool, values ...*ast.MappingValueNode) (*ast.MappingNode, error) {
	node := ast.Mapping(tk.RawToken(), isFlow, values...)
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newMappingValueNode(ctx *context, colonTk, entryTk *Token, key ast.MapKeyNode, value ast.Node) (*ast.MappingValueNode, error) {
	node := ast.MappingValue(colonTk.RawToken(), key, value)
	node.SetPath(ctx.path)
	node.CollectEntry = entryTk.RawToken()
	if key.GetToken().Position.Line == value.GetToken().Position.Line {
		// originally key was commented, but now that null value has been added, value must be commented.
		if err := setLineComment(ctx, value, colonTk); err != nil {
			return nil, err
		}
	} else if target := colonCommentTarget(ctx, key, value); target != nil && colonTk.LineComment != nil {
		// niceyaml: go-yaml writes the comment of the key before the ":"
		// when it writes the value on the line of the key. So the node of
		// the value that go-yaml writes last on that line takes the
		// comment of the ":", ahead of the comments that the node holds.
		if err := setColonComment(ctx, target, colonTk); err != nil {
			return nil, err
		}
	} else {
		if err := setLineComment(ctx, key, colonTk); err != nil {
			return nil, err
		}
	}
	// niceyaml: the comment after the "," of a flow mapping stands before
	// the pair after it, so the pair takes it. On the value or the key,
	// the printer and the formatter write it after the node, and it
	// replaces the comment that the node holds.
	if err := setLineComment(ctx, node, entryTk); err != nil {
		return nil, err
	}
	return node, nil
}

// setColonComment gives target the line comment of colonTk, the ":" of a
// pair whose value starts on a later line. It puts that comment before the
// comments that target holds. A block scalar writes its comment group on
// the line of its indicator, one comment after another. A second comment
// there starts a line between the indicator and the content. So a block
// scalar holds only the comment of the ":", and its value takes the
// comments that the block scalar held.
func setColonComment(ctx *context, target ast.Node, colonTk *Token) error {
	toks := []*token.Token{colonTk.LineComment}
	if lit, ok := target.(*ast.LiteralNode); ok {
		if g := lit.GetComment(); g != nil {
			if err := lit.Value.SetComment(g); err != nil {
				return err
			}
		}
	} else if g := target.GetComment(); g != nil {
		for _, c := range g.Comments {
			toks = append(toks, c.Token)
		}
	}
	comment := ast.CommentGroup(toks)
	comment.SetPath(ctx.path)
	return target.SetComment(comment)
}

// colonCommentTarget returns the node that takes the line comment of the
// ":" of a pair whose value starts on a later line, or nil when the key
// keeps that comment. Go-yaml writes a scalar value, and a value under an
// anchor or a tag, on the line of the key and the ":". The key writes its
// comment before the ":". So the node of such a value that go-yaml writes
// last on that line takes the comment instead.
//
// That node is the scalar, the header of a block scalar, the name of an
// alias, or a flow collection under an anchor or a tag. Go-yaml writes a
// flow collection at the indent of the key or left of it on the line of
// the key too. Below an anchor, the name of the anchor takes the comment
// of a block collection. Below a tag, the tag takes it, and go-yaml does
// not write it.
//
// Go-yaml writes the comment of the key after the ":" for a block
// collection, and for a flow collection on a deeper line. So the key keeps
// it there. The key keeps it in a flow collection, and for an explicit
// key, too.
func colonCommentTarget(ctx *context, key ast.MapKeyNode, value ast.Node) ast.Node {
	if ctx.isFlow {
		return nil
	}
	if _, explicit := key.(*ast.MappingKeyNode); explicit {
		return nil
	}
	n, props := value, false
	for {
		switch v := n.(type) {
		case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
			*ast.NullNode, *ast.InfinityNode, *ast.NanNode, *ast.LiteralNode:
			return n
		case *ast.MappingNode, *ast.SequenceNode:
			if isBlockStyle(n) {
				return nil
			}
			if props || n.GetToken().Position.IndentLevel <= key.GetToken().Position.IndentLevel {
				return n
			}
			return nil
		case *ast.AliasNode:
			return v.Value
		case *ast.AnchorNode:
			if v.Value == nil || isBlockStyle(v.Value) {
				return v.Name
			}
			n, props = v.Value, true
		case *ast.TagNode:
			if v.Value == nil || isBlockStyle(v.Value) {
				return v
			}
			n, props = v.Value, true
		default:
			return nil
		}
	}
}

// isBlockStyle reports whether n itself is a block mapping, a block
// sequence, or a pair of a block mapping. Unlike isBlockCollection, it
// does not look past an anchor or a tag.
func isBlockStyle(n ast.Node) bool {
	switch v := n.(type) {
	case *ast.MappingNode:
		return !v.IsFlowStyle
	case *ast.SequenceNode:
		return !v.IsFlowStyle
	case *ast.MappingValueNode:
		return !v.IsFlowStyle
	}
	return false
}

func newMappingKeyNode(ctx *context, tk *Token) (*ast.MappingKeyNode, error) {
	node := ast.MappingKey(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newAnchorNode(ctx *context, tk *Token) (*ast.AnchorNode, error) {
	node := ast.Anchor(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newAliasNode(ctx *context, tk *Token) (*ast.AliasNode, error) {
	node := ast.Alias(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newDirectiveNode(ctx *context, tk *Token) (*ast.DirectiveNode, error) {
	node := ast.Directive(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newMergeKeyNode(ctx *context, tk *Token) (*ast.MergeKeyNode, error) {
	node := ast.MergeKey(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newNullNode(ctx *context, tk *Token) (*ast.NullNode, error) {
	node := ast.Null(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newBoolNode(ctx *context, tk *Token) (*ast.BoolNode, error) {
	node := ast.Bool(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newIntegerNode(ctx *context, tk *Token) (*ast.IntegerNode, error) {
	node := ast.Integer(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newFloatNode(ctx *context, tk *Token) (*ast.FloatNode, error) {
	node := ast.Float(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newInfinityNode(ctx *context, tk *Token) (*ast.InfinityNode, error) {
	node := ast.Infinity(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newNanNode(ctx *context, tk *Token) (*ast.NanNode, error) {
	node := ast.Nan(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newStringNode(ctx *context, tk *Token) (*ast.StringNode, error) {
	node := ast.String(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newLiteralNode(ctx *context, tk *Token) (*ast.LiteralNode, error) {
	node := ast.Literal(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newTagNode(ctx *context, tk *Token) (*ast.TagNode, error) {
	node := ast.Tag(tk.RawToken())
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

func newSequenceNode(ctx *context, tk *Token, isFlow bool) (*ast.SequenceNode, error) {
	node := ast.Sequence(tk.RawToken(), isFlow)
	node.SetPath(ctx.path)
	if err := setLineComment(ctx, node, tk); err != nil {
		return nil, err
	}
	return node, nil
}

// newTagDefaultScalarValueNode returns the default value of tag, a tag
// whose reserved name is name, such as "" for "!!str". Name differs from
// the text of a tag that names a core tag through a %TAG handle or as a
// verbatim tag, such as "!e!int" or "!<tag:yaml.org,2002:int>".
//
// niceyaml: the value sits one column after the start of base. Base is
// the tag, or the anchor name after the tag, as in "[!!int &x ]". So the
// value sits where the null of "? !!int &x\n: a" sits in a block mapping.
//
// The value does not link to the tokens before it. So its IndentNum in a
// block mapping counts the columns before the tag, which hold the "- " of
// "- !!str : a". In a flow collection, it keeps the IndentNum of base.
//
// A converting tag, "!!int", "!!float", "!!bool", or "!!timestamp", holds
// an implicit null, as it does without content in a block collection. YAML
// gives a tag without content empty content, which these tags do not
// convert. So a decode refuses "[!!int , 1]" as it refuses
// "- !!int\n- 1". Go-yaml gives such a tag 0, 0.0, false, or "".
func newTagDefaultScalarValueNode(ctx *context, base, tag *token.Token, name token.ReservedTagKeyword) (ast.ScalarNode, error) {
	pos := *(base.Position)
	pos.Column++
	if !ctx.isFlow {
		pos.IndentNum = tag.Position.Column - 1
	}

	var (
		tk   *Token
		node ast.ScalarNode
	)
	switch name {
	case token.StringTag, token.BinaryTag:
		tk = &Token{Token: token.New("", "", &pos)}
		n, err := newStringNode(ctx, tk)
		if err != nil {
			return nil, err
		}
		node = n
	case token.NullTag:
		tk = &Token{Token: token.New("null", "null", &pos)}
		n, err := newNullNode(ctx, tk)
		if err != nil {
			return nil, err
		}
		node = n
	case token.IntegerTag, token.FloatTag, token.BooleanTag, token.TimestampTag:
		tk = &Token{Token: token.New("null", "null", &pos)}
		tk.Token.Type = token.ImplicitNullType
		n, err := newNullNode(ctx, tk)
		if err != nil {
			return nil, err
		}
		node = n
	default:
		return nil, errors.ErrSyntax(fmt.Sprintf("cannot assign default value for %q tag", tag.Value), tag)
	}
	ctx.insertToken(tk)
	ctx.goNext()
	return node, nil
}

func setLineComment(ctx *context, node ast.Node, tk *Token) error {
	if tk == nil || tk.LineComment == nil {
		return nil
	}
	comment := ast.CommentGroup([]*token.Token{tk.LineComment})
	comment.SetPath(ctx.path)
	if err := node.SetComment(comment); err != nil {
		return err
	}
	return nil
}

// addLineComment appends the line comment of tk to the comment group of
// node. The group thus keeps a comment that node already holds, such as
// the one after the "[" of a flow sequence. It calls setLineComment when
// node does not hold a group.
func addLineComment(ctx *context, node ast.Node, tk *Token) error {
	if tk == nil || tk.LineComment == nil {
		return nil
	}
	group := node.GetComment()
	if group == nil {
		return setLineComment(ctx, node, tk)
	}
	group.Comments = append(group.Comments, ast.Comment(tk.LineComment))
	return nil
}

// addHeadComment puts cm, the comment lines above value, before the
// comments of the group that value holds. The group thus keeps a comment
// that value already holds, such as the line comment of a tag. It calls
// setHeadComment when value does not hold a group.
func addHeadComment(cm *ast.CommentGroupNode, value ast.Node) error {
	if cm == nil {
		return nil
	}
	group := value.GetComment()
	if group == nil {
		return setHeadComment(cm, value)
	}
	group.Comments = append(cm.Comments, group.Comments...)
	return nil
}

// setHeadComment gives cm, the comment lines above value, to a target
// node as its head comment. The target is the first pair of a mapping with
// values and no comment of its own, and value itself otherwise.
//
// niceyaml: the target can hold a group whose first comment stands on a
// line above the token of the target, as the first pair of
// "# h\n{\n# i\na: 1}" holds "# i". The target then takes one group with
// the comments of cm and of that group, in the order of their positions in
// the text. Go-yaml replaces the group and loses the comment lines that
// the target held.
//
// The target merges a group that starts on the line of the token or after
// it the same way. Such a group holds the line comment of a scalar or a
// tag, or the comment after the first "-" of a block sequence. It can also
// hold the comment after the opening bracket of a flow collection. So the
// scalar of "a:\n  # d\n  b # e" holds "# d" and "# e", where go-yaml
// drops "# e". A line comment on the header of a block scalar gives way to
// cm. Go-yaml's printer writes the whole comment group of a block scalar
// on its header line, so a group of two comments breaks the scalar.
func setHeadComment(cm *ast.CommentGroupNode, value ast.Node) error {
	if cm == nil {
		return nil
	}
	target := value
	if n, ok := value.(*ast.MappingNode); ok && len(n.Values) != 0 && n.GetComment() == nil {
		target = n.Values[0]
	}
	cm = mergeHeadComment(cm, target)
	cm.SetPath(target.GetPath())
	return target.SetComment(cm)
}

// mergeHeadComment returns one group with the comments of cm and of the
// group that target holds, in the order of their positions in the text.
// It returns cm when target does not hold a comment, and when target is a
// block scalar whose group starts on the line of its header or after it.
func mergeHeadComment(cm *ast.CommentGroupNode, target ast.Node) *ast.CommentGroupNode {
	held := target.GetComment()
	tk := target.GetToken()
	if held == nil || len(held.Comments) == 0 || tk == nil {
		return cm
	}
	if _, literal := target.(*ast.LiteralNode); literal &&
		held.Comments[0].Token.Position.Line >= tk.Position.Line {
		return cm
	}
	tks := make([]*token.Token, 0, len(cm.Comments)+len(held.Comments))
	for _, c := range cm.Comments {
		tks = append(tks, c.Token)
	}
	for _, c := range held.Comments {
		tks = append(tks, c.Token)
	}
	slices.SortStableFunc(tks, func(a, b *token.Token) int {
		return cmp.Or(
			cmp.Compare(a.Position.Line, b.Position.Line),
			cmp.Compare(a.Position.Column, b.Position.Column),
		)
	})
	return ast.CommentGroup(tks)
}
