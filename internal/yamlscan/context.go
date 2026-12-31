package yamlscan

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/goccy/go-yaml/token"
)

// Context context at scanning
type Context struct {
	idx                int
	size               int
	notSpaceCharPos    int
	notSpaceOrgCharPos int
	src                []rune
	buf                []rune
	obuf               []rune
	tokens             token.Tokens
	mstate             *MultiLineState
	// niceyaml: tagClosed reports that the tag that [Context.pendingTag]
	// returns does not have a value and does not type the next token. In
	// block context, a line at or left of the last delimiter after the tag
	// closes it. Indentation does not close a tag inside a flow collection.
	tagClosed bool
	// niceyaml: tagEndedLine reports that a line break follows the tag
	// that [Context.pendingTag] returns, before the scalar of the tag. In
	// block context, a key on a later line, on the line of its ":", is
	// then the first key of the mapping that the tag is on. The tag does
	// not type that key.
	tagEndedLine bool
	// niceyaml: tagTk holds the tag that [Context.pendingTag] returns.
	// [Context.addToken] updates it for each token, so the lookup does not
	// walk back over a long run of comments.
	tagTk *token.Token
	// niceyaml: foldBuf and foldObuf hold the lengths of the buffer and
	// the origin buffer at the start of a folded line. That line is the
	// last line of a flow collection that the plain scalar of the buffer
	// folds in. Both are 0 when the buffer does not hold such a line.
	foldBuf, foldObuf int
	// niceyaml: headBuf and headObuf hold the lengths of the buffer and
	// the origin buffer at the start of the first folded line, and
	// headPos holds the position of that start.
	headBuf, headObuf int
	headPos           *token.Position
	// niceyaml: lineHead holds the rune index of the start of the last line
	// that [Context.lineSpaces] found. lineSeen holds the rune index up to
	// which lineSpaces looked for that start. lineLead holds the number of
	// spaces that open that line, or -1 before lineSpaces counts them.
	lineHead, lineSeen, lineLead int
	// niceyaml: blankEnd holds the rune index past the last run of spaces
	// and tabs that [Context.blankRunEnd] found. textEnd holds the rune
	// index where [Context.nextTextColumn] stopped last. textColumn holds
	// the column that nextTextColumn found.
	blankEnd, textEnd, textColumn int
	// niceyaml: handles tracks the %TAG directives of the tokens, so
	// [Context.coreTag] resolves a tag through the prefix of its handle. It
	// is nil in a context that a scanner did not give a tracker.
	handles *TagHandles
}

type MultiLineState struct {
	opt                              string
	firstLineIndentColumn            int
	prevLineIndentColumn             int
	lineIndentColumn                 int
	lastNotSpaceOnlyLineIndentColumn int
	spaceOnlyIndentColumn            int
	foldedNewLine                    bool
	isLiteral                        bool
	isFolded                         bool
	// niceyaml: lineSpaceCount holds the number of spaces on a line before
	// the first content line. Upstream does not have this field.
	lineSpaceCount int
	// niceyaml: root reports whether the block scalar holds the root node
	// of its document, whose text can start in column 1.
	root bool
}

var (
	ctxPool = sync.Pool{
		New: func() interface{} {
			return createContext()
		},
	}
)

func createContext() *Context {
	return &Context{
		idx:    0,
		tokens: token.Tokens{},
	}
}

func newContext(src []rune) *Context {
	ctx, _ := ctxPool.Get().(*Context)
	ctx.reset(src)
	return ctx
}

func (c *Context) release() {
	ctxPool.Put(c)
}

func (c *Context) clear() {
	c.resetBuffer()
	c.mstate = nil
}

func (c *Context) reset(src []rune) {
	c.idx = 0
	c.size = len(src)
	c.src = src
	c.tokens = c.tokens[:0]
	c.tagTk = nil // niceyaml: no tag stands before the first token.
	c.resetBuffer()
	c.mstate = nil
	// niceyaml: a new scan does not have a tag before it.
	c.tagClosed = false
	c.tagEndedLine = false
	// niceyaml: lineSpaces has not found a line in the new source.
	c.lineHead, c.lineSeen, c.lineLead = 0, 0, -1
	// niceyaml: blankRunEnd and nextTextColumn have not looked ahead in it.
	c.blankEnd, c.textEnd, c.textColumn = 0, 0, 0
}

