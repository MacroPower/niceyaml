package yamlparse

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"github.com/goccy/go-yaml/token"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

type Mode uint

const (
	ParseComments Mode = 1 << iota // parse comments and add them to AST
)

// ParseBytes parse from byte slice, and returns ast.File
func ParseBytes(bytes []byte, mode Mode, opts ...Option) (*ast.File, error) {
	// niceyaml: the lexer keeps a ":" that a "," or a "]" follows in the
	// plain scalar of an explicit key of a flow sequence, as in "[? a:]".
	// cutKeyColons makes that ":" an indicator, as YAML reads it.
	// niceyaml: the lexer reads a "?" before a line break as a plain
	// scalar. tokenize makes that "?" an indicator, as YAML reads it.
	// niceyaml: the lexer folds the next line into the plain value of an
	// implicit key of only anchors and tags, as in "&x : a\nb: 1".
	// tokenize ends that value where YAML ends it.
	// niceyaml: the lexer folds the next line into the plain value of an
	// alias key too, as in "- *x : a\n  b: 1".
	// tokenize ends that value as well.
	// niceyaml: the lexer writes the line break that ends a tag into the
	// Origin of the tag and into the Origin of the token after it.
	// dropTagBreaks leaves it out of the tag.
	// niceyaml: the lexer folds the next line into the plain value of an
	// empty key, as in ": a\nb: 1". tokenize ends that value where YAML
	// ends it.
	// niceyaml: the lexer counts the CRLF that ends a comment as two line
	// breaks, and it writes the "\n" into the Origin of the next token.
	// tokenize counts that CRLF once, and it keeps it in the comment.
	// niceyaml: the lexer can skip the text after a double-quoted scalar
	// with a tab, such as the "," of "[\"t\tb\", c]". tokenize reads that
	// text.
	// niceyaml: the lexer leaves the "#" of each comment out of the
	// offsets of the later tokens. tokenize counts it.
	// niceyaml: the lexer counts each CRLF in a quoted scalar as two line
	// breaks. tokenize counts that CRLF once.
	// niceyaml: the lexer reads a "<<" after a merge tag as a plain scalar
	// unless a ":" follows it on its line, as in "? !!merge <<\n: x".
	// tokenize makes that "<<" a merge key.
	// niceyaml: the lexer counts one rune fewer than each tag holds in
	// the offsets and the columns of the later tokens. tokenize counts
	// each tag in full.
	// niceyaml: the lexer leaves the indicator of a block scalar header
	// out of the offsets of the later tokens, and it counts the header
	// twice before a comment on its line. It places the text of a block
	// scalar by the runes of its value. tokenize counts the runes of the
	// source.
	// niceyaml: the lexer numbers the column of the text of a block
	// scalar by a search for its value. It numbers the line back from the
	// end of the scalar. tokenize places the text at its first rune that
	// is not a blank or a line break.
	// niceyaml: the lexer drops each tab inside the text of a plain scalar
	// from its value, as in "k: a\tb". tokenize keeps those tabs.
	// niceyaml: the lexer skips the column of a tab before a token past
	// the column of the last key before it, but it counts the tab in the
	// offset. tokenize counts each such tab as a column.
	// niceyaml: the lexer skips the column of a tab inside the text of a
	// plain scalar past the column of the last key before it, but it
	// counts the tab in the offset and the indent. tokenize counts each
	// such tab as a column.
	// niceyaml: the lexer counts the spaces between the text of a plain
	// scalar and a line break in its column and its offset, as in
	// "k: a \nz: 1". tokenize places the scalar at its first rune.
	// niceyaml: the lexer reads a tab after the name of an anchor, and
	// the text after the tab, into the name, as in "&a\tb c". tokenize
	// ends the name at the tab.
	// niceyaml: the lexer reads a tab after the name of an alias, and the
	// text after the tab, into the name, as in "*a\t: c". tokenize ends
	// the name at the tab.
	// niceyaml: the lexer refuses a space and a tab between the name of an
	// anchor or an alias and a ":", as in "&a \t: c". tokenize reads them.
	// niceyaml: the lexer reads a tab after a tag, and the text after the
	// tab, into the tag, as in "!t\tk: c". tokenize ends the tag at the tab.
	src := string(bytes)
	tokens := cutKeyColons(dropTagBreaks(tokenize(src)))
	f, err := parseTokens(tokens, mode, opts)
	if err != nil {
		// niceyaml: the lexer leaves the blanks and the line breaks before
		// a "?" out of its Origin, so the snippet of the error shows the
		// "?" on the line above. keepIndicatorIndents puts them back.
		// niceyaml: the lexer leaves them out of the Origin of a ":" as
		// well, as in "{a: 1,\n  : b}". keepIndicatorIndents puts them
		// back in front of each ":" too.
		// niceyaml: the parser inserts some implicit nulls without a Prev,
		// so the snippet of the error starts at such a null. tokens tell
		// keepIndicatorIndents the token before each.
		keepIndicatorIndents(src, tokens, err)
		return nil, err
	}
	return f, nil
}

// Parse parse from token instances, and returns ast.File
func Parse(tokens token.Tokens, mode Mode, opts ...Option) (*ast.File, error) {
	// niceyaml: the first token of internal/yamlscan that holds text takes
	// the blank lines above it, and such a line can hold a tab, as in
	// "\t\na\n: 1". The snippet of the error shows that tab line with
	// the number of the line of the token. bareBlankLines gives the error
	// clones of the tokens without the tabs of those lines.
	f, err := parseTokens(tokens, mode, opts)
	if err != nil {
		bareBlankLines(err)
		return nil, err
	}
	return f, nil
}

// niceyaml: parseTokens holds the body of go-yaml's Parse, which
// ParseBytes calls before it fixes the tokens of an error.
func parseTokens(tokens token.Tokens, mode Mode, opts []Option) (*ast.File, error) {
	if tk := tokens.InvalidToken(); tk != nil {
		return nil, errors.ErrSyntax(tk.Error, tk)
	}
	p, err := newParser(tokens, mode, opts)
	if err != nil {
		return nil, err
	}
	f, err := p.parse(newContext())
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Parse parse from filename, and returns ast.File
func ParseFile(filename string, mode Mode, opts ...Option) (*ast.File, error) {
	file, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	f, err := ParseBytes(file, mode, opts...)
	if err != nil {
		return nil, err
	}
	f.Name = filename
	return f, nil
}

type YAMLVersion string

const (
	YAML10 YAMLVersion = "1.0"
	YAML11 YAMLVersion = "1.1"
	YAML12 YAMLVersion = "1.2"
	YAML13 YAMLVersion = "1.3"
)

var yamlVersionMap = map[string]YAMLVersion{
	"1.0": YAML10,
	"1.1": YAML11,
	"1.2": YAML12,
	"1.3": YAML13,
}

type parser struct {
	tokens                []*Token
	pathMap               map[dupKey]ast.Node
	yamlVersion           YAMLVersion
	allowDuplicateMapKey  bool
	secondaryTagDirective *ast.DirectiveNode
	// tagHandles records the handle of each %TAG directive since the
	// last "..." marker.
	tagHandles map[string]struct{}
	// tagDirectives maps the handle of each %TAG directive other than
	// "!!" to the directive, for the next document that is not a
	// directive.
	tagDirectives map[string]*ast.DirectiveNode
	// anyTagHandle makes parseTag read a tag whose named handle no %TAG
	// directive of the document declares.
	anyTagHandle bool
}

func newParser(tokens token.Tokens, mode Mode, opts []Option) (*parser, error) {
	filteredTokens := []*token.Token{}
	if mode&ParseComments != 0 {
		filteredTokens = tokens
	} else {
		for _, tk := range tokens {
			if tk.Type == token.CommentType {
				continue
			}
			// keep prev/next reference between tokens containing comments
			// https://github.com/goccy/go-yaml/issues/254
			filteredTokens = append(filteredTokens, tk)
		}
	}
	tks, err := CreateGroupedTokens(token.Tokens(filteredTokens))
	if err != nil {
		return nil, err
	}
	p := &parser{
		tokens:  tks,
		pathMap: make(map[dupKey]ast.Node),
	}
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

func (p *parser) parse(ctx *context) (*ast.File, error) {
	file := &ast.File{Docs: []*ast.DocumentNode{}}
	for _, token := range p.tokens {
		doc, err := p.parseDocument(ctx, token.Group)
		if err != nil {
			return nil, err
		}
		file.Docs = append(file.Docs, doc)
		if _, ok := doc.Body.(*ast.DirectiveNode); !ok {
			// %TAG !! tag:a,2000:
			// ---
			// a
			// ---
			// !!int 3 <=
			//
			// A %TAG directive governs only the document after it. The
			// copy reads each directive as a document of its own. So the
			// "!!" prefix ends after the first document that is not a
			// directive, also an empty one. The same holds for every
			// other handle.
			p.secondaryTagDirective = nil
			p.tagDirectives = nil
		}
	}
	return file, nil
}

func (p *parser) parseDocument(ctx *context, docGroup *TokenGroup) (*ast.DocumentNode, error) {
	if len(docGroup.Tokens) == 0 {
		return ast.Document(docGroup.RawToken(), nil), nil
	}

	p.pathMap = make(map[dupKey]ast.Node)

	var (
		tokens = docGroup.Tokens
		start  *token.Token
		end    *token.Token
	)
	if docGroup.First().Type() == token.DocumentHeaderType {
		start = docGroup.First().RawToken()
		tokens = tokens[1:]
	}
	if docGroup.Last().Type() == token.DocumentEndType {
		end = docGroup.Last().RawToken()
		tokens = tokens[:len(tokens)-1]
		defer func() {
			// clear yaml version value if DocumentEnd token (...) is specified.
			p.yamlVersion = ""
			// The next document can repeat a handle of this one.
			p.tagHandles = nil
		}()
	}

	if len(tokens) == 0 {
		return ast.Document(docGroup.RawToken(), nil), nil
	}

	body, comment, err := p.parseDocumentBody(ctx.withGroup(&TokenGroup{
		Type:   TokenGroupDocumentBody,
		Tokens: tokens,
	}))
	if err != nil {
		return nil, err
	}
	// niceyaml: go-yaml writes the comment group of a scalar after the
	// scalar, and a block sequence cuts the indent of its item off each
	// later line of that group.
	moveValueComments(body)
	node := ast.Document(start, body)
	node.End = end
	node.Comment = comment
	return node, nil
}

// parseDocumentBody parses the root node of a document, and the comment
// lines after it. It returns the comment lines that no node of the root
// takes, which go to the document node.
func (p *parser) parseDocumentBody(ctx *context) (ast.Node, *ast.CommentGroupNode, error) {
	node, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, nil, err
	}
	var comment *ast.CommentGroupNode
	if cm := p.parseHeadComment(ctx); cm != nil {
		// a
		// # c <=
		//
		// !!str
		// # c <=
		//
		// [a]
		// # c <=
		//
		// %YAML 1.2
		// # c <=
		// ---
		//
		// The comment lines after the root close the document. A block
		// collection at the root takes them before this point, at any
		// column. A flow collection at the root takes them as its foot
		// comment, also under an anchor or a tag. A directive takes them
		// after its head comment. Any other root, such as a scalar, gives
		// them to the document node.
		if directive, ok := node.(*ast.DirectiveNode); ok {
			// The lines go after the comments that the directive holds,
			// such as its head comment. The directive takes the joined
			// group itself, because setHeadComment merges a head comment
			// of the directive into a group that already holds it.
			cm = joinComments(directive.GetComment(), cm)
			cm.SetPath(directive.GetPath())
			if err := directive.SetComment(cm); err != nil {
				return nil, nil, err
			}
		} else if !setRootFlowFootComment(node, cm) {
			comment = cm
		}
	}
	if ctx.next() {
		return nil, nil, errors.ErrSyntax("value is not allowed in this context", ctx.currentToken().RawToken())
	}
	return node, comment, nil
}

// setRootFlowFootComment gives cm to the flow collection at the root,
// under any anchor or tag, as its foot comment. It reports whether it
// found a flow collection. When the collection holds a foot comment, the
// line comment after its last ",", the comments of cm join that comment
// at its path.
func setRootFlowFootComment(node ast.Node, cm *ast.CommentGroupNode) bool {
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		case *ast.MappingNode:
			if !n.IsFlowStyle {
				return false
			}
			if n.FootComment != nil {
				n.FootComment.Comments = append(n.FootComment.Comments, cm.Comments...)
				return true
			}
			cm.SetPath(n.GetPath())
			n.FootComment = cm
			return true
		case *ast.SequenceNode:
			if !n.IsFlowStyle {
				return false
			}
			if n.FootComment != nil {
				n.FootComment.Comments = append(n.FootComment.Comments, cm.Comments...)
				return true
			}
			// The foot comment of a sequence takes the path of its last
			// value, as parseSequence gives it.
			if len(n.Values) != 0 {
				cm.SetPath(n.Values[len(n.Values)-1].GetPath())
			} else {
				cm.SetPath(n.GetPath())
			}
			n.FootComment = cm
			return true
		default:
			return false
		}
	}
}

// joinComments returns one comment group of the comments of a and then
// those of b. Either can be nil.
func joinComments(a, b *ast.CommentGroupNode) *ast.CommentGroupNode {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	tks := make([]*token.Token, 0, len(a.Comments)+len(b.Comments))
	for _, c := range a.Comments {
		tks = append(tks, c.Token)
	}
	for _, c := range b.Comments {
		tks = append(tks, c.Token)
	}
	return ast.CommentGroup(tks)
}

