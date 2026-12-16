package blankline

import (
	"slices"
	"strings"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
)

// Indent returns the indentation of the content of a block scalar, the
// spaces that start each of its lines and that its value leaves out.
// Origin is the text of the content, and value is the value of the scalar.
// Indent finds the indentation from the first line of origin that holds a
// character other than a space. Each line before it reads as one line
// break of the value. So the line of the value at the same index starts
// with the content of that line. Indent reports false for a value that
// holds only spaces and line breaks.
func Indent(origin, value string) (int, bool) {
	lines := slices.Collect(lineend.Lines(origin))
	values := strings.Split(value, "\n")

	first := slices.IndexFunc(lines, func(l string) bool { return strings.Trim(lineend.Trim(l), " ") != "" })
	if strings.Trim(value, " \n") == "" || first < 0 || first >= len(values) {
		return 0, false
	}

	return spaces(lines[first]) - spaces(values[first]), true
}

// Keep returns origin, the text of the content of a block scalar with the
// keep indicator "+", with the indentation that [Indent] returns on each
// empty line after its last line with content. The printer then writes
// each of those lines. Value is the value of the scalar. Blank reports
// whether the printer writes a blank line after the scalar, as [After]
// finds it. That blank line stands for the last empty line, so the last
// empty line keeps a bare "\n", which the printer trims. A line with
// content holds a character other than a space, or more spaces than the
// indentation.
//
// The text keeps its count of line breaks, and its text up to the end of
// the last line with content. Keep returns origin as it is for a scalar
// with no indentation, such as one at column 0 of a document. A space
// there makes a line of content. It also returns origin as it is for a
// value that holds only spaces and line breaks.
func Keep(origin, value string, blank bool) string {
	indent, ok := Indent(origin, value)
	if !ok || indent <= 0 {
		return origin
	}

	lines := slices.Collect(lineend.Lines(origin))
	last := lastContent(lines, indent)

	// The empty lines follow last, each with a line ending. A final line
	// without a line ending holds only spaces, and it stays as it is.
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

	// The printer trims the "\n" after the last pad, and the "\n" of each
	// empty line that it does not write.
	if kept > 0 {
		b.WriteString(strings.Repeat(pad+ending, kept-1) + pad)
	}

	b.WriteString(strings.Repeat("\n", empty-kept+min(kept, 1)) + tail)

	return b.String()
}

// EndsAtContent reports whether the text of the content of a block scalar
// ends at its last line with content. Origin is that text, and value is
// the value of the scalar. That line must end with a line ending, and only
// a final line without a line ending can follow it. Such a final line
// holds the spaces before the next token. The scalar then does not hold
// any empty line after its last line with content. EndsAtContent reports
// false for a value that holds only spaces and line breaks.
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

// Bare returns text, the text of the content of a block scalar, with each
// empty line after its last line with content made bare. Indent is the
// indentation of the scalar, as [Indent] returns it. An empty line holds a
// line ending after indent spaces or fewer. A final line without a line
// ending keeps its spaces.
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
// content, a character other than a space or more spaces than indent. It
// returns -1 when no line holds content.
func lastContent(lines []string, indent int) int {
	for i, l := range slices.Backward(lines) {
		text := lineend.Trim(l)
		if strings.Trim(text, " ") != "" || len(text) > indent {
			return i
		}
	}

	return -1
}

// spaces returns the count of the spaces that start s.
func spaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}
