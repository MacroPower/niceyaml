package yamlparse

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// tokenize returns the tokens of go-yaml's lexer for src, with four
// readings of YAML that the lexer misses.
//
// A "?" that a line break or the end of src follows becomes a key
// indicator in them wherever YAML reads it as one. A plain scalar starts
// with "?" only when a character of the scalar follows it, and a line
// break is not such a character. So YAML reads a "?" before a line break
// as the indicator of an explicit key, as in "?\n  a: 1". Go-yaml's lexer
// reads that "?" as a plain scalar, but it reads a "?" before a space as
// an indicator. So tokenize lexes src with a space after each "?" that
// the scanner of internal/yamlscan reads as a key indicator before a line
// break or the end of src. The lexer leaves that space out of the Origins
// of its tokens. The offset of each token after the space counts it, so
// tokenize takes one from that offset for each space before the token.
//
// The plain value of an implicit key of only anchors and tags, or of an
// alias key, ends at the line break before a line at or left of the column
// of the key, as in "&x : a\nb: 1" and "- *x : a\n  b: 1". The same holds
// for a ":" that opens its line, or that follows a "-" or a "?" on its
// line, at the column of the ":", as in ": a\nb: 1". The lexer takes the
// column of a key from a scalar before the ":", so it misses the column of
// such a key. It then folds the next line into the value. So tokenize
// lexes src with a plain scalar of "x" runes in the place of the
// properties and the alias of each such key that the scanner reads, and
// with an "x" in front of each such ":". The lexer then ends the value
// where YAML ends it. Tokenize puts the tokens of the key back, and it
// drops the "x" in front of a ":".
//
// The scanner reads src as runes, and it reads each byte that is not
// valid UTF-8 as the rune U+FFFD. So an Origin can hold more bytes than
// the text of src that it stands for, and tokenize finds that text rune
// by rune. The tokens after a fault of the scanner, or after its Origins
// leave src, do not tell where YAML reads a key indicator or such a key.
//
// The lexer can still read a "?" that takes a space as text of a
// scalar, as below a block scalar header on a "---" line in
// "--- |\n---\n?\n  x". The space then stands in the text of the
// scalar. It can also read a placeholder into another token. So when the
// lexer does not read each change of one of the two kinds as tokenize
// expects, tokenize lexes src again without the changes of that kind.
// When it misses a placeholder, tokenize first drops only the "x" in
// front of each ":" of an empty key. It drops the placeholders of the
// keys of only anchors and tags, and of the alias keys, only when the
// lexer misses one of those as well.
//
// A "<<" after a merge tag is a merge key wherever the scanner of
// internal/yamlscan reads one, as in "? !!merge <<\n: {a: 1}". The lexer
// reads such a "<<" as a plain scalar unless a ":" follows it on its
// line. So tokenize makes a merge key of each such "<<", as
// [mergeKeysAfterTags] describes.
//
// A tab after the name of an anchor or an alias ends the name, as in
// "&a\tb c" and "*a\t: c". A tab after a tag ends the tag, as in
// "!t\tk: c". The lexer reads such a tab, and the text after it, into the
// name or the tag. After a space, the lexer refuses a tab before a ":" or
// before a plain key, as in "&a \t: c" and "!t \tk: c". So tokenize lexes
// src with a space in the place of each tab of the blanks after such a
// name or tag, as [nameTabs] finds them. After the other passes, it puts
// the tabs back in the Origins, as [keepNameTabs] describes.
//
// Tokenize also counts each CRLF that ends a comment or that stands in a
// quoted scalar as one line break, as [countBreaksOnce] describes. It
// reads the text that the lexer skips after a double-quoted scalar, as
// [padQuotes] describes. It counts the "#" of each comment in the
// offsets of the later tokens, as [countCommentMarks] describes. It counts
// the runes of src in the offsets around each block scalar, as
// [countBlockHeaders] describes. That pass also places the text of each
// block scalar on its line and column. It keeps each tab inside the text
// of a plain scalar in its value, as [keepPlainTabs] describes. It counts
// each tag in full in the offsets and the columns of the later tokens, as
// [countTagRunes] describes. That pass moves the positions of the lexer
// last, so the passes before it see the columns of the lexer, one rune
// low after each tag on the line. Tokenize then places each plain scalar
// at its first rune when blanks end the first line of its text, as
// [uncountLineEndBlanks] describes. After that, it counts each tab inside
// the text of a plain scalar in the positions, as [countPlainTabs]
// describes. That pass finds each scalar in src at its column, so it
// runs after [keepNameTabs] puts the tabs after the names of anchors and
// aliases, and after the tags, back in the Origins. Last, tokenize counts
// each tab before a token in the columns, as [countBlankTabs] describes.
// That pass takes each column from the offset of its token, so it runs
// after the passes that repair the offsets.
func tokenize(src string) token.Tokens {
	keys, props, merges, tabs := scanKeys(src)
	spaced := spaceNameTabs(src, tabs)

	for {
		tks, keysRead, propsRead := lexWith(spaced, keys, props)
		if keysRead && propsRead {
			scalars := plainScalars(tks)
			tks = keepNameTabs(countTagRunes(mergeKeysAfterTags(keepPlainTabs(tks), merges)), tabs)

			return countBlankTabs(src, countPlainTabs(src, uncountLineEndBlanks(src, tks, scalars), scalars))
		}

		if !keysRead {
			keys = nil
		}

		if !propsRead {
			props = withoutEmptyKeys(props)
		}
	}
}