func (p *parser) parseToken(ctx *context, tk *Token) (ast.Node, error) {
	if p.isBlockCollectionKey(ctx, tk) {
		// ? [a] <=
		// : b
		return p.parseMap(ctx)
	}
	switch tk.GroupType() {
	case TokenGroupMapKey, TokenGroupMapKeyValue:
		return p.parseMap(ctx)
	case TokenGroupDirective:
		node, err := p.parseDirective(ctx.withGroup(tk.Group), tk.Group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	case TokenGroupDirectiveName:
		node, err := p.parseDirectiveName(ctx.withGroup(tk.Group))
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	case TokenGroupAnchor:
		node, err := p.parseAnchor(ctx.withGroup(tk.Group), tk.Group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	case TokenGroupAnchorName:
		anchor, err := p.parseAnchorName(ctx.withGroup(tk.Group))
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		if ctx.isTokenNotFound() {
			return nil, errors.ErrSyntax("could not find anchor value", tk.RawToken())
		}
		if err := explicitKeyAfterProperties(ctx, tk, "anchor"); err != nil {
			// a: &x ? b <=
			// - &x ? b <=
			// [&x ? a : b] <=
			return nil, err
		}
		if endsBlockKeyProperties(ctx, ctx.tokenRef.idx) {
			// !t &x : b <=
			//
			// The anchor of an implicit key of a block mapping has no
			// content before the ":", so it holds a null.
			anchor.Value, err = newNullNode(ctx, ctx.createImplicitNullToken(tk))
			if err != nil {
				return nil, err
			}
			return anchor, nil
		}
		if endsEmptyFlowNode(ctx) {
			// [&x] <=
			// {a: &x, b: c} <=
			value, err := p.parseEmptyFlowNode(ctx, tk)
			if err != nil {
				return nil, err
			}
			anchor.Value = value
			moveAnchorNameComment(ctx, anchor)
			return anchor, nil
		}
		value, err := p.parseToken(ctx, ctx.currentToken())
		if err != nil {
			return nil, err
		}
		if second := anchorBelowTags(value); second != nil {
			// a: &x !t
			//   &y b <=
			// [&x !t &y] <=
			//
			// niceyaml: a node holds one anchor at most, also with a
			// tag between the two anchors.
			return nil, errors.ErrSyntax("anchors cannot be used consecutively", second.GetToken())
		}
		if _, ok := value.(*ast.AliasNode); ok {
			// [&x
			//  *y] <=
			//
			// An alias cannot carry an anchor. On one line, the anchor
			// groups with the alias token, and parseScalarValue refuses
			// that token with this message.
			return nil, errors.ErrSyntax("unexpected scalar value type", value.GetToken())
		}
		anchor.Value = value
		moveAnchorNameComment(ctx, anchor)
		return anchor, nil
	case TokenGroupAlias:
		node, err := p.parseAlias(ctx.withGroup(tk.Group))
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	case TokenGroupLiteral, TokenGroupFolded:
		node, err := p.parseLiteral(ctx.withGroup(tk.Group))
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	case TokenGroupScalarTag:
		node, err := p.parseTag(ctx.withGroup(tk.Group))
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return node, nil
	}
	switch tk.Type() {
	case token.CommentType:
		return p.parseComment(ctx)
	case token.TagType:
		return p.parseTag(ctx)
	case token.MappingStartType:
		return p.parseFlowMap(ctx.withFlow(true))
	case token.SequenceStartType:
		return p.parseFlowSequence(ctx.withFlowSequence())
	case token.SequenceEntryType:
		return p.parseSequence(ctx)
	case token.SequenceEndType:
		// SequenceEndType is always validated in parseFlowSequence.
		// Therefore, if this is found in other cases, it is treated as a syntax error.
		return nil, errors.ErrSyntax("could not find '[' character corresponding to ']'", tk.RawToken())
	case token.MappingEndType:
		// MappingEndType is always validated in parseFlowMap.
		// Therefore, if this is found in other cases, it is treated as a syntax error.
		return nil, errors.ErrSyntax("could not find '{' character corresponding to '}'", tk.RawToken())
	case token.MappingValueType:
		if isEmptyBlockKey(ctx, tk) && !ctx.implicitKey {
			// : b <=
			// - : b <=
			//
			// The ":" starts a block mapping whose first key is empty.
			// The ":" of an implicit key that holds only properties
			// keeps go-yaml's refusal, as in "key: !!map & # c\n  a: b".
			return p.parseMap(ctx)
		}
		return nil, errors.ErrSyntax("found an invalid key for this map", tk.RawToken())
	}
	node, err := p.parseScalarValue(ctx, tk)
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	return node, nil
}

func (p *parser) parseScalarValue(ctx *context, tk *Token) (ast.ScalarNode, error) {
	if tk.Group != nil {
		switch tk.GroupType() {
		case TokenGroupAnchor:
			return p.parseAnchor(ctx.withGroup(tk.Group), tk.Group)
		case TokenGroupAnchorName:
			anchor, err := p.parseAnchorName(ctx.withGroup(tk.Group))
			if err != nil {
				return nil, err
			}
			ctx.goNext()
			if ctx.isTokenNotFound() {
				return nil, errors.ErrSyntax("could not find anchor value", tk.RawToken())
			}
			if err := explicitKeyAfterProperties(ctx, tk, "anchor"); err != nil {
				// a: !!str &x ? b <=
				// [!!str &x ? a : b] <=
				//
				// The anchor follows a scalar tag, so parseToken does
				// not see it.
				return nil, err
			}
			if endsBlockKeyProperties(ctx, ctx.tokenRef.idx) {
				// &x : b <=
				//
				// The anchor of an implicit key of a block mapping has
				// no content before the ":", so it holds a null.
				anchor.Value, err = newNullNode(ctx, ctx.createImplicitNullToken(tk))
				if err != nil {
					return nil, err
				}
				return anchor, nil
			}
			value, err := p.parseToken(ctx, ctx.currentToken())
			if err != nil {
				return nil, err
			}
			if second := anchorBelowTags(value); second != nil {
				// &x !t &y : b <=
				//
				// niceyaml: a node holds one anchor at most, also with
				// a tag between the two anchors.
				return nil, errors.ErrSyntax("anchors cannot be used consecutively", second.GetToken())
			}
			if _, ok := value.(*ast.AliasNode); ok {
				// a: !!str &x
				//   *y <=
				//
				// An alias cannot carry an anchor. The anchor follows a
				// scalar tag, so parseToken does not see it.
				return nil, errors.ErrSyntax("unexpected scalar value type", value.GetToken())
			}
			anchor.Value = value
			moveAnchorNameComment(ctx, anchor)
			return anchor, nil
		case TokenGroupAlias:
			return p.parseAlias(ctx.withGroup(tk.Group))
		case TokenGroupLiteral, TokenGroupFolded:
			return p.parseLiteral(ctx.withGroup(tk.Group))
		case TokenGroupScalarTag:
			return p.parseTag(ctx.withGroup(tk.Group))
		default:
			return nil, errors.ErrSyntax("unexpected scalar value", tk.RawToken())
		}
	}
	switch tk.Type() {
	case token.MergeKeyType:
		return newMergeKeyNode(ctx, tk)
	case token.NullType, token.ImplicitNullType:
		return newNullNode(ctx, tk)
	case token.BoolType:
		return newBoolNode(ctx, tk)
	case token.IntegerType, token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType:
		return newIntegerNode(ctx, tk)
	case token.FloatType:
		return newFloatNode(ctx, tk)
	case token.InfinityType:
		return newInfinityNode(ctx, tk)
	case token.NanType:
		return newNanNode(ctx, tk)
	case token.StringType, token.SingleQuoteType, token.DoubleQuoteType:
		return newStringNode(ctx, tk)
	case token.TagType:
		// this case applies when it is a scalar tag and its value does not exist.
		// Examples of cases where the value does not exist include cases like `key: !!str,` or `!!str : value`.
		return p.parseScalarTag(ctx)
	}
	return nil, errors.ErrSyntax("unexpected scalar value type", tk.RawToken())
}

func (p *parser) parseFlowMap(ctx *context) (*ast.MappingNode, error) {
	node, err := newMappingNode(ctx, ctx.currentToken(), true)
	if err != nil {
		return nil, err
	}
	ctx.goNext() // skip MappingStart token

	isFirst := true
	// niceyaml: comment lines can stand before and after each "," and
	// before the "}", as in "{a: 1\n# c\n, b: 2}" and "{a: 1,\n# c\n}".
	// The entry after them takes them as its head comment, and the
	// mapping takes those before the "}" as its foot comment. Go-yaml
	// refuses them. before and after hold the lines before and after the
	// "," of the entry that the loop reads.
	var before, after []*token.Token
	addValue := func(value *ast.MappingValueNode) error {
		node.Values = append(node.Values, value)
		return addEntryComments(before, after, value)
	}
	for ctx.next() {
		before = p.parseFlowComments(ctx)
		tk := ctx.currentToken()
		if tk.Type() == token.MappingEndType {
			node.End = tk.RawToken()
			node.FootComment = flowFootComment(mapFootPath(node), before, nil, nil)
			break
		}

		var entryTk *Token
		if tk.Type() == token.CollectEntryType {
			if isFirst {
				// niceyaml: a flow mapping holds an entry before its first
				// ",", so the parse refuses "{, a: 1}" and "{,}".
				return nil, errors.ErrSyntax("expected map entry, but found ','", tk.RawToken())
			}
			entryTk = tk
			ctx.goNext()
			after = p.parseFlowComments(ctx)
		} else if !isFirst {
			return nil, errors.ErrSyntax("',' or '}' must be specified", tk.RawToken())
		} else {
			after = nil
		}

		if tk := ctx.currentToken(); tk.Type() == token.MappingEndType {
			// this case is here: "{ elem, }".
			// In this case, ignore the last element and break mapping parsing.
			node.End = tk.RawToken()
			// niceyaml: a line comment after the last "," is the foot
			// comment of the mapping, as in "{a: 1, # c\n}", with the
			// comment lines around the ",". It takes the path of the last
			// value, as the foot comment of a block mapping does. Go-yaml
			// drops it.
			node.FootComment = flowFootComment(mapFootPath(node), before, entryTk, after)
			break
		}

		mapKeyTk := ctx.currentToken()
		if mapKeyTk.GroupType() == TokenGroupNone && mapKeyTk.Type() == token.MappingValueType {
			// {: b} <=
			// {a: b, : c} <=
			//
			// The key of the pair is empty.
			value, err := p.parseEmptyKeyValue(ctx, entryTk)
			if err != nil {
				return nil, err
			}
			if err := addValue(value); err != nil {
				return nil, err
			}
			isFirst = false
			continue
		}
		if p.isFlowCollectionKey(mapKeyTk) {
			value, err := p.parseFlowCollectionKeyValue(ctx, entryTk)
			if err != nil {
				return nil, err
			}
			if err := addValue(value); err != nil {
				return nil, err
			}
			isFirst = false
			continue
		}
		if propsTk, endTk := propertiesKey(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx); propsTk != nil {
			// {!t : a} <=
			// {a: b, &x !!int : c} <=
			// {&x , a: b} <=
			// {!t &x} <=
			//
			// The key reads as its explicit form, as "{? !t : a}" and
			// "{? &x , a: b}" read. It can stand on a line above its ":",
			// as in "{!t\n: a}". A key without a ":" takes a null value.
			var (
				value *ast.MappingValueNode
				err   error
			)
			if endTk.Type() == token.MappingValueType {
				value, err = p.parsePropertiesKeyValue(ctx, ctx.withFlowMapKey(), entryTk)
			} else {
				value, err = p.parseColonlessPropertiesKey(ctx, propsTk, entryTk)
			}
			if err != nil {
				return nil, err
			}
			if err := addValue(value); err != nil {
				return nil, err
			}
			isFirst = false
			continue
		}
		switch mapKeyTk.GroupType() {
		case TokenGroupMapKeyValue:
			value, err := p.parseMapKeyValue(ctx.withGroup(mapKeyTk.Group).withFlowMapKey(), mapKeyTk.Group, entryTk)
			if err != nil {
				return nil, err
			}
			if err := addValue(value); err != nil {
				return nil, err
			}
			ctx.goNext()
		case TokenGroupMapKey:
			key, err := p.parseMapKey(ctx.withFlowMapKey(), mapKeyTk.Group)
			if err != nil {
				return nil, err
			}
			ctx := p.withKey(ctx, key)
			colonTk := mapKeyTk.Group.Last()
			// niceyaml: comment lines can stand before the "," or the "}"
			// after the ":", as in "{a:\n# c\n}". The loop reads them.
			if p.isFlowMapDelim(ctx.nextNotCommentToken()) {
				// The node of the key stands in for colonTk, and a tag, an
				// anchor, or an alias makes it a group. The null follows
				// the last token, which is the scalar or the alias name of
				// the key.
				value, err := newNullNode(ctx, ctx.insertNullToken(lastGroupToken(colonTk)))
				if err != nil {
					return nil, err
				}
				// niceyaml: the comment lines between the key and its ":",
				// as in "{a\n# c\n:}", go to the value.
				if err := setHeadComment(groupComments(mapKeyTk.Group), value); err != nil {
					return nil, err
				}
				mapValue, err := newMappingValueNode(ctx, colonTk, entryTk, key, value)
				if err != nil {
					return nil, err
				}
				if err := addValue(mapValue); err != nil {
					return nil, err
				}
				ctx.goNext()
			} else {
				ctx.goNext()
				if ctx.isTokenNotFound() {
					return nil, errors.ErrSyntax("could not find map value", colonTk.RawToken())
				}
				if err := flowValueKeyError(ctx); err != nil {
					return nil, err
				}
				value, err := p.parseToken(ctx, ctx.currentToken())
				if err != nil {
					return nil, err
				}
				// niceyaml: the comment lines between the key and its ":",
				// as in "{a\n# c\n: b}", go to the value.
				if err := setHeadComment(groupComments(mapKeyTk.Group), value); err != nil {
					return nil, err
				}
				mapValue, err := newMappingValueNode(ctx, colonTk, entryTk, key, value)
				if err != nil {
					return nil, err
				}
				if err := addValue(mapValue); err != nil {
					return nil, err
				}
			}
		default:
			// niceyaml: comment lines can stand before the "," or the "}"
			// after a key without a ":", as in "{a\n# c\n, b}". The loop
			// reads them.
			if !p.isFlowMapDelim(ctx.nextNotCommentToken()) {
				errTk := mapKeyTk
				if errTk == nil {
					errTk = tk
				}
				return nil, errors.ErrSyntax("could not find flow map content", errTk.RawToken())
			}
			key, err := p.parseScalarValue(ctx, mapKeyTk)
			if err != nil {
				return nil, err
			}
			// niceyaml: the key goes through the duplicate-key check, as a
			// key with a ":" does. Go-yaml skips the check, so it reads
			// "{a, a}" and "{a: 1, a}" as {a: null}.
			if err := p.validateColonlessKey(ctx, key, mapKeyTk); err != nil {
				return nil, err
			}
			// niceyaml: the entry takes the path of its key, as an entry
			// with a ":" does. go-yaml gives the pair, the key, and the
			// null the path of the mapping.
			ctx := p.withKey(ctx, key)
			setKeyNodePath(key, ctx.path)
			// A tag, an anchor, or an alias makes the key a group. The
			// null follows the last token, which is the scalar or the
			// alias name of the key.
			value, err := newNullNode(ctx, ctx.insertNullToken(lastGroupToken(mapKeyTk)))
			if err != nil {
				return nil, err
			}
			mapValue, err := newMappingValueNode(ctx, mapKeyTk, entryTk, key, value)
			if err != nil {
				return nil, err
			}
			if err := addValue(mapValue); err != nil {
				return nil, err
			}
			ctx.goNext()
		}
		isFirst = false
	}
	if node.End == nil {
		return nil, errors.ErrSyntax("could not find flow mapping end token '}'", node.Start)
	}

	// set line comment if exists. e.g.) } # comment
	// The comment joins the comment after the opening bracket, when
	// the node holds one.
	if err := addLineComment(ctx, node, ctx.currentToken()); err != nil {
		return nil, err
	}
	ctx.goNext() // skip mapping end token.
	return node, nil
}

// parseFlowComments reads the comment lines at the current token of a
// flow collection, before a ",", a closing bracket, or an entry. It reads
// only comment tokens outside a token group, because a group that starts
// with a comment holds the comment as the key of a ":", as in
// "{x: a\n# c\n:}", and the parse refuses that key. It reads nothing when
// the tokens end after the comments, so the parse reports its error at the
// first comment, as go-yaml does.
func (p *parser) parseFlowComments(ctx *context) []*token.Token {
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	end := ctx.tokenRef.idx
	for end < len(tokens) && tokens[end].GroupType() == TokenGroupNone && tokens[end].Type() == token.CommentType {
		end++
	}
	if end == len(tokens) {
		return nil
	}
	var tks []*token.Token
	for ctx.tokenRef.idx < end {
		tks = append(tks, ctx.currentToken().RawToken())
		ctx.goNext()
	}
	return tks
}

// addEntryComments gives n, an entry of a flow collection, the comment
// lines before and after the "," before it, as its head comment. For the
// first entry, the lines after the opening bracket are in before. The
// comment group that n holds, the line comment of the ",", stands between
// the two in the text, and setHeadComment puts it there.
func addEntryComments(before, after []*token.Token, n ast.Node) error {
	if len(before) == 0 && len(after) == 0 {
		return nil
	}
	tks := make([]*token.Token, 0, len(before)+len(after))
	tks = append(tks, before...)
	tks = append(tks, after...)
	return setHeadComment(ast.CommentGroup(tks), n)
}

// flowFootComment returns the foot comment of a flow collection whose
// closing bracket follows the comment lines before, the line comment of
// entryTk, the last ",", and the comment lines after it. entryTk can be
// nil. It returns nil when there is no such comment. The group takes path,
// the path of the last value of the collection, as the foot comment of a
// block collection does.
func flowFootComment(path string, before []*token.Token, entryTk *Token, after []*token.Token) *ast.CommentGroupNode {
	tks := make([]*token.Token, 0, len(before)+len(after)+1)
	tks = append(tks, before...)
	if entryTk != nil && entryTk.LineComment != nil {
		tks = append(tks, entryTk.LineComment)
	}
	tks = append(tks, after...)
	if len(tks) == 0 {
		return nil
	}
	cm := ast.CommentGroup(tks)
	cm.SetPath(path)
	return cm
}

// mapFootPath returns the path of the foot comment of the flow mapping n:
// the path of its last value, or the path of n when it holds no value.
func mapFootPath(n *ast.MappingNode) string {
	if len(n.Values) == 0 {
		return n.GetPath()
	}
	return n.Values[len(n.Values)-1].GetPath()
}

// flowValueKeyError refuses the value of an entry of a flow mapping at the
// current token of ctx when the value holds a key. Examples are
// "{x: \"a\": b, y: c}", "{x: ? a : b}", "{x: !t\n\"a\": b}",
// "{!t\n: \"a\": b}", and "{[x]: \"a\": b}". The value of such an entry is
// a flow node, which cannot hold a key. Go-yaml reads the key in such a
// value as a nested mapping after a scalar key, as in "{x: \"a\": b, y: c}".
// It refuses the key of the entry in "{!t\n: \"a\": b}" and
// "{[x]: \"a\": b}". The error binds at the first token of the value.
// flowValueKeyError returns nil when the value does not hold a key.
func flowValueKeyError(ctx *context) error {
	keyTk := flowValueKeyToken(ctx)
	if keyTk == nil {
		return nil
	}
	msg := "a value of a flow mapping cannot hold an implicit key"
	if keyTk.Type() == token.MappingKeyType {
		msg = "a value of a flow mapping cannot hold an explicit key"
	}
	return errors.ErrSyntax(msg, ctx.currentToken().RawToken())
}

// flowValueKeyToken returns the token that heads the key group of the value
// at the current token of ctx. It skips the tags, the anchors, and the
// comments in front of the key. It returns nil when the value does not start
// with a key group.
func flowValueKeyToken(ctx *context) *Token {
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	for i := ctx.tokenRef.idx; i < len(tokens); i++ {
		tk := tokens[i]
		switch {
		case tk.Type() == token.CommentType && tk.GroupType() == TokenGroupNone:
		case tk.GroupType() == TokenGroupAnchorName,
			tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
		case tk.GroupType() == TokenGroupMapKey, tk.GroupType() == TokenGroupMapKeyValue:
			return tk
		default:
			return nil
		}
	}
	return nil
}

// lastGroupToken returns the last token of tk, down through the groups
// that hold it. For a key with a tag or an anchor, that token is the
// scalar of the key, not the tag or the anchor.
func lastGroupToken(tk *Token) *Token {
	for tk.Token == nil && tk.Group != nil && tk.Group.Last() != nil {
		tk = tk.Group.Last()
	}
	return tk
}

// setKeyNodePath gives path to the node n of a key and to the nodes under
// its tags and anchors. The name node of each anchor and the comment group
// of each of these nodes take path too. The line comment of a key without
// a ":" sits on its scalar. So the scalar under a tag or an anchor takes
// the path of the key. The line comment after an alias sits on the name
// node of the alias, so the walk goes on from an alias to its name node.
func setKeyNodePath(n ast.Node, path string) {
	for n != nil {
		n.SetPath(path)
		if c := n.GetComment(); c != nil {
			c.SetPath(path)
		}
		switch nn := n.(type) {
		case *ast.TagNode:
			n = nn.Value
		case *ast.AnchorNode:
			if nn.Name != nil {
				nn.Name.SetPath(path)
				if c := nn.Name.GetComment(); c != nil {
					c.SetPath(path)
				}
			}
			n = nn.Value
		case *ast.AliasNode:
			n = nn.Value
		default:
			return
		}
	}
}

// withKey returns ctx with the path of the key n. An alias key takes the
// segment "*" and its anchor name, as in "$.m.*x", so two alias keys to
// different anchors take two paths. No scalar key takes such a segment,
// because normalizePath quotes a text that holds "*". So the alias key
// "*x" and the quoted key "'*x'" take two paths too. Every other key
// takes the segment of its text in the path, and the segment of its
// identity, as [parser.mapKeyIdentity] gives it, in the path of the
// duplicate-key check. There the segment of a flow collection key starts
// with "$", and the segment of an alias key starts with "*". After the
// "$" or the "*", the segment quotes its name, as [dupPathSegment] does.
// The segment of a scalar key opens with that quote. So the keys inside
// the value of a flow collection key take other paths than the keys
// inside the value of a scalar key of its text.
func (p *parser) withKey(ctx *context, n ast.Node) *context {
	if a := aliasKey(n); a != nil {
		c := *ctx
		name := p.mapKeyText(a.Value)
		c.path = ctx.path + ".*" + normalizePath(name)
		c.dupPath = ctx.dupPath + ".*" + dupPathSegment(name)
		return &c
	}
	c := ctx.withChild(p.mapKeyText(n))
	seg := "."
	if isCollectionKeyNode(n) {
		seg += "$"
	}
	c.dupPath = ctx.dupPath + seg + dupPathSegment(p.mapKeyIdentity(n))
	return c
}

// isCollectionKeyNode reports whether the node of the key n, below its
// "?", its tags, and its anchors, is a flow collection.
func isCollectionKeyNode(n ast.Node) bool {
	switch keyContent(n).(type) {
	case *ast.MappingNode, *ast.SequenceNode:
		return true
	}
	return false
}

// aliasKey returns the alias of the key n below its "?", its tags, and
// its anchors, or nil when the key is not an alias.
func aliasKey(n ast.Node) *ast.AliasNode {
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		return aliasKey(nn.Value)
	case *ast.TagNode:
		return aliasKey(nn.Value)
	case *ast.AnchorNode:
		return aliasKey(nn.Value)
	case *ast.AliasNode:
		return nn
	}
	return nil
}

func (p *parser) isFlowMapDelim(tk *Token) bool {
	return tk.Type() == token.MappingEndType || tk.Type() == token.CollectEntryType
}

// isFlowCollectionKey reports whether tk is the "?" of an explicit key in a
// flow collection whose node is a flow collection, as in "{? &x {a: b}}",
// or that has no node, as in "{? : b}". Outside a flow collection, the node
// can also be a block sequence, as in "? - a\n: b", a compact mapping, as
// in "? a: b\n: c", or a block mapping that starts with an explicit key, as
// in "? ? a\n: b". The token groups leave such a "?" alone.
func (p *parser) isFlowCollectionKey(tk *Token) bool {
	return tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingKeyType
}

// explicitKeyAfterProperties returns a syntax error when a "?" follows the
// node properties that end at propTk, the anchor or the tag that kind
// names. Outside a flow collection, the "?" fails only at the current
// token on the line of propTk, as in "a: &x ? b", because a block
// collection cannot start on the line of the properties of its node. In a
// flow collection, a pair cannot carry node properties before its "?". So
// there the "?" fails on any line, also after comment lines, as in
// "[!t\n ? a : b]". A token group starts an explicit key when its first
// token does.
func explicitKeyAfterProperties(ctx *context, propTk *Token, kind string) error {
	if ctx.isFlow {
		tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
		i := skipComments(tokens, ctx.tokenRef.idx)
		if i < len(tokens) && tokens[i].Type() == token.MappingKeyType {
			return errors.ErrSyntax("mapping keys are not allowed after "+kind+" in a flow collection", tokens[i].RawToken())
		}
		return nil
	}
	tk := ctx.currentToken()
	if tk != nil && tk.Type() == token.MappingKeyType && tk.Line() == propTk.Line() {
		return errors.ErrSyntax("mapping keys are not allowed after "+kind+" on the same line", tk.RawToken())
	}
	return nil
}

// explicitKeyAfterKeyProperties returns a syntax error when the node of the
// explicit key that g holds ends with node properties and a "?" follows g
// in a flow collection, as in "[? !t\n ? a]". ctx reads the tokens around
// g, with g at the current token. The token group of such a key ends at
// its properties. So the parse of the properties reads the tokens of g
// alone, and explicitKeyAfterProperties does not see the "?". More
// properties and comment lines can stand between g and the "?", as in
// "[? &x !t\n ? a]". The error names the property right before the "?".
func explicitKeyAfterKeyProperties(ctx *context, g *TokenGroup) error {
	if !ctx.isFlow || g.Last().Type() == token.MappingValueType {
		return nil
	}
	keyTokens := g.Tokens
	if g.First().Group != nil {
		keyTokens = g.First().Group.Tokens
	}
	kind := ""
	for _, tk := range keyTokens[1:] {
		switch k := propertyKind(tk); {
		case tk.Type() == token.CommentType:
		case k != "":
			kind = k
		default:
			return nil
		}
	}
	if kind == "" {
		return nil
	}
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	for i := ctx.tokenRef.idx + 1; i < len(tokens); i++ {
		tk := tokens[i]
		switch k := propertyKind(tk); {
		case tk.Type() == token.CommentType:
		case k != "":
			kind = k
		case tk.Type() == token.MappingKeyType:
			return errors.ErrSyntax("mapping keys are not allowed after "+kind+" in a flow collection", tk.RawToken())
		default:
			return nil
		}
	}
	return nil
}

// nodeAfterColonlessFlowKey returns a syntax error when the explicit key
// that g holds has no ":" in a flow collection, and a token follows g
// there. Commas, comments, and the end of the collection do not count.
// Examples are "{? !!seq b}" and "[? \"a\" b]". ctx reads the tokens
// around g, with g at the current token, and the parse of the node of the
// key has ended. A collection tag and a quoted scalar end the token group
// of the key. So the token after them stands outside the group, and
// go-yaml reads it as the value of the key, without a ":" in the text.
// The error takes the message of the parse of a flow collection after an
// entry, as "[!!seq b]" and "[\"a\" b]" give it. It names the token, or
// the node after an anchor on the line of the anchor, as in
// "{? !!seq &x b}", which anchoredNodeOnLine finds.
func nodeAfterColonlessFlowKey(ctx *context, g *TokenGroup) error {
	if !ctx.isFlow || g.Last().Type() == token.MappingValueType {
		return nil
	}
	tk := ctx.nextNotCommentToken()
	if tk == nil || endsFlowNode(tk) {
		return nil
	}
	errTk := tk.RawToken()
	if node := anchoredNodeOnLine(tk); node != nil {
		errTk = node
	}
	if ctx.flowSequence {
		return errors.ErrSyntax("',' or ']' must be specified", errTk)
	}
	return errors.ErrSyntax("',' or '}' must be specified", errTk)
}

// propertyKind returns "anchor" when tk is the name of an anchor, "tag"
// when tk is a tag outside a token group, and "" otherwise.
func propertyKind(tk *Token) string {
	switch {
	case tk.GroupType() == TokenGroupAnchorName:
		return "anchor"
	case tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
		return "tag"
	}
	return ""
}

// parseLoneMappingKey parses the explicit key at the current token, a "?"
// that isFlowCollectionKey accepts, without its value. A key without a
// node takes a null, which sits one column after the "?". The parse stops
// at the token after the node of the key. It returns the key and the last
// token of the key, which stands in for the ":" of a pair without one.
func (p *parser) parseLoneMappingKey(ctx *context) (*ast.MappingKeyNode, *Token, error) {
	keyTk := ctx.currentToken()
	key, err := newMappingKeyNode(ctx, keyTk)
	if err != nil {
		return nil, nil, err
	}
	// emptyBlockKey reports a key in a block mapping without a node, as
	// in "? \n: b".
	emptyBlockKey := !ctx.isFlow && leavesBlockKeyEmpty(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx)
	// propsBlockKey reports a key in a block mapping whose node holds
	// an anchor and no content, as in "? &x\n: b".
	propsBlockKey := !ctx.isFlow && hasOnlyBlockKeyProperties(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx)
	ctx.goNext() // skip mapping key token
	if ctx.isTokenNotFound() && !emptyBlockKey {
		return nil, nil, errors.ErrSyntax("could not find value for mapping key", keyTk.RawToken())
	}
	var (
		keyValue ast.Node
		// propsTk is the last tag or anchor of a key node that has
		// properties and no content.
		propsTk *Token
	)
	if emptyBlockKey {
		keyValue, err = newNullNode(ctx, ctx.insertNullToken(keyTk))
	} else if propsBlockKey {
		keyValue, propsTk, err = p.parseEmptyBlockKeyNode(ctx)
	} else if endsEmptyKeyNode(ctx.currentToken()) || ctx.isComment() && endsEmptyKeyNode(ctx.nextNotCommentToken()) {
		// The key has no node, as in "[? ]". Comment lines can stand
		// between the "?" and the token that ends the key, as in
		// "[? \n# c\n ]", and the null takes them as its head comment.
		cm := p.parseHeadComment(ctx)
		keyValue, err = newNullNode(ctx, ctx.insertNullToken(keyTk))
		if err == nil {
			err = setHeadComment(cm, keyValue)
		}
	} else if hasOnlyProperties(ctx.tokenRef.tokens, ctx.tokenRef.idx) {
		// The node of the key has properties and no content, as in
		// "[? &x ]" and "{? &x : b}". It takes the path of the key, which
		// setKeyNodePath sets below.
		for i := ctx.tokenRef.idx; i < ctx.tokenRef.size && !endsEmptyKeyNode(ctx.tokenRef.tokens[i]); i++ {
			if tk := ctx.tokenRef.tokens[i]; tk.Type() != token.CommentType {
				propsTk = tk
			}
		}
		keyValue, err = p.parseToken(ctx, ctx.currentToken())
	} else {
		// The keys inside the node of the key belong to that node, not to
		// the collection that holds the pair. So they get a duplicate-key
		// scope of their own, and their paths run through "?", so that
		// they do not take the paths of the entries of that collection.
		// The node of the key itself takes the path of the key after the
		// parse, and only the nodes inside it keep paths through "?".
		outer := p.pathMap
		p.pathMap = make(map[dupKey]ast.Node)
		keyValue, err = p.parseToken(ctx.withChild("?"), ctx.currentToken())
		p.pathMap = outer
	}
	if err != nil {
		return nil, nil, err
	}
	key.Value = keyValue
	keyPath := p.withKey(ctx, key).path
	key.SetPath(keyPath)
	setKeyNodePath(keyValue, keyPath)
	dk := p.duplicateKey(ctx, key)
	if err := p.validateMapKey(ctx, key, dk, keyTk); err != nil {
		return nil, nil, err
	}
	p.pathMap[dk] = key

	// The last token of a compact mapping node is the group of its last
	// pair, as in "? a: b". The key ends on the last token of that group,
	// so the pair of the key does not start on the key of that pair.
	colonTk := lastGroupToken(ctx.previousToken())
	if propsTk != nil {
		// A key with only properties ends on its last tag or anchor, as
		// "{? !t }" ends on its tag. The tokens after it do not count.
		// They hold the comment lines that the node of the key takes, as
		// in "[? &x\n# c\n]", and the default value of a secondary tag
		// that the parser adds, as in "{? !!str }".
		colonTk = propsTk
	}
	return key, colonTk, nil
}

// parseEmptyBlockKeyNode parses the node of an explicit key of a block
// mapping whose "?" stands right before the current token. The node holds
// only the anchors and tags from the current token on, as
// hasOnlyBlockKeyProperties reports. They stand on the line of the "?"
// and on later lines right of its column, as in "? !t\n  &x\nb: c".
// Comment lines can stand between them, and the parse with comments gives
// them to the property after them as its head comment, as in
// "? !t\n  # c\n  &x\nb: c". A tag keeps its own line comment after the
// head comment, as the tag keeps "# e" in "? &x\n  # c\n  !t # e\n: b".
// The properties hold an implicit null one column after the start of the
// last of them, on its line, as the properties of an explicit key in a
// flow collection do. The node holds one anchor at most, so the parse
// refuses a second anchor, even with a tag between the two, as in
// "? &x !t &y\nb: c". It returns the node and the last property, which
// ends the key. The parse stops after the properties.
func (p *parser) parseEmptyBlockKeyNode(ctx *context) (ast.Node, *Token, error) {
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	start := ctx.tokenRef.idx
	end := blockKeyPropertiesEnd(tokens, start-1)
	props := make([]*Token, 0, end-start+1)
	// heads holds the comment lines before each property, by the first
	// token of the property.
	heads := map[*token.Token]*ast.CommentGroupNode{}
	var lines []*token.Token
	anchored := false
	for _, tk := range tokens[start:end] {
		if tk.Type() == token.CommentType {
			lines = append(lines, tk.RawToken())
			continue
		}
		if tk.GroupType() == TokenGroupAnchorName {
			if anchored {
				// niceyaml: a node holds one anchor at most, also
				// with a tag between two anchors, as in "? &x !t &y".
				return nil, nil, errors.ErrSyntax("anchors cannot be used consecutively", tk.RawToken())
			}
			anchored = true
		}
		if len(lines) != 0 {
			heads[tk.RawToken()] = ast.CommentGroup(lines)
			lines = nil
		}
		props = append(props, tk)
	}
	last := props[len(props)-1]
	group := &TokenGroup{Tokens: append(props, ctx.createImplicitNullToken(last))}
	value, err := p.parseToken(ctx.withGroup(group).withExplicitBlockKey(), group.First())
	if err != nil {
		return nil, nil, err
	}
	for n := value; ; {
		var propTk *token.Token
		var next ast.Node
		switch k := n.(type) {
		case *ast.TagNode:
			propTk, next = k.Start, k.Value
		case *ast.AnchorNode:
			propTk, next = k.Start, k.Value
		}
		if propTk == nil {
			break
		}
		if err := addHeadComment(heads[propTk], n); err != nil {
			return nil, nil, err
		}
		n = next
	}
	for range tokens[start:end] {
		ctx.goNext()
	}
	return value, last, nil
}

// isEmptyBlockKeyNode reports whether tk, the current token of ctx, is the
// implicit null that parseEmptyBlockKeyNode adds after the properties of
// an explicit key, or an anchor right before that null. A collection tag
// before tk then holds the null, as in "? !!seq &x\n: b".
func isEmptyBlockKeyNode(ctx *context, tk *Token) bool {
	i := ctx.tokenRef.idx
	if tk.GroupType() == TokenGroupAnchorName {
		i++
	}
	if i >= ctx.tokenRef.size {
		return false
	}
	null := ctx.tokenRef.tokens[i]
	return null.GroupType() == TokenGroupNone && null.Type() == token.ImplicitNullType && i == ctx.tokenRef.size-1
}

// parseFlowCollectionKeyValue parses the explicit key at the current token,
// a "?" that isFlowCollectionKey accepts, and the value of the key. A key
// without a node takes a null, which sits one column after the "?". The
// value follows a ":" after the key. A key without a ":", or with a ":"
// that a "," or the end of the collection follows, takes a null. The
// parse refuses a value that holds a key, in a flow mapping with
// flowValueKeyError and in a flow sequence with the error that
// parseMapValue gives after a scalar key. The parse stops at the token
// after the pair, so the caller refuses a token other than a "," or the
// end of the collection there.
func (p *parser) parseFlowCollectionKeyValue(ctx *context, entryTk *Token) (*ast.MappingValueNode, error) {
	key, colonTk, err := p.parseLoneMappingKey(ctx)
	if err != nil {
		return nil, err
	}
	ctx = p.withKey(ctx, key)
	hasColon := false
	// niceyaml: comment lines can stand between the key and its ":", as in
	// "{[a]\n# c\n: b}" and "{? [a]\n# c\n: b}", and the value takes them
	// as its head comment. Go-yaml looks for the ":" only at the current
	// token.
	var cm *ast.CommentGroupNode
	if ctx.isComment() && ctx.currentToken().GroupType() == TokenGroupNone {
		if tk := ctx.nextNotCommentToken(); tk != nil && tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingValueType {
			cm = p.parseHeadComment(ctx)
		}
	}
	if tk := ctx.currentToken(); tk != nil && tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingValueType {
		colonTk = tk
		hasColon = true
		ctx.goNext()
	}
	var value ast.Node
	if tk := ctx.currentToken(); !hasColon || tk == nil || p.isFlowMapDelim(tk) || tk.Type() == token.SequenceEndType {
		null, err := newNullNode(ctx, ctx.insertNullToken(colonTk))
		if err != nil {
			return nil, err
		}
		value = null
	} else {
		if !ctx.flowSequence {
			// {[x]: "a": b} <=
			// {? [x] : ? a : b} <=
			if err := flowValueKeyError(ctx); err != nil {
				return nil, err
			}
		} else if keyTk := flowValueKeyToken(ctx); keyTk != nil {
			// [[x]: "a": b] <=
			// [? [x] : ? a : b] <=
			//
			// The single pair of a flow sequence holds one key. So the
			// parse refuses a second key as parseMapValue refuses it
			// after a scalar key, as in "[x: \"a\": b]". A "?" behind
			// properties keeps the refusal of parseToken, which names
			// the properties, as after a scalar key in "[x: !t\n? a : b]".
			tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
			if keyTk.Type() != token.MappingKeyType || tokens[skipComments(tokens, ctx.tokenRef.idx)] == keyTk {
				return nil, errors.ErrSyntax("mapping value is not allowed in this context", tk.RawToken())
			}
		}
		v, err := p.parseToken(ctx, tk)
		if err != nil {
			return nil, err
		}
		value = v
	}
	if err := setHeadComment(cm, value); err != nil {
		return nil, err
	}
	return newMappingValueNode(ctx, colonTk, entryTk, key, value)
}

// startsPropertiesKey reports whether tokens[i] starts an implicit key
// whose node holds only anchors and tags, as in "{!t : a}" and
// "[&x !!int : b]". tokens[i] is the first token of an entry of a flow
// collection. A ":" outside a token group must follow the properties.
// The token groups leave that ":" alone. A tag that isCutVerbatimTag
// reports does not count as a whole tag.
func startsPropertiesKey(tokens []*Token, i int) bool {
	_, endTk := propertiesKey(tokens, i)
	return endTk != nil && endTk.Type() == token.MappingValueType
}

// propertiesKey reads the implicit key at tokens[i] whose node holds only
// anchors and tags, as in "{!t : a}", "{&x }", and "{!t &x , a: b}".
// tokens[i] is the first token of an entry of a flow collection. It
// returns the last anchor or tag of the key and the token that ends the
// key: a ":", a ",", or the end of a flow collection. Comments between
// them do not count. It returns nil for both when tokens[i] does not
// start such a key. A tag that isCutVerbatimTag reports does not count as
// a whole tag.
func propertiesKey(tokens []*Token, i int) (propsTk, endTk *Token) {
	if i >= len(tokens) || tokens[i].Type() == token.CommentType || !hasOnlyProperties(tokens, i) {
		return nil, nil
	}
	for ; !endsEmptyKeyNode(tokens[i]); i++ {
		if tokens[i].Type() != token.CommentType {
			propsTk = tokens[i]
		}
	}
	return propsTk, tokens[i]
}

// parseColonlessPropertiesKey parses the entry at the current token of a
// flow mapping, whose implicit key holds only the anchors and tags that
// end at propsTk, and that a "," or the end of the collection follows, as
// in "{&x }" and "{!t &x , a: b}". The entry reads as its explicit form,
// such as "{? &x }". So the properties hold a null, the default value of
// a secondary scalar tag, or the empty sequence of a "!!seq" tag, and the
// key takes a null value one column after the start of propsTk. The AST
// does not hold a [*ast.MappingKeyNode] for the key. The pair, the key,
// the nodes under the properties, and the null take the path of the key,
// as in "$.m.null" for "m: {&x , a: b}". The parse stops on the "," or
// the end of the collection.
func (p *parser) parseColonlessPropertiesKey(ctx *context, propsTk, entryTk *Token) (*ast.MappingValueNode, error) {
	n, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	key, ok := n.(ast.MapKeyNode)
	if !ok {
		return nil, errors.ErrSyntax("cannot take map-key node", n.GetToken())
	}
	if err := p.validateColonlessKey(ctx, key, propsTk); err != nil {
		return nil, err
	}
	ctx = p.withKey(ctx, key)
	setKeyNodePath(key, ctx.path)
	value, err := newNullNode(ctx, ctx.insertNullToken(propsTk))
	if err != nil {
		return nil, err
	}
	return newMappingValueNode(ctx, propsTk, entryTk, key, value)
}

// validateColonlessKey checks the key of an entry of a flow mapping that
// no ":" follows, as in "{a, b}", against the keys before it, and it files
// the key for the keys after it. ctx is the context of the mapping, and
// keyTk, a token of the key, stands in for the ":" that the key lacks.
// The check reads the key as the key of an entry of a flow mapping, so
// the key can span lines, as in "{a\n b, c}".
func (p *parser) validateColonlessKey(ctx *context, key ast.Node, keyTk *Token) error {
	dk := p.duplicateKey(ctx, key)
	if err := p.validateMapKey(ctx.withFlowMapKey(), key, dk, keyTk); err != nil {
		return err
	}
	p.pathMap[dk] = key
	return nil
}

// parsePropertiesKeyValue parses the pair at the current token, whose
// implicit key startsPropertiesKey accepts, as in "{!t : a}" and
// "[&x : b]". The node of the key is the null, or the default value of a
// secondary tag, that the properties hold before the ":", as for the
// explicit key "{? !t : a}". The AST does not hold a
// [*ast.MappingKeyNode] for the key. A "," or the end of the collection
// after the ":" gives the value a null. keyCtx checks the key, so the
// caller sets whether the key can stand on a line above its ":". The
// parse stops at the token after the pair.
func (p *parser) parsePropertiesKeyValue(ctx, keyCtx *context, entryTk *Token) (*ast.MappingValueNode, error) {
	n, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	key, ok := n.(ast.MapKeyNode)
	if !ok {
		return nil, errors.ErrSyntax("cannot take map-key node", n.GetToken())
	}
	colonTk := ctx.currentToken()
	if colonTk == nil || colonTk.GroupType() != TokenGroupNone || colonTk.Type() != token.MappingValueType {
		return nil, errors.ErrSyntax("could not find map value", key.GetToken())
	}
	keyPath := p.withKey(ctx, key).path
	key.SetPath(keyPath)
	dk := p.duplicateKey(ctx, key)
	if err := p.validateMapKey(keyCtx, key, dk, colonTk); err != nil {
		return nil, err
	}
	p.pathMap[dk] = key
	// niceyaml: comment lines can stand between the properties and the
	// ":", as in "{!!str\n# c\n: 1}" and "{&x\n# c\n: 1}". The parse of the
	// properties gives them to the node that the properties hold. The
	// value takes them instead, as it takes them after any other key of a
	// flow collection.
	cm, err := takeColonComments(key)
	if err != nil {
		return nil, err
	}

	ctx = p.withKey(ctx, key)
	ctx.goNext() // skip mapping value token
	var value ast.Node
	if tk := ctx.currentToken(); tk == nil || p.isFlowMapDelim(tk) || tk.Type() == token.SequenceEndType {
		value, err = newNullNode(ctx, ctx.insertNullToken(colonTk))
	} else {
		if keyCtx.flowMapKey {
			// {!t : "a": b} <=
			// {&x
			//  : "a": b} <=
			if err := flowValueKeyError(ctx); err != nil {
				return nil, err
			}
		}
		value, err = p.parseMapValue(ctx, key, colonTk)
	}
	if err != nil {
		return nil, err
	}
	if err := setHeadComment(cm, value); err != nil {
		return nil, err
	}
	return newMappingValueNode(ctx, colonTk, entryTk, key, value)
}

// takeColonComments takes the comment group of the node that the anchors
// and tags of key hold, and it returns that group. The parse of the
// properties gives that node the comment lines after them, which stand
// before the ":" of key. It returns nil when the node does not hold a
// comment.
func takeColonComments(key ast.Node) (*ast.CommentGroupNode, error) {
	n := keyContent(key)
	g := n.GetComment()
	if g == nil {
		return nil, nil
	}
	if err := n.SetComment(nil); err != nil {
		return nil, err
	}
	return g, nil
}

func (p *parser) parseMap(ctx *context) (*ast.MappingNode, error) {
	mapNode, foot, err := p.parseMapPairs(ctx, nil)
	if err != nil {
		return nil, err
	}
	if foot != nil {
		mapNode.FootComment = foot
	}
	return mapNode, nil
}

// parseMapPairs parses the pairs of a mapping from the current token on,
// and it appends them to mapNode. It creates mapNode when mapNode is nil.
// It returns mapNode and the foot comment of the pairs that the call
// parsed.
//
// Go-yaml parses each pair at the column of the first key with a call of
// its own. That call also parses the pairs after it. Each call returns a
// mapping of its pairs. The call above it copies those pairs into its own
// mapping, so the parse of a mapping of n pairs copied about n*n/2 pairs.
// The calls of parseMapPairs append their pairs to one mapping instead.
// They read the tokens in the order of go-yaml's calls, and they give each
// pair the comments that go-yaml gives it.
func (p *parser) parseMapPairs(ctx *context, mapNode *ast.MappingNode) (*ast.MappingNode, *ast.CommentGroupNode, error) {
	keyTk := ctx.currentToken()
	if keyTk.Group == nil && !p.isBlockCollectionKey(ctx, keyTk) && !isEmptyBlockKey(ctx, keyTk) {
		return nil, nil, errors.ErrSyntax("unexpected map key", keyTk.RawToken())
	}
	// col is the column of the keys of the pairs that the call parses.
	col := keyTk.Column()
	var keyValueNode *ast.MappingValueNode
	if isEmptyBlockKey(ctx, keyTk) {
		// : b <=
		//
		// A block collection cannot start on the line of the ":", as it
		// cannot after a key.
		if next := ctx.nextToken(); next != nil && next.Line() == keyTk.Line() && isLoneSequenceEntry(next) {
			return nil, nil, errors.ErrSyntax("block sequence entries are not allowed in this context", next.RawToken())
		}
		node, err := p.parseEmptyKeyValue(ctx, nil)
		if err != nil {
			return nil, nil, err
		}
		keyValueNode = node
	} else if p.isBlockCollectionKey(ctx, keyTk) {
		node, err := p.parseBlockCollectionKeyValue(ctx)
		if err != nil {
			return nil, nil, err
		}
		keyValueNode = node
	} else if keyTk.GroupType() == TokenGroupMapKeyValue {
		node, err := p.parseMapKeyValue(ctx.withGroup(keyTk.Group), keyTk.Group, nil)
		if err != nil {
			return nil, nil, err
		}
		keyValueNode = node
		ctx.goNext()
		if err := p.validateMapKeyValueNextToken(ctx, keyTk, ctx.currentToken()); err != nil {
			return nil, nil, err
		}
	} else {
		key, err := p.parseMapKey(ctx, keyTk.Group)
		if err != nil {
			return nil, nil, err
		}
		ctx.goNext()

		valueTk := ctx.currentToken()
		if keyTk.Line() == valueTk.Line() && valueTk.Type() == token.SequenceEntryType {
			return nil, nil, errors.ErrSyntax("block sequence entries are not allowed in this context", valueTk.RawToken())
		}
		ctx := p.withKey(ctx, key).withBlockCol(col)
		value, err := p.parseMapValue(ctx, key, keyTk.Group.Last())
		if err != nil {
			return nil, nil, err
		}
		if err := setHeadComment(groupComments(keyTk.Group), value); err != nil {
			return nil, nil, err
		}
		node, err := newMappingValueNode(ctx, keyTk.Group.Last(), nil, key, value)
		if err != nil {
			return nil, nil, err
		}
		keyValueNode = node
	}
	if err := checkExplicitKeyColonColumn(ctx, keyValueNode); err != nil {
		return nil, nil, err
	}
	if mapNode == nil {
		node, err := newMappingNode(ctx, &Token{Token: keyValueNode.GetToken()}, false)
		if err != nil {
			return nil, nil, err
		}
		mapNode = node
	}
	start := len(mapNode.Values)
	mapNode.Values = append(mapNode.Values, keyValueNode)
	var tk *Token
	if ctx.isComment() {
		tk = ctx.nextNotCommentToken()
	} else {
		tk = ctx.currentToken()
	}
	for tk.Column() == col {
		typ := tk.Type()
		if ctx.isFlow && typ == token.SequenceEndType {
			// [
			// key: value
			// ] <=
			break
		}
		if ctx.isFlow && typ == token.CollectEntryType {
			// [ a: b
			//   , c] <=
			break
		}
		if !p.isBlockMapToken(ctx, tk) {
			return nil, nil, errors.ErrSyntax("non-map value is specified", tk.RawToken())
		}
		if ctx.flowSequence && typ != token.MappingEndType {
			// [a: b
			//  c: d] <=
			//
			// The mapping is the single pair of a flow sequence, which
			// holds one key. A "," must come before the next key.
			return nil, nil, newPairKeyError(tk)
		}
		cm := p.parseHeadComment(ctx)
		if typ == token.MappingEndType {
			// a: {
			//  b: c
			// } <=
			ctx.goNext()
			break
		}
		next := len(mapNode.Values)
		_, nextFoot, err := p.parseMapPairs(ctx, mapNode)
		if err != nil {
			return nil, nil, err
		}
		if len(mapNode.Values) != next {
			if err := setHeadComment(cm, mapNode.Values[next]); err != nil {
				return nil, nil, err
			}
		}
		if nextFoot != nil {
			mapNode.Values[len(mapNode.Values)-1].FootComment = nextFoot
		}
		tk = ctx.currentToken()
	}
	var foot *ast.CommentGroupNode
	if ctx.isComment() {
		footCol := col
		if ctx.path == "$" && !ctx.isFlow {
			//   a: 1
			// # c <=
			//
			// Comment lines after a block mapping at the root close the
			// document. The mapping takes them at any column, so an
			// indented root files them as a root at column 0 does.
			footCol = 0
		}
		if footCol <= ctx.currentToken().Column() {
			// If the comment is in the same or deeper column as the last element column in map value,
			// treat it as a footer comment for the last element.
			if values := mapNode.Values[start:]; len(values) == 1 {
				values[0].FootComment = p.parseFootComment(ctx, footCol)
				values[0].FootComment.SetPath(values[0].Key.GetPath())
			} else {
				foot = p.parseFootComment(ctx, footCol)
				foot.SetPath(mapNode.GetPath())
			}
		}
	}
	return mapNode, foot, nil
}

func (p *parser) validateMapKeyValueNextToken(ctx *context, keyTk, tk *Token) error {
	if tk == nil {
		return nil
	}
	if tk.Column() <= keyTk.Column() {
		return nil
	}
	if ctx.isComment() {
		return nil
	}
	if ctx.isFlow && (tk.Type() == token.CollectEntryType || tk.Type() == token.SequenceEndType) {
		return nil
	}
	// a: b
	//  c <= this token is invalid.
	return errors.ErrSyntax("value is not allowed in this context. map key-value is pre-defined", tk.RawToken())
}

func (p *parser) isMapToken(tk *Token) bool {
	if tk.Group == nil {
		return tk.Type() == token.MappingStartType || tk.Type() == token.MappingEndType
	}
	g := tk.Group
	return g.Type == TokenGroupMapKey || g.Type == TokenGroupMapKeyValue
}

// isBlockMapToken reports whether tk starts an entry of a mapping, as
// isMapToken does. Outside a flow collection, the "?" of an explicit key
// whose node is a flow collection, a block sequence, a compact mapping, or
// a block mapping that starts with an explicit key, or that has no node,
// starts an entry too. So does a ":" that starts a pair with an empty key,
// as isEmptyBlockKey says.
func (p *parser) isBlockMapToken(ctx *context, tk *Token) bool {
	return p.isMapToken(tk) || p.isBlockCollectionKey(ctx, tk) || isEmptyBlockKey(ctx, tk)
}

// isEmptyBlockKey reports whether tk is a ":" outside a flow collection
// that the token groups leave alone, and that opens a block mapping. Such
// a ":" starts a pair whose implicit key is empty, as in ": b" and
// "a: b\n: c". On its line, only a "-" or the ":" of an explicit key can
// stand before it, as in "- : b" and "? a\n: : b". The value of an
// implicit key cannot be a mapping on the line of its ":", so "a: !t : b"
// keeps go-yaml's refusal, as "key: : b" does.
func isEmptyBlockKey(ctx *context, tk *Token) bool {
	if ctx.isFlow || tk == nil || tk.GroupType() != TokenGroupNone || tk.Type() != token.MappingValueType {
		return false
	}
	prev := tk.RawToken().Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	return prev == nil || prev.Position.Line != tk.Line() ||
		prev.Type == token.SequenceEntryType || prev.Type == token.MappingValueType
}

// isBlockCollectionKey reports whether tk is the "?" of an explicit key in
// a block mapping whose node is a flow collection, as in "? [a]\n: b", a
// block sequence, as in "? - a\n: b", a compact mapping, as in
// "? a: b\n: c", or a block mapping that starts with an explicit key, as
// in "? ? a\n: b", or that has no node, as in "? \n: b". The token groups
// leave such a "?" alone.
func (p *parser) isBlockCollectionKey(ctx *context, tk *Token) bool {
	return !ctx.isFlow && tk != nil && p.isFlowCollectionKey(tk)
}

// parseBlockCollectionKeyValue parses the explicit key at the current
// token, a "?" that isBlockCollectionKey accepts, and the value of the
// key. The node of the key can be a flow collection, a block sequence, a
// compact mapping, a block mapping that starts with an explicit key, or
// nothing. The value follows a ":" on a line below the key at the column
// of the "?", as in "? [a]\n: b", "? - a\n  - b\n: c", "? a: b\n: c",
// and "? ? a\n: b". YAML puts the ":" of an explicit key at the indent of
// its mapping. A ":" left of that column belongs to a key of an outer
// mapping, as in "? ? [a]\n: b", where the inner key "? [a]" takes a
// null. The key does not take a ":" right of that column either, as in
// "? [a]\n  : b", so it takes a null, and the parse refuses the ":". The
// "?" that markFlowCollectionKeys puts in front of an implicit key takes
// the ":" after the collection, as in "[a]: b". Comment lines can stand
// between the key and the ":", as in "? [a]\n# c\n: b", and the value
// takes them as its head comment. A key without a ":" takes a null.
func (p *parser) parseBlockCollectionKeyValue(ctx *context) (*ast.MappingValueNode, error) {
	keyTk := ctx.currentToken()
	key, colonTk, err := p.parseLoneMappingKey(ctx)
	if err != nil {
		return nil, err
	}
	ctx = p.withKey(ctx, key)
	var (
		value ast.Node
		cm    *ast.CommentGroupNode
	)
	tk := ctx.currentToken()
	if ctx.isComment() {
		tk = ctx.nextNotCommentToken()
	}
	if tk != nil && tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingValueType &&
		(tk.Column() == keyTk.Column() || isStandInKey(keyTk)) {
		cm = p.parseHeadComment(ctx)
		colonTk = tk
		ctx.goNext()
		value, err = p.parseMapValue(ctx.withBlockCol(colonTk.Column()), key, colonTk)
	} else {
		value, err = newNullNode(ctx, ctx.insertNullToken(colonTk))
	}
	if err != nil {
		return nil, err
	}
	if err := setHeadComment(cm, value); err != nil {
		return nil, err
	}
	return newMappingValueNode(ctx, colonTk, nil, key, value)
}

// checkExplicitKeyColonColumn refuses n, a pair of a block mapping, when
// the ":" of its explicit key opens a later line off the column of the
// "?", as in "? a\n  : b". YAML puts the ":" of an explicit key at the
// indent of its mapping, as in "? a\n: b". Go-yaml groups a scalar key
// with its ":" at any column, and it reads "? a\n  : b" as {a: b}. A ":"
// that follows other text on its line, as in "? \n  a: b", is not the ":"
// of the explicit key.
func checkExplicitKeyColonColumn(ctx *context, n *ast.MappingValueNode) error {
	if ctx.isFlow {
		return nil
	}
	key, ok := n.Key.(*ast.MappingKeyNode)
	if !ok {
		return nil
	}
	question, colon := key.Start, n.Start
	if colon == nil || colon.Type != token.MappingValueType || colon.Position.Line <= question.Position.Line ||
		colon.Position.Column != colon.Position.IndentNum+1 || colon.Position.Column == question.Position.Column {
		return nil
	}
	return errors.ErrSyntax("value is not allowed in this context", colon)
}

// groupComments returns the comment lines that g holds, as the group of an
// explicit key and its ":" holds those between them in "? a\n# c\n: b". It
// returns nil when g does not hold a comment. The comment lines between a
// "?" and the node of its key, as in "? \n# c\n  a", belong to that node,
// so they do not count.
func groupComments(g *TokenGroup) *ast.CommentGroupNode {
	tokens := g.Tokens
	if isLoneMappingKey(g.First()) {
		tokens = tokens[skipComments(tokens, 1):]
	}
	var tks []*token.Token
	for _, tk := range tokens {
		if tk.GroupType() == TokenGroupNone && tk.Type() == token.CommentType {
			tks = append(tks, tk.RawToken())
		}
	}
	if len(tks) == 0 {
		return nil
	}
	return ast.CommentGroup(tks)
}

func (p *parser) parseMapKeyValue(ctx *context, g *TokenGroup, entryTk *Token) (*ast.MappingValueNode, error) {
	if g.Type != TokenGroupMapKeyValue {
		return nil, errors.ErrSyntax("unexpected map key-value pair", g.RawToken())
	}
	if g.First().Group == nil {
		return nil, errors.ErrSyntax("unexpected map key", g.RawToken())
	}
	keyGroup := g.First().Group
	key, err := p.parseMapKey(ctx, keyGroup)
	if err != nil {
		return nil, err
	}

	c := p.withKey(ctx, key)
	value, err := p.parseToken(c, g.Last())
	if err != nil {
		return nil, err
	}
	return newMappingValueNode(c, keyGroup.Last(), entryTk, key, value)
}

// parseMapKey parses the key that g holds. ctx reads the tokens around g,
// with g at the current token.
func (p *parser) parseMapKey(ctx *context, g *TokenGroup) (ast.MapKeyNode, error) {
	if g.Type != TokenGroupMapKey {
		return nil, errors.ErrSyntax("unexpected map key", g.RawToken())
	}
	outer := ctx
	ctx = ctx.withGroup(g)
	if g.First().Type() == token.MappingKeyType {
		if err := explicitKeyAfterKeyProperties(outer, g); err != nil {
			// [? !t
			//  ? a] <=
			return nil, err
		}
		mapKeyTk := g.First()
		if mapKeyTk.Group != nil {
			// niceyaml: a ":" after the key wraps the group of the "?"
			// and the node in a token without the comment on the line of
			// the "?", as in "? # x\n  a\n: 1", so the key takes the "?"
			// itself.
			ctx = ctx.withGroup(mapKeyTk.Group)
			mapKeyTk = ctx.currentToken()
		}
		key, err := newMappingKeyNode(ctx, mapKeyTk)
		if err != nil {
			return nil, err
		}
		ctx.goNext() // skip mapping key token
		if ctx.isTokenNotFound() {
			return nil, errors.ErrSyntax("could not find value for mapping key", mapKeyTk.RawToken())
		}
		// The group holds the comment lines between the "?" and the node
		// of the key, as in "? \n# c\n  a", and the node takes them as
		// its head comment.
		cm := p.parseHeadComment(ctx)

		keyCtx := ctx
		if !ctx.isFlow {
			keyCtx = ctx.withExplicitBlockKey()
		}
		scalar, err := p.parseScalarValue(keyCtx, ctx.currentToken())
		if err != nil {
			return nil, err
		}
		if err := setHeadComment(cm, scalar); err != nil {
			return nil, err
		}
		key.Value = scalar
		if err := nodeAfterColonlessFlowKey(outer, g); err != nil {
			// {? !!seq b} <=
			return nil, err
		}
		if !ctx.isFlow {
			// niceyaml: a ":" on the last line of the node of a block
			// explicit key that spans lines starts an implicit key inside
			// the node, as in "? a\n  b: 1", and YAML limits an implicit
			// key to one line. In a flow collection, the explicit key can
			// span lines before its ":".
			colon := g.Last().RawToken()
			if c := keyContentToken(mapKeyTk.RawToken().Next, colon); c != nil &&
				(c.Type == token.StringType || c.Type == token.SingleQuoteType || c.Type == token.DoubleQuoteType) {
				origin := p.removeRightWhiteSpace(p.removeLeftWhiteSpace(c.Origin))
				if n := p.newLineCharacterNum(origin); n > 0 && c.Position.Line+n == colon.Position.Line {
					return nil, errors.ErrSyntax("unexpected key name", c)
				}
			}
		}
		keyPath := p.withKey(ctx, scalar).path
		key.SetPath(keyPath)
		// niceyaml: the node of the key and the head or line comment on
		// it take the path of the key, as the node of an implicit key
		// does. Go-yaml leaves them at the path of the mapping.
		setKeyNodePath(scalar, keyPath)
		dk := p.duplicateKey(ctx, scalar)
		if err := p.validateMapKey(ctx, key, dk, g.Last()); err != nil {
			return nil, err
		}
		p.pathMap[dk] = key
		return key, nil
	}
	if g.Last().Type() != token.MappingValueType {
		return nil, errors.ErrSyntax("expected map key-value delimiter ':'", g.Last().RawToken())
	}

	keyCtx := ctx.withImplicitKey()
	if !ctx.isFlow && holdsOnlyBlockKeyProperties(g) {
		// &x : b <=
		// !t &x : b <=
		//
		// The node of the key holds only properties, and the ":" ends it.
		keyCtx = keyCtx.withBlockKeyColon(g.Last())
	}
	scalar, err := p.parseScalarValue(keyCtx, g.First())
	if err != nil {
		return nil, err
	}
	key, ok := scalar.(ast.MapKeyNode)
	if !ok {
		return nil, errors.ErrSyntax("cannot take map-key node", scalar.GetToken())
	}
	if !ctx.isFlow {
		// niceyaml: YAML puts the content of an implicit key of a block
		// mapping on the line of its ":", whatever the type and the
		// properties of the key. So the parse refuses "!t a\n: 1" and
		// "'a'\n: 1". A key that holds only properties, as in
		// "!!str : 1", has no content to check.
		colon := g.Last().RawToken()
		if c := keyContentToken(key.GetToken(), colon); c != nil && c.Position.Line != colon.Position.Line {
			return nil, errors.ErrSyntax("unexpected key name", key.GetToken())
		}
	}
	keyPath := p.withKey(ctx, key).path
	key.SetPath(keyPath)
	if a := aliasKey(key); a != nil {
		// niceyaml: the alias of the key and its name node take the path
		// of the key. The line comment after the alias sits on the name
		// node, as in "{*x # c\n  : a}". Go-yaml leaves the name node at
		// the path of the mapping.
		setKeyNodePath(a, keyPath)
	}
	dk := p.duplicateKey(ctx, key)
	if err := p.validateMapKey(ctx, key, dk, g.Last()); err != nil {
		return nil, err
	}
	p.pathMap[dk] = key
	return key, nil
}

// holdsOnlyBlockKeyProperties reports whether g, the group of an implicit
// key and its ":", holds only anchors and tags before the ":". Each of
// them must stand on the line of the ":", as in "&x : b" and "!t &x : b".
// The token before them must follow the rule of [opensBlockKeyProperties],
// as the token groups require. So the anchor of "? a\n: &x : b" does not
// end at the ":" after it.
func holdsOnlyBlockKeyProperties(g *TokenGroup) bool {
	colon := g.Last()
	if len(g.Tokens) < 2 || colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType {
		return false
	}
	for _, tk := range g.Tokens[:len(g.Tokens)-1] {
		if !isNodeProperty(tk) || tk.Line() != colon.Line() {
			return false
		}
	}
	return opensBlockKeyProperties(g.First().RawToken().Prev, colon.Line())
}

// endsBlockKeyProperties reports whether the token at index i of the
// tokens of ctx ends the node of the properties before it. The ":" of an
// implicit key of a block mapping does when the node of the key holds
// only properties, as in "&x : b".
func endsBlockKeyProperties(ctx *context, i int) bool {
	return ctx.blockKeyColon != nil && i < ctx.tokenRef.size && ctx.tokenRef.tokens[i] == ctx.blockKeyColon
}

// isOuterEmptyBlockKey reports whether tk, the token after a tag and its
// comment lines, is a ":" outside every flow collection and every token
// group that stands at or left of the column of the block collection
// entry around the parse. Such a ":" starts a pair with an empty key of
// the collection of the entry or of one around it, as in "a:\n  !t\n: b"
// and "- !t\n: b". A mapping that a tag in the value of the entry starts
// must stand right of that column, as in "a:\n  !t\n : b".
func isOuterEmptyBlockKey(ctx *context, tk *Token) bool {
	return !ctx.isFlow && tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingValueType &&
		tk.Column() <= ctx.blockCol
}

// validateMapKey checks the key keyNode of a mapping, whose ":" is
// colonTk. Unless the parser allows duplicate keys, it refuses the key
// when an earlier key of the mapping holds dk in pathMap, the identity
// that [parser.duplicateKey] gives the key.
func (p *parser) validateMapKey(ctx *context, keyNode ast.Node, dk dupKey, colonTk *Token) error {
	tk := keyNode.GetToken()
	if !p.allowDuplicateMapKey {
		if n, exists := p.pathMap[dk]; exists {
			pos := n.GetToken().Position
			// The first token of the key can be a "?", a tag, an anchor,
			// or the "*" of an alias. So the message names the key by its
			// node.
			name, errTk := p.keyName(keyNode), tk
			if tk.Type == token.MappingKeyType {
				if tk.Origin == "" && tk.Next != nil {
					// The token stream does not hold such a "?", so the
					// error binds at the first token of the key, which
					// has the same position.
					errTk = tk.Next
				}
			}
			return errors.ErrSyntax(
				fmt.Sprintf("mapping key %q already defined at [%d:%d]", name, pos.Line, pos.Column),
				errTk,
			)
		}
	}
	origin := p.removeLeftWhiteSpace(tk.Origin)
	if ctx.isFlow {
		// YAML lets the implicit key of an entry of a flow mapping stand on
		// a line above its ":", as in "{a\n: b}". Every other implicit key
		// must end on the line of its ":", whatever the type of its token.
		// That covers the key of a pair in a flow sequence, as in
		// "[a: b]". The parse of a flow mapping refuses a key in the value
		// of an entry before this check, as in "{x: 'a'\n: b}". The ":" of
		// an explicit key can stand on a later line, as in "[? a\n: b]".
		//
		// The check counts lines from the first token of the key. That
		// token is the tag or the anchor when the key has one, and the
		// check counts only the line breaks of that token. So a quoted key
		// without a tag or an anchor passes when it ends on the line of
		// its ":", as in "['a\n b': c]". A key with a tag or an anchor
		// that spans lines fails, as in "[!t 'a\n b': c]". YAML
		// refuses that key too, because an implicit key stands on one
		// line.
		if tk.Type != token.MappingKeyType && !ctx.flowMapKey {
			origin = p.removeRightWhiteSpace(origin)
			if tk.Position.Line+p.newLineCharacterNum(origin) != colonTk.Line() {
				return errors.ErrSyntax("map key definition includes an implicit line break", tk)
			}
		}
		return nil
	}
	if tk.Type != token.StringType && tk.Type != token.SingleQuoteType && tk.Type != token.DoubleQuoteType {
		return nil
	}
	if p.existsNewLineCharacter(origin) {
		return errors.ErrSyntax("unexpected key name", tk)
	}
	return nil
}

// keyContentToken returns the first token of the content of the key whose
// tokens start at tk, past its anchors, tags, and comments. It stops at
// colon, the ":" of the key, and returns nil when the key holds only
// properties before its ":".
func keyContentToken(tk, colon *token.Token) *token.Token {
	for ; tk != nil && tk != colon; tk = tk.Next {
		switch tk.Type {
		case token.CommentType, token.TagType:
		case token.AnchorType:
			tk = tk.Next // the name of the anchor
			if tk == nil {
				return nil
			}
		default:
			return tk
		}
	}
	return nil
}

// keyName returns the name of the key n in an error message: the text of
// its node, as in "a" and "[a]", or "*" and the name of the anchor for an
// alias, as in "*x".
func (p *parser) keyName(n ast.Node) string {
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		return p.keyName(nn.Value)
	case *ast.TagNode:
		return p.keyName(nn.Value)
	case *ast.AnchorNode:
		return p.keyName(nn.Value)
	case *ast.AliasNode:
		return "*" + p.mapKeyText(nn.Value)
	}
	return p.mapKeyText(n)
}

