package encoder

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// quoter is an [ast.Visitor] that double-quotes each string that go-yaml
// otherwise writes in a form that reads back as a different value or does
// not parse. It checks the unquoted, single-quoted, and literal block
// forms. It first replaces each literal or folded block from a
// marshaler's YAML with a string, as [quoter.unblock] describes. It then
// checks the text of such a block as it checks any other string. Only a
// marshaler's YAML puts a block collection in a flow collection. YAML
// forbids block style there, so the quoter sets flow style on each
// collection in a flow collection. In a flow collection, it also writes
// an empty node as a value that go-yaml prints, because the go-yaml
// printer writes an empty node as nothing. In any style, it writes an
// empty node under the "!!binary" tag as an empty quoted string, which
// go-yaml reads as empty bytes. Outside a flow collection, it writes each
// explicit key that does not hold a collection as an implicit key, as
// [quoter.implicitKey] describes. When an anchor stands on the empty
// value of an explicit key that it keeps, it writes that value as null,
// as [anchoredNull] describes. It writes a space after each alias that
// is a key, as [spaceAlias] describes.
type quoter struct {
	// Collects the blocks that [quoter.unblock] replaces.
	blocks *[]block
	// Holds the spaces per indentation level of the encode.
	indent int
	// Reports whether the visited node sits in a flow collection.
	flow bool
	// Reports whether a tag stands on the visited node, as in a
	// marshaler's YAML. A tag decides how go-yaml reads the scalar under
	// it.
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
		if null, ok := n.Value.(*ast.NullNode); ok && null.Token.Type == token.ImplicitNullType &&
			(q.flow && scalarTags[tag] || tag == token.BinaryTag) {
			// The go-yaml parser rejects a tag on an empty node before
			// the end of a flow collection. Under the tag of a scalar
			// type, the quoter writes an empty quoted string instead.
			// [scalarTags] names the tags where go-yaml reads that string
			// as another value than the empty node. [quoter.emptyTag]
			// replaces an empty node under any other tag. Go-yaml's
			// decoder rejects an empty node under "!!binary" in block
			// style too. Under that tag, it reads the empty quoted string
			// as empty bytes, the value of the empty base64 text. So the
			// quoter writes that string in block style as well.
			pos := *null.Token.Position
			n.Value = ast.String(&token.Token{Type: token.DoubleQuoteType, Position: &pos})
		}

		return q

	case *ast.MappingNode:
		n.IsFlowStyle = n.IsFlowStyle || q.flow

		return q.within(n.IsFlowStyle)

	case *ast.SequenceNode:
		n.IsFlowStyle = n.IsFlowStyle || q.flow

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
			// line sits before the key in a marshaler's YAML. It indents
			// that line by the column of the key, which can leave the
			// line of a flow collection at or left of its block parent.
			// Without the token before it, the key stays on the line.
			tk.Prev = nil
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

		if _, ok := n.Key.(*ast.MappingKeyNode); ok && !n.IsFlowStyle {
			anchoredNull(n.Value)
		}

	case *ast.NullNode:
		if q.flow && n.Token.Type == token.ImplicitNullType {
			// The go-yaml printer writes an implicit null as nothing,
			// which leaves an empty entry in a flow sequence.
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

// emptyTag returns node, or the empty node under the tag in place of
// node. It replaces node when node is a tag on an empty node in a flow
// collection, and the tag is not in [scalarTags]. The go-yaml parser
// rejects a tag on an empty node before the end of a flow collection.
// Go-yaml reads an empty node under any tag outside [scalarTags] as null,
// as under "!!map", "!!seq", or a custom tag. Under such a tag, an empty
// quoted string does not parse or reads back as a string. So emptyTag
// drops the tag, and [quoter.Visit] writes the empty node as null.
// EmptyTag looks through an anchor on node.
func (q quoter) emptyTag(node ast.Node) ast.Node {
	switch n := node.(type) {
	case *ast.TagNode:
		null, ok := n.Value.(*ast.NullNode)
		if ok && q.flow && null.Token.Type == token.ImplicitNullType &&
			!scalarTags[yamlscan.CoreTag(n.Start.Value)] {
			return null
		}

	case *ast.AnchorNode:
		n.Value = q.emptyTag(n.Value)
	}

	return node
}

// nullKey returns key, which is not in a flow collection, with its empty
// node written as null. The go-yaml printer writes an implicit null as
// nothing, and go-yaml does not read every such key. It refuses an
// anchor on an empty key, as in "&a : c", and an empty key under the tag
// of a collection or under a custom tag, as in "!!map : c" or "!t : c".
// So nullKey drops a tag outside [scalarTags] on an empty node, also when
// an anchor stands between the tag and the node, as in "!t &a : c". It
// moves the node under the tag to the column of the tag and links the
// node to the token before the tag, so the printer writes the node where
// it wrote the tag. It then marks the empty node under the anchors of key
// as null, so the printer writes "null: c" and "&a null: c". Go-yaml
// reads the empty node under such a tag as null too. Under a tag in
// [scalarTags], nullKey marks the empty node as [unspacedNull] does.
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

// unspacedNull marks the empty node of key as null when an anchor stands
// right on that node under a tag in [scalarTags], as in "!!str &a : c".
// The go-yaml printer writes the anchor right before the ":", as in
// "!!str &a: c", and YAML 1.2 reads "&a:" as the anchor "a:". The
// printer then writes "!!str &a null: c", which reads back as the same
// key.
func unspacedNull(key ast.MapKeyNode) {
	tag, ok := key.(*ast.TagNode)
	if !ok {
		return
	}

	if _, ok := tag.Value.(*ast.AnchorNode); !ok {
		return
	}

	if null, ok := unanchor(tag.Value).(*ast.NullNode); ok && null.Token.Type == token.ImplicitNullType {
		null.Token.Type = token.NullType
	}
}

// block is a literal or folded block of a marshaler's YAML that
// [quoter.unblock] replaces with a string.
type block struct {
	// Holds the string that replaces the block.
	str *ast.StringNode
	// Puts a node in place of str in the parent of str. It is nil for a
	// string at the root of the document.
	set func(ast.Node)
	// Holds the tokens that link to the block, or to the last comment
	// after it. The first of them is the first token after the block,
	// past any comments. [quoter.implicitKey] adds the keys that take the
	// link of such a token.
	links []*token.Token
}

// unblock returns node, or a string in place of node when node is a
// literal or folded block. Such a block comes from a marshaler whose
// output go-yaml parses. The go-yaml printer writes the lines of such a
// block with the indentation that they had in that output. The block
// then does not move with its key or its sequence entry. The string holds
// the text of the block, and it sits at col, the column of the key or the
// sequence that holds node. The go-yaml printer indents the string from
// there by the indent of the encode, as it indents a string that the
// encoder builds. The string thus loses the folded style and the
// indentation indicator of the block. Unblock looks through the tags and
// anchors that a marshaler's YAML can put on the block. Set puts a node
// in the place of node in its parent, and it is nil for the root of the
// document. Unblock records the string, set, and the first token after
// the block, past any comments, in q.blocks. Then [commentBlocks] can
// replace the string, and [unlinkKeep] can unlink that token.
func (q quoter) unblock(node ast.Node, col int, set func(ast.Node)) ast.Node {
	switch n := node.(type) {
	case *ast.LiteralNode:
		next := n.Value.GetToken().Next
		for next != nil && next.Type == token.CommentType {
			next = next.Next
		}

		var links []*token.Token

		if next != nil {
			links = []*token.Token{next}
		}

		str := q.blockString(n, col)
		*q.blocks = append(*q.blocks, block{str: str, set: set, links: links})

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
// Go-yaml's encoder double-quotes a Go string of such a text that does
// not read back unquoted, such as "a: b". BlockString double-quotes the
// string of such a block by the same rule. It double-quotes that string
// in a flow collection too.
func (q quoter) blockString(lit *ast.LiteralNode, col int) *ast.StringNode {
	pos := *lit.Start.Position
	pos.Column = col
	pos.IndentNum = q.indent
	s := lit.Value.Value
	tk := token.New(s, s, &pos)

	if !strings.ContainsAny(s, "\n\r") && (q.flow || token.IsNeedQuoted(s)) {
		tk.Type = token.DoubleQuoteType
	}

	return ast.String(tk)
}

// unlinkKeep unlinks the links of each block in blocks whose string the
// go-yaml printer writes as a literal block with the "+" indicator. The
// printer writes a blank line before a key that sits two or more lines
// after the token that it links to. Blank lines at the end of a block put
// the key there. The key links to the block, or to the last comment
// between them, which the encoder drops from a marshaler's YAML. A block
// with the "+" indicator keeps those blank lines in its text, and the
// printer writes them as lines of the string. Then the blank line that
// the printer adds reads back as one more line break of the string. The
// printer writes every line break of a string in double quotes as an
// escape. So unlinkKeep leaves the links of a double-quoted string in
// place, and the printer keeps the blank line before the key. UnlinkKeep
// runs after [quoter.quote] and [commentBlocks], which can put a string
// in double quotes.
func unlinkKeep(blocks []block) {
	for _, b := range blocks {
		if b.str.Token.Type == token.DoubleQuoteType || token.LiteralBlockHeader(b.str.Value) != "|+" {
			continue
		}

		for _, tk := range b.links {
			tk.Prev = nil
		}
	}
}

// commentBlocks keeps the line comment of each string in blocks that the
// go-yaml printer writes as a literal block. It returns root, or the node
// that takes the place of root. The printer drops the line comment of
// such a string. So commentBlocks puts a literal block in place of the
// string, with the text that the printer writes for the string. The
// printer writes the comment of a literal block on the line of its
// header, after the header. The printer trims every space and line break
// from the end of the text of a literal block. So the block cannot hold
// the text of a string that keeps more than one final line break, and
// commentBlocks double-quotes such a string instead. The header line of a
// block holds one comment, so commentBlocks also double-quotes a string
// whose comment has more than one line. The printer writes the first line
// of the comment after the quotes and each later line on a line of its
// own below.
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
// block, as [quoter.unblock] describes. It quotes a string in key under
// the rules of an implicit key, which double-quote the string of a block
// whose text holds a line break. It looks through the "?" of an explicit
// key, and through the tags and anchors that a marshaler's YAML can put
// on a key. It replaces a literal block under them the same way. It
// replaces a tagged empty node as [quoter.emptyTag] describes, and a tag
// on anchors of an empty node as [quoter.anchoredEmptyTag] describes.
func (q quoter) keySafe(key ast.MapKeyNode) ast.MapKeyNode {
	switch k := key.(type) {
	case *ast.StringNode:
		q.quote(k, true)
	case *ast.LiteralNode:
		s := q.blockString(k, k.Start.Position.Column)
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
// The printer writes that null as "null", and go-yaml reads
// "!!merge &a null" as a merge key, which a decode refuses. So
// anchoredEmptyTag drops the tag and keeps the anchors, as
// [quoter.nullKey] does in block style. It moves the anchors to the
// column of the tag and links them to the token before the tag.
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
// collection. The encoder copy writes such a key, such as an array or a
// struct key, as an explicit key. The go-yaml printer writes the value of
// an explicit key on the line of the key, as in "? 1: 2". Go-yaml reads
// that line as the key 1 with the value 2. YAML 1.2 reads it as an
// explicit key that holds the mapping {1: 2}, with a null value. Go-yaml's
// parser refuses a flow collection without the "?" as an implicit key of
// a block mapping, as in "[a]: c". So implicitKey returns key when the
// node after "?" is a collection under the tags and anchors on it. Then
// [printable] puts the ":" of such a key on the line below the key.
// Otherwise, the node after "?" passed [quoter.keySafe], which quotes it
// by the rules of an implicit key, so it reads back as the same key
// without "?". Go-yaml does not read a tag on an empty node as an
// implicit key when the tag is not in [scalarTags], as in "!!map : 2". So
// the function replaces such a node as [quoter.emptyTag] does in a flow
// collection, and the printer writes the empty node as null. Go-yaml
// reads the empty node under such a tag as null too. The function moves
// the node to the column of "?".
//
// The printer writes a blank line before a key when the line of the key
// sits two or more lines after the token that the key links to. The node
// after "?" links to "?", to a comment, or to no token when keySafe built
// a string in place of a literal block. So the function puts the node on
// the line of "?" and links it to the token before "?". When "?" opens a
// sequence entry, the printer measures from the token before the "-" and
// subtracts the line breaks in the text of the key. That text runs up to
// the ":" on the next line. So the function also skips each "-" before "?"
// and puts the node on the line of the outermost "-" that it skips. The
// printer then misses a blank line after a skipped "-". So the function
// moves the node one line down when the input has such a blank line. The
// node takes the link of the outermost "-" or "?", which can follow a
// block of a marshaler's YAML. So the function adds the node to the links
// of that block, and [unlinkKeep] unlinks both.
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

	for i := range *q.blocks {
		b := &(*q.blocks)[i]
		if slices.Contains(b.links, first) {
			b.links = append(b.links, tk)
		}
	}

	for t := first; t != mark; t = t.Next {
		if t.Next.Position.Line-t.Position.Line > 1 {
			tk.Position.Line++

			break
		}
	}

	return inner
}

// aliasName is the name of an alias that is a mapping key, as
// [spaceAlias] describes. It prints as the name with a space after it,
// and it keeps the token, the value, and the comment of the name.
type aliasName struct {
	ast.Node
}

// String implements [ast.Node].
func (n aliasName) String() string {
	return n.Node.String() + " "
}

// spaceAlias puts the name of the alias in key in an [aliasName], so that
// the go-yaml printer writes a space between the alias and its ":", as in
// "*a : c". Key holds an alias when it is one, or when it is an explicit
// key in a flow collection with an alias after its "?". The alias can
// have a tag on it, as in "!!str *a : c". Only a marshaler's YAML holds
// such a key. The printer writes the ":" right after the key,
// as in "*a: c". YAML 1.2 allows ":" in an anchor name, so go-yaml and
// other YAML 1.2 parsers read "*a:" as the alias of "a:". They then do not
// find the ":" of the key.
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

	if _, spaced := alias.Value.(aliasName); !spaced {
		alias.Value = aliasName{alias.Value}
	}
}

// astMarshalers returns the go-yaml options that write each AST node as
// [printable] returns it. Without them, the encoder calls the MarshalYAML
// method of an AST node, which prints the node, and it parses that text
// again. The printer writes an alias key right before its ":", as in
// "*a: c". YAML 1.2 reads "*a:" as the alias of "a:". So the parse rejects
// the text, or it reads an explicit key "? *a: c" as the alias of "a:".
// The printer also writes the value of an explicit key on the line of the
// key, as in "? [a]: c", and the parse reads such a line as a key that
// holds the mapping {[a]: c}. It drops line breaks at the end of a literal
// or folded block, as [blockLines] describes. It writes the comment of a
// key before the ":" of the key when the value is a scalar, an alias, an
// anchor, or a tag, as in "a # c: b". It does the same for a flow or empty
// collection on the line of the key. YAML reads the ":" and the value on
// that line as comment text. The options name each type of node in
// [astNodeTypes]. The encoder calls their functions for a node in a slot
// of the type of the node and for a node inside an interface, such as an
// entry of a map[string]any.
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
			return printedYAML(n), nil
		}),
	}
}

