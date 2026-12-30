package yamlparse

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/token"
)

// context context at parsing
type context struct {
	tokenRef *tokenRef
	path     string
	// dupPath is the path of the parse in the duplicate-key check. It
	// names each key by its identity, as [parser.mapKeyIdentity] gives it,
	// where path names the key by its text. So the keys inside the values
	// of "~" and "\"~\"" in one mapping take two paths. It quotes each
	// name, as [dupPathSegment] does, so no two keys take one dupPath.
	dupPath string
	isFlow  bool
	// flowMapKey reports that the parse reads the implicit key of an entry
	// of a flow mapping. A line break can stand between such a key and its
	// ":", as in "{a\n: b}".
	flowMapKey bool
	// implicitKey reports that the parse reads the node of an implicit
	// key, the first token of the group of the key and its ":".
	implicitKey bool
	// blockKeyColon is the ":" of the implicit key of a block mapping
	// that the parse reads. The node of the key holds only anchors and
	// tags on the line of the ":", as in "&x : b" and "!t &x : b". The ":"
	// ends that node.
	blockKeyColon *Token
	// flowSequence reports that the innermost flow collection around the
	// parse is a flow sequence.
	flowSequence bool
	// blockCol is the column of the key, the "-", or the ":" of an explicit
	// key of the innermost block collection entry whose value the parse
	// reads. A ":" at or left of it belongs to that collection or to one
	// around it. It is 0 outside such an entry.
	blockCol int
	// explicitBlockKey reports that the parse reads the node of an
	// explicit key of a block mapping, or a node inside it, as in
	// "? !t\n: b". Go-yaml's printer writes the ":" of the key right
	// after the node, on its last line.
	explicitBlockKey bool
}

type tokenRef struct {
	tokens []*Token
	size   int
	idx    int
}

var pathSpecialChars = []string{
	"$", "*", ".", "[", "]",
}

func containsPathSpecialChar(path string) bool {
	for _, char := range pathSpecialChars {
		if strings.Contains(path, char) {
			return true
		}
	}
	return false
}

func normalizePath(path string) string {
	if containsPathSpecialChar(path) {
		return fmt.Sprintf("'%s'", path)
	}
	return path
}

// dupPathSegment returns the name of a key in the dupPath of a context.
// It quotes every name with [strconv.Quote], which escapes each quote and
// backslash inside. So one dupPath never spells another. normalizePath
// quotes a name only when it holds a special character, and it does not
// escape a quote inside. So the key "b'" inside the value of "'a" takes
// the path "$.'a.b'" of the key "a.b" one level up.
func dupPathSegment(name string) string {
	return strconv.Quote(name)
}

func (c *context) currentToken() *Token {
	if c.tokenRef.idx >= c.tokenRef.size {
		return nil
	}
	return c.tokenRef.tokens[c.tokenRef.idx]
}

func (c *context) previousToken() *Token {
	if c.tokenRef.idx == 0 || c.tokenRef.idx > c.tokenRef.size {
		return nil
	}
	return c.tokenRef.tokens[c.tokenRef.idx-1]
}

func (c *context) isComment() bool {
	return c.currentToken().Type() == token.CommentType
}

func (c *context) nextToken() *Token {
	if c.tokenRef.idx+1 >= c.tokenRef.size {
		return nil
	}
	return c.tokenRef.tokens[c.tokenRef.idx+1]
}

func (c *context) nextNotCommentToken() *Token {
	for i := c.tokenRef.idx + 1; i < c.tokenRef.size; i++ {
		tk := c.tokenRef.tokens[i]
		if tk.Type() == token.CommentType {
			continue
		}
		return tk
	}
	return nil
}

func (c *context) isTokenNotFound() bool {
	return c.currentToken() == nil
}

// niceyaml: withGroup returns a copy of c that reads the tokens of g. The
// tokens of g can be a part of the tokens of the whole parse, as those of
// a document before a "..." are. The clip makes the insertion of a null
// copy the tokens, so the null does not overwrite a token after g, such as
// the comment in "?\n...\n# c".
func (c *context) withGroup(g *TokenGroup) *context {
	ctx := *c
	ctx.tokenRef = &tokenRef{
		tokens: slices.Clip(g.Tokens),
		size:   len(g.Tokens),
	}
	return &ctx
}

func (c *context) withChild(path string) *context {
	ctx := *c
	ctx.path = c.path + "." + normalizePath(path)
	ctx.dupPath = c.dupPath + "." + dupPathSegment(path)
	return &ctx
}

