package yamlscan

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// IndentState state for indent
type IndentState int

const (
	// IndentStateEqual equals previous indent
	IndentStateEqual IndentState = iota
	// IndentStateUp more indent than previous
	IndentStateUp
	// IndentStateDown less indent than previous
	IndentStateDown
	// IndentStateKeep uses not indent token
	IndentStateKeep
)

// Scanner holds the scanner's internal state while processing a given text.
// It can be allocated as part of another data structure but must be initialized via Init before use.
type Scanner struct {
	source     []rune
	sourcePos  int
	sourceSize int
	// line number. This number starts from 1.
	line int
	// column number. This number starts from 1.
	column int
	// offset represents the offset from the beginning of the source.
	offset int
	// lastDelimColumn is the last column needed to compare indent is retained.
	lastDelimColumn int
	// indentNum indicates the number of spaces used for indentation.
	indentNum int
	// prevLineIndentNum indicates the number of spaces used for indentation at previous line.
	prevLineIndentNum int
	// indentLevel indicates the level of indent depth. This value does not match the column value.
	indentLevel            int
	isFirstCharAtLine      bool
	isAnchor               bool
	isAlias                bool
	startedFlowSequenceNum int
	startedFlowMapNum      int
	indentState            IndentState
	savedPos               *token.Position
	// niceyaml: rest holds the text that ends the input and that no token
	// of the last scan took, such as its final line ending.
	rest string
	// niceyaml: handles tracks the %TAG directives of the source, so a
	// tag such as "!e!int" under "%TAG !e! tag:yaml.org,2002:" types its
	// scalar as "!!int" does. Each scan takes a new [Context], so the
	// scanner keeps the tracker across scans.
	handles TagHandles
	// niceyaml: drops holds the rune index of each line break whose line
	// ends with spaces or tabs that upstream cuts from the origin.
	drops []int
	// niceyaml: flows holds the type of the "[" or "{" of each flow
	// collection that the scan stands in, innermost last.
	flows []token.Type
	// niceyaml: flowKeys reports, for each collection of flows, whether
	// the collection is the node of an explicit key, as in "[? {a: b}:]".
	flowKeys []bool
	// niceyaml: flowIndent holds the indent of the block node that holds
	// the outermost open flow collection, as a 0-based column, or -1 when
	// that collection is the root node of its document. YAML continues a
	// plain scalar of the collection only on a line indented past it.
	flowIndent int
	// niceyaml: heldLineEnd reports that the last token holds the line
	// ending that the scan reads next.
	heldLineEnd bool
	// niceyaml: closedKey reports whether the flow collection that the
	// last "]" or "}" closed is the node of an explicit key.
	closedKey bool
	// niceyaml: flowEntryLines holds, for each collection of flows that
	// starts an entry of a flow sequence, the line of its first tag or
	// anchor, or of its "[" or "{" when it has none. It holds 0 for
	// every other collection.
	flowEntryLines []int
	// niceyaml: closedEntryLine holds the entry of flowEntryLines of the
	// flow collection that the last "]" or "}" closed.
	closedEntryLine int
	// niceyaml: flowColumn holds the column where the node of the
	// outermost open flow collection starts. That is the column of its
	// first tag or anchor on the line of its "[" or "{", or of the "[" or
	// "{" when none stands there.
	flowColumn int
	// niceyaml: closedFlowColumn holds the flowColumn of the outermost
	// flow collection when the last "]" or "}" closed it, and 0 when that
	// "]" or "}" closed an inner collection or none.
	closedFlowColumn int
	// niceyaml: docContent reports whether an earlier call of Scan emitted
	// a token other than a comment after the start of the input or the
	// last "---" or "..." marker.
	docContent bool
}

func (s *Scanner) pos() *token.Position {
	return &token.Position{
		Line:        s.line,
		Column:      s.column,
		Offset:      s.offset,
		IndentNum:   s.indentNum,
		IndentLevel: s.indentLevel,
	}
}

// niceyaml: a plain scalar that is exactly "<<" and the content of an
// explicit key is a merge key, as "<<:" is. Upstream makes a merge key
// only from a "<<" that a ":" follows on its line, so it reads "? <<\n: *a"
// as the string key "<<". In block context the scalar sits on the line of
// its "?" or right of its column. Upstream does not have this check.
func (s *Scanner) bufferedToken(ctx *Context) *token.Token {
	plain := !ctx.isMultiLine()
	tk := s.scalarToken(ctx)
	if !plain || tk == nil || tk.Type != token.StringType || tk.Value != "<<" {
		return tk
	}
	key := explicitKeyBefore(ctx)
	if key == nil {
		return tk
	}
	if s.isFlowMode() || tk.Position.Line == key.Position.Line || tk.Position.Column > key.Position.Column {
		return token.MergeKey(tk.Origin, tk.Position)
	}
	return tk
}

// explicitKeyBefore returns the "?" indicator right before the next token
// of ctx, or nil when another token stands before it. It steps past
// comments, one tag that [mergeKeyTag] accepts, and one anchor. The tag
// and the anchor can stand in either order, as in "? !!merge &x <<" and
// "? &x !!merge <<". They can stand on the line of the "<<" or on a line
// above it, as in "? !!merge\n  <<", "? &x\n  <<", and
// "? &x !!merge\n  <<", because they stand between the "?" and the node
// either way.
// niceyaml: upstream does not have this function.
func explicitKeyBefore(ctx *Context) *token.Token {
	tks := ctx.tokens
	tagged, anchored := false, false
	for i := len(tks) - 1; i >= 0; i-- {
		switch tks[i].Type {
		case token.CommentType:
		case token.TagType:
			if tagged || !mergeKeyTag(ctx, tks[i].Value) {
				return nil
			}
			tagged = true
		case token.MappingKeyType:
			return tks[i]
		default:
			// The name of an anchor follows its "&", whatever type the
			// lexer gives it.
			if anchored || i == 0 || tks[i-1].Type != token.AnchorType {
				return nil
			}
			anchored = true
			i--
		}
	}
	return nil
}

// scalarToken returns the token of the scalar in the buffer, or nil when
// the buffer is empty.
// niceyaml: upstream names this function bufferedToken.
func (s *Scanner) scalarToken(ctx *Context) *token.Token {
	if s.savedPos != nil {
		tk := ctx.bufferedToken(s.savedPos)
		s.savedPos = nil
		return tk
	}
	line := s.line
	column := s.column - len(ctx.buf)
	level := s.indentLevel
	if ctx.isMultiLine() {
		// niceyaml: a folded scalar holds fewer line breaks than its
		// source, so the origin gives its first line. Upstream counts the
		// breaks of the value, so it puts the scalar on a later line. The
		// ":" below "? - >\n   t\n   u\n" then keeps the column of the
		// scalar as the indent of its value.
		line -= s.newLineCount(ctx.obuf)
		column = strings.Index(string(ctx.obuf), string(ctx.buf)) + 1
		// In a literal or folded block, the indent level comes from
		// the last token.
		last := ctx.lastToken()
		if last != nil { // The last token should never be nil here.
			level = last.Position.IndentLevel + 1
		}
	}
	return ctx.bufferedToken(&token.Position{
		Line:        line,
		Column:      column,
		Offset:      s.offset - len(ctx.buf),
		IndentNum:   s.indentNum,
		IndentLevel: level,
	})
}

func (s *Scanner) progressColumn(ctx *Context, num int) {
	s.column += num
	s.offset += num
	s.progress(ctx, num)
}

func (s *Scanner) progressOnly(ctx *Context, num int) {
	s.offset += num
	s.progress(ctx, num)
}

func (s *Scanner) progressLine(ctx *Context) {
	s.prevLineIndentNum = s.indentNum
	s.column = 1
	s.line++
	s.offset++
	s.indentNum = 0
	s.isFirstCharAtLine = true
	s.isAnchor = false
	s.isAlias = false
	s.progress(ctx, 1)
}

func (s *Scanner) progress(ctx *Context, num int) {
	ctx.progress(num)
	s.sourcePos += num
}

func (s *Scanner) isNewLineChar(c rune) bool {
	if c == '\n' {
		return true
	}
	if c == '\r' {
		return true
	}
	return false
}

func (s *Scanner) newLineCount(src []rune) int {
	size := len(src)
	cnt := 0
	for i := 0; i < size; i++ {
		c := src[i]
		switch c {
		case '\r':
			if i+1 < size && src[i+1] == '\n' {
				i++
			}
			cnt++
		case '\n':
			cnt++
		}
	}
	return cnt
}

func (s *Scanner) updateIndentLevel() {
	if s.prevLineIndentNum < s.indentNum {
		s.indentLevel++
	} else if s.prevLineIndentNum > s.indentNum {
		if s.indentLevel > 0 {
			s.indentLevel--
		}
	}
}

func (s *Scanner) updateIndentState(ctx *Context) {
	if s.lastDelimColumn == 0 {
		return
	}

	if s.lastDelimColumn < s.column {
		s.indentState = IndentStateUp
	} else {
		// If lastDelimColumn and s.column are the same,
		// treat as Down state since it is the same column as delimiter.
		s.indentState = IndentStateDown
	}
}

func (s *Scanner) updateIndent(ctx *Context, c rune) {
	if s.isFirstCharAtLine && s.isNewLineChar(c) {
		return
	}
	if s.isFirstCharAtLine && c == ' ' {
		s.indentNum++
		return
	}
	if s.isFirstCharAtLine && c == '\t' {
		// found tab indent.
		// In this case, scanTab returns error.
		return
	}
	if !s.isFirstCharAtLine {
		s.indentState = IndentStateKeep
		return
	}
	s.updateIndentLevel()
	s.updateIndentState(ctx)
	s.isFirstCharAtLine = false
}

// endFlowName clears the anchor and alias flags at a ",", a "]", or a "}"
// that closes a name. A flow indicator ends the name of an anchor or an
// alias, so a ":" after the indicator reads as after any other token.
// Upstream keeps the flags until the next space or line break, so it reads
// the ":" in "{? [*x]: 1}" as a plain scalar. niceyaml: upstream does not
// have this function.
func (s *Scanner) endFlowName() {
	s.isAnchor = false
	s.isAlias = false
}

func (s *Scanner) isChangedToIndentStateDown() bool {
	return s.indentState == IndentStateDown
}

func (s *Scanner) addBufferedTokenIfExists(ctx *Context) {
	ctx.addToken(s.bufferedToken(ctx))
}

func (s *Scanner) breakMultiLine(ctx *Context) {
	ctx.breakMultiLine()
}

func (s *Scanner) scanSingleQuote(ctx *Context) (*token.Token, error) {
	ctx.addOriginBuf('\'')
	srcpos := s.pos()
	startIndex := ctx.idx + 1
	src := ctx.src
	size := len(src)
	value := []rune{}
	isFirstLineChar := false
	isNewLine := false
	misindented := false         // niceyaml: a line of the scalar does not pass the indent.
	checkLine := false           // niceyaml: the next text of the line is its first.
	indent := s.quoteIndent(ctx) // niceyaml: each line of the scalar passes this indent.

	for idx := startIndex; idx < size; idx++ {
		if !isNewLine {
			s.progressColumn(ctx, 1)
		} else {
			isNewLine = false
		}
		c := src[idx]
		ctx.addOriginBuf(c)
		// niceyaml: check each line one time, at its first text. A check of
		// each rune walks back to the line start for every "''" escape.
		if checkLine && c != ' ' && c != '\t' && !s.isNewLineChar(c) {
			checkLine = false
			if !misindented && s.leftOfQuoteIndent(src, idx, indent) {
				misindented = true
			}
		}
		if s.isNewLineChar(c) {
			notSpaceIdx := -1
			for i := len(value) - 1; i >= 0; i-- {
				// niceyaml: folding drops the tabs before a line break too.
				// Upstream drops only the spaces after the last tab.
				if value[i] == ' ' || value[i] == '\t' {
					continue
				}
				notSpaceIdx = i
				break
			}
			if len(value) > notSpaceIdx {
				value = value[:notSpaceIdx+1]
			}
			if isFirstLineChar {
				value = append(value, '\n')
			} else {
				value = append(value, ' ')
			}
			// niceyaml: a CRLF is one line break, as YAML reads it, so the
			// "\n" after the "\r" does not fold into a second one.
			if c == '\r' && idx+1 < size && src[idx+1] == '\n' {
				idx++
				ctx.addOriginBuf('\n')
				s.progress(ctx, 1)
				s.offset++
			}
			isFirstLineChar = true
			checkLine = true
			isNewLine = true
			s.progressLine(ctx)
			if idx+1 < size {
				if err := s.validateDocumentSeparatorMarker(ctx, src[idx+1:]); err != nil {
					return nil, err
				}
			}
			continue
		} else if isFirstLineChar && c == ' ' {
			continue
		} else if isFirstLineChar && c == '\t' {
			if s.lastDelimColumn >= s.column {
				invalidTk := token.Invalid(
					"tab character cannot be used for indentation in single-quoted text",
					string(ctx.obuf), s.pos(),
				)
				// niceyaml: the origin holds the tab, so the next scan
				// starts after it.
				s.progressColumn(ctx, 1)
				return nil, ErrInvalidToken(invalidTk)
			}
			continue
		} else if c != '\'' {
			value = append(value, c)
			isFirstLineChar = false
			continue
		} else if idx+1 < len(ctx.src) && ctx.src[idx+1] == '\'' {
			// '' handle as ' character
			value = append(value, c)
			// niceyaml: the quote is text, so it ends the indent of its line.
			// Upstream drops the white space after it, and it reads a line
			// break after it as an empty line.
			isFirstLineChar = false
			ctx.addOriginBuf(c)
			idx++
			s.progressColumn(ctx, 1)
			continue
		}
		s.progressColumn(ctx, 1)
		if misindented {
			return nil, s.misindentedQuote(ctx, srcpos)
		}
		return token.SingleQuote(string(value), string(ctx.obuf), srcpos), nil
	}
	s.progressColumn(ctx, 1)
	return nil, ErrInvalidToken(
		token.Invalid(
			"could not find end character of single-quoted text",
			string(ctx.obuf), srcpos,
		),
	)
}

func hexToInt(b rune) int {
	if b >= 'A' && b <= 'F' {
		return int(b) - 'A' + 10
	}
	if b >= 'a' && b <= 'f' {
		return int(b) - 'a' + 10
	}
	return int(b) - '0'
}

func hexRunesToInt(b []rune) int {
	sum := 0
	for i := 0; i < len(b); i++ {
		sum += hexToInt(b[i]) << (uint(len(b)-i-1) * 4)
	}
	return sum
}

