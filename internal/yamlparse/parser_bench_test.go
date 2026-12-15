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