// keySpace is the place of a "?" before a line break or the end of src,
// for tokenize.
type keySpace struct {
	// The byte of src after the "?".
	end int
	// The line of the "?".
	line int
}

// scanKeys returns the place of each "?" that the scanner of
// internal/yamlscan reads as a key indicator before a line break or the
// end of src. It also returns each implicit key of a block mapping that
// holds only anchors and tags, or an alias. It returns each ":" of a block
// mapping that starts its line or follows a "-" or a "?" on its line as an
// empty key. It also returns the place of each merge key after a merge
// tag, as [mergeTagKeys] finds them, and each run of blanks with a tab
// after a tag or the name of an anchor or an alias, as [nameTabs] finds
// them. The placeholder of each key holds a space in the place of each
// tab of such a run.
func scanKeys(src string) ([]keySpace, []propsKey, map[mergeKeyPlace]bool, []nameTab) {
	var (
		keys []keySpace
		tks  []scanned
		// The bytes of src that the tokens so far stand for.
		off int
	)

	for _, tk := range yamlscan.Tokenize(src) {
		// The byte of src after the first "?" of the Origin, or 0, and
		// the byte of src where the text of the token starts, or -1.
		end, text := 0, -1

		for _, r := range tk.Origin {
			got, size := utf8.DecodeRuneInString(src[off:])
			if size == 0 || got != r {
				// The Origins no longer follow src, so they do not tell
				// where a "?" stands in it.
				end = -1

				break
			}

			if text < 0 && !strings.ContainsRune(" \t\r\n", r) {
				text = off
			}

			off += size

			if r == '?' && end == 0 {
				end = off
			}
		}

		if end < 0 || tk.Type == token.InvalidType {
			break
		}

		tks = append(tks, scanned{tk: tk, text: text})

		// Besides the "?", the Origin of a key indicator holds only blanks
		// and line breaks.
		if tk.Type != token.MappingKeyType || end == 0 ||
			end < len(src) && src[end] != '\n' && src[end] != '\r' {
			continue
		}

		keys = append(keys, keySpace{end: end, line: tk.Position.Line})
	}

	tabs := nameTabs(src, tks)

	return keys, propertyKeys(spaceNameTabs(src, tabs), tks), mergeTagKeys(tks), tabs
}

