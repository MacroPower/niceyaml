package yamlparse

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"github.com/goccy/go-yaml/token"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

type TokenGroupType int

const (
	TokenGroupNone TokenGroupType = iota
	TokenGroupDirective
	TokenGroupDirectiveName
	TokenGroupDocument
	TokenGroupDocumentBody
	TokenGroupAnchor
	TokenGroupAnchorName
	TokenGroupAlias
	TokenGroupLiteral
	TokenGroupFolded
	TokenGroupScalarTag
	TokenGroupMapKey
	TokenGroupMapKeyValue
)

func (t TokenGroupType) String() string {
	switch t {
	case TokenGroupNone:
		return "none"
	case TokenGroupDirective:
		return "directive"
	case TokenGroupDirectiveName:
		return "directive_name"
	case TokenGroupDocument:
		return "document"
	case TokenGroupDocumentBody:
		return "document_body"
	case TokenGroupAnchor:
		return "anchor"
	case TokenGroupAnchorName:
		return "anchor_name"
	case TokenGroupAlias:
		return "alias"
	case TokenGroupLiteral:
		return "literal"
	case TokenGroupFolded:
		return "folded"
	case TokenGroupScalarTag:
		return "scalar_tag"
	case TokenGroupMapKey:
		return "map_key"
	case TokenGroupMapKeyValue:
		return "map_key_value"
	}
	return "none"
}

type Token struct {
	Token       *token.Token
	Group       *TokenGroup
	LineComment *token.Token
}

func (t *Token) RawToken() *token.Token {
	if t == nil {
		return nil
	}
	if t.Token != nil {
		return t.Token
	}
	return t.Group.RawToken()
}

func (t *Token) Type() token.Type {
	if t == nil {
		return 0
	}
	if t.Token != nil {
		return t.Token.Type
	}
	return t.Group.TokenType()
}

func (t *Token) GroupType() TokenGroupType {
	if t == nil {
		return TokenGroupNone
	}
	if t.Token != nil {
		return TokenGroupNone
	}
	return t.Group.Type
}

func (t *Token) Line() int {
	if t == nil {
		return 0
	}
	if t.Token != nil {
		return t.Token.Position.Line
	}
	return t.Group.Line()
}

func (t *Token) Column() int {
	if t == nil {
		return 0
	}
	if t.Token != nil {
		return t.Token.Position.Column
	}
	return t.Group.Column()
}

func (t *Token) SetGroupType(typ TokenGroupType) {
	if t.Group == nil {
		return
	}
	t.Group.Type = typ
}

func (t *Token) Dump() {
	ctx := new(groupTokenRenderContext)
	if t.Token != nil {
		fmt.Fprint(os.Stdout, t.Token.Value)
		return
	}
	t.Group.dump(ctx)
	fmt.Fprintf(os.Stdout, "\n")
}

func (t *Token) dump(ctx *groupTokenRenderContext) {
	if t.Token != nil {
		fmt.Fprint(os.Stdout, t.Token.Value)
		return
	}
	t.Group.dump(ctx)
}

type groupTokenRenderContext struct {
	num int
}

type TokenGroup struct {
	Type   TokenGroupType
	Tokens []*Token

	// onlyProperties reports whether the group is the implicit key of a block
	// mapping that holds only anchors and tags before its ":". They stand on
	// the line of the ":", as in "&x : b" and "!t &x : b".
	// createMapKeyByMappingValue sets it from [blockKeyPropertiesStart].
	// The parser cannot ask again, because the nulls that it inserts cut
	// the links between the tokens.
	onlyProperties bool
}

func (g *TokenGroup) First() *Token {
	if len(g.Tokens) == 0 {
		return nil
	}
	return g.Tokens[0]
}

func (g *TokenGroup) Last() *Token {
	if len(g.Tokens) == 0 {
		return nil
	}
	return g.Tokens[len(g.Tokens)-1]
}

func (g *TokenGroup) dump(ctx *groupTokenRenderContext) {
	num := ctx.num
	fmt.Fprint(os.Stdout, colorize(num, "("))
	ctx.num++
	for _, tk := range g.Tokens {
		tk.dump(ctx)
	}
	fmt.Fprint(os.Stdout, colorize(num, ")"))
}

func (g *TokenGroup) RawToken() *token.Token {
	if len(g.Tokens) == 0 {
		return nil
	}
	return g.Tokens[0].RawToken()
}

func (g *TokenGroup) Line() int {
	if len(g.Tokens) == 0 {
		return 0
	}
	return g.Tokens[0].Line()
}

func (g *TokenGroup) Column() int {
	if len(g.Tokens) == 0 {
		return 0
	}
	return g.Tokens[0].Column()
}

func (g *TokenGroup) TokenType() token.Type {
	if len(g.Tokens) == 0 {
		return 0
	}
	return g.Tokens[0].Type()
}

func CreateGroupedTokens(tokens token.Tokens) ([]*Token, error) {
	var err error
	tks := newTokens(tokens)
	tks = createLineCommentTokenGroups(tks)
	tks, err = createLiteralAndFoldedTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks, err = createAnchorAndAliasTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks, err = createScalarTagTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks, err = createAnchorWithScalarTagTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks, err = createMapKeyTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks = createMapKeyValueTokenGroups(tks)
	tks, err = createDirectiveTokenGroups(tks)
	if err != nil {
		return nil, err
	}
	tks, err = createDocumentTokens(tks)
	if err != nil {
		return nil, err
	}
	return tks, nil
}

func newTokens(tks token.Tokens) []*Token {
	ret := make([]*Token, 0, len(tks))
	for _, tk := range tks {
		ret = append(ret, &Token{Token: tk})
	}
	return ret
}

func createLineCommentTokenGroups(tokens []*Token) []*Token {
	ret := make([]*Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.Type() {
		case token.CommentType:
			if i > 0 && lineCommentLine(tokens, i-1) == tk.Line() {
				tokens[i-1].LineComment = tk.RawToken()
			} else {
				ret = append(ret, tk)
			}
		default:
			ret = append(ret, tk)
		}
	}
	return ret
}

// lineCommentLine returns the line of a comment that is the line comment
// of tokens[i].
//
// niceyaml: a plain or quoted scalar on several lines takes the comment on
// its last line, as a scalar on one line takes the comment on its line.
// The copy gives "a b" in "a\n b # c" the comment "# c". Go-yaml compares
// the comment with the line where each token starts. It reads that comment
// as one on a line of its own. Every other token takes the comment on the
// line where it starts. So does the content of a block scalar, which the
// lexer places on its last line. The end line of a scalar leaves out only
// the spaces, tabs, and line breaks around its text, as internal/docparse
// does, because a no-break space can start or end the scalar.
func lineCommentLine(tokens []*Token, i int) int {
	tk := tokens[i]
	switch tk.Type() {
	case token.SingleQuoteType, token.DoubleQuoteType:
	case token.StringType:
		// A comment on the line of a block scalar header stands between
		// the header and the content.
		j := i - 1
		for j >= 0 && tokens[j].Type() == token.CommentType {
			j--
		}
		if j >= 0 && (tokens[j].Type() == token.LiteralType || tokens[j].Type() == token.FoldedType) {
			return tk.Line()
		}
	default:
		return tk.Line()
	}
	return tk.Line() + lineBreaks(strings.Trim(tk.RawToken().Origin, " \t\r\n"))
}

func createLiteralAndFoldedTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.Type() {
		case token.LiteralType:
			tks := []*Token{tk}
			if i+1 < len(tokens) {
				tks = append(tks, tokens[i+1])
			}
			ret = append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupLiteral,
					Tokens: tks,
				},
			})
			i++
		case token.FoldedType:
			tks := []*Token{tk}
			if i+1 < len(tokens) {
				tks = append(tks, tokens[i+1])
			}
			ret = append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupFolded,
					Tokens: tks,
				},
			})
			i++
		default:
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

func createAnchorAndAliasTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	// flows holds the type of the "[" or "{" of each flow collection that
	// holds the token, the innermost last.
	var flows []token.Type
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		flows = trackFlows(flows, tk)
		switch tk.Type() {
		case token.AnchorType:
			if i+1 >= len(tokens) {
				return nil, errors.ErrSyntax("undefined anchor name", tk.RawToken())
			}
			anchorName := &Token{
				Group: &TokenGroup{
					Type:   TokenGroupAnchorName,
					Tokens: []*Token{tk, tokens[i+1]},
				},
			}
			// niceyaml: an anchor without a node at the end of a
			// document anchors a null, as YAML reads it. Go-yaml refuses
			// the anchor at the end of the tokens, and it refuses the
			// anchor before a "---" or a "..." in some places.
			//
			// b: &x <=
			//
			// &x <=
			// ---
			//
			// The anchor also ends the document when only comment lines
			// follow it up to the end. Go-yaml takes the first comment as
			// the value of the anchor. A directive below the anchor leaves
			// it without a node too. So the parser refuses the directive,
			// as it does after a node that no "..." ends. The comments
			// stay after the null.
			//
			// &x
			// # c <=
			//
			// &x
			// %YAML 1.2 <=
			if v := skipComments(tokens, i+2); v >= len(tokens) || endsDocument(tokens[v]) ||
				tokens[v].Type() == token.DirectiveType {
				ret = append(ret, anchoredImplicitNull(anchorName))
				i++
				continue
			}
			valueTk := tokens[i+2]
			if tk.Line() == valueTk.Line() && valueTk.Type() == token.SequenceEntryType {
				return nil, errors.ErrSyntax("sequence entries are not allowed after anchor on the same line", valueTk.RawToken())
			}
			// A "<<" merge key on the line of the anchor takes the anchor,
			// as a scalar does. So "&x <<: {a: 1}" anchors the key and not
			// the mapping.
			if tk.Line() == valueTk.Line() && (isScalarType(valueTk) || valueTk.Type() == token.MergeKeyType) {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupAnchor,
						Tokens: []*Token{anchorName, valueTk},
					},
				})
				i++
			} else if v := skipComments(tokens, i+2); v < len(tokens) &&
				(isScalarType(tokens[v]) || tokens[v].Type() == token.MergeKeyType) &&
				anchorsKeyScalarBelow(ret, tokens, i, v, flows) {
				// The group holds the comment lines between the anchor
				// and the scalar, so the scalar takes them as its head
				// comment. The anchor takes a "<<" merge key below it as
				// it takes a scalar, as in "{? &x\n << : {a: 1}}" and
				// "{? !!merge &x\n << : {a: 1}}". A tag then takes the
				// anchor and the "<<" as it takes them on one line.
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupAnchor,
						Tokens: append([]*Token{anchorName}, tokens[i+2:v+1]...),
					},
				})
				i = v - 1
			} else if v := secondAnchorOfKey(ret, tokens, i, flows); v >= 0 {
				// The tag and the anchor of an explicit key stand before
				// a second anchor, as in "? !t &x\n  &y a\n: c" and
				// "{? !t &x\n &y a\n : c}". A node takes one anchor at
				// most.
				return nil, errors.ErrSyntax("anchors cannot be used consecutively", tokens[v].RawToken())
			} else if propertiesOfKeyLackNode(ret, tokens, i, flows) {
				// The tag and the anchor of an explicit key stand before
				// an alias or a second tag, as in "[? !t &x\n *y]",
				// "? !t &x\n  *y\n: c", and "[? &x !t !u a]". An alias
				// cannot take properties, and a node takes one tag at
				// most, so the anchor does not have a node.
				return nil, errors.ErrSyntax("could not find anchor value", tk.RawToken())
			} else {
				ret = append(ret, anchorName)
			}
			i++
		case token.AliasType:
			if i+1 == len(tokens) {
				return nil, errors.ErrSyntax("undefined alias name", tk.RawToken())
			}
			ret = append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupAlias,
					Tokens: []*Token{tk, tokens[i+1]},
				},
			})
			i++
		default:
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

// niceyaml: endsDocument reports whether tk is a "---" header or a "..."
// marker.
func endsDocument(tk *Token) bool {
	return tk.Type() == token.DocumentHeaderType || tk.Type() == token.DocumentEndType
}

// niceyaml: anchoredImplicitNull groups anchorName, the name of an anchor
// without a node, with an implicit null one column after the start of the
// anchor.
func anchoredImplicitNull(anchorName *Token) *Token {
	pos := *anchorName.RawToken().Position
	pos.Column++
	null := token.New("null", " null", &pos)
	null.Type = token.ImplicitNullType
	return &Token{
		Group: &TokenGroup{
			Type:   TokenGroupAnchor,
			Tokens: []*Token{anchorName, {Token: null}},
		},
	}
}

// niceyaml: isAnchoredImplicitNull reports whether tk groups the name of an
// anchor without a node with the implicit null that anchoredImplicitNull
// gives it.
func isAnchoredImplicitNull(tk *Token) bool {
	if tk.GroupType() != TokenGroupAnchor || len(tk.Group.Tokens) != 2 {
		return false
	}
	return tk.Group.Tokens[0].GroupType() == TokenGroupAnchorName &&
		tk.Group.Tokens[1].GroupType() == TokenGroupNone &&
		tk.Group.Tokens[1].Type() == token.ImplicitNullType
}

// isAnchoredMergeKey reports whether tk groups an anchor with the "<<"
// merge key on its line, as in "!!merge &x <<: {a: 1}".
func isAnchoredMergeKey(tk *Token) bool {
	return tk.GroupType() == TokenGroupAnchor && tk.Group.Last().Type() == token.MergeKeyType
}

// isLoneMappingKey reports whether tk is a "?" outside a token group.
func isLoneMappingKey(tk *Token) bool {
	return tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingKeyType
}

