package segment

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Line holds the [Segments] of one source line and the number of that
// line.
//
// [Split] returns Line values. The line package builds its own Line type
// from each one and keeps the decoration that rendering attaches to a line
// on its View.
type Line struct {
	Segments Segments
	// The 1-indexed line number to display.
	Number int
}

// Split cuts tks into one [Line] per source line and splits each multiline
// token into per-line parts. It skips nil tokens in the stream and returns
// nil when tks does not hold any other token.
//
// Split expects the tokens that [tokens.Tokenize] returns or the clones
// that [tokens.ResetPositions] makes of them. Their Line, Column, and
// Offset name the rune where the token's text starts. A caller can also
// pass a stream built by hand, and Split numbers its lines from the
// positions of its tokens.
//
// Every part carries a Position of its own. Its Line, Column, and Offset
// count from 1, as the lexer's do:
//   - Line is the line the part sits on.
//   - Column and Offset name a rune. The first text part of a token is its
//     first part that holds a rune besides spaces, tabs, and line endings.
//     It keeps the token's Column and Offset, so it names the rune where
//     the text starts. Every other part names the rune where the part
//     starts. So the later lines of a block scalar start at column 1, and
//     a line ending that closes a line sits immediately after the parts
//     before it.
//   - Offset counts runes, not bytes, from the start of the source. It
//     grows from part to part, but a part with an empty Origin can share
//     the offset of the part after it.
//   - IndentNum and IndentLevel describe the line the part sits on, and
//     the parts of a line share them. The first part of the line that
//     holds any rune besides a line ending sets them, so the empty content
//     of a block scalar never does.
//
// The part that sets the indentation of a line takes it from its token
// when it is the token's first text part and the token does not hold block
// scalar content. Otherwise IndentNum is the number of spaces that open
// the part, and IndentLevel differs from the level of the line before by
// one at most. A token whose text starts partway through a line, such as a
// comment after a multiline quoted scalar, can carry indentation that its
// part does not.
//
// The last content part of a block scalar takes the token's Value. For
// every other token, the first text part takes it. A part that holds only
// spaces and tabs, without a line ending, becomes a SpaceType part, unless
// it belongs to a block scalar. One such part is the indentation of a line
// that the lexer bundles into the token that ends on the line before. For
// example, a plain scalar in a block sequence holds the indentation of the
// "-" on the next line.
//
// The lexer keeps a CRLF in Origin and normalizes it to "\n" in Value. A
// bare "\r" ends a line for Split as it does for the lexer. The Origin of
// a token can hold blank lines before its text, inside it, and after it.
func Split(tks token.Tokens) []Line {
	b := newBuilder(tks)
	if b == nil {
		return nil
	}

	// A line ends at a line break of an Origin or at the end of the
	// stream, so the number of breaks gives the capacity for the lines. A
	// gap in the positions can add a line.
	lines := 1

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		breaks := lineend.CountBreaks(tk.Origin)
		lines += breaks

		// A part ends at each line break of an Origin, and one more part
		// holds the text after the last break. An empty Origin makes one
		// part.
		b.partsLeft += breaks
		if lineEnding(tk.Origin) == "" {
			b.partsLeft++
		}
	}

	b.lines = make([]Line, 0, lines)

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		b.AddToken(tk)
	}

	return b.Build()
}

// builder builds [Line] values from [token.Tokens].
//
// Create instances with [newBuilder].
type builder struct {
	// Result accumulation.
	lastPart *token.Token // Most recent part on the current line, for linking.

	lines               []Line
	currentLineSegments Segments

	// Allocation.
	parts  []string    // The parts of the token being added, which each AddToken reuses.
	tokens []partToken // The part tokens not yet handed out, as [builder.newPart] takes them.
	segs   Segments    // The segments not yet handed out, as [builder.keep] takes them.

	partsLeft   int        // Number of parts that [builder.newPart] has yet to make, as [Split] counts them.
	currentLine int        // Number of the line in progress.
	prevType    token.Type // Type of the last token added other than a comment.

	// Position tracking.
	currentOffset      int  // Offset after the parts added so far, which counts runes from 1.
	currentColumn      int  // Column after the parts on the current line.
	prevLineEndColumn  int  // Column after the parts of the line finished last.
	prevLineEndOffset  int  // Offset of the rune at prevLineEndColumn.
	currentIndentNum   int  // IndentNum of the current line.
	prevLineIndentNum  int  // IndentNum of the line finished last.
	currentIndentLevel int  // IndentLevel of the current line.
	lineIndentSet      bool // Whether a part of the current line set its indentation.
}

