package encoder

import (
	"cmp"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// quoter is an [ast.Visitor] that double-quotes each string that go-yaml
// otherwise writes in a form that reads back as a different value or does not
// parse. It checks the unquoted, single-quoted, and literal block forms. It
// first replaces each literal or folded block from a marshaler's YAML with a
// string, as [quoter.unblock] describes. It then checks the text of such a
// block as it checks any other string.
//
// Only a marshaler's YAML puts a block collection in a flow collection. YAML
// forbids block style there, so the quoter sets flow style on each collection
// in a flow collection. It sets flow style on each empty collection too. The
// go-yaml printer writes an empty collection as "[]" or "{}" in either style.
// But it writes a collection in block style on the line after its anchor or
// its tag. There it writes "[]" or "{}" at the column of the key, as in "a:
// &a\n[]", which does not parse. In flow style, the printer writes "a: &a []".
//
// The go-yaml printer does not write any text for an empty node. So in a flow
// collection, the quoter writes an empty node as a value that go-yaml prints.
// In any style, it writes an empty node under the "!!binary" tag as an empty
// quoted string, which go-yaml reads as empty bytes. It does so under an
// anchor below the tag too.
//
// Outside a flow collection, the quoter writes each explicit key that does not
// hold a collection as an implicit key, as [quoter.implicitKey] describes. It
// writes a space after each alias that is a key, as [spaceAlias] describes.
type quoter struct {
	// Collects the blocks that [quoter.unblock] replaces.
	blocks *[]block
	// Holds the spaces per indentation level of the encode.
	indent int
	// Reports whether the visited node sits in a flow collection.
	flow bool
	// Reports whether a tag stands on the visited node, as in a
	// marshaler's YAML. A tag decides how go-yaml reads the scalar under it.
	tagged bool
}

// Visit implements [ast.Visitor].
func (q quoter) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.AnchorNode:
		// An anchor name is not a string value.
		ast.Walk(q, n.Value)

		return nil

	case *ast.AliasNode:
		// An alias holds an anchor name.
		return nil
	case *ast.TagNode:
		q.tagged = true

		tag := yamlscan.CoreTag(n.Start.Value)
		if null, ok := unanchor(n.Value).(*ast.NullNode); ok && null.Token.Type == token.ImplicitNullType &&
			(q.flow && scalarTags[tag] || tag == token.BinaryTag) {
			// The go-yaml parser rejects a tag on an empty node before the
			// end of a flow collection. Under the tag of a scalar type,
			// the quoter writes an empty quoted string instead.
			// [scalarTags] names the tags where go-yaml reads that string
			// as another value than the empty node. [quoter.emptyTag]
			// replaces an empty node under any other tag. Go-yaml's
			// decoder rejects an empty node under "!!binary" in block
			// style too. Under that tag, it reads the empty quoted string
			// as empty bytes, the value of the empty base64 text. So the
			// quoter writes that string in block style as well. The empty node
			// can stand under an anchor. A written null there does not read as
			// the empty node, because a decode reads "!!str null" as "null".
			pos := *null.Token.Position
			setContent(n, ast.String(&token.Token{Type: token.DoubleQuoteType, Position: &pos}))
		}

		return q

	case *ast.MappingNode:
		n.IsFlowStyle = n.IsFlowStyle || q.flow || len(n.Values) == 0

		return q.within(n.IsFlowStyle)

	case *ast.SequenceNode:
		n.IsFlowStyle = n.IsFlowStyle || q.flow || len(n.Values) == 0

		inner := q.within(n.IsFlowStyle)

		for i, value := range n.Values {
			n.Values[i] = inner.unblock(
				inner.emptyTag(value),
				n.Start.Position.Column,
				func(v ast.Node) { n.Values[i] = v },
			)

			if s, ok := n.Values[i].(*ast.StringNode); ok && !inner.flow {
				quoteEntry(s)
			}
		}

		return inner

	case *ast.MappingValueNode:
		n.IsFlowStyle = n.IsFlowStyle || q.flow
		if tk := n.Key.GetToken(); q.flow && tk != nil {
			// The go-yaml printer starts a key on a new line when a blank
			// line sits before the key in a marshaler's YAML. It indents that
			// line by the column of the key. A line of a flow collection can
			// then start at or left of the column of its block parent. The
			// printer does not start a new line for a key that does not link
			// to the token before it.
			tk.Prev = nil
		}

		if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && !n.IsFlowStyle {
			flowBelowProperties(explicit.Value)
		}

		n.Key = q.keySafe(n.Key)
		if _, ok := n.Key.(*ast.MappingKeyNode); ok && !n.IsFlowStyle {
			n.Key = q.implicitKey(n.Key)
		} else if !n.IsFlowStyle {
			n.Key = q.nullKey(n.Key)
		}

		spaceAlias(n.Key)

		col := n.Key.GetToken().Position.Column
		if _, ok := n.Key.(*ast.MappingKeyNode); ok {
			// The token of an explicit key is its "?" indicator, and the
			// go-yaml printer writes the key after "? ".
			col += 2
		}

		n.Value = q.unblock(q.emptyTag(n.Value), col, func(v ast.Node) { n.Value = v })

	case *ast.NullNode:
		if q.flow && n.Token.Type == token.ImplicitNullType {
			// The go-yaml printer does not write any text for an implicit
			// null. A flow sequence then holds an empty entry.
			n.Token.Type = token.NullType
		}

	case *ast.StringNode:
		q.quote(n, false)
	}

	return q
}

// within returns the quoter for the nodes of a collection. Flow reports
// whether the collection is a flow collection. A tag on the collection
// does not stand on the nodes in it.
func (q quoter) within(flow bool) quoter {
	q.flow = flow
	q.tagged = false

	return q
}

// emptyTag returns node, or the node under the tag in place of node. It
// replaces node when node is a tag on an empty node in a flow collection,
// and the tag is not in [scalarTags]. The go-yaml parser rejects a tag on
// an empty node before the end of a flow collection. Go-yaml reads an
// empty node under any tag outside [scalarTags] as null, as under "!!map",
// "!!seq", or a custom tag. Under such a tag, an empty quoted string does
// not parse or reads back as a string. So emptyTag drops the tag, and
// [quoter.Visit] writes the empty node as null.
//
// An anchor can stand between the tag and the empty node, as in "!t &a".
// EmptyTag then drops the tag and keeps the anchor, because a written null
// under the tag does not read as null. A decode reads "!t &a null" as the
// string "null", and it refuses "!!map &a null". EmptyTag also looks
// through an anchor on node.
func (q quoter) emptyTag(node ast.Node) ast.Node {
	switch n := node.(type) {
	case *ast.TagNode:
		null, ok := unanchor(n.Value).(*ast.NullNode)
		if ok && q.flow && null.Token.Type == token.ImplicitNullType &&
			!scalarTags[yamlscan.CoreTag(n.Start.Value)] {
			return n.Value
		}

	case *ast.AnchorNode:
		n.Value = q.emptyTag(n.Value)
	}

	return node
}

// nullKey returns key, which is not in a flow collection, with its empty node
// written as null. The go-yaml printer does not write any text for an implicit
// null, and go-yaml does not read every such key. It refuses an anchor on an
// empty key, as in "&a : c". It also refuses an empty key under the tag of a
// collection or under a custom tag, as in "!!map : c" or "!t : c".
//
// So nullKey drops a tag outside [scalarTags] on an empty node. It does so also
// when an anchor stands between the tag and the node, as in "!t &a : c". It
// moves the node under the tag to the column of the tag and links the node to
// the token before the tag. So the printer writes the node in the place of the
// tag.
//
// NullKey then marks the empty node under the anchors of key as null, so the
// printer writes "null: c" and "&a null: c". Go-yaml reads the empty node under
// such a tag as null too. Under a tag in [scalarTags], nullKey replaces the
// empty node as [unspacedNull] does.
func (q quoter) nullKey(key ast.MapKeyNode) ast.MapKeyNode {
	tag, ok := key.(*ast.TagNode)
	if ok && !scalarTags[yamlscan.CoreTag(tag.Start.Value)] {
		null, empty := unanchor(tag.Value).(*ast.NullNode)
		value, isKey := tag.Value.(ast.MapKeyNode)

		if empty && isKey && null.Token.Type == token.ImplicitNullType {
			tk := value.GetToken()
			value.AddColumn(tag.Start.Position.Column - tk.Position.Column)

			tk.Prev = tag.Start.Prev
			key = value
		}
	}

	// An anchor can stand above the tag, as in "&a !t : c".
	if k, ok := q.within(true).emptyTag(key).(ast.MapKeyNode); ok {
		key = k
	}

	if null, ok := unanchor(key).(*ast.NullNode); ok {
		null.Token.Type = token.NullType
	}

	unspacedNull(key)

	return key
}

// unspacedNull replaces the empty node of key when an anchor stands right
// on that node under a tag in [scalarTags], as in "!!null &a : c". The node
// that [spacedNull] returns takes its place.
func unspacedNull(key ast.MapKeyNode) {
	tag, ok := key.(*ast.TagNode)
	if !ok {
		return
	}

	if content, ok := spacedNull(tag); ok {
		setContent(tag, content)
	}
}

// spacedNull returns the node that takes the place of the empty node under tag
// in a key, and true. It does so when an anchor stands right on the empty
// node. The caller passes a tag in [scalarTags]. The go-yaml printer writes
// the anchor right before the ":", as in "!!null &a: c", and YAML 1.2 reads
// "&a:" as the anchor "a:". With a written null, the printer writes "!!null &a
// null: c", which reads back as the same key.
//
// A decode reads a written null under "!!str" or "!!binary" by its text. So
// there spacedNull returns the empty string, and the printer writes
// "!!str &a \"\": c". SpacedNull returns nil and false for a tag on any other
// node. It does not change tag.
func spacedNull(tag *ast.TagNode) (ast.Node, bool) {
	if _, ok := tag.Value.(*ast.AnchorNode); !ok {
		return nil, false
	}

	null, ok := unanchor(tag.Value).(*ast.NullNode)
	if !ok || null.Token.Type != token.ImplicitNullType {
		return nil, false
	}

	switch yamlscan.CoreTag(tag.Start.Value) {
	case token.StringTag, token.BinaryTag:
		tk := *null.Token
		tk.Type, tk.Value, tk.Origin = token.DoubleQuoteType, "", `""`

		return ast.String(&tk), true

	default:
		return writtenNull(null), true
	}
}

// setContent puts content under tag in place of the node that [unanchor]
// returns for the value of tag, so the anchors below tag hold it.
func setContent(tag *ast.TagNode, content ast.Node) {
	anchor, ok := tag.Value.(*ast.AnchorNode)
	if !ok {
		tag.Value = content

		return
	}

	for {
		inner, ok := anchor.Value.(*ast.AnchorNode)
		if !ok {
			break
		}

		anchor = inner
	}

	anchor.Value = content
}

// block is a literal or folded block of a marshaler's YAML that
// [quoter.unblock] replaces with a string.
type block struct {
	// Holds the string that replaces the block.
	str *ast.StringNode
	// Puts a node in place of str in the parent of str. It is nil for a
	// string at the root of the document.
	set func(ast.Node)
}

// unblock returns node, or a string in place of node when node is a
// literal or folded block. Such a block comes from a marshaler whose
// output go-yaml parses. The go-yaml printer writes the lines of such a
// block with the indentation that they had in that output. The block then
// does not move with its key or its sequence entry. The string holds the
// text of the block, and it sits at col, the column of the key or the
// sequence that holds node. The go-yaml printer indents the string from
// there by the indent of the encode, as it indents a string that the
// encoder builds. The string thus loses the folded style and the
// indentation indicator of the block. Unblock looks through the tags and
// anchors that a marshaler's YAML can put on the block.
//
// Set puts a node in the place of node in its parent, and it is nil for the
// root of the document. Unblock records the string and set in q.blocks, so
// that [commentBlocks] can replace the string.
func (q quoter) unblock(node ast.Node, col int, set func(ast.Node)) ast.Node {
	switch n := node.(type) {
	case *ast.LiteralNode:
		str := q.blockString(n, col)
		*q.blocks = append(*q.blocks, block{str: str, set: set})

		return str

	case *ast.TagNode:
		n.Value = q.unblock(n.Value, col, func(v ast.Node) { n.Value = v })
	case *ast.AnchorNode:
		n.Value = q.unblock(n.Value, col, func(v ast.Node) { n.Value = v })
	}

	return node
}

// blockString returns a string at the column col that holds the text of
// lit, as [quoter.unblock] describes. Like each string that go-yaml's
// encoder builds, the string has its text as its origin. A text without a
// line break, as of the block "|-\n  a: b", does not print as a block.
// Go-yaml's encoder double-quotes a Go string of such a text that does not
// read back unquoted, such as "a: b". BlockString double-quotes the string
// of such a block by the same rule. It double-quotes that string in a flow
// collection too. A program can build a block without a position, and the
// string then does not have one either.
func (q quoter) blockString(lit *ast.LiteralNode, col int) *ast.StringNode {
	var pos *token.Position

	if p := lit.Start.Position; p != nil {
		moved := *p
		moved.Column = col
		moved.IndentNum = q.indent
		pos = &moved
	}

	s := lit.Value.Value
	tk := token.New(s, s, pos)

	if !strings.ContainsAny(s, "\n\r") && (q.flow || token.IsNeedQuoted(s)) {
		tk.Type = token.DoubleQuoteType
	}

	return ast.String(tk)
}

// commentBlocks keeps the line comment of each string in blocks that the
// go-yaml printer writes as a literal block. It returns root, or the node
// that takes the place of root. The printer drops the line comment of such
// a string. So commentBlocks puts a literal block in place of the string,
// with the text that the printer writes for the string. The printer writes
// the comment of a literal block on the line of its header, after the
// header.
//
// The printer trims every space and line break from the end of the text of a
// literal block. So the block cannot hold the text of a string that keeps more
// than one final line break. CommentBlocks double-quotes such a string instead.
// The header line of a block holds one comment, so commentBlocks also
// double-quotes a string whose comment has more than one line. The printer
// writes the first line of the comment after the quotes and each later line on
// a line of its own below.
func commentBlocks(root ast.Node, blocks []block) ast.Node {
	for _, b := range blocks {
		s := b.str
		if s.GetComment() == nil || s.Token.Type == token.DoubleQuoteType || !strings.Contains(s.Value, "\n") {
			continue
		}

		header, lines, _ := strings.Cut(s.String(), "\n")
		if len(s.GetComment().Comments) > 1 || strings.TrimRight(strings.TrimRight(lines, " "), "\n") != lines {
			s.Token.Type = token.DoubleQuoteType

			continue
		}

		pos := *s.Token.Position
		lit := ast.Literal(token.Literal(header, header, &pos))
		lit.Value = ast.String(&token.Token{
			Type:     token.StringType,
			Value:    s.Value,
			Origin:   lines,
			Position: &pos,
		})

		lit.Comment = s.GetComment()

		if b.set == nil {
			root = lit
		} else {
			b.set(lit)
		}
	}

	return root
}