func (p *parser) removeLeftWhiteSpace(src string) string {
	// CR or LF or CRLF
	// niceyaml: in the tokens of internal/yamlscan, the first token that
	// holds text takes the blank lines above it. Such a line can hold a
	// tab, as in "\t\na: 1". So trim tabs too, and the line breaks of
	// those lines do not count as breaks inside the text.
	return strings.TrimLeftFunc(src, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
}

func (p *parser) removeRightWhiteSpace(src string) string {
	// CR or LF or CRLF
	return strings.TrimRightFunc(src, func(r rune) bool {
		return r == ' ' || r == '\r' || r == '\n'
	})
}

func (p *parser) existsNewLineCharacter(src string) bool {
	return p.newLineCharacterNum(src) > 0
}

func (p *parser) newLineCharacterNum(src string) int {
	var num int
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\r':
			if len(src) > i+1 && src[i+1] == '\n' {
				i++
			}
			num++
		case '\n':
			num++
		}
	}
	return num
}

func (p *parser) mapKeyText(n ast.Node) string {
	if n == nil {
		return ""
	}
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		return p.mapKeyText(nn.Value)
	case *ast.TagNode:
		return p.mapKeyText(nn.Value)
	case *ast.AnchorNode:
		return p.mapKeyText(nn.Value)
	case *ast.AliasNode:
		return ""
	case *ast.LiteralNode:
		// The token of a block scalar key is its header, such as "|",
		// so the text of the key is its content.
		return nn.Value.Value
	case *ast.MappingNode, *ast.SequenceNode:
		// A flow collection as the node of an explicit key.
		return p.collectionKey(nn, false, func(n ast.Node, _ bool) string {
			return p.mapKeyText(n)
		})
	}
	return n.GetToken().Value
}

