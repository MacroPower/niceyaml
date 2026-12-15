package astnode

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// Misnested calls found with the token of each block entry or item under
// node that go-yaml's parse nests too deep. The calls come in the order of
// the text. An entry or an item lies too deep when its indentation does
// not let YAML nest it there. Misnested also passes props, the anchor or
// the tag that holds the collection of that entry or item, or nil. It
// stops when found returns false, and it reports whether it stopped.
//
// YAML nests a collection below an entry or an item only when the
// collection starts past the column of that entry or that "-". A block
// sequence can also start at the column of the key whose value it is.
// Go-yaml's parser nests the lines after a tag on an empty value in that
// value anyway. So it reads b of "a: !t\nb: 1" as an entry of the value
// of a. It does the same after an anchor on an empty item, as it reads r1
// of "r0:\n- &x0\nr1: 1" as an entry of the item. A flow collection does
// not count, because YAML reads it by its brackets.
//
// The parse of niceyaml reads a tag of the YAML core schema in a form
// that go-yaml does not reserve as the tag that it names. Such forms are
// a verbatim tag, as in "!<tag:yaml.org,2002:str>", and a tag whose %TAG
// handle maps to the core prefix, as "!e!str" does after a %TAG directive
// that maps "!e!" to "tag:yaml.org,2002:". So the parse reads b of
// "a: !<tag:yaml.org,2002:str>\nb: 1" beside a, and a holds the empty
// string. Go-yaml reads such a tag as a local tag. So it nests the lines
// after the tag in its value, as it does after "!t". For such a tag on an
// empty value, Misnested calls found once, with the first token on a
// later line and with the tag as props. A ":" on that line does not
// count, because it ends the key that the tag stands on, as in
// "!<tag:yaml.org,2002:str>\n: b". The parse writes the empty value of a
// sequence tag, as in "!<tag:yaml.org,2002:seq>", as a block sequence
// without items, and that sequence counts as empty too. The tags on the
// content of an explicit key do not count. Go-yaml reads the lines after
// them outside the key, as it reads "? !<tag:yaml.org,2002:str>\n? 1" as
// two keys.
func Misnested(node ast.Node, found func(tk *token.Token, props ast.Node) bool) bool {
	return misnested(node, 0, 0, nil, found)
}

// misnested is [Misnested] for node, whose block entries start at a
// column of keyMin or more and whose block items start at a column of
// seqMin or more. The props are the anchor or the tag that holds node.
func misnested(node ast.Node, keyMin, seqMin int, props ast.Node, found func(*token.Token, ast.Node) bool) bool {
	switch n := node.(type) {
	case *ast.AnchorNode:
		return misnested(n.Value, keyMin, seqMin, n, found)

	case *ast.TagNode:
		if tk := lineAfterCoreTag(n); tk != nil && !found(tk, n) {
			return true
		}

		return misnested(n.Value, keyMin, seqMin, n, found)

	case *ast.MappingKeyNode:
		// The check for a core tag skips the properties of the key.
		value, keyProps := n.Value, props
		for {
			switch p := value.(type) {
			case *ast.AnchorNode:
				value, keyProps = p.Value, p
				continue

			case *ast.TagNode:
				value, keyProps = p.Value, p
				continue
			}

			break
		}

		return misnested(value, keyMin, seqMin, keyProps, found)

	case *ast.MappingValueNode:
		return misnestedEntry(n, keyMin, props, found)

	case *ast.MappingNode:
		if n.IsFlowStyle {
			return false
		}

		for _, e := range n.Values {
			if misnestedEntry(e, keyMin, props, found) {
				return true
			}
		}

	case *ast.SequenceNode:
		if n.IsFlowStyle {
			return false
		}

		for i, v := range n.Values {
			tk := entryToken(n, i)
			if tk == nil || tk.Position == nil {
				continue
			}

			col := tk.Position.Column - 1
			if col < seqMin && !found(tk, props) {
				return true
			}

			if misnested(v, col+1, col+1, nil, found) {
				return true
			}
		}
	}

	return false
}

// misnestedEntry calls found with the token of e, an entry of a block
// mapping, when it starts at a column less than keyMin. It then calls
// found for the entries and the items in the key and the value of e. For
// an explicit key, it checks the node after the "?", as the compact
// mapping of "? 1: !t\nb: 1". The entries of that node start right of the
// "?", and the items of a block sequence can start at its column, as in
// "? \n- a\n: c". A key that holds only a tag on a line above its ":",
// as in "!t\n : b", starts at the column of the ":", because the mapping
// of the entry takes that column. It reports whether found stopped it.
func misnestedEntry(e *ast.MappingValueNode, keyMin int, props ast.Node, found func(*token.Token, ast.Node) bool) bool {
	// The token of a key is its first token: the "?" of an explicit key,
	// the first property of a key with properties, or the key itself.
	tk := Token(e.Key)
	if tk == nil || tk.Position == nil {
		return false
	}

	col := tk.Position.Column - 1
	if _, ok := e.Key.(*ast.TagNode); ok && e.Start != nil && e.Start.Position != nil &&
		e.Start.Position.Line > tk.Position.Line {
		col = e.Start.Position.Column - 1
	}

	if col < keyMin && !found(tk, props) {
		return true
	}

	if misnested(e.Key, col+1, col, nil, found) {
		return true
	}

	return misnested(e.Value, col+1, col, nil, found)
}

// lineAfterCoreTag returns the first token on a line after tag that
// go-yaml nests in the value of tag, or nil. The parse of niceyaml reads
// that token outside the value. Such a tag names a tag of the YAML core
// schema in a form that go-yaml does not reserve, such as
// "!<tag:yaml.org,2002:str>", and it stands on an empty value. The
// comments after the tag do not count. Neither does a token that ends
// the document, because go-yaml then reads the tag on a null.
func lineAfterCoreTag(tag *ast.TagNode) *token.Token {
	start := tag.Start
	if start == nil || start.Position == nil || !unwritten(tag.Value, start) && !emptyBlockSequence(tag.Value) {
		return nil
	}

	name := yamlscan.NodeTag(tag)
	if _, ok := token.ReservedTagKeywordMap[name]; !ok || name == token.ReservedTagKeyword(start.Value) {
		return nil
	}

	tk := start.Next
	// The tokens on the line of the tag before a ":" do not count. They
	// are an anchor after the tag, as in "!<tag:yaml.org,2002:seq> &x",
	// and the empty value that the parse writes for a scalar tag. A ":" on
	// that line ends the key that the tag stands on.
	for tk != nil && (tk.Type == token.CommentType || tk.Position != nil &&
		tk.Position.Line == start.Position.Line && tk.Type != token.MappingValueType) {
		tk = tk.Next
	}

	if tk == nil || tk.Position == nil || tk.Position.Line <= start.Position.Line {
		return nil
	}

	if tk.Type == token.MappingValueType || tk.Type == token.DocumentHeaderType || tk.Type == token.DocumentEndType {
		return nil
	}

	return tk
}

// emptyBlockSequence reports whether node is a block sequence without
// items. The parse writes one for the empty value of a sequence tag, as
// in "a: !<tag:yaml.org,2002:seq>\nb: 1", and it gives the sequence the
// token of the next line.
func emptyBlockSequence(node ast.Node) bool {
	seq, ok := node.(*ast.SequenceNode)

	return ok && !seq.IsFlowStyle && len(seq.Values) == 0
}