// keySafe returns key, or a string in place of key when key is a literal
// block, as [quoter.unblock] describes. It quotes a string in key by the rules
// of an implicit key. These rules double-quote the string of a block whose
// text holds a line break. It looks through the "?" of an explicit key, and
// through the tags and anchors that a marshaler's YAML can put on a key. It
// replaces a literal block under them the same way. It replaces a tagged empty
// node as [quoter.emptyTag] describes, and a tag on anchors of an empty node
// as [quoter.anchoredEmptyTag] describes.
func (q quoter) keySafe(key ast.MapKeyNode) ast.MapKeyNode {
	switch k := key.(type) {
	case *ast.StringNode:
		q.quote(k, true)
	case *ast.LiteralNode:
		var col int

		if pos := k.Start.Position; pos != nil {
			col = pos.Column
		}

		s := q.blockString(k, col)
		q.quote(s, true)

		return s

	case *ast.MappingKeyNode:
		if inner, ok := k.Value.(ast.MapKeyNode); ok {
			k.Value = q.keySafe(inner)
		}

	case *ast.TagNode:
		if null, ok := q.emptyTag(k).(*ast.NullNode); ok {
			return null
		}

		if value := q.anchoredEmptyTag(k); value != nil {
			return value
		}

		if inner, ok := k.Value.(ast.MapKeyNode); ok {
			tagged := q
			tagged.tagged = true
			k.Value = tagged.keySafe(inner)
		}

	case *ast.AnchorNode:
		if inner, ok := k.Value.(ast.MapKeyNode); ok {
			k.Value = q.keySafe(inner)
		}
	}

	return key
}

// anchoredEmptyTag returns the anchors under tag, a tag on a key in a flow
// collection. Tag must lie outside [scalarTags], and the anchors must
// stand on an empty node. It returns nil otherwise. The go-yaml parser
// reads the empty node under the anchors as null, as in "? !t &a\n: c".
// The printer writes that null as "null", and go-yaml reads "!!merge &a
// null" as a merge key, which a decode refuses. So anchoredEmptyTag drops
// the tag and keeps the anchors, as [quoter.nullKey] does in block style.
// It moves the anchors to the column of the tag and links them to the
// token before the tag.
func (q quoter) anchoredEmptyTag(tag *ast.TagNode) ast.MapKeyNode {
	if !q.flow || scalarTags[yamlscan.CoreTag(tag.Start.Value)] {
		return nil
	}

	value, ok := tag.Value.(*ast.AnchorNode)
	if !ok {
		return nil
	}

	null, ok := unanchor(value).(*ast.NullNode)
	if !ok || null.Token.Type != token.ImplicitNullType {
		return nil
	}

	tk := value.GetToken()
	value.AddColumn(tag.Start.Position.Column - tk.Position.Column)

	tk.Prev = tag.Start.Prev

	return value
}

// implicitKey returns key, or the node after the "?" of key when key is an
// explicit key in a block mapping. Only a marshaler's YAML, an AST node in
// the value, or a collection key holds such a key. A collection key is a
// key of a Go map, a yaml.MapSlice, or a yaml.MapItem whose node is a
// collection, such as an array or a struct key. The encoder of the yamlencode
// package writes such a key as an explicit key.
//
// The go-yaml printer writes the value of an explicit key on the line of the
// key, as in "? 1: 2". Go-yaml reads that line as the key 1 with the value 2.
// YAML 1.2 reads it as an explicit key that holds the mapping {1: 2}, with a
// null value.
//
// Go-yaml's parser refuses a flow collection without the "?" as an implicit
// key of a block mapping, as in "[a]: c". So implicitKey returns key when the
// node after "?" is a collection under the tags and anchors on it. Then
// [printable] puts the ":" of such a key on the line below the key. Otherwise,
// the node after "?" passed [quoter.keySafe], which quotes it by the rules of
// an implicit key, so it reads back as the same key without "?".
//
// Go-yaml does not read a tag on an empty node as an implicit key when the tag
// is not in [scalarTags], as in "!!map : 2". So the function replaces such a
// node as [quoter.emptyTag] does in a flow collection, and the printer writes
// the empty node as null. Go-yaml reads the empty node under such a tag as
// null too. ImplicitKey moves the node to the column of "?".
//
// The printer writes a blank line before a key when the line of the key
// sits two or more lines after the token that the key links to. The node
// after "?" links to "?", to a comment, or to no token when keySafe built
// a string in place of a literal block. So the function puts the node on the
// line of "?" and links it to the token before "?".
//
// When "?" opens a sequence entry, the printer measures from the token before
// the "-" and subtracts the line breaks in the text of the key. That text runs
// up to the ":" on the next line. So the function also skips each "-" before
// "?" and puts the node on the line of the outermost "-" that it skips. The
// printer then misses a blank line after a skipped "-". So the function
// moves the node one line down when the input has such a blank line. The
// node takes the link of the outermost "-" or "?".
func (q quoter) implicitKey(key ast.MapKeyNode) ast.MapKeyNode {
	explicit, ok := key.(*ast.MappingKeyNode)
	if !ok {
		return key
	}

	inner, ok := explicit.Value.(ast.MapKeyNode)
	if !ok || collection(inner) {
		return key
	}

	inner = q.nullKey(inner)

	mark, tk := explicit.Start, inner.GetToken()
	inner.AddColumn(mark.Position.Column - tk.Position.Column)

	first, prev := mark, mark.Prev
	for prev != nil && prev.Type == token.SequenceEntryType {
		first, prev = prev, prev.Prev
	}

	tk.Prev = prev
	tk.Position.Line = first.Position.Line

	for t := first; t != mark; t = t.Next {
		if t.Next.Position.Line-t.Position.Line > 1 {
			tk.Position.Line++

			break
		}
	}

	return inner
}

// aliasName is the name of an alias that is a mapping key, as [spaceAlias]
// describes. It prints as the name with a space after it, and it keeps the
// token, the value, and the comment of the name. Its methods take a pointer,
// because the decoder checks whether the name of an alias is a nil pointer.
// That check panics on a struct.
type aliasName struct {
	ast.Node
}

// String implements [ast.Node].
func (n *aliasName) String() string {
	return n.Node.String() + " "
}

// spaceAlias puts the name of the alias in key in an [aliasName]. The
// go-yaml printer then writes a space between the alias and its ":", as in
// "*a : c". Key holds an alias when it is one, or when it is an explicit
// key in a flow collection with an alias after its "?". The alias can have
// a tag on it, as in "!!str *a : c". Only a marshaler's YAML holds such a
// key. The printer writes the ":" right after the key, as in "*a: c". YAML
// 1.2 allows ":" in an anchor name, so go-yaml and other YAML 1.2 parsers
// read "*a:" as the alias of "a:". They then do not find the ":" of the key.
func spaceAlias(key ast.MapKeyNode) {
	node := ast.Node(key)
	if explicit, ok := key.(*ast.MappingKeyNode); ok {
		node = explicit.Value
	}

	for {
		tag, ok := node.(*ast.TagNode)
		if !ok {
			break
		}

		node = tag.Value
	}

	alias, ok := node.(*ast.AliasNode)
	if !ok || alias.Value == nil {
		return
	}

	if _, spaced := alias.Value.(*aliasName); !spaced {
		alias.Value = &aliasName{alias.Value}
	}
}

// astMarshalers returns the go-yaml options that write each AST node as
// [printable] returns it. Without them, the encoder calls the MarshalYAML
// method of an AST node, which prints the node, and it parses that text again.
// The printer writes these nodes in a form that the parse refuses or misreads:
//
//   - An alias key, which it writes right before its ":", as in "*a: c". YAML
//     1.2 reads "*a:" as the alias of "a:". So the parse rejects the text, or
//     it reads an explicit key "? *a: c" as the alias of "a:".
//   - The value of an explicit key, which it writes on the line of the key, as
//     in "? [a]: c". The parse reads such a line as a key that holds the
//     mapping {[a]: c}.
//   - A literal or folded block. The printer writes the source text of the
//     block in place of its value, without the line breaks at the end, as
//     [blockLines] describes.
//   - A single-quoted string with line breaks. The printer writes the line
//     breaks as they are, and the parse folds them, as [foldsBreaks]
//     describes.
//   - A plain string with a line break, which it writes as a literal block.
//     The parse refuses such a block in a flow collection.
//   - Some comments, which it writes where they change what the text holds, as
//     [uncommented] describes.
//
// The options name each type of node in [astNodeTypes]. The encoder calls
// their functions for a node in a slot of the type of the node and for a node
// inside an interface, such as an entry of a map[string]any. The functions
// refuse a node that contains itself and a node with a string that is not
// UTF-8, as [printedYAML] describes.
func astMarshalers() []yamlencode.EncodeOption {
	opts := make([]yamlencode.EncodeOption, 0, len(astNodeTypes))
	for _, n := range astNodeTypes {
		opts = append(opts, n.option)
	}

	return opts
}

// astNodeType is a type of AST node that the encoder gives a marshaler of
// its own, as [astMarshalers] describes.
type astNodeType struct {
	// Typ is the type of the node.
	typ reflect.Type
	// Option is the go-yaml option that registers the marshaler.
	option yamlencode.EncodeOption
}

// newASTNodeType creates a new [astNodeType] for T.
func newASTNodeType[T ast.Node]() astNodeType {
	return astNodeType{
		typ: reflect.TypeFor[T](),
		option: yamlencode.CustomMarshaler(func(n T) ([]byte, error) {
			return printedYAML(n)
		}),
	}
}

// astMarshaler returns the function that writes the YAML of a node of type
// t, as the marshaler of [astMarshalers] for t writes it. It reports
// whether [astNodeTypes] names t.
func astMarshaler(t reflect.Type) (func(node ast.Node) ([]byte, error), bool) {
	for _, n := range astNodeTypes {
		if n.typ == t {
			return printedYAML, true
		}
	}

	return nil, false
}

// printedYAML returns the text of node as [printable] returns it, without
// the comments that [uncommented] drops. The text has a line break at its
// end. A block at the end of the text ends with that line break, as
// [blockLines] describes.
//
// For a node that contains itself, printedYAML returns an error that matches
// [yamlencode.ErrSelfReference], because [printable] and the go-yaml printer
// never return for it. For a node with a string that is not UTF-8, it returns
// the error that [notUTF8] returns. The encoder parses the text of the node,
// and every string of that parse is UTF-8. So [utf8Finder] does not find the
// byte in the parsed tree. For a node with a mapping key that holds the blank
// lines of a block, it returns the error that [splitKeyRest] returns.
func printedYAML(node ast.Node) ([]byte, error) {
	if n := astnode.SelfContaining(node); n != nil {
		return nil, fmt.Errorf("%w through a %T", yamlencode.ErrSelfReference, n)
	}

	if b, found := invalidString(node); found {
		return nil, notUTF8(b)
	}

	bare := uncommented(node, false)

	err := splitKeyRest(bare)
	if err != nil {
		return nil, err
	}

	linkHeaders(bare)

	return []byte(printable(bare).String() + "\n"), nil
}

// invalidString returns the first byte that is not UTF-8 in the strings of
// node, and reports whether it found one. It reads the name of each anchor
// and each alias as a string. It does not read comments, because
// [uncommented] drops most of them and the parse of the printed text drops
// the rest. Node must not contain itself.
func invalidString(node ast.Node) (byte, bool) {
	var (
		b     byte
		found bool
	)

	astnode.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}

		if s, ok := n.(*ast.StringNode); ok {
			b, found = invalidUTF8(s.Value)
		}

		return !found
	})

	return b, found
}

// uncommented returns a copy of node that holds only the comments that
// affect the layout of the output. The parse of the printed text drops
// every comment, but it reads the blank lines and the columns next to
// them. The copy holds these comments:
//
//   - The head and foot comments of the entries of a block collection. The
//     parse reads a blank line next to such a comment.
//   - The head comment of each entry of a flow mapping except the first. The
//     printer writes the comment after the "," of the entry before it. It
//     starts the entry on the next line at the column of its key, as in "{a:
//     1, # h\n  b: 2}". With a comment from [WithYAMLComments] above the
//     entry, the output holds the key at the column that the parse reads.
//     Without the comment in the text, that column lies to the right of the
//     entries before it. A block mapping in a flow collection prints as a flow
//     mapping on one line, so it does not keep these comments.
//
// The printer writes some of the other comments where they change what the
// text holds. In a flow collection, it writes the comment of an item before
// the rest of the collection, as in "[a # c, b]". It writes the head
// comment of the first entry of a flow mapping right after the "{", where a
// decode refuses it. When the value of a key is a scalar, an alias, an anchor,
// or a tag, it writes the comment of the key before the ":", as in "a # c: b".
// It does the same for a flow or empty collection on the line of the key. For
// a key with a comment above a block collection, it does not double the quotes
// in a single-quoted key, as in "'it's': # c". There it also leaves out a tag
// or an anchor on the key, so "&x a: # c" prints as "a: # c".
//
// The copy also holds the value of each document below node in place of the
// document, as [documentValue] returns it. The null of an empty document
// under a tag other than "!!str" and "!!binary" becomes an empty node.
//
// A mapping entry without a mapping can be the value of a key, or it can
// stand under a tag or an anchor. The copy holds a mapping in place of such
// an entry, as [entryMapping] returns it.
//
// The copy of an entry with an explicit key is in block style outside a flow
// collection. The printer writes the ":" of an entry in flow style on the
// line of the key, as in "? A: 1". A decode reads that line in a block
// collection as a key that holds the mapping {A: 1}.
//
// The go-yaml parser reads an entry as two entries when its explicit key is a
// block of only blank lines. The copy holds one entry in their place, as
// [joinSplitKeys] returns it.
//
// A program can remove every entry of a block collection. The copy holds a
// flow collection without entries in its place. The printer writes the "[]"
// of an empty block sequence at the first column of the line below its key,
// as in "a:\n[]". A block sequence around the key then removes the "[]",
// and a decode refuses the text elsewhere. The printer writes the flow
// collection on the line of the key, as in "a: []". It does not write any text
// for a block sequence that holds only nil entries. So the copy holds a flow
// sequence without entries in place of that one too.
//
// Flow reports whether node sits in a flow collection. Uncommented does not
// change node.
func uncommented[T ast.Node](node T, flow bool) T {
	if astnode.IsNil(node) {
		return node
	}

	var comment *ast.CommentGroupNode

	if !flow && blockCollection(node) {
		comment = node.GetComment()
	}

	c, ok := recommended(node, comment)
	if !ok {
		return node
	}

	switch n := ast.Node(c).(type) {
	case *ast.DocumentNode:
		n.Body = uncommented(n.Body, flow)
	case *ast.MappingNode:
		entries := joinSplitKeys(n.Values)
		n.Values = uncommentedAll(entries, flow || n.IsFlowStyle)

		if !n.IsFlowStyle && len(n.Values) == 0 {
			// The printer starts a flow collection on the line below its key
			// when the token of the collection has a deeper indent level than
			// the key. The token that this case makes has the indent level 0.
			n.IsFlowStyle = true
			n.Start = token.MappingStart("{", &token.Position{})
		}

		if n.IsFlowStyle {
			for i := 1; i < len(entries); i++ {
				if e := entries[i]; e != nil && e.BaseNode != nil {
					n.Values[i].Comment = e.Comment
				}
			}
		}

	case *ast.MappingValueNode:
		if _, explicit := n.Key.(*ast.MappingKeyNode); explicit && !flow {
			n.IsFlowStyle = false
		}

		flow = flow || n.IsFlowStyle
		n.Key = uncommented(n.Key, flow)
		n.Value = uncommented(entryMapping(documentValue(n.Value)), flow)

		if flow {
			n.FootComment = nil
		}

	case *ast.MappingKeyNode:
		n.Value = uncommented(documentValue(n.Value), flow)
	case *ast.SequenceNode:
		// The printer does not write a head or foot comment of a flow
		// sequence.
		n.Values = uncommentedAll(n.Values, flow || n.IsFlowStyle)
		for i, v := range n.Values {
			n.Values[i] = documentValue(v)
		}

		if !n.IsFlowStyle && !slices.ContainsFunc(n.Values, func(v ast.Node) bool { return v != nil }) {
			// The token that this case makes has the indent level 0, as that
			// of an empty mapping does.
			n.IsFlowStyle = true
			n.Start = token.SequenceStart("[", &token.Position{})
			n.Values = nil
		}

	case *ast.AnchorNode:
		n.Name = uncommented(n.Name, flow)
		n.Value = uncommented(entryMapping(documentValue(n.Value)), flow)

	case *ast.AliasNode:
		// The name of an alias holds the comment after the alias.
		n.Value = uncommented(n.Value, flow)
	case *ast.TagNode:
		n.Value = uncommented(entryMapping(documentValue(n.Value)), flow)

		// The null of an empty document does not have a text. A decode reads
		// "!t null" as the string "null" and refuses "!!map null", but it
		// reads an empty node under either tag as a null.
		if _, text := astnode.WrittenNullValue(n); !text {
			null, ok := unanchor(n.Value).(*ast.NullNode)
			if ok && null.Token != nil && null.Token.Value == "" {
				// The printer indents the first key of a flow mapping by the
				// column of the key, so the node takes the position of the tag.
				pos := token.Position{}
				if n.Start.Position != nil {
					pos = *n.Start.Position
				}

				null.Token = &token.Token{Type: token.ImplicitNullType, Position: &pos}
			}
		}
	}

	return c
}