func (c *context) withIndex(idx uint) *context {
	ctx := *c
	ctx.path = c.path + "[" + fmt.Sprint(idx) + "]"
	ctx.dupPath = c.dupPath + "[" + fmt.Sprint(idx) + "]"
	return &ctx
}

func (c *context) withFlow(isFlow bool) *context {
	ctx := *c
	ctx.isFlow = isFlow
	ctx.flowMapKey = false
	ctx.flowSequence = false
	return &ctx
}

// withFlowSequence returns a copy of c that reads the entries of a flow
// sequence.
func (c *context) withFlowSequence() *context {
	ctx := *c.withFlow(true)
	ctx.flowSequence = true
	return &ctx
}

// withFlowMapKey returns a copy of c that reads the implicit key of an
// entry of a flow mapping.
func (c *context) withFlowMapKey() *context {
	ctx := *c
	ctx.flowMapKey = true
	return &ctx
}

// withImplicitKey returns a copy of c that reads the node of an implicit
// key.
func (c *context) withImplicitKey() *context {
	ctx := *c
	ctx.implicitKey = true
	return &ctx
}

// withBlockKeyColon returns a copy of c that reads an implicit key of a
// block mapping whose node holds only properties. colon is the ":" of the
// key.
func (c *context) withBlockKeyColon(colon *Token) *context {
	ctx := *c
	ctx.blockKeyColon = colon
	return &ctx
}

// withBlockCol returns a copy of c that reads the value of an entry of a
// block collection. col is the column of the key, the "-", or the ":" of
// an explicit key of the entry.
func (c *context) withBlockCol(col int) *context {
	ctx := *c
	ctx.blockCol = col
	return &ctx
}

// withExplicitBlockKey returns a copy of c that reads the node of an
// explicit key of a block mapping.
func (c *context) withExplicitBlockKey() *context {
	ctx := *c
	ctx.explicitBlockKey = true
	return &ctx
}

func newContext() *context {
	return &context{
		path:    "$",
		dupPath: "$",
	}
}

func (c *context) goNext() {
	ref := c.tokenRef
	if ref.size <= ref.idx+1 {
		ref.idx = ref.size
	} else {
		ref.idx++
	}
}

func (c *context) next() bool {
	return c.tokenRef.idx < c.tokenRef.size
}

func (c *context) insertNullToken(tk *Token) *Token {
	nullToken := c.createImplicitNullToken(tk)
	c.insertToken(nullToken)
	c.goNext()

	return nullToken
}

func (c *context) addNullValueToken(tk *Token) *Token {
	nullToken := c.createImplicitNullToken(tk)
	rawTk := nullToken.RawToken()

	// add space for map or sequence value.
	rawTk.Position.Column++

	c.addToken(nullToken)
	c.goNext()

	return nullToken
}

func (c *context) createImplicitNullToken(base *Token) *Token {
	pos := *(base.RawToken().Position)
	pos.Column++
	tk := token.New("null", " null", &pos)
	tk.Type = token.ImplicitNullType
	return &Token{Token: tk}
}

func (c *context) insertToken(tk *Token) {
	ref := c.tokenRef
	idx := ref.idx
	if ref.size < idx {
		return
	}
	if ref.size == idx {
		curToken := ref.tokens[ref.size-1]
		tk.RawToken().Next = curToken.RawToken()
		curToken.RawToken().Prev = tk.RawToken()

		ref.tokens = append(ref.tokens, tk)
		ref.size = len(ref.tokens)
		return
	}

	curToken := ref.tokens[idx]
	tk.RawToken().Next = curToken.RawToken()
	curToken.RawToken().Prev = tk.RawToken()

	ref.tokens = append(ref.tokens[:idx+1], ref.tokens[idx:]...)
	ref.tokens[idx] = tk
	ref.size = len(ref.tokens)
}

func (c *context) addToken(tk *Token) {
	ref := c.tokenRef
	// niceyaml: the last token can be a group inside a group, such as the
	// literal group in the group of the explicit key "? |\n  a". The new
	// token follows the leaf token of that group. Go-yaml looks down only
	// one group level. So it puts the new token after the header "|", and
	// the chain loses the content of the literal.
	lastTk := lastGroupToken(ref.tokens[ref.size-1])
	lastTk.RawToken().Next = tk.RawToken()
	tk.RawToken().Prev = lastTk.RawToken()

	ref.tokens = append(ref.tokens, tk)
	ref.size = len(ref.tokens)
}