func (c *Context) resetBuffer() {
	c.buf = c.buf[:0]
	c.obuf = c.obuf[:0]
	c.notSpaceCharPos = 0
	c.notSpaceOrgCharPos = 0
	// niceyaml: the new buffer does not hold a folded line.
	c.foldBuf, c.foldObuf = 0, 0
	c.headBuf, c.headObuf, c.headPos = 0, 0, nil
}

// markFold marks the start of a line that the plain scalar of the buffer
// folds in. The start of the line is at pos. niceyaml: upstream does not
// have this method.
func (c *Context) markFold(pos *token.Position) {
	if !c.folded() {
		c.headBuf, c.headObuf, c.headPos = len(c.buf), len(c.obuf), pos
	}
	c.foldBuf, c.foldObuf = len(c.buf), len(c.obuf)
}

// folded reports whether the buffer holds a line that [Context.markFold]
// marked. niceyaml: upstream does not have this method.
func (c *Context) folded() bool {
	return c.foldObuf > 0
}

// cutFold drops the text in front of the line that [Context.markFold]
// marked last from the buffer and the origin buffer. niceyaml: upstream
// does not have this method.
func (c *Context) cutFold() {
	c.buf = append(c.buf[:0], c.buf[c.foldBuf:]...)
	c.obuf = append(c.obuf[:0], c.obuf[c.foldObuf:]...)
	c.notSpaceCharPos = max(c.notSpaceCharPos-c.foldBuf, 0)
	c.notSpaceOrgCharPos = max(c.notSpaceOrgCharPos-c.foldObuf, 0)
	c.foldBuf, c.foldObuf = 0, 0
	c.headBuf, c.headObuf, c.headPos = 0, 0, nil
}

// lineSpaces returns the number of spaces that open the line of the scan,
// up to the scan. A tab ends them, because YAML does not indent with a
// tab. The method looks at each rune of the text one time. So a scan that
// calls it at each rune of a line takes linear time. niceyaml: upstream
// does not have this method.
func (c *Context) lineSpaces() int {
	for ; c.lineSeen < c.idx; c.lineSeen++ {
		if r := c.src[c.lineSeen]; r == '\n' || r == '\r' {
			c.lineHead, c.lineLead = c.lineSeen+1, -1
		}
	}
	if c.lineLead < 0 {
		c.lineLead = 0
		for c.lineHead+c.lineLead < c.size && c.src[c.lineHead+c.lineLead] == ' ' {
			c.lineLead++
		}
	}
	return min(c.lineLead, c.idx-c.lineHead)
}

// blankRunEnd returns the rune index past the run of spaces and tabs that
// starts at the scan. A later call inside the same run returns the index
// that the first call found. So a scan that calls it at each rune of the
// run takes linear time. niceyaml: upstream does not have this method.
func (c *Context) blankRunEnd() int {
	if c.idx >= c.blankEnd {
		c.blankEnd = c.idx
		for c.blankEnd < c.size && (c.src[c.blankEnd] == ' ' || c.src[c.blankEnd] == '\t') {
			c.blankEnd++
		}
	}
	return c.blankEnd
}

// blankRunEndsCommentLine reports whether the run of spaces and tabs that
// starts at the scan ends at a line break, a "#", or the end of the input.
// niceyaml: upstream does not have this method.
func (c *Context) blankRunEndsCommentLine() bool {
	end := c.blankRunEnd()
	if end == c.size {
		return true
	}
	switch c.src[end] {
	case '\n', '\r', '#':
		return true
	}
	return false
}