// newBuilder creates a new [*builder] that takes its starting line,
// offset, and indentation from the token that anchors the start of tks. It
// skips nil tokens and returns nil when tks does not hold any other token.
func newBuilder(tks token.Tokens) *builder {
	anchor, lead := startAnchor(tks)
	if anchor == nil {
		return nil
	}

	b := &builder{currentColumn: 1, currentLine: 1, currentOffset: 1}
	if anchor.Position == nil {
		return b
	}

	// The position names the line that the anchor's text sits on. So the
	// stream starts as many lines before Position.Line as lead holds line
	// breaks.
	b.currentLine = anchor.Position.Line

	before := lineend.CountBreaks(lead)
	if before > 0 && b.currentLine > before {
		b.currentLine -= before
	}

	// The lexer counts offsets from 1, so only a stream built by hand has
	// an anchor with offset 0. Such a stream starts at offset 1.
	if anchor.Position.Offset > 0 {
		b.currentOffset = max(1, anchor.Position.Offset-utf8.RuneCountInString(lead))
		b.currentIndentNum = anchor.Position.IndentNum
		b.currentIndentLevel = anchor.Position.IndentLevel
	}

	return b
}

// startAnchor returns the token whose position anchors the start of tks,
// together with the text of tks that comes before the rune that position
// names. It skips nil tokens and returns a nil token when tks does not
// hold any other token.
//
// The anchor is the first token whose Origin holds a rune besides spaces,
// tabs, and line breaks. [tokens.ResetPositions] shifts a stream by the
// same token when every token has a position. A position points past the
// whitespace and line breaks that open the Origin, so they come before the
// rune it names. A token whose Origin holds them alone shares the position
// of the text after it, so its whole Origin comes before that rune too.
// When every token holds only spaces, tabs, and line breaks, the first
// token anchors the start.
func startAnchor(tks token.Tokens) (*token.Token, string) {
	var (
		first *token.Token
		lead  strings.Builder
	)

	for _, tk := range tks {
		if tk == nil {
			continue
		}

		if first == nil {
			first = tk
		}

		trimmed := strings.TrimLeft(tk.Origin, " \t\r\n")
		if trimmed != "" {
			lead.WriteString(tk.Origin[:len(tk.Origin)-len(trimmed)])

			return tk, lead.String()
		}

		lead.WriteString(tk.Origin)
	}

	if first == nil {
		return nil, ""
	}

	return first, first.Origin
}

// AddToken splits tk into per-line parts and adds each part to its line.
func (b *builder) AddToken(tk *token.Token) {
	// The content of a block scalar follows a Literal or Folded header in
	// the stream.
	isBlockScalarContent := isBlockScalarContent(tk, b.prevType)
	if tk.Type != token.CommentType {
		b.prevType = tk.Type
	}

	origin := tk.Origin

	// Cut the Origin after each line ending.
	b.parts = appendOriginParts(b.parts[:0], origin)
	parts := b.parts

	// A token of one part can start past the current line. Move forward to
	// its line first.
	b.handleGap(tk, parts, isBlockScalarContent)

	ctx := &partContext{
		tk:                   tk,
		isBlockScalarContent: isBlockScalarContent,
		lastContentPartIdx:   findLastContentPartIndex(parts),
	}

	for i, part := range parts {
		ctx.part = part
		ctx.partIndex = i

		b.processPart(ctx)
	}
}

