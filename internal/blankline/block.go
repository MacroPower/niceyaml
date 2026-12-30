package blankline

import (
	"slices"
	"strings"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
)

// Indent returns the indentation of the content of a block scalar. The
// indentation is the number of spaces that start each line of content and
// that the value leaves out. Origin is the text of the content, and value
// is the value of the scalar. Indent reports false for a value that holds
// only spaces and line breaks.
//
// Indent reads the first line of origin that holds a character other than a
// space. The value holds one line break for each line before it. So the
// line of the value at the same index starts with the same content, and it
// lacks only the indentation.
func Indent(origin, value string) (int, bool) {
	lines := slices.Collect(lineend.Lines(origin))
	values := strings.Split(value, "\n")

	first := slices.IndexFunc(lines, func(l string) bool { return strings.Trim(lineend.Trim(l), " ") != "" })
	if strings.Trim(value, " \n") == "" || first < 0 || first >= len(values) {
		return 0, false
	}

	return spaces(lines[first]) - spaces(values[first]), true
}

// Keep indents each empty line after the last line with content in origin.
// The printer then writes each of those lines. Origin is the text of the
// content of a block scalar with the keep indicator "+", and value is the
// value of the scalar. Keep uses the indentation that [Indent] returns. A
// line with content holds a character other than a space, or more spaces
// than the indentation.
//
// Blank reports whether the printer writes a blank line after the scalar,
// as [After] finds it. That blank line stands for the last empty line. So
// Keep writes the last empty line as a bare "\n", which the printer trims.
//
// Keep does not change the number of line breaks, or the text up to the end
// of the last line with content. It returns origin unchanged for a scalar
// without indentation, such as one at column 0 of a document, because a
// space there makes a line of content. It also returns origin unchanged for
// a value that holds only spaces and line breaks.
func Keep(origin, value string, blank bool) string {
	indent, ok := Indent(origin, value)
	if !ok || indent <= 0 {
		return origin
	}

	lines := slices.Collect(lineend.Lines(origin))
	last := lastContent(lines, indent)

	// The empty lines follow last, each with a line ending. A final line
	// after last without a line ending holds only spaces, and Keep copies it
	// unchanged.
	empty := len(lines) - 1 - last

	tail := ""
	if final := lines[len(lines)-1]; last < len(lines)-1 && lineend.Trim(final) == final {
		tail = final
		empty--
	}

	kept := empty
	if blank {
		kept--
	}

	if empty <= 0 || kept < 0 {
		return origin
	}

	ending := lines[last][len(lineend.Trim(lines[last])):]
	pad := strings.Repeat(" ", indent)

	var b strings.Builder

	for _, l := range lines[:last+1] {
		b.WriteString(l)
	}

	// The printer trims the "\n" after the last pad, and the "\n" of the
	// empty line that the blank line stands for.
	if kept > 0 {
		b.WriteString(strings.Repeat(pad+ending, kept-1) + pad)
	}

	b.WriteString(strings.Repeat("\n", empty-kept+min(kept, 1)) + tail)

	return b.String()
}

// EndsAtContent reports whether the text of the content of a block scalar
// ends at its last line with content. An empty line then does not follow
// that line. Origin is the text, and value is the value of the scalar.
//
// The last line with content must end with a line ending. A final line
// without a line ending can follow it, because that final line holds the
// spaces before the next token. EndsAtContent reports false for a value
// that holds only spaces and line breaks.
func EndsAtContent(origin, value string) bool {
	indent, ok := Indent(origin, value)
	if !ok {
		return false
	}

	lines := slices.Collect(lineend.Lines(origin))

	last := lastContent(lines, indent)
	if last < 0 || lineend.Trim(lines[last]) == lines[last] {
		return false
	}

	// A final line without a line ending holds the spaces before the next
	// token, and it does not hold content.
	rest := lines[last+1:]

	return len(rest) == 0 || len(rest) == 1 && lineend.Trim(rest[0]) == rest[0]
}

// Bare removes the spaces from each empty line after the last line with
// content in text, and returns the result. Text is the text of the content
// of a block scalar, and indent is its indentation, as [Indent] returns it.
// An empty line holds at most indent spaces and a line ending. A final line
// without a line ending keeps its spaces.
func Bare(text string, indent int) string {
	lines := slices.Collect(lineend.Lines(text))
	last := lastContent(lines, indent)

	var b strings.Builder

	for i, l := range lines {
		if i > last && lineend.Trim(l) != l {
			l = l[len(lineend.Trim(l)):]
		}

		b.WriteString(l)
	}

	return b.String()
}

// lastContent returns the index of the last line of lines that holds
// content, or -1 when no line does. A line with content holds a character
// other than a space, or more spaces than indent.
func lastContent(lines []string, indent int) int {
	for i, l := range slices.Backward(lines) {
		text := lineend.Trim(l)
		if strings.Trim(text, " ") != "" || len(text) > indent {
			return i
		}
	}

	return -1
}

// spaces returns the number of spaces that start s.
func spaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}