// anchorsKeyScalarBelow reports whether the anchor at tokens[i] anchors
// the scalar of a key at tokens[v], on a line below the anchor, as in
// "{? &x\n a: b}" and "{&x\n a: b}". Only comment lines stand between
// the name of the anchor at tokens[i+1] and the scalar. ret holds the
// groups of the tokens before the anchor, and flows holds the flow
// collections that hold the anchor, as trackFlows tracks them. In a flow
// collection, a tag can stand between the "?" and the anchor, as in
// "[? !t\n &x\n a]", or between the start of the entry of a flow mapping
// and the anchor, as in "{!t &x\n a: b}". Comment lines can stand before
// the anchor and before the tag, as in "[? !t\n # c\n &x\n a]". A second
// anchor or an alias on the line below leaves the anchor alone.
func anchorsKeyScalarBelow(ret, tokens []*Token, i, v int, flows []token.Type) bool {
	if isAnchorOrAlias(tokens[v]) {
		return false
	}
	n := skipCommentsBack(ret, len(ret))
	if n == 0 {
		return false
	}
	key := ret[n-1]
	if key.GroupType() == TokenGroupNone && key.Type() == token.TagType {
		if m := skipCommentsBack(ret, n-1); m > 0 {
			key = ret[m-1]
		}
	}
	return anchorsKeyNodeBelow(key, tokens, v, flows)
}

// secondAnchorOfKey returns the index of an anchor that follows the
// anchor at tokens[i] and the tags of an explicit key, as in
// "? !t &x\n  &y a\n: c", or -1 when no such anchor follows. ret holds
// the groups of the tokens before the anchor at tokens[i], and flows
// holds the flow collections that hold it, as trackFlows tracks them.
// Comment lines can stand between the two anchors. In a block mapping,
// both anchors must stand in the node of the key, as
// standsInBlockKeyNode reports. A second anchor on the properties of the
// key of a pair, as in "? !t &x\n  &y !u a: b\n: c", belongs to that
// key, so it does not count.
func secondAnchorOfKey(ret, tokens []*Token, i int, flows []token.Type) int {
	v := skipComments(tokens, i+2)
	if v >= len(tokens) || tokens[v].GroupType() != TokenGroupNone || tokens[v].Type() != token.AnchorType {
		return -1
	}
	key := tagsOfExplicitKey(ret)
	if key == nil {
		return -1
	}
	if len(flows) == 0 && !standsInBlockKeyNode(key, tokens, i, v) {
		return -1
	}
	return v
}

// tagsOfExplicitKey returns the "?" of an explicit key when ret ends with
// that "?" and one or more tags, as in "? !t" and "? !t !u", or nil when
// it does not. Comment lines can stand between the "?", the tags, and
// the end of ret.
func tagsOfExplicitKey(ret []*Token) *Token {
	m, tagged := skipCommentsBack(ret, len(ret)), false
	for m > 0 && ret[m-1].GroupType() == TokenGroupNone && ret[m-1].Type() == token.TagType {
		tagged = true
		m = skipCommentsBack(ret, m-1)
	}
	if !tagged || m == 0 || !isLoneMappingKey(ret[m-1]) {
		return nil
	}
	return ret[m-1]
}

// standsInBlockKeyNode reports whether the anchor at tokens[i] and the
// alias or the anchor at tokens[v] stand in the node of the explicit key
// of a block mapping, whose "?" is key. Both must stand right of the
// column of the "?". A ":" outside each flow collection must not follow
// tokens[v] on its line, because tokens[v] then starts the key of a pair,
// as in "? !t &x\n  *y : b\n: c" and "? !t &x\n  &y [a]: b\n: c".
func standsInBlockKeyNode(key *Token, tokens []*Token, i, v int) bool {
	if tokens[i].Column() <= key.Column() || tokens[v].Column() <= key.Column() {
		return false
	}
	line := tokens[v].Line()
	var flows []token.Type
	for k := v + 1; k < len(tokens) && tokens[k].Line() == line; k++ {
		if len(flows) == 0 && tokens[k].Type() == token.MappingValueType {
			return false
		}
		flows = trackFlows(flows, tokens[k])
	}
	return true
}

// propertiesOfKeyLackNode reports whether the anchor at tokens[i] and a
// tag of an explicit key stand before an alias or a second tag. ret holds
// the groups of the tokens before the anchor, and flows holds the flow
// collections that hold the anchor, as trackFlows tracks them. One or
// more tags can stand before the anchor, as in "[? !t &x\n *y]" and
// "[? !t !u &x\n *y]", or a tag can stand after it, as in
// "[? &x !t !u a]". Comment lines can stand between the "?", the tags,
// the anchor, and the next node.
//
// In a block mapping, only an alias after a tag and the anchor counts,
// as in "? !t &x\n  *y\n: c". The anchor and the alias must stand in the
// node of the key, as standsInBlockKeyNode reports.
func propertiesOfKeyLackNode(ret, tokens []*Token, i int, flows []token.Type) bool {
	v := skipComments(tokens, i+2)
	if v >= len(tokens) {
		return false
	}
	if key := tagsOfExplicitKey(ret); key != nil {
		if len(flows) > 0 {
			return isAliasOrTag(tokens[v])
		}
		return tokens[v].GroupType() == TokenGroupNone && tokens[v].Type() == token.AliasType &&
			standsInBlockKeyNode(key, tokens, i, v)
	}
	n := skipCommentsBack(ret, len(ret))
	if len(flows) == 0 || n == 0 || !isLoneMappingKey(ret[n-1]) || tokens[v].Type() != token.TagType {
		return false
	}
	w := skipComments(tokens, v+1)
	return w < len(tokens) && isAliasOrTag(tokens[w])
}

// isAliasOrTag reports whether tk is an alias or a tag outside a token
// group.
func isAliasOrTag(tk *Token) bool {
	return tk.GroupType() == TokenGroupNone &&
		(tk.Type() == token.AliasType || tk.Type() == token.TagType)
}

// tagsBlockKeyBelow reports whether the tag at tokens[j] tags the key of
// a pair of a block mapping on a line below the tag tk. The tag at
// tokens[j] follows tk outside a flow collection. In "!t\n!u a: b" and
// "a: !t\n  !u b: c", tk tags the mapping, and the tag at tokens[j] tags
// its first key. The ":" of the pair must stand on the line of the tag at
// tokens[j]. It must stand outside each flow collection of the key, as in
// "!t\n!u [a]: b".
func tagsBlockKeyBelow(tk *Token, tokens []*Token, j int) bool {
	line := tokens[j].Line()
	if line == tk.Line() {
		return false
	}
	var flows []token.Type
	for k := j + 1; k < len(tokens) && tokens[k].Line() == line; k++ {
		if len(flows) == 0 && tokens[k].Type() == token.MappingValueType {
			return true
		}
		flows = trackFlows(flows, tokens[k])
	}
	return false
}

// anchorsKeyNodeBelow reports whether an anchor anchors the node of a key
// at tokens[v], on a line below the anchor, as in "{? &x\n a: b}",
// "{? &x\n !t a: b}", "? &x\n  a\n: b", and "{&x\n a: b}". key is the
// token before the anchor, and flows holds the flow collections that hold
// the anchor, as trackFlows tracks them.
//
// The key must be a "?" outside a token group, or the "{" or a "," of a
// flow mapping that starts an implicit key, as startsImplicitFlowKey
// reports. In a block mapping, the node must stand right of the "?". It
// must not be the key of a pair on its line, because in "? &x\n  a: b"
// the anchor belongs to a mapping. Comment lines can stand between the
// anchor and the node, as in "{? &x\n # c\n a: b}".
func anchorsKeyNodeBelow(key *Token, tokens []*Token, v int, flows []token.Type) bool {
	value := tokens[v]
	if startsImplicitFlowKey(key, flows) {
		return true
	}
	if !isLoneMappingKey(key) {
		return false
	}
	if len(flows) > 0 {
		return true
	}
	if value.Column() <= key.Column() {
		return false
	}
	if v+1 < len(tokens) && tokens[v+1].Type() == token.MappingValueType && tokens[v+1].Line() == value.Line() {
		return false
	}
	return true
}

// startsImplicitFlowKey reports whether key, the token before the
// properties of a node, is the "{" or a "," of a flow mapping outside a
// token group. The node is then an implicit key of the mapping. Its
// properties can stand on a line above its content, as in "{&x\n a: b}"
// and "{a: b, !t\n c: d}". flows holds the flow collections that hold the
// node, as trackFlows tracks them. In a flow sequence, the properties of
// an implicit key must stand on the line of the key. So a "[" or a "," of
// a flow sequence does not count.
func startsImplicitFlowKey(key *Token, flows []token.Type) bool {
	if len(flows) == 0 || flows[len(flows)-1] != token.MappingStartType || key.GroupType() != TokenGroupNone {
		return false
	}
	return key.Type() == token.MappingStartType || key.Type() == token.CollectEntryType
}

// isAnchorOrAlias reports whether tk is an anchor or an alias, alone or
// in a token group.
func isAnchorOrAlias(tk *Token) bool {
	return tk.Type() == token.AnchorType || tk.Type() == token.AliasType
}

// tagsAnchorOrAlias reports whether tk is a tag grouped with an anchor or
// an alias, as in "!t &y a" and "!t *y".
func tagsAnchorOrAlias(tk *Token) bool {
	return tk.GroupType() == TokenGroupScalarTag && isAnchorOrAlias(tk.Group.Last())
}

// skipComments returns the index of the first token at or after
// tokens[i] that is not a comment, or len(tokens) when every token from
// tokens[i] on is a comment. Only the parse with comments holds comment
// tokens, and each of them stands on a line of its own, because the
// comment at the end of a line goes to the token before it.
func skipComments(tokens []*Token, i int) int {
	for i < len(tokens) && tokens[i].Type() == token.CommentType {
		i++
	}
	return i
}

// skipCommentsBack returns the length of tokens[:n] without the comments
// at its end.
func skipCommentsBack(tokens []*Token, n int) int {
	for n > 0 && tokens[n-1].Type() == token.CommentType {
		n--
	}
	return n
}

func createScalarTagTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	// flows holds the type of the "[" or "{" of each flow collection that
	// holds the token, the innermost last.
	var flows []token.Type
	var secondary secondaryTagScope
	// handles resolves a tag through the prefix of its %TAG handle, as in
	// "!e!int" under "%TAG !e! tag:yaml.org,2002:".
	var handles yamlscan.TagHandles
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		flows = trackFlows(flows, tk)
		secondary.track(tokens, i)
		handles.Track(tk.RawToken())
		depth := len(flows)
		if tk.Type() != token.TagType {
			ret = append(ret, tk)
			continue
		}
		// YAML gives a node one tag at most. A tag that follows a tag is
		// a second tag of the same node, as in "[!t !u a]",
		// "[? !t\n !u a]", and "a: !t\n  !u b". Comments and one anchor
		// can stand between the tags, as in "a: !t &x\n  !u b". Go-yaml
		// reads some of these texts. It nests one tag in the other in
		// "[!t\n !u a]" and "a: !t\n  !u b". Its decoder then drops one
		// of them. It reads "{? !t\n !u a}" with the first tag on a null
		// key. Outside a flow collection, a tag on a line of its own can
		// tag a mapping whose first key has a tag of its own. So the
		// second tag stays in "!t\n!u a: b" and "!t &x\n!u a: b".
		second := skipComments(tokens, i+1)
		if second < len(tokens) && tokens[second].GroupType() == TokenGroupAnchorName {
			second = skipComments(tokens, second+1)
		}
		if second < len(tokens) && isAliasOrTag(tokens[second]) &&
			tokens[second].Type() == token.TagType && (depth > 0 || !tagsBlockKeyBelow(tk, tokens, second)) {
			return nil, errors.ErrSyntax("tag is not allowed in this context", tokens[second].RawToken())
		}
		// In a flow collection, the tag of an explicit key takes the
		// scalar on a later line, as in "[? !t\n a]", as it takes a scalar
		// on its own line. Comment lines can stand between the tag and the
		// scalar, as in "[? !t\n # c\n a]". The group holds them, so the
		// scalar takes them as its head comment. An anchor can stand
		// between the "?" and the tag, as in "[? &x !t\n a]", when the
		// scalar has no anchor of its own and is not an alias. Comment
		// lines can stand between that anchor and a tag on a later line.
		// The same holds for the tag of an implicit key of a flow mapping,
		// as in "{!t\n a: b}" and "{&x !t\n a: b}". The "{" or a "," of
		// the mapping stands in for the "?" there. Comment lines can stand
		// before the tag and the anchor of such a key too.
		// Comments do not count, so each parse mode finds the same "?".
		keyIndicator := skipCommentsBack(tokens, i) - 1
		anchored := false
		before := i - 1
		for before > 0 && tokens[before].Type() == token.CommentType {
			before--
		}
		if before > 0 && tokens[before].GroupType() == TokenGroupAnchorName {
			keyIndicator = skipCommentsBack(tokens, before) - 1
			anchored = true
		}
		entry := skipCommentsBack(tokens, i)
		if anchored {
			entry = skipCommentsBack(tokens, before)
		}
		v := skipComments(tokens, i+1)
		explicitKey := keyIndicator >= 0 && isLoneMappingKey(tokens[keyIndicator])
		keyProperty := depth > 0 && keyIndicator >= 0 && v < len(tokens) &&
			(explicitKey || entry > 0 && startsImplicitFlowKey(tokens[entry-1], flows))
		// In a block mapping, the tag of an explicit key takes the node on
		// a later line too, as in "? !t\n  a\n: b", "? &x !t\n  a", and
		// "? \n  !t\n  a". The node must stand right of the "?", and it
		// must not be the key of a pair on its line, as anchorsKeyNodeBelow
		// reports.
		if depth == 0 && explicitKey && v < len(tokens) && tokens[v].Line() != tk.Line() &&
			anchorsKeyNodeBelow(tokens[keyIndicator], tokens, v, flows) {
			keyProperty = true
		}
		// YAML does not let an alias carry a tag. So the tag of a key
		// does not take an alias on a later line. The tag of an explicit
		// key refuses it, as the anchor of such a key does, where go-yaml
		// reads "[? !t\n *y]" with the tag on a null key. The tag of an
		// implicit key stays alone and keeps the go-yaml refusal.
		aliasBelow := keyProperty && tokens[v].Type() == token.AliasType && tokens[v].Line() != tk.Line()
		if aliasBelow && explicitKey {
			return nil, errors.ErrSyntax("tag is not allowed in this context", tk.RawToken())
		}
		// The "<<" of a merge key counts as a scalar here, so the "!" or
		// "!!merge" tag of an explicit key takes the "<<" on a later line,
		// as in "{? !!merge\n << : {a: 1}}". The scanner makes a merge key
		// of that "<<" only after such a tag.
		keyScalar := keyProperty && !aliasBelow &&
			(isScalarType(tokens[v]) || tokens[v].Type() == token.MergeKeyType) &&
			!(anchored && isAnchorOrAlias(tokens[v]))
		// next is the index of the token that the tag takes.
		next := i + 1
		if keyScalar {
			next = v
		}
		tag := tk.RawToken()
		// A secondary tag that go-yaml does not reserve, such as "!!x",
		// takes the branch of a primary tag, as YAML lets a tag shorthand
		// join any suffix to the "!!" handle. So "{!!x a: 1}" and
		// "!!x a: 1" tag the key, as "{!t a: 1}" and "!t a: 1" do. Under a
		// "%TAG !!" directive with a custom prefix, a reserved name such
		// as "!!int" or "!!merge" names a tag of that prefix. So it takes
		// that branch too. A verbatim tag of the YAML core schema, such as
		// "!<tag:yaml.org,2002:int>", reads as its shorthand under any
		// directive. A tag whose %TAG handle maps to the core prefix, such
		// as "!e!int" under "%TAG !e! tag:yaml.org,2002:", reads as its
		// shorthand too.
		name := handles.Tag(tag.Value)
		_, reserved := token.ReservedTagKeywordMap[name]
		if reserved && !(secondary.active && strings.HasPrefix(tag.Value, "!!")) {
			// secondary tag.
			switch name {
			case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag, token.TimestampTag, token.BooleanTag, token.NullTag:
				if len(tokens) <= i+1 {
					ret = append(ret, tk)
					continue
				}
				if tk.Line() != tokens[i+1].Line() && !keyScalar {
					ret = append(ret, tk)
					continue
				}
				if tokens[next].GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tokens[next]) {
					ret = append(ret, tk)
					continue
				}
				if isScalarType(tokens[next]) && !isAnchoredMergeKey(tokens[next]) {
					ret = append(ret, &Token{
						Group: &TokenGroup{
							Type:   TokenGroupScalarTag,
							Tokens: append([]*Token{tk}, tokens[i+1:next+1]...),
						},
					})
					i = next
				} else {
					ret = append(ret, tk)
				}
			case token.MergeTag:
				if len(tokens) <= i+1 {
					ret = append(ret, tk)
					continue
				}
				// niceyaml: the merge tag of a key takes the "<<" on a later
				// line, as another tag of a key takes a scalar there. So
				// "{? !!merge\n <<\n : {a: 1}}" and "{!!merge\n << : {a: 1}}"
				// read as "{!!merge << : {a: 1}}". Go-yaml leaves the tag
				// alone, so the "<<" stands apart from the tag of its key.
				// The group holds the comment lines between the tag and the
				// "<<".
				if tk.Line() != tokens[i+1].Line() && !keyScalar {
					ret = append(ret, tk)
					continue
				}
				if tokens[next].GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tokens[next]) {
					ret = append(ret, tk)
					continue
				}
				if tokens[next].Type() != token.MergeKeyType && !isAnchoredMergeKey(tokens[next]) {
					return nil, errors.ErrSyntax("could not find merge key", tokens[next].RawToken())
				}
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupScalarTag,
						Tokens: append([]*Token{tk}, tokens[i+1:next+1]...),
					},
				})
				i = next
			default:
				ret = append(ret, tk)
			}
		} else {
			if len(tokens) <= i+1 {
				ret = append(ret, tk)
				continue
			}
			if tk.Line() != tokens[i+1].Line() && !keyScalar {
				ret = append(ret, tk)
				continue
			}
			if tokens[next].GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tokens[next]) {
				ret = append(ret, tk)
				continue
			}
			if isFlowType(tokens[next]) {
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && isLoneMappingKey(tokens[next]) && leavesBlockKeyEmpty(tokens, next) {
				// The "?" starts a key without a node, as in "!t ?\n", so it
				// stays out of the group. The check of its key then sees the
				// tokens after it.
				ret = append(ret, tk)
				continue
			}
			if depth > 0 && endsFlowNode(tokens[next]) && !isCutVerbatimTag(tk.RawToken()) {
				// The tag has no value, as in "[!t ]" and "[!t , a]", so
				// the parser gives it a null.
				ret = append(ret, tk)
				continue
			}
			if depth > 0 && endsEmptyKeyNode(tokens[next]) && followsKeyProperties(ret, len(ret)) &&
				!isCutVerbatimTag(tk.RawToken()) {
				// The tag of an explicit key has no value before the ":"
				// of the pair, as in "{? !t : b}" and "{? &x !t : b}", so
				// the parser gives it a null.
				ret = append(ret, tk)
				continue
			}
			if depth > 0 && tokens[next].GroupType() == TokenGroupNone && tokens[next].Type() == token.MappingValueType &&
				startsFlowEntry(tokens, keyPropertiesStart(tokens, next)) && !isCutVerbatimTag(tk.RawToken()) {
				// The properties of an implicit key that starts an entry
				// of a flow collection can end right before the ":". In
				// "{!t : b}" and "[&x !t : b]", the tag then has no value.
				// The key reads as the explicit key "{? !t : b}" reads, so
				// the parser gives the tag a null.
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && blockKeyPropertiesStart(tokens, next) >= 0 {
				// The properties of an implicit key of a block mapping can
				// end right before the ":", as in "!t : b" and
				// "&x !t : b". The tag then has no value, so the parser
				// gives it a null.
				ret = append(ret, tk)
				continue
			}
			ret = append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupScalarTag,
					Tokens: append([]*Token{tk}, tokens[i+1:next+1]...),
				},
			})
			i = next
		}
	}
	return ret, nil
}

func createAnchorWithScalarTagTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	// flows holds the type of the "[" or "{" of each flow collection that
	// holds the token, the innermost last.
	var flows []token.Type
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		flows = trackFlows(flows, tk)
		switch tk.GroupType() {
		case TokenGroupAnchorName:
			if i+1 >= len(tokens) {
				return nil, errors.ErrSyntax("undefined anchor value", tk.RawToken())
			}
			valueTk := tokens[i+1]
			// The anchor of a key takes a tagged scalar on a later line,
			// as in "{? &x\n !t a: b}" and "{&x\n !t a: b}", as it takes a
			// scalar without a tag. Comment lines can stand between the
			// anchor and the tag, and the group holds them. A second
			// anchor or an alias after the tag leaves the anchor alone, as
			// it does without a tag.
			v := skipComments(tokens, i+1)
			n := skipCommentsBack(ret, len(ret))
			keyNode := n > 0 && v < len(tokens) && !tagsAnchorOrAlias(tokens[v]) &&
				anchorsKeyNodeBelow(ret[n-1], tokens, v, flows)
			if tk.Line() == valueTk.Line() && valueTk.GroupType() == TokenGroupScalarTag {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupAnchor,
						Tokens: []*Token{tk, tokens[i+1]},
					},
				})
				i++
			} else if keyNode && tokens[v].GroupType() == TokenGroupScalarTag {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupAnchor,
						Tokens: append([]*Token{tk}, tokens[i+1:v+1]...),
					},
				})
				i = v
			} else {
				ret = append(ret, tk)
			}
		default:
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

func createMapKeyTokenGroups(tokens []*Token) ([]*Token, error) {
	tks, err := createMapKeyByMappingKey(markFlowCollectionKeys(tokens))
	if err != nil {
		return nil, err
	}
	return createMapKeyByMappingValue(tks)
}

// markFlowCollectionKeys returns tokens with a "?" in front of each flow
// collection that is the implicit key of a pair in a flow collection, as
// in "{[a]: b}" and "[{a: b}: c]". The "?" stands in front of the anchors
// and the tags of the key. So the parser reads the key as it reads the
// explicit key "{? [a]: b}". In a flow mapping, each flow collection at
// the start of an entry is a key, also without a ":", as in "{[a]}". In a
// flow sequence, a flow collection at the start of an entry is the key of
// a single pair when a ":" follows its "]" or "}". YAML takes such a key
// on one line, so the properties of the key, the key, and the ":" must
// stand on one line. Outside every flow collection, a flow collection is
// the implicit key of a pair of a block mapping when it starts a block
// entry and a ":" follows its "]" or "}" on its line, as in "[a]: b" and
// "- &x {a: b}: c". It is also such a key right after the "?" of an
// explicit key that starts a block entry, as in "? [a]: b". The key is then
// the first key of a compact mapping, and that mapping is the node of the
// explicit key. A "?" right after another "?" on its line starts a block
// entry when that other "?" starts one, as in "? ? [a]: b".
// blockFlowCollectionKeyStart says which collection is such a key. The "?"
// does not stand in the text. So its origin is empty, and it takes the
// position of the first token of the key.
func markFlowCollectionKeys(tokens []*Token) []*Token {
	ends := flowCollectionEnds(tokens)
	var (
		starts map[int]bool
		// flows holds the type of the "[" or "{" of each flow collection
		// that holds the token, the innermost last.
		flows []token.Type
	)
	for i, tk := range tokens {
		var inner token.Type
		if len(flows) > 0 {
			inner = flows[len(flows)-1]
		}
		flows = trackFlows(flows, tk)
		if tk.GroupType() != TokenGroupNone || (tk.Type() != token.MappingStartType && tk.Type() != token.SequenceStartType) {
			continue
		}
		if inner == token.UnknownType {
			if start, ok := blockFlowCollectionKeyStart(tokens, i, ends); ok {
				if starts == nil {
					starts = map[int]bool{}
				}
				starts[start] = true
			}
			continue
		}
		start := keyPropertiesStart(tokens, i)
		if !startsFlowEntry(tokens, start) {
			continue
		}
		switch inner {
		case token.MappingStartType:
		case token.SequenceStartType:
			end, ok := ends[i]
			if !ok || end+1 >= len(tokens) {
				continue
			}
			colon := tokens[end+1]
			if colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType ||
				colon.Line() != tokens[start].Line() {
				continue
			}
		default:
			continue
		}
		if starts == nil {
			starts = map[int]bool{}
		}
		starts[start] = true
	}
	if starts == nil {
		return tokens
	}
	ret := make([]*Token, 0, len(tokens)+len(starts))
	for i, tk := range tokens {
		if starts[i] {
			first := tk.RawToken()
			pos := *first.Position
			key := token.MappingKey(&pos)
			key.Origin = ""
			// The "?" links to the tokens around it, so the error of a
			// key shows the text around the key. Those tokens do not link
			// to the "?".
			key.Prev = first.Prev
			key.Next = first
			ret = append(ret, &Token{Token: key})
		}
		ret = append(ret, tk)
	}
	return ret
}

// blockFlowCollectionKeyStart returns the index of the first token of the
// key, when the flow collection at tokens[i], outside every flow
// collection, is the implicit key of a pair of a block mapping. ends holds
// the end of each flow collection, as flowCollectionEnds returns it. YAML
// limits an implicit key to one line, so a ":" must follow the "]" or "}"
// of the collection on the line where the key starts. The anchors and the
// tags on the line of the collection belong to the key, and those on an
// earlier line stay with the mapping, as in "&m\n&k [a]: b". The key must
// start a block entry. Its first token is the first token of its line, or
// it stands right after a "-" on its line, as in "- [a]: b". It can also
// stand right after a ":" that is the first token of its line, the value
// indicator of an explicit key, as in "? a\n: [b]: c". A key right after
// a "---" or the ":" of a key on its line does not start a block entry, so
// "--- [a]: b" and "a: [b]: c" keep the refusal of go-yaml.
//
// The key can also stand right after the "?" of an explicit key, as in
// "? [a]: b" and "? &x [a]: b". The key is then the first key of a compact
// mapping in the node of the explicit key. That "?" must itself start a
// block entry, as a key does, or stand right after another "?" on its line
// that starts one, as in "? ? [a]: b". So "a: ? [b]: c", "--- ? [a]: b",
// and "a: ? ? [b]: c" keep the refusal of go-yaml.
func blockFlowCollectionKeyStart(tokens []*Token, i int, ends map[int]int) (int, bool) {
	end, ok := ends[i]
	if !ok || end+1 >= len(tokens) {
		return 0, false
	}
	colon := tokens[end+1]
	if colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType {
		return 0, false
	}
	start := linePropertiesStart(tokens, i)
	if colon.Line() != tokens[start].Line() {
		return 0, false
	}
	if startsBlockEntry(tokens, start) {
		return start, true
	}
	return start, isLoneMappingKey(tokens[start-1]) && startsBlockKeyEntry(tokens, start-1)
}

// startsBlockKeyEntry reports whether the "?" at tokens[i], outside every
// flow collection and every token group, starts an entry of a block
// collection. It does when [startsBlockEntry] says so. It also does when
// it stands right after another "?" on its line that starts such an entry,
// as the inner "?" of "? ? [a]: b" and of "? ? ? [a]: b" do. The node of
// that other "?" is then a block mapping, and the "?" at tokens[i] starts
// its first entry.
func startsBlockKeyEntry(tokens []*Token, i int) bool {
	for !startsBlockEntry(tokens, i) {
		if !isLoneMappingKey(tokens[i-1]) {
			return false
		}
		i--
	}
	return true
}