// astMarshaler returns the function that writes the YAML of a node of
// type t, as the marshaler of [astMarshalers] for t writes it. It reports
// whether [astNodeTypes] names t.
func astMarshaler(t reflect.Type) (func(node ast.Node) []byte, bool) {
	for _, n := range astNodeTypes {
		if n.typ == t {
			return printedYAML, true
		}
	}

	return nil, false
}

// printedYAML returns the text of node as [printable] returns it, with a
// line break at its end. A block at the end of the text ends with that
// line break, as [blockLines] describes.
func printedYAML(node ast.Node) []byte {
	return []byte(printable(node).String() + "\n")
}

// blockLines is a literal or folded block that prints as a block that
// reads back as the value of the block. It keeps the token and the value
// of the block. The header line holds one comment, so a blockLines writes
// only the first comment of the comment group of the block after the
// header.
//
// The go-yaml printer trims every space and line break from the end of
// the text of a block. It keeps the chomping indicator of the header. So
// the block "|\n  x\n" at the end of a text prints as "|\n  x", which
// reads back as "x". The printer writes a line break after a block, before
// the next line. [printedYAML] and [render] end their text with one. So a
// blockLines prints the lines of the block up to its last line with
// content, and that line break ends the last line. The header takes the
// chomping indicator that fits the line breaks at the end of the value.
// Empty lines after the text write each line break past the first.
//
// The printer writes a blank line before some keys and comments that sit
// two or more lines after the block, as [blankLines] describes. That
// blank line reads back as one more line break of a block that keeps its
// empty lines. So such a block writes one empty line fewer when the
// printer writes that blank line after it. A block that does not keep its
// empty lines drops that blank line when it reads back.
//
// A value that holds only spaces and line breaks prints in double quotes.
// A block of such a value does not show its indentation. The printer can
// also write the blank line before the next key into such a block.
type blockLines struct {
	*ast.LiteralNode
	// Reports whether the printer writes a blank line after the block, as
	// [blankLines] finds.
	blank bool
}