// lexWith returns the tokens of the lexer for src with a space after the
// "?" of each of keys. The tokens also hold the properties and the alias
// of each of props, which lexWith lexes as a placeholder, and an "x" in
// front of the ":" of each empty key of props. It reports whether the
// lexer read each "?" as a key indicator, and whether it read each
// placeholder as a key. When the lexer misses a "?", lexWith returns nil
// tokens, and it reports the placeholders as read.
func lexWith(src string, keys []keySpace, props []propsKey) (token.Tokens, bool, bool) {
	if len(keys) == 0 && len(props) == 0 {
		return lex(src), true, true
	}

	var (
		sb strings.Builder
		// The bytes of src before the end of the text that sb holds.
		done int
	)

	k, p := 0, 0
	for k < len(keys) || p < len(props) {
		if p == len(props) || k < len(keys) && keys[k].end <= props[p].start {
			sb.WriteString(src[done:keys[k].end])
			sb.WriteByte(' ')

			done = keys[k].end
			k++

			continue
		}

		sb.WriteString(src[done:props[p].start])
		sb.WriteString(props[p].placeholder)

		done = props[p].end
		p++
	}

	sb.WriteString(src[done:])

	tks := lex(sb.String())

	// Each "?" that takes a space ends its line. So the lexer reads it as
	// a key indicator when the last token that starts on its line is a
	// key indicator. The lexer counts the columns after a tag one short,
	// so lexWith does not compare columns.
	spaces := 0
	for i, tk := range tks {
		tk.Position.Offset -= spaces

		if spaces < len(keys) && tk.Type == token.MappingKeyType &&
			tk.Position.Line == keys[spaces].line &&
			(i+1 == len(tks) || tks[i+1].Position.Line > tk.Position.Line) {
			spaces++
		}
	}

	if spaces < len(keys) {
		// The lexer did not read each "?" that takes a space as a key
		// indicator, such as a "?" on a line of a block scalar. The text
		// of a token then holds the space.
		return nil, false, true
	}

	tks, ok := splicePropertyKeys(src, tks, props)

	return tks, true, ok
}