// startsBlockEntry reports whether tokens[i], outside every flow
// collection, starts an entry of a block collection. It does when it is
// the first token of its line, or when it stands right after a "-" on its
// line. It also does when it stands right after a ":" that is the first
// token of its line, the value indicator of an explicit key, as in
// "? a\n: [b]: c".
func startsBlockEntry(tokens []*Token, i int) bool {
	if startsLine(tokens, i) {
		return true
	}
	prev := tokens[i-1]
	if prev.GroupType() != TokenGroupNone {
		return false
	}
	switch prev.Type() {
	case token.SequenceEntryType:
		return true
	case token.MappingValueType:
		return startsLine(tokens, i-1)
	}
	return false
}

// startsLine reports whether tokens[i] is the first token of its line.
func startsLine(tokens []*Token, i int) bool {
	return i == 0 || tokens[i-1].Line() != tokens[i].Line()
}

// flowCollectionEnds returns the index of the "]" or "}" that closes each
// flow collection of tokens, by the index of its "[" or "{". A collection
// without its end is not in the map.
func flowCollectionEnds(tokens []*Token) map[int]int {
	ends := map[int]int{}
	var opens []int
	for i, tk := range tokens {
		if tk.GroupType() != TokenGroupNone {
			continue
		}
		switch tk.Type() {
		case token.MappingStartType, token.SequenceStartType:
			opens = append(opens, i)
		case token.MappingEndType, token.SequenceEndType:
			if len(opens) > 0 {
				ends[opens[len(opens)-1]] = i
				opens = opens[:len(opens)-1]
			}
		}
	}
	return ends
}

// keyPropertiesStart returns the index of the first anchor or tag in
// front of the token at tokens[i], or i when no anchor or tag stands in
// front of it. The comments between the properties count as part of
// them, but a comment before the first property does not.
func keyPropertiesStart(tokens []*Token, i int) int {
	start := i
	for j := i - 1; j >= 0; j-- {
		tk := tokens[j]
		switch {
		case tk.Type() == token.CommentType:
		case tk.GroupType() == TokenGroupAnchorName,
			tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
			start = j
		default:
			return start
		}
	}
	return start
}

// blockKeyPropertiesStart returns the index of the first of the anchors
// and tags that stand right before the ":" at tokens[i] on its line. The
// properties form the node of an implicit key of a block mapping, as in
// "&x : b", "!t &x : b", "- !!str : b", "? &x : b", and "? a\n: &x : b".
// The caller passes a ":" outside every flow collection, and the ":" must
// stand outside every token group. The token before the properties must
// follow the rule of [opensBlockKeyProperties], or the function returns -1,
// as for "--- &x : b". A ":" without properties right before it gives -1
// too.
func blockKeyPropertiesStart(tokens []*Token, i int) int {
	colon := tokens[i]
	if colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType {
		return -1
	}
	start := linePropertiesStart(tokens, i)
	if start == i || !opensBlockKeyProperties(tokens[start].RawToken().Prev, colon.Line()) {
		return -1
	}
	return start
}

// linePropertiesStart returns the index of the first of the anchors and
// tags that stand right before the token at tokens[i] on its line, or i
// when no anchor or tag stands there.
func linePropertiesStart(tokens []*Token, i int) int {
	start := i
	for start > 0 && isNodeProperty(tokens[start-1]) && tokens[start-1].Line() == tokens[i].Line() {
		start--
	}
	return start
}

// opensBlockKeyProperties reports whether the anchors and tags of an
// implicit key of a block mapping can follow prev, the token right before
// the first of them, when the ":" of the key stands on line. Prev must be
// absent, stand on an earlier line, or be a "-", a "?", or the ":" of an
// explicit key. After a "?", the key is the first key of a compact mapping,
// and that mapping is the node of the explicit key, as in "? &x : b". After
// the ":" of an explicit key, the mapping is the value of that key, as in
// "? a\n: &x : b". Any other ":" and a "---" before the properties on their
// line give false, as in "a: &x : b", ": &x : b", and "--- &x : b". Prev can
// also be the content of a block scalar, because the token of an empty one
// takes the position of the token after it, as in "? |\n&x : b".
func opensBlockKeyProperties(prev *token.Token, line int) bool {
	return prev == nil || prev.Position.Line < line ||
		prev.Type == token.SequenceEntryType || prev.Type == token.MappingKeyType ||
		isExplicitKeyColon(prev) || isBlockScalarContent(prev)
}

// isExplicitKeyColon reports whether tk, a token outside every flow
// collection, is the ":" of an explicit key of a block mapping, as in
// "? a\n: b". YAML puts that ":" at the column of the "?". So the last token
// before the ":" at or left of its column must be that "?". The "-" entries
// of a sequence can stand at that column too, as in "? \n- a\n: b". The
// content of a block scalar does not count, because the token of an empty
// one takes the position of the ":", as in "? |\n: b". Comments do not count
// either, so each parse mode gives the same answer. A ":" with an empty
// implicit key gives false, as in "a: b\n: c" and "? a\n: b\n: c".
//
// The function follows the links between the tokens, which are whole only
// until the parser inserts a null.
func isExplicitKeyColon(tk *token.Token) bool {
	if tk.Type != token.MappingValueType {
		return false
	}
	column := tk.Position.Column
	for prev := tk.Prev; prev != nil; prev = prev.Prev {
		switch {
		case prev.Type == token.CommentType, prev.Position.Column > column, isBlockScalarContent(prev):
		case prev.Position.Column == column && prev.Type == token.SequenceEntryType:
		default:
			return prev.Position.Column == column && prev.Type == token.MappingKeyType
		}
	}
	return false
}

// isBlockScalarContent reports whether tk holds the content of a block
// scalar, which follows a "|" or ">" header. A comment on the line of the
// header can stand between them, as in "| # c\n  a".
func isBlockScalarContent(tk *token.Token) bool {
	if tk.Type != token.StringType {
		return false
	}
	prev := tk.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	return prev != nil && (prev.Type == token.LiteralType || prev.Type == token.FoldedType)
}