// String implements [ast.Node].
func (n blockLines) String() string {
	value := n.Value.Value
	text := strings.TrimRight(value, "\n")
	breaks := len(value) - len(text)

	lines, ok := blockText(n.Value.GetToken().Origin, value)
	if !ok {
		return strconv.Quote(value)
	}

	chomp := ""

	switch {
	case breaks == 0:
		chomp = "-"
	case breaks > 1:
		chomp = "+"

		if n.blank {
			breaks--
		}
	}

	header := n.Start.Value[:1] + strings.Trim(n.Start.Value[1:], "+-") + chomp
	if n.Comment != nil && len(n.Comment.Comments) > 0 {
		header += " " + n.Comment.Comments[0].String()
	}

	return header + "\n" + lines + strings.Repeat("\n", max(breaks-1, 0))
}

// blockText returns the lines of origin, the text of a literal or folded
// block, up to the end of its last line with content. Value is the value
// of the block. A line with content holds a character other than a space,
// or more spaces than the indentation of the block. BlockText finds that
// indentation from the first line of origin that holds a character other
// than a space. Each line before it reads back as one line break of the
// value. So the line of the value at the same index starts with the
// content of that line, after the indentation. BlockText reports false
// for a value that holds only spaces and line breaks.
func blockText(origin, value string) (string, bool) {
	lines := strings.Split(origin, "\n")
	values := strings.Split(value, "\n")

	first := slices.IndexFunc(lines, func(l string) bool { return strings.Trim(l, " \r") != "" })
	if strings.Trim(value, " \n") == "" || first < 0 || first >= len(values) {
		return "", false
	}

	spaces := func(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }
	indent := spaces(lines[first]) - spaces(values[first])

	last := len(lines) - 1
	for last > first {
		l := strings.TrimRight(lines[last], "\r")
		if strings.Trim(l, " ") != "" || len(l) > indent {
			break
		}

		last--
	}

	return strings.Join(lines[:last+1], "\n"), true
}

