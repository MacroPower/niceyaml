package docparse

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// levelExplicitKeyValues lowers the indent level of each flow collection
// in f that is the value of an explicit key of a block mapping. The
// collection takes the level of the "?" of that key.
//
// Go-yaml's printer writes the ":" of an explicit key of a block mapping
// on the last line of the key. It writes a flow collection value with a
// deeper indent level than the "?" on a line of its own, at the column of
// the collection in the text. That column can stand at or left of the
// column of the node of the key in the printed text. YAML then reads the
// collection as another key, one without a ":", and the parse refuses the
// text. Without the change of the level, the tree of "- ? A\n  : [1]\n"
// prints "- ? A:\n    [1]\n". With the level of the "?", the printer
// writes the collection after the ":", as it writes a scalar. The tree
// then prints "- ? A: [1]\n".
//
// The value keeps its level when the printed key ends in a comment, as the
// key of "- ? A # c\n  : [1]\n" does. On the line of the ":", the value
// becomes part of that comment. On a line of its own, it does not.
//
// The value also keeps its level when the pair has a comment after its ":"
// and the value starts right of the node on the last printed line of the
// key. The printer then writes that comment after the ":" and the value on
// a line of its own, where it reads back. When the value is on the line of
// the ":", the printer drops the comment. The tree of
// "? A\n: # c\n    [1]\n" prints "? A: # c\n    [1]\n".
//
// The check uses the printed node, not the node in the input, because the
// printer moves a block sequence key right. The tree of
// "? - A\n: # c\n      [1]\n" prints "?   - A: [1]\n" and drops the
// comment. On a line of its own, the value stands at the printed column of
// A, and a Source refuses the text "?   - A: # c\n      [1]\n".
//
// The pairs inside the node of an explicit key keep their levels too. The
// printer writes the ":" of the outer key after the inner value. With the
// inner value on the line of the inner ":", the tree of
// "? ? B\n  : [1]\n: [2]\n" prints "?   ? B: [1]: [2]\n", which does not
// parse.
func levelExplicitKeyValues(f *ast.File) {
	for _, doc := range f.Docs {
		ast.Walk(explicitValueLeveler{}, doc)
	}
}

// explicitValueLeveler is an [ast.Visitor] that lowers the level of each
// flow collection value of an explicit key that it visits, as
// [levelExplicitKeyValues] describes. It does not visit the node of an
// explicit key.
type explicitValueLeveler struct{}

// Visit implements [ast.Visitor].
func (l explicitValueLeveler) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingKeyNode:
		return nil

	case *ast.MappingValueNode:
		levelExplicitKeyValue(n)
	}

	return l
}

// levelExplicitKeyValue gives the first token of the value of pair the
// indent level of the "?" of its key. It does so only for a pair of a
// block mapping with an explicit key and a flow collection value of a
// deeper level. The printed key must not end in a comment. When the pair
// has a comment after its ":", its value must also start at or left of the
// node on the last printed line of the key.
func levelExplicitKeyValue(pair *ast.MappingValueNode) {
	if pair.IsFlowStyle {
		return
	}

	if _, explicit := pair.Key.(*ast.MappingKeyNode); !explicit || !isFlowCollection(pair.Value) {
		return
	}

	key, value := pair.Key.GetToken(), pair.Value.GetToken()
	if key == nil || key.Position == nil || value == nil || value.Position == nil {
		return
	}

	if value.Position.IndentLevel <= key.Position.IndentLevel || endsInComment(pair.Key.String()) {
		return
	}

	if pair.Key.GetComment() != nil &&
		value.Position.Column > lastLineNodeColumn(pair.Key.String(), key.Position.Column) {
		return
	}

	// The parse gives each token of the tree a Position of its own, so the
	// write does not change any other token.
	value.Position.IndentLevel = key.Position.IndentLevel
}

// endsInComment reports whether the last token of text is a comment.
func endsInComment(text string) bool {
	tks := yamlscan.Tokenize(text)

	return len(tks) > 0 && tks[len(tks)-1].Type == token.CommentType
}

// lastLineNodeColumn returns the 1-based column of the first node on the
// last line of text, the printed text of an explicit key whose "?" stands
// at column col. The node starts after the spaces and the "?" and "-"
// indicators that open the line. The first line of text starts at col, and
// each later line starts at column 1.
func lastLineNodeColumn(text string, col int) int {
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text, col = text[i+1:], 1
	}

	n := 0
	for n < len(text) {
		switch {
		case text[n] == ' ':
			n++
		case (text[n] == '?' || text[n] == '-') && (n+1 == len(text) || text[n+1] == ' '):
			n++
		default:
			return col + n
		}
	}

	return col + n
}

// isFlowCollection reports whether n is a flow sequence or a flow mapping.
func isFlowCollection(n ast.Node) bool {
	switch v := n.(type) {
	case *ast.SequenceNode:
		return v.IsFlowStyle
	case *ast.MappingNode:
		return v.IsFlowStyle
	}

	return false
}
