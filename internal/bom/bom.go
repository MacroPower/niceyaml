// Package bom holds the rule for which UTF-8 byte order marks the
// tokenizer, [go.jacobcolvin.com/niceyaml/tokens.Tokenize], drops from YAML
// text.
//
// YAML allows a mark at the start of a document. The scanner that the
// tokenizer calls reads a mark as text, so it reads the key of
// "\ufeffa: 1" as "\ufeffa". The tokenizer therefore drops the marks that
// [Drop] describes before it calls the scanner, and every position counts
// the text without them.
//
// Code that maps a position back to the original text calls this package
// to learn where that text lost a mark. An [Index] maps a line and a
// column to a byte offset in the original text and back. It also maps a
// column in runes to a column in UTF-16 code units and back.
//
//	text, marks := bom.Drop("\ufeffa: 1\n")
//	fmt.Printf("%q %v", text, marks) // "a: 1\n" [0]
package bom

import (
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
)

// Mark is the UTF-8 byte order mark.
const Mark = "\ufeff"

// Drop returns src without the marks that the tokenizer drops. It also
// returns the byte offset in the returned text of each place where it
// dropped a mark, in ascending order.
//
// Drop drops a mark only at the start of a line, and at most one mark from
// each line. It drops a mark in front of a document marker, in front of
// the first line of content of a document, and in front of each line
// before that content. A document starts at the start of src and after a
// marker line that holds only the marker and, optionally, a comment. Blank
// lines and comment lines are not content, but a directive is.
// [lineend.Lines] cuts the lines, so each line ends where the scanner ends
// it.
func Drop(src string) (string, []int) {
	var (
		sb    strings.Builder
		marks []int
	)

	sb.Grow(len(src))

	prefix := true

	for line := range lineend.Lines(src) {
		if rest, ok := strings.CutPrefix(line, Mark); ok && (prefix || IsDocumentMarker(rest)) {
			marks = append(marks, sb.Len())
			line = rest
		}

		sb.WriteString(line)

		switch {
		case IsDocumentMarker(line):
			prefix = isBlankOrComment(line[len("---"):])
		case isBlankOrComment(line):
		default:
			prefix = false
		}
	}

	return sb.String(), marks
}

// ContentStart returns the byte offset in src of the start of its first
// line that is neither blank nor a comment, as [Drop] cuts lines. It
// returns the length of src when every line is blank or a comment. Drop
// drops a mark in front of that line and in front of each line before it.
// ContentStart itself reads a mark as content, so src must not hold the
// marks that Drop drops.
func ContentStart(src string) int {
	at := 0

	for line := range lineend.Lines(src) {
		if !isBlankOrComment(line) {
			return at
		}

		at += len(line)
	}

	return len(src)
}

// IsDocumentMarker reports whether line opens with a "---" or "..." marker
// followed by a space, a tab, or the end of the line.
func IsDocumentMarker(line string) bool {
	if !strings.HasPrefix(line, "---") && !strings.HasPrefix(line, "...") {
		return false
	}

	rest := line[len("---"):]

	return rest == "" || strings.ContainsAny(rest[:1], " \t\r\n")
}

// isBlankOrComment reports whether line is blank or holds only a comment.
// Spaces and tabs can come before the comment.
func isBlankOrComment(line string) bool {
	text := strings.TrimLeft(line, " \t")

	return strings.TrimRight(text, "\r\n") == "" || strings.HasPrefix(text, "#")
}

// Index maps a line and a column to a byte offset in the original text,
// which is the text before the tokenizer drops its marks. The scanner
// counts lines and columns in the text without those marks. So the Index
// finds an offset in that text and then adds the marks back.
// [Index.Position] maps an offset back to a line and a column.
//
// [Index.UTF16Column] maps a column in runes to a column in UTF-16 code
// units, and [Index.ColumnAtUTF16] maps it back.
//
// Create instances with [NewIndex].
type Index struct {
	// The text without the marks that the tokenizer dropped.
	text string
	// The offset in text where each line starts, as [lineend.Lines] cuts
	// lines. A text that is empty or ends with a line ending also has an
	// empty last line, which starts at the end of the text.
	starts []int
	// The offset in text of each place where the tokenizer dropped a mark,
	// in ascending order.
	marks []int
}

// NewIndex creates a new [Index] of src, the original text with its marks.
func NewIndex(src string) Index {
	text, marks := Drop(src)

	// A text that did not lose a mark equals src, which the caller already
	// holds. So the Index refers to src and does not hold a copy of it.
	if len(marks) == 0 {
		text = src
	}

	x := Index{text: text, marks: marks}

	at := 0
	for ln := range lineend.Lines(text) {
		x.starts = append(x.starts, at)
		at += len(ln)
	}

	if text == "" || trimLineEnding(text) != text {
		x.starts = append(x.starts, at)
	}

	return x
}