// uncommentedAll returns a new slice that holds each node of nodes as
// [uncommented] returns it.
func uncommentedAll[T ast.Node](nodes []T, flow bool) []T {
	all := make([]T, len(nodes))
	for i, n := range nodes {
		all[i] = uncommented(n, flow)
	}

	return all
}

// joinSplitKeys returns entries, the entries of a mapping, with each two
// entries that the go-yaml parser read from one entry as that one entry. The
// go-yaml scanner gives two tokens to a literal or folded block of only
// blank lines above a ":", as in "? |\n\n: 1". The first token is the text of
// the block, and the second one is a plain string of the blank lines. So the
// parser reads an entry that has the block as its key and an empty value. It
// reads a second entry that has the plain string as its key and the value of
// the source.
//
// The joined entry has the key of the first entry and the value of the
// second one. JoinSplitKeys joins the entries only when the value of the
// first one is empty, as the parser left it. A program can change that value
// or remove the first entry. JoinSplitKeys then keeps the second entry, and
// [splitKeyRest] finds it. JoinSplitKeys does not change entries or its
// nodes.
func joinSplitKeys(entries []*ast.MappingValueNode) []*ast.MappingValueNode {
	joined, copied := entries, false

	for _, rest := range entries {
		if !splitRest(rest) {
			continue
		}

		i := slices.IndexFunc(joined, func(mv *ast.MappingValueNode) bool {
			return emptyBlockEntry(mv, rest.Key.GetToken())
		})
		if i < 0 {
			continue
		}

		if !copied {
			joined, copied = slices.Clone(entries), true
		}

		entry := *joined[i]
		entry.Start = rest.Start
		entry.Value = rest.Value
		entry.FootComment = rest.FootComment

		joined[i] = &entry
		joined = slices.DeleteFunc(joined, func(mv *ast.MappingValueNode) bool { return mv == rest })
	}

	return joined
}

// emptyBlockEntry reports whether mv has an empty value and an explicit key
// that is a literal or folded block with next right after its text token.
// Tags and anchors can stand on the block.
func emptyBlockEntry(mv *ast.MappingValueNode, next *token.Token) bool {
	if mv == nil {
		return false
	}

	key, ok := mv.Key.(*ast.MappingKeyNode)
	if !ok {
		return false
	}

	lit, ok := propsValue(key.Value).(*ast.LiteralNode)
	if !ok || lit.Value.GetToken().Next != next {
		return false
	}

	null, ok := mv.Value.(*ast.NullNode)

	return ok && null.Token.Type == token.ImplicitNullType
}

// splitRest reports whether the key of mv is a plain string of the blank
// lines of a block, as [joinSplitKeys] describes. In a source, a plain string
// cannot hold only blank lines. Each token of the parser links to the token
// before it, and a token that a program built for its own string does not.
// SplitRest reports false for a key that a program gave another value.
func splitRest(mv *ast.MappingValueNode) bool {
	if mv == nil {
		return false
	}

	key, ok := mv.Key.(*ast.StringNode)
	if !ok {
		return false
	}

	tk := key.Token

	return tk.Type == token.StringType && tk.Prev != nil && key.Value == tk.Value &&
		tk.Value != "" && strings.Trim(tk.Value, " \n") == ""
}

// splitKeyRest returns an error that matches [ErrEncode] when node holds an
// entry that [splitRest] reports, and nil otherwise. Node is a copy that
// holds the entries that [joinSplitKeys] joined. The source does not hold the
// key of an entry that remains. A program can leave such an entry when it
// changes or removes the entry of the block. The parser leaves one for an
// empty key below a block that is a value, as in "a: |\n\n: 1".
func splitKeyRest(node ast.Node) error {
	var err error

	astnode.Inspect(node, func(n ast.Node) bool {
		mv, ok := n.(*ast.MappingValueNode)
		if ok && err == nil && splitRest(mv) {
			err = fmt.Errorf("%w: mapping key %q holds the blank lines of a block scalar above it",
				ErrEncode, mv.Key.GetToken().Value)
		}

		return err == nil
	})

	return err
}

// documentValue returns the value of node when node is a document, and node
// otherwise. A program can put a document in a collection, under a tag or
// an anchor, or after a "?". The go-yaml printer writes the "---" and "..."
// markers of a document on lines of their own, and those places cannot hold
// such lines. The value is the body of the document, or a null for a document
// that is empty or holds only comments. The token of that null does not have a
// text. So [astnode.WrittenNullValue] reads it under a "!!str" or "!!binary"
// tag as the empty string, as a decode reads an empty node there. Under every
// other tag, [uncommented] makes it an empty node.
func documentValue(node ast.Node) ast.Node {
	for {
		doc, ok := node.(*ast.DocumentNode)
		if !ok || doc == nil {
			return node
		}

		if _, comments := doc.Body.(*ast.CommentGroupNode); comments || astnode.IsNil(doc.Body) {
			return ast.Null(&token.Token{Type: token.NullType, Position: &token.Position{}})
		}

		node = doc.Body
	}
}

// entryMapping returns a mapping that holds only node when node is a mapping
// entry, and node otherwise. The mapping has the style of the entry. A
// program can put an entry without a mapping under a tag or an anchor. The
// go-yaml printer writes such an entry on the line of the tag or the anchor,
// as in "&x b: 1". A decode reads the tag or the anchor there as that of the
// key b. The printer writes a block mapping on the line below, as in
// "&x\nb: 1".
//
// A program can also give a key an entry without a mapping as its value. The
// printer writes an entry in flow style there without braces on the line
// below the key, as in "a:\nb: 1". A decode reads the entry there as a
// sibling of the key a. The printer writes a flow mapping with its braces,
// as in "a: {b: 1}".
func entryMapping(node ast.Node) ast.Node {
	mv, ok := node.(*ast.MappingValueNode)
	if !ok {
		return node
	}

	pos := *mv.Key.GetToken().Position

	return ast.Mapping(token.MappingStart("{", &pos), mv.IsFlowStyle, mv)
}

// blockLines is a literal or folded block that prints as a literal block
// that reads back as the value of the block, as [blockValue] returns it. It
// keeps the token and the value of the block. The header line holds one
// comment. So a blockLines writes only the first comment of the comment group
// of the block after the header.
//
// The go-yaml printer writes the lines of the token origin of a block. A
// program can change the value of the block, and the origin then holds the
// old text. So a blockLines prints the lines of the value. It takes only
// the indentation of the lines from the origin.
//
// The go-yaml printer trims every space and line break from the end of the
// text of a block. It keeps the chomping indicator of the header. So the
// block "|\n  x\n" at the end of a text prints as "|\n  x", which reads
// back as "x". The printer writes a line break after a block, before the
// next line. [printedYAML] and [render] end their text with one. So a
// blockLines prints the lines of the block up to its last line with
// content, and that line break ends the last line. The header takes the
// chomping indicator that fits the line breaks at the end of the value.
// Empty lines after the text write each line break past the first.
//
// The empty lines at the end read back as part of the text only when the
// printer does not add a blank line to them. [printable] removes the blank
// line that the printer writes after a block with the "+" indicator.
//
// The header does not hold the indentation indicator of the source, such as
// the digit of "|2". The digit counts from the indentation of the parent of
// the block. The printed text does not hold that parent when the block is the
// whole text. The printer can also move the lines of a block without a change
// of the digit. Without a digit, a parser takes the indentation from the first
// line with content, so the value reads back at any column.
//
// A value that [blockSafe] refuses prints in double quotes.
type blockLines struct {
	*ast.LiteralNode

	// Holds the value that [blockValue] returns for the block.
	value string
}

// String implements [ast.Node].
func (n blockLines) String() string {
	if !blockSafe(n.value) {
		return strconv.Quote(n.value)
	}

	text := strings.TrimRight(n.value, "\n")
	breaks := len(n.value) - len(text)

	chomp := ""

	switch {
	case breaks == 0:
		chomp = "-"
	case breaks > 1:
		chomp = "+"
	}

	header := "|" + chomp
	if n.Comment != nil && len(n.Comment.Comments) > 0 {
		header += " " + n.Comment.Comments[0].String()
	}

	indent, _ := blockIndent(n.Value.GetToken().Origin, n.value)
	if indent == 0 {
		// A program can build an origin without indentation, and the origin
		// of an empty block does not have a line with content.
		indent = 2
	}

	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = strings.Repeat(" ", indent) + line
		}
	}

	return header + "\n" + strings.Join(lines, "\n") + strings.Repeat("\n", max(breaks-1, 0))
}

// keeps reports whether n prints as a block with the "+" indicator.
func (n blockLines) keeps() bool {
	return strings.HasSuffix(n.value, "\n\n") && blockSafe(n.value)
}

// blockSafe reports whether a [blockLines] of value reads back as value. It
// reports false for a value that starts with a space after its leading line
// breaks. A block of such a value needs an indentation indicator. It also
// reports false for a value that holds only line breaks, because a block of it
// does not show its indentation. A block reads every line break back as "\n",
// so blockSafe reports false for a value that holds "\r" too.
func blockSafe(value string) bool {
	body := strings.TrimLeft(value, "\n")

	return body != "" && body[0] != ' ' && !strings.ContainsRune(value, '\r')
}

// blockIndent returns the number of spaces that indent the lines of origin,
// the text of a literal or folded block with the given value. The lines of
// value do not have the indentation. So blockIndent compares the first line
// of origin that holds a character other than a space with that of value.
// The indentation is the difference between the spaces that they start
// with. BlockIndent reports false when origin does not have such a line.
func blockIndent(origin, value string) (int, bool) {
	spaces := func(text string) (int, bool) {
		for l := range strings.SplitSeq(text, "\n") {
			if strings.Trim(l, " \r") != "" {
				return len(l) - len(strings.TrimLeft(l, " ")), true
			}
		}

		return 0, false
	}

	indent, ok := spaces(origin)
	own, _ := spaces(value)

	// A program can give the block another value, whose first line can
	// start with more spaces than that of origin.
	return max(indent-own, 0), ok
}

// blockValue returns the text that lit holds. The go-yaml parser misreads
// some blocks:
//
//   - It drops the spaces at the end of a block with the "-" indicator, such
//     as "|-\n  x ".
//   - It keeps the line break of a folded block before a last line without a
//     line break, as in ">-\n  x\n  y".
//   - It drops a space from the lines below a first line that starts with a
//     tab.
//   - It reads one space of the indentation as text in a root block whose
//     header holds a digit and does not start its line. An example is
//     "|2-\n  x" on the line of a document marker.
//   - It counts the digit from the wrong column for some parents, as
//     [miscounts] describes. So it reads "|1\n     x\n" below "&x a:" as
//     " x\n" and not as "    x\n".
//   - It reads one space of the indentation as text below an empty key with a
//     tag at the start of the line, as in "!!str : |2\n  x".
//
// The origin of the token still holds the source of such a block. When the
// value of lit is the one that go-yaml reads from the origin, blockValue
// returns the text that niceyaml reads from the origin. When go-yaml can
// miscount a digit below a parent, blockValue counts it from [parentIndent].
//
// The origin of a block without a line, or of one that holds only spaces
// and line breaks, does not show its indentation. So blockValue takes the
// value of such a block from [blankBlockValue].
//
// In a root block whose header does not start its line, the go-yaml parser
// also reads a line as text when it has one space less than the digit. An
// example is "|2\n  x\n y" on the line of a document marker. The line " y"
// ends the block for niceyaml, which refuses the document. So blockValue
// returns the value as it is, with its extra space, when niceyaml ends the
// block before the end of the origin. A comment at the end of the origin,
// as in "|2\n  x\n # c", is not text for niceyaml, and blockValue drops it.
//
// BlockValue returns every other value of lit unchanged, such as one that a
// program gave the block. A program that sets the Value of the string node
// does not change the token of the node. So blockValue also returns each value
// that differs from the value of the token. When go-yaml can miscount the
// digit below a parent, blockValue cannot tell a value that the parser read
// from one that a program wrote to the token. It then corrects both.
//
// A token that does not link to the token before it is not from the parser. So
// blockValue does not correct a miscounted digit for it. At the root of a
// document, the origin shows the one space that go-yaml misreads, so
// blockValue does not need parentIndent there.
//
// Only niceyaml reads a block after a key that is a flow collection, as
// [belowFlowKey] describes. So blockValue returns the value of that block as
// it is.
func blockValue(lit *ast.LiteralNode) string {
	value := lit.Value.Value

	tk := lit.Value.GetToken()
	if value != tk.Value || belowFlowKey(lit.Start) {
		return value
	}

	// The digit of an indentation indicator counts from the column of the
	// parent of the block, so the block needs a key at that column.
	digit, header := 1, lit.Start.Value

	digitAt := strings.IndexAny(header, "123456789")
	if digitAt >= 0 {
		digit = int(header[digitAt] - '0')
	}

	origin := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(tk.Origin)

	indent, ok := blockIndent(origin, value)
	if !ok {
		return blankBlockValue(lit)
	}

	// The parser can count the digit from the wrong column below a parent.
	miscounted := digitAt >= 0 && tk.Prev != nil && !atRoot(blockHolder(lit.Start)) && miscounts(lit.Start)

	misreadKey := strings.Repeat(" ", max(indent-digit, 0)) + "k: "
	if indent == 0 || indent < digit && (miscounted || readsIndentation(lit.Start)) {
		// Only a block at the root of a document can have lines without
		// indentation, and a key cannot hold such a block. When go-yaml
		// reads a space of the indentation as text, the indent is one less
		// than the digit. It reads that space below a key only when it
		// miscounts the digit. An example is an empty key with a tag at the
		// start of the line, as in "!!str : |2".
		misreadKey = "--- "
	}

	// The go-yaml parser reads the value from the origin below misreadKey.
	// When it can miscount the digit, the parent can have another column.
	key := misreadKey
	if miscounted {
		if spaces, ok := parentIndent(lit.Start); ok {
			key = strings.Repeat(" ", spaces) + "k: "
		}

		// The origin can end with the spaces before a comment below the
		// block, which are not a line of the block.
		last := strings.LastIndexByte(origin, '\n') + 1
		if tk.Next != nil && strings.Trim(origin[last:], " ") == "" {
			origin = origin[:last]
		}
	}

	block := header + "\n" + origin

	// The text that niceyaml reads up to the end of the block lacks the
	// lines below it.
	if endsEarly(yamlscan.Tokenize(key + block)) {
		return value
	}

	lineBreak := "\n"
	if strings.HasSuffix(block, "\n") {
		lineBreak = ""
	}

	// The parsers read some blocks at the end of a text differently from
	// the same blocks above another node. The origin of a block above
	// another node can lack the last line break.
	for _, above := range []bool{false, true} {
		src, misreadSrc := key+block, misreadKey+block
		if above {
			src += lineBreak + key
			misreadSrc += lineBreak + misreadKey
		}

		read, ok := blockContent(yamlscan.Tokenize(src))
		if !ok {
			continue
		}

		if read == value {
			return value
		}

		if misread, ok := blockContent(lexer.Tokenize(misreadSrc)); ok && misread == value {
			return read
		}
	}

	return value
}