// Build finishes the last line and returns every [Line].
func (b *builder) Build() []Line {
	// The last line might not end with a line ending, so finish it here.
	//
	// A token without text at the end of the source stands on the last
	// line of the source. An example is the empty content of a block
	// scalar that a document marker closes, in the tokens of one document
	// that tokens.ResetPositions resets. The builder finished the line of
	// such a token already, so the token joins that line. It does not open
	// a line that the source does not have.
	if len(b.currentLineSegments) > 0 {
		if b.currentLineIsBehind() && len(b.lines) > 0 {
			b.joinCurrentLineToPrevious()
		} else {
			b.lines = append(b.lines, Line{
				Segments: b.keep(b.currentLineSegments),
				Number:   b.currentLine,
			})
		}
	}

	// A line can take a segment after the builder finished it, so the
	// segments take their columns when every line is complete.
	for _, l := range b.lines {
		l.Segments.place()
	}

	return b.lines
}

// currentLineIsBehind reports whether every segment of the current line
// has a part with an empty Origin and comes from a token whose Position
// names a line before the current one.
func (b *builder) currentLineIsBehind() bool {
	for _, seg := range b.currentLineSegments {
		src := seg.Source()
		if seg.Part().Origin != "" || src == nil || src.Position == nil || src.Position.Line >= b.currentLine {
			return false
		}
	}

	return true
}

// joinCurrentLineToPrevious moves the segments of the current line onto
// the line finished last. The part of each segment takes the position
// where the text of that line ends and the indentation of that line.
//
// Each segment it moves has a part with an empty Origin, so none of them
// sets the indentation of the current line. The currentIndentLevel field
// thus still holds the level of the line finished last.
func (b *builder) joinCurrentLineToPrevious() {
	lastLine := &b.lines[len(b.lines)-1]

	for _, seg := range b.currentLineSegments {
		seg.Part().Position.Line = lastLine.Number
		seg.Part().Position.Column = max(b.prevLineEndColumn, 1)
		seg.Part().Position.Offset = max(b.prevLineEndOffset, 1)
		seg.Part().Position.IndentNum = b.prevLineIndentNum
		seg.Part().Position.IndentLevel = b.currentIndentLevel
	}

	if n := len(lastLine.Segments); n > 0 {
		linkParts(lastLine.Segments[n-1].Part(), b.currentLineSegments[0].Part())
	}

	lastLine.Segments = append(lastLine.Segments, b.currentLineSegments...)
	b.currentLineSegments = b.currentLineSegments[:0]
}

// finishLine adds the current line to the finished lines and starts the
// next one.
func (b *builder) finishLine() {
	b.lines = append(b.lines, Line{
		Segments: b.keep(b.currentLineSegments),
		Number:   b.currentLine,
	})

	b.lastPart = nil

	// Keep the indentation and the end of this line for later lines.
	b.prevLineIndentNum = b.currentIndentNum
	b.prevLineEndColumn = b.currentColumn

	// The column stops at the line ending that closed the line, but
	// currentOffset counts past it. So the offset steps back across the
	// ending to reach the rune that the column names. Line endings are
	// ASCII, so byte and rune counts agree.
	b.prevLineEndOffset = b.currentOffset
	if n := len(b.currentLineSegments); n > 0 {
		b.prevLineEndOffset -= len(lineEnding(b.currentLineSegments[n-1].Part().Origin))
	}

	b.currentLineSegments = b.currentLineSegments[:0]
	b.currentIndentNum = 0 // The next line's first content sets it again.
	b.lineIndentSet = false
	b.currentColumn = 1
	b.currentLine++
}

// partContext holds what [builder.processPart] reads about one part of a
// token.
type partContext struct {
	tk                   *token.Token
	part                 string
	partIndex            int
	lastContentPartIdx   int
	isBlockScalarContent bool
	textPlaced           bool // Whether an earlier part held the token's first text.
}