func (s *Scanner) scanDoubleQuote(ctx *Context) (*token.Token, error) {
	ctx.addOriginBuf('"')
	srcpos := s.pos()
	startIndex := ctx.idx + 1
	src := ctx.src
	size := len(src)
	value := []rune{}
	isFirstLineChar := false
	isNewLine := false
	misindented := false         // niceyaml: a line of the scalar does not pass the indent.
	checkLine := false           // niceyaml: the next text of the line is its first.
	indent := s.quoteIndent(ctx) // niceyaml: each line of the scalar passes this indent.
	contentEnd := 0              // niceyaml: folding does not drop the spaces of value before this index.

	for idx := startIndex; idx < size; idx++ {
		if !isNewLine {
			s.progressColumn(ctx, 1)
		} else {
			isNewLine = false
		}
		c := src[idx]
		ctx.addOriginBuf(c)
		// niceyaml: check each line one time, at its first text, as the
		// single-quoted scan does.
		if checkLine && c != ' ' && c != '\t' && !s.isNewLineChar(c) {
			checkLine = false
			if !misindented && s.leftOfQuoteIndent(src, idx, indent) {
				misindented = true
			}
		}
		if s.isNewLineChar(c) {
			notSpaceIdx := -1
			for i := len(value) - 1; i >= 0; i-- {
				// niceyaml: a space is content when an escape wrote it or
				// when an escaped line break follows it, so folding keeps
				// it. Upstream drops it with the other spaces.
				if value[i] == ' ' && i >= contentEnd {
					continue
				}
				notSpaceIdx = i
				break
			}
			if len(value) > notSpaceIdx {
				value = value[:notSpaceIdx+1]
			}
			if isFirstLineChar {
				value = append(value, '\n')
			} else {
				value = append(value, ' ')
			}
			// niceyaml: a CRLF is one line break, as YAML reads it, so the
			// "\n" after the "\r" does not fold into a second one.
			if c == '\r' && idx+1 < size && src[idx+1] == '\n' {
				idx++
				ctx.addOriginBuf('\n')
				s.progress(ctx, 1)
				s.offset++
			}
			isFirstLineChar = true
			checkLine = true
			isNewLine = true
			s.progressLine(ctx)
			if idx+1 < size {
				if err := s.validateDocumentSeparatorMarker(ctx, src[idx+1:]); err != nil {
					return nil, err
				}
			}
			continue
		} else if isFirstLineChar && c == ' ' {
			continue
		} else if isFirstLineChar && c == '\t' {
			if s.lastDelimColumn >= s.column {
				invalidTk := token.Invalid(
					"tab character cannot be used for indentation in double-quoted text",
					string(ctx.obuf), s.pos(),
				)
				// niceyaml: the origin holds the tab, so the next scan
				// starts after it.
				s.progressColumn(ctx, 1)
				return nil, ErrInvalidToken(invalidTk)
			}
			continue
		} else if c == '\\' {
			isFirstLineChar = false
			if idx+1 >= size {
				value = append(value, c)
				continue
			}
			nextChar := src[idx+1]
			progress := 0
			switch nextChar {
			case '0':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x00)
			case 'a':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x07)
			case 'b':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x08)
			case 't':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x09)
			case 'n':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x0A)
			case 'v':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x0B)
			case 'f':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x0C)
			case 'r':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x0D)
			case 'e':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x1B)
			case ' ':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x20)
			case '"':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x22)
			case '/':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x2F)
			case '\\':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x5C)
			case 'N':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x85)
			case '_':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0xA0)
			case 'L':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x2028)
			case 'P':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, 0x2029)
			case 'x':
				if idx+3 >= size {
					progress = 1
					ctx.addOriginBuf(nextChar)
					value = append(value, nextChar)
				} else {
					progress = 3
					codeNum := hexRunesToInt(src[idx+2 : idx+progress+1])
					value = append(value, rune(codeNum))
					ctx.addOriginRunes(src[idx+1 : idx+progress+1]) // niceyaml: keep the code of the escape.
				}
			case 'u':
				// \u0000 style must have 5 characters at least.
				if idx+5 >= size {
					// niceyaml: the next token holds the backslash.
					return nil, ErrInvalidToken(
						abandoned(token.Invalid(
							shortUTF16Message, // niceyaml: FaultPlace reads the message.
							string(ctx.obuf), s.pos(),
						)),
					)
				}
				progress = 5
				codeNum := hexRunesToInt(src[idx+2 : idx+6])

				// handle surrogate pairs.
				if codeNum >= 0xD800 && codeNum <= 0xDBFF {
					high := codeNum

					// \u0000\u0000 style must have 11 characters at least.
					if idx+11 >= size {
						// niceyaml: the next token holds the backslash.
						return nil, ErrInvalidToken(
							abandoned(token.Invalid(
								shortSurrogateMessage, // niceyaml: FaultPlace reads the message.
								string(ctx.obuf), s.pos(),
							)),
						)
					}

					if src[idx+6] != '\\' || src[idx+7] != 'u' {
						// niceyaml: the next token holds the backslash.
						return nil, ErrInvalidToken(
							abandoned(token.Invalid(
								afterHighMessage, // niceyaml: FaultPlace reads the message.
								string(ctx.obuf), s.pos(),
							)),
						)
					}

					low := hexRunesToInt(src[idx+8 : idx+12])
					if low < 0xDC00 || low > 0xDFFF {
						// niceyaml: the next token holds the backslash.
						return nil, ErrInvalidToken(
							abandoned(token.Invalid(
								lowAfterHighMessage, // niceyaml: FaultPlace reads the message.
								string(ctx.obuf), s.pos(),
							)),
						)
					}
					codeNum = ((high - 0xD800) * 0x400) + (low - 0xDC00) + 0x10000
					progress += 6
				}
				value = append(value, rune(codeNum))
				ctx.addOriginRunes(src[idx+1 : idx+progress+1]) // niceyaml: keep the code of the escape.
			case 'U':
				// \U00000000 style must have 9 characters at least.
				if idx+9 >= size {
					// niceyaml: the next token holds the backslash.
					return nil, ErrInvalidToken(
						abandoned(token.Invalid(
							shortUTF32Message, // niceyaml: FaultPlace reads the message.
							string(ctx.obuf), s.pos(),
						)),
					)
				}
				progress = 9
				codeNum := hexRunesToInt(src[idx+2 : idx+10])
				value = append(value, rune(codeNum))
				ctx.addOriginRunes(src[idx+1 : idx+progress+1]) // niceyaml: keep the code of the escape.
			case '\n':
				isFirstLineChar = true
				checkLine = true
				isNewLine = true
				ctx.addOriginBuf(nextChar)
				s.progressColumn(ctx, 1)
				s.progressLine(ctx)
				contentEnd = len(value) // niceyaml: the spaces before the escape are content.
				idx++
				continue
			case '\r':
				isFirstLineChar = true
				checkLine = true
				isNewLine = true
				ctx.addOriginBuf(nextChar)
				s.progressLine(ctx)
				progress = 1
				// Skip \n after \r in CRLF sequences
				if idx+2 < size && src[idx+2] == '\n' {
					ctx.addOriginBuf('\n')
					progress = 2
				}
			case '\t':
				progress = 1
				ctx.addOriginBuf(nextChar)
				value = append(value, nextChar)
			default:
				s.progressColumn(ctx, 1)
				return nil, ErrInvalidToken(
					token.Invalid(
						fmt.Sprintf("%s %q", unknownEscapeMessage, nextChar), // niceyaml: FaultPlace reads the message.
						string(ctx.obuf), s.pos(),
					),
				)
			}
			contentEnd = len(value) // niceyaml: what the escape wrote and the spaces before it are content.
			idx += progress
			s.progressColumn(ctx, progress)
			continue
		} else if c == '\t' {
			var (
				foundNotSpaceChar bool
				progress          int
			)
			for i := idx + 1; i < size; i++ {
				if src[i] == ' ' || src[i] == '\t' {
					progress++
					continue
				}
				if s.isNewLineChar(src[i]) {
					break
				}
				foundNotSpaceChar = true
			}
			if foundNotSpaceChar {
				// niceyaml: upstream steps one more rune here, and that
				// step makes the scan skip the rune after the scalar.
				value = append(value, c)
			} else {
				// niceyaml: only spaces and tabs follow on the line, so
				// the loop counted all of them, and the origin keeps them.
				ctx.addOriginRunes(src[idx+1 : idx+1+progress])
				idx += progress
				s.progressColumn(ctx, progress)
			}
			continue
		} else if c != '"' {
			value = append(value, c)
			isFirstLineChar = false
			continue
		}
		s.progressColumn(ctx, 1)
		if misindented {
			return nil, s.misindentedQuote(ctx, srcpos)
		}
		return token.DoubleQuote(string(value), string(ctx.obuf), srcpos), nil
	}
	s.progressColumn(ctx, 1)
	return nil, ErrInvalidToken(
		token.Invalid(
			"could not find end character of double-quoted text",
			string(ctx.obuf), srcpos,
		),
	)
}

func (s *Scanner) validateDocumentSeparatorMarker(ctx *Context, src []rune) error {
	if s.foundDocumentSeparatorMarker(src) {
		return ErrInvalidToken(
			// niceyaml: FaultPlace reads the message.
			token.Invalid(documentMarkerMessage, string(ctx.obuf), s.pos()),
		)
	}
	return nil
}

func (s *Scanner) foundDocumentSeparatorMarker(src []rune) bool {
	if len(src) < 3 {
		return false
	}
	var marker string
	if len(src) == 3 {
		marker = string(src)
	} else {
		marker = strings.TrimRightFunc(string(src[:4]), func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r'
		})
	}
	return marker == "---" || marker == "..."
}

func (s *Scanner) scanQuote(ctx *Context, ch rune) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}
	if ch == '\'' {
		tk, err := s.scanSingleQuote(ctx)
		if err != nil {
			return false, err
		}
		ctx.addToken(tk)
	} else {
		tk, err := s.scanDoubleQuote(ctx)
		if err != nil {
			return false, err
		}
		ctx.addToken(tk)
	}
	// niceyaml: the token takes the tabs after the quote. Upstream adds the
	// token at the closing quote, so such a tab opens the origin of the
	// next token. The scan of a ":" then refuses that tab as indentation.
	s.takeTabRun(ctx)
	ctx.clear()
	return true, nil
}

func (s *Scanner) scanWhiteSpace(ctx *Context) bool {
	if ctx.isMultiLine() {
		return false
	}
	if !s.isAnchor && !s.isAlias && !s.isFirstCharAtLine {
		return false
	}

	if s.isFirstCharAtLine {
		s.progressColumn(ctx, 1)
		ctx.addOriginBuf(' ')
		return true
	}

	// niceyaml: the name token takes the spaces and tabs after the name
	// through the last tab, as after a tab. When the blanks run to a line
	// break, upstream gives the name token the blanks and the line break.
	if s.inName(ctx) && !blankRunEndsLine(ctx, ctx.idx) {
		s.closeName(ctx)
		return true
	}

	s.addBufferedTokenIfExists(ctx)
	s.isAnchor = false
	s.isAlias = false
	return true
}

func (s *Scanner) scanTag(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	ctx.addOriginBuf('!')
	s.progress(ctx, 1) // skip '!' character

	// niceyaml: a verbatim tag opens with "!<", and closed reports that the
	// loop passed a ">". Both spare each flow indicator in the tag a copy
	// and a search of the text before it.
	verbatim := ctx.idx < ctx.size && ctx.src[ctx.idx] == '<'
	closed := false

	var progress int
	for idx, c := range ctx.src[ctx.idx:] {
		progress = idx + 1
		// niceyaml: in a flow collection, a "]" or a "}" closes the tag as
		// a "," does. Upstream reads a "]" into the tag and refuses a "}".
		// Before the ">" of a verbatim tag, both runes keep upstream's rules.
		if (c == ']' || c == '}') && (s.startedFlowSequenceNum > 0 || s.startedFlowMapNum > 0) {
			if !verbatim || ctx.src[ctx.idx+idx-1] == '>' {
				value := ctx.source(ctx.idx-1, ctx.idx+idx)
				tk, err := tagToken(value, string(ctx.obuf), s.pos())
				if err == nil {
					ctx.addToken(tk)
				}
				s.progressColumn(ctx, len([]rune(value))-1) // progress column before the flow end for scanning it at its scan function.
				ctx.clear()
				return err == nil, err
			}
		}
		switch c {
		// niceyaml: a tab closes the tag too, but upstream reads the tab
		// and the text after it into the tag. The tag takes the spaces and
		// tabs after it through the last tab, unless they run to a line
		// break. So the origin of the next token does not open with a tab.
		case ' ', '\t':
			blank := ctx.idx + idx
			end := blank + 1
			if !blankRunEndsLine(ctx, blank) {
				end = max(end, blankRunTabEnd(ctx, blank))
			}
			for _, b := range ctx.src[blank:end] {
				ctx.addOriginBuf(b)
			}
			value := ctx.source(ctx.idx-1, blank)
			tk, err := tagToken(value, string(ctx.obuf), s.pos())
			if err == nil {
				ctx.addToken(tk)
			}
			s.progressColumn(ctx, len([]rune(value))+end-blank-1)
			ctx.clear()
			return err == nil, err
		case ',':
			if s.startedFlowSequenceNum > 0 || s.startedFlowMapNum > 0 {
				// niceyaml: a verbatim tag keeps a "," before its first
				// ">", as YAML allows. Upstream ends the tag there.
				if verbatim && !closed {
					ctx.addOriginBuf(c)
					break
				}
				value := ctx.source(ctx.idx-1, ctx.idx+idx)
				tk, err := tagToken(value, string(ctx.obuf), s.pos())
				if err == nil {
					ctx.addToken(tk)
				}
				s.progressColumn(ctx, len([]rune(value))-1) // progress column before collect-entry for scanning it at scanFlowEntry function.
				ctx.clear()
				return err == nil, err
			} else {
				ctx.addOriginBuf(c)
			}
		case '\n', '\r':
			// niceyaml: the tag takes its whole line ending, and the scan
			// of that line ending leaves it out of the next origin.
			ctx.addOriginBuf(c)
			if c == '\r' && ctx.idx+idx+1 < ctx.size && ctx.src[ctx.idx+idx+1] == '\n' {
				ctx.addOriginBuf('\n')
			}
			s.heldLineEnd = true
			value := ctx.source(ctx.idx-1, ctx.idx+idx)
			tk, err := tagToken(value, string(ctx.obuf), s.pos())
			if err == nil {
				ctx.addToken(tk)
			}
			s.progressColumn(ctx, len([]rune(value))-1) // progress column before new-line-char for scanning new-line-char at scanNewLine function.
			ctx.clear()
			return err == nil, err
		case '{', '}':
			ctx.addOriginBuf(c)
			s.progressColumn(ctx, progress)
			invalidTk := token.Invalid(fmt.Sprintf("found invalid tag character %q", c), string(ctx.obuf), s.pos())
			return false, ErrInvalidToken(invalidTk)
		case '>':
			closed = true
			ctx.addOriginBuf(c)
		default:
			ctx.addOriginBuf(c)
		}
	}
	// niceyaml: a tag that ends the input is a token too, but upstream
	// drops it.
	value := ctx.source(ctx.idx-1, ctx.size)
	tk, err := tagToken(value, string(ctx.obuf), s.pos())
	if err == nil {
		ctx.addToken(tk)
	}
	s.progressColumn(ctx, progress)
	ctx.clear()
	return err == nil, err
}

// tagToken returns the token of the tag value with the origin org at pos.
// A verbatim tag must match the production "!<" ns-uri-char+ ">" of YAML,
// so the tag ends at its first ">". YAML also requires the text between
// the "!<" and the ">" to be a local tag, which starts with "!", or a URI,
// which starts with a scheme and a ":". The "!" alone is not a local tag,
// because YAML does not resolve a verbatim tag. For a value that starts
// with "!<" and breaks either rule, such as "!<a", "!<>", "!<a>x", "!<!>",
// or "!<$:?>", tagToken returns an invalid token and the error of that
// token.
//
// A value that does not start with "!<" must be the non-specific tag "!"
// or match the production c-ns-shorthand-tag of YAML, as [isShorthandTag]
// checks it. For a value that breaks that rule, such as "!café", "!e!a!b",
// "!a,b", or "!!", tagToken returns an invalid token with
// [invalidTagMessage] and the error of that token. The scan of the tag
// still moves past its text, so the Origins join to the source.
//
// niceyaml: go-yaml reads such a tag as a local tag, so it reads
// "a: !<a b" as {a: b}, "- !<!> a" as ["a"], and "a: !café b" as {a: b}.
// Upstream does not have this function.
func tagToken(value, org string, pos *token.Position) (*token.Token, error) {
	if strings.HasPrefix(value, "!<") {
		if !isVerbatimTag(value) || !isVerbatimTagName(value[2:len(value)-1]) {
			invalidTk := token.Invalid(fmt.Sprintf("%s %q", invalidVerbatimTagMessage, value), org, pos)
			return nil, ErrInvalidToken(invalidTk)
		}
		return token.Tag(value, org, pos), nil
	}
	if value != "!" && !isShorthandTag(value) {
		invalidTk := token.Invalid(fmt.Sprintf("%s %q", invalidTagMessage, value), org, pos)
		return nil, ErrInvalidToken(invalidTk)
	}
	return token.Tag(value, org, pos), nil
}

// isShorthandTag reports whether value matches the c-ns-shorthand-tag
// production of YAML, a tag handle and one or more ns-tag-char. A value
// that starts with "!!" takes the secondary handle. A value that starts
// with "!", one or more ASCII letters, digits, or "-", and a "!" takes
// that named handle. Any other value takes the primary handle "!". An
// ns-tag-char is a URI character other than "!", ",", "[", "]", "{", and
// "}", and a "%" must take two hex digits. So "!a%41" and "!e!x" match,
// and "!café", "!e!a!b", "!a,b", "!a%zz", and "!e!" do not. niceyaml:
// upstream does not have this function.
func isShorthandTag(value string) bool {
	var suffix string
	switch {
	case strings.HasPrefix(value, "!!"):
		suffix = value[2:]
	default:
		suffix = value[1:]
		if end := strings.IndexByte(suffix, '!'); end > 0 && isWordChars(suffix[:end]) {
			suffix = suffix[end+1:]
		}
	}
	if suffix == "" {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		switch {
		case c == '%':
			if i+2 >= len(suffix) || !isHexDigit(suffix[i+1]) || !isHexDigit(suffix[i+2]) {
				return false
			}
			i += 2
		case !isURIChar(c), strings.IndexByte("!,[]", c) >= 0:
			return false
		}
	}
	return true
}

// isWordChars reports whether each byte of s is an ns-word-char of YAML,
// an ASCII letter or digit or a "-". niceyaml: upstream does not have this
// function.
func isWordChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

// isVerbatimTag reports whether value matches the c-verbatim-tag
// production of YAML, "!<" ns-uri-char+ ">". niceyaml: upstream does not
// have this function.
func isVerbatimTag(value string) bool {
	uri, ok := strings.CutPrefix(value, "!<")
	if !ok {
		return false
	}
	uri, ok = strings.CutSuffix(uri, ">")
	if !ok || uri == "" {
		return false
	}
	for i := 0; i < len(uri); i++ {
		c := uri[i]
		switch {
		case c == '%':
			if i+2 >= len(uri) || !isHexDigit(uri[i+1]) || !isHexDigit(uri[i+2]) {
				return false
			}
			i += 2
		case !isURIChar(c):
			return false
		}
	}
	return true
}

// isVerbatimTagName reports whether name, the text between the "!<" and
// the ">" of a verbatim tag, is a local tag other than "!" or starts with
// the scheme of a URI and its ":". YAML does not resolve a verbatim tag,
// so it reads "!<!>" as neither a local tag nor a URI. The check reads
// only the scheme, because the production of a verbatim tag already limits
// its characters. niceyaml: upstream does not have this function.
func isVerbatimTagName(name string) bool {
	if strings.HasPrefix(name, "!") {
		return name != "!"
	}
	return hasURIScheme(name)
}

// hasURIScheme reports whether s starts with the scheme of a URI and the
// ":" after it, as in "tag:x". RFC 3986 gives the scheme as
// ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ). niceyaml: upstream does
// not have this function.
func hasURIScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case i > 0 && ('0' <= c && c <= '9' || c == '+' || c == '-' || c == '.'):
		case i > 0 && c == ':':
			return true
		default:
			return false
		}
	}
	return false
}

// isURIChar reports whether c is an ns-uri-char of YAML other than the
// "%" of an escape. niceyaml: upstream does not have this function.
func isURIChar(c byte) bool {
	switch {
	case '0' <= c && c <= '9', 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		return true
	default:
		return strings.IndexByte("-#;/?:@&=+$,_.!~*'()[]", c) >= 0
	}
}