// collectionKey returns the text of n as a part of a flow collection that
// is the node of an explicit key. Key reports whether n is the key of an
// entry of a mapping inside that collection. The text of each scalar
// inside is what scalar returns for the scalar and its properties. The
// text drops the properties and the comments of the collections inside,
// so two equal keys get the same text. It names an alias by its anchor.
// It quotes a scalar that a reader could take for a part of the
// collection, so "['a, b']" and "[a, b]" get two texts.
func (p *parser) collectionKey(n ast.Node, key bool, scalar func(n ast.Node, key bool) string) string {
	switch nn := keyContent(n).(type) {
	case *ast.AliasNode:
		return "*" + collectionKeyScalar(p.mapKeyText(nn.Value))
	case *ast.SequenceNode:
		texts := make([]string, 0, len(nn.Values))
		for _, v := range nn.Values {
			texts = append(texts, p.collectionKey(v, false, scalar))
		}
		return "[" + strings.Join(texts, ", ") + "]"
	case *ast.MappingNode:
		texts := make([]string, 0, len(nn.Values))
		for _, v := range nn.Values {
			texts = append(texts, p.collectionKey(v, false, scalar))
		}
		return "{" + strings.Join(texts, ", ") + "}"
	case *ast.MappingValueNode:
		return p.collectionKey(nn.Key, true, scalar) + ": " + p.collectionKey(nn.Value, false, scalar)
	}
	return collectionKeyScalar(scalar(n, key))
}