// processPart creates the token of one part and adds its segment to the
// current line. It finishes the line when the part ends with a line
// ending.
func (b *builder) processPart(ctx *partContext) {
	partIsPureNewline := isPureNewline(ctx.part)

	// The token's text starts in the first part that holds any, and that
	// part carries the token's own position. Parts before it hold line
	// endings or whitespace alone.
	hasText := strings.TrimLeft(tokens.TrimLineEnding(ctx.part), " \t") != ""
	isFirstText := hasText && !ctx.textPlaced

	// The first text part skips the whitespace it opens with to reach the
	// rune where the text starts. No other part skips any, so the lead of
	// every other part is zero.
	lead := 0
	if isFirstText {
		lead = len(ctx.part) - len(strings.TrimLeft(ctx.part, " \t"))
	}

	// The first part of a line that holds any rune besides a line ending
	// sets the indentation, and every part of the line shares it. The
	// empty content of a block scalar can open a line, so the parts
	// already on the line take the indentation when a later part sets it.
	//
	// Use the token's Position when it has one. It is more accurate than a
	// count of the spaces in Origin, because its IndentNum can count a tab
	// and its IndentLevel is the one that the lexer tracked. The lexer can
	// give block scalar content the indentation of a later line, so every
	// part of it counts the spaces it opens with instead.
	if !b.lineIndentSet && ctx.part != "" && !partIsPureNewline {
		if isFirstText && ctx.tk.Position != nil && !ctx.isBlockScalarContent {
			b.currentIndentNum = ctx.tk.Position.IndentNum
			b.currentIndentLevel = ctx.tk.Position.IndentLevel
		} else {
			b.currentIndentNum = countLeadingWhitespace(ctx.part)
			b.currentIndentLevel = updateIndentLevel(b.prevLineIndentNum, b.currentIndentNum, b.currentIndentLevel)
		}

		b.lineIndentSet = true

		for _, seg := range b.currentLineSegments {
			seg.Part().Position.IndentNum = b.currentIndentNum
			seg.Part().Position.IndentLevel = b.currentIndentLevel
		}
	}

	// The first text part names the rune where the text starts, as the
	// token does, and every other part names the rune where it starts.
	col, offset := b.currentColumn, b.currentOffset
	if isFirstText {
		col, offset = textPosition(ctx.tk, col+lead, offset+lead)
	}

	// At most one part of a token takes its Value.
	isLastContentPart := ctx.partIndex == ctx.lastContentPartIdx

	val := ""
	if shouldPartReceiveValue(ctx.isBlockScalarContent, isFirstText, isLastContentPart) {
		val = ctx.tk.Value
	}

	// A part that holds only spaces and tabs takes SpaceType, such as the
	// indentation of a line that the lexer bundles into the token before
	// it. Such a part does not hold text, so it never receives the Value.
	//
	// The parts of block scalar content keep the type of their token,
	// because whitespace there is content.
	tokenType := ctx.tk.Type
	if isPureHorizontalWhitespace(ctx.part) && !ctx.isBlockScalarContent {
		tokenType = token.SpaceType
	}

	// Create the token of this part.
	newTk := b.newPart(ctx.tk, tokenType, ctx.part, val, token.Position{
		Line:        b.currentLine,
		Column:      col,
		Offset:      offset,
		IndentNum:   b.currentIndentNum,
		IndentLevel: b.currentIndentLevel,
	})

	linkParts(b.lastPart, newTk)

	b.lastPart = newTk

	seg := New(ctx.tk, newTk)
	b.currentLineSegments = append(b.currentLineSegments, seg)

	// Count past the part. The first text part counts from the position it
	// took, so the parts after it follow the source.
	b.currentColumn = col - lead + seg.Width()
	b.currentOffset = offset - lead + utf8.RuneCountInString(ctx.part)

	if isFirstText {
		ctx.textPlaced = true
	}

	// Each part but the last ends a line, because appendOriginParts cuts
	// after each line ending. The last part ends a line when the Origin
	// ends with a line ending. The part's Origin keeps the line ending, so
	// the Origins of the parts join to the Origin of the token.
	if lineEnding(ctx.part) != "" {
		b.finishLine()
	}
}