// isHexDigit reports whether c is an ns-hex-digit of YAML. niceyaml:
// upstream does not have this function.
func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// invalidVerbatimTagMessage starts the message of the invalid token of a
// tag that starts with "!<" but is not a valid verbatim tag. Such a tag
// does not match the production "!<" ns-uri-char+ ">" of YAML, or it names
// neither a local tag nor a URI. The message continues with the quoted
// tag.
// niceyaml: upstream does not have this constant.
const invalidVerbatimTagMessage = "found invalid verbatim tag"

// invalidTagMessage starts the message of the invalid token of a tag that
// does not start with "!<" and does not match the production
// c-ns-shorthand-tag of YAML. The message continues with the quoted tag.
// niceyaml: upstream does not have this constant.
const invalidTagMessage = "found invalid tag"

func (s *Scanner) scanComment(ctx *Context) bool {
	if ctx.existsBuffer() {
		c := ctx.previousChar()
		if c != ' ' && c != '\t' && !s.isNewLineChar(c) {
			return false
		}
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('#')
	s.progress(ctx, 1) // skip '#' character

	for idx, c := range ctx.src[ctx.idx:] {
		ctx.addOriginBuf(c)
		if !s.isNewLineChar(c) {
			continue
		}
		if ctx.previousChar() == '\\' {
			continue
		}
		value := ctx.source(ctx.idx, ctx.idx+idx)
		progress := len([]rune(value))
		// niceyaml: a CRLF ends the comment whole. Upstream ends the
		// comment with the "\r" and counts the "\n" as a second line.
		crlf := c == '\r' && ctx.idx+idx+1 < ctx.size && ctx.src[ctx.idx+idx+1] == '\n'
		if crlf {
			ctx.addOriginBuf('\n')
		}
		ctx.addToken(token.Comment(value, string(ctx.obuf), s.pos()))
		// niceyaml: the comment takes the line break, so scanNewLine does
		// not see it. The line break follows the tag that pendingTag
		// returns.
		if ctx.pendingTag() != nil {
			ctx.tagEndedLine = true
		}
		s.progressColumn(ctx, progress)
		if crlf {
			s.progress(ctx, 1)
			s.offset++
		}
		s.progressLine(ctx)
		ctx.clear()
		return true
	}
	// document ends with comment.
	value := string(ctx.src[ctx.idx:])
	ctx.addToken(token.Comment(value, string(ctx.obuf), s.pos()))
	progress := len([]rune(value))
	s.progressColumn(ctx, progress)
	s.progressLine(ctx)
	ctx.clear()
	return true
}

func (s *Scanner) scanMultiLine(ctx *Context, c rune) error {
	state := ctx.getMultiLineState()
	ctx.addOriginBuf(c)
	// normalize CR and CRLF to LF
	if c == '\r' {
		if ctx.nextChar() == '\n' {
			ctx.addOriginBuf('\n')
			s.progress(ctx, 1)
			s.offset++
		}
		c = '\n'
	}
	if ctx.isEOS() {
		// niceyaml: a tab inside the indent of a block scalar is invalid
		// also when it ends the input. Upstream drops that tab from the
		// scalar.
		if s.tabInIndent(state, c) {
			err := ErrInvalidToken(
				token.Invalid(
					"found a tab character where an indentation space is expected",
					string(ctx.obuf), s.pos(),
				),
			)
			s.progressColumn(ctx, 1)
			return err
		}
		if s.isFirstCharAtLine && c == ' ' {
			state.addIndent(ctx, s.column)
			// niceyaml: under keep chomping, a blank line that ends the
			// input is an empty line when it is the only line of the block,
			// as the YAML test suite reads it. So "- |+\n   " reads as
			// ["\n"]. The buffer is empty only when the block does not hold
			// another line and the spaces do not pass the indent. Upstream
			// reads "\n" because it reads a keep block without a line as
			// "\n".
			if len(ctx.buf) == 0 && state.hasKeepAllEndNewlineOpt() {
				ctx.addBuf('\n')
			}
		} else {
			// niceyaml: a block scalar keeps the space or tab that ends
			// the input past its indent, as it keeps it before a line
			// break, even when it is the only content. Upstream drops it.
			keepSpace := c == ' ' || c == '\t'
			// niceyaml: the rune that ends the input runs the check of the
			// leading blank lines, as any other first content rune does, a
			// tab included. Upstream skips it. A tab inside the indent does
			// not reach the check, because tabInIndent refuses it first.
			if c != ' ' && c != '\n' {
				if err := state.validateIndentAfterSpaceOnly(s.column); err != nil {
					invalidTk := token.Invalid(err.Error(), string(ctx.obuf), s.pos())
					s.progressColumn(ctx, 1)
					return ErrInvalidToken(invalidTk)
				}
			}
			// niceyaml: the rune that ends the input folds the line break
			// above it, as any other rune of the text does. Upstream
			// keeps that line break.
			if c != '\n' && c != '\t' {
				state.updateIndentColumn(s.column)
				state.updateNewLineInFolded(ctx, s.column)
			}
			if keepSpace {
				ctx.buf = append(ctx.buf, c)
				ctx.notSpaceCharPos = len(ctx.buf)
			} else {
				ctx.addBuf(c)
			}
		}
		// niceyaml: a line break or an indenting space that ends the
		// input does not hold content. So it does not set the indent of
		// its line. Upstream checks its column against the indent that an
		// indentation indicator sets, so it refuses "a: |2\n  x\n\n".
		if c != '\n' && (!s.isFirstCharAtLine || c != ' ') {
			state.updateIndentColumn(s.column)
			if err := state.validateIndentColumn(); err != nil {
				invalidTk := token.Invalid(err.Error(), string(ctx.obuf), s.pos())
				s.progressColumn(ctx, 1)
				return ErrInvalidToken(invalidTk)
			}
		}
		value := ctx.bufferedSrc()
		ctx.addToken(token.String(string(value), string(ctx.obuf), s.pos()))
		ctx.clear()
		s.progressColumn(ctx, 1)
	} else if s.isNewLineChar(c) {
		ctx.addBuf(c)
		// niceyaml: record the spaces of the line, not the runes before
		// the line break. Upstream records s.column - 1, which, after a
		// "\r", counts the "\r" too.
		state.endLeadingLine()
		state.updateNewLineState()
		s.progressLine(ctx)
		if ctx.next() {
			if s.foundDocumentSeparatorMarker(ctx.src[ctx.idx:]) {
				value := ctx.bufferedSrc()
				ctx.addToken(token.String(string(value), string(ctx.obuf), s.pos()))
				ctx.clear()
				s.breakMultiLine(ctx)
			}
		}
	} else if s.isFirstCharAtLine && c == ' ' {
		// niceyaml: count each space of a line before the first content
		// line.
		state.addLineSpace()
		state.addIndent(ctx, s.column)
		s.progressColumn(ctx, 1)
	} else if s.tabInIndent(state, c) {
		err := ErrInvalidToken(
			token.Invalid(
				"found a tab character where an indentation space is expected",
				string(ctx.obuf), s.pos(),
			),
		)
		s.progressColumn(ctx, 1)
		return err
	} else if c == '\t' && !state.isIndentColumn(s.column) {
		// niceyaml: a tab that opens the first content line sets the indent
		// at its column, because YAML takes the indent from the spaces
		// before the tab. The tab runs the check of the leading blank lines
		// first, as the first rune of any other content line does. Upstream
		// takes the indent from the next rune that is not a space. So it
		// drops the spaces after the tab and reads
		// "a: |\n  \tfoo\n   bar\n" as {a: "\tfoo\nbar\n"}. The tab does
		// not set lineIndentColumn, so a folded block does not fold the
		// line break after the tab line.
		if state.firstLineIndentColumn == 0 {
			if err := state.validateIndentAfterSpaceOnly(s.column); err != nil {
				invalidTk := token.Invalid(err.Error(), string(ctx.obuf), s.pos())
				s.progressColumn(ctx, 1)
				return ErrInvalidToken(invalidTk)
			}
			state.firstLineIndentColumn = s.column
			if col := state.lastDelimColumn(); col > 0 {
				s.lastDelimColumn = col
			}
		}
		ctx.addBufWithTab(c)
		s.progressColumn(ctx, 1)
	} else {
		if err := state.validateIndentAfterSpaceOnly(s.column); err != nil {
			invalidTk := token.Invalid(err.Error(), string(ctx.obuf), s.pos())
			s.progressColumn(ctx, 1)
			return ErrInvalidToken(invalidTk)
		}
		state.updateIndentColumn(s.column)
		if err := state.validateIndentColumn(); err != nil {
			invalidTk := token.Invalid(err.Error(), string(ctx.obuf), s.pos())
			s.progressColumn(ctx, 1)
			return ErrInvalidToken(invalidTk)
		}
		if col := state.lastDelimColumn(); col > 0 {
			s.lastDelimColumn = col
		}
		state.updateNewLineInFolded(ctx, s.column)
		ctx.addBufWithTab(c)
		s.progressColumn(ctx, 1)
	}
	return nil
}

// commentEndsMultiLine reports whether c, the first text of its line, is
// the "#" of a comment line that ends a block scalar. YAML reads a "#"
// left of the indent of the scalar as a comment, and one at the indent or
// right of it as text. A header without an indentation indicator does not
// set the indent before the first content line, so the method reports false
// there. The indent state then ends the scalar at a "#" at or left of the
// last delimiter, and any other "#" is text. niceyaml: upstream does not
// have this method.
func (s *Scanner) commentEndsMultiLine(ctx *Context, c rune) bool {
	return c == '#' && s.column < ctx.getMultiLineState().firstLineIndentColumn
}

// tabInIndent reports whether c is a tab that opens a line of a multi-line
// scalar inside the indent of that scalar. Such a tab stands where YAML
// expects an indentation space. niceyaml: upstream does not have this
// method.
func (s *Scanner) tabInIndent(state *MultiLineState, c rune) bool {
	if !s.isFirstCharAtLine || c != '\t' {
		return false
	}
	if state.isIndentColumn(s.column) {
		return true
	}
	// niceyaml: the content of a block scalar sits right of its parent.
	// So before the first content line sets the indent, a tab at or left
	// of the parent's column is inside the indent. Upstream reads such a
	// tab as content, so it reads "a:\n  b: |\n  \tfoo\n" as
	// {a: {b: "\tfoo\n"}}.
	return state.firstLineIndentColumn == 0 && s.column <= s.lastDelimColumn
}

func (s *Scanner) scanNewLine(ctx *Context, c rune) {
	if len(ctx.buf) > 0 && s.savedPos == nil {
		bufLen := len(ctx.bufferedSrc())
		s.savedPos = s.pos()
		s.savedPos.Column -= bufLen
		s.savedPos.Offset -= bufLen
	}

	// if the following case, origin buffer has unnecessary two spaces.
	// So, `removeRightSpaceFromOriginBuf` remove them, also fix column number too.
	// ---
	// a:[space][space]
	//   b: c
	// niceyaml: record the line break whose line ends with spaces or
	// tabs, so the settle pass can place them.
	if ctx.removeRightSpaceFromBuf() {
		s.drops = append(s.drops, s.sourcePos)
	}

	// There is no problem that we ignore CR which followed by LF and normalize it to LF, because of following YAML1.2 spec.
	// > Line breaks inside scalar content must be normalized by the YAML processor. Each such line break must be parsed into a single line feed character.
	// > Outside scalar content, YAML allows any line break to be used to terminate lines.
	// > -- https://yaml.org/spec/1.2/spec.html
	// niceyaml: the "\r" of a CRLF joins the origin after the token that
	// the line ending cuts, so one origin holds the whole CRLF.
	crlf := c == '\r' && ctx.nextChar() == '\n'
	if crlf {
		s.progress(ctx, 1)
		s.offset++
		c = '\n'
	}

	if ctx.isEOS() {
		s.addBufferedTokenIfExists(ctx)
	} else if s.isAnchor || s.isAlias {
		s.addBufferedTokenIfExists(ctx)
	}
	if crlf {
		ctx.addOriginBuf('\r')
	}
	if ctx.existsBuffer() && s.isFirstCharAtLine {
		if ctx.buf[len(ctx.buf)-1] == ' ' {
			ctx.buf[len(ctx.buf)-1] = '\n'
		} else {
			ctx.buf = append(ctx.buf, '\n')
		}
	} else {
		ctx.addBuf(' ')
	}
	ctx.addOriginBuf(c)
	s.progressLine(ctx)
	// niceyaml: a line break follows the tag that pendingTag returns. A
	// line break after a scalar of the buffer follows that scalar and not
	// the tag. So the tag still types the scalar when a ":" on a later line
	// makes it a key, as in "{? !t 1\n  : b}".
	if ctx.pendingTag() != nil && !ctx.existsBuffer() {
		ctx.tagEndedLine = true
	}
}

func (s *Scanner) isFlowMode() bool {
	if s.startedFlowSequenceNum > 0 {
		return true
	}
	if s.startedFlowMapNum > 0 {
		return true
	}
	return false
}

func (s *Scanner) scanFlowMapStart(ctx *Context) bool {
	if ctx.existsBuffer() && !s.isFlowMode() {
		return false
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('{')
	ctx.addToken(token.MappingStart(string(ctx.obuf), s.pos()))
	s.startedFlowMapNum++
	s.pushFlow(ctx, token.MappingStartType) // niceyaml: track the innermost flow collection.
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true
}

func (s *Scanner) scanFlowMapEnd(ctx *Context) bool {
	if s.startedFlowMapNum <= 0 {
		return false
	}

	s.addBufferedTokenIfExists(ctx)
	s.endFlowName() // niceyaml: a flow indicator ends a name.
	ctx.addOriginBuf('}')
	ctx.addToken(token.MappingEnd(string(ctx.obuf), s.pos()))
	s.startedFlowMapNum--
	s.popFlow() // niceyaml: track the innermost flow collection.
	s.progressColumn(ctx, 1)
	// niceyaml: the token takes the tabs after the bracket. Upstream adds
	// the token at the bracket, so such a tab opens the origin of the next
	// token. The scan of a ":" then refuses that tab as indentation.
	s.takeTabRun(ctx)
	ctx.clear()
	return true
}

func (s *Scanner) scanFlowArrayStart(ctx *Context) bool {
	if ctx.existsBuffer() && !s.isFlowMode() {
		return false
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('[')
	ctx.addToken(token.SequenceStart(string(ctx.obuf), s.pos()))
	s.startedFlowSequenceNum++
	s.pushFlow(ctx, token.SequenceStartType) // niceyaml: track the innermost flow collection.
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true
}

func (s *Scanner) scanFlowArrayEnd(ctx *Context) bool {
	if ctx.existsBuffer() && s.startedFlowSequenceNum <= 0 {
		return false
	}

	s.addBufferedTokenIfExists(ctx)
	s.endFlowName() // niceyaml: a flow indicator ends a name.
	ctx.addOriginBuf(']')
	ctx.addToken(token.SequenceEnd(string(ctx.obuf), s.pos()))
	s.startedFlowSequenceNum--
	s.popFlow() // niceyaml: track the innermost flow collection.
	s.progressColumn(ctx, 1)
	// niceyaml: the token takes the tabs after the bracket. Upstream adds
	// the token at the bracket, so such a tab opens the origin of the next
	// token. The scan of a ":" then refuses that tab as indentation.
	s.takeTabRun(ctx)
	ctx.clear()
	return true
}

func (s *Scanner) scanFlowEntry(ctx *Context, c rune) bool {
	if s.startedFlowSequenceNum <= 0 && s.startedFlowMapNum <= 0 {
		return false
	}

	s.addBufferedTokenIfExists(ctx)
	s.endFlowName() // niceyaml: a flow indicator ends a name.
	ctx.addOriginBuf(c)
	ctx.addToken(token.CollectEntry(string(ctx.obuf), s.pos()))
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true
}

func (s *Scanner) scanMapDelim(ctx *Context) (bool, error) {
	nc := ctx.nextChar()
	if s.isAnchor || s.isAlias {
		return false, nil
	}
	// niceyaml: a plain scalar that spans lines of a flow collection can
	// hold a ":" that a character other than a blank or a flow indicator
	// follows. The scalar keeps that ":" when the scalar is the value of a
	// key or stands in a flow sequence, as YAML keeps it. The scan of one
	// line keeps it there too. In a key of a flow mapping, that ":" ends
	// the key, as the scan of one line reads "{a b:c}".
	cut := ctx.folded() && s.refusesFoldedKey(ctx)
	if ctx.folded() && !endsPlain(nc) && (cut || s.innerFlow() == token.SequenceStartType) {
		return false, nil
	}
	// niceyaml: YAML takes an implicit key of a flow sequence on one line
	// only. So the scan keeps a ":" on a line below a quoted or alias
	// implicit key in a scalar, whatever character follows it. The parser
	// then refuses "['a'\n: b]" and "[&x a, *x\n: b]". The scan also keeps
	// in a scalar the ":" after a quoted implicit key that spans lines, as
	// in "['a\n b': c]". It does the same with the ":" after a quoted
	// implicit key below its tag or anchor, as in "[&x\n'a': b]". Upstream
	// reads such a ":" as an indicator before a blank, so it reads
	// "['a'\n: b]" as [{a: b}].
	if s.splitsImplicitKey(ctx) {
		return false, nil
	}
	// niceyaml: YAML refuses a plain scalar that spans lines as a key when
	// it is the value of a key or an implicit key in a flow sequence. There
	// a ":" cuts the scalar at the start of its last line. Any other ":"
	// after a scalar that spans lines ends the scalar, also before a flow
	// indicator in a flow sequence.
	//
	// niceyaml: outside a flow mapping, a scalar on one line keeps a ":"
	// that a character other than a blank or a line break follows, as
	// upstream reads it. A ":" before a "," or a "]" after the scalar of a
	// key of a flow sequence ends the scalar, as YAML ends it. The key can
	// be an explicit key or the implicit key of a single pair, as in
	// "[? a:]" and "[a:]". The ":" ends the scalar of an explicit key also
	// below a comment line between the "?" and the key or its tag or
	// anchor. The scan of a key on two lines and the scan inside a flow
	// mapping end the scalar there too.
	//
	// niceyaml: a ":" before a "," or a "]" after a quoted key or an alias
	// of a flow sequence is an indicator, as YAML reads it. So is such a
	// ":" after a flow collection that is an explicit key, as in
	// "[? {a: b}:]", after a comment after an explicit key, or after an
	// empty explicit key. A ":" after the "[" or a "," of a flow sequence
	// is the indicator of an empty implicit key, as in "[:]". A ":" right
	// after a quoted key, or after a flow collection that is an explicit
	// key, is an indicator whatever character follows it, as in "['a':b]"
	// and "[? {a: b}:c]".
	//
	// niceyaml: a ":" before a "," or a "]" after the plain value of a pair
	// in a flow sequence is an indicator too, as YAML reads it. YAML then
	// refuses the text, because the value of a pair cannot hold an implicit
	// key. The scan reports the value and the ":" as an invalid token that
	// names the pair. So the decode of "[a: b:]" fails, also when a flow
	// mapping holds the sequence. Upstream keeps the ":" in the value, so
	// it reads "[a: b:]" as [{a: "b:"}].
	//
	// niceyaml: the scan reports such a ":" also when the value is empty,
	// as in "[a: :]", because a plain value cannot start with it. Upstream
	// reads "[a: :]" as [{a: ":"}].
	if !ctx.folded() && s.endsSequenceValue(ctx, nc) {
		invalidTk := token.Invalid(pairValueKeyMessage, string(ctx.obuf), s.pos())
		invalidTk.Origin += ":"
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}
	if !ctx.folded() && s.startedFlowMapNum <= 0 && nc != ' ' && nc != '\t' && !s.isNewLineChar(nc) && !ctx.isNextEOS() &&
		!s.endsSequenceKey(ctx, nc) {
		return false, nil
	}
	if s.startedFlowMapNum > 0 && nc == '/' {
		// like http://
		return false, nil
	}
	if cut {
		s.cutFold(ctx)
	} else if s.startedFlowMapNum > 0 {
		// niceyaml: a plain scalar can keep a ":" that a character other
		// than a blank, a line break, or a flow indicator follows. It does
		// so when it is the value of a key or stands in a flow sequence, as
		// in "{a: 12:30}", "{a: !t b c:d}", and "{a: [b c:d]}". Such a ":"
		// also starts a plain scalar at the start of a key of a flow
		// mapping, after a "?", and after the properties of a key, as in
		// "{:b}".
		if !endsPlain(nc) && s.keepsColon(ctx) {
			return false, nil
		}
		if s.innerFlow() == token.MappingStartType && beforeProperties(ctx.tokens) == token.MappingValueType {
			// niceyaml: YAML ends the plain value of a key at any other
			// ":" and then refuses the text, because a "," must come
			// before the next key. The scan reports such a ":" as an
			// invalid token, so the decode fails whatever follows it, as
			// in "{a: b c: d, e: f}". A tag, an anchor, or a comment line
			// can stand in front of the value, as in
			// "{a: !t b c: d, e: f}". Upstream keeps every ":" of a value
			// without a tag or an anchor, so it reads "{a: b c: d}" as
			// {a: "b c: d"}. Upstream reads the ":" after a tag or an
			// anchor as an indicator. So its parser reads
			// "{a: !t b c: d, e: f}" as {a: {"b c": d}, e: f}.
			//
			// niceyaml: the scan leaves the value of a pair in a flow
			// sequence to the parser, also when a flow mapping holds the
			// sequence. So "{x: [a: c: d]}" fails with the error of
			// "[a: c: d]".
			invalidTk := token.Invalid(flowValueKeyMessage, string(ctx.obuf), s.pos())
			invalidTk.Origin += ":"
			s.progressColumn(ctx, 1)
			return false, ErrInvalidToken(invalidTk)
		}
	}
	// niceyaml: YAML takes the tags and anchors of an implicit key of a
	// flow sequence on the line of the key. A plain key below them cannot
	// be an implicit key, and YAML ends a plain scalar of a flow
	// collection at a ":" before a blank. So YAML refuses "[&x\na: b]",
	// and the scan reports the key and the ":" as an invalid token.
	// Upstream reads the text as [{a: b}].
	if !cut && s.splitsPlainKey(ctx) {
		invalidTk := token.Invalid(splitKeyMessage, string(ctx.obuf), s.pos())
		invalidTk.Origin += ":"
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	// niceyaml: YAML allows a tab as separation inside a flow collection,
	// where a tab never indents a line. Upstream refuses a key after such a
	// tab as a tab used as indentation, as in "{\tb: 2}".
	if !s.isFlowMode() && tabIndented(ctx.obuf) && !strings.HasPrefix(string(ctx.buf), "\t") {
		// niceyaml: the scan steps over the ":", so the origin holds it.
		invalidTk := token.Invalid("tab character cannot use as a map key directly", string(ctx.obuf), s.pos())
		invalidTk.Origin += ":"
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	// niceyaml: the scan cuts a quoted scalar, a tag, an anchor, an
	// alias, or a flow collection of a key into tokens before the ":".
	// When such a token opens the key, its origin holds the indent of the
	// line, and the origin buffer at the ":" does not. Upstream tests only
	// the origin buffer, so it reads "\t'b': 2" and "\t!t b: 2" as
	// {b: 2}, and it scans "\t[a]: 1" without an error. The invalid token
	// takes the tokens of the key and the ":", as for a plain key.
	// The walk runs only in block context. In a flow collection, the walk
	// of each nested flow key on one line, as in "[[[a]: 1]: 1]: 1",
	// covers the keys inside it, so the walks there take quadratic time.
	if !s.isFlowMode() {
		if head := s.keyHead(ctx); head < len(ctx.tokens) && tabIndented([]rune(ctx.tokens[head].Origin)) {
			var origin strings.Builder
			for _, tk := range ctx.tokens[head:] {
				origin.WriteString(tk.Origin)
			}
			origin.WriteString(string(ctx.obuf))
			origin.WriteString(":")
			invalidTk := token.Invalid("tab character cannot use as a map key directly", origin.String(), ctx.tokens[head].Position)
			ctx.tokens = ctx.tokens[:head]
			s.progressColumn(ctx, 1)
			return false, ErrInvalidToken(invalidTk)
		}
	}

	// mapping value
	// niceyaml: in block context, a tag on a line before this key belongs
	// to the mapping, so it does not type the key. In a flow mapping, the
	// tag belongs to the key, as in "{!t\n0x10: 1}". scanNewLine saves the
	// position of the scalar of the buffer at a line break after the
	// scalar. So a saved position shows that the scalar starts on an
	// earlier line than the ":". Such a scalar is not an implicit key on
	// the mapping of the tag, so the tag types it, as in
	// "? !t\n  1\n  : b".
	if ctx.tagEndedLine && s.savedPos == nil && !s.isFlowMode() {
		ctx.tagClosed = true
	}
	// niceyaml: the value of the key ends at the column of the first tag or
	// anchor in front of the key on its line, where the node of the key
	// starts. Upstream takes the column of the key's scalar. So it ends
	// the value of "&k a: b\n  c" and of "&k a: |\n  x" at the "a" and
	// refuses the line below it. The walk runs only for a key that starts
	// on the line of its ":". A key that starts on an earlier line spans
	// lines, and YAML refuses it as an implicit key, so it keeps the column
	// of its scalar, as upstream does.
	tk := s.bufferedToken(ctx)
	if tk != nil {
		s.lastDelimColumn = tk.Position.Column
		if tk.Position.Line == s.line {
			s.lastDelimColumn = propertiesColumn(ctx.tokens, tk.Position)
			// niceyaml: a plain scalar that is exactly "<<" is a merge key
			// when a ":" ends it on its line. Upstream decides at the first
			// "<", before it knows where the scalar ends, so it looks ahead
			// for a ":" before a space or a line break. So it reads the
			// string key "<<" in "{<<:{q: 1}}", at the end of the text in
			// "<<:", and beside a tab, as in "<<\t: *a" and "<<:\t*a". It
			// also cuts the "<<" of the longer keys "x<<: 1" and "<<:: 1"
			// and of the name in "&a<<: b" into a merge key.
			//
			// A tag other than "!" or "!!merge" makes the "<<" a string,
			// as in "!!str <<: x" and "!t <<: x". Upstream makes a merge
			// key of it. Its parser refuses a core scalar tag before that
			// key, and it merges after any other tag.
			//
			// A "<<" on a line above its ":", as in "{<<\n: {a: 1}}", is a
			// string key, as upstream reads it.
			if tk.Type == token.StringType && tk.Value == "<<" && !s.nonMergeTagged(ctx) {
				tk = token.MergeKey(tk.Origin, tk.Position)
			}
		}
		ctx.addToken(tk)
	} else if tk := ctx.lastToken(); tk != nil {
		// If the map key is quote, the buffer does not exist because it has already been cut into tokens.
		// Therefore, we need to check the last token.
		if tk.Indicator == token.QuotedScalarIndicator {
			s.lastDelimColumn = tk.Position.Column
			if tk.Position.Line == s.line {
				s.lastDelimColumn = propertiesColumn(ctx.tokens[:len(ctx.tokens)-1], tk.Position)
			}
		}
		// niceyaml: the ":" of an alias key, as in "*x : b", sets the column
		// of the "*". The ":" of an empty key with a tag or an anchor, as
		// in "!!str : b", sets the column of the first tag or anchor of the
		// key on its line. Upstream keeps the column of the last key or
		// indicator before the key. So the indentation indicator of
		// "a:\n  *x : |2\n     x\n" counts from the column of "a", and the
		// block reads "   x\n".
		if endsPropertiesOrAlias(ctx.tokens) && tk.Position.Line == s.line {
			s.lastDelimColumn = propertiesColumn(ctx.tokens, tk.Position)
		}
		// niceyaml: a ":" on the line of a "]" or "}" outside every flow
		// collection makes the collection a key, as in "[a]: b". The value
		// of the key ends at the column of the "[" or "{", or of the first
		// tag or anchor in front of it on its line, as after a scalar key.
		// Upstream keeps the column of the last key before the collection,
		// or 0 when no key stands before it. So it reads the value of
		// "[a]: b\nc: d" as "b c". A ":" on a later line takes the value of
		// an explicit key, as in "? [a]\n: b", and keeps its column.
		closesFlow := tk.Type == token.SequenceEndType || tk.Type == token.MappingEndType
		if closesFlow && s.closedFlowColumn > 0 && !s.isFlowMode() && tk.Position.Line == s.line {
			s.lastDelimColumn = s.closedFlowColumn
		}
		// niceyaml: a ":" right after a "-" or a "?" on its line is the
		// empty key of a compact mapping in the entry or the explicit key,
		// as in "- : b" and "? : b". YAML puts that mapping at the column
		// of the ":", so the value of the key ends there. Upstream keeps
		// the column of the "-" or the "?". So it reads the block of
		// "- : |2\n    x\n" as "  x\n". It also folds the next key of
		// "- : b\n  c: d\n" and of "? : b\n  c: d\n" into the value, as
		// "b c".
		indicator := tk.Type == token.SequenceEntryType || tk.Type == token.MappingKeyType
		if indicator && !s.isFlowMode() && tk.Position.Line == s.line {
			s.lastDelimColumn = s.column
		}
		// niceyaml: a ":" right after the ":" of an explicit key on its
		// line is the empty key of a compact mapping in the value of the
		// key, as in "? a\n: : b". A ":" whose last token ends on an
		// earlier line does not have a key on its line, as in "a: b\n: c"
		// and "? a\n: b". YAML puts the mapping of an empty key, or the
		// mapping of the explicit key, at the column of the ":", so the
		// value of the ":" ends there. Upstream keeps the column of the
		// last key or indicator before the ":", such as the "-" of "? - a",
		// the quote of "? 'k'", or the key "a" of "a: b". A block scalar
		// below the ":" then loses its content, and a plain value folds the
		// next key of the mapping, as in ": b\nc: d" and
		// "? a\n: : b\n  c: d".
		//
		// The text of a block scalar ends on an earlier line too. The token
		// of an empty text has the position of the ":", as in
		// "? - |-\n: |1\n   x\n", so tokenEndLine does not show that.
		if !s.isFlowMode() && (tk.Type == token.MappingValueType && tk.Position.Line == s.line ||
			tokenEndLine(tk) < s.line || endsBlockScalar(ctx.tokens)) {
			s.lastDelimColumn = s.column
		}
	} else if !s.isFlowMode() {
		// niceyaml: a ":" before every other token starts an empty key at
		// its column, as in ": b". Upstream takes the column 0, so it
		// folds the next key of ": b\nc: d" into the value, as "b c".
		s.lastDelimColumn = s.column
	}
	mv := token.MappingValue(s.pos())
	mv.Origin = string(ctx.obuf) + mv.Origin // niceyaml: keep the whitespace in front of the ":".
	ctx.addToken(mv)
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true, nil
}

func (s *Scanner) scanDocumentStart(ctx *Context) bool {
	if s.indentNum != 0 {
		return false
	}
	if s.column != 1 {
		return false
	}
	if ctx.repeatNum('-') != 3 {
		return false
	}
	if ctx.size > ctx.idx+3 {
		c := ctx.src[ctx.idx+3]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addToken(token.DocumentHeader(string(ctx.obuf)+"---", s.pos()))
	s.progressColumn(ctx, 3)
	ctx.clear()
	s.clearState()
	s.closeFlows() // niceyaml: close the flow collections that the document left open.
	return true
}

func (s *Scanner) scanDocumentEnd(ctx *Context) bool {
	if s.indentNum != 0 {
		return false
	}
	if s.column != 1 {
		return false
	}
	if ctx.repeatNum('.') != 3 {
		return false
	}
	// niceyaml: a "..." is a marker only before a blank, a line break, or the end of the input.
	if ctx.size > ctx.idx+3 {
		c := ctx.src[ctx.idx+3]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addToken(token.DocumentEnd(string(ctx.obuf)+"...", s.pos()))
	s.progressColumn(ctx, 3)
	ctx.clear()
	// niceyaml: the marker clears the indent state of the document, as
	// "---" does, and closes the flow collections that the document left
	// open. Upstream keeps the indent state outside a flow collection.
	// So a later line of a root scalar after "..." reads as an
	// indent-down when it starts at or left of the last indicator of the
	// document before.
	s.clearState()
	s.closeFlows()
	return true
}

// nonMergeTagged reports whether a tag that [mergeKeyTag] refuses types
// the key that the ":" at the scan position ends, as in "!t <<: x" and
// "!!str &x <<: x". In block context, the tag must stand on the line of the
// key. A tag on an earlier line belongs to the mapping of the key, as in
// "!t\n<<: *a".
// niceyaml: upstream does not have this method.
func (s *Scanner) nonMergeTagged(ctx *Context) bool {
	tag := ctx.pendingTag()
	if tag == nil || ctx.tagClosed || !s.isFlowMode() && tag.Position.Line != s.line {
		return false
	}
	return !mergeKeyTag(ctx, tag.Value)
}

// mergeKeyTag reports whether text, the text of a tag, leaves a "<<" key
// after it a merge key. Only the non-specific tag "!" and the merge tag
// do, as in yaml.v3. A tag that names "!!merge" through a %TAG handle, or
// the verbatim tag "!<tag:yaml.org,2002:merge>", counts as "!!merge". The
// tag "!!merge" counts only when the "!!" handle has its default prefix.
// Under a "%TAG !!" directive with another prefix, it names a tag of that
// prefix. Any other tag gives the key a type of its own, so the "<<" is a
// plain scalar.
// niceyaml: upstream does not have this function.
func mergeKeyTag(ctx *Context, text string) bool {
	if text == "!" {
		return true
	}
	if ctx.handles == nil {
		return CoreTag(text) == token.MergeTag
	}
	uri, ok := ctx.handles.Resolve(text)
	return ok && uri == coreTagPrefix+"merge"
}

func (s *Scanner) scanSequence(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	nc := ctx.nextChar()
	if nc != 0 && nc != ' ' && nc != '\t' && !s.isNewLineChar(nc) {
		return false, nil
	}

	// niceyaml: a tab inside a flow collection is separation, so only a
	// block sequence checks it. refuseMisreads refuses the "-" there.
	if !s.isFlowMode() && tabIndented(ctx.obuf) {
		// niceyaml: the scan steps over the "-", so the origin holds it.
		invalidTk := token.Invalid("tab character cannot use as a sequence delimiter", string(ctx.obuf), s.pos())
		invalidTk.Origin += "-"
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('-')
	tk := token.SequenceEntry(string(ctx.obuf), s.pos())
	s.lastDelimColumn = tk.Position.Column
	ctx.addToken(tk)
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true, nil
}

func (s *Scanner) scanMultiLineHeader(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	if err := s.scanMultiLineHeaderOption(ctx); err != nil {
		return false, err
	}
	s.progressLine(ctx)
	return true, nil
}

func (s *Scanner) validateMultiLineHeaderOption(opt string) error {
	if len(opt) == 0 {
		return nil
	}
	orgOpt := opt
	opt = strings.TrimPrefix(opt, "-")
	opt = strings.TrimPrefix(opt, "+")
	opt = strings.TrimSuffix(opt, "-")
	opt = strings.TrimSuffix(opt, "+")
	if len(opt) == 0 {
		return nil
	}
	if opt == "0" {
		return fmt.Errorf("invalid header option: %q", orgOpt)
	}
	i, err := strconv.ParseInt(opt, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid header option: %q", orgOpt)
	}
	if i > 9 {
		return fmt.Errorf("invalid header option: %q", orgOpt)
	}
	return nil
}

func (s *Scanner) scanMultiLineHeaderOption(ctx *Context) error {
	header := ctx.currentChar()
	// niceyaml: the check of the header indent reads the line and the
	// position of the header before the scan moves past it.
	pos := s.pos()
	misindented := s.headerAtNodeIndent(ctx)
	ctx.addOriginBuf(header)
	s.progress(ctx, 1) // skip '|' or '>' character

	var progress int
	var crlf bool
	var ended bool // niceyaml: whether a line ending closes the header.
	for idx, c := range ctx.src[ctx.idx:] {
		progress = idx
		ctx.addOriginBuf(c)
		if s.isNewLineChar(c) {
			nextIdx := ctx.idx + idx + 1
			if c == '\r' && nextIdx < len(ctx.src) && ctx.src[nextIdx] == '\n' {
				crlf = true
				continue // process \n in the next iteration
			}
			ended = true // niceyaml: a line ending closes the header.
			break
		}
	}
	endPos := ctx.idx + progress
	// niceyaml: a header that ends the input keeps its last rune.
	if !ended && ctx.idx < len(ctx.src) {
		endPos = len(ctx.src)
	}
	if crlf {
		// Exclude \r
		endPos = endPos - 1
	}
	value := strings.TrimRight(ctx.source(ctx.idx, endPos), " ")
	// niceyaml: a comment must follow white space. So a "#" right after the
	// indicator belongs to the option, and the option is invalid.
	commentValueIndex := -1
	for i := 1; i < len(value); i++ {
		if value[i] == '#' && (value[i-1] == ' ' || value[i-1] == '\t') {
			commentValueIndex = i
			break
		}
	}
	opt := value
	if commentValueIndex > 0 {
		opt = value[:commentValueIndex]
	}
	opt = strings.TrimRightFunc(opt, func(r rune) bool {
		return r == ' ' || r == '\t'
	})
	if len(opt) != 0 {
		if err := s.validateMultiLineHeaderOption(opt); err != nil {
			return s.invalidHeader(ctx, err.Error(), pos, progress, ended)
		}
	}
	// niceyaml: YAML indents a block scalar past the block node that holds
	// it, so a header at or left of the column of its key, "?", or "-" is
	// invalid. The invalid token holds the header line, and the lines below
	// it scan as ordinary tokens. Upstream refuses such a header only when
	// it sits in column 1 and an indent-down follows it. So it reads
	// "a:\n  b:\n  |\n   foo\n" as {a: {b: "foo\n"}} and "a:\n|\n foo\n" as
	// {a: "foo\n"}.
	if misindented {
		return s.invalidHeader(ctx, headerIndentMessage, pos, progress, ended)
	}
	// niceyaml: the check reads the tokens before the header token joins
	// them.
	opens := s.opensDocument(ctx)
	if s.column == 1 {
		s.lastDelimColumn = 1
		// niceyaml: YAML gives the root node the parent indent -1, so the
		// text of a root block scalar can start in column 1. A header in
		// column 1 that opens its document keeps the delimiter column 0,
		// so a line in column 1 below it reads as text and not as the end
		// of the block. Upstream refuses "|\nfoo\n" and
		// "a: 1\n...\n|\nfoo\n" with "could not find multi-line content".
		if opens {
			s.lastDelimColumn = 0
		}
	}
	// niceyaml: a header that opens its document outside a flow
	// collection, without a delimiter column, holds the root node of its
	// document. A header in a flow collection keeps the delimiter column
	// 0 too, but it is not a root node.
	root := s.lastDelimColumn == 0 && !s.isFlowMode() && opens

	commentIndex := strings.Index(string(ctx.obuf), "#")
	headerBuf := string(ctx.obuf)
	if commentIndex > 0 {
		headerBuf = headerBuf[:commentIndex]
	}
	switch header {
	case '|':
		ctx.addToken(token.Literal("|"+opt, headerBuf, s.pos()))
		ctx.setLiteral(s.lastDelimColumn, opt)
	case '>':
		ctx.addToken(token.Folded(">"+opt, headerBuf, s.pos()))
		ctx.setFolded(s.lastDelimColumn, opt)
	}
	if mstate := ctx.getMultiLineState(); mstate != nil {
		mstate.root = root
	}
	if commentIndex > 0 {
		comment := value[commentValueIndex+1:]
		s.offset += len(headerBuf)
		s.column += len(headerBuf)
		ctx.addToken(token.Comment(comment, string(ctx.obuf[len(headerBuf):]), s.pos()))
	}
	s.indentState = IndentStateKeep
	ctx.resetBuffer()
	s.progressColumn(ctx, progress)
	return nil
}

// invalidHeader returns the error of the block scalar header at pos with
// the message msg. The invalid token holds the header line. The scan moves
// past that line, so the next scan starts on the line below. Progress is
// the index of the last rune of the line after the header, and ended
// reports whether a line ending closes the line.
// niceyaml: upstream does not have this method.
func (s *Scanner) invalidHeader(ctx *Context, msg string, pos *token.Position, progress int, ended bool) error {
	invalidTk := token.Invalid(msg, string(ctx.obuf), pos)
	s.progressColumn(ctx, progress)
	switch {
	case ended:
		s.progressLine(ctx)
	case ctx.idx < len(ctx.src):
		s.progressColumn(ctx, 1)
	}
	return ErrInvalidToken(invalidTk)
}

// headerAtNodeIndent reports whether the block scalar header at the scan
// sits at or left of the column of the key, "?", or "-" that holds it. The
// node of the header starts at the first tag or anchor before it on its
// line. So the check reads the first column of the line that is not a
// space. YAML indents that column past the column of the key.
//
// A header that opens its document holds the root node, which YAML indents
// past the column -1. The check skips a header inside a flow collection,
// because [refuseMisreads] refuses it. A header after a ":", "?", "-", or
// "---" on its line sits right of that indicator. niceyaml: upstream does
// not have this method.
func (s *Scanner) headerAtNodeIndent(ctx *Context) bool {
	if s.isFlowMode() || s.lastDelimColumn <= 0 || s.opensDocument(ctx) {
		return false
	}
	if !onlyPropertiesOnLine(ctx.tokens, s.line) {
		return false
	}
	return ctx.lineSpaces()+1 <= s.lastDelimColumn
}

// onlyPropertiesOnLine reports whether each token at the end of tks that
// stands on the given line is a tag, an anchor, or the name of an anchor.
// niceyaml: upstream does not have this function.
func onlyPropertiesOnLine(tks token.Tokens, line int) bool {
	for i := len(tks) - 1; i >= 0 && tks[i].Position.Line == line; i-- {
		switch {
		case tks[i].Type == token.TagType, tks[i].Type == token.AnchorType:
		case i > 0 && tks[i-1].Type == token.AnchorType:
			// The name of an anchor follows its "&", whatever type the
			// lexer gives it.
			i--
		default:
			return false
		}
	}
	return true
}

// headerIndentMessage is the message of the invalid token of a block
// scalar header at or left of the column of the key, "?", or "-" that
// holds the scalar. niceyaml: upstream does not have this constant.
const headerIndentMessage = "a block scalar header must be indented past the block node that holds it"

func (s *Scanner) scanMapKey(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	nc := ctx.nextChar()
	// niceyaml: inside a flow collection, YAML refuses a "?" right before a
	// ",", a "]", or a "}". A key indicator needs white space or a line
	// break after it, and a plain scalar cannot start with a "?" that a
	// flow indicator follows. Upstream reads "[?]" and "{x: ?}" as ["?"]
	// and {x: "?"}.
	if s.isFlowMode() && (nc == ',' || nc == ']' || nc == '}') {
		invalidTk := token.Invalid(flowKeyMessage, string(ctx.obuf)+"?", s.pos())
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	// niceyaml: a "?" before a line break or the end of the input is a key
	// indicator too.
	if nc != ' ' && nc != '\t' && !keyAtLineEnd(nc) {
		return false, nil
	}

	// niceyaml: YAML refuses a tab that indents the "?" of a block explicit
	// key, also after a "-", a "?", or a ":" on its line. Upstream reads
	// "\t? a\n: 1" as {a: 1}. Inside a flow collection a tab before the "?"
	// is separation, so only a block key checks it.
	if !s.isFlowMode() && tabIndented(ctx.obuf) {
		invalidTk := token.Invalid("tab character cannot use as a map key directly", string(ctx.obuf), s.pos())
		invalidTk.Origin += "?"
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	tk := token.MappingKey(s.pos())
	tk.Origin = string(ctx.obuf) + tk.Origin // niceyaml: keep the whitespace in front of the "?".
	s.lastDelimColumn = tk.Position.Column
	ctx.addToken(tk)
	s.progressColumn(ctx, 1)
	ctx.clear()
	return true, nil
}

// keyAtLineEnd reports whether a "?" before the rune nc is the indicator
// of an explicit key because a line break or the end of the input follows
// it. A plain scalar starts with "?" only when a character that can
// continue the scalar follows it, and a line break cannot. So YAML reads
// "?\n" and "[?\n]" as {null: null} and [{null: null}]. Upstream reads the
// "?" as a plain scalar there, so it reads them as "?" and ["?"].
// niceyaml: upstream does not have this function.
func keyAtLineEnd(nc rune) bool {
	return nc == '\n' || nc == '\r' || nc == 0
}

// percentMessage is the message of the invalid token of a "%" that opens a
// plain scalar outside a flow collection. niceyaml: upstream does not have
// this constant.
const percentMessage = "a plain scalar cannot start with a \"%\""

// niceyaml: upstream returns only the bool.
func (s *Scanner) scanDirective(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}
	// niceyaml: a directive starts in the first column, and YAML does not
	// let a plain scalar start with a "%". So a "%" in any other column is
	// invalid. Upstream reads it as text on an indented line and as a
	// directive on any other line. So it reads "a:\n  b: %x" as {a: {b:
	// "%x"}}, and "a: %x\n---\nb: 1" as {a: null} and {b: 1}. In a flow
	// collection, refuseMisreads refuses the "%" of a directive, so the
	// scan reads each "%" there as one, also on an indented line. The
	// column of the scan does not count a tab, so the check reads the rune
	// before the "%".
	if !s.isFlowMode() && s.sourcePos > 0 && !s.isNewLineChar(s.source[s.sourcePos-1]) {
		invalidTk := token.Invalid(percentMessage, string(ctx.obuf)+"%", s.pos())
		s.progressColumn(ctx, 1)
		return false, ErrInvalidToken(invalidTk)
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('%')
	ctx.addToken(token.Directive(string(ctx.obuf), s.pos()))
	s.progressColumn(ctx, 1)
	ctx.clear()
	// niceyaml: YAML reads each word of a directive as a run of ns-char,
	// and spaces and tabs separate the words. So the scan of a directive
	// reads its whole line, and an indicator there is a rune of a word.
	// Upstream scans the words as content. So it refuses "%FOO |x",
	// "%FOO a 'x", and "%FOO @", and the block scalar of "%FOO |" takes
	// the directive on the next line. Upstream also reads "%YAML\t1.2" as
	// one word.
	//
	// niceyaml: a flow collection cannot hold a directive, so
	// refuseMisreads refuses a "%" there. The rest of its line scans as
	// content, so the "]" of "[%x]" closes the collection.
	if s.isFlowMode() {
		return true, nil
	}
	for ctx.next() {
		c := ctx.currentChar()
		if s.isNewLineChar(c) || (c == '#' && !ctx.existsBuffer()) {
			break
		}
		if c == ' ' || c == '\t' {
			s.addBufferedTokenIfExists(ctx)
		} else {
			ctx.addBuf(c)
		}
		ctx.addOriginBuf(c)
		s.progressColumn(ctx, 1)
	}
	s.addBufferedTokenIfExists(ctx)
	return true, nil
}

// refuseUnnamed returns the error of indicator, the "&" or the "*" at the
// position of the scan, when no character of a name follows it. It returns
// nil otherwise. YAML puts the name of an anchor or an alias right after
// the indicator, and the name does not hold a flow indicator. Upstream
// takes the next token as the name, so it reads "a: & 1\nb: 2" as {a:
// null, b: 2}. niceyaml: upstream does not have this function.
func (s *Scanner) refuseUnnamed(ctx *Context, indicator rune) error {
	nc := ctx.nextChar()
	if !ctx.isNextEOS() && nc != ' ' && nc != '\t' && !s.isNewLineChar(nc) && !strings.ContainsRune(flowIndicators, nc) {
		return nil
	}

	invalidTk := token.Invalid(namelessMessage, string(ctx.obuf)+string(indicator), s.pos())
	s.progressColumn(ctx, 1)
	return ErrInvalidToken(invalidTk)
}

// openName puts the rune after a "&" or a "*" in the buffer as the first
// rune of the name. The scans of the other constructs decline while the
// buffer holds text. So an indicator there, such as a quote, a "!", or a
// "|", belongs to the name. Upstream reads such an indicator as the start
// of another construct, so it reads "a: &!x 1" as the tag !x on 1.
// [Scanner.refuseUnnamed] refuses a "&" or a "*" without a name, so the
// scan stands at a rune of the name here. niceyaml: upstream does not have
// this function.
func (s *Scanner) openName(ctx *Context) {
	c := ctx.currentChar()
	ctx.addBuf(c)
	ctx.addOriginBuf(c)
	s.progressColumn(ctx, 1)
}

// niceyaml: upstream returns only the bool.
func (s *Scanner) scanAnchor(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	// niceyaml: an anchor needs a name.
	if err := s.refuseUnnamed(ctx, '&'); err != nil {
		return false, err
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('&')
	ctx.addToken(token.Anchor(string(ctx.obuf), s.pos()))
	s.progressColumn(ctx, 1)
	s.isAnchor = true
	ctx.clear()
	s.openName(ctx) // niceyaml: any indicator can open the name.
	return true, nil
}

// niceyaml: upstream returns only the bool.
func (s *Scanner) scanAlias(ctx *Context) (bool, error) {
	if ctx.existsBuffer() {
		return false, nil
	}

	// niceyaml: an alias needs a name.
	if err := s.refuseUnnamed(ctx, '*'); err != nil {
		return false, err
	}

	s.addBufferedTokenIfExists(ctx)
	ctx.addOriginBuf('*')
	ctx.addToken(token.Alias(string(ctx.obuf), s.pos()))
	s.progressColumn(ctx, 1)
	s.isAlias = true
	ctx.clear()
	s.openName(ctx) // niceyaml: any indicator can open the name.
	return true, nil
}

// continuesFlowPlain reports whether the line that the scan opens
// continues the plain scalar of the buffer inside a flow collection. YAML
// folds such a line into the plain scalar on the line above. The spaces
// that open the line must pass the indent of the block node that holds the
// collection. Upstream cuts the scalar at a line that starts at or left of
// the column of the last ":", "?", or "-" indicator. So it reads
// "{a: b\n c}" as two scalars, and "{a: b\n - c}" as a scalar, a "-"
// entry, and a scalar.
//
// Upstream reads a "-" that starts a line right of that column as a folded
// block scalar, which takes the rest of the text. So it reads
// "{a: b\n    - c}" as {a: "b - c}"} without the end of the mapping.
// niceyaml: upstream does not have this function.
func (s *Scanner) continuesFlowPlain(ctx *Context) bool {
	return s.isFlowMode() && ctx.existsBuffer() && !ctx.isMultiLine() &&
		ctx.lineSpaces() > s.flowIndent
}

// opensKeyOfTaggedMap reports whether the rune at the scan starts a later
// key of a tagged mapping. The first key of that mapping follows the tag
// on its line, so the later key is right of the tag, as the "?" is in
// "!!map a: 1\n      ? b". The buffer holds the plain value of the first
// key. The parser reads the later keys in line with the first key, but the
// value ends at the column of the tag.
//
// Without this check, the value takes the line of the later key as text.
// The text "!!map a: 1\n      ? b\n      : 2" then reads as
// {a: "1 ? b", null: 2}. A line in that column that does not start a key
// continues the value, as in "!!map a: x\n      y". niceyaml: upstream
// does not have this function.
func (s *Scanner) opensKeyOfTaggedMap(ctx *Context) bool {
	if s.isFlowMode() || ctx.isMultiLine() || !ctx.existsBuffer() {
		return false
	}
	key := taggedMapKey(ctx)
	return key > 0 && ctx.opensBlockKey() && s.column == originColumn(ctx.tokens, key)
}

// taggedMapKey returns the index of the first token of the block mapping
// key whose value is the next node after the tokens of ctx. It returns 0
// unless the tag of the mapping stands right before the key on its line.
// The key starts at its first tag or anchor after the tag of the mapping,
// so the key of "!!map &x a: 1" starts at the "&". The function returns 0
// for an empty key, because the tag is then a property of that key, as in
// "!!map &x : 1", and the later keys line up with the tag. It also returns
// 0 for a flow collection as the key, because the parser refuses such a key
// after the tag. niceyaml: upstream does not have this function.
func taggedMapKey(ctx *Context) int {
	tks := ctx.tokens[:propertiesStart(ctx.tokens)]
	for len(tks) > 0 && tks[len(tks)-1].Type == token.CommentType {
		tks = tks[:len(tks)-1]
	}
	colon := len(tks) - 1
	if colon < 2 || tks[colon].Type != token.MappingValueType {
		return 0
	}
	last := colon - 1
	if tks[last-1].Type == token.AnchorType {
		// The key is empty, so the tag and the anchor are its properties.
		return 0
	}
	for i := linePropertiesStart(tks[:last], tks[colon].Position.Line); i < last; i++ {
		if tks[i].Type == token.TagType && mappingTag(ctx, tks[i].Value) {
			return i + 1
		}
	}
	return 0
}

// originColumn returns the column where the text of tks[i] starts, counted
// over the origins of the tokens on its line. The position of a token after
// a tag or a tab on its line has a smaller column until [Tokenize] counts
// the positions again. niceyaml: upstream does not have this function.
func originColumn(tks token.Tokens, i int) int {
	origin := tks[i].Origin
	text := origin[:len(origin)-len(strings.TrimLeft(origin, " \t\r\n"))]
	column := 1
	for {
		if end := strings.LastIndexAny(text, "\r\n"); end >= 0 {
			return column + utf8.RuneCountInString(text[end+1:])
		}
		column += utf8.RuneCountInString(text)
		if i == 0 {
			return column
		}
		i--
		text = tks[i].Origin
	}
}

// mappingTag reports whether text, the text of a tag, names "!!map" or
// "!!set", the tags that the parser reads on a block mapping whose first
// key follows on their line. A verbatim tag and a tag with a %TAG handle
// count too. Under a "%TAG !!" directive with another prefix, "!!map" names
// a tag of that prefix, so it does not count. niceyaml: upstream does not
// have this function.
func mappingTag(ctx *Context, text string) bool {
	if ctx.handles == nil {
		tag := CoreTag(text)
		return tag == token.MappingTag || tag == token.SetTag
	}
	uri, ok := ctx.handles.Resolve(text)
	return ok && (uri == coreTagPrefix+"map" || uri == coreTagPrefix+"set")
}

// misindentedQuote returns the error of a quoted scalar at pos that the
// scan read through its closing quote. A line of the scalar does not pass
// the indent that [Scanner.quoteIndent] gives. The invalid token holds the
// whole scalar. The next scan starts right after the scalar, so the rune
// there does not open its line. niceyaml: upstream does not have this
// method.
func (s *Scanner) misindentedQuote(ctx *Context, pos *token.Position) error {
	s.isFirstCharAtLine = false
	msg := quoteIndentMessage
	if s.isFlowMode() {
		msg = flowIndentMessage
	}
	return ErrInvalidToken(token.Invalid(msg, string(ctx.obuf), pos))
}

// quoteIndentMessage is the message of the invalid token of a quoted
// scalar outside a flow collection. A line of that scalar does not pass
// the indent of the block node that holds the scalar. niceyaml: upstream
// does not have this constant.
const quoteIndentMessage = "a line of a quoted scalar must be indented past the block node that holds it"

// flowIndentMessage is the message of the invalid token of a line of a
// flow collection that does not pass the indent of the block node that
// holds the collection. niceyaml: upstream does not have this constant.
const flowIndentMessage = "a line of a flow collection must be indented past the block node that holds it"

// flowKeyMessage is the message of the invalid token of a "?" right before
// a ",", a "]", or a "}" inside a flow collection. niceyaml: upstream does
// not have this constant.
const flowKeyMessage = `a "?" in a flow collection cannot stand right before ",", "]", or "}"`

// commentSpaceMessage is the message of the invalid token of a "#" that a
// rune other than a space, a tab, or a line break precedes outside a plain
// scalar, as in "[a,#c]". niceyaml: upstream does not have this constant.
const commentSpaceMessage = "a comment must follow white space"

// namelessMessage is the message of the invalid token of a "&" or a "*"
// without a name, as in "a: & 1" and "[*]". niceyaml: upstream does not
// have this constant.
const namelessMessage = "an anchor or an alias needs a name"

// flowValueKeyMessage is the message of the invalid token of a ":" that
// ends a plain scalar in the value of a flow mapping entry, as in
// "{x: a: b, y: c}". niceyaml: upstream does not have this constant.
const flowValueKeyMessage = "a value of a flow mapping cannot hold an implicit key"

// pairValueKeyMessage is the message of the invalid token of a ":" before
// a "," or a "]" after the plain value of a pair in a flow sequence, as in
// "[a: b:]". niceyaml: upstream does not have this constant.
const pairValueKeyMessage = "a value of a pair in a flow sequence cannot hold an implicit key"

// splitKeyMessage is the message of the invalid token of a plain implicit
// key of a flow sequence on a line below its tag or anchor, as in
// "[&x\na: b]". niceyaml: upstream does not have this constant.
const splitKeyMessage = "an implicit key of a flow sequence cannot stand below its tag or anchor"

// leftOfFlowIndent reports whether the line that the scan opens at c
// stands inside a flow collection and does not pass the indent of the
// block node that holds the collection. YAML reads each line of the
// collection past that indent. So it refuses such a line, whichever token
// opens it. Upstream does not check that indent, so it reads "key: [a\n]"
// as {key: [a]}.
//
// A comment line and a blank line are not text of the collection. A "---"
// or "..." marker ends the document, so the check skips it, and the parser
// refuses the unclosed collection. A tab ends the spaces of the indent,
// because YAML does not indent with a tab. The rune after a quoted scalar
// that spans lines does not open its line, so the check skips it.
// [Scanner.leftOfQuoteIndent] checks the lines of such a scalar. niceyaml:
// upstream does not have this method.
func (s *Scanner) leftOfFlowIndent(ctx *Context, c rune) bool {
	if !s.isFlowMode() || c == '#' || ctx.lineSpaces() > s.flowIndent || !ctx.opensLine() {
		return false
	}
	return !s.atDocumentMarker(ctx)
}

// quoteIndent returns the indent that each line of a quoted scalar must
// pass, as a 0-based column. The scan opens that scalar after the tokens
// of ctx. YAML reads a quoted scalar inside a flow collection past the
// indent of the block node that holds the collection, which is the flow
// indent. It reads one outside a flow collection past the indent of the
// block node that holds the scalar, which [blockIndent] gives, as in
// "key: 'a\n b'". The indent is -1 for a scalar that is the root node of
// its document, so each of its lines passes it. Upstream does not check
// that indent, so it reads "key: 'a\nb'" as {key: "a b"}. niceyaml:
// upstream does not have this method.
func (s *Scanner) quoteIndent(ctx *Context) int {
	if s.isFlowMode() {
		return s.flowIndent
	}
	return blockIndent(ctx.tokens)
}

// leftOfQuoteIndent reports whether the rune of src at idx is text on a
// line of a quoted scalar that does not pass indent. [Scanner.quoteIndent]
// gives that indent for the scalar. A space, a tab, and a line break are
// not text of the line. A tab ends the spaces of the indent, because YAML
// does not indent with a tab. niceyaml: upstream does not have this
// method.
func (s *Scanner) leftOfQuoteIndent(src []rune, idx, indent int) bool {
	if src[idx] == ' ' || src[idx] == '\t' || s.isNewLineChar(src[idx]) {
		return false
	}
	head := idx
	for head > 0 && !s.isNewLineChar(src[head-1]) {
		head--
	}
	spaces := 0
	for src[head+spaces] == ' ' {
		spaces++
	}
	return spaces <= indent
}

// atDocumentMarker reports whether the scan stands at a "---" or "..."
// marker at the start of a line. niceyaml: upstream does not have this
// method.
func (s *Scanner) atDocumentMarker(ctx *Context) bool {
	if s.column != 1 {
		return false
	}
	if ctx.repeatNum('-') != 3 && ctx.repeatNum('.') != 3 {
		return false
	}
	if ctx.size > ctx.idx+3 {
		c := ctx.src[ctx.idx+3]
		return c == ' ' || c == '\t' || c == '\n' || c == '\r'
	}
	return true
}

// scanFlowIndent reports the rune c as an invalid token. The rune opens a
// line of a flow collection that does not pass the indent of the block
// node that holds the collection. A "]" or "}" there still closes its
// collection, as it does past the indent. So the scan reads the text after
// it outside the collection. niceyaml: upstream does not have this
// method.
func (s *Scanner) scanFlowIndent(ctx *Context, c rune) error {
	s.addBufferedTokenIfExists(ctx)
	invalidTk := token.Invalid(flowIndentMessage, string(ctx.obuf)+string(c), s.pos())
	switch {
	case c == ']' && s.startedFlowSequenceNum > 0:
		s.startedFlowSequenceNum--
		s.popFlow()
	case c == '}' && s.startedFlowMapNum > 0:
		s.startedFlowMapNum--
		s.popFlow()
	}
	s.progressColumn(ctx, 1)
	ctx.clear()
	return ErrInvalidToken(invalidTk)
}

// pushFlow adds a flow collection of the type typ to the flows of the
// scan. It records whether the collection is the node of an explicit
// key, and the line where the collection starts when it starts an entry
// of a flow sequence. For the outermost flow collection, it also sets the
// indent that the lines of the collection must pass and the column where
// the node of the collection starts. niceyaml: upstream does not have
// this method.
func (s *Scanner) pushFlow(ctx *Context, typ token.Type) {
	// The last token is the "[" or "{" of the collection.
	before := ctx.tokens[:max(len(ctx.tokens)-1, 0)]
	if len(s.flows) == 0 {
		s.flowIndent = blockIndent(before)
		s.flowColumn = propertiesColumn(before, ctx.tokens[len(ctx.tokens)-1].Position)
	}
	line := 0
	if n := len(s.flows); n > 0 && s.flows[n-1] == token.SequenceStartType {
		switch beforeProperties(before) {
		case token.SequenceStartType, token.CollectEntryType:
			line = ctx.tokens[len(ctx.tokens)-1].Position.Line
			if start := propertiesStart(before); start < len(before) {
				line = before[start].Position.Line
			}
		}
	}
	s.flows = append(s.flows, typ)
	s.flowKeys = append(s.flowKeys, keyBefore(before))
	s.flowEntryLines = append(s.flowEntryLines, line)
}

// blockIndent returns the indent of the block node that holds a flow
// collection or a quoted scalar after the tokens tks, as a 0-based column.
// That indent is the column of the "-" or "?" in front of the node, or of
// the first token of the key in front of its ":". It is -1 when the node
// is the root node of its document. niceyaml: upstream does not have this
// function.
func blockIndent(tks token.Tokens) int {
	i := len(tks) - 1
	for ; i >= 0; i-- {
		switch tks[i].Type {
		case token.TagType, token.AnchorType, token.CommentType:
			continue
		}
		// The name of an anchor follows its "&".
		if i > 0 && tks[i-1].Type == token.AnchorType {
			i--
			continue
		}
		break
	}
	if i < 0 {
		return -1
	}
	tk := tks[i]
	switch tk.Type {
	case token.SequenceEntryType, token.MappingKeyType:
		return tk.Position.Column - 1
	case token.MappingValueType:
		return keyColumn(tks[:i], tk.Position) - 1
	}
	return -1
}

// keyColumn returns the column of the first token of the implicit key that
// the tokens tks end with, in front of a ":" at pos. That key sits on the
// line of its ":". It is one scalar or one flow collection, after any tag,
// anchor, or alias. A key without content starts at its tag or anchor, as
// in "!t : [a,\n b]". KeyColumn returns the column of the ":" when tks do
// not end with a key on that line. The walk steps back over only the
// tokens of the key, so the walks over a line of many keys take linear
// time.
// niceyaml: upstream does not have this function.
func keyColumn(tks token.Tokens, pos *token.Position) int {
	col := pos.Column
	i := len(tks) - 1
	on := func(i int) bool { return i >= 0 && tks[i].Position.Line == pos.Line }
	if !on(i) {
		return col
	}
	switch tks[i].Type {
	case token.SequenceEndType, token.MappingEndType:
		// Step back to the "[" or "{" that opens the collection.
		depth := 0
		for ; on(i); i-- {
			switch tks[i].Type {
			case token.SequenceEndType, token.MappingEndType:
				depth++
			case token.SequenceStartType, token.MappingStartType:
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if !on(i) {
			return col
		}
	case token.SequenceEntryType, token.MappingKeyType, token.MappingValueType,
		token.CollectEntryType, token.SequenceStartType, token.MappingStartType,
		token.AnchorType, token.AliasType:
		return col
	}
	return propertiesColumn(tks[:i], tks[i].Position)
}

// tokenEndLine returns the line where tk ends. A plain or quoted scalar
// can span lines below its position. The origin of a token also holds the
// whitespace around it, such as the line break after a line of a block
// scalar. Those line breaks do not count.
// niceyaml: upstream does not have this function.
func tokenEndLine(tk *token.Token) int {
	origin := strings.TrimSpace(tk.Origin)
	return tk.Position.Line + strings.Count(origin, "\n") + strings.Count(origin, "\r") - strings.Count(origin, "\r\n")
}

// endsBlockScalar reports whether tks end with the text of a literal or
// folded block. The text follows the header of the block, or the comment
// on the line of the header.
// niceyaml: upstream does not have this function.
func endsBlockScalar(tks token.Tokens) bool {
	i := len(tks) - 1
	if i < 1 || tks[i].Type != token.StringType {
		return false
	}
	i--
	if i > 0 && tks[i].Type == token.CommentType {
		i--
	}
	return tks[i].Type == token.LiteralType || tks[i].Type == token.FoldedType
}

// propertiesColumn returns the column where the node of a key at pos
// starts. That is the column of the first token that
// [linePropertiesStart] finds on the line of pos, or the column of pos
// when it finds none.
// niceyaml: upstream does not have this function.
func propertiesColumn(tks token.Tokens, pos *token.Position) int {
	if i := linePropertiesStart(tks, pos.Line); i < len(tks) {
		return tks[i].Position.Column
	}
	return pos.Column
}

// linePropertiesStart returns the index of the first of the tags and
// anchors at the end of tks that stand on the given line, or len(tks)
// when none stands there. The "*" of an alias key counts too. The name of
// an anchor or an alias follows its "&" or "*", whatever type the lexer
// gives it, as for "&1" and "&~". Any other token ends the walk, such as
// a "-", a "?", a "[", or a ",". So does a token of an earlier line,
// because properties on a line above the key belong to the node that
// holds the key. niceyaml: upstream does not have this function.
func linePropertiesStart(tks token.Tokens, line int) int {
	start := len(tks)
	for i := len(tks) - 1; i >= 0 && tks[i].Position.Line == line; i-- {
		switch {
		case tks[i].Type == token.TagType, tks[i].Type == token.AnchorType, tks[i].Type == token.AliasType:
		case i > 0 && (tks[i-1].Type == token.AnchorType || tks[i-1].Type == token.AliasType):
			// The name of an anchor or an alias follows its "&" or "*".
			i--
		default:
			return start
		}
		start = i
	}
	return start
}

// keyHead returns the index of the first token of ctx.tokens that a block
// mapping key holds on the line of its ":". The key can open with a tag,
// an anchor, an alias, a quoted scalar, or a flow collection. The scan
// cuts each of them into tokens before the ":". The function returns
// len(ctx.tokens) when that line does not hold a token of the key. Then
// the buffer holds the key, or the key opens on an earlier line, as in the
// explicit key "? \t\"b\"\n: 1" and the flow key "[a,\nb]: 1".
// niceyaml: upstream does not have this function.
func (s *Scanner) keyHead(ctx *Context) int {
	tks := ctx.tokens
	n := len(tks)
	switch {
	case ctx.existsBuffer():
		return linePropertiesStart(tks, s.line)
	case n == 0 || tks[n-1].Position.Line != s.line:
		return n
	case tks[n-1].Indicator == token.QuotedScalarIndicator:
		return linePropertiesStart(tks[:n-1], s.line)
	case tks[n-1].Type == token.SequenceEndType, tks[n-1].Type == token.MappingEndType:
		start := flowCollectionStart(tks, s.line)
		if start == n {
			return n
		}
		return linePropertiesStart(tks[:start], s.line)
	}
	return linePropertiesStart(tks, s.line)
}

// flowCollectionStart returns the index of the "[" or "{" that opens the
// flow collection whose "]" or "}" ends tks. The walk covers only the
// given line, so it returns len(tks) when that "[" or "{" stands on an
// earlier line or does not exist. niceyaml: upstream does not have this
// function.
func flowCollectionStart(tks token.Tokens, line int) int {
	depth := 0
	for i := len(tks) - 1; i >= 0 && tks[i].Position.Line == line; i-- {
		switch tks[i].Type {
		case token.SequenceEndType, token.MappingEndType:
			depth++
		case token.SequenceStartType, token.MappingStartType:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(tks)
}

// endsPropertiesOrAlias reports whether tks end with a tag, with the name
// of an anchor, or with the name of an alias. niceyaml: upstream does not
// have this function.
func endsPropertiesOrAlias(tks token.Tokens) bool {
	n := len(tks)
	switch {
	case n == 0:
		return false
	case tks[n-1].Type == token.TagType:
		return true
	case n > 1:
		// The name of an anchor or an alias follows its "&" or "*".
		return tks[n-2].Type == token.AnchorType || tks[n-2].Type == token.AliasType
	}
	return false
}

// endsPlain reports whether a ":" that nc follows ends a plain scalar
// inside a flow collection. A space, a tab, a line break, a flow
// indicator, or the end of the text does. niceyaml: upstream does not have
// this function.
func endsPlain(nc rune) bool {
	switch nc {
	case 0, ' ', '\t', '\n', '\r', ',', '[', ']', '{', '}':
		return true
	}
	return false
}

// keepsColon reports whether a plain scalar of one line inside a flow
// mapping keeps a ":" that an ns-plain-safe character follows. YAML keeps
// that ":" in every plain scalar of a flow collection. The scan keeps it
// in the value of a key, past any comment, tag, or anchor, as in
// "{a: !t b c:d}". It also keeps it in a scalar that stands in a flow
// sequence, as in "{a: [b c:d]}" and "{a: [? b c:d]}". There the ":" can
// also start the scalar, as in "{a: [:b]}".
//
// The ":" also starts the scalar at the start of a key of a flow mapping,
// as in "{:b}". There it can follow a "?" or the properties of the key, as
// in "{? :b}" and "{&x :b}". Any later ":" in a key of a flow mapping ends
// the key, as the scan reads "{a b:c}". After a quoted scalar or a flow
// collection, the ":" is an indicator, as YAML reads "{a: ["b":c]}".
// niceyaml: upstream does not have this function.
func (s *Scanner) keepsColon(ctx *Context) bool {
	switch beforeProperties(ctx.tokens) {
	case token.MappingValueType:
		return true
	case token.SequenceStartType, token.MappingStartType, token.CollectEntryType, token.MappingKeyType:
		return s.innerFlow() == token.SequenceStartType || !ctx.existsBuffer()
	}
	return false
}

// refusesFoldedKey reports whether YAML refuses the plain scalar of the
// buffer, which spans lines, as the key of a ":". YAML takes a key on
// more than one line only after a "?" or inside a flow mapping. So it
// refuses the value of a key, past any comment, tag, or anchor, as in
// "{a: b\n c: d}" and "{a: # c\n b\n c: d}". It also refuses an
// implicit key inside a flow sequence, as in "{x: [a\n b: c]}". YAML
// ends the value at the ":" of the key, so a "," must come between the
// two entries. niceyaml: upstream does not have this function.
func (s *Scanner) refusesFoldedKey(ctx *Context) bool {
	switch beforeProperties(ctx.tokens) {
	case token.MappingValueType:
		return true
	case token.MappingKeyType:
		return false
	}
	return s.innerFlow() == token.SequenceStartType
}

// endsSequenceKey reports whether a ":" that nc follows is the indicator
// of the value of a key in a flow sequence, as in "[a:]", "[? a:]", and
// "['a':, b]". YAML reads a ":" before a "," or a "]" of a flow collection
// as an indicator, so the ":" ends the plain scalar of the buffer. The
// key is an explicit key, which [Scanner.endsExplicitKey] finds, or the
// implicit key of a single pair, which [endsImplicitKey] finds. Before any
// other character, only a JSON-like key makes the ":" an indicator, which
// [Scanner.endsJSONKey] finds. niceyaml: upstream does not have this
// method.
func (s *Scanner) endsSequenceKey(ctx *Context, nc rune) bool {
	if s.innerFlow() != token.SequenceStartType {
		return false
	}
	if nc != ',' && nc != ']' {
		return s.endsJSONKey(ctx)
	}
	return s.endsExplicitKey(ctx) || endsImplicitKey(ctx) || s.endsCollectionKey(ctx)
}

// endsJSONKey reports whether the ":" that the scan has reached follows a
// JSON-like key in a flow sequence. YAML reads a ":" right after such a
// key as an indicator whatever character follows it, so the value can
// start right after the ":", as in "['a':b]" and "[? 'a':b]". The key is
// a quoted scalar that is an explicit key or the implicit key of a single
// pair, or a flow collection that is an explicit key, as in "[? [a]:b]".
// A comment line can stand between an explicit key and the ":", and a tag
// or an anchor can stand in front of the key. niceyaml: upstream does not
// have this method.
func (s *Scanner) endsJSONKey(ctx *Context) bool {
	if ctx.existsBuffer() {
		return false
	}
	tks := ctx.tokens
	n := len(tks)
	for n > 0 && tks[n-1].Type == token.CommentType {
		n--
	}
	if n == 0 {
		return false
	}
	switch tks[n-1].Type {
	case token.SingleQuoteType, token.DoubleQuoteType:
		return s.endsExplicitKey(ctx) || endsImplicitKey(ctx)
	case token.MappingEndType, token.SequenceEndType:
		return s.endsExplicitKey(ctx) || s.endsCollectionKey(ctx)
	}
	return false
}

// endsCollectionKey reports whether the ":" that the scan has reached
// follows a flow collection that is an implicit key. That key belongs to a
// single pair in a flow sequence, as in "[[a]:]" and "[x, {a: b}:c]". The
// "[" or a "," of the sequence comes before the collection and its tags
// and anchors. YAML takes an implicit key on one line only. So the
// properties, the collection, and the ":" must stand on one line, and a
// comment must not stand between the collection and the ":". niceyaml:
// upstream does not have this method.
func (s *Scanner) endsCollectionKey(ctx *Context) bool {
	tks := ctx.tokens
	n := len(tks)
	if ctx.existsBuffer() || n == 0 || s.closedEntryLine == 0 {
		return false
	}
	if end := tks[n-1]; end.Type == token.MappingEndType || end.Type == token.SequenceEndType {
		return end.Position.Line == s.closedEntryLine && !strings.ContainsAny(string(ctx.obuf), "\r\n")
	}
	return false
}

// endsSequenceValue reports whether a ":" that nc follows ends the value
// of a pair in a flow sequence. The value is the plain scalar of the
// buffer, and the buffer can be empty. The pair can have an explicit or an
// implicit key, as in "[a: b:]", "[? a: b:]", and "[a: !t b:, c]". YAML
// reads a ":" before a "," or a "]" of a flow collection as an indicator,
// so the ":" makes the value an implicit key. A plain value cannot start
// with such a ":", so it also ends an empty value, as in "[a: :]". A
// comment, a tag, or an anchor can stand between the ":" of the pair and
// the value. niceyaml: upstream does not have this method.
func (s *Scanner) endsSequenceValue(ctx *Context, nc rune) bool {
	if (nc != ',' && nc != ']') || s.innerFlow() != token.SequenceStartType {
		return false
	}
	return beforeProperties(ctx.tokens) == token.MappingValueType
}

// endsExplicitKey reports whether the ":" that the scan has reached
// follows the node of an explicit key indicator in a flow sequence, as in
// "[? a:]", "[? 'a' :]", and "[? {a: b}:]". The ":" ends the plain scalar
// of the buffer, also when a comment line stands between the "?" and the
// key or its tag or anchor. When the buffer is empty, the ":" stands on
// its own. The key is then a quoted scalar, an alias, a flow collection, a
// plain scalar that a comment ends, or an empty node. niceyaml: upstream
// does not have this method.
func (s *Scanner) endsExplicitKey(ctx *Context) bool {
	tks := ctx.tokens
	// A comment line can stand between the "?" and the key. A comment also
	// ends the plain scalar of a key on the line of the comment, so that
	// scalar is a token here.
	n := len(tks)
	for n > 0 && tks[n-1].Type == token.CommentType {
		n--
	}
	if ctx.existsBuffer() {
		return keyBefore(tks[:n])
	}
	commented := n < len(tks)
	switch {
	case n == 0:
	case tks[n-1].Type == token.SingleQuoteType || tks[n-1].Type == token.DoubleQuoteType:
		n--
	case n > 1 && tks[n-2].Type == token.AliasType:
		// The name of an alias follows its "*".
		n -= 2
	case tks[n-1].Type == token.MappingEndType || tks[n-1].Type == token.SequenceEndType:
		// The "]" or "}" closed the collection that the scan closed last,
		// and the scan of its "[" or "{" looked for the "?".
		return s.closedKey
	case commented && plainScalar(tks[n-1].Type) && (n == 1 || tks[n-2].Type != token.AnchorType):
		// The scalar is the key. KeyBefore steps over the name of an
		// anchor.
		n--
	}
	return keyBefore(tks[:n])
}

// endsImplicitKey reports whether the ":" that the scan has reached
// follows the implicit key of a single pair in a flow sequence, as in
// "[a:]", "[x, &y a b:]", and "[*a :]". The key is the plain scalar of
// the buffer, or a quoted scalar or an alias when the buffer is empty.
// The "[" or a "," comes before the key and its tag or anchor. YAML
// takes an implicit key on one line only, so a comment after the key
// leaves the ":" in a scalar of its own, as upstream reads it. The key
// can also be empty, as in "[:]" and "[a, :]". There the "[" or the ","
// comes right before the ":", or before the comment lines above it.
// niceyaml: upstream does not have this function.
func endsImplicitKey(ctx *Context) bool {
	tks := ctx.tokens
	n := len(tks)
	if !ctx.existsBuffer() {
		switch {
		case n > 0 && (tks[n-1].Type == token.SingleQuoteType || tks[n-1].Type == token.DoubleQuoteType):
			n--
		case n > 1 && tks[n-2].Type == token.AliasType:
			// The name of an alias follows its "*".
			n -= 2
		default:
			return endsEmptyKey(tks)
		}
	}
	switch beforeProperties(tks[:n]) {
	case token.SequenceStartType, token.CollectEntryType:
		return true
	}
	return false
}

// endsEmptyKey reports whether the ":" that the scan has reached, with an
// empty buffer, follows an empty implicit key of a flow sequence, as in
// "[:]" and "[a, :]". A comment line can stand between the "[" or the ","
// and the ":". A tag or an anchor there gives the key a node, so the scan
// keeps the ":" in a scalar, as upstream does. niceyaml: upstream does not
// have this function.
func endsEmptyKey(tks token.Tokens) bool {
	n := len(tks)
	for n > 0 && tks[n-1].Type == token.CommentType {
		n--
	}
	return n > 0 && (tks[n-1].Type == token.SequenceStartType || tks[n-1].Type == token.CollectEntryType)
}

// splitsImplicitKey reports whether the quoted or alias implicit key of a
// pair in a flow sequence, its properties, and the ":" that the scan has
// reached fail to stand on one line. The key can span lines, as in
// "['a\n b': c]". The ":" can stand below the key, as in "['a'\n: b]",
// "[x, 'a' # c\n:]", and "[&x a, *x\n: b]". A tag or an anchor can stand
// above the key, as in "[&x\n'a': b]".
//
// YAML takes such a key on one line only, so the ":" cannot be its
// indicator. A comment after the key ends the line of the key. A comment
// between a property and the key ends the line of the property. The ":"
// after a quoted or alias explicit key can stand on a line of its own, as
// in "[? 'a'\n: b]" and "[? *x\n: b]". niceyaml: upstream does not have
// this method.
func (s *Scanner) splitsImplicitKey(ctx *Context) bool {
	if ctx.existsBuffer() || s.innerFlow() != token.SequenceStartType {
		return false
	}
	tks := ctx.tokens
	n := len(tks)
	for n > 0 && tks[n-1].Type == token.CommentType {
		n--
	}
	var key int
	switch {
	case n > 0 && (tks[n-1].Type == token.SingleQuoteType || tks[n-1].Type == token.DoubleQuoteType):
		key = n - 1
	case n > 1 && tks[n-2].Type == token.AliasType:
		// The name of an alias follows its "*".
		key = n - 2
	default:
		return false
	}
	switch beforeProperties(tks[:key]) {
	case token.SequenceStartType, token.CollectEntryType:
		var origin strings.Builder
		for _, tk := range tks[propertiesStart(tks[:key]):n] {
			origin.WriteString(tk.Origin)
		}
		return n < len(tks) || !oneLine(origin.String(), string(ctx.obuf))
	}
	return false
}

// splitsPlainKey reports whether the plain implicit key of a pair in a
// flow sequence stands on a line below its tag or anchor, as in
// "[&x\na: b]". The key is the plain scalar of the buffer, which stands on
// one line. A comment between a property and the key ends the line of the
// property, as in "[&x # c\na: b]". Properties on a line below the "[" or
// a "," stand on the line of the key, as in "[\n&x a: b]". The plain key
// of an explicit key can stand below its properties, as in "[? &x\na: b]".
// niceyaml: upstream does not have this method.
func (s *Scanner) splitsPlainKey(ctx *Context) bool {
	if !ctx.existsBuffer() || ctx.folded() || s.innerFlow() != token.SequenceStartType {
		return false
	}
	tks := ctx.tokens
	switch beforeProperties(tks) {
	case token.SequenceStartType, token.CollectEntryType:
	default:
		return false
	}
	start := propertiesStart(tks)
	if start == len(tks) {
		return false
	}
	var origin strings.Builder
	for _, tk := range tks[start:] {
		origin.WriteString(tk.Origin)
	}
	// The origin buffer opens with the blanks and line breaks in front of
	// the key.
	obuf := string(ctx.obuf)
	origin.WriteString(obuf[:len(obuf)-len(strings.TrimLeft(obuf, " \t\r\n"))])
	return strings.ContainsAny(strings.TrimLeft(origin.String(), " \t\r\n"), "\r\n")
}

// propertiesStart returns the index of the first tag or anchor of the
// properties at the end of tks, or len(tks) when tks does not end with
// one. The comments between the properties count as part of them, but a
// comment before the first property does not.
// niceyaml: upstream does not have this function.
func propertiesStart(tks token.Tokens) int {
	start := len(tks)
	for i := len(tks) - 1; i >= 0; i-- {
		switch tks[i].Type {
		case token.CommentType:
			continue
		case token.TagType:
			start = i
			continue
		case token.MappingValueType, token.MappingKeyType:
		default:
			// The name of an anchor follows its "&".
			if i > 0 && tks[i-1].Type == token.AnchorType {
				i--
				start = i
				continue
			}
		}
		return start
	}
	return start
}

// oneLine reports whether a quoted or alias key and the ":" after it
// stand on one line. The origin holds the key and the tags and anchors in
// front of it, and it can open with the line breaks above them. The space
// holds the blanks between the key and the ":".
// niceyaml: upstream does not have this function.
func oneLine(origin, space string) bool {
	origin = strings.TrimLeft(origin, " \t\r\n")
	return !strings.ContainsAny(origin, "\r\n") && !strings.ContainsAny(space, "\r\n")
}

// keyBefore reports whether a "?" is the last token of tks before the
// comments, tags, and anchors at the end of tks. niceyaml: upstream does
// not have this function.
func keyBefore(tks token.Tokens) bool {
	for {
		n := len(tks)
		for n > 0 && tks[n-1].Type == token.CommentType {
			n--
		}
		tks = tks[:n]
		switch {
		case n == 0:
			return false
		case tks[n-1].Type == token.TagType:
			tks = tks[:n-1]
		case n > 1 && tks[n-2].Type == token.AnchorType:
			// The name of an anchor follows its "&".
			tks = tks[:n-2]
		default:
			return tks[n-1].Type == token.MappingKeyType
		}
	}
}

// plainScalar reports whether t is the type of a plain scalar. niceyaml:
// upstream does not have this function.
func plainScalar(t token.Type) bool {
	switch t {
	case token.StringType, token.NullType, token.BoolType, token.IntegerType,
		token.BinaryIntegerType, token.OctetIntegerType, token.HexIntegerType,
		token.FloatType, token.InfinityType, token.NanType:
		return true
	default:
		return false
	}
}

// beforeProperties returns the type of the last token of tks before the
// comments, tags, and anchors at the end of tks. It returns
// [token.UnknownType] when tks does not hold any other token. A comment
// line can stand between a ":" or "?" and the node that it opens.
// niceyaml: upstream does not have this function.
func beforeProperties(tks token.Tokens) token.Type {
	for i := len(tks) - 1; i >= 0; i-- {
		switch tks[i].Type {
		case token.TagType, token.CommentType:
			continue
		case token.MappingValueType, token.MappingKeyType:
		default:
			// The name of an anchor follows its "&". The lexer types a
			// name such as 1 or true as a number or a boolean.
			if i > 0 && tks[i-1].Type == token.AnchorType {
				i--
				continue
			}
		}
		return tks[i].Type
	}
	return token.UnknownType
}

// innerFlow returns the type of the "[" or "{" of the innermost flow
// collection that holds the scan, or [token.UnknownType] when the scan
// stands in none. niceyaml: upstream does not have this function.
func (s *Scanner) innerFlow() token.Type {
	switch {
	case s.startedFlowMapNum <= 0 && s.startedFlowSequenceNum > 0:
		return token.SequenceStartType
	case s.startedFlowSequenceNum <= 0 && s.startedFlowMapNum > 0:
		return token.MappingStartType
	case len(s.flows) == 0:
		return token.UnknownType
	}
	return s.flows[len(s.flows)-1]
}

// cutFold cuts the plain scalar of the buffer at the start of the last
// line that [Context.markFold] marked in it. The buffer keeps the text
// from the start of that line. The line of the scalar above the folded
// lines becomes a token, and the folded lines above the cut line become
// one more token. A "-" or "?" and a blank that open the cut line become
// an indicator token, as upstream reads them at a line that it cuts.
//
// The go-yaml parser then refuses the key on the cut line in a flow
// mapping and after a "-", as YAML does. After a single pair in a flow
// sequence, the parser reads a key right below the value as one more pair
// of the mapping of the single pair. So it reads "[a: b\n ? c: d]" and
// "[a: b\n c: d]" as [{a: b, c: d}]. It refuses a key below a value of
// more than one line, as in "[a: b\n c\n d: e]", because the value then
// becomes two tokens. niceyaml: upstream does not have this function.
func (s *Scanner) cutFold(ctx *Context) {
	pos := s.savedPos
	if pos == nil {
		pos = s.pos()
	}
	s.savedPos = nil
	addCut(ctx, ctx.buf[:ctx.headBuf], ctx.obuf[:ctx.headObuf], pos)
	if ctx.headObuf < ctx.foldObuf {
		addCut(ctx, ctx.buf[ctx.headBuf:ctx.foldBuf], ctx.obuf[ctx.headObuf:ctx.foldObuf], ctx.headPos)
	}
	ctx.cutFold()
	// A "-" or "?" and a blank that open the line are an indicator, as
	// upstream reads them at that line.
	if len(ctx.obuf) < 2 || (ctx.obuf[1] != ' ' && ctx.obuf[1] != '\t') {
		return
	}
	switch ctx.obuf[0] {
	case '-':
		ctx.addToken(token.SequenceEntry("-", s.pos()))
	case '?':
		ctx.addToken(token.MappingKey(s.pos()))
	default:
		return
	}
	ctx.cutIndicator()
}

// addCut adds a token of the text that [Scanner.cutFold] cuts from the
// plain scalar of the buffer. The buffer text buf of the token holds its
// value, the origin buffer text obuf holds its origin, and pos is its
// position. niceyaml: upstream does not have this function.
func addCut(ctx *Context, buf, obuf []rune, pos *token.Position) {
	value := strings.Trim(string(buf), " \t\r\n")
	tk := token.New(value, string(obuf), pos)
	ctx.setTokenTypeByPrevTag(tk)
	ctx.addToken(tk)
}

// inName reports whether the scan stands in the name of an anchor or an
// alias, right after its indicator token. The anchor and alias flags remain
// set after a "[" or a "{" that ends a name in a flow collection, as in
// "[&x[!t 1\t2]]". So the flags alone do not show that the scan stands in
// a name. niceyaml: upstream does not have this function.
func (s *Scanner) inName(ctx *Context) bool {
	if !s.isAnchor && !s.isAlias {
		return false
	}
	tk := ctx.lastToken()
	return tk != nil && (tk.Type == token.AnchorType || tk.Type == token.AliasType)
}

// blankRunEndsLine reports whether the run of spaces and tabs that starts
// at the rune index from ends at a line break. niceyaml: upstream does not
// have this function.
func blankRunEndsLine(ctx *Context, from int) bool {
	for i := from; i < ctx.size; i++ {
		switch ctx.src[i] {
		case ' ', '\t':
			continue
		case '\n', '\r':
			return true
		}
		return false
	}
	return false
}

// tabOpensCommentLine reports whether the tab at the scan position sits in
// the blanks that open a blank or comment line, outside a plain scalar.
// YAML reads such a line as a comment line, where a tab separates as a
// space does. A blank line after a buffered plain scalar folds into the
// scalar when the next line that holds text continues it. So that line
// must start at or left of the last indicator, which ends the scalar. A
// comment and the end of the input end the scalar too. Inside the scalar,
// the line must open with the spaces of the indent before a tab, so the
// scan refuses "a: x\n\t\n  y", as upstream does. niceyaml: upstream does
// not have this method.
func (s *Scanner) tabOpensCommentLine(ctx *Context) bool {
	if !ctx.blankRunEndsCommentLine() {
		return false
	}
	if !ctx.existsBuffer() {
		return true
	}
	return ctx.nextTextColumn() <= s.lastDelimColumn
}

// blankRunTabEnd returns the rune index past the last tab of the run of
// spaces and tabs that starts at the rune index from. When the run does
// not hold a tab, the function returns the value of from. niceyaml:
// upstream does not have this function.
func blankRunTabEnd(ctx *Context, from int) int {
	end := from
	for i := from; i < ctx.size; i++ {
		c := ctx.src[i]
		if c != ' ' && c != '\t' {
			break
		}
		if c == '\t' {
			end = i + 1
		}
	}
	return end
}

// closeName ends the name of an anchor or an alias at the space or the tab
// where the scan stands. The name token takes the run of spaces and tabs
// from there through the last tab of the run, as a tag does. So the origin
// of the next token does not open with a tab. The spaces after the last
// tab open that origin as after any token. A key after the blanks then
// reads as a key after a space. niceyaml: upstream does not have this
// function.
func (s *Scanner) closeName(ctx *Context) {
	s.addBufferedTokenIfExists(ctx)
	s.isAnchor = false
	s.isAlias = false

	end := blankRunTabEnd(ctx, ctx.idx)
	tk := ctx.lastToken()
	tk.Origin += ctx.source(ctx.idx, end)
	s.progressColumn(ctx, end-ctx.idx)
}

// takeTabRun gives the last token the spaces and tabs after it through
// the last tab, unless they run to a line break. So the origin of the next
// token does not open with a tab. niceyaml: upstream does not have this
// function.
func (s *Scanner) takeTabRun(ctx *Context) {
	if blankRunEndsLine(ctx, ctx.idx) {
		return
	}
	end := blankRunTabEnd(ctx, ctx.idx)
	if end == ctx.idx {
		return
	}
	tk := ctx.lastToken()
	tk.Origin += ctx.source(ctx.idx, end)
	s.progressColumn(ctx, end-ctx.idx)
}

func (s *Scanner) scanReservedChar(ctx *Context, c rune) error {
	if ctx.existsBuffer() {
		return nil
	}

	ctx.addBuf(c)
	ctx.addOriginBuf(c)
	err := ErrInvalidToken(
		token.Invalid(
			fmt.Sprintf("%q is a reserved character", c),
			string(ctx.obuf), s.pos(),
		),
	)
	s.progressColumn(ctx, 1)
	ctx.clear()
	return err
}

func (s *Scanner) scanTab(ctx *Context, c rune) error {
	if s.startedFlowSequenceNum > 0 || s.startedFlowMapNum > 0 {
		// tabs character is allowed in flow mode.
		return nil
	}

	if !s.isFirstCharAtLine {
		return nil
	}

	ctx.addBuf(c)
	ctx.addOriginBuf(c)
	err := ErrInvalidToken(
		token.Invalid("found character '\t' that cannot start any token",
			string(ctx.obuf), s.pos(),
		),
	)
	s.progressColumn(ctx, 1)
	ctx.clear()
	return err
}

func (s *Scanner) scan(ctx *Context) error {
	for ctx.next() {
		c := ctx.currentChar()
		// First, change the IndentState.
		// If the target character is the first character in a line, IndentState is Up/Down/Equal state.
		// The second and subsequent letters are Keep.
		lineStart := s.isFirstCharAtLine // niceyaml: c might open the text of a line.
		s.updateIndent(ctx, c)

		// If IndentState is down, tokens are split, so the buffer accumulated until that point needs to be cutted as a token.
		// niceyaml: inside a flow collection, a line indented past the
		// block node continues the plain scalar of the buffer, so the scan
		// does not cut the buffer. The mark keeps the start of the line,
		// where a key on the line cuts the scalar.
		if lineStart && !s.isFirstCharAtLine && s.continuesFlowPlain(ctx) {
			ctx.markFold(s.pos())
		} else if s.isChangedToIndentStateDown() || lineStart && !s.isFirstCharAtLine && s.opensKeyOfTaggedMap(ctx) {
			// niceyaml: a later key of a mapping ends the plain value of
			// the first key also when the first key follows the tag of the
			// mapping on its line. The later key is then right of the tag.
			s.addBufferedTokenIfExists(ctx)
			// niceyaml: a line at or left of the key closes the tag in
			// block context, so the tag does not have a value. Indentation
			// does not close a node inside a flow collection. Only the text
			// of a line closes the tag. The blanks and the line break
			// before that text keep the state of the line above, and a
			// comment line does not count.
			if !s.isFirstCharAtLine && c != '#' && ctx.pendingTag() != nil && !s.isFlowMode() {
				ctx.tagClosed = true
			}
		}
		// niceyaml: a line of a flow collection that does not pass the
		// indent of the block node that holds the collection is invalid.
		if lineStart && !s.isFirstCharAtLine && s.leftOfFlowIndent(ctx, c) {
			return s.scanFlowIndent(ctx, c)
		}
		if ctx.isMultiLine() {
			// niceyaml: a comment line left of the indent that an
			// indentation indicator sets ends a block scalar without
			// content, as it ends one with content. Only a content line
			// moves the last delimiter to the indent, so the indent state
			// is not down at a comment right of the last delimiter.
			// Upstream refuses such a comment line, as in "|2\n\n# d\n"
			// and "a: |2\n # d\n".
			comment := lineStart && s.commentEndsMultiLine(ctx, c)
			if comment {
				s.addBufferedTokenIfExists(ctx)
			}
			// niceyaml: a "---" or "..." at the start of a line ends a
			// block scalar, also on the first line of its text. The header
			// holds the line break before that line, so the marker check of
			// the text does not run there. The indent state remains unset
			// after "---" or after a refused key, so the indent does not
			// end the scalar either. Upstream reads a "|" header on a "---"
			// line and the lines "---" and "c" after it as one document
			// with the text "---\nc".
			if comment || s.isChangedToIndentStateDown() || (lineStart && s.atDocumentMarker(ctx)) {
				if tk := ctx.lastToken(); tk != nil {
					// If literal/folded content is empty, no string token is added.
					// Therefore, add an empty string token.
					//
					// niceyaml: upstream refuses the block here when the
					// last token sits in column 1, as a stand-in for a
					// header at the column of its key. The scan of the
					// header refuses such a header, so the block here
					// always passes the indent of its node.
					if tk.Type != token.StringType {
						ctx.addToken(token.String("", "", s.pos()))
					}
				}
				s.breakMultiLine(ctx)
			} else {
				if err := s.scanMultiLine(ctx, c); err != nil {
					return err
				}
				continue
			}
		}
		switch c {
		case '{':
			if s.scanFlowMapStart(ctx) {
				continue
			}
		case '}':
			if s.scanFlowMapEnd(ctx) {
				continue
			}
		case '.':
			if s.scanDocumentEnd(ctx) {
				continue
			}
		case '-':
			if s.scanDocumentStart(ctx) {
				continue
			}
			// niceyaml: a "-" that opens a later line of a plain scalar
			// continues the scalar as any other text does, so
			// scanSequence declines it while the buffer holds the scalar.
			// Upstream reads the rest of the scalar as a folded block
			// there. So it keeps the spaces and tabs that end the lines
			// of the scalar, and it reads a comment or a ": " on those
			// lines as text.
			scanned, err := s.scanSequence(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '[':
			if s.scanFlowArrayStart(ctx) {
				continue
			}
		case ']':
			if s.scanFlowArrayEnd(ctx) {
				continue
			}
		case ',':
			if s.scanFlowEntry(ctx, c) {
				continue
			}
		case ':':
			scanned, err := s.scanMapDelim(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '|', '>':
			scanned, err := s.scanMultiLineHeader(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '!':
			scanned, err := s.scanTag(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '%':
			// niceyaml: scanDirective returns the error of a "%" that
			// opens a plain scalar.
			scanned, err := s.scanDirective(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '?':
			scanned, err := s.scanMapKey(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '&':
			// niceyaml: scanAnchor returns the error of a "&" without a
			// name.
			scanned, err := s.scanAnchor(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '*':
			// niceyaml: scanAlias returns the error of a "*" without a
			// name.
			scanned, err := s.scanAlias(ctx)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '#':
			// niceyaml: a comment must follow white space or open a line.
			// Upstream opens a comment at a "#" right after a flow
			// indicator, a closing quote, or the ":" of a JSON-like key.
			if !ctx.existsBuffer() && ctx.idx > 0 {
				if pc := ctx.previousChar(); pc != ' ' && pc != '\t' && !s.isNewLineChar(pc) {
					n := 0
					for _, r := range ctx.src[ctx.idx:] {
						if s.isNewLineChar(r) {
							break
						}
						ctx.addOriginBuf(r)
						n++
					}
					invalidTk := token.Invalid(commentSpaceMessage, string(ctx.obuf), s.pos())
					s.progressColumn(ctx, n)
					return ErrInvalidToken(invalidTk)
				}
			}
			if s.scanComment(ctx) {
				continue
			}
		case '\'', '"':
			scanned, err := s.scanQuote(ctx, c)
			if err != nil {
				return err
			}
			if scanned {
				continue
			}
		case '\r', '\n':
			s.scanNewLine(ctx, c)
			if s.heldLineEnd {
				// niceyaml: the token before holds this line ending.
				s.heldLineEnd = false
				ctx.obuf = ctx.obuf[:0]
				ctx.notSpaceOrgCharPos = 0
			}
			continue
		case ' ':
			if s.scanWhiteSpace(ctx) {
				continue
			}
		case '@', '`':
			if err := s.scanReservedChar(ctx, c); err != nil {
				return err
			}
		case '\t':
			// niceyaml: a tab closes an anchor or an alias, as a space
			// does. Upstream reads the tab and the text after it into the
			// name. When the blanks run to a line break, upstream already
			// ends the name there and gives the name token the blanks and
			// the line break, as after a space.
			if s.inName(ctx) && !blankRunEndsLine(ctx, ctx.idx) {
				s.closeName(ctx)
				continue
			}
			// niceyaml: a tab after the text of a plain scalar on its line
			// belongs to the scalar, as a space does. Upstream puts the tab
			// in the origin alone when the tab sits right of the last
			// indicator, or when no indicator came before. So it reads
			// "a: b\tc" as {a: "bc"}.
			if !s.isFirstCharAtLine && ctx.existsBuffer() {
				break
			}
			if ctx.existsBuffer() && s.lastDelimColumn == 0 {
				// tab indent for plain text (yaml-test-suite's spec-example-7-12-plain-lines).
				s.indentNum++
				ctx.addOriginBuf(c)
				s.progressOnly(ctx, 1)
				continue
			}
			if s.lastDelimColumn < s.column {
				s.indentNum++
				ctx.addOriginBuf(c)
				s.progressOnly(ctx, 1)
				continue
			}
			// niceyaml: a tab that opens a line of a flow collection
			// belongs to the indent of the line. YAML drops that indent
			// from the plain scalar that folds the line in. Upstream reads
			// the tab into the scalar at or left of the last indicator.
			if s.isFirstCharAtLine && s.continuesFlowPlain(ctx) {
				ctx.addOriginBuf(c)
				s.progressOnly(ctx, 1)
				continue
			}
			// niceyaml: a tab in the blanks that open a blank or comment
			// line is a separation space, so the line does not indent
			// anything. Upstream refuses the tab at or left of the last
			// indicator, so it refuses "a: 1\n\t\nb: 2".
			if s.isFirstCharAtLine && !s.isFlowMode() && !ctx.isMultiLine() &&
				s.tabOpensCommentLine(ctx) {
				s.progressColumn(ctx, 1)
				ctx.addOriginBuf(c)
				continue
			}
			if err := s.scanTab(ctx, c); err != nil {
				return err
			}
		}
		ctx.addBuf(c)
		ctx.addOriginBuf(c)
		s.progressColumn(ctx, 1)
	}
	s.addBufferedTokenIfExists(ctx)
	s.rest = string(ctx.obuf) // niceyaml: keep the text that ends the input.
	return nil
}

// Init prepares the scanner s to tokenize the text src by setting the scanner at the beginning of src.
func (s *Scanner) Init(text string) {
	src := []rune(text)
	s.source = src
	s.sourcePos = 0
	s.sourceSize = len(src)
	s.line = 1
	s.column = 1
	s.offset = 1
	s.isFirstCharAtLine = true
	s.docContent = false
	s.handles = TagHandles{} // niceyaml: a new source has not declared a handle.
	s.clearState()
}

// closeFlows forgets the flow collections that a document left open, so
// the next document does not scan as the inside of one. niceyaml: upstream
// keeps the counts across a "---" or "..." marker.
func (s *Scanner) closeFlows() {
	s.startedFlowSequenceNum = 0
	s.startedFlowMapNum = 0
	s.flows = s.flows[:0]
	s.flowKeys = s.flowKeys[:0]
	s.closedKey = false
	s.flowEntryLines = s.flowEntryLines[:0]
	s.closedEntryLine = 0
	s.closedFlowColumn = 0
}

// popFlow drops the innermost flow collection from the flows of the scan.
// It keeps whether that collection is the node of an explicit key and the
// line where it starts an entry of a flow sequence. When it drops the
// outermost collection, it also keeps the column where the node of that
// collection starts. A "]" or "}" closes the innermost collection,
// whichever its kind, as the go-yaml parser reads it. niceyaml: upstream
// does not have this method.
func (s *Scanner) popFlow() {
	s.closedKey = false
	s.closedEntryLine = 0
	s.closedFlowColumn = 0
	if len(s.flows) == 1 {
		s.closedFlowColumn = s.flowColumn
	}
	if n := len(s.flows); n > 0 {
		s.closedKey = s.flowKeys[n-1]
		s.closedEntryLine = s.flowEntryLines[n-1]
		s.flows = s.flows[:n-1]
		s.flowKeys = s.flowKeys[:n-1]
		s.flowEntryLines = s.flowEntryLines[:n-1]
	}
}

func (s *Scanner) clearState() {
	s.prevLineIndentNum = 0
	s.lastDelimColumn = 0
	s.indentLevel = 0
	s.indentNum = 0
}

// updateDocContent sets docContent from the tokens tks that a call of Scan
// returns. A "---" or "..." marker clears it, a comment does not change
// it, and any other token sets it. niceyaml: upstream does not have this
// method.
func (s *Scanner) updateDocContent(tks token.Tokens) {
	for _, tk := range tks {
		switch tk.Type {
		case token.DocumentHeaderType, token.DocumentEndType:
			s.docContent = false
		case token.CommentType:
		default:
			s.docContent = true
		}
	}
}

// opensDocument reports whether a block scalar header at the scan opens
// its document, so that it holds the root node. Only comments and the
// tags and anchors of the node stand between such a header and the start
// of the input or the last "---" or "..." marker. niceyaml: upstream does
// not have this method.
func (s *Scanner) opensDocument(ctx *Context) bool {
	switch beforeProperties(ctx.tokens) {
	case token.UnknownType:
		return !s.docContent
	case token.DocumentEndType, token.DocumentHeaderType:
		return true
	default:
		return false
	}
}

// Scan scans the next token and returns the token collection. The source end is indicated by io.EOF.
func (s *Scanner) Scan() (token.Tokens, error) {
	if s.sourcePos >= s.sourceSize {
		return nil, io.EOF
	}
	ctx := newContext(s.source[s.sourcePos:])
	defer ctx.release()
	ctx.handles = &s.handles // niceyaml: the tracker of the scanner.

	var tokens token.Tokens
	err := s.scan(ctx)
	tokens = append(tokens, ctx.tokens...)

	if err != nil {
		var invalidTokenErr *InvalidTokenError
		if errors.As(err, &invalidTokenErr) {
			tokens = append(tokens, invalidTokenErr.Token)
		}
		s.updateDocContent(tokens)
		return tokens, err
	}
	s.updateDocContent(tokens)
	// niceyaml: the last token of the scan takes the text that ends the
	// input.
	if s.rest != "" && len(tokens) > 0 {
		tokens[len(tokens)-1].Origin += s.rest
		s.rest = ""
	}
	return tokens, nil
}