func createMapKeyByMappingKey(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	// depth counts the flow collections that hold the token.
	depth := 0
	// handles resolves a tag through the prefix of its %TAG handle.
	var handles yamlscan.TagHandles
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		handles.Track(tk.RawToken())
		switch tk.Type() {
		case token.MappingStartType, token.SequenceStartType:
			depth++
			ret = append(ret, tk)
		case token.MappingEndType, token.SequenceEndType:
			if depth > 0 {
				depth--
			}
			ret = append(ret, tk)
		case token.MappingKeyType:
			if depth == 0 && isStandInKey(tk) {
				// The flow collection is the key of a pair of a block
				// mapping, as in "[a]: b" and "? [a]: b". The lexer does
				// not track the column of that mapping.
				if err := checkStandInKeyValue(tokens, i); err != nil {
					return nil, err
				}
			}
			if depth == 0 && leavesBlockKeyEmpty(tokens, i) {
				// The key has no node, as in "? \n: b", so the parser
				// gives it a null.
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && hasOnlyBlockKeyProperties(tokens, i) {
				// The node of the key holds an anchor and no content, as
				// in "? &x\n: b" and "? !t &x\nb: c", so the parser gives
				// the properties a null.
				ret = append(ret, tk)
				continue
			}
			// v is the index of the node of the key. Comment lines can
			// stand between the "?" and the node, as in "? \n# c\n  a".
			// Each check reads the node past them, so each parse mode
			// makes the same choice.
			v := skipComments(tokens, i+1)
			if v >= len(tokens) {
				return nil, errors.ErrSyntax("undefined map key", tk.RawToken())
			}
			if depth > 0 && startsFlowCollectionNode(tokens, v) {
				// The node of the key holds more than one token, so the
				// parser reads it from the tokens that follow the "?".
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && startsBlockKeyFlowCollection(tokens, v, tk) {
				// The same holds in a block mapping, as in "? [a]\n: b"
				// and "? \n  [a]\n: b", when the collection starts right
				// of the "?".
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && startsBlockKeySequence(tokens, i) {
				// The node of the key is a block sequence, as in
				// "? - a\n  - b\n: c" and "? \n- a\n: c", so the parser
				// reads it from the tokens that follow the "?".
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && startsBlockKeyCompactMapping(tokens, i) {
				// The node of the key is a compact mapping, as in
				// "? c: d\n: e", so the parser reads it from the tokens
				// that follow the "?". Go-yaml groups the "?" with "c",
				// and it reads d as the value of the key c.
				ret = append(ret, tk)
				continue
			}
			if depth == 0 && startsBlockKeyExplicitKey(tokens, i) {
				// The node of the key is a block mapping whose first key
				// is an explicit key, as in "? ? a\n: b" and
				// "? \n  ? a\n: b", so the parser reads it from the tokens
				// that follow the "?". Go-yaml groups the "?" with the
				// inner "?", and it refuses that "?" as a scalar.
				ret = append(ret, tk)
				continue
			}
			if depth > 0 && endsEmptyKeyNode(tokens[v]) {
				// The key has no node, as in "[? ]" and "{? : b}", so
				// the parser gives it a null.
				ret = append(ret, tk)
				continue
			}
			if depth > 0 && hasOnlyProperties(tokens, v) {
				// The node of the key has properties and no content, as
				// in "[? &x ]", so the parser gives the properties a null.
				ret = append(ret, tk)
				continue
			}
			// The group holds the comment lines before the node, so the
			// node takes them as its head comment.
			ret = append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupMapKey,
					Tokens: append([]*Token{tk}, tokens[i+1:v+1]...),
				},
			})
			i = v
		default:
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

// isReservedScalarTag reports whether tk is a tag outside a token group
// that go-yaml reserves for a scalar type, such as "!!str" and "!!int",
// or a tag that names such a type, such as "!<tag:yaml.org,2002:str>".
// CoreTag resolves the text of the tag, such as through the prefix of its
// %TAG handle.
func isReservedScalarTag(tk *Token, coreTag func(string) token.ReservedTagKeyword) bool {
	if tk.GroupType() != TokenGroupNone || tk.Type() != token.TagType {
		return false
	}
	switch coreTag(tk.RawToken().Value) {
	case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag, token.TimestampTag, token.BooleanTag, token.NullTag:
		return true
	}
	return false
}

// startsFlowCollectionNode reports whether the node at tokens[i] is a flow
// collection, after the anchors and the tags of the node. Comments before
// the collection do not count, as in "{? &x\n# c\n[a]: b}".
func startsFlowCollectionNode(tokens []*Token, i int) bool {
	for ; i < len(tokens); i++ {
		tk := tokens[i]
		switch {
		case tk.Type() == token.CommentType:
		case tk.GroupType() == TokenGroupAnchorName:
		case tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
		default:
			return tk.Type() == token.MappingStartType || tk.Type() == token.SequenceStartType
		}
	}
	return false
}

// startsBlockKeyFlowCollection reports whether the node at tokens[i] is a
// flow collection, when key is the "?" of an explicit key in a block
// mapping. The anchors and the tags of the node and the start of the
// collection must each stand on the line of the "?", or on a later line
// right of its column, as in "? &x\n  [a]". A token on a later line at or
// left of that column is not part of the node. Comments do not count, so
// each parse mode gives the same answer.
func startsBlockKeyFlowCollection(tokens []*Token, i int, key *Token) bool {
	for ; i < len(tokens); i++ {
		tk := tokens[i]
		if tk.Type() == token.CommentType {
			continue
		}
		if tk.Line() != key.Line() && tk.Column() <= key.Column() {
			return false
		}
		switch {
		case tk.GroupType() == TokenGroupAnchorName:
		case tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
		default:
			return tk.Type() == token.MappingStartType || tk.Type() == token.SequenceStartType
		}
	}
	return false
}

// leavesBlockKeyEmpty reports whether the "?" at tokens[i], the indicator
// of an explicit key in a block mapping, leaves the key without a node. It
// does when no token but comments follows it, or when the next token
// stands on a later line at or left of the column of the "?". A "-" at
// that column is the exception, because a block sequence can start there
// as the node of the key. So "? \n" and "? \n: b" hold a key without a
// node, and "? \n  a" and "?\n- a" do not. Comments do not count, so each
// parse mode gives the same answer.
func leavesBlockKeyEmpty(tokens []*Token, i int) bool {
	j := skipComments(tokens, i+1)
	if j >= len(tokens) {
		return true
	}
	next, key := tokens[j], tokens[i]
	if next.Line() == key.Line() || next.Column() > key.Column() {
		return false
	}
	return next.Column() < key.Column() || next.Type() != token.SequenceEntryType
}

// hasOnlyBlockKeyProperties reports whether the "?" at tokens[i], the
// indicator of an explicit key in a block mapping, holds only anchors and
// tags, with at least one anchor, as in "? &x\n: b" and "? !t &x\nb: c".
// The properties can stand on the line of the "?" and on later lines
// right of its column, with comment lines between them, as in
// "? !t\n  &x\nb: c" and "? \n  &x\n: b". The node of the key then ends
// at the properties. It does when no token but comments follows them, or
// when the next token stands on a later line at or left of the column of
// the "?". A "-" at that column is the exception, because a block
// sequence there is the node of the key, as in "? &x\n- a". A "---"
// header or a "..." marker after the properties ends the node too.
// Comments do not count, so each parse mode gives the same answer.
func hasOnlyBlockKeyProperties(tokens []*Token, i int) bool {
	key := tokens[i]
	end, anchored := blockKeyPropertiesEnd(tokens, i), false
	for _, tk := range tokens[i+1 : end] {
		anchored = anchored || tk.GroupType() == TokenGroupAnchorName || isAnchoredImplicitNull(tk)
	}
	if !anchored {
		return false
	}
	j := skipComments(tokens, end)
	if j >= len(tokens) {
		return true
	}
	next := tokens[j]
	if next.Type() == token.DocumentHeaderType || next.Type() == token.DocumentEndType {
		return true
	}
	if next.Line() == key.Line() || next.Column() > key.Column() {
		return false
	}
	return next.Column() < key.Column() || !isLoneSequenceEntry(next)
}

// blockKeyPropertiesEnd returns the index after the last of the anchors
// and tags that follow the "?" at tokens[i], the indicator of an explicit
// key in a block mapping. The properties stand on the line of the "?" or
// on later lines right of its column, and comments can stand between
// them, as in "? !t\n  # c\n  &x". The index is i+1 when no property
// follows the "?".
func blockKeyPropertiesEnd(tokens []*Token, i int) int {
	key := tokens[i]
	end := i + 1
	for j := skipComments(tokens, i+1); j < len(tokens) && isBlockKeyProperty(tokens[j]); j = skipComments(tokens, j+1) {
		if tk := tokens[j]; tk.Line() != key.Line() && tk.Column() <= key.Column() {
			break
		}
		end = j + 1
	}
	return end
}

// niceyaml: isBlockKeyProperty reports whether tk is an anchor or a tag
// that no group ties to a scalar, or an anchor without a node at the end
// of a document, which anchoredImplicitNull groups with a null. The node
// of an explicit key ends at such an anchor, so parseEmptyBlockKeyNode
// reads it as it reads the other properties.
func isBlockKeyProperty(tk *Token) bool {
	return isNodeProperty(tk) || isAnchoredImplicitNull(tk)
}

// followsBlockKeyProperties reports whether the ":" at tokens[i] follows
// the properties of an explicit key that hasOnlyBlockKeyProperties
// accepts, as in "? &x\n: b" and "? !t\n  &x\n: b". Comment lines can
// stand between the properties and the ":", as in "? &x\n# c\n: b", and
// between the properties, as in "? !t\n  # c\n  &x\n: b".
func followsBlockKeyProperties(tokens []*Token, i int) bool {
	m := i
	for m > 0 && (isNodeProperty(tokens[m-1]) || tokens[m-1].Type() == token.CommentType) {
		m--
	}
	return m > 0 && isLoneMappingKey(tokens[m-1]) && hasOnlyBlockKeyProperties(tokens, m-1) &&
		skipComments(tokens, blockKeyPropertiesEnd(tokens, m-1)) == i
}

// startsBlockKeySequence reports whether the node of the explicit key at
// tokens[i], a "?" in a block mapping, is a block sequence. It is when the
// first token after the "?", past comments, is a "-" on the line of the
// "?", or on a later line at or right of its column, as in "? - a",
// "? \n  - a", and "? \n- a". Comments do not count, so each parse mode
// gives the same answer. Anchors and tags can stand before the "-", on the
// line of the "?" and on later lines right of its column, as
// blockKeyPropertiesEnd finds them. They belong to the sequence, whose "-"
// then stands on a later line than the last of them, as in "? !t\n- a",
// "? !!seq\n  - a", and "? !t\n  &x\n  - a".
func startsBlockKeySequence(tokens []*Token, i int) bool {
	key := tokens[i]
	end := blockKeyPropertiesEnd(tokens, i)
	j := skipComments(tokens, end)
	if j >= len(tokens) {
		return false
	}
	next := tokens[j]
	if !isLoneSequenceEntry(next) {
		return false
	}
	if end > i+1 {
		return next.Line() != tokens[end-1].Line() && next.Column() >= key.Column()
	}
	return next.Line() == key.Line() || next.Column() >= key.Column()
}

// startsBlockKeyCompactMapping reports whether the node of the explicit
// key at tokens[i], a "?" in a block mapping, is a compact mapping, as in
// "? c: d\n: e" and "? \n  c: d\n: e". It is when the first token after
// the "?", past comments, is an implicit key that a ":" follows on its
// line. The key is a scalar or an alias, or a scalar with the anchor or
// the tag that a token group ties to it, as in "? &x a: b". It can also be
// a flow collection key, the "?" that markFlowCollectionKeys puts in front
// of the properties and the collection, as in "? [a]: b". It stands on
// the line of the "?", or on a later line right of its column. Anchors and
// tags that no group ties to a scalar can stand before the key, on the
// line of the "?" and on later lines right of its column, as
// blockKeyPropertiesEnd finds them. They belong to the mapping, as in
// "? !t\n  a: b", "? &x\n  a: b", and "? !t\n  [a]: b". Properties on the
// line of a flow collection key stand after its "?", so they belong to
// the collection, as &x does in "? !t\n  &x [a]: b". The first key can
// also hold only the anchors and the tags right before its ":", as in
// "? &x !!str : b" and "? !t\n  &x : b". It can also be empty, as in
// "? : b" and "? &x\n  : b", where blockKeyEmptyKeyColon finds its ":".
// Comments do not count, so each parse mode gives the same answer.
// createMapKeyByMappingValue groups the key with its ":" before it asks
// about a later ":", so such a group counts too.
func startsBlockKeyCompactMapping(tokens []*Token, i int) bool {
	key := tokens[i]
	end := blockKeyPropertiesEnd(tokens, i)
	j := skipComments(tokens, end)
	if j >= len(tokens) {
		return false
	}
	next := tokens[j]
	if next.Line() != key.Line() && next.Column() <= key.Column() {
		return false
	}
	if isStandInKey(next) || blockKeyPropertiesStart(tokens, j) >= 0 || blockKeyEmptyKeyColon(tokens, i) >= 0 {
		return true
	}
	var colon *Token
	if next.GroupType() == TokenGroupMapKey {
		if len(next.Group.Tokens) != 2 {
			return false
		}
		next, colon = next.Group.First(), next.Group.Last()
	} else if j+1 < len(tokens) {
		colon = tokens[j+1]
	}
	return colon != nil && isImplicitBlockKey(next) &&
		colon.GroupType() == TokenGroupNone && colon.Type() == token.MappingValueType &&
		colon.Line() == next.Line()
}

// blockKeyEmptyKeyColon returns the index of the ":" that starts the node
// of the explicit key at tokens[i], a "?" in a block mapping. Such a node
// is a compact mapping whose first key is empty, as in "? : b" and
// "? \n  : b". The ":" is the first token after the "?" and the anchors
// and tags that blockKeyPropertiesEnd finds. It stands on the line of the
// "?", or on a later line right of its column. The properties belong to the
// mapping, so the ":" stands on a later line than the last of them, as in
// "? &x\n  : b". A ":" on the line of the last property makes that property
// the node of the first key, as in "? &x : b", and blockKeyPropertiesStart
// finds it. The function returns -1 when the key has any other node.
// Comments do not count, so each parse mode gives the same answer.
func blockKeyEmptyKeyColon(tokens []*Token, i int) int {
	key := tokens[i]
	end := blockKeyPropertiesEnd(tokens, i)
	j := skipComments(tokens, end)
	if j >= len(tokens) {
		return -1
	}
	colon := tokens[j]
	if colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType {
		return -1
	}
	if colon.Line() != key.Line() && colon.Column() <= key.Column() {
		return -1
	}
	if end > i+1 && colon.Line() == tokens[end-1].Line() {
		return -1
	}
	return j
}

// opensBlockKeyNode reports whether the ":" at tokens[i] starts the node of
// an explicit key in a block mapping, as blockKeyEmptyKeyColon finds it.
func opensBlockKeyNode(tokens []*Token, i int) bool {
	m := i
	for m > 0 && (isNodeProperty(tokens[m-1]) || tokens[m-1].Type() == token.CommentType) {
		m--
	}
	return m > 0 && isLoneMappingKey(tokens[m-1]) && blockKeyEmptyKeyColon(tokens, m-1) == i
}

// checkStandInKeyValue checks the value of the pair of a stand-in key, the
// "?" that markFlowCollectionKeys puts in front of a flow collection key
// outside every flow collection. tokens[v] is that "?". The key is the
// implicit key of a pair of a block mapping, as in "[a]: b" and
// "- [a]: b". It is also the first key of a compact mapping in the node of
// an explicit key, as in "? [a]: b". Either way, the column of the key is
// the column of its block mapping. Each line of a scalar value, or of the
// content of a block scalar, must stand right of that column. The function
// refuses the first line that does not. Blank lines do not count. A scalar
// on a later line than the ":", at or left of that column, starts the next
// pair. So the value is empty, as in "? [a]:\n  b: c\n: d". The
// indentation indicator of a block scalar counts from the column of the
// key. So each line of the content must start at that column plus the
// indicator or right of it, as in "- [a]: |2\n    x\n".
//
// Go-yaml's lexer does not track the column of a flow collection key. So
// it reads "b c" in "- [a]: b\n  c\n" and "? [a]: b\n  c\n: d", and it
// reads "x\n" in "- [a]: |\n  x\n". The scanner of internal/yamlscan ends
// the value at the column of the key, and the parse refuses the line that
// follows. The error takes the position of the first character of that
// line, so both token sources refuse the text at that line. The lexer also
// counts the indentation indicator from another column, so it reads
// "- [a]: |2\n    x\n" as "  x\n". The function refuses the content that
// the lexer reads with a different indentation than the indicator gives.
func checkStandInKeyValue(tokens []*Token, v int) error {
	if v >= len(tokens) || !isStandInKey(tokens[v]) {
		return nil
	}
	key := tokens[v]
	var (
		flows  []token.Type
		colon  = -1
		opened bool
	)
	for k := v + 1; k < len(tokens); k++ {
		flows = trackFlows(flows, tokens[k])
		if len(flows) > 0 {
			opened = true
		} else if opened {
			colon = k + 1
			break
		}
	}
	if colon < 0 || colon >= len(tokens) || tokens[colon].Type() != token.MappingValueType {
		return nil
	}
	var header, value *token.Token
	for _, tk := range tokens[colon+1:] {
		if !walkValueTokens(tk, func(raw *token.Token) bool {
			switch raw.Type {
			case token.TagType, token.CommentType:
				return true
			case token.LiteralType, token.FoldedType:
				header = raw
				return true
			}
			value = raw
			return false
		}) {
			break
		}
	}
	if value == nil {
		return nil
	}
	var (
		origin = value.Origin
		line   int
		// indent is the indentation of the content of a block scalar with
		// an indentation indicator.
		indent int
	)
	switch {
	case header != nil:
		// The content of a block scalar starts on the line after its
		// header, and its origin holds whole lines.
		line = header.Position.Line + 1
		if i := strings.IndexAny(header.Value, "123456789"); i >= 0 {
			indent = key.Column() - 1 + int(header.Value[i]-'0')
		}
	case isScalarType(&Token{Token: value}) &&
		value.Position.Line > tokens[colon].Line() && value.Position.Column <= key.Column():
		// The value of the pair is empty, and the scalar starts the next
		// entry of the compact mapping, as in "? [a]:\n  b: c\n: d".
		return nil
	case isScalarType(&Token{Token: value}):
		// The origin of the scalar starts right of the token before it,
		// so the text before its first line break does not count. The
		// line breaks before the value go before the line of the token.
		lead := origin[:len(origin)-len(strings.TrimLeft(origin, " \t\r\n"))]
		_, rest, ok := cutLine(origin)
		if !ok {
			return nil
		}
		line = value.Position.Line - lineBreaks(lead) + 1
		origin = rest
	default:
		return nil
	}
	// first is the indentation of the first line of the content that is
	// not blank, firstLine is its line, and firstRest is the text of the
	// value from the start of that line.
	var (
		first, firstLine = -1, 0
		firstRest        string
	)
	for rest := origin; rest != ""; line++ {
		// rest is the text of the value from the start of this line.
		text, next, _ := cutLine(rest)
		if strings.TrimSpace(text) != "" {
			spaces := leadingSpaces(text)
			switch {
			case spaces < key.Column():
				return errors.ErrSyntax("non-map value is specified", tokenAt(value, line, spaces+1, rest))
			case spaces < indent:
				return errors.ErrSyntax("invalid number of indent is specified in the multi-line header", tokenAt(value, line, spaces+1, rest))
			}
			if first < 0 {
				first, firstLine, firstRest = spaces, line, rest
			}
		}
		rest = next
	}
	if indent == 0 || first < 0 {
		return nil
	}
	for rest := value.Value; rest != ""; {
		text, next, _ := cutLine(rest)
		if strings.TrimSpace(text) != "" {
			if leadingSpaces(text) != first-indent {
				return errors.ErrSyntax("invalid number of indent is specified in the multi-line header", tokenAt(value, firstLine, first+1, firstRest))
			}
			break
		}
		rest = next
	}
	return nil
}

// cutLine slices s around the end of its first line. line holds that line
// with its line break, and rest holds the text after it. A "\r\n", a "\r"
// alone, and a "\n" each end a line, as they do for both token sources.
// found reports whether s holds a line break. Without one, line holds all
// of s.
func cutLine(s string) (line, rest string, found bool) {
	i := strings.IndexAny(s, "\r\n")
	if i < 0 {
		return s, "", false
	}
	n := i + 1
	if s[i] == '\r' && n < len(s) && s[n] == '\n' {
		n++
	}
	return s[:n], s[n:], true
}

// leadingSpaces returns the number of spaces at the start of text.
func leadingSpaces(text string) int {
	return len(text) - len(strings.TrimLeft(text, " "))
}

// tokenAt returns a copy of tk at the given line and column, so that an
// error can point at a line that tk spans. origin is the text of tk from
// the start of that line to its end. The printer of an error walks back
// through Prev from the error token to three lines above its line. It then
// prints the tokens that it reaches forward through Next. It stops at the
// last line of the origin of the error token and draws the caret below
// that line. So tokenAt splits tk into three copies. The first holds the
// text above the given line, the second holds that line, and the third
// holds the text below it. Prev and Next link the three copies, and
// tokenAt returns the second. It also copies the tokens before tk back to
// the first line that the printer shows. The walk forward from them then
// reaches the copies and not tk, and the caret stands below the given
// line.
func tokenAt(tk *token.Token, line, column int, origin string) *token.Token {
	text, below, _ := cutLine(origin)
	ret := tk.Clone()
	ret.Position.Line = line
	ret.Position.Column = column
	ret.Origin = text
	first := ret
	if head := tk.Origin[:len(tk.Origin)-len(origin)]; head != "" {
		first = tk.Clone()
		first.Origin = head
		first.Next = ret
		ret.Prev = first
	}
	if below != "" {
		tail := tk.Clone()
		tail.Position.Line = line + 1
		tail.Origin = below
		tail.Prev = ret
		ret.Next = tail
	}
	// The printer shows the lines from three lines above the line of the
	// error token, and from the first line at the least.
	minLine := max(line-3, 1)
	for prev := first.Prev; prev != nil && prev.Position.Line >= minLine; prev = prev.Prev {
		c := prev.Clone()
		c.Next = first
		first.Prev = c
		first = c
	}
	return ret
}

// walkValueTokens calls yield with each token of the text that tk holds,
// in order, until yield returns false. It skips the tokens of an anchor,
// the "&" and the name, because they do not belong to the content of the
// node. It reports whether yield returned true for each token.
func walkValueTokens(tk *Token, yield func(*token.Token) bool) bool {
	if tk.Group == nil {
		return yield(tk.Token)
	}
	if tk.Group.Type == TokenGroupAnchorName {
		return true
	}
	for _, t := range tk.Group.Tokens {
		if !walkValueTokens(t, yield) {
			return false
		}
	}
	return true
}

// startsBlockKeyExplicitKey reports whether the node of the explicit key
// at tokens[i], a "?" in a block mapping, is a block mapping whose first
// key is an explicit key, as in "? ? a\n: b" and "? \n  ? a\n: b". It is
// when the first token after the "?", past comments, is another "?" on the
// line of the "?", or on a later line right of its column. The "?" that
// markFlowCollectionKeys puts in front of an implicit key has an empty
// origin, and it does not count. Comments do not count, so each parse mode
// gives the same answer. createMapKeyByMappingKey groups the inner "?"
// with its node before createMapKeyByMappingValue asks about a ":", so a
// group that starts with a "?" counts too. Anchors and tags can stand
// before the inner "?", on the line of the outer "?" and on later lines
// right of its column, as blockKeyPropertiesEnd finds them. They belong
// to the mapping, whose inner "?" then stands on a later line than the
// last of them, as in "? !t\n  ? a\n: b" and "? &x\n  ? a\n: b". YAML
// does not let a block mapping start on the line of its properties, so
// "? !t ? a" does not count.
func startsBlockKeyExplicitKey(tokens []*Token, i int) bool {
	key := tokens[i]
	end := blockKeyPropertiesEnd(tokens, i)
	j := skipComments(tokens, end)
	if j >= len(tokens) {
		return false
	}
	next := tokens[j]
	if next.Line() != key.Line() && next.Column() <= key.Column() {
		return false
	}
	if end > i+1 && next.Line() == tokens[end-1].Line() {
		return false
	}
	return next.Type() == token.MappingKeyType && next.RawToken().Origin != ""
}

// isImplicitBlockKey reports whether tk can be the implicit key of a pair
// in a compact mapping. Such a key is a scalar, an alias, or a "<<" merge
// key, or a scalar with the anchor or the tag that a token group ties to
// it.
func isImplicitBlockKey(tk *Token) bool {
	switch tk.GroupType() {
	case TokenGroupAnchor, TokenGroupAlias, TokenGroupScalarTag:
		return true
	case TokenGroupNone:
		return isScalarType(tk) || tk.Type() == token.MergeKeyType
	}
	return false
}

// isNodeProperty reports whether tk is an anchor or a tag that no group
// ties to a scalar.
func isNodeProperty(tk *Token) bool {
	return tk.GroupType() == TokenGroupAnchorName ||
		tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType
}

// closesBlockCollectionKey reports whether the ":" at tokens[i] takes the
// value of an explicit key whose node is a block sequence, a compact
// mapping, or a block mapping that starts with an explicit key, as in
// "? - a\n  - b\n: c", "? a: b\n: c", and "? ? a\n: b". The ":" must
// open its line at the column of the "?" of such a key. Each token between
// the "?" and the ":" must stand right of that column, except the "-"
// entries of a sequence at the column of the "?", as in "? \n- a\n: c".
// Comments do not count, so each parse mode gives the same answer, as in
// "? - a\n# c\n: b".
func closesBlockCollectionKey(tokens []*Token, i int) bool {
	colon := tokens[i]
	n := skipCommentsBack(tokens, i)
	if n == 0 || tokens[n-1].Line() == colon.Line() {
		return false
	}
	for j := n - 1; j >= 0; j-- {
		tk := tokens[j]
		switch {
		case tk.Type() == token.CommentType, tk.Column() > colon.Column():
		case tk.Column() < colon.Column():
			return false
		case isLoneMappingKey(tk):
			return startsBlockKeySequence(tokens, j) || startsBlockKeyCompactMapping(tokens, j) ||
				startsBlockKeyExplicitKey(tokens, j)
		case tk.GroupType() != TokenGroupNone || tk.Type() != token.SequenceEntryType:
			return false
		}
	}
	return false
}

// endsEmptyKeyNode reports whether tk ends the node of an explicit key in
// a flow collection. A ":", a ",", or the end of a flow collection does.
// Right after the "?", or after comment lines below it, such a token leaves
// the key without a node, as in "{? : b}" and "{? \n# c\n : b}". After the
// properties of the node, it leaves the properties without content, as in
// "{? &x : b}".
func endsEmptyKeyNode(tk *Token) bool {
	if tk.GroupType() != TokenGroupNone {
		return false
	}
	switch tk.Type() {
	case token.MappingValueType, token.CollectEntryType, token.MappingEndType, token.SequenceEndType:
		return true
	}
	return false
}

// endsFlowNode reports whether tk, a token in a flow collection, ends the
// node before it. A "," or the end of a flow collection does.
func endsFlowNode(tk *Token) bool {
	if tk.GroupType() != TokenGroupNone {
		return false
	}
	switch tk.Type() {
	case token.CollectEntryType, token.MappingEndType, token.SequenceEndType:
		return true
	}
	return false
}

// hasOnlyProperties reports whether the node of an explicit key at
// tokens[i] in a flow collection holds anchors and tags that a ":", a ",",
// or the end of a flow collection follows, as in "&x ]", "!t &x ,", and
// "&x !!int :". Comments between them do not count, so each parse mode
// gives the same answer. A tag that isCutVerbatimTag reports does not
// count as a whole tag.
func hasOnlyProperties(tokens []*Token, i int) bool {
	props := false
	for ; i < len(tokens); i++ {
		tk := tokens[i]
		switch {
		case tk.Type() == token.CommentType:
		case tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType && isCutVerbatimTag(tk.RawToken()):
			return false
		case tk.GroupType() == TokenGroupAnchorName,
			tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
			props = true
		default:
			return props && endsEmptyKeyNode(tk)
		}
	}
	return false
}

// followsKeyProperties reports whether tokens[:n] end with the "?" of an
// explicit key outside a token group and then only the anchors and the
// tags of its node, as in "? &x !t". The node might have no properties
// yet, as in "?". Comments between them do not count, so each parse mode
// gives the same answer.
func followsKeyProperties(tokens []*Token, n int) bool {
	for n = skipCommentsBack(tokens, n); n > 0; n = skipCommentsBack(tokens, n-1) {
		switch tk := tokens[n-1]; {
		case isLoneMappingKey(tk):
			return true
		case tk.GroupType() == TokenGroupAnchorName,
			tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
		default:
			return false
		}
	}
	return false
}

// isCutVerbatimTag reports whether tk is a tag that starts with "!<" and
// does not end with ">". In a flow collection, go-yaml's lexer ends a tag
// at a ",", also inside the "<" and the ">" of a verbatim tag. So the
// lexer reads "!<tag:yaml.org,2002:str>" there as the tag
// "!<tag:yaml.org", a ",", and a scalar. A "," does not end the node of
// such a tag, so the parse keeps go-yaml's refusal of the text. The
// scanner of internal/yamlscan keeps that tag whole, and it refuses a
// verbatim tag that does not end at its ">".
func isCutVerbatimTag(tk *token.Token) bool {
	return strings.HasPrefix(tk.Value, "!<") && !strings.HasSuffix(tk.Value, ">")
}

// flowCollectionKeyEnds returns the "]" and "}" tokens that close the flow
// collection that is the node of an explicit key, each with the "?" of its
// key. Such a key is a "?" that createMapKeyByMappingKey leaves out of a
// group. It returns nil when the tokens hold no such key.
func flowCollectionKeyEnds(tokens []*Token) map[*Token]*Token {
	var ends map[*Token]*Token
	// opens holds, for each flow collection that holds the token, the "?"
	// of the key whose node is the collection, or nil, the innermost last.
	var opens []*Token
	var key *Token
	for _, tk := range tokens {
		switch {
		case tk.GroupType() == TokenGroupNone && tk.Type() == token.MappingKeyType:
			key = tk
		case tk.Type() == token.CommentType:
			// A comment line can stand between the "?" or the properties
			// and the node, so it keeps the "?" before it too.
		case tk.GroupType() == TokenGroupAnchorName,
			tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType:
			// The properties of a node keep the "?" before them.
		case tk.Type() == token.MappingStartType || tk.Type() == token.SequenceStartType:
			opens = append(opens, key)
			key = nil
		case tk.Type() == token.MappingEndType || tk.Type() == token.SequenceEndType:
			if len(opens) > 0 {
				if k := opens[len(opens)-1]; k != nil {
					if ends == nil {
						ends = map[*Token]*Token{}
					}
					ends[tk] = k
				}
				opens = opens[:len(opens)-1]
			}
			key = nil
		default:
			key = nil
		}
	}
	return ends
}

func createMapKeyByMappingValue(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	keyEnds := flowCollectionKeyEnds(tokens)
	// flows holds the type of the "[" or "{" of each flow collection that
	// holds the token, the innermost last.
	var flows []token.Type
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.Type() {
		case token.MappingValueType:
			if len(flows) == 0 && tk.GroupType() == TokenGroupNone && startsEmptyBlockKey(tokens, i, keyEnds) {
				// The ":" starts a pair of a block mapping whose implicit
				// key is empty, as in ": b", "a: b\n: c", and "- : b".
				// The parser reads the ":" as a pair with a null key.
				ret = append(ret, tk)
				continue
			}
			if i == 0 {
				return nil, errors.ErrSyntax("unexpected key name", tk.RawToken())
			}
			if len(flows) == 0 && tk.GroupType() == TokenGroupNone && followsBlockKeyProperties(tokens, i) {
				// The ":" follows the properties of an explicit key
				// without content in a block mapping, as in "? &x\n: b",
				// and the parser reads it after that key.
				ret = append(ret, tk)
				continue
			}
			if tk.GroupType() == TokenGroupNone && len(flows) > 0 && startsFlowEntry(tokens, i) {
				// The ":" follows the "[", the "{", or a "," of a flow
				// collection, as in "[: b]" and "{: b}", so the key of the
				// pair is empty. The parser reads the ":" as a pair with a
				// null key.
				ret = append(ret, tk)
				continue
			}
			if len(flows) == 0 && tk.GroupType() == TokenGroupNone && closesBlockCollectionKey(tokens, i) {
				// The ":" follows the block sequence, the compact mapping,
				// or the block mapping of explicit keys of an explicit key
				// in a block mapping, as in "? - a\n: b", "? a: b\n: c",
				// and "? ? a\n: b", and the parser reads it after that key.
				ret = append(ret, tk)
				continue
			}
			if tokens[i-1].Type() == token.CommentType && (len(flows) == 0 || tk.GroupType() == TokenGroupNone) {
				if n := skipCommentsBack(tokens, i); n > 0 && endsBlockExplicitKey(tokens[n-1], keyEnds) {
					// Comment lines stand between an explicit key and its
					// ":", as in "? a\n# c\n: b". Comments do not count, so
					// the ":" takes the key that it takes without them.
					//
					// niceyaml: in a flow collection too, as in
					// "{? a\n# c\n: b}" and "{[a]\n# c\n: b}". Go-yaml reads
					// the comment there as the key of the ":".
					if tokens[n-1].GroupType() != TokenGroupMapKey {
						ret = append(ret, tk)
						continue
					}
					// The group holds the comment lines, so the value of
					// the key takes them as its head comment.
					ret = ret[:len(ret)-(i-n)]
					mapKeyTk := tokens[n-1]
					newTk := &Token{Token: mapKeyTk.Token, Group: mapKeyTk.Group}
					mapKeyTk.Token = nil
					mapKeyTk.Group = &TokenGroup{
						Type:   TokenGroupMapKey,
						Tokens: slices.Clip(append(append([]*Token{newTk}, tokens[n:i]...), tk)),
					}
					continue
				}
			}
			if key := keyEnds[tokens[i-1]]; key != nil &&
				(len(flows) > 0 || tk.Line() != tokens[i-1].Line() || key.RawToken().Origin == "") {
				// The ":" follows the flow collection of an explicit key,
				// and the parser reads it after that key. In a block
				// mapping, the ":" must stand on a later line. The "?" that
				// markFlowCollectionKeys puts in front of an implicit key,
				// as in "[a]: b" and "? [a]: b", has an empty origin, and
				// its ":" stands on the line of the collection. Any other
				// ":" on the line of the collection makes the collection a
				// key that spans lines, as in "? [a,\n b]: c", and go-yaml
				// refuses such a key.
				ret = append(ret, tk)
				continue
			}
			if prev := tokens[i-1]; prev.GroupType() == TokenGroupNone && prev.Type() == token.MappingKeyType {
				// The ":" follows the "?" of an explicit key without a
				// node, as in "{? : b}", and the parser reads it after
				// that key.
				ret = append(ret, tk)
				continue
			}
			// start is the index of the first anchor or tag before the
			// ":". In a flow sequence, the key of a pair stands on the
			// line of its ":", as markFlowCollectionKeys requires.
			start := keyPropertiesStart(tokens, i)
			entryProperties := start < i && len(flows) > 0 && startsFlowEntry(tokens, start) &&
				(flows[len(flows)-1] == token.MappingStartType || tk.Line() == tokens[start].Line())
			if tk.GroupType() == TokenGroupNone && len(flows) > 0 && (followsKeyProperties(tokens, i) || entryProperties) {
				// The ":" follows the properties of an explicit key
				// without content, as in "{? &x : b}" and
				// "[? &x !!int : b]", and the parser reads it after that
				// key. The properties of an implicit key at the start of
				// an entry read the same way, as in "{&x : b}" and
				// "[!t &x : b]".
				ret = append(ret, tk)
				continue
			}
			if start := linePropertiesStart(tokens, i); len(flows) == 0 && tk.GroupType() == TokenGroupNone && start < i {
				// The anchors and tags of an implicit key of a block
				// mapping stand right before the ":", as in "&x : b" and
				// "!t &x : b". The group holds each of them, so the key
				// takes all of them. The group has no spare capacity, so
				// the default value that the parse of a secondary tag
				// inserts into it does not overwrite the ":".
				//
				// A block mapping cannot start where the properties of
				// "a: &x !!str : b" and "--- &x !!str : b" stand. The
				// group starts at the first property there too, so the
				// parse refuses it as it refuses "a: !!str : b". Go-yaml
				// groups only the tag with the ":", so it reads the anchor
				// as the anchor of a mapping.
				ret = ret[:len(ret)-(i-start)]
				keyTokens := make([]*Token, 0, i-start+1)
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:           TokenGroupMapKey,
						Tokens:         append(append(keyTokens, tokens[start:i]...), tk),
						onlyProperties: blockKeyPropertiesStart(tokens, i) >= 0,
					},
				})
				continue
			}
			if n := skipCommentsBack(tokens, i); n > 0 && n < i && tk.GroupType() == TokenGroupNone &&
				len(flows) > 0 && isNotMapKeyType(tokens[n-1]) {
				// niceyaml: comment lines stand between a token that
				// cannot end a key and a ":" in a flow collection, as in
				// "[[a]\n# c\n: b]". Comments do not count, so the parse
				// refuses the ":" as it does without them. Go-yaml reads
				// the comment as the key of the ":".
				return nil, errors.ErrSyntax("found an invalid key for this map", tk.RawToken())
			}
			if n := skipCommentsBack(tokens, i); n > 0 && n < i && tk.GroupType() == TokenGroupNone &&
				len(flows) > 0 && tokens[n-1].GroupType() != TokenGroupMapKey &&
				startsFlowEntry(tokens, keyPropertiesStart(tokens, n-1)) {
				// Comment lines stand between an implicit key at the start
				// of an entry of a flow collection and its ":", as in
				// "{a\n# c\n: b}" and "[!!str\n# c\n: b]". Comments do
				// not count, so the ":" takes the key that it takes without
				// them. The group holds the comment lines, so the value of
				// the key takes them as its head comment. The key in the
				// group keeps its line comment, as in "{a # c\n# d\n: b}".
				// A scalar in the value of an entry does not start an
				// entry, so "{x: 'a'\n# c\n: b}" keeps go-yaml's refusal.
				// The group has no spare capacity, so the default value
				// that the parse of a secondary tag inserts into it does
				// not overwrite the ":".
				ret = ret[:len(ret)-(i-n)]
				mapKeyTk := tokens[n-1]
				newTk := &Token{Token: mapKeyTk.Token, Group: mapKeyTk.Group, LineComment: mapKeyTk.LineComment}
				mapKeyTk.Token = nil
				mapKeyTk.LineComment = nil
				mapKeyTk.Group = &TokenGroup{
					Type:   TokenGroupMapKey,
					Tokens: slices.Clip(append(append([]*Token{newTk}, tokens[n:i]...), tk)),
				}
				continue
			}
			// niceyaml: comment lines can stand between an implicit key of a
			// block mapping and a ":" on a later line, as in "a\n# c\n: 1".
			// The parse refuses that key as it does without them.
			n := i
			if len(flows) == 0 {
				n = skipCommentsBack(tokens, i)
				ret = ret[:len(ret)-(i-n)]
			}
			mapKeyTk := tokens[n-1]
			if isNotMapKeyType(mapKeyTk) {
				return nil, errors.ErrSyntax("found an invalid key for this map", tokens[i].RawToken())
			}
			// A key with a line comment stands on a line above its ":",
			// as in "{a # c\n: b}" and "{!t # l\n: 1}". The key in the
			// group keeps the line comment.
			newTk := &Token{Token: mapKeyTk.Token, Group: mapKeyTk.Group, LineComment: mapKeyTk.LineComment}
			mapKeyTk.LineComment = nil
			mapKeyTk.Token = nil
			mapKeyTk.Group = &TokenGroup{
				Type:   TokenGroupMapKey,
				Tokens: []*Token{newTk, tk},
			}
		default:
			flows = trackFlows(flows, tk)
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

// startsEmptyBlockKey reports whether the ":" at tokens[i], outside every
// flow collection and every token group, starts a pair of a block mapping
// whose implicit key is empty. keyEnds holds the ends of the flow
// collections of explicit keys, as flowCollectionKeyEnds returns them.
// Comments do not count, so each parse mode gives the same answer.
//
// The ":" starts an empty key when no token comes before it, as in ": b".
// On the line of the ":", only a "-", a "?", or the ":" of an explicit key
// can come before it, as in "- : b", "? : b", and "? a\n: : b". A ":" that
// starts the node of an explicit key also starts an empty key on a later
// line, as in "? \n  : b" and "? &x\n  : b". Go-yaml reads any other
// token that ends on the line of the ":" as its key, so "key: : b" and
// "this\n is\n  invalid: x" keep their readings.
//
// The token before the ":" can end on another line. Then a "?" on an
// earlier line can take the ":" as the end of its explicit key, as
// explicitKeyTakesColon says. A node alone on its line at the column of
// the ":", or alone after a "-" there, stays the key of the ":". Go-yaml
// reads "\"a\"\n: 1" and "- \"q\"\n  : 1" that way. Any other token leaves
// the key empty. Such a token is the value of a pair, as in "a: b\n: c", a
// node at another column, as in "a:\n  ? b\n: c", an anchor or a tag
// without content at any column, as in "&x\n: c" and "!t\n  : c", or an
// indicator, as in "a:\n: c". The anchor or the tag then belongs to the
// mapping that the ":" starts. The parser refuses the ":" when it stands at
// or left of the column of the entry around a tag, as in "a:\n  !t\n: 1".
func startsEmptyBlockKey(tokens []*Token, i int, keyEnds map[*Token]*Token) bool {
	colon := tokens[i]
	n := skipCommentsBack(tokens, i)
	if n == 0 {
		return true
	}
	if opensBlockKeyNode(tokens, i) {
		return true
	}
	prev := tokens[n-1]
	if endLine(prev) == colon.Line() {
		return isLoneSequenceEntry(prev) || endsExplicitKeyColon(tokens, n-1, keyEnds)
	}
	if explicitKeyTakesColon(tokens, n, colon) {
		return false
	}
	if isNotMapKeyType(prev) || isNodeProperty(prev) {
		return true
	}
	if prev.Column() != colon.Column() {
		return true
	}
	// The node stands at the column of the ":". It is the key of the ":"
	// when only "-" entries stand before it on its line.
	j := n - 2
	for j >= 0 && isLoneSequenceEntry(tokens[j]) && tokens[j].Line() == prev.Line() {
		j--
	}
	return j >= 0 && endLine(tokens[j]) >= prev.Line()
}

// endLine returns the line where tk ends. A plain or quoted scalar can
// span lines below its position. The origin of a token also holds the
// whitespace around it, such as the line break before a ":" or after a
// line of a block scalar. Those line breaks do not count. The scanner puts
// the content of a block scalar without text where the next token starts,
// as in "? a\n: |\n: b". Such a scalar ends on the line of its header.
func endLine(tk *Token) int {
	tk = lastGroupToken(tk)
	if header := emptyBlockScalarHeader(tk.RawToken()); header != nil {
		return header.Position.Line
	}
	return tk.Line() + lineBreaks(strings.TrimSpace(tk.RawToken().Origin))
}

// emptyBlockScalarHeader returns the header of the block scalar whose
// content is tk, when that content holds no text, as in "|\n: b". It
// returns nil for any other token. Comments can stand between the header
// and the content.
func emptyBlockScalarHeader(tk *token.Token) *token.Token {
	if tk.Type != token.StringType || strings.Trim(tk.Origin, " \t\r\n") != "" {
		return nil
	}
	header := tk.Prev
	for header != nil && header.Type == token.CommentType {
		header = header.Prev
	}
	if header == nil || header.Type != token.LiteralType && header.Type != token.FoldedType {
		return nil
	}
	return header
}

// lineBreaks counts the line breaks of s. A "\r\n" counts once, and a
// "\r" alone counts too.
func lineBreaks(s string) int {
	return strings.Count(s, "\n") + strings.Count(s, "\r") - strings.Count(s, "\r\n")
}

// isLoneSequenceEntry reports whether tk is a "-" outside a token group.
func isLoneSequenceEntry(tk *Token) bool {
	return tk.GroupType() == TokenGroupNone && tk.Type() == token.SequenceEntryType
}

// isStandInKey reports whether tk is the "?" that markFlowCollectionKeys
// puts in front of a flow collection key. The text does not hold it, so
// its origin is empty.
func isStandInKey(tk *Token) bool {
	return isLoneMappingKey(tk) && tk.RawToken().Origin == ""
}

// endsExplicitKeyColon reports whether tokens[c], a ":" outside a token
// group, is the ":" of an explicit key in a block mapping, as in
// "? a\n:". createMapKeyByMappingValue groups such a ":" with the "?" and
// the node of its key in place, so the group before the ":" ends with it.
// The ":" of a key without a node, or of a key whose node is a flow
// collection or a block collection, stays out of a group. It then stands
// on a line below the "?" or the "]" or "}" before it, as in "? \n:" and
// "? [a]\n:", or closesBlockCollectionKey takes it, as in "? - a\n:". The
// ":" of a key that holds only an anchor and other properties stays out of
// a group too, as in "? &x\n:". explicitKeyTakesColon tells it from the ":"
// of an empty implicit key left of the "?", as in "a:\n  ? &x\n:". The
// block collection of an outer explicit key can end with a key that holds
// only an anchor, as in "? a: b\n  ? &x\n:", or with a key whose group has
// no ":", as in "? ? a\n:". closesBlockCollectionKey then finds the ":" of
// the outer "?".
// Comment lines can stand between the key and the ":". The ":" of
// "? \n  :" starts an empty key in the node of the "?", so it does not
// count.
func endsExplicitKeyColon(tokens []*Token, c int, keyEnds map[*Token]*Token) bool {
	colon := tokens[c]
	if colon.GroupType() != TokenGroupNone || colon.Type() != token.MappingValueType {
		return false
	}
	m := skipCommentsBack(tokens, c)
	if m == 0 {
		return false
	}
	key := tokens[m-1]
	switch {
	case key.GroupType() == TokenGroupMapKey && key.Group.Last() == colon:
		return key.Group.First().Type() == token.MappingKeyType
	case isLoneMappingKey(key):
		return blockKeyEmptyKeyColon(tokens, m-1) != c
	case keyEnds[key] != nil:
		return endLine(key) != colon.Line()
	}
	if followsBlockKeyProperties(tokens, c) && explicitKeyTakesColon(tokens, m, colon) {
		return true
	}
	return closesBlockCollectionKey(tokens, c)
}

// explicitKeyTakesColon reports whether the "?" of an explicit key on a
// line before the ":" colon takes it as the end of its key, as go-yaml
// takes it. tokens[:n] are the tokens before the ":", and the last of them
// ends on an earlier line than the ":". The search walks back from the
// ":". A "?" at the column of the ":" takes it, as in "? a\n: b" and
// "- ? a\n  : b". So does a "?" left of that column, as in "? a\n  : b".
// The search ends without a match at a "?" whose key has a ":" of its own,
// as in "? a\n:\n  : b" and "? a: b\n  : c". It also ends at any other
// token that starts a line at or left of the column of the ":", as in
// "? a\n: b\n: c".
// The "?" that markFlowCollectionKeys puts in front of a flow collection
// key does not stand in the text, so the search passes it, as in
// "[a]: b\n: c".
func explicitKeyTakesColon(tokens []*Token, n int, colon *Token) bool {
	for j := n - 1; j >= 0; j-- {
		tk := tokens[j]
		if tk.Type() == token.CommentType || isStandInKey(tk) || tk.Column() > colon.Column() {
			continue
		}
		if tk.Type() == token.MappingKeyType {
			return !explicitKeyHasColon(tokens, j)
		}
		if startsLineOfText(tokens, j) {
			return false
		}
	}
	return false
}

// explicitKeyHasColon reports whether the explicit key at tokens[j] has a
// ":" of its own. The group of a "?" and its node ends with that ":", as
// createMapKeyByMappingValue groups it. A "?" whose node is a compact
// mapping stays out of a group. The group of the first key of that mapping
// and its ":" follows the "?" on its line, as in "? a: b". A flow
// collection key can be that first key instead, as in "? [a]: b". Its "?",
// which markFlowCollectionKeys puts in front of it, then follows the "?"
// on its line. That first key can also hold only anchors and tags, as in
// "? &x : b". They stay out of a group, so the ":" follows them on the
// line of the "?". When that first key is empty, the ":" follows the "?"
// itself, as in "? : b".
func explicitKeyHasColon(tokens []*Token, j int) bool {
	tk := tokens[j]
	if tk.GroupType() == TokenGroupMapKey {
		return tk.Group.Last().Type() == token.MappingValueType
	}
	k := skipComments(tokens, j+1)
	if k >= len(tokens) {
		return false
	}
	next := tokens[k]
	if isStandInKey(next) || next.GroupType() == TokenGroupNone && next.Type() == token.MappingValueType {
		return next.Line() == tk.Line()
	}
	if end := blockKeyPropertiesEnd(tokens, j); end < len(tokens) && tokens[end].Line() == tk.Line() &&
		blockKeyPropertiesStart(tokens, end) >= 0 {
		return true
	}
	return next.GroupType() == TokenGroupMapKey && next.Line() == tk.Line() &&
		next.Group.Last().Type() == token.MappingValueType
}

// startsLineOfText reports whether tokens[j] is the first token of its
// line in the text. The "?" that markFlowCollectionKeys puts in front of a
// flow collection key does not count, so the "[" of "[a]: b" starts its
// line.
func startsLineOfText(tokens []*Token, j int) bool {
	k := j - 1
	for k >= 0 && isStandInKey(tokens[k]) {
		k--
	}
	return k < 0 || endLine(tokens[k]) < tokens[j].Line()
}

// endsBlockExplicitKey reports whether tk ends an explicit key in a block
// mapping, so that a ":" after it takes that key. tk is the group of a
// "?" and its node, as in "? a", or a "?" without a node, as in "? \n".
// It is also the "]" or "}" that closes the flow collection of a key, as
// keyEnds holds it, as in "? [a]\n".
func endsBlockExplicitKey(tk *Token, keyEnds map[*Token]*Token) bool {
	switch {
	case isLoneMappingKey(tk), keyEnds[tk] != nil:
		return true
	case tk.GroupType() == TokenGroupMapKey:
		return tk.Group.First().Type() == token.MappingKeyType
	}
	return false
}

// startsFlowEntry reports whether tokens[i] starts an entry of a flow
// collection. It does when the "[", the "{", or a "," of the collection
// comes before it, past the comment lines between them.
func startsFlowEntry(tokens []*Token, i int) bool {
	n := skipCommentsBack(tokens, i)
	if n == 0 || tokens[n-1].GroupType() != TokenGroupNone {
		return false
	}
	switch tokens[n-1].Type() {
	case token.SequenceStartType, token.MappingStartType, token.CollectEntryType:
		return true
	}
	return false
}

// secondaryTagScope tracks the "%TAG !!" directive with a custom prefix
// that governs the tokens of a stream, as the parser tracks it. The token
// groups form before the parse reads the directives, so the scope reads
// the tokens of each directive. Create instances with the zero value.
type secondaryTagScope struct {
	// pending reports whether a directive before the next "---" gives "!!"
	// a custom prefix.
	pending bool
	// active reports whether such a directive governs the current
	// document.
	active bool
}

// track updates s at tokens[i]. A "%TAG !!" directive sets the pending
// flag, unless its prefix is "tag:yaml.org,2002:", the default prefix of
// "!!". The next "---" makes the pending flag active, and the "---" or the
// "..." after it ends the document that the directive governs.
//
//	%TAG !! tag:a,2000:
//	---
//	!!int 3 <= active
//	---
//	!!int 3 <= not active
func (s *secondaryTagScope) track(tokens []*Token, i int) {
	tk := tokens[i]
	switch tk.Type() {
	case token.DirectiveType:
		if i+3 < len(tokens) && tokens[i+1].RawToken().Value == "TAG" && tokens[i+2].RawToken().Value == "!!" &&
			tokens[i+2].Line() == tk.Line() && tokens[i+3].Line() == tk.Line() {
			s.pending = tokens[i+3].RawToken().Value != "tag:yaml.org,2002:"
		}
	case token.DocumentHeaderType:
		s.active = s.pending
		s.pending = false
	case token.DocumentEndType:
		s.active = false
	}
}

// trackFlows returns flows after tk, a token of a stream, which can be a
// group. Each "[" or "{" adds its type to flows, and each "]" or "}"
// removes the last type.
func trackFlows(flows []token.Type, tk *Token) []token.Type {
	if tk.Group != nil {
		for _, t := range tk.Group.Tokens {
			flows = trackFlows(flows, t)
		}
		return flows
	}
	switch tk.Type() {
	case token.SequenceStartType, token.MappingStartType:
		flows = append(flows, tk.Type())
	case token.SequenceEndType, token.MappingEndType:
		if len(flows) > 0 {
			flows = flows[:len(flows)-1]
		}
	}
	return flows
}

func createMapKeyValueTokenGroups(tokens []*Token) []*Token {
	ret := make([]*Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.GroupType() {
		case TokenGroupMapKey:
			if len(tokens) <= i+1 {
				ret = append(ret, tk)
				continue
			}
			if tk.Group.Last().Type() != token.MappingValueType {
				// niceyaml: an explicit key without a ":" does not have
				// a value, as in "? !!map c" and "? 'a' b". So the token
				// after it stays out of the group, and the parser refuses
				// it.
				ret = append(ret, tk)
				continue
			}
			valueTk := tokens[i+1]
			if tk.Line() != valueTk.Line() {
				ret = append(ret, tk)
				continue
			}
			if valueTk.GroupType() == TokenGroupAnchorName {
				ret = append(ret, tk)
				continue
			}
			if valueTk.Type() == token.TagType && valueTk.GroupType() != TokenGroupScalarTag {
				ret = append(ret, tk)
				continue
			}

			if isScalarType(valueTk) || valueTk.Type() == token.TagType {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupMapKeyValue,
						Tokens: []*Token{tk, valueTk},
					},
				})
				i++
			} else {
				ret = append(ret, tk)
				continue
			}
		default:
			ret = append(ret, tk)
		}
	}
	return ret
}

func createDirectiveTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.Type() {
		case token.DirectiveType:
			if i+1 >= len(tokens) {
				return nil, errors.ErrSyntax("undefined directive value", tk.RawToken())
			}
			directiveName := &Token{
				Group: &TokenGroup{
					Type:   TokenGroupDirectiveName,
					Tokens: []*Token{tk, tokens[i+1]},
				},
			}
			i++
			var valueTks []*Token
			for j := i + 1; j < len(tokens); j++ {
				if tokens[j].Line() != tk.Line() {
					break
				}
				valueTks = append(valueTks, tokens[j])
				i++
			}
			// %YAML 1.2
			// # c <=
			// ---
			//
			// Comment lines can stand between a directive and its
			// header. The parse of the document gives them to the
			// directive.
			next := i + 1
			for next < len(tokens) && tokens[next].Type() == token.CommentType {
				next++
			}
			// %YAML 1.2
			// %TAG !e! tag:e.com,2000: <=
			// ---
			//
			// Any number of directives can stand before the header.
			if next >= len(tokens) || (tokens[next].Type() != token.DocumentHeaderType && tokens[next].Type() != token.DirectiveType) {
				return nil, errors.ErrSyntax("unexpected directive value. document not started", tk.RawToken())
			}
			if len(valueTks) != 0 {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupDirective,
						Tokens: append([]*Token{directiveName}, valueTks...),
					},
				})
			} else {
				ret = append(ret, directiveName)
			}
		default:
			ret = append(ret, tk)
		}
	}
	return ret, nil
}