// newPart creates the token for one part of tk, with origin as its Origin
// and pos as its Position. The caller picks its type and value. The part
// copies the CharacterType, Indicator, and Error of tk, and [linkParts]
// sets its links later.
//
// The parts take their tokens and positions from chunks of at most
// [partChunk] part tokens. A chunk does not hold more part tokens than the
// parts that the builder has yet to make. The chunks of a stream thus hold
// one part token per part, however few parts the stream has.
func (b *builder) newPart(tk *token.Token, typ token.Type, origin, value string, pos token.Position) *token.Token {
	if len(b.tokens) == 0 {
		// Split counts every part, so partsLeft is at least 1 here. The
		// lower bound keeps a count that is too low from making an empty
		// chunk.
		b.tokens = make([]partToken, min(partChunk, max(b.partsLeft, 1)))
	}

	pt := &b.tokens[0]
	b.tokens = b.tokens[1:]
	b.partsLeft--

	pt.pos = pos
	pt.tk = token.Token{
		Type:          typ,
		CharacterType: tk.CharacterType,
		Indicator:     tk.Indicator,
		Origin:        origin,
		Value:         value,
		Error:         tk.Error,
		Position:      &pt.pos,
	}

	return &pt.tk
}

// keep returns a copy of segs, the segments of a line that the builder
// finished, or nil for a line without segments. The builder reuses segs
// for the next line.
//
// The copies come from chunks of at most [segChunk] segments, and a line
// of more segments takes a chunk of its own. A chunk does not hold more
// segments than segs holds, plus one for each part that the builder has
// yet to make. That sum is an upper bound on the segments that the builder
// has yet to keep. A segment that joins the line finished last does not
// pass through keep, so a chunk can have room for a segment that the
// builder never keeps.
func (b *builder) keep(segs Segments) Segments {
	if len(segs) == 0 {
		return nil
	}

	if len(segs) > len(b.segs) {
		b.segs = make(Segments, max(len(segs), min(segChunk, len(segs)+b.partsLeft)))
	}

	kept := b.segs[:len(segs):len(segs)]
	copy(kept, segs)

	b.segs = b.segs[len(segs):]

	return kept
}

// segChunk is the largest number of segments that one allocation of
// [builder.keep] holds for more than one line.
const segChunk = 256

// partToken holds the token of a part and its position, so the two share
// one allocation.
type partToken struct {
	tk  token.Token
	pos token.Position
}

// partChunk is the largest number of part tokens of one allocation of
// [builder.newPart]. A chunk of 60 takes 8,160 bytes, which fits the
// allocator's size class of 8,192 bytes.
const partChunk = 60

// textPosition returns the column and offset of the rune where the text of
// tk starts, as its Position carries them. For each value that the
// Position leaves at zero, and for both when tk lacks a Position, it
// returns col or offset, the count that the builder reached.
func textPosition(tk *token.Token, col, offset int) (int, int) {
	if tk.Position == nil {
		return col, offset
	}

	if tk.Position.Column > 0 {
		col = tk.Position.Column
	}

	if tk.Position.Offset > 0 {
		offset = tk.Position.Offset
	}

	return col, offset
}

// handleGap moves the builder forward to the line of tk when the position
// of tk names a line past the current one. It finishes the current line
// first when that line holds segments. The stream then lacks the text of
// the lines between the two, as a stream built by hand can.
//
// It handles only a token of one part. The Origin of such a token holds a
// line ending only at its end, if at all.
//
// A token without text does not show a gap. It sits where the next text
// starts, which can be lines below the line that its Origin closes. A move
// to that line skips the blank line that the token stands for. Block
// scalar content does not show a gap either. Empty content lacks text as
// well, and other content holds in its Origin the blank lines before its
// text.
func (b *builder) handleGap(tk *token.Token, parts []string, isBlockScalarContent bool) {
	if len(parts) != 1 || isBlockScalarContent || tk.Position == nil {
		return
	}

	if strings.Trim(tk.Origin, " \t\r\n") == "" {
		return
	}

	tkLine := tk.Position.Line

	// Never move back to an earlier line, because the line numbers must
	// increase.
	//
	// The call of finishLine also clears lastPart, so the first part of
	// the next line does not link back to a part of this line.
	if tkLine > b.currentLine && len(b.currentLineSegments) > 0 {
		b.finishLine()
	}

	if len(b.currentLineSegments) == 0 && tkLine > b.currentLine {
		b.currentLine = tkLine
	}
}