// Offset returns the byte offset in the original text of the rune at line
// and col, both 0-indexed, and true. A column counts runes, and a line
// ending takes one column whether it is LF, CRLF, or a bare CR. A byte
// that is not valid UTF-8 takes one column too.
//
// The last column of a line with a line ending is the one past that
// ending. It has the offset of column 0 of the next line. The last column
// of a line without a line ending equals the number of runes of the line.
// It has the length of the original text as its offset. A mark that the
// tokenizer dropped lies before column 0 of its line.
//
// Offset reports false for a negative line or column, for a line that the
// text does not hold, and for a column past the last one of its line.
//
// Offset reads the start of the line from the Index and then walks the
// runes of the line up to col. The Index does not hold the offsets of the
// runes within a line, so a call takes time in proportion to col.
func (x Index) Offset(line, col int) (int, bool) {
	if col < 0 {
		return 0, false
	}

	start, end, content, ok := x.line(line)
	if !ok {
		return 0, false
	}

	at, n := 0, 0
	for ; n < col && at < len(content); n++ {
		_, size := utf8.DecodeRuneInString(content[at:])
		at += size
	}

	switch {
	case n == col:
		at += start
	case n+1 == col && start+len(content) < end:
		// The line ending takes the column after the content, so the
		// column after that one is where the next line starts.
		at = end
	default:
		return 0, false
	}

	// Every mark that the tokenizer dropped at or before the offset lies
	// in front of it in the original text.
	dropped, _ := slices.BinarySearch(x.marks, at+1)

	return at + dropped*len(Mark), true
}

// UTF16Column returns the column in UTF-16 code units of the rune at line
// and col, both 0-indexed, and true. A rune outside the Basic Multilingual
// Plane takes two units, and every other rune takes one. A line ending
// takes one unit whether it is LF, CRLF, or a bare CR, and so does a byte
// that is not valid UTF-8. A mark that the tokenizer dropped lies before
// unit 0 of its line.
//
// UTF16Column reports false where [Index.Offset] does. It walks the runes
// of the line up to col, as Offset does.
func (x Index) UTF16Column(line, col int) (int, bool) {
	if col < 0 {
		return 0, false
	}

	start, end, content, ok := x.line(line)
	if !ok {
		return 0, false
	}

	at, n, units := 0, 0, 0
	for ; n < col && at < len(content); n++ {
		r, size := utf8.DecodeRuneInString(content[at:])
		at += size
		units += utf16.RuneLen(r)
	}

	switch {
	case n == col:
		return units, true
	case n+1 == col && start+len(content) < end:
		// The line ending takes the unit after the content.
		return units + 1, true
	default:
		return 0, false
	}
}

// ColumnAtUTF16 returns the column in runes of the rune that holds the
// UTF-16 code unit at units on line, both 0-indexed, and true. It is the
// inverse of [Index.UTF16Column] and counts as UTF16Column counts. Both
// units of a surrogate pair have the column of their rune.
//
// ColumnAtUTF16 reports false for a negative line or units and for a line
// that the text does not hold. It also reports false for a unit past the
// last one that UTF16Column returns for the line. It walks the runes of
// the line up to units.
func (x Index) ColumnAtUTF16(line, units int) (int, bool) {
	if units < 0 {
		return 0, false
	}

	start, end, content, ok := x.line(line)
	if !ok {
		return 0, false
	}

	at, col := 0, 0
	for units > 0 && at < len(content) {
		r, size := utf8.DecodeRuneInString(content[at:])

		n := utf16.RuneLen(r)
		if units < n {
			// The unit is the second of the surrogate pair of this rune.
			return col, true
		}

		at += size
		units -= n
		col++
	}

	switch {
	case units == 0:
		return col, true
	case units == 1 && start+len(content) < end:
		// The line ending takes the unit after the content.
		return col + 1, true
	default:
		return 0, false
	}
}

// line returns the offsets where line starts and ends, its content without
// its line ending, and true. The offsets count in the text without the
// marks, and the end lies after the line ending. The method reports false
// for a line that the text does not hold.
func (x Index) line(line int) (int, int, string, bool) {
	if line < 0 || line >= len(x.starts) {
		return 0, 0, "", false
	}

	start, end := x.starts[line], len(x.text)
	if line+1 < len(x.starts) {
		end = x.starts[line+1]
	}

	return start, end, trimLineEnding(x.text[start:end]), true
}

// trimLineEnding returns s without its final line ending, when it has one.
func trimLineEnding(s string) string {
	return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r")
}

// Position returns the line and the column of the rune that holds the byte
// at off in the original text, both 0-indexed, and true. A column counts
// runes as [Index.Offset] counts them. So each byte of a multi-byte rune
// has the column of that rune, and each byte of a line ending has the
// column after the content of its line. A byte of a mark that the
// tokenizer dropped has column 0 of its line.
//
// The length of the text is a valid off. It has the column past the last
// rune, or column 0 of the empty last line of a text that ends with a line
// ending.
//
// Position reports false for a negative off and for one past the length of
// the text.
//
// Position finds the line with a binary search and then walks the runes of
// the line up to off, as [Index.Offset] walks them up to a column.
func (x Index) Position(off int) (int, int, bool) {
	if off < 0 {
		return 0, 0, false
	}

	// Each mark that the tokenizer dropped takes len(Mark) bytes of the
	// original text. So the offset in the text without the marks lies that
	// many bytes earlier for each mark before off. A byte of a mark has
	// the offset of the place where the mark was.
	at := off

	for i, mark := range x.marks {
		start := mark + i*len(Mark)

		switch {
		case off >= start+len(Mark):
			at -= len(Mark)
		case off >= start:
			at = mark
		}
	}

	if at > len(x.text) {
		return 0, 0, false
	}

	line, _ := slices.BinarySearch(x.starts, at+1)
	line--

	start, _, content, _ := x.line(line)
	rel := at - start
	col := 0

	for n := 0; n < len(content); col++ {
		_, size := utf8.DecodeRuneInString(content[n:])
		if n+size > rel {
			break
		}

		n += size
	}

	return line, col, true
}