// keepIndicatorIndents puts the blanks and the line breaks before each
// "?" and each ":" that the lexer reads as an indicator in front of the
// Origin of the indicator, in the tokens that the snippet of err shows.
// It finds them in src, the text that the Origins of those tokens join
// to. The parser inserts some implicit nulls without a Prev. So
// keepIndicatorIndents links the token after each such null back to the
// token before the null, and the snippet shows the lines of src there.
//
// The Origin of any other token of the lexer holds the blanks and the
// line breaks before the token. The Origin of a "?" holds only the "?",
// and no other token holds the text before it, as in "k:\n  ? A". The
// Origin of a ":" holds only the ":" as well. So when a ":" opens a line,
// as in "{a: 1,\n  : b}" and "? \"a\"\n: b", no token holds the line
// break before it. The snippet of an error counts the line breaks of the
// Origins to number its lines. So without that text, the snippet shows
// the indicator on the line above, and it numbers each later line one
// too low.
//
// ParseBytes calls keepIndicatorIndents only after the parse fails,
// because the formatter of internal/yamldecode writes the text of a
// parsed node from the Origins of the lexer. The snippet starts at the
// token of err and walks back through Prev and forward through Next. An
// error can hold a copy of the tokens before its line, so
// keepIndicatorIndents follows the same links from the token of err.
//
// The parser inserts the token of an implicit null without a Prev at
// times, as for the empty value of "a: \nk:". It makes the null the Prev
// of the token after it, but the Next of the token before still points
// past the null. The snippet walks back through Prev, so without a repair
// it starts at that null. It then shows the text " null", which does not
// stand in src, in the place of the lines before, as in "1 |  null  b"
// for "- a: # c\n  b". So keepIndicatorIndents gives the token after such
// a null the token before it in lexed, the tokens that the parser read,
// as its Prev, when the Next of that token is the token after the null.
// The walk back then skips the null, as the walk forward does. When err
// stands at such a null, the snippet starts at the null, and
// keepIndicatorIndents leaves its links alone.
//
// The parser appends the null of an empty value at the end of the tokens
// at times, as for the empty value of "[a: \n", whose "]" is missing. It
// makes the null the Next of the token before it. The walk forward then
// reaches the null and shows " null" after the ":". It also stops at the
// null, which has no Next. So keepIndicatorIndents links the token before
// such a null forward to the token after it in lexed, when the Prev of
// that token still points back. At the end of lexed, it gives the token
// before the null no Next. The snippet then shows the lines of src after
// the ":", such as a comment or a later document. When err stands at such
// a null, the walk forward starts at the null, so the token before keeps
// its link to the null.
//
// The walk back can still stop at a null, such as at a null that stands
// in for a missing node in an error at that null. So the first token that
// keepIndicatorIndents reaches need not stand at the start of src.
// KeepIndicatorIndents skips each null, because the text " null" of a
// null does not stand in src. It finds the place of the first token that
// the lexer read from the offset of that token.
//
// The parser inserts the null of an empty implicit key right before its
// ":", as in "x:\n  : a\n  : b". The snippet shows that null as " null"
// on the line of the ":", in the place of the missing key. So
// keepIndicatorIndents puts no text in front of a ":" that follows a null
// on the same line. The null of an empty explicit key stands on the line
// of its "?", as in "?\n: a", so a ":" on a later line keeps its text.
//
// The lexer leaves other text out of its Origins as well, such as the
// blanks after "---". When an Origin does not match the text of src at
// its place, keepIndicatorIndents finds the place of the next token from
// its offset in the same way.
//
// The Origin of the token before an indicator can already end with some
// of the text before the indicator. Examples are the tab of "a\t: 1" and
// the line break and the indent of "? A\t\n  : b". The lexer then gives
// the token an offset one too high, so its Origin does not match src.
// KeepIndicatorIndents then finds the place of the indicator from its
// offset. It leaves out the line breaks and the blanks that the end of
// the Origin before already holds, so the snippet shows them once.
//
// KeepIndicatorIndents stops at a token that the lexer could not read,
// such as the tab of "a\n \t\n". The tokens after it follow a fault of
// the lexer, so keepIndicatorIndents leaves them as the lexer read them,
// as tokenize does.
//
// The lexer drops the blanks before each line break from the Origin of a
// token, as in "k: \n  b". So keepIndicatorIndents drops them from the
// text that it puts in front of an indicator. The snippet numbers the text
// before the first line break of its first token with the line of that
// token, so blanks there push each row of the snippet one line down.
func keepIndicatorIndents(src string, lexed token.Tokens, err error) {
	var yerr yaml.Error

	if !errors.As(err, &yerr) || yerr.GetToken() == nil {
		return
	}

	var (
		tks []*token.Token
		// The place of each token in lexed, filled at the first null
		// that needs it, so that each null costs one lookup.
		index map[*token.Token]int
	)

	// LexedAt returns the place of tk in lexed, and whether lexed holds
	// tk.
	lexedAt := func(tk *token.Token) (int, bool) {
		if index == nil {
			index = make(map[*token.Token]int, len(lexed))
			for i, l := range lexed {
				index[l] = i
			}
		}

		i, ok := index[tk]

		return i, ok
	}

	errTk := yerr.GetToken()

	for tk := errTk; tk != nil; tk = tk.Prev {
		tks = append(tks, tk)

		if null := tk.Prev; null != nil && null.Type == token.ImplicitNullType && null.Prev == nil {
			if i, ok := lexedAt(tk); ok && i > 0 && lexed[i-1].Next == tk {
				tk.Prev = lexed[i-1]
			}
		}
	}

	slices.Reverse(tks)

	for tk := errTk; tk != nil; tk = tk.Next {
		if tk != errTk {
			tks = append(tks, tk)
		}

		if null := tk.Next; null != nil && null.Type == token.ImplicitNullType && null.Prev == tk {
			i, ok := lexedAt(tk)
			if !ok {
				continue
			}

			switch {
			case i+1 == len(lexed):
				tk.Next = nil
			case lexed[i+1].Prev == tk:
				tk.Next = lexed[i+1]
			}
		}
	}

	var (
		off      int
		anchored bool
		// The token before, when it is an implicit null.
		null *token.Token
		// The Origin of the last token before that is not an implicit
		// null.
		last string
	)

	for _, tk := range tks {
		if tk.Type == token.InvalidType {
			return
		}

		prev := null
		null = nil

		if tk.Type == token.ImplicitNullType {
			null = tk

			continue
		}

		before := last
		last = tk.Origin

		// The null of an empty implicit key stands in for the text before
		// its ":".
		keyNull := prev != nil && prev.Position.Line == tk.Position.Line

		indicator := tk.Type == token.MappingKeyType && tk.Origin == "?" ||
			tk.Type == token.MappingValueType && tk.Origin == ":" && !keyNull

		if !anchored {
			// The offset of a token counts the runes of src before its
			// first character, from one. The Origin holds the blanks and
			// the line breaks before that character, except for a "?" or
			// a ":", whose blanks and line breaks keepIndicatorIndents
			// takes from src.
			start, ok := runeOffset(src, tk.Position.Offset-1)
			if !ok {
				continue
			}

			if indicator {
				off = len(strings.TrimRight(src[:start], " \t\r\n"))
				off += heldGap(src[off:start], before)
			} else {
				off = start - (len(tk.Origin) - len(strings.TrimLeft(tk.Origin, " \t\r\n")))
			}

			if off < 0 {
				continue
			}

			anchored = true
		}

		origin := tk.Origin

		if indicator {
			end := len(src) - len(strings.TrimLeft(src[off:], " \t\r\n"))
			if end > off && end < len(src) && src[end] == tk.Origin[0] {
				tk.Origin = trimLineEnds(src[off:end]) + tk.Origin
				off = end
			}
		}

		for _, r := range origin {
			got, size := utf8.DecodeRuneInString(src[off:])
			if size == 0 || got != r {
				anchored = false

				break
			}

			off += size
		}
	}
}