// countLeadingWhitespace returns the number of spaces that open s. It does
// not count tabs.
func countLeadingWhitespace(s string) int {
	count := 0
	for _, r := range s {
		if r != ' ' {
			break
		}

		count++
	}

	return count
}

// updateIndentLevel returns the indent level of a line from the change of
// its indentation. The level grows by one when the line has more
// indentation than the line before it. It drops by one when the line has
// less, but a level of 0 does not change. The updateIndentLevel method of
// the go-yaml scanner has the same rule.
func updateIndentLevel(prevIndentNum, currentIndentNum, currentLevel int) int {
	if prevIndentNum < currentIndentNum {
		return currentLevel + 1
	} else if prevIndentNum > currentIndentNum && currentLevel > 0 {
		return currentLevel - 1
	}

	return currentLevel
}

// isBlockScalarContent reports whether tk holds the content that follows a
// Literal or Folded block scalar header. The lexer emits that content as a
// StringType token, or as an InvalidType token when the scanner refuses
// the content, as in "a: |2\n x".
//
// A comment can sit between the header and the content, so prevType is the
// type of the last token before tk in the stream that is not a comment. It
// comes from the stream order rather than the Prev links, which a stream
// built by hand might lack.
func isBlockScalarContent(tk *token.Token, prevType token.Type) bool {
	if tk.Type != token.StringType && tk.Type != token.InvalidType {
		return false
	}

	return prevType == token.LiteralType || prevType == token.FoldedType
}

// isPureNewline reports whether s is exactly one line ending, as
// [tokens.TrimLineEnding] recognizes them.
func isPureNewline(s string) bool {
	return s != "" && tokens.TrimLineEnding(s) == ""
}

// lineEnding returns the line ending that closes s, as
// [tokens.TrimLineEnding] recognizes them, or "" when s does not end with
// one.
func lineEnding(s string) string {
	return s[len(tokens.TrimLineEnding(s)):]
}

// isPureHorizontalWhitespace reports whether s holds only spaces and tabs,
// and at least one of them.
func isPureHorizontalWhitespace(s string) bool {
	return s != "" && strings.TrimLeft(s, " \t") == ""
}

// appendOriginParts appends the parts of a token's Origin to parts and
// returns the result. It cuts origin after each line ending that the
// lexer advances Position.Line on: "\n", "\r\n", or a bare "\r".
//
// An empty origin becomes a single empty part. Empty block scalar content
// depends on that part.
//
// Each part keeps its trailing line ending, when it has one.
func appendOriginParts(parts []string, origin string) []string {
	if origin == "" {
		return append(parts, "")
	}

	return slices.AppendSeq(parts, lineend.Lines(origin))
}

// findLastContentPartIndex returns the index of the last part that holds
// content rather than a pure newline.
//
// The lexer bundles the next line's indentation into a block scalar's
// Origin when indented text, such as a comment or a key, follows the
// scalar. So the last part is not content when it follows another part and
// holds only spaces and tabs, without a line ending. When none of the
// parts holds content, findLastContentPartIndex returns the index of the
// last part.
//
// [builder.AddToken] calls it to find the part of a block scalar that
// receives the Value.
func findLastContentPartIndex(parts []string) int {
	last := len(parts) - 1

	for i, v := range slices.Backward(parts) {
		if isPureNewline(v) || (i == last && i > 0 && isPureHorizontalWhitespace(v)) {
			continue
		}

		return i
	}

	return last
}

// shouldPartReceiveValue reports whether a part receives the Value of its
// token. The last content part of a block scalar receives it. For every
// other token, the first text part does.
func shouldPartReceiveValue(isBlockScalar, isFirstTextPart, isLastContentPart bool) bool {
	if isBlockScalar {
		return isLastContentPart
	}

	return isFirstTextPart
}

// linkParts links next after prev so that [token.Token.NextType] and
// [token.Token.PreviousType] see the neighboring parts on the same line.
// It does not link a nil prev. The builder passes nil for the first part
// of a line, so the last part of a line lacks a Next.
func linkParts(prev, next *token.Token) {
	if prev == nil {
		return
	}

	prev.Next = next
	next.Prev = prev
}