func createDocumentTokens(tokens []*Token) ([]*Token, error) {
	var ret []*Token
	for i := 0; i < len(tokens); i++ {
		tk := tokens[i]
		switch tk.Type() {
		case token.DocumentHeaderType:
			if i != 0 {
				ret = append(ret, splitDirectiveTokens(tokens[:i])...)
			}
			if i+1 == len(tokens) {
				// if current token is last token, add DocumentHeader only tokens to ret.
				return append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupDocument,
						Tokens: []*Token{tk},
					},
				}), nil
			}
			if tokens[i+1].Type() == token.DocumentEndType {
				// The marker ends the empty document of the header.
				tks, err := createDocumentTokens(tokens[i+1:])
				if err != nil {
					return nil, err
				}
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupDocument,
						Tokens: []*Token{tk, tokens[i+1]},
					},
				})
				return append(ret, tks...), nil
			}
			if tokens[i+1].Type() == token.DocumentHeaderType {
				// The next header starts a document of its own.
				tks, err := createDocumentTokens(tokens[i+1:])
				if err != nil {
					return nil, err
				}
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupDocument,
						Tokens: []*Token{tk},
					},
				})
				return append(ret, tks...), nil
			}
			if tokens[i].Line() == tokens[i+1].Line() {
				switch tokens[i+1].GroupType() {
				case TokenGroupMapKey, TokenGroupMapKeyValue:
					return nil, errors.ErrSyntax("value cannot be placed after document separator", tokens[i+1].RawToken())
				}
				switch tokens[i+1].Type() {
				case token.SequenceEntryType:
					return nil, errors.ErrSyntax("value cannot be placed after document separator", tokens[i+1].RawToken())
				}
				if isLoneMappingKey(tokens[i+1]) {
					// An explicit key in block context cannot start on the
					// line of the separator either, with or without a node.
					return nil, errors.ErrSyntax("value cannot be placed after document separator", tokens[i+1].RawToken())
				}
			}
			tks, err := createDocumentTokens(tokens[i+1:])
			if err != nil {
				return nil, err
			}
			if len(tks) != 0 {
				tks[0].SetGroupType(TokenGroupDocument)
				tks[0].Group.Tokens = append([]*Token{tk}, tks[0].Group.Tokens...)
				return append(ret, tks...), nil
			}
			return append(ret, &Token{
				Group: &TokenGroup{
					Type:   TokenGroupDocument,
					Tokens: []*Token{tk},
				},
			}), nil
		case token.DocumentEndType:
			if i != 0 {
				ret = append(ret, &Token{
					Group: &TokenGroup{
						Type:   TokenGroupDocument,
						Tokens: tokens[0 : i+1],
					},
				})
			}
			if i+1 == len(tokens) {
				return ret, nil
			}
			// YAML allows only a comment on the line of the marker, and
			// createLineCommentTokenGroups has already folded that comment
			// into the marker. So the case refuses any token on the line of
			// the marker. A token on a later line opens the next document.
			if tk.Line() == tokens[i+1].Line() {
				return nil, errors.ErrSyntax("unexpected end content", tokens[i+1].RawToken())
			}

			tks, err := createDocumentTokens(tokens[i+1:])
			if err != nil {
				return nil, err
			}
			return append(ret, tks...), nil
		}
	}
	return append(ret, &Token{
		Group: &TokenGroup{
			Type:   TokenGroupDocument,
			Tokens: tokens,
		},
	}), nil
}