// heldGap returns the bytes at the start of gap, the blanks and the line
// breaks of src before an indicator, that the end of origin, the Origin
// of the token before the indicator, already holds. That end holds a line
// break of gap for each of its own. When it ends in blanks, they stand for
// the blanks of gap that follow those line breaks.
func heldGap(gap, origin string) int {
	tail := origin[len(strings.TrimRight(origin, " \t\r\n")):]
	held := 0

	for range strings.Count(tail, "\n") {
		i := strings.IndexByte(gap[held:], '\n')
		if i < 0 {
			break
		}

		held += i + 1
	}

	if strings.HasSuffix(tail, " ") || strings.HasSuffix(tail, "\t") {
		held = len(gap) - len(strings.TrimLeft(gap[held:], " \t"))
	}

	return held
}

// trimLineEnds drops the blanks before each line break of s, which is a
// "\n" or a "\r\n".
func trimLineEnds(s string) string {
	lines := strings.SplitAfter(s, "\n")

	for i, line := range lines {
		if body, ok := strings.CutSuffix(line, "\r\n"); ok {
			lines[i] = strings.TrimRight(body, " \t") + "\r\n"
		} else if body, ok := strings.CutSuffix(line, "\n"); ok {
			lines[i] = strings.TrimRight(body, " \t") + "\n"
		}
	}

	return strings.Join(lines, "")
}

// runeOffset returns the byte of src after the first n runes of src, and
// whether src holds n runes. The lexer reads each byte of src that is not
// valid UTF-8 as one rune.
func runeOffset(src string, n int) (int, bool) {
	off := 0

	for ; n > 0; n-- {
		if off >= len(src) {
			return 0, false
		}

		_, size := utf8.DecodeRuneInString(src[off:])
		off += size
	}

	return off, true
}