// keyContent returns the node of n below its "?", its tags, and its
// anchors.
func keyContent(n ast.Node) ast.Node {
	for {
		switch nn := n.(type) {
		case *ast.MappingKeyNode:
			n = nn.Value
		case *ast.TagNode:
			n = nn.Value
		case *ast.AnchorNode:
			n = nn.Value
		default:
			return n
		}
	}
}

// mapKeyIdentity returns the identity of the key n in the duplicate-key
// check. Two keys of one mapping share an identity when a decode into a
// map with string keys gives them one name. So a null takes "null", and a
// bool, a number, an infinity, or a NaN takes its value as [fmt.Sprint]
// prints it. So "1" and "0x1" share the identity "1", and "~" and "Null"
// share "null". Every other scalar takes its text, as [parser.mapKeyText]
// gives it. A tag keeps the identity of its node, apart from a tag that
// reads a scalar as a string, as [parser.stringTagIdentity] says. The
// identity of a flow collection holds the identity of each scalar inside,
// as [parser.collectionItemIdentity] gives it. The identity serves the
// duplicate-key check alone. The node path of a key keeps its text, so the
// key "0x1" keeps the path "$.0x1".
func (p *parser) mapKeyIdentity(n ast.Node) string {
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		return p.mapKeyIdentity(nn.Value)
	case *ast.TagNode:
		if s, ok := p.stringTagIdentity(nn); ok {
			return s
		}
		return p.mapKeyIdentity(nn.Value)
	case *ast.AnchorNode:
		return p.mapKeyIdentity(nn.Value)
	case *ast.NullNode:
		return "null"
	case *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		return fmt.Sprint(nn.(ast.ScalarNode).GetValue())
	case *ast.MappingNode, *ast.SequenceNode:
		return p.collectionKey(nn, false, p.collectionItemIdentity)
	}
	return p.mapKeyText(n)
}

// stringTagIdentity returns the identity of a scalar under tag, as
// [parser.mapKeyIdentity] gives it, when tag reads the scalar as a string.
// It reports false for every other tag and node. The tag "!!str" reads a
// written null, a bool, a number, an infinity, or a NaN by its text, as in
// "~" or "0x1". It reads the null that the document leaves out, as in
// "? !!str", as "". A "!!" tag under a "%TAG !!" directive with a custom
// prefix reads every null as "", and every other scalar by its value. The
// tag keeps the identity of every other node, so "!!str 'a'" takes "a".
// The identity looks through the anchors below tag.
func (p *parser) stringTagIdentity(tag *ast.TagNode) (string, bool) {
	custom := tag.Directive != nil && !yamlscan.CoreDirective(tag)
	if !custom && yamlscan.NodeTag(tag) != token.StringTag {
		return "", false
	}
	switch nn := keyContent(tag.Value).(type) {
	case *ast.NullNode:
		if !custom && nn.Token != nil && nn.Token.Type != token.ImplicitNullType {
			return nn.Token.Value, true
		}
		return "", true
	case *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		if !custom {
			return nn.GetToken().Value, true
		}
	}
	return "", false
}

// collectionItemIdentity returns the identity of the scalar n inside a flow
// collection key, as [parser.collectionKey] takes it. Key reports whether n
// is the key of an entry of a mapping inside the collection. A decode
// names a flow collection key by the value of the collection as
// [fmt.Sprint] prints it, and that print gives a null item or a null value
// of an entry the text "<nil>". So such a null takes "<nil>", and "[~]"
// takes the identity "[<nil>]". A null key of an entry keeps "null", the
// name that a decode gives a key. Every other scalar takes the identity
// that [parser.mapKeyIdentity] gives it.
func (p *parser) collectionItemIdentity(n ast.Node, key bool) string {
	id := p.mapKeyIdentity(n)
	if _, null := keyContent(n).(*ast.NullNode); null && !key && id == "null" {
		return "<nil>"
	}
	return id
}

// dupKey is the identity under which the duplicate-key check files a
// key in pathMap.
type dupKey struct {
	// collection reports that the key is a flow collection.
	collection bool
	// path is the path of the key in the duplicate-key check, as
	// [parser.withKey] gives it.
	path string
}

// duplicateKey returns the identity under ctx at which the duplicate-key
// check files the key n. Its path comes from [parser.withKey]. An alias
// key takes the segment of its anchor name, so the check compares alias
// keys by the names of their anchors. Every other key takes the segment
// of its identity, as [parser.mapKeyIdentity] gives it. The path runs
// through the identities of the keys around n, so the keys inside the
// values of two keys of one text and two identities take two paths.
//
// The identity of a flow collection key holds its kind, so the check
// compares such a key with the other flow collection keys alone. No
// text of a scalar key in any mapping matches it. So the check reads
// "[a]" beside "\"[a]\"" as two keys. A decode into a map with string
// keys reads both under the name "[a]", and the decoder refuses that
// pair.
func (p *parser) duplicateKey(ctx *context, n ast.Node) dupKey {
	return dupKey{
		collection: aliasKey(n) == nil && isCollectionKeyNode(n),
		path:       p.withKey(ctx, n).dupPath,
	}
}

func collectionKeyScalar(s string) string {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "[]{},:\"*\n") {
		return strconv.Quote(s)
	}
	return s
}