// blankLines is an [ast.Visitor] that finds each token that the go-yaml
// printer writes a blank line after. The printer checks the first token
// of each key of a mapping. It also checks the token of each comment that
// it writes on a line of its own. Such a comment sits above a block
// mapping, or above or after an entry of a mapping or a block sequence.
// It writes a blank line before a checked token by the rule of
// [blankBefore]. BlankLines holds the token that the rule measures from,
// which the printer writes before that blank line. Only the nodes that
// the printer writes hold checked tokens. So the walk of a node finds the
// blank lines of that node alone, even where the source holds a key after
// the node.
type blankLines map[*token.Token]bool

// Visit implements [ast.Visitor].
func (b blankLines) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.MappingNode:
		if !n.IsFlowStyle && len(n.Values) > 0 {
			b.comments(n.Comment)
		}

	case *ast.MappingValueNode:
		if !astnode.IsNil(n.Key) {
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

// keyLine is the node of an explicit key of a block mapping, which prints
// with a line break after it, as [printable] describes. The line after
// the break starts with the spaces of indent, so the go-yaml printer
// writes the ":" of the key at the column of its "?". A block sequence or
// a block mapping also prints with a line break before it, because its
// text starts with the spaces of its column. Each entry then keeps its
// column on a line of its own. It keeps the token, the value, and the
// comment of the node.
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

// printable returns node, or a copy of node that the go-yaml printer writes
// as YAML that reads back. In the copy, each alias that is a key prints
// with a space after its name, as [spaceAlias] describes. Each implicit
// key that holds an empty node prints as [printableKey] describes, as in
// "&a null: c" and "{&a null: c}". In a flow collection, the node after
// the "?" of an explicit key prints that way too, as in "{? &a null: c}".
// Each explicit key of a block mapping prints in a [keyLine], so the ":"
// of the key starts the line below the key. A block sequence or a block
// mapping in such a key starts on the line below the "?", as in
// "? \n  - a\n: c" and "? \n  a: b\n: c". The printer writes the first
// entry of the collection after "? " and the spaces of its column, so
// that entry stands right of the later entries, as in "?   - a\n  - b".
// The printer writes the value of an explicit key on the line of the key,
// as in "? [a]: c". YAML 1.2 reads that line as a key that holds the
// mapping {[a]: c}, and a decode of niceyaml reads it that way too. A
// decode also refuses a block scalar as the value on the line of a key, as
// in "? A: |". Each literal or folded block prints in a [blockLines], so it
// reads back with the line breaks at the end of its value.
//
// Outside a flow collection, each key that holds a comment and whose
// value is not a block collection prints as a copy without the comment.
// For a scalar, an alias, an anchor, or a tag, the printer writes the
// comment before the ":", as in "a # c: b". It does the same for a flow
// or empty collection on the line of the key. YAML reads the rest of
// that line as comment text. For a flow or empty collection below the
// key, and for a mapping entry in flow style, the printer writes the
// comment after the ":". The copy drops that comment as well. A key
// above a block collection keeps its comment, because the printer
// writes that comment after the ":". In a key above a block collection,
// a comment with more than one text prints as [indentedComment] writes
// it, with each later text at the column of the first entry of the
// collection. The value of any other entry of a block mapping prints as
// [lineCommented] writes it, with each later text at the column of the
// key.
//
// The copy shares every node that does not lead to such an alias, such a
// key, or a block with node, and printable does not change node.
func printable(node ast.Node) ast.Node {
	blank := blankLines{}
	if !astnode.IsNil(node) {
		ast.Walk(blank, node)
	}

	p, _ := printableNode(node, blank, false, false)

	return p
}

// printableNode returns node, or a copy of node as [printable] returns
// it. Blank holds the tokens that the printer writes a blank line after,
// as [blankLines] finds them in the node that [printable] gets. Key
// reports whether node is a key, and flow reports whether node sits in a
// flow collection. It also reports whether it made a copy.
func printableNode(node ast.Node, blank blankLines, key, flow bool) (ast.Node, bool) {
	if astnode.IsNil(node) {
		return node, false
	}

	switch n := node.(type) {
	case *ast.LiteralNode:
		return blockLines{LiteralNode: n, blank: blank[n.Value.GetToken()]}, true

	case *ast.AliasNode:
		if _, spaced := n.Value.(aliasName); !key || n.Value == nil || spaced {
			return node, false
		}

		c := *n
		c.Value = aliasName{n.Value}

		return &c, true

	case *ast.TagNode:
		value, ok := printableNode(n.Value, blank, key, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.MappingKeyNode:
		value, ok := printableNode(n.Value, blank, key, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.AnchorNode:
		value, ok := printableNode(n.Value, blank, false, flow)
		if !ok {
			return node, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.DocumentNode:
		body, ok := printableNode(n.Body, blank, false, false)
		if !ok {
			return node, false
		}

		c := *n
		c.Body = body

		return &c, true

	case *ast.MappingValueNode:
		return printableEntry(n, blank, flow)

	case *ast.MappingNode:
		var values []*ast.MappingValueNode

		for i, mv := range n.Values {
			entry, ok := printableEntry(mv, blank, flow || n.IsFlowStyle)
			if !ok {
				continue
			}

			if values == nil {
				values = slices.Clone(n.Values)
			}

			values[i] = entry
		}

		if values == nil {
			return node, false
		}

		c := *n
		c.Values = values

		return &c, true

	case *ast.SequenceNode:
		var values []ast.Node

		for i, v := range n.Values {
			value, ok := printableNode(v, blank, false, flow || n.IsFlowStyle)
			if !ok {
				continue
			}

			if values == nil {
				values = slices.Clone(n.Values)
			}

			values[i] = value
		}

		if values == nil {
			return node, false
		}

		c := *n
		c.Values = values

		return &c, true
	}

	return node, false
}

// printableEntry returns mv, or a copy of mv with its key and its value
// as [printable] returns them. Blank holds the tokens that the printer
// writes a blank line after, as [printableNode] describes. Flow reports
// whether mv sits in a flow collection. It also reports whether it made a
// copy.
func printableEntry(mv *ast.MappingValueNode, blank blankLines, flow bool) (*ast.MappingValueNode, bool) {
	if mv == nil {
		return nil, false
	}

	flow = flow || mv.IsFlowStyle
	key, keyCopied := printableNode(mv.Key, blank, true, flow)
	value, valueCopied := printableNode(mv.Value, blank, false, flow)

	k, ok := key.(ast.MapKeyNode)
	if !ok {
		return mv, false
	}

	if explicit, ok := k.(*ast.MappingKeyNode); !ok {
		if c, ok := printableKey(k, false); ok {
			k, keyCopied = c, true
		}
	} else if inner, ok := explicit.Value.(ast.MapKeyNode); ok && flow && !astnode.IsNil(inner) {
		// In a flow collection, the printer writes the ":" right after
		// the node of an explicit key, as in "{? &a: c}".
		if c, ok := printableKey(inner, false); ok {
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

	// The printer writes each text of a comment after the first at the
	// first column of a line of its own, or at the column that a block
	// sequence around the entry gives that line. The copies start each
	// such line at the column of the key, or at that of the first entry
	// of a block collection below the key.
	switch {
	case flow:
	case blockCollection(value):
		if comment := indentedComment(k.GetComment(), blockColumn(value)); comment != nil {
			if c, ok := recommended(k, comment); ok {
				k, keyCopied = c, true
			}
		}

	default:
		if k.GetComment() != nil {
			if c, ok := recommended(k, nil); ok {
				k, keyCopied = c, true
			}
		}

		if c, ok := lineCommented(value, k.GetToken().Position.Column-1); ok {
			value, valueCopied = c, true
		}
	}

	if !keyCopied && !valueCopied {
		return mv, false
	}

	c := *mv
	c.Key = k
	c.Value = value

	return &c, true
}

// lineCommented returns a copy of node whose line comment writes each
// text after the first at indent, as [indentedComment] describes, and
// true. Node is the value of a block mapping entry that the printer
// writes on the line of its key, and indent is the column of that key.
// A decode reads each comment line at the column of the key as a head
// comment of the next key or as a foot comment of the entry. So the
// comment lines that follow the entry keep their paths, which they do
// not at the first column. The copy also holds a copy of each anchor,
// tag, and alias above the node that holds the comment. LineCommented
// returns node and false when the comment of node has fewer than two
// texts, and for a literal or folded block, which writes only the first
// text after its header.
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
// returns nil for a comment with fewer than two texts. The printer
// writes the comment of a scalar, a flow collection, or the key of a
// block collection on the line of the node, and each text after the
// first at the first column of a line of its own. A comment of the
// copy is the first text, and that text holds a line break, the spaces,
// and a "#" before each later text.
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
// YAML that reads back. Key is an implicit key, or the node after the "?"
// of an explicit key in a flow collection. The printer writes an empty
// node as nothing, and it writes the ":" right after an anchor on that
// node. YAML 1.2 reads "&a: c" as the anchor "a:" on the scalar c, and it
// reads "{&a: c}" as that anchor on the key c. Outside a flow collection,
// go-yaml also refuses an empty key under the tag of a collection or
// under a custom tag. So in the copy, the empty node prints as null, and
// a tag outside [scalarTags] on the empty node is gone, as [quoter.nullKey]
// and [quoter.emptyTag] write such a key. The node under the tag takes
// the column of the tag and the token before it.
//
// Scalar reports whether key stands under a tag in [scalarTags]. Under
// such a tag, go-yaml reads null as another value than the empty node,
// such as the string "null" under "!!str". So the empty node there keeps
// its form. An empty plain string prints in double quotes. The parse gives
// one to a key under "!!str", as in "!!str &a : c". PrintableKey returns
// key and false when key holds no such node.
func printableKey(key ast.MapKeyNode, scalar bool) (ast.MapKeyNode, bool) {
	switch n := key.(type) {
	case *ast.TagNode:
		value, ok := n.Value.(ast.MapKeyNode)
		if !ok {
			return key, false
		}

		null, empty := unanchor(value).(*ast.NullNode)
		if empty && null.Token.Type == token.ImplicitNullType &&
			!scalarTags[yamlscan.CoreTag(n.Start.Value)] {
			c, _ := printableKey(value, false)

			return movedKey(c, n.Start), true
		}

		c, ok := printableKey(value, true)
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

		c, ok := printableKey(value, scalar)
		if !ok {
			return key, false
		}

		anchor := *n
		anchor.Value = c

		return &anchor, true

	case *ast.NullNode:
		if scalar || n.Token.Type != token.ImplicitNullType {
			return key, false
		}

		tk := *n.Token
		tk.Type = token.NullType

		c := *n
		c.Token = &tk

		return &c, true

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

// movedKey returns key, a copy that [printableKey] made of the node under
// tag, with a copy of its token at the column of tag. The token of the
// copy links to the token before tag. Key is an anchor or a null.
func movedKey(key ast.MapKeyNode, tag *token.Token) ast.MapKeyNode {
	tk := *key.GetToken()
	pos := *tk.Position
	pos.Column = tag.Position.Column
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
// block mapping or a block sequence with entries, or a mapping entry
// that is not in flow style. The printer writes the comment of the key
// of such a node after the ":" of the key. It writes the comment before
// the ":" for a scalar, an alias, an anchor, or a tag, and for a flow or
// empty collection on the line of the key. For a flow or empty collection
// below the key, and for a mapping entry in flow style, it writes the
// comment after the ":". [printable] drops that comment as well. The
// encoder drops the comments of an AST node when it reads the node back,
// so the output stays the same. The node of an explicit key that the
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
// struct that embeds a [*ast.BaseNode]. Each go-yaml node embeds that
// pointer, and the SetComment method of a node writes the comment to it.
// So a plain copy of node shares the comment with node.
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
	if !ok || base == nil {
		return node, false
	}

	b := *base
	b.Comment = comment
	field.Set(reflect.ValueOf(&b))

	copied, ok := reflect.TypeAssert[T](c)
	if !ok {
		return node, false
	}

	return copied, true
}

// anchoredNull marks the empty node under the anchors of value as null,
// where value is the value of an explicit key in a block mapping. The
// go-yaml printer writes an implicit null as nothing, as in
// "? [a]\n: &x\nb: c". Go-yaml's parser nests the lines after such an
// anchor in the empty value, so a decode refuses that text. The printer
// then writes "? [a]\n: &x null\nb: c", which reads back as the same
// value. AnchoredNull leaves value alone when no anchor stands on it.
func anchoredNull(value ast.Node) {
	if _, ok := value.(*ast.AnchorNode); !ok {
		return
	}

	if null, ok := unanchor(value).(*ast.NullNode); ok && null.Token.Type == token.ImplicitNullType {
		null.Token.Type = token.NullType
	}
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
	if n.Token.Type == token.SingleQuoteType && strings.ContainsAny(n.Value, "\n\r") {
		// Only a marshaler's YAML holds a single-quoted string, and the
		// go-yaml printer writes its line breaks as is. YAML folds a line
		// break in single quotes, so a single one reads back as a space.
		n.Token.Type = token.DoubleQuoteType
	}

	if unprintable(n.Value) {
		// YAML does not allow such a character in a text, and the go-yaml
		// printer writes the characters of a string as they are in every
		// other form. In double quotes, it writes the escapes of Go, and
		// YAML reads each of those as the character.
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
		// The go-yaml printer writes a string with a line break as a
		// literal block, which cannot be an implicit key or sit in a
		// flow collection. The printer indents the block from the
		// position of the string. The encoder builds a string at the
		// position it writes it, with its value as its origin. So does
		// [quoter.unblock] for a block from a marshaler's YAML. A plain
		// string from a marshaler's YAML keeps its position in that
		// YAML, and its origin differs from its value, since only a
		// blank line puts a line break in a plain value.
		safe = !key && !q.flow && n.Token.Origin == n.Value && literalSafe(n.Value)
	default:
		// The go-yaml encoder types the token of a string by its text,
		// so a type other than string marks a keyword such as ".inf" or
		// ".nan", which reads back as a float. Go-yaml types some texts
		// as strings that YAML 1.2 reads as other values, such as 1e3. In
		// a marshaler's YAML, the go-yaml parser gives the string type to
		// the plain scalar after a custom tag, whatever its text, and that
		// scalar stays as the marshaler wrote it.
		safe = n.Token.Type == token.StringType && (q.tagged || !coreScalar.MatchString(n.Value)) &&
			plainSafe(n.Value, key, q.flow)
	}

	if !safe {
		n.Token.Type = token.DoubleQuoteType
	}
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
// U+0085. A string that is not UTF-8 does not count. The encoder refuses
// a string value that is not UTF-8 through [utf8Finder], and a comment
// text that is not UTF-8 through [parseComments].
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
	// AstNodeTypes holds each type of AST node that can hold a mapping or
	// a literal or folded block.
	astNodeTypes = []astNodeType{
		newASTNodeType[*ast.DocumentNode](),
		newASTNodeType[*ast.MappingNode](),
		newASTNodeType[*ast.MappingValueNode](),
		newASTNodeType[*ast.MappingKeyNode](),
		newASTNodeType[*ast.SequenceNode](),
		newASTNodeType[*ast.AnchorNode](),
		newASTNodeType[*ast.TagNode](),
		newASTNodeType[*ast.LiteralNode](),
	}

	// CoreScalar matches the plain scalars that the core schema of YAML 1.2
	// reads as a null, a bool, an int, or a float, as its section 10.3.2 lists
	// them. A string of such a text reads as another value when it stays
	// plain.
	coreScalar = regexp.MustCompile(`^(?:null|Null|NULL|~|true|True|TRUE|false|False|FALSE|` +
		`[-+]?[0-9]+|0o[0-7]+|0x[0-9a-fA-F]+|[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?|` +
		`[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)

	// ScalarTags holds the tags of the scalar types of YAML. In a flow
	// collection, [quoter.Visit] writes an empty node under such a tag as an
	// empty quoted string. The decoder reads that string as it reads the
	// empty node, except under "!!binary", "!!int", "!!float",
	// "!!timestamp", and "!!bool". It rejects an empty node under each of
	// these tags. Under "!!binary", it reads the string as empty bytes, so
	// the quoter writes that string in block style as well. Under
	// "!!int", "!!float", "!!timestamp", and "!!bool", it rejects the
	// string too, so [Encoder.Encode] refuses an empty node under those
	// tags before the quoter runs. A verbatim core tag, such as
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
		// A plain scalar never starts with a quote, so go-yaml has
		// already quoted s.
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
		// flow mapping as the end of the key, so it refuses "{a:b: c}" and
		// "{b:: c}". A marshaler's YAML can hold such a key in a single
		// pair of a flow sequence, as in "[b::]", and the go-yaml printer
		// writes that pair as a flow mapping.
		return false
	case s[0] == '?' || s[0] == '-':
		// A leading "?" or "-" is an indicator before the end, a space,
		// or a NUL byte, which the go-yaml parser reads as a space.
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
	// content, so that line cannot start with a space. The go-yaml
	// parser also misreads or rejects many blocks whose first line with
	// content starts with a tab. A block of line breaks alone has no
	// line with content. From such a block, the parser reads "\n" back
	// as "", and it rejects any run of line breaks that another sequence
	// entry follows.
	body := strings.TrimLeft(s, "\n")
	if body == "" || body[0] == ' ' || body[0] == '\t' {
		return false
	}

	// The go-yaml parser and printer can lose spaces at the end of the
	// last line of a block, so s cannot end in a space, or in a space and
	// one line break. The parser drops those spaces when s has no final
	// line break, and the printer trims as many spaces as the block
	// indent from the end of the block. Other spaces and tabs at the end
	// of a line read back as written.
	return !strings.HasSuffix(strings.TrimSuffix(s, "\n"), " ")
}