// blankBlockValue returns the text of lit, a block whose origin is empty or
// holds only spaces and line breaks.
//
// The go-yaml parser reads a block with the "+" indicator that does not
// hold a line as "\n" and not as "". An example is "|+\n" at the end of a
// text. The origin of that block is empty, but the origin of "|+\n\n" holds
// its empty line. So blankBlockValue returns "" for the value "\n" with an
// empty origin. The token of that value must link to the token before it, as
// each token from the parser does. A token that a program built for its own
// "\n" does not have that link, so blankBlockValue returns "\n" for it. When
// a program writes "\n" to the node of a block that the parser misread,
// blankBlockValue cannot distinguish the two values and returns "".
//
// The go-yaml parser also misreads some blocks whose header holds a digit.
// It drops the spaces at the end of the last line of a block with the "-"
// indicator, so it reads "|2-\n    " as "" and not as "  ". It counts the
// digit from the wrong column for some parents, as [miscounts] describes. So
// it reads "|1\n     \n" below "&x a:" as " \n" and not as "    \n".
// BlankBlockValue returns the text that such a block has when the digit
// counts from [parentIndent]. Without a digit, every space of the block is
// indentation, so blankBlockValue returns the value as it is.
//
// The origin of a block that the parser reads as "" is empty when another
// token follows the block on a line below. The origin of that token then
// starts with the lines of the block.
//
// The value of lit must be the value of its token, as [blockValue] checks. A
// program can replace the token. When [readsBlank] reports that the go-yaml
// parser does not read the value from those lines, blankBlockValue returns
// the value as it is. Without the "-" indicator, it also does so for a token
// that does not link to the token before it. When the parser read "" from a
// block with the "-" indicator, blankBlockValue cannot tell that value from a
// "" that a program wrote to the node. It then adds the spaces to both. When
// the parser miscounts the digit, blankBlockValue also cannot tell a value
// that the parser read from one that a program wrote to the linked token.
func blankBlockValue(lit *ast.LiteralNode) string {
	value, header := lit.Value.Value, lit.Start.Value
	tk := lit.Value.GetToken()

	if value == "\n" && tk.Origin == "" && tk.Prev != nil && strings.Contains(header, "+") {
		return ""
	}

	// The parsers read the "-1" of a header such as "|+-1" as a negative
	// number, and they then ignore it.
	digit := strings.IndexAny(header, "123456789")
	if digit < 0 || strings.HasPrefix(header[1:], "+-") {
		return value
	}

	breaks := strings.NewReplacer("\r\n", "\n", "\r", "\n")

	origin := breaks.Replace(tk.Origin)
	if origin == "" && tk.Next != nil {
		next := breaks.Replace(tk.Next.Origin)
		blank := next[:len(next)-len(strings.TrimLeft(next, " \n"))]
		origin = blank[:strings.LastIndexByte(blank, '\n')+1]
	}

	if !readsBlank(origin, header, value) {
		return value
	}

	// The parser reads a block without the "-" indicator wrong only when it
	// miscounts the digit.
	if !strings.Contains(header, "-") && (tk.Prev == nil || !miscounts(lit.Start)) {
		return value
	}

	indent, ok := parentIndent(lit.Start)
	if !ok {
		return value
	}

	return blankText(origin, header, indent+int(header[digit]-'0'))
}

// blankText returns the text of a block with the given header whose lines
// hold only spaces, of which the first indent spaces are indentation. A
// block with the "+" indicator whose one line does not end in a line break,
// as in "|2+\n  " at the end of a source, reads as "\n".
func blankText(lines, header string, indent int) string {
	text := strings.Split(lines, "\n")
	for i, l := range text {
		text[i] = l[min(indent, len(l)):]
	}

	joined := strings.Join(text, "\n")
	if strings.Contains(header, "+") && !strings.Contains(header, "-") {
		return cmp.Or(joined, "\n")
	}

	stripped := strings.TrimRight(joined, "\n")
	if stripped == "" || stripped == joined || strings.Contains(header, "-") {
		return stripped
	}

	return stripped + "\n"
}

// readsBlank reports whether the go-yaml parser can read value from lines,
// the lines of a block with the given header that hold only spaces. The
// parser can count the indentation from the wrong column. So readsBlank
// takes the indentation from the spaces that each line has in lines but not
// in value.
func readsBlank(lines, header, value string) bool {
	read := strings.Split(value, "\n")
	indent := 0

	for i, l := range strings.Split(lines, "\n") {
		switch {
		case i >= len(read):
			indent = max(indent, len(l))
		case i < len(read)-1 || !strings.Contains(header, "-"):
			// The parser drops the spaces of the last line of a text with the
			// "-" indicator, so that line does not show the indentation.
			indent = max(indent, len(l)-len(read[i]))
		}
	}

	return value == misreadBlank(lines, header, indent)
}

// misreadBlank returns the value that the go-yaml parser reads from a block
// as [blankText] takes it. The parser drops the spaces at the end of a block
// with the "-" indicator, and it then reads a text of one line break as "".
// When the header also starts or ends its indicators with "+", as in "|+1-",
// the parser reads an empty text as "\n".
func misreadBlank(lines, header string, indent int) string {
	text := blankText(lines, header, indent)
	if !strings.Contains(header, "-") {
		return text
	}

	text = strings.TrimRight(text, " ")
	if text == "\n" {
		text = ""
	}

	if strings.HasPrefix(header[1:], "+") || strings.HasSuffix(header, "+") {
		return cmp.Or(text, "\n")
	}

	return text
}

// miscounts reports whether the go-yaml parser can count the indentation
// indicator of the given header from another column than that of the parent
// of the block, as [parentIndent] describes it. The parser counts from the
// last "-", "?", or scalar key before the header. A tag or an anchor before
// such a key is the parent, but the parser counts from the key. An alias and
// a flow collection are not scalar keys, and neither is the ":" of an
// explicit key. For a block at the root of a document, the parser can count
// from one column left of the line. It also counts from the wrong column
// below a tag on an empty key. Below an empty block and a blank line, as in
// "c:\n- |\n\n- a: |1", it counts from the "-" or the "?" before the key. The
// go-yaml scanner reads that indicator into the key there, as
// [heldIndicators] describes.
//
// Miscounts reports false when [hidesLine] reports that an empty node hides
// the start of the line, because only the niceyaml parser hides it. It also
// reports false below an empty key whose token hides the tag of the key, as
// [linkHeaders] describes.
func miscounts(header *token.Token) bool {
	holder := blockHolder(header)
	if atRoot(holder) {
		return true
	}

	parent, first := blockParent(holder)

	switch {
	case parent == nil || hidesLine(first):
		return false
	case parent == holder:
		return holder.Type == token.MappingValueType
	default:
		return parent != holder.Prev || parent.Type == token.TagType || heldIndicators(parent) > 0
	}
}

// heldIndicators returns the width of the "?" and "-" indicators, with the
// spaces after them, at the start of the text of key. It returns 0 for a key
// that is not a plain scalar.
//
// Only a fault of the go-yaml scanner puts an indicator there. After a block
// without text and a blank line, the scanner reads the start of the next line
// as the text of a plain scalar. So it makes the one token "- a" for the key
// in "c:\n- |\n\n- a: |1", and the offset of the token is that of the "-".
// Without the blank line, the "-" has a token of its own. After go-yaml
// corrects its scanner, you can remove heldIndicators.
func heldIndicators(key *token.Token) int {
	if key.Type != token.StringType {
		return 0
	}

	text := key.Value
	for strings.HasPrefix(text, "? ") || strings.HasPrefix(text, "- ") {
		text = strings.TrimLeft(text[1:], " ")
	}

	return len(key.Value) - len(text)
}

// belowFlowKey reports whether the block with the given header stands after a
// key that is a flow collection. The ":" of that key is on the line of the
// "-", the "?", or the ":" that holds the block, as in "[a]: |1",
// "[a]: !!map b: |1", and "? [a]\n: - |1". The go-yaml parser refuses the ":"
// after the "]" or the "}" of such a key. So niceyaml read the block, and its
// value is right.
func belowFlowKey(header *token.Token) bool {
	holder := blockHolder(header)
	if holder == nil || holder.Position == nil {
		return false
	}

	line := holder.Position.Line
	for tk := holder; tk.Prev != nil && tk.Position != nil && tk.Position.Line == line; tk = tk.Prev {
		if tk.Type == token.MappingValueType &&
			(tk.Prev.Type == token.MappingEndType || tk.Prev.Type == token.SequenceEndType) {
			return true
		}
	}

	return false
}

// atRoot reports whether a block is at the root of a document. Holder is the
// token that [blockHolder] returns for the block.
func atRoot(holder *token.Token) bool {
	return holder == nil || holder.Type == token.DocumentHeaderType || holder.Type == token.DocumentEndType
}

// parentIndent returns the number of spaces before the parent of the block
// with the given header. The indentation indicator of the header counts
// from there. The parent is the token that [blockParent] returns. The indent
// of a block at the root of a document is 0.
//
// ParentIndent counts by the offsets of the tokens, because a program can
// change their columns. It reports false when the token of an empty node
// hides the parent, or when it hides the start of the line of the parent, as
// [hidesLine] describes. Only the niceyaml parser hides them, and it reads
// every block with the right indentation.
//
// Below an empty block and a blank line, as in "c:\n- |\n\n- a: |1", the
// token of the key starts at a "-" or a "?" before the key. ParentIndent then
// counts the indicators that [heldIndicators] finds as indentation.
func parentIndent(header *token.Token) (int, bool) {
	holder := blockHolder(header)
	if holder == nil {
		return 0, true
	}

	if holder.Position == nil || holder.Type == token.ImplicitNullType {
		return 0, false
	}

	parent, first := blockParent(holder)
	if parent == nil {
		return 0, true
	}

	if hidesLine(first) {
		return 0, false
	}

	// The go-yaml scanner counts tabs of a plain key in the offset of the key.
	// It also counts them in the indentation number of the key, but not in
	// that of a token before the key.
	spaces := first.Position.IndentNum + parent.Position.Offset - first.Position.Offset
	if parent == holder.Prev {
		spaces += heldIndicators(parent) - keyTabs(parent, holder)
	}

	return max(spaces, 0), true
}

// keyTabs returns the number of tabs that the go-yaml scanner adds to the
// offset of key, the token before the ":" that is delim. The scanner makes
// the token of a plain key when it reads the ":". The offset of the key is
// then the offset of the ":" less the length of the text of the key. That
// text lacks most tabs in the key and before the ":". So the offset of "a" in
// "a\t: 1" is one too high. The text holds a tab only when the tab sits at or
// left of the column of the last "-", "?", or scalar key before this key.
// Such a tab does not change the offset of the key.
//
// The origin of the key holds every tab. So keyTabs returns the difference
// between the length of the origin and the distance of the two offsets. A
// negative difference, or one larger than the number of tabs in the origin,
// shows that a program replaced the origin. KeyTabs then returns 0. It also
// returns 0 for a key that is not a plain scalar.
func keyTabs(key, delim *token.Token) int {
	if key.Indicator != token.NotIndicator {
		return 0
	}

	text := strings.TrimLeft(key.Origin, " \t\r\n")
	tabs := utf8.RuneCountInString(text) - (delim.Position.Offset - key.Position.Offset)

	if tabs > strings.Count(text, "\t") {
		return 0
	}

	return max(tabs, 0)
}

// hidesLine reports whether the token of an empty node hides the start of
// the line of first, the first token that [blockParent] finds on the line. A
// parser can put such a token between two tokens of the source. The second
// token then does not link to the first one. The null token of an entry on a
// line above, such as "x:" above "b: |2-", does not hide that start.
//
// HidesLine reports true only for a tree of the niceyaml parser, such as
// that of "? A: |2-", an explicit key without a value. The go-yaml parser
// gives a null token the position of the "-" or the ":" before it. So its
// token either stands on a line above, or blockParent finds it on the line.
func hidesLine(first *token.Token) bool {
	prev := first.Prev

	return prev != nil && prev.Type == token.ImplicitNullType &&
		(prev.Position == nil || prev.Position.Line >= first.Position.Line)
}