func (p *parser) parseMapValue(ctx *context, key ast.MapKeyNode, colonTk *Token) (ast.Node, error) {
	tk := ctx.currentToken()
	if tk == nil {
		return newNullNode(ctx, ctx.addNullValueToken(colonTk))
	}

	if ctx.isComment() {
		tk = ctx.nextNotCommentToken()
	}
	if ctx.isFlow && (tk.Type() == token.CollectEntryType || tk.Type() == token.SequenceEndType ||
		tk.Type() == token.MappingEndType) {
		// [ a: , b] <=
		// [ a: ] <=
		// [ ? &x a ] <=
		// { : } <=
		// The key of a pair without a ":" stands in for colonTk, and a tag
		// or an anchor makes it a group. The null follows the last token.
		return newNullNode(ctx, ctx.insertNullToken(lastGroupToken(colonTk)))
	}
	keyCol := key.GetToken().Position.Column
	keyLine := key.GetToken().Position.Line

	if tk.Column() != keyCol && tk.Line() == keyLine &&
		(tk.GroupType() == TokenGroupMapKey || tk.GroupType() == TokenGroupMapKeyValue || p.isBlockCollectionKey(ctx, tk)) {
		// a: b:
		//    ^
		//
		// a: b: c
		//    ^
		//
		// The "?" of a flow collection key stays out of a group, so
		// the check names it.
		// a: ? [b]
		//    ^
		return nil, errors.ErrSyntax("mapping value is not allowed in this context", tk.RawToken())
	}

	if ctx.isFlow && tk.Type() != token.LiteralType && tk.Type() != token.FoldedType &&
		!isTagWithoutValue(ctx) {
		// {x: [? a
		//  b: c]} <=
		//
		// A flow collection ignores the column of a value. So a value at
		// or left of the column of its key belongs to the key. A block
		// scalar header and a tag without a value keep the column rules
		// below. The scanner copy refuses a block scalar in a flow collection.
		if keyTk := pairKeyInValue(ctx); keyTk != nil {
			// [a:
			//   c: d] <=
			return nil, newPairKeyError(keyTk)
		}
		return p.parseToken(ctx, ctx.currentToken())
	}

	if tk.Column() == keyCol && p.isBlockMapToken(ctx, tk) {
		// in this case,
		// ----
		// key: <value does not defined>
		// next
		return newNullNode(ctx, ctx.insertNullToken(colonTk))
	}

	// niceyaml: the anchor branches compare the node after the comment
	// lines below the anchor, so a comment line does not change the value
	// of the anchor. Go-yaml compares the comment, so it gives the anchor
	// a null below a comment left of the key, and it then refuses the
	// deeper content below the comment.
	//
	// x:
	//   a: &x
	// # c
	//     b: 1 <=
	if tk.Line() == keyLine && tk.GroupType() == TokenGroupAnchorName &&
		ctx.nextNotCommentToken().Column() == keyCol && p.isBlockMapToken(ctx, ctx.nextNotCommentToken()) {
		// in this case,
		// ----
		// key: &anchor
		// next
		group := &TokenGroup{
			Type:   TokenGroupAnchor,
			Tokens: []*Token{tk, ctx.createImplicitNullToken(tk)},
		}
		anchor, err := p.parseAnchor(ctx.withGroup(group), group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return anchor, nil
	}

	// niceyaml: an anchor without a node at the end of a document groups
	// with an implicit null, and YAML refuses it at the column of the key
	// as it refuses any other anchor there.
	if tk.Column() <= keyCol && (tk.GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tk)) {
		// key: <value does not defined>
		// &anchor
		return nil, errors.ErrSyntax("anchor is not allowed in this context", tk.RawToken())
	}
	if tk.Column() <= keyCol && tk.Type() == token.TagType {
		// key: <value does not defined>
		// !!tag
		return nil, errors.ErrSyntax("tag is not allowed in this context", tk.RawToken())
	}

	if tk.Column() < keyCol {
		// in this case,
		// ----
		//   key: <value does not defined>
		// next
		return newNullNode(ctx, ctx.insertNullToken(colonTk))
	}

	if tk.Line() == keyLine && tk.GroupType() == TokenGroupAnchorName &&
		ctx.nextNotCommentToken().Column() < keyCol {
		// in this case,
		// ----
		//   key: &anchor
		// next
		group := &TokenGroup{
			Type:   TokenGroupAnchor,
			Tokens: []*Token{tk, ctx.createImplicitNullToken(tk)},
		}
		anchor, err := p.parseAnchor(ctx.withGroup(group), group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return anchor, nil
	}

	if !ctx.isFlow && tk.Column() == keyCol &&
		(tk.Type() != token.SequenceEntryType || colonTk.Type() != token.MappingValueType) &&
		(colonTk.Type() != token.MappingValueType || tk.Line() > colonTk.Line()) {
		// in this case,
		// ----
		// key: <value does not defined>
		// next
		//
		// ? key
		// next
		//
		// The value of a block key cannot start on a later line at the
		// column of the key. A "-" there holds the value only after a
		// ":". So the key takes a null, and the caller refuses the node,
		// because the node does not start a pair.
		return newNullNode(ctx, ctx.insertNullToken(colonTk))
	}

	if props, next := p.scalarTagProperties(ctx, keyCol); !ctx.isFlow && props != nil &&
		(next == nil || next.Line() != props[len(props)-1].Line() &&
			(next.Column() < keyCol || next.Column() == keyCol && p.isBlockMapToken(ctx, next))) {
		// a: &x !!str
		// b: c
		//
		// The tag has no content, so it holds a null, as it does at the
		// end of the document.
		return p.parseEmptyScalarTagNode(ctx, props)
	}

	// niceyaml: node properties without content leave the value of the key
	// empty when the next node stands on a later line at or left of the
	// column of the key. YAML reads that node outside the value, as it
	// reads a node there after a bare ":". A "-" at the column of the key
	// holds the value after a ":". The properties take a null. A key at the
	// column of the key starts the next entry, and the caller refuses any
	// other node at that column, because the node does not start a pair.
	// A node left of that column belongs to a collection around the key.
	// Go-yaml reads the node as the content of the properties, so it reads
	// "a: !t\nb: 1" as {a: {b: 1}} and "a: &x\nfoo" as {a: foo}.
	//
	// a: !t
	// b: 1 <=
	//
	// a: &x
	// foo <=
	//
	// An anchor alone on such a line would start an implicit key that
	// spans lines, which YAML refuses.
	//
	// a: !t
	// &x <=
	// b: 1
	if at, next := emptyProperties(ctx, tk.Line(), keyCol); !ctx.isFlow && next != nil {
		if next.Column() <= keyCol && (next.GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(next)) {
			return nil, errors.ErrSyntax("anchor is not allowed in this context", next.RawToken())
		}
		if next.Column() < keyCol || (next.Column() == keyCol &&
			(next.Type() != token.SequenceEntryType || colonTk.Type() != token.MappingValueType)) {
			insertNullAfter(ctx, at)
		}
	}

	value, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if err := p.validateAnchorValueInMapOrSeq(value, keyCol); err != nil {
		return nil, err
	}
	return value, nil
}

// niceyaml: emptyProperties reads the node properties that start on line
// at the current token, past comments. It returns the index of their last
// property and the first token after them that is not a comment. A
// property on a later line right of col, the column of the key or the
// "-", belongs to the same properties. It returns -1 and nil when no
// property starts there, or when no token follows the properties. It also
// returns them when a token that is not a property shares the line of the
// last property, as in "&x b: 1".
func emptyProperties(ctx *context, line, col int) (int, *Token) {
	ref := ctx.tokenRef
	last := -1
	i := ref.idx
	for ; i < ref.size; i++ {
		t := ref.tokens[i]
		if t.Type() == token.CommentType {
			continue
		}
		if isNodeProperty(t) && (t.Line() == line || t.Column() > col) {
			last = i
			line = t.Line()
			continue
		}
		if t.Line() == line {
			return -1, nil
		}
		break
	}
	if last < 0 || i >= ref.size {
		return -1, nil
	}
	return last, ref.tokens[i]
}

// niceyaml: insertNullAfter inserts an implicit null token right after the
// token at index at, and keeps the current token. The null stays out of the
// chain of the raw tokens, as the null of an anchor alone before the next
// entry does, because the text does not hold it.
func insertNullAfter(ctx *context, at int) {
	ref := ctx.tokenRef
	base := ref.tokens[at]
	if base.Group != nil {
		base = base.Group.Last()
	}
	rest := append([]*Token{ctx.createImplicitNullToken(base)}, ref.tokens[at+1:ref.size]...)
	ref.tokens = append(ref.tokens[:at+1], rest...)
	ref.size = len(ref.tokens)
}

// pairKeyInValue returns the token that starts a key in the value of a
// pair of a flow sequence, or nil. The value starts at the current token,
// past comments, anchors, and tags without a group. The single pair of a
// flow sequence holds one key. So such a key is a second key of the pair,
// as in "[a:\n c: d]" and "[a: &x\n c: d]". Go-yaml reads a key at the
// column of the first key into the pair. Without this check, the flow
// branch of parseMapValue reads a key at any column as a block mapping in
// the value of the pair. A "?" after node properties is left to
// explicitKeyAfterProperties, which names the properties.
func pairKeyInValue(ctx *context) *Token {
	if !ctx.flowSequence {
		return nil
	}
	props := false
	for i := ctx.tokenRef.idx; i < ctx.tokenRef.size; i++ {
		tk := ctx.tokenRef.tokens[i]
		switch {
		case tk.Type() == token.CommentType:
		case isNodeProperty(tk):
			props = true
		case tk.Type() == token.MappingKeyType:
			if props {
				return nil
			}
			return tk
		case tk.GroupType() == TokenGroupMapKey, tk.GroupType() == TokenGroupMapKeyValue:
			return tk
		default:
			return nil
		}
	}
	return nil
}

// isTagWithoutValue reports whether the node properties at the current
// token hold a tag, and the end of the tokens follows them, as in
// "[a:\n !t]". Go-yaml's lexer reads the "]" of that text into the tag, so
// no token follows the tag. The column rules then refuse the tag at its
// own position.
func isTagWithoutValue(ctx *context) bool {
	hasTag := false
	for i := ctx.tokenRef.idx; i < ctx.tokenRef.size; i++ {
		tk := ctx.tokenRef.tokens[i]
		switch {
		case tk.Type() == token.CommentType, tk.GroupType() == TokenGroupAnchorName:
		case tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
			hasTag = true
		default:
			return false
		}
	}
	return hasTag
}

// endsEmptyFlowNode reports whether a "," or the end of a flow collection
// follows the properties of a node, as in "[&x]" and "{a: &x # c\n}". It
// looks at the current token, or past the comments there. The node is
// then empty. The ":" after the properties of an explicit key, as in
// "{? &x : b}", leaves the node empty too.
func endsEmptyFlowNode(ctx *context) bool {
	return ctx.isFlow && endsPropertiesNode(ctx, skipComments(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx))
}

// endsPropertiesNode reports whether the token at index i of the tokens of
// ctx ends the node of the properties before it. A "," or the end of a
// flow collection does. So does the ":" after the properties of an
// explicit key in a flow collection, as in "{? &x : b}", which the token
// groups leave alone. The ":" after the properties of an implicit key
// that starts an entry of a flow collection ends the node too, as in
// "{&x : b}". A ":" that a token group holds after a tag, as in
// "[a: !t : b]", does not end the node.
func endsPropertiesNode(ctx *context, i int) bool {
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	if i >= len(tokens) {
		return false
	}
	tk := tokens[i]
	if endsFlowNode(tk) {
		return true
	}
	if tk.GroupType() != TokenGroupNone || tk.Type() != token.MappingValueType {
		return false
	}
	start := keyPropertiesStart(tokens, i)
	return followsKeyProperties(tokens, i) || start < i && startsFlowEntry(tokens, start)
}

// parseEmptyFlowNode parses the empty node that endsEmptyFlowNode finds
// after an anchor. prop is the token group of the anchor name. The node is
// a null one column after the start of prop, where go-yaml places the null
// of an anchor without a value in a block mapping. The null takes the
// comments before the ",", the ":" of an explicit key, or the end of the
// collection.
func (p *parser) parseEmptyFlowNode(ctx *context, prop *Token) (ast.Node, error) {
	comment := p.parseHeadComment(ctx)
	null, err := newNullNode(ctx, ctx.createImplicitNullToken(prop))
	if err != nil {
		return nil, err
	}
	if err := setHeadComment(comment, null); err != nil {
		return nil, err
	}
	return null, nil
}

// parseEmptyTaggedAnchor parses the anchor at tk, which a secondary scalar
// tag precedes and a ",", the ":" after the properties of an explicit key,
// or the end of a flow collection follows, as in "[!!str &x ]" and
// "{? !!int &x : b}". The anchor holds the default value of the tag, or
// a null under a converting tag such as "!!int", and that node takes the
// comments before that token. The node sits one column after the start
// of the anchor, as the null of an anchor without content does.
func (p *parser) parseEmptyTaggedAnchor(ctx *context, tagRawTk *token.Token, tk *Token) (ast.Node, error) {
	anchor, err := p.parseAnchorName(ctx.withGroup(tk.Group))
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	comment := p.parseHeadComment(ctx)
	value, err := newTagDefaultScalarValueNode(ctx, tk.RawToken(), tagRawTk, p.reservedTag(tagRawTk))
	if err != nil {
		return nil, err
	}
	if err := setHeadComment(comment, value); err != nil {
		return nil, err
	}
	anchor.Value = value
	moveAnchorNameComment(ctx, anchor)
	return anchor, nil
}

func (p *parser) validateAnchorValueInMapOrSeq(value ast.Node, col int) error {
	anchor, ok := value.(*ast.AnchorNode)
	if !ok {
		return nil
	}
	tag, ok := anchor.Value.(*ast.TagNode)
	if !ok {
		return nil
	}
	anchorTk := anchor.GetToken()
	tagTk := tag.GetToken()

	if anchorTk.Position.Line == tagTk.Position.Line {
		// key:
		//   &anchor !!tag
		//
		// - &anchor !!tag
		return nil
	}

	if tagTk.Position.Column <= col {
		// key: &anchor
		// !!tag
		//
		// - &anchor
		// !!tag
		return errors.ErrSyntax("tag is not allowed in this context", tagTk)
	}
	return nil
}

func (p *parser) parseAnchor(ctx *context, g *TokenGroup) (*ast.AnchorNode, error) {
	anchorNameGroup := g.First().Group
	anchor, err := p.parseAnchorName(ctx.withGroup(anchorNameGroup))
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if ctx.isTokenNotFound() {
		return nil, errors.ErrSyntax("could not find anchor value", anchor.GetToken())
	}

	value, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if second := anchorBelowTags(value); second != nil {
		// a: &x !t &y b <=
		//
		// niceyaml: a node holds one anchor at most, also with a tag
		// between the two anchors.
		return nil, errors.ErrSyntax("anchors cannot be used consecutively", second.GetToken())
	}
	anchor.Value = value
	moveAnchorNameComment(ctx, anchor)
	return anchor, nil
}

// anchorBelowTags returns value, the node after an anchor, when it is an
// anchor, or the anchor that the tags of value hold, as "&y" in
// "&x !t &y b". It returns nil when value holds no such anchor. YAML gives
// a node one anchor at most, so the parse refuses the anchor that
// anchorBelowTags returns.
func anchorBelowTags(value ast.Node) *ast.AnchorNode {
	for {
		switch n := value.(type) {
		case *ast.AnchorNode:
			return n
		case *ast.TagNode:
			value = n.Value
		default:
			return nil
		}
	}
}

func (p *parser) parseAnchorName(ctx *context) (*ast.AnchorNode, error) {
	anchor, err := newAnchorNode(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if ctx.isTokenNotFound() {
		return nil, errors.ErrSyntax("could not find anchor value", anchor.GetToken())
	}

	anchorName, err := p.parseScalarValue(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if anchorName == nil {
		return nil, errors.ErrSyntax("unexpected anchor. anchor name is not scalar value", ctx.currentToken().RawToken())
	}
	anchor.Name = anchorName
	return anchor, nil
}

// niceyaml: moveAnchorNameComment moves the comment group of the name of
// anchor to anchor, when the node of anchor prints on the line of the
// anchor outside a flow collection. The group holds the comment on the
// line of the anchor, as in "a: &x # l\n  1". Go-yaml writes the group of
// the name right after the name and then the node on the same line, so the
// comment takes the node, as in "a: &x # l 1". Go-yaml does not write the
// comment of an anchor, so the tree prints "a: &x 1".
//
// A block collection starts a line of its own after the anchor, and a
// node without text, such as an implicit null, writes nothing after the
// name. Those keep the comment on the name, where it ends its line. A tag
// above a block collection goes on the line of the anchor, so the comment
// moves off the name of "a: &x # l\n  !t\n  b: 1". An anchor that holds
// a comment group keeps it, and its name keeps its own.
func moveAnchorNameComment(ctx *context, anchor *ast.AnchorNode) {
	if ctx.isFlow || anchor.Name == nil || anchor.Name.GetComment() == nil || anchor.GetComment() != nil {
		return
	}
	switch v := anchor.Value.(type) {
	case nil:
		return
	case *ast.SequenceNode:
		if !v.IsFlowStyle {
			return
		}
	case *ast.MappingNode:
		if !v.IsFlowStyle {
			return
		}
	}
	if anchor.Value.String() == "" {
		return
	}
	comment := anchor.Name.GetComment()
	_ = anchor.Name.SetComment(nil)
	_ = anchor.SetComment(comment)
}

func (p *parser) parseAlias(ctx *context) (*ast.AliasNode, error) {
	alias, err := newAliasNode(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if ctx.isTokenNotFound() {
		return nil, errors.ErrSyntax("could not find alias value", alias.GetToken())
	}

	aliasName, err := p.parseScalarValue(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if aliasName == nil {
		return nil, errors.ErrSyntax("unexpected alias. alias name is not scalar value", ctx.currentToken().RawToken())
	}
	alias.Value = aliasName
	return alias, nil
}

func (p *parser) parseLiteral(ctx *context) (*ast.LiteralNode, error) {
	node, err := newLiteralNode(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	ctx.goNext() // skip literal/folded token

	tk := ctx.currentToken()
	if tk == nil {
		value, err := newStringNode(ctx, &Token{Token: token.New("", "", node.Start.Position)})
		if err != nil {
			return nil, err
		}
		node.Value = value
		return node, nil
	}
	value, err := p.parseToken(ctx, tk)
	if err != nil {
		return nil, err
	}
	str, ok := value.(*ast.StringNode)
	if !ok {
		return nil, errors.ErrSyntax("unexpected token. required string token", value.GetToken())
	}
	node.Value = str
	return node, nil
}

func (p *parser) parseScalarTag(ctx *context) (*ast.TagNode, error) {
	tag, err := p.parseTag(ctx)
	if err != nil {
		return nil, err
	}
	if tag.Value == nil {
		return nil, errors.ErrSyntax("specified not scalar tag", tag.GetToken())
	}
	if _, ok := tag.Value.(ast.ScalarNode); !ok {
		return nil, errors.ErrSyntax("specified not scalar tag", tag.GetToken())
	}
	return tag, nil
}

func (p *parser) parseTag(ctx *context) (*ast.TagNode, error) {
	tagTk := ctx.currentToken()
	tagRawTk := tagTk.RawToken()
	if err := p.checkTagHandle(tagRawTk); err != nil {
		return nil, err
	}
	node, err := newTagNode(ctx, tagTk)
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if err := explicitKeyAfterProperties(ctx, tagTk, "tag"); err != nil {
		// a: !!map ? b <=
		// !t ? b <=
		// [!t
		//  ? a : b] <=
		return nil, err
	}
	// niceyaml: YAML puts a line break between the properties of a block
	// sequence and its first "-". Go-yaml reads "k: !t - 1" as {k: [1]}.
	// The parser refuses a "-" right after a tag on its line, as the
	// scanner of internal/yamlscan does and as the parser refuses one
	// after an anchor.
	if tk := ctx.currentToken(); tk != nil && tk.Type() == token.SequenceEntryType && tk.Line() == tagTk.Line() {
		return nil, errors.ErrSyntax("sequence entries are not allowed after tag on the same line", tk.RawToken())
	}

	// niceyaml: when only comment lines follow the tag to the end of the
	// document, the tag has no value and holds an implicit null on its own
	// line. The comment lines stay for the caller, which files them as it
	// files the lines below a scalar. Go-yaml gives them to the null, so
	// they read as its line comment.
	//
	// a: !t
	// # c <=
	//
	// A flow collection keeps the head comment read. Only comment lines
	// can follow the tag there when the collection never closes, and the
	// refusal of that text stays the refusal of go-yaml.
	var (
		comment *ast.CommentGroupNode
		valueTk *Token
	)
	if ctx.isFlow || !onlyCommentsLeft(ctx) {
		comment = p.parseHeadComment(ctx)
		valueTk = ctx.currentToken()
	}

	tagValue, err := p.parseTagValue(ctx, tagRawTk, valueTk)
	if err != nil {
		return nil, err
	}
	if p.secondaryTagDirective != nil && strings.HasPrefix(tagRawTk.Value, "!!") {
		// %TAG !! tag:a,2000:
		// ---
		// a: !!int 3 <=
		//
		// The directive gives "!!" a custom prefix, so the tag takes the
		// directive, and its scalar content reads as a string. A tag with
		// another handle keeps its reading.
		node.Directive = p.secondaryTagDirective
		tagValue, err = stringUnderSecondaryTag(ctx, tagValue)
		if err != nil {
			return nil, err
		}
	} else if directive := p.coreDirective(tagRawTk.Value); directive != nil {
		// %TAG !e! tag:yaml.org,2002:
		// ---
		// a: !e!int 3 <=
		//
		// The directive maps the handle of the tag to the prefix of the
		// YAML core schema, so the tag names a core tag, as "!!int" does.
		// The tag takes the directive, so each reader after the parse
		// resolves the tag through it. The scalar keeps its type.
		node.Directive = directive
	}
	if err := setHeadComment(comment, tagValue); err != nil {
		return nil, err
	}
	if err := moveTagLineComment(ctx, node, tagValue); err != nil {
		return nil, err
	}
	node.Value = tagValue
	return node, nil
}

// onlyCommentsLeft reports whether every token from the current one to the
// end of the tokens is a comment.
func onlyCommentsLeft(ctx *context) bool {
	ref := ctx.tokenRef
	for i := ref.idx; i < ref.size; i++ {
		if ref.tokens[i].Type() != token.CommentType {
			return false
		}
	}
	return true
}

// checkTagHandle returns a syntax error at tk, a tag, when the tag starts
// with a named handle, such as "!e!" in "!e!int", that no %TAG directive
// of the document declares. YAML allows a named handle only under such a
// directive, and a directive governs only the document after it. Go-yaml
// reads such a tag as a local tag. The primary handle "!", the secondary
// handle "!!", and a verbatim tag such as "!<!bar>" need no directive.
func (p *parser) checkTagHandle(tk *token.Token) error {
	if p.anyTagHandle {
		return nil
	}
	handle := namedTagHandle(tk.Value)
	if handle == "" {
		return nil
	}
	if _, ok := p.tagDirectives[handle]; ok {
		return nil
	}
	// a: !e!int 3 <=
	//
	// %TAG !e! tag:a,2000:
	// --- !e!x
	// --- !e!y <=
	return errors.ErrSyntax(fmt.Sprintf("no %%TAG directive declares the tag handle %s", handle), tk)
}

// namedTagHandle returns the named handle that text, the text of a tag,
// starts with, such as "!e!" for "!e!int", or "" for a tag without one.
// A verbatim tag, such as "!<!bar>", has no handle.
func namedTagHandle(text string) string {
	if !strings.HasPrefix(text, "!") || strings.HasPrefix(text, "!<") {
		return ""
	}
	end := strings.IndexByte(text[1:], '!')
	if end < 1 {
		return ""
	}
	return text[:end+2]
}

// moveTagLineComment gives the line comment of tag to value, the implicit
// null of a tag without content in a block context, as in "a: !t # c".
// The printer does not write the comment of a tag, and a null writes its
// own comment after the tag. So the printed tree keeps the comment on the
// line of the tag. A null that already holds a comment keeps it, and the
// tag keeps its own.
//
// Inside a flow collection the tag keeps the comment. The printer writes
// the collection on one line, so a comment of the null there turns the
// rest of the line into comment text. The tag of the node of a block
// explicit key keeps the comment too, as in "? !t # c\n: b", because the
// printer writes the ":" of the key right after that node.
func moveTagLineComment(ctx *context, tag *ast.TagNode, value ast.Node) error {
	null, ok := value.(*ast.NullNode)
	if !ok || ctx.isFlow || null.GetToken().Type != token.ImplicitNullType {
		return nil
	}
	if ctx.explicitBlockKey {
		// ? !t # c
		// : b <=
		return nil
	}
	if null.GetComment() != nil || tag.GetComment() == nil {
		return nil
	}
	if err := null.SetComment(tag.GetComment()); err != nil {
		return err
	}
	tag.Comment = nil
	return nil
}

// stringUnderSecondaryTag returns value, the content of a "!!" tag under a
// custom "%TAG !!" prefix, with a typed scalar replaced by a string node of
// its token. The content of an anchor gets the same reading. An implicit
// null, a tag without content, stays a null.
func stringUnderSecondaryTag(ctx *context, value ast.Node) (ast.Node, error) {
	if anchor, ok := value.(*ast.AnchorNode); ok {
		// a: !!x &a 3 <=
		inner, err := stringUnderSecondaryTag(ctx, anchor.Value)
		if err != nil {
			return nil, err
		}
		anchor.Value = inner
		return anchor, nil
	}
	switch value.(type) {
	case *ast.NullNode, *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
	default:
		return value, nil
	}
	tk := value.GetToken()
	if tk.Type == token.ImplicitNullType {
		return value, nil
	}
	str, err := newStringNode(ctx, &Token{Token: tk})
	if err != nil {
		return nil, err
	}
	// The new token has no line comment, so the string takes the comment
	// of the typed node.
	if cm := value.GetComment(); cm != nil {
		if err := str.SetComment(cm); err != nil {
			return nil, err
		}
	}
	return str, nil
}

// reservedTag returns the reserved name of tag, such as "!!int" or
// "!!map", or "" for a tag that go-yaml does not reserve. A verbatim tag
// of the YAML core schema, such as "!<tag:yaml.org,2002:int>", gives its
// shorthand, and so does a tag whose %TAG handle maps to the prefix of
// that schema. Under a "%TAG !!" directive with a custom prefix, a "!!"
// tag names a tag of that prefix, so it returns "" for every "!!" tag.
// The tag then reads its content as "!!x" does.
func (p *parser) reservedTag(tag *token.Token) token.ReservedTagKeyword {
	if p.secondaryTagDirective != nil && strings.HasPrefix(tag.Value, "!!") {
		// %TAG !! tag:a,2000:
		// ---
		// !!map y <=
		return ""
	}
	return p.coreTag(tag.Value)
}

// coreTag returns the shorthand of text, the text of a tag, as
// [yamlscan.NodeTag] resolves it under the %TAG directive of the document
// for the handle of the tag. A text without such a directive resolves as
// [yamlscan.CoreTag] resolves it. Unlike reservedTag, it reads a "!!" tag
// by its text under every directive.
func (p *parser) coreTag(text string) token.ReservedTagKeyword {
	if directive := p.coreDirective(text); directive != nil {
		return yamlscan.NodeTag(&ast.TagNode{Start: &token.Token{Value: text}, Directive: directive})
	}
	return yamlscan.CoreTag(text)
}

// coreDirective returns the %TAG directive of the document that maps the
// handle of text, the text of a tag, to a prefix that makes the tag a tag
// of the YAML core schema, as "%TAG !e! tag:yaml.org,2002:" does for
// "!e!int". It returns nil when no directive does.
func (p *parser) coreDirective(text string) *ast.DirectiveNode {
	for _, directive := range p.tagDirectives {
		if yamlscan.CoreDirective(&ast.TagNode{Start: &token.Token{Value: text}, Directive: directive}) {
			return directive
		}
	}
	return nil
}

func (p *parser) parseTagValue(ctx *context, tagRawTk *token.Token, tk *Token) (ast.Node, error) {
	if tk == nil {
		return newNullNode(ctx, ctx.createImplicitNullToken(&Token{Token: tagRawTk}))
	}
	if endsBlockKeyProperties(ctx, ctx.tokenRef.idx) {
		// !t : b <=
		// !!null : b <=
		// !!seq : b <=
		//
		// The tag of an implicit key of a block mapping has no content
		// before the ":". "!!str", "!!binary", and "!!null" hold their
		// default value, and every other tag holds a null.
		switch p.reservedTag(tagRawTk) {
		case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag, token.TimestampTag, token.BooleanTag, token.NullTag:
			return newTagDefaultScalarValueNode(ctx, tagRawTk, tagRawTk, p.reservedTag(tagRawTk))
		}
		return newNullNode(ctx, ctx.createImplicitNullToken(&Token{Token: tagRawTk}))
	}
	if isOuterEmptyBlockKey(ctx, tk) {
		// a:
		//   !t
		// : b <=
		//
		// - !t
		// : b <=
		//
		// The ":" starts a pair with an empty key of a collection around
		// the node of the tag, so it cannot start the mapping of the tag.
		return nil, errors.ErrSyntax("found an invalid key for this map", tk.RawToken())
	}
	if !ctx.isFlow && tk.Type() == token.ImplicitNullType {
		// niceyaml: parseMapValue and parseSequenceValue give empty
		// properties a null when the next node stands at or left of the
		// column of the key or the "-". A collection tag holds that null,
		// as it does at the end of the document. So the next node stays
		// outside the tag, and the parse reads it at its own position.
		//
		// a: !!seq
		// b: 1 <=
		//
		// - !!set
		// - 1 <=
		switch p.reservedTag(tagRawTk) {
		case token.MappingTag, token.SetTag, token.SequenceTag, token.OrderedMapTag:
			null, err := newNullNode(ctx, tk)
			if err != nil {
				return nil, err
			}
			ctx.goNext()
			return null, nil
		}
	}
	switch p.reservedTag(tagRawTk) {
	case token.MappingTag, token.SetTag:
		if ctx.isFlow && endsPropertiesNode(ctx, ctx.tokenRef.idx) {
			// {a: !!map } <=
			// [? !!map , a] <=
			// {? !!map : a} <=
			//
			// The tag has no content, so it holds a null, as it does
			// in a block mapping.
			return newNullNode(ctx, ctx.createImplicitNullToken(&Token{Token: tagRawTk}))
		}
		if isEmptyBlockKeyNode(ctx, tk) {
			// ? !!map &x <=
			// : a
			//
			// The tag stands on the properties of an explicit key
			// without content, so it holds the null after them.
			return p.parseToken(ctx, tk)
		}
		if namesAnchor(tk) {
			// !!map &x {a: b} <=
			return p.parseCollectionTagAnchor(ctx, tagRawTk, tk)
		}
		if !p.isBlockMapToken(ctx, tk) {
			if node := anchoredNodeOnLine(tk); node != nil {
				// !!map &x b <=
				return nil, errors.ErrSyntax("could not find map", node)
			}
			return nil, errors.ErrSyntax("could not find map", tk.RawToken())
		}
		if tk.Type() == token.MappingStartType {
			return p.parseFlowMap(ctx.withFlow(true))
		}
		return p.parseMap(ctx)
	case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag, token.TimestampTag, token.BooleanTag, token.NullTag:
		if tk.Type() == token.CollectEntryType || tk.Type() == token.MappingValueType ||
			ctx.isFlow && endsFlowNode(tk) {
			return newTagDefaultScalarValueNode(ctx, tagRawTk, tagRawTk, p.reservedTag(tagRawTk))
		} else if ctx.isFlow && tk.GroupType() == TokenGroupAnchorName {
			if endsPropertiesNode(ctx, skipComments(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx+1)) {
				// [!!str &x ] <=
				// {a: !!int &x , b: c} <=
				// {? !!int &x : b} <=
				//
				// The anchor has no content, so it holds the default
				// value of the tag, or a null under a converting tag.
				// The parse stops on the ":", the ",", or the end of the
				// collection.
				return p.parseEmptyTaggedAnchor(ctx, tagRawTk, tk)
			}
		}
		if tk.GroupType() == TokenGroupAnchorName && endsBlockKeyProperties(ctx, ctx.tokenRef.idx+1) {
			// !!str &x : a <=
			//
			// The anchor of an implicit key of a block mapping has no
			// content before the ":", so it holds the default value of
			// the tag, or a null under a converting tag. The parse stops
			// on the ":".
			return p.parseEmptyTaggedAnchor(ctx, tagRawTk, tk)
		}
		if tk.Group == nil && (tk.Type() == token.SequenceStartType || tk.Type() == token.MappingStartType) {
			// a: !!str [1] <=
			// - !!null {b: 1} <=
			//
			// The tag holds a flow collection. The parse of the
			// collection ends past it, so the parse does not skip a
			// token after it, as it does after a scalar.
			return p.parseToken(ctx, tk)
		}
		if !ctx.isFlow && tk.Line() > tagRawTk.Position.Line &&
			(tk.Group == nil && (tk.Type() == token.SequenceEntryType || tk.Type() == token.MappingKeyType) ||
				tk.GroupType() == TokenGroupMapKey || tk.GroupType() == TokenGroupMapKeyValue) {
			// a: !!str
			//   - 1 <=
			//
			// - !!int
			//   b: 1 <=
			//
			// The tag holds the block collection on a line below it, as
			// it does when an anchor follows the tag. The parse of the
			// collection ends past it, so the parse does not skip a
			// token after it, as it does after a scalar. A "?" on the
			// line of the tag or in a flow collection stays refused.
			return p.parseToken(ctx, tk)
		}
		scalar, err := p.parseScalarValue(ctx, tk)
		if err != nil {
			return nil, err
		}
		if tk.GroupType() == TokenGroupAnchorName {
			// a: !!str &x [1] <=
			// b: 1
			//
			// parseScalarValue parses the value of an anchor that
			// stands apart from its value on the outer context, so
			// the parse already ends past the value. A skip here
			// drops the token group of b.
			return scalar, nil
		}
		ctx.goNext()
		return scalar, nil
	case token.SequenceTag, token.OrderedMapTag:
		if isEmptyBlockKeyNode(ctx, tk) {
			// ? !!seq &x <=
			// : a
			//
			// The tag stands on the properties of an explicit key
			// without content, so it holds the null after them.
			return p.parseToken(ctx, tk)
		}
		if namesAnchor(tk) {
			// !!seq &x [a] <=
			return p.parseCollectionTagAnchor(ctx, tagRawTk, tk)
		}
		if node := anchoredNodeOnLine(tk); node != nil {
			// !!seq &x b <=
			// [!!seq &x b] <=
			//
			// The refusal names the node, as it does without the anchor.
			// The messages are those of the parse after an empty
			// sequence.
			switch {
			case !ctx.isFlow:
				return nil, errors.ErrSyntax("value is not allowed in this context", node)
			case ctx.flowSequence:
				return nil, errors.ErrSyntax("',' or ']' must be specified", node)
			default:
				return nil, errors.ErrSyntax("',' or '}' must be specified", node)
			}
		}
		if tk.Type() == token.SequenceStartType {
			return p.parseFlowSequence(ctx.withFlowSequence())
		}
		return p.parseSequence(ctx)
	}
	if ctx.isFlow && endsPropertiesNode(ctx, ctx.tokenRef.idx) && !isCutVerbatimTag(tagRawTk) {
		// [!t ] <=
		// {a: !t , b: c} <=
		// {? !t : b} <=
		//
		// A "," or the end of a flow collection after the tag leaves
		// the tag on a null. So does the ":" after the tag of an
		// explicit key.
		return newNullNode(ctx, ctx.createImplicitNullToken(&Token{Token: tagRawTk}))
	}
	return p.parseToken(ctx, tk)
}

// niceyaml: namesAnchor reports whether tk is an anchor whose name starts
// on the line of its "&", right after it, or such an anchor without a node
// at the end of the document. The parse takes the token after a "&" as its
// name, even past a comment or a line break, so a "&" without such a name
// keeps the reading of the token after the tag.
func namesAnchor(tk *Token) bool {
	if isAnchoredImplicitNull(tk) {
		tk = tk.Group.First()
	}
	if tk.GroupType() != TokenGroupAnchorName || len(tk.Group.Tokens) != 2 {
		return false
	}
	amp, name := tk.Group.Tokens[0].RawToken(), tk.Group.Tokens[1].RawToken()
	return name.Type != token.CommentType && name.Position.Line == amp.Position.Line &&
		name.Position.Column == amp.Position.Column+1
}

// niceyaml: anchoredNodeOnLine returns the first token of the node that
// tk groups with an anchor that namesAnchor accepts, as in "&x b", where
// a scalar, an alias, or a second anchor stands on the line of the anchor.
// Such a node cannot be the collection of a !!map, !!set, !!seq, or !!omap
// tag, so the refusal names it and not the anchor. It returns nil for any
// other token, and for an anchor that holds a null or a "<<" merge key.
func anchoredNodeOnLine(tk *Token) *token.Token {
	if tk.GroupType() != TokenGroupAnchor || isAnchoredImplicitNull(tk) || isAnchoredMergeKey(tk) {
		return nil
	}
	if !namesAnchor(tk.Group.First()) {
		return nil
	}
	return tk.Group.Last().RawToken()
}

// niceyaml: parseCollectionTagAnchor parses tk, an anchor that namesAnchor
// accepts after tagRawTk, a !!map, !!set, !!seq, or !!omap tag, and the
// node of the anchor. YAML takes the tag and the anchor of a node in
// either order. Go-yaml wants the collection right after such a tag, so
// it refuses "!!map &x {a: b}" and "!!seq &x\n- a". The anchor holds the
// node that the tag would hold in its place, and the tag holds the
// anchor, so the tree keeps the order of the source. An anchor without a
// node holds a null, as the tag does without the anchor.
//
//	!!map &x {a: b} <=
//	a: !!seq &x <=
//	  - b
func (p *parser) parseCollectionTagAnchor(ctx *context, tagRawTk *token.Token, tk *Token) (ast.Node, error) {
	if isAnchoredImplicitNull(tk) {
		// a: !!map &x <=
		anchor, err := p.parseAnchor(ctx.withGroup(tk.Group), tk.Group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return anchor, nil
	}
	anchor, err := p.parseAnchorName(ctx.withGroup(tk.Group))
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if err := explicitKeyAfterProperties(ctx, tk, "anchor"); err != nil {
		// a: !!map &x ? b <=
		return nil, err
	}
	// The comment lines between the anchor and its node go to the node,
	// as they do after a tag.
	var (
		comment *ast.CommentGroupNode
		valueTk *Token
	)
	if ctx.isFlow || !onlyCommentsLeft(ctx) {
		comment = p.parseHeadComment(ctx)
		valueTk = ctx.currentToken()
	}
	value, err := p.parseTagValue(ctx, tagRawTk, valueTk)
	if err != nil {
		return nil, err
	}
	if second := anchorBelowTags(value); second != nil {
		// !!map &x &y {a: b} <=
		return nil, errors.ErrSyntax("anchors cannot be used consecutively", second.GetToken())
	}
	if err := setHeadComment(comment, value); err != nil {
		return nil, err
	}
	anchor.Value = value
	moveAnchorNameComment(ctx, anchor)
	return anchor, nil
}

func (p *parser) parseFlowSequence(ctx *context) (*ast.SequenceNode, error) {
	node, err := newSequenceNode(ctx, ctx.currentToken(), true)
	if err != nil {
		return nil, err
	}
	ctx.goNext() // skip SequenceStart token

	isFirst := true
	for ctx.next() {
		// niceyaml: comment lines can stand before and after each "," and
		// before the "]", as in "[1\n# c\n, 2]" and "[1,\n# c\n]". The
		// entry after them takes them as its head comment, and the
		// sequence takes those before the "]" as its foot comment.
		// Go-yaml refuses them, except after a "," or the "[" before an
		// entry.
		before := p.parseFlowComments(ctx)
		tk := ctx.currentToken()
		if tk.Type() == token.SequenceEndType {
			node.End = tk.RawToken()
			node.FootComment = flowFootComment(seqFootPath(node), before, nil, nil)
			break
		}

		var (
			entryTk *Token
			after   []*token.Token
		)
		if tk.Type() == token.CollectEntryType {
			if isFirst {
				return nil, errors.ErrSyntax("expected sequence element, but found ','", tk.RawToken())
			}
			entryTk = tk
			ctx.goNext()
			after = p.parseFlowComments(ctx)
		} else if !isFirst {
			return nil, errors.ErrSyntax("',' or ']' must be specified", tk.RawToken())
		}

		if tk := ctx.currentToken(); tk.Type() == token.SequenceEndType {
			// this case is here: "[ elem, ]".
			// In this case, ignore the last element and break sequence parsing.
			node.End = tk.RawToken()
			// niceyaml: a line comment after the last "," is the foot
			// comment of the sequence, as in "[a, # c\n]", with the
			// comment lines around the ",". It takes the path of the last
			// value, as the foot comment of a block sequence does. Go-yaml
			// drops it.
			node.FootComment = flowFootComment(seqFootPath(node), before, entryTk, after)
			break
		}

		if ctx.isTokenNotFound() {
			break
		}

		ctx := ctx.withIndex(uint(len(node.Values)))
		var value ast.Node
		if p.startsFlowCollectionKey(ctx) {
			// A single pair, as in "[? {a: b}: c]".
			mapValue, err := p.parseFlowCollectionKeyValue(ctx, nil)
			if err != nil {
				return nil, err
			}
			pair, err := newMappingNode(ctx, &Token{Token: mapValue.GetToken()}, false, mapValue)
			if err != nil {
				return nil, err
			}
			value = pair
		} else if startsPropertiesKey(ctx.tokenRef.tokens[:ctx.tokenRef.size], ctx.tokenRef.idx) {
			// A single pair whose key holds only properties, as in
			// "[!t : b]". The key stands on the line of its ":".
			mapValue, err := p.parsePropertiesKeyValue(ctx, ctx, nil)
			if err != nil {
				return nil, err
			}
			pair, err := newMappingNode(ctx, &Token{Token: mapValue.GetToken()}, false, mapValue)
			if err != nil {
				return nil, err
			}
			value = pair
		} else if p.startsEmptyKey(ctx) {
			// A single pair with an empty key, as in "[: b]".
			mapValue, err := p.parseEmptyKeyValue(ctx, nil)
			if err != nil {
				return nil, err
			}
			pair, err := newMappingNode(ctx, &Token{Token: mapValue.GetToken()}, false, mapValue)
			if err != nil {
				return nil, err
			}
			value = pair
		} else {
			v, err := p.parseToken(ctx, ctx.currentToken())
			if err != nil {
				return nil, err
			}
			value = v
		}
		if len(before) != 0 || len(after) != 0 {
			if err := addHeadComment(ast.CommentGroup(append(before, after...)), value); err != nil {
				return nil, err
			}
		}
		node.Values = append(node.Values, value)
		seqEntry := ast.SequenceEntry(entryTk.RawToken(), value, nil)
		if err := setLineComment(ctx, seqEntry, entryTk); err != nil {
			return nil, err
		}
		seqEntry.SetPath(ctx.path)
		node.Entries = append(node.Entries, seqEntry)

		isFirst = false
	}
	if node.End == nil {
		return nil, errors.ErrSyntax("sequence end token ']' not found", node.Start)
	}

	// set line comment if exists. e.g.) ] # comment
	// The comment joins the comment after the opening bracket, when
	// the node holds one.
	if err := addLineComment(ctx, node, ctx.currentToken()); err != nil {
		return nil, err
	}
	ctx.goNext() // skip sequence end token.
	return node, nil
}

// seqFootPath returns the path of the foot comment of the flow sequence
// n: the path of its last value, as parseSequence gives it, or the path
// of n when it holds no value.
func seqFootPath(n *ast.SequenceNode) string {
	if len(n.Values) == 0 {
		return n.GetPath()
	}
	return n.Values[len(n.Values)-1].GetPath()
}

// startsFlowCollectionKey reports whether the entry of a flow sequence at
// the current token is a single pair whose key starts with a "?" that
// isFlowCollectionKey accepts.
func (p *parser) startsFlowCollectionKey(ctx *context) bool {
	return p.isFlowCollectionKey(ctx.currentToken())
}

// startsEmptyKey reports whether the entry of a flow sequence at the
// current token is a single pair with an empty key. Its first token is a
// ":" that the token groups leave alone.
func (p *parser) startsEmptyKey(ctx *context) bool {
	tk := ctx.currentToken()
	return tk != nil && tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingValueType
}

// parseEmptyKeyValue parses a pair whose key is empty: the single pair of
// a flow sequence, as in "[: b]", a pair of a flow mapping, as in "{: b}"
// and "{a: b, : c}", or a pair of a block mapping, as in ": b" and
// "a: b\n: c". The current token is the ":" of the pair. entryTk is the
// "," before a pair of a flow mapping, or nil. The key takes a null at the
// position of the ":". The value follows the ":". In a flow collection,
// the value takes a null one column after the ":" when a "," or the end
// of the collection follows the ":", as in "[a, : ]" and "{:}".
func (p *parser) parseEmptyKeyValue(ctx *context, entryTk *Token) (*ast.MappingValueNode, error) {
	colonTk := ctx.currentToken()
	pos := *colonTk.RawToken().Position
	nullTk := token.New("null", " null", &pos)
	nullTk.Type = token.ImplicitNullType
	keyTk := &Token{Token: nullTk}
	ctx.insertToken(keyTk)
	ctx.goNext()
	key, err := newNullNode(ctx, keyTk)
	if err != nil {
		return nil, err
	}
	keyPath := p.withKey(ctx, key).path
	key.SetPath(keyPath)
	dk := p.duplicateKey(ctx, key)
	if err := p.validateMapKey(ctx, key, dk, colonTk); err != nil {
		return nil, err
	}
	p.pathMap[dk] = key

	ctx = p.withKey(ctx, key)
	ctx.goNext() // skip mapping value token
	if ctx.isFlow && !ctx.flowSequence {
		// {: "a": b} <=
		if err := flowValueKeyError(ctx); err != nil {
			return nil, err
		}
	}
	value, err := p.parseMapValue(ctx, key, colonTk)
	if err != nil {
		return nil, err
	}
	return newMappingValueNode(ctx, colonTk, entryTk, key, value)
}

func (p *parser) parseSequence(ctx *context) (*ast.SequenceNode, error) {
	seqTk := ctx.currentToken()
	var (
		seqNode *ast.SequenceNode
		err     error
	)
	if seqTk.Type() == token.SequenceEntryType {
		seqNode, err = newSequenceNode(ctx, seqTk, false)
		if err != nil {
			return nil, err
		}
	} else {
		// niceyaml: a "!!seq" or "!!omap" tag without content holds an
		// empty sequence that starts at the token after the tag, as in
		// "{!!seq\n  } # c". The line comment of that token belongs to
		// the node of the token, such as the flow mapping of the "}".
		// The empty sequence does not take a copy of it.
		seqNode = ast.Sequence(seqTk.RawToken(), false)
		seqNode.SetPath(ctx.path)
	}

	tk := seqTk
	for tk.Type() == token.SequenceEntryType && tk.Column() == seqTk.Column() {
		seqTk := tk
		headComment := p.parseHeadComment(ctx)
		ctx.goNext() // skip sequence entry token

		ctx := ctx.withIndex(uint(len(seqNode.Values)))
		value, err := p.parseSequenceValue(ctx.withBlockCol(seqTk.Column()), seqTk)
		if err != nil {
			return nil, err
		}
		seqEntry := ast.SequenceEntry(seqTk.RawToken(), value, headComment)
		if err := setLineComment(ctx, seqEntry, seqTk); err != nil {
			return nil, err
		}
		seqEntry.SetPath(ctx.path)
		seqNode.ValueHeadComments = append(seqNode.ValueHeadComments, valueHeadComment(ctx, seqNode, seqTk, headComment))
		seqNode.Values = append(seqNode.Values, value)
		seqNode.Entries = append(seqNode.Entries, seqEntry)

		if ctx.isComment() {
			tk = ctx.nextNotCommentToken()
		} else {
			tk = ctx.currentToken()
		}
	}
	if ctx.isComment() {
		footCol := seqTk.Column()
		if ctx.path == "$" && !ctx.isFlow {
			//   - 1
			// # c <=
			//
			// Comment lines after a block sequence at the root close the
			// document. The sequence takes them at any column, so an
			// indented root files them as a root at column 0 does.
			footCol = 0
		}
		if footCol <= ctx.currentToken().Column() {
			// If the comment is in the same or deeper column as the last element column in sequence value,
			// treat it as a footer comment for the last element.
			seqNode.FootComment = p.parseFootComment(ctx, footCol)
			if len(seqNode.Values) != 0 {
				seqNode.FootComment.SetPath(seqNode.Values[len(seqNode.Values)-1].GetPath())
			}
		}
	}
	return seqNode, nil
}

// valueHeadComment returns the head comment of the item after seqTk, a
// "-" of seqNode, for ValueHeadComments. That is head, the comment lines
// above the "-", except after a later "-" with a comment on its line, as
// in "- 1\n- # c\n  - 2". The item then takes the lines of head and that
// comment, in this order. The printer and the comment maps read the
// comment of a later item only from ValueHeadComments. They read the
// comment after the first "-" from the sequence, which newSequenceNode
// gives it. The entry keeps head and the comment too, so the text of the
// sequence for an unmarshaler writes the comment after the "-".
func valueHeadComment(ctx *context, seqNode *ast.SequenceNode, seqTk *Token, head *ast.CommentGroupNode) *ast.CommentGroupNode {
	if len(seqNode.Values) == 0 || seqTk.LineComment == nil {
		return head
	}
	var tks []*token.Token
	if head != nil {
		for _, c := range head.Comments {
			tks = append(tks, c.Token)
		}
	}
	tks = append(tks, seqTk.LineComment)
	group := ast.CommentGroup(tks)
	group.SetPath(ctx.path)
	return group
}

func (p *parser) parseSequenceValue(ctx *context, seqTk *Token) (ast.Node, error) {
	tk := ctx.currentToken()
	if tk == nil {
		return newNullNode(ctx, ctx.addNullValueToken(seqTk))
	}

	if ctx.isComment() {
		tk = ctx.nextNotCommentToken()
	}
	seqCol := seqTk.Column()
	seqLine := seqTk.Line()

	if tk.Column() == seqCol && tk.Type() == token.SequenceEntryType {
		// in this case,
		// ----
		// - <value does not defined>
		// -
		return newNullNode(ctx, ctx.insertNullToken(seqTk))
	}

	// niceyaml: the anchor branches compare the node after the comment
	// lines below the anchor, so a comment line does not change the value
	// of the anchor. Go-yaml compares the comment, so it gives the anchor
	// a null below a comment left of the "-", and it then refuses the
	// deeper content below the comment.
	//
	// x:
	//   - &x
	// # c
	//     - 1 <=
	if tk.Line() == seqLine && tk.GroupType() == TokenGroupAnchorName &&
		ctx.nextNotCommentToken().Column() == seqCol && ctx.nextNotCommentToken().Type() == token.SequenceEntryType {
		// in this case,
		// ----
		// - &anchor
		// -
		group := &TokenGroup{
			Type:   TokenGroupAnchor,
			Tokens: []*Token{tk, ctx.createImplicitNullToken(tk)},
		}
		anchor, err := p.parseAnchor(ctx.withGroup(group), group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return anchor, nil
	}

	// niceyaml: an anchor without a node at the end of a document groups
	// with an implicit null, and YAML refuses it at the column of the "-"
	// as it refuses any other anchor there.
	if tk.Column() <= seqCol && (tk.GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tk)) {
		// - <value does not defined>
		// &anchor
		return nil, errors.ErrSyntax("anchor is not allowed in this sequence context", tk.RawToken())
	}
	if tk.Column() <= seqCol && tk.Type() == token.TagType {
		// - <value does not defined>
		// !!tag
		return nil, errors.ErrSyntax("tag is not allowed in this sequence context", tk.RawToken())
	}

	if tk.Column() < seqCol || (tk.Column() == seqCol && tk.Line() != seqLine) {
		// in this case,
		// ----
		//   - <value does not defined>
		// next
		return newNullNode(ctx, ctx.insertNullToken(seqTk))
	}

	if tk.Line() == seqLine && tk.GroupType() == TokenGroupAnchorName &&
		ctx.nextNotCommentToken().Column() < seqCol {
		// in this case,
		// ----
		//   - &anchor
		// next
		group := &TokenGroup{
			Type:   TokenGroupAnchor,
			Tokens: []*Token{tk, ctx.createImplicitNullToken(tk)},
		}
		anchor, err := p.parseAnchor(ctx.withGroup(group), group)
		if err != nil {
			return nil, err
		}
		ctx.goNext()
		return anchor, nil
	}

	if props, next := p.scalarTagProperties(ctx, seqCol); props != nil &&
		(next == nil || next.Line() != props[len(props)-1].Line() && next.Column() <= seqCol) {
		// - &x !!str
		// - a
		//
		// The tag has no content, so it holds a null, as it does at the
		// end of the document.
		return p.parseEmptyScalarTagNode(ctx, props)
	}

	// niceyaml: node properties without content leave the item empty when
	// the next node stands on a later line at or left of the column of the
	// "-". YAML reads that node outside the item. The properties take a
	// null. Go-yaml reads the node as the content of the properties, so it
	// reads "- !t\n- 1" as [[1]] and "r0:\n- &x\nr1: 1" as
	// {r0: [{r1: 1}]}. An anchor alone on such a line would start an
	// implicit key that spans lines, which YAML refuses.
	//
	// - !t
	// - 1 <=
	if at, next := emptyProperties(ctx, tk.Line(), seqCol); !ctx.isFlow && next != nil && next.Column() <= seqCol {
		if next.GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(next) {
			// - !t
			// &x <=
			// - 1
			return nil, errors.ErrSyntax("anchor is not allowed in this context", next.RawToken())
		}
		insertNullAfter(ctx, at)
	}

	value, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if err := p.validateAnchorValueInMapOrSeq(value, seqCol); err != nil {
		return nil, err
	}
	return value, nil
}

// scalarTagProperties returns the properties at the current token, past
// comments, when they end in a secondary scalar tag such as "!!str"
// outside a token group, as in "!!str" and "&x !!str". An anchor can
// stand before the tag, and comment lines can stand between the anchor
// and the tag. The properties hold the anchor and the tag without those
// comments. A tag on a later line than its anchor must stand right of
// col, the column of the "-" or the key, as the content of the node must.
// It also returns the first token after the tag, past comments, or nil at
// the end of the tokens. Properties that do not end in such a tag give
// nil and nil. A tag whose %TAG handle maps to the prefix of the YAML
// core schema, such as "!e!str" under "%TAG !e! tag:yaml.org,2002:",
// counts as its shorthand.
func (p *parser) scalarTagProperties(ctx *context, col int) (props []*Token, next *Token) {
	tokens := ctx.tokenRef.tokens[:ctx.tokenRef.size]
	start := skipComments(tokens, ctx.tokenRef.idx)
	i := start
	if i < len(tokens) && tokens[i].GroupType() == TokenGroupAnchorName {
		i = skipComments(tokens, i+1)
	}
	if i >= len(tokens) || !isReservedScalarTag(tokens[i], p.coreTag) {
		return nil, nil
	}
	if i > start && tokens[i].Line() != tokens[start].Line() && tokens[i].Column() <= col {
		// - &x
		// !!str
		return nil, nil
	}
	props = []*Token{tokens[i]}
	if i > start {
		props = []*Token{tokens[start], tokens[i]}
	}
	if j := skipComments(tokens, i+1); j < len(tokens) {
		next = tokens[j]
	}
	return props, next
}

// parseEmptyScalarTagNode parses props, the properties that
// scalarTagProperties returns, as a node without content in a block
// collection. The comments before props become the head comment of the
// node. The comments between the anchor and the tag become the head
// comment of the tag, as they do when the tag has content. The parse
// reads only props, so the tag holds a null, as it does at the end of the
// document. The parse stops after the tag.
func (p *parser) parseEmptyScalarTagNode(ctx *context, props []*Token) (ast.Node, error) {
	cm := p.parseHeadComment(ctx)
	group := &TokenGroup{Tokens: props}
	value, err := p.parseToken(ctx.withGroup(group), group.First())
	if err != nil {
		return nil, err
	}
	if anchor, ok := value.(*ast.AnchorNode); ok && len(props) > 1 {
		// &x
		// # c <=
		// !!str
		ctx.goNext()
		if err := setHeadComment(p.parseHeadComment(ctx), anchor.Value); err != nil {
			return nil, err
		}
	}
	ctx.goNext()
	if err := setHeadComment(cm, value); err != nil {
		return nil, err
	}
	return value, nil
}

func (p *parser) parseDirective(ctx *context, g *TokenGroup) (*ast.DirectiveNode, error) {
	directiveNameGroup := g.First().Group
	directive, err := p.parseDirectiveName(ctx.withGroup(directiveNameGroup))
	if err != nil {
		return nil, err
	}

	switch directive.Name.String() {
	case "YAML":
		if len(g.Tokens) != 2 {
			return nil, errors.ErrSyntax("unexpected format YAML directive", g.First().RawToken())
		}
		valueTk := g.Tokens[1]
		valueRawTk := valueTk.RawToken()
		value := valueRawTk.Value
		ver, exists := yamlVersionMap[value]
		if !exists {
			return nil, errors.ErrSyntax(fmt.Sprintf("unknown YAML version %q", value), valueRawTk)
		}
		if p.yamlVersion != "" {
			return nil, errors.ErrSyntax("YAML version has already been specified", valueRawTk)
		}
		p.yamlVersion = ver
		versionNode, err := newStringNode(ctx, valueTk)
		if err != nil {
			return nil, err
		}
		directive.Values = append(directive.Values, versionNode)
	case "TAG":
		if len(g.Tokens) != 3 {
			return nil, errors.ErrSyntax("unexpected format TAG directive", g.First().RawToken())
		}
		// %TAG !é! tag:x: <=
		// %TAG "!e!" tag:x: <=
		//
		// YAML allows only "!", "!!", or a named handle as the handle of
		// a directive, and a quoted scalar is not a handle. The node
		// drops the quotes of a quoted token, so the check reads the
		// type of the token.
		handleTk := g.Tokens[1].RawToken()
		if handleTk.Type != token.StringType || !isTagHandle(handleTk.Value) {
			return nil, errors.ErrSyntax(fmt.Sprintf("found invalid %%TAG handle %q", strings.TrimSpace(handleTk.Origin)), handleTk)
		}
		tagKey, err := newStringNode(ctx, g.Tokens[1])
		if err != nil {
			return nil, err
		}
		tagValue, err := newStringNode(ctx, g.Tokens[2])
		if err != nil {
			return nil, err
		}
		// %TAG !e! foo/ <=
		// %TAG !e! tag:a>b: <=
		// %TAG !e! "tag:x:" <=
		//
		// YAML requires a prefix that does not start with "!" to be a URI
		// prefix, so the prefix starts with a scheme and a ":". Each rune
		// of a prefix must be a URI character, and YAML does not quote a
		// prefix. The node drops the quotes of a quoted token, so the
		// check reads the type of the token.
		prefixTk := g.Tokens[2].RawToken()
		if prefixTk.Type != token.StringType || !isTagPrefix(tagValue.Value) {
			return nil, errors.ErrSyntax(fmt.Sprintf("found invalid %%TAG prefix %q", strings.TrimSpace(prefixTk.Origin)), prefixTk)
		}
		// %TAG ! !foo
		// %TAG ! !foo <=
		// ---
		//
		// A document cannot declare a handle twice.
		if _, exists := p.tagHandles[tagKey.Value]; exists {
			return nil, errors.ErrSyntax(fmt.Sprintf("TAG directive for handle %q has already been specified", tagKey.Value), g.Tokens[1].RawToken())
		}
		if p.tagHandles == nil {
			p.tagHandles = make(map[string]struct{})
		}
		p.tagHandles[tagKey.Value] = struct{}{}
		if tagKey.Value == "!!" {
			// A directive that restates the default prefix of "!!" leaves
			// the handle as it is without a directive.
			if tagValue.Value == "tag:yaml.org,2002:" {
				p.secondaryTagDirective = nil
			} else {
				p.secondaryTagDirective = directive
			}
		} else {
			// %TAG !e! tag:yaml.org,2002:
			// ---
			// a: !e!int 3 <=
			//
			// The tags of another handle resolve through its prefix.
			if p.tagDirectives == nil {
				p.tagDirectives = make(map[string]*ast.DirectiveNode)
			}
			p.tagDirectives[tagKey.Value] = directive
		}
		directive.Values = append(directive.Values, tagKey, tagValue)
	default:
		if len(g.Tokens) > 1 {
			for _, tk := range g.Tokens[1:] {
				value, err := newStringNode(ctx, tk)
				if err != nil {
					return nil, err
				}
				directive.Values = append(directive.Values, value)
			}
		}
	}
	return directive, nil
}

// isTagHandle reports whether s is a handle that YAML 1.2.2 production
// [89] allows in a %TAG directive. The handle is "!", "!!", or a named
// handle, which holds one or more ASCII letters, digits, or "-" between
// two "!".
func isTagHandle(s string) bool {
	if s == "!" || s == "!!" {
		return true
	}
	if len(s) < 3 || s[0] != '!' || s[len(s)-1] != '!' {
		return false
	}
	for _, c := range s[1 : len(s)-1] {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}

// hasURIScheme reports whether s starts with the scheme of a URI and the
// ":" after it, as in "tag:x,2000:". RFC 3986 gives the scheme as
// ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ).
func hasURIScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		case i > 0 && c == ':':
			return true
		default:
			return false
		}
	}
	return false
}

// isTagPrefix reports whether s matches the production
// c-ns-local-tag-prefix or ns-global-tag-prefix of YAML, and a global
// prefix starts with the scheme of a URI. So s is "!" or a scheme and a
// ":", followed by zero or more URI characters, where a "%" takes two hex
// digits.
func isTagPrefix(s string) bool {
	if !strings.HasPrefix(s, "!") && !hasURIScheme(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '%':
			if i+2 >= len(s) || !isHexDigit(s[i+1]) || !isHexDigit(s[i+2]) {
				return false
			}
			i += 2
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("-#;/?:@&=+$,_.!~*'()[]", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// isHexDigit reports whether c is an ns-hex-digit of YAML.
func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func (p *parser) parseDirectiveName(ctx *context) (*ast.DirectiveNode, error) {
	directive, err := newDirectiveNode(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	ctx.goNext()
	if ctx.isTokenNotFound() {
		return nil, errors.ErrSyntax("could not find directive value", directive.GetToken())
	}

	directiveName, err := p.parseScalarValue(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if directiveName == nil {
		return nil, errors.ErrSyntax("unexpected directive. directive name is not scalar value", ctx.currentToken().RawToken())
	}
	directive.Name = directiveName
	return directive, nil
}

func (p *parser) parseComment(ctx *context) (ast.Node, error) {
	cm := p.parseHeadComment(ctx)
	if ctx.isTokenNotFound() {
		return cm, nil
	}
	node, err := p.parseToken(ctx, ctx.currentToken())
	if err != nil {
		return nil, err
	}
	if err := setHeadComment(cm, node); err != nil {
		return nil, err
	}
	return node, nil
}

func (p *parser) parseHeadComment(ctx *context) *ast.CommentGroupNode {
	tks := []*token.Token{}
	for ctx.isComment() {
		tks = append(tks, ctx.currentToken().RawToken())
		ctx.goNext()
	}
	if len(tks) == 0 {
		return nil
	}
	return ast.CommentGroup(tks)
}

func (p *parser) parseFootComment(ctx *context, col int) *ast.CommentGroupNode {
	tks := []*token.Token{}
	for ctx.isComment() && col <= ctx.currentToken().Column() {
		tks = append(tks, ctx.currentToken().RawToken())
		ctx.goNext()
	}
	if len(tks) == 0 {
		return nil
	}
	return ast.CommentGroup(tks)
}
