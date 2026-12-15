package yamlparse_test

import (
	"fmt"
	"strings"
	"testing"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

// BenchmarkParseBytes_CommentCRLF parses inputs with many comments that a
// CRLF ends. ParseBytes finds the line of each comment before a "?" or a
// ":" in the input, and the time per comment should stay flat as the
// count grows.
func BenchmarkParseBytes_CommentCRLF(b *testing.B) {
	inputs := map[string]func(i int) string{
		"comment above a key indicator": func(i int) string {
			return fmt.Sprintf("# c\r\n? k%d\r\n: v\r\n", i)
		},
		"comment after a value": func(i int) string {
			return fmt.Sprintf("a%d: 1 # c\r\n", i)
		},
		"comment that a CR ends": func(i int) string {
			return fmt.Sprintf("a%d: 1 # c\r", i)
		},
	}

	for name, line := range inputs {
		for _, n := range []int{1000, 10000} {
			var sb strings.Builder

			for i := range n {
				sb.WriteString(line(i))
			}

			src := []byte(sb.String())

			b.Run(fmt.Sprintf("%s %d", name, n), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))

				for b.Loop() {
					_, err := yamlparse.ParseBytes(src, 0)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkParseBytes_QuoteTab parses inputs with many double-quoted
// scalars that hold a tab. Go-yaml's lexer skips a rune after each such
// scalar. So ParseBytes lexes the input again with a space after each
// such scalar for each skipped rune. A skipped line break hides the next
// scalar from the first search. The inputs with a scalar on each line
// hold such a scalar after each skipped line break. The lexer skips the
// opening quote of each scalar after the first in the inputs of entries
// without a space and of adjacent scalars. ParseBytes guesses the pads
// of those scalars, so each input takes two lexes, not one for each
// scalar. YAML refuses the adjacent scalars.
//
// The lexer of go-yaml takes longer per scalar on a longer line. The
// first lex of the input with a scalar on each line skips each line
// break, so it reads that input as one long line. That input and the
// inputs on one line take longer per byte as the count grows. Only the
// time per byte of the input with a flow entry on each line should stay
// flat.
func BenchmarkParseBytes_QuoteTab(b *testing.B) {
	inputs := map[string]struct {
		start, end string
		item       func(i int) string
		// Whether ParseBytes refuses the input.
		refused bool
	}{
		"tab before text": {
			start: "k: [",
			end:   "1]\n",
			item: func(i int) string {
				return fmt.Sprintf("\"a\tb%d\" , ", i)
			},
		},
		"tab after the opening quote": {
			start: "k: [",
			end:   "1]\n",
			item: func(i int) string {
				return fmt.Sprintf("\"\t%d\" , ", i)
			},
		},
		"scalar on each line": {
			item: func(i int) string {
				return fmt.Sprintf("k%d: \"a\tb\"\n", i)
			},
		},
		"flow entry on each line": {
			start: "k: [\n",
			end:   "]\n",
			item: func(i int) string {
				return fmt.Sprintf("  \"a\tb%d\",\n", i)
			},
		},
		"entries without a space": {
			start: "k: [",
			end:   "1]\n",
			item: func(int) string {
				return "\"a\tb\tc\","
			},
		},
		"adjacent scalars": {
			end: "\n",
			item: func(int) string {
				return "\"a\tb\""
			},
			refused: true,
		},
	}

	for name, input := range inputs {
		for _, n := range []int{1000, 4000} {
			var sb strings.Builder

			sb.WriteString(input.start)

			for i := range n {
				sb.WriteString(input.item(i))
			}

			sb.WriteString(input.end)

			src := []byte(sb.String())

			b.Run(fmt.Sprintf("%s %d", name, n), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))

				for b.Loop() {
					_, err := yamlparse.ParseBytes(src, 0)
					if (err != nil) != input.refused {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkParseBytes_QuoteCRLFInLexerError parses inputs with a long
// double-quoted scalar that a document marker stops. ParseBytes reads the
// scalar again to find the line of the error. The time per byte should
// stay flat as the scalar grows, and the CRLF form of an input should
// take about as long as its LF form.
func BenchmarkParseBytes_QuoteCRLFInLexerError(b *testing.B) {
	rows := map[string]func(n int) string{
		"escaped quotes": func(n int) string {
			return strings.Repeat(`\"`, n)
		},
		"hex escapes of quotes": func(n int) string {
			return strings.Repeat(`\x""`, n/2)
		},
	}

	for name, row := range rows {
		for _, n := range []int{1000, 10000} {
			for form, nl := range map[string]string{"LF": "\n", "CRLF": "\r\n"} {
				src := []byte("a: \"" + row(n) + nl + row(n) + nl + "---" + nl + "\"" + nl)

				b.Run(fmt.Sprintf("%s %s %d", name, form, n), func(b *testing.B) {
					b.ReportAllocs()
					b.SetBytes(int64(len(src)))

					for b.Loop() {
						_, err := yamlparse.ParseBytes(src, 0)
						if err == nil {
							b.Fatal("want an error")
						}
					}
				})
			}
		}
	}
}

// BenchmarkParseBytes_PlainScalarTab parses long flow sequences on one
// line, with and without plain scalars that hold a tab. ParseBytes finds
// each such scalar at its column to count its tabs in the positions. The
// time per byte should stay flat as the line grows.
func BenchmarkParseBytes_PlainScalarTab(b *testing.B) {
	entries := map[string]func(i int) string{
		"no tab": func(int) string {
			return "abcd"
		},
		"tab in the first entry": func(i int) string {
			if i == 0 {
				return "a\tb"
			}

			return "abcd"
		},
		"tab in each entry": func(int) string {
			return "a\tb"
		},
	}

	for name, entry := range entries {
		for _, n := range []int{1000, 10000, 100000} {
			items := make([]string, n)
			for i := range items {
				items[i] = entry(i)
			}

			src := []byte("[" + strings.Join(items, ", ") + "]\n")

			b.Run(fmt.Sprintf("%s %d", name, n), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))

				for b.Loop() {
					_, err := yamlparse.ParseBytes(src, 0)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkParseBytes_BlankTab parses long flow sequences on one line,
// with a space or a tab after each comma. ParseBytes counts each tab
// before a token in the columns of the tokens. The time per byte should
// stay flat as the line grows.
func BenchmarkParseBytes_BlankTab(b *testing.B) {
	seps := map[string]string{
		"space": ", ",
		"tab":   ",\t",
	}

	for name, sep := range seps {
		for _, n := range []int{1000, 10000, 100000} {
			items := make([]string, n)
			for i := range items {
				items[i] = "abcd"
			}

			src := []byte("[" + strings.Join(items, sep) + "]\n")

			b.Run(fmt.Sprintf("%s %d", name, n), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))

				for b.Loop() {
					_, err := yamlparse.ParseBytes(src, 0)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