// splitDirectiveTokens splits the tokens before a document header into one
// group per directive, so that each directive reads as a document of its
// own. The tokens before the first directive, such as its head comment, stay
// in the group of that directive, and so do the tokens after each directive.
// Tokens that hold no directive stay in one group.
func splitDirectiveTokens(tokens []*Token) []*Token {
	var (
		ret   []*Token
		start int
		seen  bool
	)
	for i, tk := range tokens {
		switch tk.GroupType() {
		case TokenGroupDirective, TokenGroupDirectiveName:
			if seen {
				ret = append(ret, &Token{
					Group: &TokenGroup{Tokens: tokens[start:i]},
				})
				start = i
			}
			seen = true
		}
	}
	return append(ret, &Token{
		Group: &TokenGroup{Tokens: tokens[start:]},
	})
}

func isScalarType(tk *Token) bool {
	switch tk.GroupType() {
	case TokenGroupMapKey, TokenGroupMapKeyValue:
		return false
	}
	typ := tk.Type()
	return typ == token.AnchorType ||
		typ == token.AliasType ||
		typ == token.LiteralType ||
		typ == token.FoldedType ||
		typ == token.NullType ||
		typ == token.ImplicitNullType ||
		typ == token.BoolType ||
		typ == token.IntegerType ||
		typ == token.BinaryIntegerType ||
		typ == token.OctetIntegerType ||
		typ == token.HexIntegerType ||
		typ == token.FloatType ||
		typ == token.InfinityType ||
		typ == token.NanType ||
		typ == token.StringType ||
		typ == token.SingleQuoteType ||
		typ == token.DoubleQuoteType
}

func isNotMapKeyType(tk *Token) bool {
	typ := tk.Type()
	return typ == token.DirectiveType ||
		typ == token.DocumentHeaderType ||
		typ == token.DocumentEndType ||
		typ == token.CollectEntryType ||
		typ == token.MappingStartType ||
		typ == token.MappingValueType ||
		typ == token.MappingEndType ||
		typ == token.SequenceStartType ||
		typ == token.SequenceEntryType ||
		typ == token.SequenceEndType
}

func isFlowType(tk *Token) bool {
	typ := tk.Type()
	return typ == token.MappingStartType ||
		typ == token.MappingEndType ||
		typ == token.SequenceStartType ||
		typ == token.SequenceEntryType
}
