// Package lineend holds the rule for where the scanner of internal/yamlscan
// ends a line.
//
// The scanner advances Position.Line by one on each "\n", "\r\n", and bare
// "\r". Code that cuts text into lines, counts its line breaks, or moves a
// position across it calls this package instead of repeating the rule. Its
// result then matches the positions of the scanner.
//
//	for ln := range lineend.Lines("a\r\nb\rc") {
//		fmt.Printf("%q ", ln) // "a\r\n" "b\r" "c"
//	}
package lineend

import (
	"iter"
	"strings"
	"unicode/utf8"
)

// Lines yields the lines of s. It cuts each line after its line ending,
// which is "\n", "\r\n", or a bare "\r". Each line keeps its line ending.
// When s does not end with a line ending, the last line lacks one. An
// empty s does not yield any lines.
func Lines(s string) iter.Seq[string] {
	return func(yield func(string) bool) {
		start := 0

		for i := range len(s) {
			switch s[i] {
			case '\n':
			case '\r':
				if i+1 < len(s) && s[i+1] == '\n' {
					continue // The "\n" of a CRLF ends the line.
				}

			default:
				continue
			}

			if !yield(s[start : i+1]) {
				return
			}

			start = i + 1
		}

		if start < len(s) {
			yield(s[start:])
		}
	}
}

// CountBreaks returns the number of line breaks in s. It counts "\r\n",
// "\n", and a bare "\r" as one break each.
func CountBreaks(s string) int {
	return strings.Count(s, "\n") + strings.Count(s, "\r") - strings.Count(s, "\r\n")
}

// Advance returns the line and column where s ends when it starts at line
// and col. A line break moves the position to column 1 of the next line,
// and any other rune moves it one column to the right.
func Advance(line, col int, s string) (int, int) {
	for ln := range Lines(s) {
		text := strings.TrimRight(ln, "\r\n")
		if len(text) < len(ln) {
			line, col = line+1, 1

			continue
		}

		col += utf8.RuneCountInString(text)
	}

	return line, col
}

// Trim returns s without its trailing line ending: "\n", "\r\n", or a bare
// "\r".
func Trim(s string) string {
	return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r")
}