// blockParent returns the parent of a block and the first token on the line
// of the parent. Holder is the token that [blockHolder] returns for the
// block. The parent is the "-" or the "?" that holds the block, or the first
// token of the key that holds it. A tag or an anchor can be that first
// token. For a block after the ":" of an explicit key, the parent is that
// ":". BlockParent returns nil for both tokens when holder is not a "-", a
// "?", or a ":", or does not have a position.
//
// The null token of an empty value can stand in for the first token on the
// line. The go-yaml parser puts such a null after the ":" at the start of the
// last line in "? A:\n  B:\n  ? C\n  : 1\n: D: |2-". The null has the offset
// and the indentation number of that ":", so blockParent returns the null as
// the first token. A null right before a ":" is an empty key instead, as in
// "!!int : |2".
//
// BlockParent follows the links between the tokens, because a program can
// put the block below another parent. It does not track flow collections. A
// block on the line of a key that is a flow collection does not need its
// parent, as [belowFlowKey] describes.
func blockParent(holder *token.Token) (*token.Token, *token.Token) {
	inKey := holder.Type == token.MappingValueType
	if holder.Position == nil ||
		!inKey && holder.Type != token.SequenceEntryType && holder.Type != token.MappingKeyType {
		return nil, nil
	}

	onLine := func(tk *token.Token) bool {
		return tk != nil && tk.Position != nil && tk.Position.Line == holder.Position.Line &&
			tk.Type != token.ImplicitNullType && !blankBlockText(tk)
	}

	// An indicator before the key on its line, such as the "-" of "- a:",
	// does not belong to the key.
	parent, first := holder, holder

	for tk := holder.Prev; onLine(tk); tk = tk.Prev {
		first = tk
		inKey = inKey && tk.Type != token.SequenceEntryType && tk.Type != token.MappingKeyType &&
			tk.Type != token.MappingValueType

		if inKey {
			parent = tk
		}
	}

	null := first.Prev
	if null != nil && null.Type == token.ImplicitNullType && null.Position != nil &&
		first.Type != token.MappingValueType &&
		null.Position.Line == first.Position.Line && null.Position.Offset < first.Position.Offset {
		first = null
	}

	return parent, first
}

// linkHeaders gives each block in node below an empty key a header that
// links to the tokens before the ":" of the key, when a parser cut that link.
// Node must be a copy that [uncommented] returns, because linkHeaders changes
// its blocks.
//
// The parsers put a token of their own between the tag and the ":" of an
// empty key, as in "- !!str : |2". That token does not link to the tag. So
// [blockParent] does not find the tag or the "-" from the header. The null
// token that niceyaml makes for an empty key or for an explicit key without a
// value can also hide a "?", a "-", or a ":" before it, as in "? : |2" and
// "? !!str : |2". The tag, the "?", the "-", and the ":" still link forward
// to the token after them, and so does the name of an anchor on the key. The
// nodes of the tree hold these tokens.
func linkHeaders(node ast.Node) {
	var blocks []*ast.LiteralNode

	before := map[*token.Token]*token.Token{}
	add := func(tk *token.Token) {
		if tk != nil && tk.Next != nil && tk.Next.Prev != tk {
			before[tk.Next] = tk
		}
	}

	astnode.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.LiteralNode:
			blocks = append(blocks, n)
		case *ast.TagNode:
			add(n.Start)
		case *ast.AnchorNode:
			if !astnode.IsNil(n.Name) {
				add(n.Name.GetToken())
			}

		case *ast.MappingKeyNode:
			add(n.Start)
		case *ast.MappingValueNode:
			add(n.Start)
		case *ast.SequenceNode:
			for _, e := range n.Entries {
				if e != nil {
					add(e.Start)
				}
			}
		}

		return true
	})

	if len(before) == 0 {
		return
	}

	for _, lit := range blocks {
		if lit.Start != nil {
			lit.Start = linkedHeader(lit.Start, before)
		}
	}
}

// linkedHeader returns a copy of header, the header of a block, that links to
// copies of the tokens before it on the line of its key. Before maps a token
// to the token before it in the source when the two do not link, as
// [linkHeaders] describes. LinkedHeader returns header when the token before
// the ":" of the block links to the ":". An empty node can still hide the
// start of the line from the copies, as [hidesLine] describes. It does so
// after a program takes the mapping of the key out of an explicit key without
// a value.
func linkedHeader(header *token.Token, before map[*token.Token]*token.Token) *token.Token {
	holder := blockHolder(header)
	if holder == nil || holder.Type != token.MappingValueType || holder.Position == nil {
		return header
	}

	prev, ok := before[holder]
	if !ok {
		return header
	}

	colon := *holder
	first := &colon

	for prev != nil && prev.Position != nil && prev.Position.Line == holder.Position.Line {
		// The null token of an explicit key without a value on a line above
		// has the position of the token after it. So it does not hide the
		// start of the line.
		if prev.Type == token.ImplicitNullType && first.Position != nil &&
			prev.Position.Offset == first.Position.Offset {
			prev = nil

			break
		}

		tk := *prev
		first.Prev = &tk
		first = &tk

		if prev, ok = before[prev]; !ok {
			prev = tk.Prev
		}
	}

	first.Prev = prev

	linked := *header
	linked.Prev = &colon

	return &linked
}

// blankBlockText reports whether tk is the text of a literal or folded block
// that is empty or holds only spaces, tabs, and line breaks. The parsers can
// give such a token the position of the next token, as in "? |-\n: a: |1",
// where it has the position of the first ":". The token that go-yaml makes
// for an empty node under a tag does not link to the token before it.
func blankBlockText(tk *token.Token) bool {
	return tk.Prev != nil && tk.Type == token.StringType && strings.Trim(tk.Value, " \t\n") == ""
}

// blockHolder returns the last token before the block with the given
// header that is not a tag, an anchor, or a comment. It returns nil when no
// such token stands before the block.
func blockHolder(header *token.Token) *token.Token {
	holder := header.Prev
	for holder != nil && (holder.Type == token.TagType || holder.Type == token.AnchorType ||
		holder.Type == token.CommentType || holder.Prev != nil && holder.Prev.Type == token.AnchorType) {
		holder = holder.Prev
	}

	return holder
}

// readsIndentation reports whether the go-yaml parser reads one space of the
// indentation as text in the block with the given header, when the header
// holds a digit. The parser does so for a block at the root of a document
// whose header does not start its line.
func readsIndentation(header *token.Token) bool {
	if header.Position == nil || header.Position.Column == 1 {
		return false
	}

	holder := blockHolder(header)
	if holder == nil {
		return true
	}

	switch holder.Type {
	case token.MappingValueType, token.SequenceEntryType, token.MappingKeyType, token.ImplicitNullType:
		return false
	default:
		return true
	}
}

// blockContent returns the text of the first literal or folded block in
// tks, and reports whether tks holds one with a text.
func blockContent(tks token.Tokens) (string, bool) {
	header := slices.IndexFunc(tks, func(tk *token.Token) bool {
		return tk.Type == token.LiteralType || tk.Type == token.FoldedType
	})
	if header < 0 || header+1 >= len(tks) || tks[header+1].Type != token.StringType {
		return "", false
	}

	return tks[header+1].Value, true
}

// endsEarly reports whether tks holds a token other than a comment below its
// first literal or folded block.
func endsEarly(tks token.Tokens) bool {
	header := slices.IndexFunc(tks, func(tk *token.Token) bool {
		return tk.Type == token.LiteralType || tk.Type == token.FoldedType
	})
	if header < 0 || header+2 >= len(tks) {
		return false
	}

	return slices.ContainsFunc(tks[header+2:], func(tk *token.Token) bool {
		return tk.Type != token.CommentType
	})
}

// flowBelowProperties sets flow style on node, the node of an explicit key
// of a block mapping, when tags or anchors stand on it. It does so only
// when the mapping under them has an entry with an explicit key or a
// collection key, as in "? !t\n  [a]: b\n: c". In block style, the printer
// writes the tag or the anchor on the line of the "?" and the entries on
// the lines below it, as in "? !t\n  ? [a]\n  : b\n: c". A decode reads
// the "?" of the first entry there as the start of the node of the outer
// key and refuses the text, or it does not find the anchor. The flow
// mapping reads back, as in "? !t {? [a]: b}\n: c". A node without tags or
// anchors keeps its block style, as [keyLine] prints it.
func flowBelowProperties(node ast.Node) {
	inner := unanchor(node)
	props := inner != node

	for tag, ok := inner.(*ast.TagNode); ok; tag, ok = inner.(*ast.TagNode) {
		inner = unanchor(tag.Value)
		props = true
	}

	if !props {
		return
	}

	switch n := inner.(type) {
	case *ast.MappingNode:
		if slices.ContainsFunc(n.Values, explicitEntry) {
			n.IsFlowStyle = true
		}

	case *ast.MappingValueNode:
		if explicitEntry(n) {
			n.IsFlowStyle = true
		}
	}
}

// explicitEntry reports whether the key of mv is an explicit key or a
// collection under the tags and anchors on it. The printer writes such a key
// after a "?".
func explicitEntry(mv *ast.MappingValueNode) bool {
	if _, ok := mv.Key.(*ast.MappingKeyNode); ok {
		return true
	}

	return collection(mv.Key)
}

// keyLine is the node of an explicit key of a block mapping, which prints
// with a line break after it, as [printable] describes. The line after the
// break starts with the spaces of indent. So the go-yaml printer writes the
// ":" of the key at the column of its "?". A block sequence or a block mapping
// also prints with a line break before it, because its text starts with the
// spaces of its column. Each entry then keeps its column on a line of its own.
// A keyLine keeps the token, the value, and the comment of the node.
type keyLine struct {
	ast.Node

	// Holds the number of spaces before the ":" of the key.
	indent int
	// Reports whether the node prints on the line below the "?".
	below bool
}

// String implements [ast.Node].
func (n keyLine) String() string {
	s := n.Node.String() + "\n" + strings.Repeat(" ", n.indent)
	if n.below {
		return "\n" + s
	}

	return s
}

// indentedEntry is an entry of a block sequence that holds a block scalar,
// a tag, or an anchor. When the entry has more than one line, it prints
// with spaces before its first line, as many as before the leftmost line
// with content below the first. It keeps the token, the value, and the
// comment of the entry.
//
// The go-yaml printer counts the spaces at the start of an entry and
// removes that many characters from each later line of the entry. It then
// indents the later lines to two columns right of the "-". A block scalar,
// a tag, or an anchor prints without spaces before it, but the lines below
// it start with the spaces of their columns. Without the spaces of an
// indentedEntry, the printer adds its indentation to those columns, so the
// lines move right.
//
// The printer removes the characters without a check of what they hold. A
// later line can sit left of an earlier one, as in a flow mapping with
// comments. So an indentedEntry measures every line, and the printer
// removes only spaces. A line that holds only spaces does not count,
// because the printer empties a line that is not longer than the spaces
// that it removes.
type indentedEntry struct {
	ast.Node
}

// String implements [ast.Node].
func (n indentedEntry) String() string {
	text := n.Node.String()
	_, lines, _ := strings.Cut(text, "\n")

	return strings.Repeat(" ", leftmost(text, len(lines))) + text
}

// Type implements [ast.Node]. For an entry of type [ast.LiteralType], the
// printer first removes the column of the "-" plus one spaces from each
// later line that starts with that many. The lines then lose their distance to
// each other. So Type returns [ast.TagType] for every entry.
func (indentedEntry) Type() ast.NodeType {
	return ast.TagType
}

// indentEntry returns value, an entry of a block sequence, in an
// [indentedEntry] and true. It returns value and false when value does not
// hold a [blockLines], a tag, or an anchor.
func indentEntry(value ast.Node) (ast.Node, bool) {
	inner := propsValue(value)
	if _, block := inner.(blockLines); !block && inner == value {
		return value, false
	}

	return indentedEntry{Node: value}, true
}

// movedValue is a value that prints with spaces added before each line
// below the first. It is the value of a block mapping entry, or the block
// scalar, the block collection, or the flow collection after the "?" of an
// explicit key. A negative number of spaces removes them, as [shiftLines]
// describes. A block collection prints with a line break before it, so its
// first entry moves too. A movedValue is a scalar node, because the go-yaml
// printer writes the text of a scalar right after the ":" or the "?". It
// keeps the token of the value.
type movedValue struct {
	*ast.StringNode

	value ast.Node
	// Holds the number of spaces to add. A negative number removes spaces.
	spaces int
}

// String implements [ast.Node].
func (n movedValue) String() string {
	text := n.value.String()
	if blockCollection(n.value) {
		text = "\n" + text
	}

	return shiftLines(text, n.spaces)
}

// shiftLines returns text with spaces added before each line below the
// first. A negative count removes that many spaces from each of those
// lines. It never removes a character other than a space.
func shiftLines(text string, spaces int) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines[1:] {
		content := strings.TrimLeft(line, " ")
		lines[i+1] = strings.Repeat(" ", max(len(line)-len(content)+spaces, 0)) + content
	}

	return strings.Join(lines, "\n")
}

// rightOfKey returns value in a [movedValue] and true when value sits too
// far left to read back as the value of key. Value must then hold a block
// collection, a flow collection, or a block scalar. A flow collection or a
// block scalar starts on the line of the key, and a block collection starts
// on the line below. The leftmost line below that of the key sits two
// columns right of the key. RightOfKey returns value and false for every
// other value.
//
// The go-yaml printer writes a value at the columns of its own tokens and
// does not compare them with the column of the key. In a parsed document,
// the value already sits where the key can hold it. A program can assign a
// value from any column, and its lines can then read back as siblings of
// the key.
func rightOfKey(key, value ast.Node) (ast.Node, bool) {
	column := key.GetToken().Position.Column - 1
	inner := propsValue(value)
	least := column + 1

	var indent int

	switch {
	case blockCollection(inner):
		indent = blockColumn(inner)

		// A sequence can start at the column of its key.
		if _, ok := inner.(*ast.SequenceNode); ok {
			least--
		}

	default:
		// A block scalar has lines below its first, and so does a flow
		// collection with a comment before an entry.
		indent = leftmost(value.String(), least)

		// The printer starts a flow collection without a tag or an anchor
		// on the line below its key when its indent level is deeper. A
		// program can build the collection without a position.
		if tk := value.GetToken(); inner == value && collection(value) && tk != nil && tk.Position != nil &&
			key.GetToken().Position.IndentLevel < tk.Position.IndentLevel {
			indent = min(indent, tk.Position.Column-1)
		}
	}

	if indent >= least {
		return value, false
	}

	// A program can build a collection without a token, and [ast.String]
	// panics on a nil token.
	text := &ast.StringNode{BaseNode: &ast.BaseNode{}, Token: value.GetToken()}

	return movedValue{StringNode: text, value: value, spaces: column + 2 - indent}, true
}

// shiftedKey is the key of a block mapping entry that [shiftedEntry]
// returns. It keeps the comment of the key.
type shiftedKey struct {
	ast.MapKeyNode

	// Holds a copy of the token of the key at the new column.
	tk *token.Token
	// Holds the number of spaces to add before each line below the first. A
	// negative number removes spaces.
	spaces int
}

// GetToken implements [ast.Node].
func (n shiftedKey) GetToken() *token.Token {
	return n.tk
}

// String implements [ast.Node].
func (n shiftedKey) String() string {
	return shiftLines(n.MapKeyNode.String(), n.spaces)
}

// shiftedEntry returns a copy of mv, an entry of a block mapping, that
// prints with spaces added before each of its lines. A negative count
// removes spaces. The key, the value, and the comments of mv keep their
// places relative to each other. A flow collection that starts on the line
// below the key prints on the line of the key instead.
func shiftedEntry(mv *ast.MappingValueNode, spaces int) *ast.MappingValueNode {
	tk := *mv.Key.GetToken()
	pos := *tk.Position
	pos.Column += spaces
	tk.Position = &pos

	c := *mv
	c.Key = shiftedKey{MapKeyNode: mv.Key, tk: &tk, spaces: spaces}
	c.Value = movedValue{StringNode: ast.String(mv.Value.GetToken()), value: mv.Value, spaces: spaces}

	return &c
}