// nextTextColumn returns the column of the next line that holds text other
// than spaces and tabs, from the scan on. That column is the column of the
// first rune of the line other than a space. The method returns 0 when
// such a line does not follow, or when a comment comes before it.
//
// The scan must stand in the blanks of a line that does not hold text, as
// [Context.blankRunEndsCommentLine] reports. Each line from there to the
// rune where the lookahead stops then holds only blanks. So a later call
// before that rune returns the column that the first call found. A scan
// that calls the method at each line of a run of blank lines thus takes
// linear time.
// niceyaml: upstream does not have this method.
func (c *Context) nextTextColumn() int {
	if c.idx < c.textEnd {
		return c.textColumn
	}
	c.textEnd, c.textColumn = c.size, 0
	column := 0 // 0 while the run of blanks continues the line of the scan.
	lead := true
	for i := c.idx; i < c.size; i++ {
		switch r := c.src[i]; r {
		case '\n', '\r':
			column, lead = 1, true
		case ' ':
			if lead && column > 0 {
				column++
			}
		case '\t':
			lead = false
		case '#':
			c.textEnd = i
			return 0
		default:
			c.textEnd, c.textColumn = i, column
			return column
		}
	}
	return 0
}

// opensLine reports whether only spaces and tabs come before the scan on
// its line. A rune right after a quoted scalar that spans lines does not
// open its line. niceyaml: upstream does not have this method.
func (c *Context) opensLine() bool {
	c.lineSpaces()
	for i := c.lineHead; i < c.idx; i++ {
		if r := c.src[i]; r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

// opensBlockKey reports whether the line of the scan holds a key of a block
// mapping from the scan on. That is a "?" before a blank, or an implicit
// key, which a ":" before a blank ends. The end of the line counts as a
// blank. A quoted scalar or a flow collection that starts the line is a key
// when that ":" follows it. In any other line, a quote is part of a plain
// scalar, so the first ": " ends a key and a " #" starts a comment.
// niceyaml: upstream does not have this method.
func (c *Context) opensBlockKey() bool {
	line := c.src[c.idx:c.size]
	if i := slices.IndexFunc(line, func(r rune) bool { return r == '\n' || r == '\r' }); i >= 0 {
		line = line[:i]
	}
	blank := func(i int) bool { return i >= len(line) || line[i] == ' ' || line[i] == '\t' }
	if len(line) > 0 && line[0] == '?' && blank(1) {
		return true
	}
	i := 0
	// The tags and anchors of the key come before its text.
	for i < len(line) && (line[i] == '!' || line[i] == '&') {
		for !blank(i) {
			i++
		}
		for i < len(line) && blank(i) {
			i++
		}
	}
	end := i + quotedLen(line[i:])
	if end == i {
		end += flowLen(line[i:])
	}
	if end > i {
		for end < len(line) && blank(end) {
			end++
		}
		if end < len(line) && line[end] == ':' && blank(end+1) {
			return true
		}
	}
	for ; i < len(line); i++ {
		switch {
		case line[i] == ':' && blank(i+1):
			return true
		case line[i] == '#' && (i == 0 || blank(i-1)):
			return false
		}
	}
	return false
}

// flowLen returns the number of runes of the flow collection that starts
// line. It returns 0 when line does not start with a flow collection, or
// when the collection does not end on the line. A quote opens a scalar only
// where a node can start, so the quotes in "[it's]" and "[b 'c']" are part
// of plain scalars. niceyaml: upstream does not have this function.
func flowLen(line []rune) int {
	if len(line) == 0 || line[0] != '[' && line[0] != '{' {
		return 0
	}
	blank := func(i int) bool { return i >= len(line) || line[i] == ' ' || line[i] == '\t' }
	depth := 0
	// A node can start at the scan.
	opens := true
	// The last node is a quoted scalar or a flow collection, so a ":" right
	// after it ends a key without a blank.
	closed := false
	for i := 0; i < len(line); {
		if opens {
			if n := quotedLen(line[i:]); n > 0 {
				i += n
				opens, closed = false, true
				continue
			}
			if line[i] == '!' || line[i] == '&' {
				i += verbatimTagLen(line[i:])
				for !blank(i) && !strings.ContainsRune(flowIndicators, line[i]) {
					i++
				}
				continue
			}
		}
		switch r := line[i]; {
		case r == '[' || r == '{':
			depth++
			opens, closed = true, false
		case r == ']' || r == '}':
			depth--
			if depth == 0 {
				return i + 1
			}
			opens, closed = false, true
		case r == ',' || r == ':' && (closed || blank(i+1)):
			opens, closed = true, false
		case r == '#' && blank(i-1):
			return 0
		case r == ' ' || r == '\t' || r == '?' && blank(i+1):
			// Blanks and the "?" of a key do not end the wait for a node.
		default:
			opens, closed = false, false
		}
		i++
	}
	return 0
}

// verbatimTagLen returns the number of runes of the verbatim tag that
// starts line, through its first ">". The tag can hold flow indicators, as
// in "!<tag:yaml.org,2002:str>". It returns 0 when the text through the ">"
// is not a verbatim tag as [isVerbatimTag] checks it, or when text other
// than a flow indicator follows the ">" directly. The ">" can then be part
// of a quoted scalar, as in "!<tag:x,'b>c # d'". niceyaml: upstream does
// not have this function.
func verbatimTagLen(line []rune) int {
	if len(line) < 2 || line[0] != '!' || line[1] != '<' {
		return 0
	}
	// A URI holds neither a blank nor a "<". The stop at the next "<" lets
	// a scan that measures many tags on one line take linear time.
	n := slices.IndexFunc(line[2:], func(r rune) bool { return strings.ContainsRune(" \t<>", r) })
	end := 2 + n + 1
	if n < 0 || !isVerbatimTag(string(line[:end])) {
		return 0
	}
	if end < len(line) && !strings.ContainsRune(" \t"+flowIndicators, line[end]) {
		return 0
	}
	return end
}

// quotedLen returns the number of runes of the quoted scalar that starts
// line. It returns 0 when line does not start with a quote, or when the
// scalar does not end on the line. niceyaml: upstream does not have this
// function.
func quotedLen(line []rune) int {
	if len(line) == 0 || line[0] != '\'' && line[0] != '"' {
		return 0
	}
	quote := line[0]
	for i := 1; i < len(line); i++ {
		switch {
		case quote == '"' && line[i] == '\\':
			i++
		case line[i] != quote:
		case quote == '\'' && i+1 < len(line) && line[i+1] == quote:
			// Two single quotes are one quote of the text.
			i++
		default:
			return i + 1
		}
	}
	return 0
}

// cutIndicator drops the indicator that opens the buffer and the origin
// buffer. It also drops the blanks after the indicator from the buffer,
// and the origin buffer keeps them. niceyaml: upstream does not have this
// method.
func (c *Context) cutIndicator() {
	n := 1
	for n < len(c.buf) && (c.buf[n] == ' ' || c.buf[n] == '\t') {
		n++
	}
	c.buf = append(c.buf[:0], c.buf[n:]...)
	c.obuf = append(c.obuf[:0], c.obuf[1:]...)
	c.notSpaceCharPos = max(c.notSpaceCharPos-n, 0)
	c.notSpaceOrgCharPos = max(c.notSpaceOrgCharPos-1, 0)
}

func (c *Context) breakMultiLine() {
	c.mstate = nil
}

func (c *Context) getMultiLineState() *MultiLineState {
	return c.mstate
}

func (c *Context) setLiteral(lastDelimColumn int, opt string) {
	mstate := &MultiLineState{
		isLiteral: true,
		opt:       opt,
	}
	indent := firstLineIndentColumnByOpt(opt)
	if indent > 0 {
		// niceyaml: a header without a delimiter column, such as a root
		// block or the value of an empty key, counts its indentation
		// indicator from column 1, as the reference parsers count it.
		// Upstream counts from column 0 after "---" or a tag on the line
		// of the header, so it reads "!!str |2\n   x\n" as "  x\n" and
		// "|2\n   x\n" as " x\n".
		mstate.firstLineIndentColumn = max(lastDelimColumn, 1) + indent
	}
	c.mstate = mstate
}

func (c *Context) setFolded(lastDelimColumn int, opt string) {
	mstate := &MultiLineState{
		isFolded: true,
		opt:      opt,
	}
	indent := firstLineIndentColumnByOpt(opt)
	if indent > 0 {
		// niceyaml: a header without a delimiter column, such as a root
		// block or the value of an empty key, counts its indentation
		// indicator from column 1, as in setLiteral.
		mstate.firstLineIndentColumn = max(lastDelimColumn, 1) + indent
	}
	c.mstate = mstate
}

func firstLineIndentColumnByOpt(opt string) int {
	opt = strings.TrimPrefix(opt, "-")
	opt = strings.TrimPrefix(opt, "+")
	opt = strings.TrimSuffix(opt, "-")
	opt = strings.TrimSuffix(opt, "+")
	i, _ := strconv.ParseInt(opt, 10, 64)
	return int(i)
}

func (s *MultiLineState) lastDelimColumn() int {
	if s.firstLineIndentColumn == 0 {
		return 0
	}
	return s.firstLineIndentColumn - 1
}

func (s *MultiLineState) updateIndentColumn(column int) {
	if s.firstLineIndentColumn == 0 {
		s.firstLineIndentColumn = column
	}
	if s.lineIndentColumn == 0 {
		s.lineIndentColumn = column
	}
}

func (s *MultiLineState) updateSpaceOnlyIndentColumn(column int) {
	if s.firstLineIndentColumn != 0 {
		return
	}
	// niceyaml: keep the most spaces of any leading blank line, so a blank
	// line with fewer spaces does not hide an earlier one with more.
	// Upstream keeps the spaces of the last line.
	s.spaceOnlyIndentColumn = max(s.spaceOnlyIndentColumn, column)
}

func (s *MultiLineState) validateIndentAfterSpaceOnly(column int) error {
	if s.firstLineIndentColumn != 0 {
		return nil
	}
	// niceyaml: column is 1-based, so a leading blank line with as many
	// spaces as column holds more spaces than the content indent. Upstream
	// refuses the line only when it holds more spaces than column.
	if s.spaceOnlyIndentColumn >= column {
		return errors.New(spaceOnlyIndentMessage)
	}
	return nil
}

// spaceOnlyIndentMessage is the message of the invalid token of a block
// scalar with a leading blank line that holds more spaces than its first
// content line, as in "a: |\n   \n  foo\n". It matches the message of
// go-yaml's scanner. niceyaml: upstream does not have this constant.
const spaceOnlyIndentMessage = "invalid number of indent is specified after space only"

// addLineSpace counts a space on a line before the first content line.
// niceyaml: upstream does not have this method.
func (s *MultiLineState) addLineSpace() {
	if s.firstLineIndentColumn == 0 {
		s.lineSpaceCount++
	}
}

// endLeadingLine records the spaces of a line at its line break, and
// clears them for the next line. A line before the first content line is
// a blank line, so its spaces count toward spaceOnlyIndentColumn.
// niceyaml: upstream does not have this method.
func (s *MultiLineState) endLeadingLine() {
	s.updateSpaceOnlyIndentColumn(s.lineSpaceCount)
	s.lineSpaceCount = 0
}

func (s *MultiLineState) validateIndentColumn() error {
	if firstLineIndentColumnByOpt(s.opt) == 0 {
		return nil
	}
	if s.firstLineIndentColumn > s.lineIndentColumn {
		return errors.New("invalid number of indent is specified in the multi-line header")
	}
	return nil
}

func (s *MultiLineState) updateNewLineState() {
	s.prevLineIndentColumn = s.lineIndentColumn
	if s.lineIndentColumn != 0 {
		s.lastNotSpaceOnlyLineIndentColumn = s.lineIndentColumn
	}
	s.foldedNewLine = true
	s.lineIndentColumn = 0
}

func (s *MultiLineState) isIndentColumn(column int) bool {
	if s.firstLineIndentColumn == 0 {
		// niceyaml: the text of a root block can start in column 1, so a
		// tab there is text. Upstream refuses "|\n\tx\n".
		return !s.root && column == 1
	}
	return s.firstLineIndentColumn > column
}

func (s *MultiLineState) addIndent(ctx *Context, column int) {
	if s.firstLineIndentColumn == 0 {
		return
	}

	// If the first line of the document has already been evaluated, the number is treated as the threshold, since the `firstLineIndentColumn` is a positive number.
	if column < s.firstLineIndentColumn {
		return
	}

	// `c.foldedNewLine` is a variable that is set to true for every newline.
	if !s.isLiteral && s.foldedNewLine {
		s.foldedNewLine = false
	}
	// Since addBuf ignore space character, add to the buffer directly.
	ctx.buf = append(ctx.buf, ' ')
	ctx.notSpaceCharPos = len(ctx.buf)
}

// updateNewLineInFolded if Folded context and the content on the current line starts at the same column as the previous line,
// treat the new-line-char as a space.
func (s *MultiLineState) updateNewLineInFolded(ctx *Context, column int) {
	if s.isLiteral {
		return
	}

	// Folded.

	if !s.foldedNewLine {
		return
	}
	var (
		lastChar     rune
		prevLastChar rune
	)
	if len(ctx.buf) != 0 {
		lastChar = ctx.buf[len(ctx.buf)-1]
	}
	if len(ctx.buf) > 1 {
		prevLastChar = ctx.buf[len(ctx.buf)-2]
	}
	if s.lineIndentColumn == s.prevLineIndentColumn {
		// ---
		// >
		//  a
		//  b
		if lastChar == '\n' {
			ctx.buf[len(ctx.buf)-1] = ' '
		}
	} else if s.prevLineIndentColumn == 0 && s.lastNotSpaceOnlyLineIndentColumn == column {
		// if previous line is indent-space and new-line-char only, prevLineIndentColumn is zero.
		// In this case, last new-line-char is removed.
		// ---
		// >
		//  a
		//
		//  b
		if lastChar == '\n' && prevLastChar == '\n' {
			ctx.buf = ctx.buf[:len(ctx.buf)-1]
			ctx.notSpaceCharPos = len(ctx.buf)
		}
	}
	s.foldedNewLine = false
}

func (s *MultiLineState) hasTrimAllEndNewlineOpt() bool {
	return strings.HasPrefix(s.opt, "-") || strings.HasSuffix(s.opt, "-")
}

func (s *MultiLineState) hasKeepAllEndNewlineOpt() bool {
	return strings.HasPrefix(s.opt, "+") || strings.HasSuffix(s.opt, "+")
}

func (c *Context) addToken(tk *token.Token) {
	if tk == nil {
		return
	}
	// niceyaml: tagTk holds the tag that the next node takes. A new tag
	// sets it. A comment, an anchor, or the name of an anchor after the
	// tag keeps it, and any other token clears it.
	switch {
	case tk.Type == token.TagType:
		c.tagTk = tk
	case tk.Type == token.CommentType, tk.Type == token.AnchorType:
	case len(c.tokens) > 0 && c.tokens[len(c.tokens)-1].Type == token.AnchorType:
		// The name of an anchor.
	default:
		c.tagTk = nil
	}
	c.tokens = append(c.tokens, tk)
	// niceyaml: the tracker reads the directives of the source.
	if c.handles != nil {
		c.handles.Track(tk)
	}
	// niceyaml: the flags describe the tag that pendingTag returns, so a
	// token that ends that tag clears them, and so does a new tag. A
	// comment or an anchor after the tag keeps them.
	if tk.Type == token.TagType || c.pendingTag() == nil {
		c.tagClosed = false
		c.tagEndedLine = false
	}
}

func (c *Context) addBuf(r rune) {
	if len(c.buf) == 0 && (r == ' ' || r == '\t') {
		return
	}
	c.buf = append(c.buf, r)
	if r != ' ' && r != '\t' {
		c.notSpaceCharPos = len(c.buf)
	}
}

func (c *Context) addBufWithTab(r rune) {
	if len(c.buf) == 0 && r == ' ' {
		return
	}
	c.buf = append(c.buf, r)
	if r != ' ' {
		c.notSpaceCharPos = len(c.buf)
	}
}

func (c *Context) addOriginBuf(r rune) {
	c.obuf = append(c.obuf, r)
	if r != ' ' && r != '\t' {
		c.notSpaceOrgCharPos = len(c.obuf)
	}
}

// abandoned returns tk, the invalid token of an escape that the scanner
// abandons, with an Origin that lacks the backslash that ends it. The
// scanner reads the escape again from that backslash, so the next token
// holds it. The Value keeps the backslash, as upstream writes it.
// niceyaml: upstream does not have this function.
func abandoned(tk *token.Token) *token.Token {
	tk.Origin = strings.TrimSuffix(tk.Origin, `\`)
	return tk
}

// addOriginRunes adds rs to the origin buffer. niceyaml: upstream does not
// have this function.
func (c *Context) addOriginRunes(rs []rune) {
	for _, r := range rs {
		c.addOriginBuf(r)
	}
}

// removeRightSpaceFromBuf reports whether the origin buffer ends with
// spaces or tabs. niceyaml: the origin buffer keeps them, but upstream
// cuts them off.
func (c *Context) removeRightSpaceFromBuf() bool {
	trimmedBuf := c.obuf[:c.notSpaceOrgCharPos]
	buflen := len(trimmedBuf)
	diff := len(c.obuf) - buflen
	if diff > 0 {
		c.buf = c.bufferedSrc()
	}
	return diff > 0
}

// tabIndented reports whether the last line of text opens with a tab,
// after any number of spaces. The check applies only when text holds only
// spaces, tabs, and line breaks before that line, so the key or the "-" is
// the first text after the indent. A blank line that holds a tab thus does
// not count, because a later line ends the text. The scan tests the origin
// buffer, or the origin of the first token of a key.
// niceyaml: upstream does not have this function.
func tabIndented(text []rune) bool {
	line := text
	for i := len(line) - 1; i >= 0; i-- {
		if line[i] == '\n' || line[i] == '\r' {
			for _, r := range line[:i] {
				if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
					return false
				}
			}
			line = line[i+1:]
			break
		}
	}
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	return i < len(line) && line[i] == '\t'
}

func (c *Context) isEOS() bool {
	return len(c.src)-1 <= c.idx
}

func (c *Context) isNextEOS() bool {
	return len(c.src) <= c.idx+1
}

func (c *Context) next() bool {
	return c.idx < c.size
}

func (c *Context) source(s, e int) string {
	return string(c.src[s:e])
}

func (c *Context) previousChar() rune {
	if c.idx > 0 {
		return c.src[c.idx-1]
	}
	return rune(0)
}

func (c *Context) currentChar() rune {
	if c.size > c.idx {
		return c.src[c.idx]
	}
	return rune(0)
}

func (c *Context) nextChar() rune {
	if c.size > c.idx+1 {
		return c.src[c.idx+1]
	}
	return rune(0)
}

func (c *Context) repeatNum(r rune) int {
	cnt := 0
	for i := c.idx; i < c.size; i++ {
		if c.src[i] == r {
			cnt++
		} else {
			break
		}
	}
	return cnt
}

func (c *Context) progress(num int) {
	c.idx += num
}

func (c *Context) existsBuffer() bool {
	return len(c.bufferedSrc()) != 0
}

func (c *Context) isMultiLine() bool {
	return c.mstate != nil
}

func (c *Context) bufferedSrc() []rune {
	src := c.buf[:c.notSpaceCharPos]
	if c.isMultiLine() {
		mstate := c.getMultiLineState()
		// remove end '\n' character and trailing empty lines.
		// https://yaml.org/spec/1.2.2/#8112-block-chomping-indicator
		if mstate.hasTrimAllEndNewlineOpt() {
			// If the '-' flag is specified, all trailing newline characters will be removed.
			src = []rune(strings.TrimRight(string(src), "\n"))
		} else if !mstate.hasKeepAllEndNewlineOpt() {
			// Normally, all but one of the trailing newline characters are removed.
			var newLineCharCount int
			for i := len(src) - 1; i >= 0; i-- {
				if src[i] == '\n' {
					newLineCharCount++
					continue
				}
				break
			}
			removedNewLineCharCount := newLineCharCount - 1
			for removedNewLineCharCount > 0 {
				src = []rune(strings.TrimSuffix(string(src), "\n"))
				removedNewLineCharCount--
			}
		}

		// niceyaml: a block scalar keeps the spaces that end its last
		// line, as YAML reads them. Upstream drops them under the strip
		// indicator.

		// niceyaml: keep chomping keeps one line feed per empty line. So a
		// keep block that holds one empty line reads as "\n", and one that
		// does not hold a line reads as "". Upstream resets the "\n" of the
		// first block and gives the second the value "\n".
		if string(src) == "\n" && !mstate.hasKeepAllEndNewlineOpt() {
			// If the content consists only of a newline,
			// it can be considered as the document ending without any specified value,
			// so it is treated as an empty string.
			src = []rune{}
		}
	}
	return src
}

func (c *Context) bufferedToken(pos *token.Position) *token.Token {
	if c.idx == 0 {
		return nil
	}
	source := c.bufferedSrc()
	if len(source) == 0 {
		c.buf = c.buf[:0] // clear value's buffer only.
		// niceyaml: reset the index that marks the end of the text in the
		// buffer too. Otherwise bufferedSrc reads the runes that the buffer
		// dropped, such as the chomped blank lines of a block scalar
		// without text. Upstream keeps the index, so the next token reads
		// those blank lines as its own text.
		c.notSpaceCharPos = 0
		return nil
	}
	var tk *token.Token
	if c.isMultiLine() {
		tk = token.String(string(source), string(c.obuf), pos)
	} else {
		tk = token.New(string(source), string(c.obuf), pos)
	}
	c.setTokenTypeByPrevTag(tk)
	c.resetBuffer()
	return tk
}

func (c *Context) setTokenTypeByPrevTag(tk *token.Token) {
	lastTk := c.lastToken()
	if lastTk == nil {
		return
	}
	// niceyaml: the token after an anchor is the name of the anchor, and a
	// tag that a later line closes does not type this token.
	if lastTk.Type == token.AnchorType || c.tagClosed {
		return
	}
	// niceyaml: a comment or an anchor between the tag and this token
	// does not hide the tag. Upstream types the token only by a tag that
	// is the last token.
	tagTk := c.pendingTag()
	if tagTk == nil {
		return
	}
	// niceyaml: a verbatim tag of the YAML core schema, such as
	// "!<tag:yaml.org,2002:int>", or a tag whose %TAG handle maps to the
	// core prefix, such as "!e!int" under "%TAG !e! tag:yaml.org,2002:",
	// types the token as its shorthand does.
	tag := c.coreTag(tagTk.Value)
	if _, exists := token.ReservedTagKeywordMap[tag]; !exists {
		tk.Type = token.StringType
	}
}

// coreTag returns the shorthand of text, the text of a tag of the tokens,
// as [TagHandles.Tag] resolves it, or as [CoreTag] does without a
// tracker.
// niceyaml: upstream does not have this function.
func (c *Context) coreTag(text string) token.ReservedTagKeyword {
	if c.handles == nil {
		return CoreTag(text)
	}
	return c.handles.Tag(text)
}

// pendingTag returns the tag that the next node takes, or nil when the
// next node does not take a tag. That is the last tag when only comments,
// anchors, and the names of the anchors follow it.
// niceyaml: upstream does not have this function.
func (c *Context) pendingTag() *token.Token {
	return c.tagTk
}

func (c *Context) lastToken() *token.Token {
	if len(c.tokens) != 0 {
		return c.tokens[len(c.tokens)-1]
	}
	return nil
}