// leftmost returns the smallest count of spaces before a line with content
// of text below the first, or limit when no such line has fewer spaces.
func leftmost(text string, limit int) int {
	_, lines, _ := strings.Cut(text, "\n")
	for line := range strings.SplitSeq(lines, "\n") {
		content := strings.TrimLeft(line, " ")
		if strings.Trim(content, "\r") != "" {
			limit = min(limit, len(line)-len(content))
		}
	}

	return limit
}

// unlinkedKey is a mapping key whose token does not link to the token
// before it. The go-yaml printer does not write a blank line before such a
// key. An unlinkedKey keeps the text, the position, and the comment of the
// key.
type unlinkedKey struct {
	ast.MapKeyNode

	// Holds a copy of the token of the key without the link.
	tk *token.Token
}

// GetToken implements [ast.Node].
func (n unlinkedKey) GetToken() *token.Token {
	return n.tk
}

// unlinkKey returns key in an [unlinkedKey] and true, or key and false
// when the token of key does not have a link.
func unlinkKey(key ast.MapKeyNode) (ast.MapKeyNode, bool) {
	tk := key.GetToken()
	if tk == nil || tk.Prev == nil {
		return key, false
	}

	unlinked := *tk
	unlinked.Prev = nil

	return unlinkedKey{MapKeyNode: key, tk: &unlinked}, true
}

// unlinkComment returns a copy of group whose first comment does not link
// to the token before it, and true. The go-yaml printer does not write a
// blank line before such a comment. UnlinkComment returns group and false
// when group does not hold a comment with a link.
func unlinkComment(group *ast.CommentGroupNode) (*ast.CommentGroupNode, bool) {
	if group == nil || len(group.Comments) == 0 {
		return group, false
	}

	first := group.Comments[0]
	if first == nil || first.Token == nil || first.Token.Prev == nil {
		return group, false
	}

	tk := *first.Token
	tk.Prev = nil

	comment := *first
	comment.Token = &tk

	c := *group
	c.Comments = slices.Clone(group.Comments)
	c.Comments[0] = &comment

	return &c, true
}

// printable returns node, or a copy of node that the go-yaml printer writes as
// YAML that reads back.
//
// # Keys
//
// In the copy, each alias that is a key prints with a space after its name, as
// [spaceAlias] describes. Each implicit key that holds an empty node prints as
// [printableKey] describes, as in "&a null: c" and "{&a null: c}". In a flow
// collection, the node after the "?" of an explicit key prints that way too,
// as in "{? &a null: c}".
//
// The go-yaml scanner reads an alias key below a block of only blank lines as
// a plain string. Such a key prints with a space after its text, as
// [misreadAlias] describes.
//
// Each explicit key of a block mapping prints in a [keyLine], so the ":" of
// the key starts the line below the key. The printer otherwise writes the
// value of an explicit key on the line of the key, as in "? [a]: c". YAML 1.2
// reads that line as a key that holds the mapping {[a]: c}, and a decode of
// niceyaml reads it that way too. A decode also refuses a block scalar as the
// value on the line of a key, as in "? A: |".
//
// A block sequence or a block mapping in such a key starts on the line below
// the "?", as in `? \n  - a\n: c` and `? \n  a: b\n: c`. The printer otherwise
// writes the first entry of the collection after "? " and the spaces of its
// column. That entry then stands right of the later entries, as in `?   -
// a\n  - b`.
//
// # Flow Collections
//
// A flow collection cannot hold a block, so each block in one prints as a
// string in double quotes. It cannot hold a block collection either, so each
// block mapping or block sequence in one prints in flow style. A mapping entry
// without a mapping prints there as a flow mapping. A block collection can
// hold nodes that only block style allows. So in a flow collection, each plain
// string that [plainSafe] refuses prints in double quotes, and each empty node
// prints as null. An empty node under a tag prints there as [flowEmptyTag]
// describes.
//
// # Blocks and Strings
//
// Each literal or folded block that is a key without a "?" prints as a string,
// as [quoter.keySafe] returns it. As a block, it holds the ":" and the value
// as text. Every other block outside a flow collection prints in a
// [blockLines], so it reads back with the line breaks at the end of its value.
//
// Each single-quoted string whose value holds a line break prints in double
// quotes, as [foldsBreaks] describes. The printer writes a plain string whose
// value holds a line break as a literal block. So each such string in a flow
// collection prints in double quotes too. Outside a flow collection, such a
// string prints in double quotes when it is a key or when [literalSafe]
// refuses it.
//
// Each written null under a "!!str" or "!!binary" tag prints as the string of
// its text, as [astnode.WrittenNullValue] returns it. A decode reads "!!str ~"
// as "~", and the printer writes the null as "null".
//
// # Columns
//
// Each entry of a block sequence that holds a literal or folded block, a tag,
// or an anchor prints as an [indentedEntry]. The leftmost line with content
// below the first line of the entry then sits two columns right of the "-".
//
// A program can give a key of a block mapping a value whose lines do not sit
// right of the key, such as a node of another document. When such a value
// holds a block collection, a flow collection, or a block scalar, it prints as
// a [movedValue]. A block collection or a block scalar then sits two columns
// right of the key. A flow collection starts on the line of the key, and only
// its later lines move right. Every other value keeps its columns.
//
// A block, a block collection, or a flow collection after the "?" of a block
// mapping also prints as a [movedValue] when it sits too far left. Its lines
// then sit two columns right of the "?", but the first line of a flow
// collection sits on the line of the "?". A block sequence can sit at the
// column of the "?". A key without a "?" prints after a "?" when it is a tag
// or an anchor on a block collection, or on a flow collection of more than one
// line, as [markedKey] describes.
//
// A program can also add an entry from any column to a block mapping, such as
// an entry of another document. Every entry of a block mapping prints at the
// column of its first entry. Each line of an entry from another column moves
// by the same distance as its key, as [shiftedEntry] describes.
//
// # Comments
//
// Outside a flow collection, a key above a block collection can hold a comment
// from [WithYAMLComments]. The printer writes that comment after the ":" of
// the key. It does not double the quotes in a single-quoted key with such a
// comment, so the copy of the key holds them doubled. It does not write the
// tag, the anchor, or the "*" of a key with such a comment. So the copy of the
// key prints as [commentedKey] describes.
//
// A comment there with more than one text prints as [indentedComment] writes
// it. Each later text sits at the column of the first entry of the collection.
// The value of any other entry of a block mapping prints as [lineCommented]
// writes it, with each later text at the column of the key. The comment of a
// block mapping whose first entry sits below a blank line prints as the head
// comment of that entry, as [commentedEntry] describes.
//
// # Blank Lines
//
// The printer writes a blank line before some keys and comments that sit two
// or more lines after the token that they link to. After a block with the "+"
// indicator, that blank line reads back as one more line break of the text. So
// a key or a comment after such a block prints without the blank line, as
// [unlinkKey] and [unlinkComment] describe. The link of a key can name a token
// that the text does not hold, such as one of an entry that a program removed.
// So printable follows the nodes in the order of the text and does not read
// the links. The printer writes every line break of a string in double quotes
// as an escape. So a key after such a string keeps its blank line.
//
// # Copies
//
// The copy holds a copy of each node that prints in another form and of each
// node that leads to one. It shares every other node with node. The printable
// function does not change node.
func printable(node ast.Node) ast.Node {
	keep := false
	p, _ := printableNode(node, &keep, false, false)

	return p
}

// printableNode returns node, or a copy of node as [printable] returns it.
// Keep reports whether only comments and the "-" of sequence entries can
// stand between a block with the "+" indicator and node in the text.
// PrintableNode sets keep for the node after node. Key reports whether
// node is a key, and flow reports whether node sits in a flow collection.
// It also reports whether it made a copy.
func printableNode(node ast.Node, keep *bool, key, flow bool) (ast.Node, bool) {
	if astnode.IsNil(node) {
		return node, false
	}

	// The text of any other node, such as a scalar or a "[", stands
	// between the block and the nodes after it.
	if _, entry := node.(*ast.MappingValueNode); !entry && !blockCollection(node) {
		*keep = false
	}

	switch n := node.(type) {
	case *ast.LiteralNode:
		if key || flow {
			// Without a "?", a block that is a key holds the ":" and the value
			// too. A flow collection cannot hold a block, not even after a
			// "?". There, keySafe double-quotes the text of a value as it does
			// that of a key. This function does not know whether a tag stands
			// on the block, so it sets tagged, which leaves a text such as
			// "1e3" unquoted. The encoder parses the printed text, and
			// [quoter.Visit] then quotes such a text when no tag stands on it.
			text := *n.Value
			text.Value = blockValue(n)

			c := *n
			c.Value = &text

			return quoter{flow: flow, tagged: true}.keySafe(&c), true
		}

		lines := blockLines{LiteralNode: n, value: blockValue(n)}
		*keep = lines.keeps()

		return lines, true

	case *ast.StringNode:
		if key && misreadAlias(n) {
			c := *n
			c.Value += " "

			return &c, true
		}

		// The printer writes a plain string with a line break as a literal
		// block. A flow collection cannot hold such a block, and not every
		// string reads back from one. A key without a "?" cannot be a block,
		// because the block then holds the ":" and the value too. A block
		// collection can hold a plain string that ends early or reads as
		// another node in a flow collection, such as "x, y".
		unsafe := flow && n.Token.Type == token.StringType && !plainSafe(n.Value, key, true)
		if !unsafe && !foldsBreaks(n) && (!strings.ContainsAny(n.Value, "\n\r") ||
			!flow && (n.Token.Type == token.DoubleQuoteType || !key && literalSafe(n.Value))) {
			*keep = n.Token.Type != token.SingleQuoteType && n.Token.Type != token.DoubleQuoteType &&
				token.LiteralBlockHeader(n.Value) == "|+"

			return node, false
		}

		tk := *n.Token
		tk.Type = token.DoubleQuoteType

		c := *n
		c.Token = &tk

		return &c, true

	case *ast.NullNode:
		// The printer does not write any text for an empty node. A flow
		// sequence then holds an empty entry. [printableKey] writes the empty
		// node of a key.
		if key || !flow || n.Token.Type != token.ImplicitNullType {
			return node, false
		}

		return writtenNull(n), true

	case *ast.AliasNode:
		if _, spaced := n.Value.(*aliasName); !key || n.Value == nil || spaced {
			return node, false
		}

		c := *n
		c.Value = &aliasName{n.Value}

		return &c, true

	case *ast.TagNode:
		if value, ok := astnode.WrittenNullValue(n); ok {
			c := *n
			c.Value = value

			return &c, true
		}

		if flow {
			if c, ok := flowEmptyTag(n); ok {
				return c, true
			}
		}

		value, ok := printableNode(n.Value, keep, key, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.MappingKeyNode:
		// In a block mapping, the ":" of an explicit key sits on a line of
		// its own, so a block can print as a block there. The encoder then
		// quotes its text by the style of the collection that it writes.
		_, block := propsValue(n.Value).(*ast.LiteralNode)
		block = block && !flow

		value, ok := printableNode(n.Value, keep, key && !block, flow)

		// A program can build a "?" without a position. The node then
		// prints as it is, because the "?" does not have a column.
		if (block || !flow && (collection(value) || blockCollection(propsValue(value)))) && n.Start.Position != nil {
			if moved, right := rightOfKey(n, value); right {
				value, ok = moved, true
			}
		}

		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.AnchorNode:
		value, ok := printableNode(n.Value, keep, key, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.DocumentNode:
		body, ok := printableNode(n.Body, keep, false, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Body = body

		return &c, true

	case *ast.MappingValueNode:
		entry, ok := printableEntry(n, keep, flow)
		if !flow {
			return entry, ok
		}

		// The printer writes an entry without a mapping without braces, and
		// "{a: b: 1}" does not parse.
		pos := *n.Key.GetToken().Position

		return ast.Mapping(token.MappingStart("{", &pos), true, entry), true

	case *ast.MappingNode:
		// A flow collection cannot hold a block collection.
		restyled := flow && !n.IsFlowStyle
		flow = flow || n.IsFlowStyle

		var (
			values []*ast.MappingValueNode
			// Holds the first entry as it prints, without the comment of n.
			first *ast.MappingValueNode
		)

		comment, unlinked := n.GetComment(), false
		if *keep {
			comment, unlinked = unlinkComment(comment)
		}

		for i, mv := range n.Values {
			entry, ok := printableEntry(mv, keep, flow)

			if i == 0 {
				first = entry
			}

			// A program can add an entry from another column.
			if !flow {
				if spaces := blockColumn(first) - blockColumn(entry); spaces != 0 {
					entry, ok = shiftedEntry(entry, spaces), true
				}
			}

			if !ok {
				continue
			}

			if values == nil {
				values = slices.Clone(n.Values)
			}

			values[i] = entry
		}

		moved := false

		if comment != nil && !flow && blockCollection(n) {
			if entry, ok := commentedEntry(first, comment); ok {
				if values == nil {
					values = slices.Clone(n.Values)
				}

				values[0] = entry
				comment, moved = nil, true
			}
		}

		if values == nil && !unlinked && !restyled {
			return node, false
		}

		c := *n
		c.IsFlowStyle = flow

		if values != nil {
			c.Values = values
		}

		if unlinked || moved {
			return recommended(&c, comment)
		}

		return &c, true

	case *ast.SequenceNode:
		return printableSequence(n, keep, flow)
	}

	return node, false
}

// commentedEntry returns a copy of mv that holds the texts of comment above
// those of its own head comment, and true. Mv is the first entry of a block
// mapping, and comment is the comment of the mapping. The printer indents
// comment by the spaces at the start of the text of mv. A text that starts
// with a blank line does not have spaces there, so comment starts at the
// first column. A block sequence around the mapping removes its indentation
// from each line, so it removes the "#" of comment. The printer writes the
// head comment of an entry at the column of its key, above the blank line.
// CommentedEntry returns mv and false when the text of mv does not start
// with a blank line. It does not change mv or comment.
func commentedEntry(mv *ast.MappingValueNode, comment *ast.CommentGroupNode) (*ast.MappingValueNode, bool) {
	if !blankLineAbove(mv) {
		return mv, false
	}

	if head := mv.GetComment(); head != nil {
		c := *comment
		c.Comments = slices.Concat(comment.Comments, head.Comments)
		comment = &c
	}

	return recommended(mv, comment)
}

// blankLineAbove reports whether the text that the go-yaml printer writes
// for mv, an entry of a block mapping, starts with a blank line. It prints
// the key with a null in place of the value, so its cost does not grow with
// the value.
func blankLineAbove(mv *ast.MappingValueNode) bool {
	if mv == nil {
		return false
	}

	if head := mv.GetComment(); head != nil {
		// The printer writes a line break after the comment. A comment without
		// texts then starts with that line break.
		return strings.HasPrefix(head.StringWithSpace(0)+"\n", "\n")
	}

	bare := &ast.MappingValueNode{
		BaseNode: &ast.BaseNode{},
		Key:      mv.Key,
		Value:    ast.Null(token.New("null", "null", &token.Position{})),
	}

	return strings.HasPrefix(bare.String(), "\n")
}

// misreadAlias reports whether key, the key of a mapping, is an alias that the
// go-yaml scanner read as a plain string. The scanner does so for the first key
// below a literal or folded block of only blank lines or lines of spaces. In
// "b: |\n\n*x : 1", it reads the key as the string "*x". The scanner of
// niceyaml reads the alias. Remove this function and its use in
// [printableNode] when go-yaml corrects its scanner.
//
// The printer writes the ":" right after a string, and "*x:" reads back as the
// alias of "x:". A space after the text of the key makes it read back as the
// alias of the document.
//
// The origin of the token tells such a key from two others that the encoder
// must refuse. A program can write the text "*x" into a key, and a space turns
// that text into an alias without an error. The origin of such a key does not
// hold the text, or it does not end in white space. A document can also hold
// "*x: 1" below the block, where YAML does not end the alias before the ":".
// The origin of that key does not end in white space either.
func misreadAlias(key *ast.StringNode) bool {
	if key.Token.Type != token.StringType || !strings.HasPrefix(key.Value, "*") {
		return false
	}

	text := strings.TrimLeft(key.Token.Origin, " \t\r\n")
	name := strings.TrimRight(text, " \t\r\n")

	return name == key.Value && name != text
}

// printableSequence returns n, or a copy of n as [printable] returns it.
// Keep and flow have the meaning that [printableNode] gives them. It also
// reports whether it made a copy.
func printableSequence(n *ast.SequenceNode, keep *bool, flow bool) (*ast.SequenceNode, bool) {
	// A flow collection cannot hold a block collection.
	restyled := flow && !n.IsFlowStyle
	flow = flow || n.IsFlowStyle

	c, copied := *n, false
	c.IsFlowStyle = flow

	change := func() {
		if !copied {
			c.Values = slices.Clone(n.Values)
			c.ValueHeadComments = slices.Clone(n.ValueHeadComments)
			copied = true
		}
	}

	comment, unlinked := n.GetComment(), false
	if *keep {
		comment, unlinked = unlinkComment(comment)
	}

	for i, v := range n.Values {
		// The printer writes the blank line of the first key of an entry
		// above the head comment of the entry. So keep holds for that key
		// after a head comment too.
		if *keep && len(n.ValueHeadComments) == len(n.Values) {
			if head, ok := unlinkComment(n.ValueHeadComments[i]); ok {
				change()

				c.ValueHeadComments[i] = head
			}
		}

		value, ok := printableNode(v, keep, false, flow)
		if !flow {
			if entry, indented := indentEntry(value); indented {
				value, ok = entry, true
			}
		}

		if ok {
			change()

			c.Values[i] = value
		}
	}

	if *keep {
		if foot, ok := unlinkComment(n.FootComment); ok {
			change()

			c.FootComment = foot
		}
	}

	if restyled && slices.Contains(c.Values, nil) {
		// The printer skips a nil entry of a block sequence, but it panics on
		// one of a flow sequence.
		change()

		c.Values = slices.DeleteFunc(c.Values, func(v ast.Node) bool { return v == nil })
	}

	if unlinked {
		return recommended(&c, comment)
	}

	if !copied && !restyled {
		return n, false
	}

	return &c, true
}

// printableEntry returns mv, or a copy of mv with its key and its value as
// [printable] returns them. Keep has the meaning that [printableNode]
// gives it, and flow reports whether mv sits in a flow collection. It also
// reports whether it made a copy.
func printableEntry(mv *ast.MappingValueNode, keep *bool, flow bool) (*ast.MappingValueNode, bool) {
	if mv == nil {
		return nil, false
	}

	// The printer can write a flow collection on the line below its key when
	// the entry is not in flow style.
	restyled := flow && !mv.IsFlowStyle
	flow = flow || mv.IsFlowStyle
	afterKeep := *keep

	node := mv.Key
	if !flow {
		node = markedKey(node)
	}

	key, keyCopied := printableNode(node, keep, true, flow)

	// The ":" stands between a block in the key and the value.
	*keep = false

	value, valueCopied := printableNode(mv.Value, keep, false, flow)

	k, ok := key.(ast.MapKeyNode)
	if !ok {
		return mv, false
	}

	if explicit, ok := k.(*ast.MappingKeyNode); !ok {
		if c, ok := printableKey(k); ok {
			k, keyCopied = c, true
		}
	} else if inner, ok := explicit.Value.(ast.MapKeyNode); ok && flow && !astnode.IsNil(inner) {
		// In a flow collection, the printer writes the ":" right after the
		// node of an explicit key, as in "{? &a: c}".
		if c, ok := printableKey(inner); ok {
			e := *explicit
			e.Value = c
			k, keyCopied = &e, true
		}
	}

	if explicit, ok := k.(*ast.MappingKeyNode); ok && !flow && !astnode.IsNil(explicit.Value) {
		c := *explicit
		c.Value = keyLine{
			Node:   explicit.Value,
			indent: max(explicit.Start.Position.Column-1, 0),
			below:  blockCollection(explicit.Value),
		}
		k, keyCopied = &c, true
	}

	commented := false

	// The printer writes each text of a comment after the first on a line
	// of its own. It writes the text at the first column, or at the column
	// that a block sequence around the entry gives that line. The copies
	// start each such line at the column of the key, or at that of the
	// first entry of a block collection below the key.
	switch {
	case flow:
	case blockCollection(value):
		// The printer does not double the quotes in a single-quoted key with
		// a comment here, so the copy holds them doubled.
		if str, ok := k.(*ast.StringNode); ok && str.GetComment() != nil &&
			str.Token.Type == token.SingleQuoteType && strings.Contains(str.Value, "'") {
			c := *str
			c.Value = strings.ReplaceAll(str.Value, "'", "''")
			k, keyCopied = &c, true
		}

		if comment := indentedComment(k.GetComment(), blockColumn(value)); comment != nil {
			if c, ok := recommended(k, comment); ok {
				k, keyCopied = c, true
			}
		}

		if c, ok := commentedKey(k); ok {
			k, keyCopied = c, true
		}

	default:
		if c, ok := lineCommented(value, k.GetToken().Position.Column-1); ok {
			value, valueCopied, commented = c, true, true
		}
	}

	// The later texts of a line comment already sit at the column of the
	// key. Only a parsed text holds such a comment here, because
	// [uncommented] drops it from the node of a program.
	if !flow && !commented {
		if moved, ok := rightOfKey(k, value); ok {
			value, valueCopied = moved, true
		}
	}

	comment, commentUnlinked := mv.GetComment(), false
	if afterKeep {
		comment, commentUnlinked = unlinkComment(comment)
	}

	// A blank line above an entry of a block mapping puts the key on a line of
	// its own. In a flow collection, that line can start at or left of the
	// column of the block parent.
	if afterKeep || restyled {
		if c, ok := unlinkKey(k); ok {
			k, keyCopied = c, true
		}
	}

	foot, footUnlinked := mv.FootComment, false
	if *keep {
		foot, footUnlinked = unlinkComment(foot)
	}

	if !keyCopied && !valueCopied && !commentUnlinked && !footUnlinked && !restyled {
		return mv, false
	}

	c := *mv
	c.IsFlowStyle = flow
	c.Key = k
	c.Value = value
	c.FootComment = foot

	if commentUnlinked {
		return recommended(&c, comment)
	}

	return &c, true
}

// markedKey returns key after a "?" when key is a tag or an anchor on a
// block collection, or on a flow collection that prints on more than one
// line. The parser does not read such a key without a "?", but a program can
// put such a collection under the tag of a key. The go-yaml printer then
// writes the ":" after the last line of the collection. The text
// "!t\n- a\n- b: c" reads back as a sequence whose last entry holds the
// value. A decode refuses a flow collection of more than one line as a key.
// The "?" sits at the place of the key, and it links to the token before the
// key. MarkedKey returns every other key as it is.
func markedKey(key ast.MapKeyNode) ast.MapKeyNode {
	inner := propsValue(key)
	if !collection(inner) || !blockCollection(inner) && !strings.Contains(key.String(), "\n") {
		return key
	}

	start := *key.GetToken()
	start.Type, start.Value, start.Origin = token.MappingKeyType, "?", "?"

	return &ast.MappingKeyNode{BaseNode: &ast.BaseNode{}, Start: &start, Value: key}
}

// fullKey is the node under the tag or the anchor of a key, or the name of
// an alias key, in a copy that [commentedKey] makes. It prints as the
// whole key.
type fullKey struct {
	ast.Node

	key ast.Node
}

// String implements [ast.Node].
func (n fullKey) String() string {
	return n.key.String()
}

// commentedKey returns a copy of key that the go-yaml printer writes in
// full before its comment, and true. Key is the key of a block collection. For
// a key with a comment there, the printer writes only the node under its tag
// or its anchor. For an alias, it writes only the name. So it writes "!!str a"
// as "a" and "*x" as "x". In the copy, that node or that name is a [fullKey].
// CommentedKey returns key and false for every other key and for a key without
// a comment.
func commentedKey(key ast.MapKeyNode) (ast.MapKeyNode, bool) {
	if key.GetComment() == nil {
		return key, false
	}

	switch n := key.(type) {
	case *ast.TagNode:
		c := *n
		c.Value = fullKey{Node: n.Value, key: n}

		return &c, true

	case *ast.AnchorNode:
		c := *n
		c.Value = fullKey{Node: n.Value, key: n}

		return &c, true

	case *ast.AliasNode:
		c := *n
		c.Value = fullKey{Node: n.Value, key: n}

		return &c, true
	}

	return key, false
}

// lineCommented returns a copy of node whose line comment writes each text
// after the first at indent, as [indentedComment] describes, and true.
// Node is the value of a block mapping entry that the printer writes on the
// line of its key. Indent is the column of that key. A decode reads each
// comment line at the column of the key as a head comment of the next key or
// as a foot comment of the entry. So the comment lines that follow the entry
// keep their paths. At the first column, they do not.
//
// The copy also holds a copy of each anchor, tag, and alias above the node that
// holds the comment. LineCommented returns node and false when the comment of
// node has fewer than two texts. It does the same for a literal or folded
// block, which writes only the first text after its header.
func lineCommented(node ast.Node, indent int) (ast.Node, bool) {
	switch n := node.(type) {
	case *ast.TagNode:
		value, ok := lineCommented(n.Value, indent)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.AnchorNode:
		value, ok := lineCommented(n.Value, indent)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.AliasNode:
		value, ok := lineCommented(n.Value, indent)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case nil, blockLines, *ast.LiteralNode:
		return node, false
	}

	if astnode.IsNil(node) || blockCollection(node) {
		return node, false
	}

	comment := indentedComment(node.GetComment(), indent)
	if comment == nil {
		return node, false
	}

	return recommended(node, comment)
}

// indentedComment returns a copy of comment that the go-yaml printer
// writes with the spaces of indent before each text after the first. It
// returns nil for a comment with fewer than two texts. The printer writes
// the comment of a scalar, a flow collection, or the key of a block
// collection on the line of the node. It writes each text after the first
// at the first column of a line of its own. A comment of the copy is the
// first text, and that text holds a line break, the spaces, and a "#"
// before each later text.
func indentedComment(comment *ast.CommentGroupNode, indent int) *ast.CommentGroupNode {
	if comment == nil || len(comment.Comments) < 2 {
		return nil
	}

	var text strings.Builder

	for i, c := range comment.Comments {
		if i > 0 {
			text.WriteString("\n" + strings.Repeat(" ", max(indent, 0)) + "#")
		}

		text.WriteString(c.Token.Value)
	}

	tk := *comment.Comments[0].Token
	tk.Value = text.String()
	tk.Origin = tk.Value

	return ast.CommentGroup([]*token.Token{&tk})
}

// blockColumn returns the column of the first entry of node, a block
// collection as [blockCollection] reports it, as a count of the spaces
// before that entry.
func blockColumn(node ast.Node) int {
	switch n := node.(type) {
	case *ast.SequenceNode:
		return n.Start.Position.Column - 1
	case *ast.MappingNode:
		return n.Values[0].Key.GetToken().Position.Column - 1
	case *ast.MappingValueNode:
		return n.Key.GetToken().Position.Column - 1
	}

	return 0
}

// printableKey returns a copy of key that the go-yaml printer writes as
// YAML that reads back. Key is an implicit key, or the node after the "?" of
// an explicit key in a flow collection. The printer does not write any text
// for an empty node, and it writes the ":" right after an anchor on that node.
// YAML 1.2 reads "&a: c" as the anchor "a:" on the scalar c, and it reads
// "{&a: c}" as that anchor on the key c. Outside a flow collection, go-yaml
// also refuses an empty key under the tag of a collection or under a custom
// tag. So in the copy, the empty node prints as null. The copy leaves out a
// tag outside [scalarTags] on the empty node, as [quoter.nullKey] and
// [quoter.emptyTag] do. The node under the tag takes the column of the tag and
// the token before it.
//
// The encode refuses an empty node under a tag in [emptyRefusedTags]. Such
// a tag prints on the empty node itself, without the anchors between the
// two, as in "!!int : 2" for "!!int &x : 2". So [emptyScalarFinder] finds
// the empty node in the parse of the text and names the tag in the error.
// With the anchor, the text "!!int &x: 2" reads back as the number 2.
//
// Under any other tag in [scalarTags], an empty node below an anchor prints
// as [spacedNull] returns it, as in "!!null &x null: 2" and
// "!!str &x \"\": 2". Without an anchor, the empty node keeps its form,
// because the printer writes a space after the tag, as in "!!null : 2".
//
// An empty plain string prints in double quotes. The parse gives one to a
// key under "!!str", as in "!!str &a : c". PrintableKey returns key and
// false when key prints as it is.
func printableKey(key ast.MapKeyNode) (ast.MapKeyNode, bool) {
	switch n := key.(type) {
	case *ast.TagNode:
		value, ok := n.Value.(ast.MapKeyNode)
		if !ok {
			return key, false
		}

		if null, ok := unanchor(value).(*ast.NullNode); ok && null.Token.Type == token.ImplicitNullType {
			name := yamlscan.CoreTag(n.Start.Value)

			if !scalarTags[name] {
				c, _ := printableKey(value)

				return movedKey(c, n.Start), true
			}

			tag := *n

			if emptyRefusedTags[name] {
				tag.Value = null

				return &tag, true
			}

			content, ok := spacedNull(n)
			if !ok {
				return key, false
			}

			tag.Value = withContent(n.Value, content)

			return &tag, true
		}

		c, ok := printableKey(value)
		if !ok {
			return key, false
		}

		tag := *n
		tag.Value = c

		return &tag, true

	case *ast.AnchorNode:
		value, ok := n.Value.(ast.MapKeyNode)
		if !ok {
			return key, false
		}

		c, ok := printableKey(value)
		if !ok {
			return key, false
		}

		anchor := *n
		anchor.Value = c

		return &anchor, true

	case *ast.NullNode:
		if n.Token.Type != token.ImplicitNullType {
			return key, false
		}

		return writtenNull(n), true

	case *ast.StringNode:
		if n.Value != "" || n.Token.Type == token.SingleQuoteType || n.Token.Type == token.DoubleQuoteType {
			return key, false
		}

		tk := *n.Token
		tk.Type = token.DoubleQuoteType

		c := *n
		c.Token = &tk

		return &c, true
	}

	return key, false
}

// writtenNull returns a copy of n, an empty node, that prints as null.
func writtenNull(n *ast.NullNode) *ast.NullNode {
	tk := *n.Token
	tk.Type = token.NullType

	c := *n
	c.Token = &tk

	return &c
}

// flowEmptyTag returns the node that prints in place of tag in a flow
// collection, and true, when tag stands on an empty node. The go-yaml parser
// rejects a tag on an empty node before the end of a flow collection.
//
// The encode refuses an empty node under a tag in [emptyRefusedTags]. So
// such a tag prints on the empty node itself, and [emptyScalarFinder] names it
// in the error. FlowEmptyTag drops the anchors between the two. The printer
// writes an anchored key as "{!!int &a: 1}", and YAML 1.2 reads the ":" there
// as a part of the anchor name. Under any other tag in [scalarTags], the empty
// node becomes the empty quoted string, as [quoter.Visit] writes it.
//
// Under any other tag, the empty node becomes null, and flowEmptyTag drops
// the tag, as [quoter.emptyTag] and [quoter.anchoredEmptyTag] do.
//
// FlowEmptyTag keeps the anchors on the quoted string and on the null. It
// returns nil and false for a tag on any other node. It does not change tag.
func flowEmptyTag(tag *ast.TagNode) (ast.Node, bool) {
	null, ok := unanchor(tag.Value).(*ast.NullNode)
	if !ok || null.Token.Type != token.ImplicitNullType {
		return nil, false
	}

	name := yamlscan.CoreTag(tag.Start.Value)
	c := *tag

	if emptyRefusedTags[name] {
		c.Value = null

		return &c, true
	}

	if scalarTags[name] {
		tk := *null.Token
		tk.Type, tk.Value, tk.Origin = token.DoubleQuoteType, "", `""`

		c.Value = withContent(tag.Value, ast.String(&tk))

		return &c, true
	}

	return withContent(tag.Value, writtenNull(null)), true
}

// withContent returns content under copies of the anchors on node.
func withContent(node, content ast.Node) ast.Node {
	anchor, ok := node.(*ast.AnchorNode)
	if !ok {
		return content
	}

	c := *anchor
	c.Value = withContent(anchor.Value, content)

	return &c
}

// movedKey returns key, a copy that [printableKey] made of the node under
// tag, with a copy of its token at the position of tag. The token of the
// copy links to the token before tag. Key is an anchor or a null.
func movedKey(key ast.MapKeyNode, tag *token.Token) ast.MapKeyNode {
	tk := *key.GetToken()
	pos := *tag.Position
	tk.Position = &pos
	tk.Prev = tag.Prev

	switch n := key.(type) {
	case *ast.AnchorNode:
		n.Start = &tk
	case *ast.NullNode:
		n.Token = &tk
	}

	return key
}

// blockCollection reports whether the go-yaml printer writes node, the
// value of a key, as a block collection below the key. Such a node is a
// block mapping or a block sequence with entries, or a mapping entry that
// is not in flow style. The printer writes the comment of the key of such
// a node after the ":" of the key. The node of an explicit key that the
// printer writes as a block collection starts on the line below the "?",
// as [keyLine] describes.
func blockCollection(node ast.Node) bool {
	switch n := node.(type) {
	case *ast.MappingNode:
		return !n.IsFlowStyle && len(n.Values) > 0
	case *ast.SequenceNode:
		return !n.IsFlowStyle && len(n.Values) > 0
	case *ast.MappingValueNode:
		return !n.IsFlowStyle
	}

	return false
}

// recommended returns a copy of node that holds comment as its comment,
// and true. The copy holds a copy of the [ast.BaseNode] of node, so node
// keeps its comment. A nil comment gives a copy without a comment.
// Recommended returns node and false when node is not a pointer to a
// struct that embeds a [*ast.BaseNode]. A program can build a node with a
// nil BaseNode, and the copy then holds a new one. Each go-yaml node
// embeds that pointer, and the SetComment method of a node writes the
// comment to it. So a plain copy of node shares the comment with node.
func recommended[T ast.Node](node T, comment *ast.CommentGroupNode) (T, bool) {
	v := reflect.ValueOf(node)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return node, false
	}

	c := reflect.New(v.Elem().Type())
	c.Elem().Set(v.Elem())

	field := c.Elem().FieldByName("BaseNode")
	if !field.IsValid() {
		return node, false
	}

	base, ok := reflect.TypeAssert[*ast.BaseNode](field)
	if !ok {
		return node, false
	}

	var b ast.BaseNode

	if base != nil {
		b = *base
	}

	b.Comment = comment
	field.Set(reflect.ValueOf(&b))

	copied, ok := reflect.TypeAssert[T](c)
	if !ok {
		return node, false
	}

	return copied, true
}

// unanchor returns the node under the anchors on node, or node when no
// anchor stands on it.
func unanchor(node ast.Node) ast.Node {
	for {
		a, ok := node.(*ast.AnchorNode)
		if !ok {
			return node
		}

		node = a.Value
	}
}

// quote double-quotes n when go-yaml otherwise writes it in a form that
// does not read back as its value. It checks the unquoted, single-quoted,
// and literal block forms. A mapping key follows the stricter rules of an
// implicit key.
func (q quoter) quote(n *ast.StringNode, key bool) {
	if foldsBreaks(n) {
		// Only a marshaler's YAML holds such a string here, because
		// [printable] already double-quotes each one in an AST node.
		n.Token.Type = token.DoubleQuoteType
	}

	if unprintable(n.Value) {
		// YAML does not allow such a character in a text. In double quotes,
		// the go-yaml printer writes the escapes of Go, and YAML reads each of
		// those as the character. In every other form, the printer writes the
		// characters of a string as they are.
		n.Token.Type = token.DoubleQuoteType
	}

	if n.Token.Type == token.SingleQuoteType || n.Token.Type == token.DoubleQuoteType {
		return
	}

	var safe bool

	switch {
	case strings.ContainsRune(n.Value, '\uFEFF'):
		// YAML allows a byte order mark only in a quoted scalar, and a
		// parser drops one that opens a document.
		safe = false
	case strings.ContainsAny(n.Value, "\n\r"):
		// The go-yaml printer writes a string with a line break as a literal
		// block. Such a block cannot be an implicit key or sit in a flow
		// collection. The printer indents the block from the position of
		// the string. The encoder builds a string at the position it
		// writes it, with its value as its origin. So does
		// [quoter.unblock] for a block from a marshaler's YAML. A plain
		// string from a marshaler's YAML keeps its position in that YAML.
		// Its origin differs from its value, because only a blank line
		// puts a line break in a plain value.
		safe = !key && !q.flow && n.Token.Origin == n.Value && literalSafe(n.Value)
	default:
		// The go-yaml encoder types the token of a string by its text. So
		// a type other than string marks a keyword such as ".inf" or
		// ".nan", which reads back as a float. Go-yaml types some texts as
		// strings that YAML 1.2 reads as other values, such as 1e3. In a
		// marshaler's YAML, the go-yaml parser gives the string type to the
		// plain scalar after a custom tag, whatever its text. A tag decides
		// how a decode reads such a scalar, so the core schema does not count
		// for it.
		safe = n.Token.Type == token.StringType && (q.tagged || !coreScalar.MatchString(n.Value)) &&
			plainSafe(n.Value, key, q.flow)
	}

	if !safe {
		n.Token.Type = token.DoubleQuoteType
	}
}

// foldsBreaks reports whether n is a single-quoted string whose value
// holds a line break. The go-yaml printer writes the line breaks of such a
// string as they are. YAML folds a line break in single quotes, so the
// text reads back with fewer line breaks. The lines after the first start
// with the text of the value, so a decode can also refuse them for their
// indentation. In double quotes, the printer writes each line break as an
// escape, which reads back as the line break.
func foldsBreaks(n *ast.StringNode) bool {
	return n.Token.Type == token.SingleQuoteType && strings.ContainsAny(n.Value, "\n\r")
}

// unprintable reports whether s, a UTF-8 string, holds a character that
// YAML does not allow in a text. [firstUnprintable] defines the set.
func unprintable(s string) bool {
	_, found := firstUnprintable(s)

	return found
}

// firstUnprintable returns the first character of s that YAML does not
// allow in a text, such as U+0001, and reports whether s holds one. The
// printable characters of YAML 1.2 include the tab, the line breaks, and
// U+0085. A string that is not UTF-8 does not count. The encoder refuses such
// a string elsewhere. [utf8Finder] finds one in a value, [printedYAML] finds
// one in an AST node, and [parseComments] finds one in a comment text.
func firstUnprintable(s string) (rune, bool) {
	if !utf8.ValidString(s) {
		return 0, false
	}

	for _, r := range s {
		switch {
		case r == '\t', r == '\n', r == '\r', r == 0x85:
			continue
		case r < 0x20, r >= 0x7f && r < 0xa0, r >= 0xfffe && r <= 0xffff:
			return r, true
		}
	}

	return 0, false
}

var (
	// AstNodeTypes holds each type of AST node that prints a node in it. It
	// also holds the types of a string and of a literal or folded block. The
	// parser puts only a name in an alias, but a program can put any node
	// there.
	astNodeTypes = []astNodeType{
		newASTNodeType[*ast.DocumentNode](),
		newASTNodeType[*ast.MappingNode](),
		newASTNodeType[*ast.MappingValueNode](),
		newASTNodeType[*ast.MappingKeyNode](),
		newASTNodeType[*ast.SequenceNode](),
		newASTNodeType[*ast.AnchorNode](),
		newASTNodeType[*ast.AliasNode](),
		newASTNodeType[*ast.TagNode](),
		newASTNodeType[*ast.DirectiveNode](),
		newASTNodeType[*ast.LiteralNode](),
		newASTNodeType[*ast.StringNode](),
	}

	// CoreScalar matches the plain scalars that the core schema of YAML
	// 1.2 reads as a null, a bool, an int, or a float, as its section 10.3.2
	// lists them. A plain string of such a text reads as another value.
	coreScalar = regexp.MustCompile(`^(?:null|Null|NULL|~|true|True|TRUE|false|False|FALSE|` +
		`[-+]?[0-9]+|0o[0-7]+|0x[0-9a-fA-F]+|[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?|` +
		`[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)

	// ScalarTags holds the tags of the scalar types of YAML. In a flow
	// collection, [quoter.Visit] writes an empty node under such a tag as
	// an empty quoted string. Go-yaml's decoder reads that string as it
	// reads the empty node, except under "!!binary", "!!int", "!!float",
	// "!!timestamp", and "!!bool". It rejects an empty node under each of
	// these tags. Under "!!binary", it reads the string as empty bytes, so
	// the quoter writes that string in block style as well. Under "!!int",
	// "!!float", "!!timestamp", and "!!bool", it rejects the string too,
	// so [Encoder.Encode] refuses an empty node under those tags before
	// the quoter runs. A verbatim core tag, such as
	// "!<tag:yaml.org,2002:binary>", counts as its shorthand.
	scalarTags = map[token.ReservedTagKeyword]bool{
		token.StringTag:    true,
		token.IntegerTag:   true,
		token.FloatTag:     true,
		token.BooleanTag:   true,
		token.NullTag:      true,
		token.BinaryTag:    true,
		token.TimestampTag: true,
	}
)

// quoteEntry double-quotes n, an entry of a block sequence, when go-yaml
// otherwise writes it as a literal block that does not read back as its
// value. The go-yaml printer removes two spaces from the start of each
// line of such a block. With an indent of one space, the printer also
// removes the first space of a line that starts with one.
func quoteEntry(n *ast.StringNode) {
	if n.Token.Type == token.SingleQuoteType || n.Token.Type == token.DoubleQuoteType {
		return
	}

	lines := strings.Contains(n.Value, "\n")
	space := strings.HasPrefix(n.Value, " ") || strings.Contains(n.Value, "\n ")

	if lines && space && n.Token.Position.IndentNum < 2 {
		n.Token.Type = token.DoubleQuoteType
	}
}

// plainSafe reports whether s reads back as s when go-yaml writes it as
// is. The caller passes a string that does not hold a line break or a
// keyword for another type.
func plainSafe(s string, key, flow bool) bool {
	switch {
	case s == "":
		// An empty plain scalar reads back as null.
		return false
	case s[0] == '"' || s[0] == '\'':
		// A plain scalar never starts with a quote, so go-yaml has already
		// quoted s.
		return true
	case strings.HasPrefix(s, "---"), strings.HasPrefix(s, "..."):
		// A leading "---" or "..." can read as a document marker.
		return false
	case key && strings.HasSuffix(s, "<<"):
		// The go-yaml parser reads a plain key that ends in "<<" as a
		// merge key.
		return false
	case strings.ContainsRune(s, '\t'):
		// The go-yaml parser drops a tab from a plain scalar.
		return false
	case flow && strings.ContainsAny(s, "[]{},"):
		// A flow indicator ends a plain scalar in a flow collection.
		return false
	case key && flow && strings.ContainsRune(s, ':'):
		// A decode of niceyaml reads the first ":" of a plain key in a
		// flow mapping as the end of the key. So it refuses "{a:b: c}" and
		// "{b:: c}". A marshaler's YAML can hold such a key in a single
		// pair of a flow sequence, as in "[b::]". The go-yaml printer
		// writes that pair as a flow mapping.
		return false
	case s[0] == '?' || s[0] == '-':
		// A leading "?" or "-" is an indicator before the end, a space, or
		// a NUL byte, which the go-yaml parser reads as a space.
		return len(s) > 1 && s[1] != ' ' && s[1] != 0
	}

	return true
}

// literalSafe reports whether s, a string with a line break, is safe to
// write as a literal block. It reports false when go-yaml might write s as
// a block that reads back as a different value or does not parse. It
// leaves the sequence entries that [quoteEntry] checks to that function.
func literalSafe(s string) bool {
	// A literal block reads every line break back as "\n".
	if strings.ContainsRune(s, '\r') {
		return false
	}

	// A literal block takes its indentation from its first line with
	// content, so that line cannot start with a space. The go-yaml parser
	// also misreads or rejects many blocks whose first line with content
	// starts with a tab. A block of line breaks alone does not have a line
	// with content. From such a block, the parser reads "\n" back as "", and
	// it rejects any run of line breaks that another sequence entry follows.
	body := strings.TrimLeft(s, "\n")
	if body == "" || body[0] == ' ' || body[0] == '\t' {
		return false
	}

	// The go-yaml parser and printer can lose spaces at the end of the
	// last line of a block. So s cannot end in a space, or in a space and one
	// line break. The parser drops those spaces when s does not end in a line
	// break. The printer trims as many spaces as the block indent from the end
	// of the block. Other spaces and tabs at the end of a line read back as
	// written.
	return !strings.HasSuffix(strings.TrimSuffix(s, "\n"), " ")
}
