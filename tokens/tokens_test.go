package tokens_test

import (
	"cmp"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// collectGroups collects the groups of seq.
func collectGroups(seq iter.Seq2[int, token.Tokens]) []token.Tokens {
	var result []token.Tokens

	for _, tks := range seq {
		result = append(result, tks)
	}

	return result
}

// collectReset collects the groups of seq with their positions reset.
func collectReset(seq iter.Seq2[int, token.Tokens]) []token.Tokens {
	var result []token.Tokens

	for _, tks := range seq {
		result = append(result, tokens.ResetPositions(tks))
	}

	return result
}

var (
	// Sources that both numericEscapes and positionCases hold.
	openScalarAtHeader = stringtest.LinesLF(
		`a: "caf\u00e9`,
		"---",
		"b: 1",
	)
	cutEscapeAtHeader = stringtest.LinesLF(
		`a: "\x1"`,
		"---",
		"b: 1",
	)
	unknownEscapeOnLaterLine = stringtest.LinesLF(
		`name: "caf\u00e9`,
		`  x \d"`,
		"next: 1",
	)

	// NumericEscapes holds sources with a "\x", "\u", or "\U" escape in a
	// double-quoted scalar.
	numericEscapes = map[string]string{
		"hex escape":            `a: "x\x41"` + "\n",
		"short unicode escape":  `a: "x\u0041"` + "\n",
		"long unicode escape":   `a: "x\U00000041"` + "\n",
		"text after the escape": `a: "x\x41 b"` + "\n",
		"flow mapping":          `m: {a: "\u00e9", b: xx}` + "\n",
		"trailing comment":      `a: "\u00e9" # c` + "\n",
		"multi-line scalar": stringtest.LinesLF(
			`a: "x\x41`,
			`  b c"`,
			"c: 1",
		),
		"surrogate pair":                  `a: "\uD83D\uDE00"` + "\n",
		"escaped quote before the escape": `a: "\"\u00e9"` + "\n",
		"hex escape over a quote":         `a: "\x"b"` + "\n",
		"escape the lexer keeps":          `a: "x\ty"` + "\n",
		"short unicode escape swallows the quote": stringtest.LinesLF(
			`a: "\u12"`,
			"b: 1",
			"c: 2",
			"d: 3",
		),
		"hex escape swallows the quote": stringtest.LinesLF(
			`a: "\x4"`,
			"b: 1",
		),
		"unicode escape one digit short": stringtest.LinesLF(
			`name: "caf\u00e"`,
			"age: 3",
		),
		"escape swallows the quote at the end": `a: "\x4"`,
		"escape swallows the quote and a cr": stringtest.LinesCRLF(
			`a: "\u12"`,
			"b: 1",
		),
		"escape swallows the quote before blank lines": stringtest.LinesLF(
			`a: "\u12"`,
			"b: 1",
			"  ",
			"",
		),
		"escape swallows the quote of the whole source": `"\x4"` + "\n",
		"unicode escape cut short by the end":           `a: "\u: 1`,
		"long unicode escape cut short by the end":      `"\U: \U`,
		"unicode escape cut short before the quote":     `a: "\u1"` + "\n",
		"high surrogate without a low one": stringtest.LinesLF(
			`a: "\uD83Dxx"`,
			"b: 1",
		),
		"escape cut short on a later line": stringtest.LinesLF(
			`a: "x`,
			`  \u1"`,
		),
		"escape cut short after an escaped backslash": `a: "\\\u"`,
		"open scalar cut at a header":                 openScalarAtHeader,
		"open scalar cut at a document end": stringtest.LinesLF(
			`a: "x\x41`,
			"...",
			"b: 1",
		),
		"open scalar cut at a header after an escape code that holds its next rune": stringtest.LinesLF(
			`a: "caf\u00e9e`,
			"---",
			"b: 1",
		),
		"open scalar cut at a header after a hex escape that holds its next rune": stringtest.LinesLF(
			`a: "x\x4ee`,
			"---",
			"b: 1",
		),
		"open scalar cut at a header after a surrogate pair": stringtest.LinesLF(
			`a: "\uD83D\uDE00D`,
			"---",
			"b: 1",
		),
		"open scalar cut at a header in a CRLF file": stringtest.LinesCRLF(
			`a: "caf\u00e9`,
			"---",
			"b: 1",
		),
		"open scalar cut at a header after a tag": stringtest.LinesLF(
			`a: !!str "caf\u00e9`,
			"---",
			"b: 1",
		),
		"open scalar cut at a header after trailing spaces": stringtest.LinesLF(
			`a: "caf\u00e9   `,
			"---",
			"b: 1",
		),
		"hex escape swallows the quote before a header": cutEscapeAtHeader,
		"hex escape swallows the quote before a document end": stringtest.LinesLF(
			`a: "\x1"`,
			"...",
			"b: 1",
		),
		"unicode escape swallows the quote and a cr before a header": stringtest.LinesCRLF(
			`a: "\u12"`,
			"---",
			"b: 1",
		),
		"hex escape swallows the quote and a space before a header": stringtest.LinesLF(
			`a: "\x" `,
			"---",
			"b: 1",
		),
		"unicode escape swallows a sequence entry before a header": stringtest.LinesLF(
			`"\u`,
			"- b",
			"---",
		),
		"escaped backslash before a header": stringtest.LinesLF(
			`a: "\\`,
			"---",
			"b: 1",
		),
		"escaped backslashes on two lines before a header": stringtest.LinesLF(
			`{a: "\\`,
			"\t"+`\\`,
			"---",
		),
		"escape cut short after a unicode escape":                       `a: "\u00e9\u"`,
		"escape cut short after an escaped backslash before hex digits": `k: "\x41\\x41\u"` + "\n",
		"long escape that takes a header before a second header": stringtest.LinesLF(
			`k: "\U12\"`,
			"---",
			"",
			"---",
			"",
			"b: 1",
		),
		"unknown escape after an escape": `a: "caf\u00e9 \d"` + "\n",
		"unknown escape on a later line": unknownEscapeOnLaterLine,
		"unknown escape after a comment": stringtest.LinesLF(
			"a: # c",
			`  "caf\u00e9 \d"`,
			"b: 1",
		),
		"escape cut short after an escape": `a: "caf\u00e9 \u1"` + "\n",
	}

	// DroppedLineBreaks holds sources with line breaks that the lexer
	// drops.
	droppedLineBreaks = map[string]struct {
		input string
	}{
		"key after a flow sequence": {
			input: stringtest.LinesLF(
				"tags: [a, b]",
				"",
				"? key",
				": value",
			),
		},
		"value after a flow mapping": {
			input: stringtest.LinesLF(
				"a: {x: y}",
				"",
				": v",
			),
		},
		"key after a quoted scalar": {
			input: stringtest.LinesLF(
				"a: 'x'",
				"",
				"? b",
				": c",
			),
		},
		"key after an alias": {
			input: stringtest.LinesLF(
				"a: *x",
				"",
				"? b",
			),
		},
		"key after an empty value": {
			input: stringtest.LinesLF(
				"a:",
				"",
				"? b",
				": c",
			),
		},
		"key after a document header": {
			input: stringtest.LinesLF(
				"---",
				"",
				"? b",
			),
		},
		"key after a line comment": {
			input: stringtest.LinesLF(
				"a: 1 # note",
				"",
				"? k",
			),
		},
		"key after a comment": {
			input: stringtest.LinesLF(
				"# c",
				"",
				"? k",
			),
		},
		"key after a blank line": {
			input: stringtest.LinesLF(
				"",
				"? k",
				": v",
			),
		},
		"key after blank lines": {
			input: stringtest.LinesLF(
				"",
				"",
				"? b",
				": c",
			),
		},
		"nested key after a flow sequence": {
			input: stringtest.LinesLF(
				"a:",
				"  b: [x]",
				"",
				"  ? k",
				"  : v",
			),
		},
		"crlf key after a comment": {
			input: stringtest.LinesCRLF(
				"# c",
				"",
				"? k",
			),
		},
		"plain scalar after a blank line of spaces": {
			input: stringtest.LinesLF(
				"t: \"a\tb\"",
				"  ",
				"  r'",
				"- e",
			),
		},
		"plain scalar after blank lines of spaces": {
			input: stringtest.LinesLF(
				"t: \"a\tb\"",
				"  ",
				"  ",
				"  r'",
				"- e",
			),
		},
		"key after blank lines of spaces": {
			input: stringtest.LinesLF(
				"a: \"t\tb\"",
				"  ",
				"  ",
				"c: 1",
			),
		},
		"comment after blank lines of spaces": {
			input: stringtest.LinesLF(
				"a: \"t\tb\"",
				"  ",
				"  ",
				"# c",
				"d: 1",
				"e: 2",
			),
		},
		"crlf key after a blank line the lexer rewrites": {
			// The lexer refuses the blank line that a tab opens, and it
			// turns the CRLF in front of that line into "\n". The copy of
			// the scanner keeps the CRLF.
			input: stringtest.LinesCRLF(
				"x:",
				"  a: \"t\tb\"",
				" \t",
				"  ",
				"? b",
			),
		},
		"key after blank lines of spaces after bare crs": {
			input: stringtest.LinesLF(
				"k: \"\t\"\r ",
				"\r ",
				"c: 1",
			),
		},
		"document header after a cut scalar and bare crs": {input: `- "\u\q` + "\r\r \n---\n"},
		"key after a blank line and blank lines of spaces after bare crs": {
			// The lexer reads each "\r", space, and "\n" as one CRLF.
			input: stringtest.LinesLF(
				"",
				"\r ",
				"\r ",
				"key: 1",
			),
		},
		"document end after blank lines of spaces after bare crs": {
			input: stringtest.LinesLF(
				"k:",
				"\r ",
				"\r ",
				"...",
			),
		},
		"key after blank lines of spaces after a comment that ends with a bare cr": {
			// The comment's Origin ends with a bare "\r". A "\n" at the
			// start of the next Origin joins that "\r" into one CRLF.
			input: stringtest.JoinLF(
				"a: 1 # c\r ",
				"\r ",
				"b: 2",
			),
		},
		"scalar after blank lines of spaces after a bare cr comment": {
			input: stringtest.JoinLF(
				"#\r ",
				"\r ",
				"0",
			),
		},
		"key after a bare cr and a line of spaces between tab lines of a quoted scalar": {
			// The lexer reads the "\r", the space, and the "\n" as one
			// CRLF in a token of whitespace alone.
			input: stringtest.LinesLF(
				`a: "x`,
				"\t\r ",
				"\t",
				"",
				"b: 1",
			),
		},
		"closing quote after a bare cr and a line of spaces between tab lines": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\t\r ",
				"\t\"",
				"b: 1",
			),
		},
		"key after a bare cr and a line of spaces between tab lines of plain text": {
			input: stringtest.LinesLF(
				"a: x",
				"\t\r ",
				"\t",
				"",
				"b: 1",
			),
		},
		"value after a comment that ends with a crlf the lexer cuts": {input: "#\r\n:"},
		"value after a line of spaces after a bare cr comment":       {input: "#\r \n:"},
		"key after a blank line with a tab": {
			// The scalar's Origin ends with the blank line. The parser
			// rejects a key whose Origin holds a tab in front of a line
			// break.
			input: stringtest.LinesLF(
				"a: \"t\tb\"",
				" \t",
				"b: 1",
			),
		},
		"key after trailing spaces the lexer drops": {
			// The lexer drops the spaces after the flow mapping and makes
			// an invalid token of the blank line, whose indentation must
			// not repeat.
			input: stringtest.LinesLF(
				"{a: b}  ",
				" \t",
				"? k",
			),
		},
	}

	// DroppedWhitespace holds sources with whitespace that the lexer
	// drops.
	droppedWhitespace = map[string]struct {
		input string
	}{
		"space before a colon after quoted flow keys":    {input: `{"a" : 1, "b" : "x"}` + "\n"},
		"space before a colon after an alias key":        {input: "&a a : 1\n*a : 2\n"},
		"space before a colon after a single-quoted key": {input: "'a' : 1\n"},
		"nested explicit key": {
			input: stringtest.LinesLF(
				"a:",
				"  ? zz",
				"  : x",
			),
		},
		"explicit key in a sequence entry": {
			input: stringtest.LinesLF(
				"- ? earth",
				"  : blue",
			),
		},
		"explicit key after a document header": {
			input: stringtest.LinesLF(
				"x: 1",
				"---",
				"",
				"",
				"? a",
				": b",
			),
		},
		"explicit key after a comment": {
			input: stringtest.LinesLF(
				"# c",
				"",
				"? b",
				": c",
			),
		},
		"crlf explicit key after a comment": {
			input: stringtest.LinesCRLF(
				"# c",
				"",
				"? b",
			),
		},
		"trailing tab":                          {input: "a: 1\t\nb: 2\n"},
		"trailing spaces after a value":         {input: "a: 1   \nb: 2\n"},
		"trailing spaces after a quoted scalar": {input: "a: 'x'   \nb: 1\n"},
		"trailing spaces after an anchor": {
			input: stringtest.LinesLF(
				"a: &k   ",
				"  b: 1",
			),
		},
		"trailing spaces after a tag": {
			input: stringtest.LinesLF(
				"a: !t   ",
				"  b: 1",
			),
		},
		"trailing spaces after a flow sequence": {input: "a: [1, 2]   \nb: 2\n"},
		"blank line of spaces": {
			input: stringtest.LinesLF(
				"a: 1",
				"   ",
				"b: 2",
			),
		},
		"blank line of spaces after a document end": {
			input: stringtest.LinesLF(
				"a: 1",
				"...",
				"  ",
				"b: 2",
			),
		},
		"blank line of spaces in a plain scalar": {
			input: stringtest.LinesLF(
				"a: plain",
				"   ",
				"  multi",
				"b: 2",
			),
		},
		"blank line with a tab before the first key": {input: " \t\na: 1\n"},
		"blank line of spaces after a bare cr":       {input: "\r \na: 1\n"},
		"blank lines of spaces after a bare cr in a mapping": {
			input: stringtest.LinesLF(
				"a:\r  \r ",
				"  b: 2",
			),
		},
		// The go-yaml lexer ends a tag that ends its line with the line
		// ending and opens the next token with it again.
		"line ending the lexer repeats after a tag": {
			input: stringtest.LinesLF(
				"u: !t",
				"  v: 1",
			),
		},
		"line ending the lexer repeats after a tag in a crlf source": {
			input: stringtest.LinesCRLF(
				"u: !t",
				"  v: 1",
			),
		},
		"line ending the lexer repeats after a tag before a bare cr": {input: "u: !t\r  v: 1\r"},
		"blank line after a line ending the lexer repeats": {
			input: stringtest.LinesLF(
				"a: !t",
				"  ",
				"  b: 1",
			),
		},
		"blank line after a crlf the lexer repeats": {
			input: stringtest.LinesCRLF(
				"a: !t",
				"  ",
				"  b: 1",
			),
		},
		"line ending the lexer repeats after a block scalar header": {
			// The lexer makes an invalid token of the header and the text
			// after it, and repeats the line ending that closes it.
			input: stringtest.LinesLF(
				"a: | x",
				"  b",
			),
		},
		"bad block header at the end": {
			// The go-yaml lexer repeats the header's last rune as a token
			// of its own when a line ending does not follow.
			input: "key: >foo",
		},
		"bad block header and comment at the end": {input: "k: |ab # c"},
		"bad block header in a later entry": {
			// The line ending after the first header repeats as well.
			input: "- |ab\n- |ab",
		},
		"text after a block scalar header at the end": {
			// The go-yaml lexer reads the last rune of the text a second
			// time.
			input: "key: |abc",
		},
		"text after a folded scalar header at the end": {input: "a: >x y"},
		"lone tag marker at the end": {
			// The lexer does not emit a tag that ends the source, but
			// Tokenize does.
			input: "a: !",
		},
		"lone tag marker on the last line":           {input: "a: b\n!"},
		"named tag at the end":                       {input: "a: !t"},
		"secondary tag at the end":                   {input: "a: !!str"},
		"named tag on the last line":                 {input: "a:\n!t"},
		"named tag on the line after a plain scalar": {input: "a: b\n!t"},
		"tag before a flow end at the end":           {input: "[!t]"},
		"tag before a comma in a flow collection":    {input: "[!t,"},
		"tag holding a brace at the end": {
			// The lexer keeps the tag's text as an invalid token.
			input: "a: !t}",
		},
		"named tag before a trailing space":            {input: "a: !t "},
		"alias after a block scalar header at the end": {input: "|*x"},
		"bad block header ending in a double quote": {
			// The lexer makes an invalid token of the repeated quote.
			input: `key: >"quoted"`,
		},
		"bad block header ending in a single quote":    {input: "key: |'x'"},
		"bad block header ending in an at sign":        {input: "k: |a@"},
		"bad block header ending in a backtick":        {input: "k: |a`"},
		"bad header ending in a quote after a comment": {input: "# c\nb: |ab'"},
		"bad block header holding a quoted word":       {input: `key: |a"b"`},
		"reserved indicators in a row at the end": {
			// Two invalid tokens that do not follow a block scalar header
			// both hold text of the source.
			input: ": @@",
		},
		"reserved indicators in a row in a sequence entry": {input: "- @@"},
		"backticks in a row at the end":                    {input: "key: ``"},
		"bad tags in a row after a document end":           {input: "... !}!}"},
		"bad tags in a row after a document header":        {input: "--- !}!}"},
		"bad tags in a row after a flow sequence":          {input: "[{:[]!}!}"},
	}

	// PositionCases holds sources and the position of each of their
	// tokens.
	positionCases = map[string]struct {
		input string
		want  []string
	}{
		"trailing spaces after a value": {
			input: stringtest.LinesLF(
				"a: 1   ",
				"b: 2",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:1:9", "2:2:10", "2:4:12"},
		},
		"header after a comment": {
			input: stringtest.LinesLF(
				"# comment",
				"---",
				"b: two",
			),
			want: []string{"1:1:1", "2:1:11", "3:1:15", "3:2:16", "3:4:18"},
		},
		"value after a tag": {
			input: stringtest.JoinLF(
				"t: !!str s",
				"...",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "1:10:10", "2:1:12"},
		},
		"value after a tag before a truncated last token": {
			// The lexer places a token one rune short after a tag. When
			// the last token's text is not in the source, every position
			// must still move to where the source holds the text.
			input: stringtest.LinesLF(
				"a: !!str x",
				`name: "Caf\u00e9"`,
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "1:10:10", "2:1:12", "2:5:16", "2:7:18"},
		},
		"block scalar at the end": {
			input: stringtest.LinesLF(
				"k: |",
				"    hello",
				"    world",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:5:10"},
		},
		"block scalar with repeated lines": {
			input: stringtest.LinesLF(
				"k: |",
				"  a",
				"  a",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:8"},
		},
		"block scalar followed by content": {
			input: stringtest.LinesLF(
				"k: |",
				"  a",
				"  b",
				"z: 1",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:8", "4:1:14", "4:2:15", "4:4:17"},
		},
		"block scalar followed by a header": {
			input: stringtest.LinesLF(
				"k: |",
				"  a",
				"---",
				"z: 1",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:8", "3:1:10", "4:1:14", "4:2:15", "4:4:17"},
		},
		"block scalar holding a comment and a key": {
			input: stringtest.LinesLF(
				"k: |",
				"  a",
				"",
				"  # c",
				"  z: 1",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:8"},
		},
		"empty block scalar": {
			input: stringtest.LinesLF(
				"a: |",
				"b: 1",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:1:6", "2:1:6", "2:2:7", "2:4:9"},
		},
		"comment in a CRLF file": {
			input: stringtest.LinesCRLF(
				"key: value",
				"# c",
				"next: 1",
			),
			want: []string{"1:1:1", "1:4:4", "1:6:6", "2:1:13", "3:1:18", "3:5:22", "3:7:24"},
		},
		"block scalar in a CRLF file": {
			input: stringtest.LinesCRLF(
				"a: 1",
				"b: |",
				"  x",
				"  y",
				"c: 3",
			),
			want: []string{
				"1:1:1",
				"1:2:2",
				"1:4:4",
				"2:1:7",
				"2:2:8",
				"2:4:10",
				"3:3:15",
				"5:1:23",
				"5:2:24",
				"5:4:26",
			},
		},
		"sequence after a tag and a blank line": {
			input: stringtest.LinesLF(
				"a: !!seq",
				"",
				"  - b",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "3:3:13", "3:5:15"},
		},
		"tab between key and value": {
			input: "a:\t1\n",
			want:  []string{"1:1:1", "1:2:2", "1:4:4"},
		},
		"wide runes": {
			input: stringtest.LinesLF(
				"a: 日本 x",
				"b: é",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:1:9", "2:2:10", "2:4:12"},
		},
		"key after a truncated escape": {
			// The go-yaml lexer cuts "x41" out of the Origin. The copy of
			// the scanner keeps it, so the key sits after the whole
			// scalar, not inside it where "c" also appears.
			input: stringtest.LinesLF(
				`a: "x\x41 b c"`,
				"c: 2",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:1:16", "2:2:17", "2:4:19"},
		},
		"escape after a tag": {
			input: stringtest.LinesLF(
				`name: !!str "Caf\u00e9"`,
				"age: 3",
			),
			want: []string{"1:1:1", "1:5:5", "1:7:7", "1:13:13", "2:1:25", "2:4:28", "2:6:30"},
		},
		"escape after a tag in a CRLF file": {
			input: stringtest.LinesCRLF(
				`name: !!str "Caf\u00e9"`,
				"age: 3",
			),
			want: []string{"1:1:1", "1:5:5", "1:7:7", "1:13:13", "2:1:26", "2:4:29", "2:6:31"},
		},
		"escaped key after an escaped value": {
			input: stringtest.LinesLF(
				`a: "\u00e9"`,
				`"\u00e8": 1`,
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:1:13", "2:9:21", "2:11:23"},
		},
		"escape after a comment": {
			input: stringtest.LinesLF(
				"m:",
				"  # c",
				`  "\u00e9": 1`,
				"  b: 2",
			),
			want: []string{"1:1:1", "1:2:2", "2:3:6", "3:3:12", "3:11:20", "3:13:22", "4:3:26", "4:4:27", "4:6:29"},
		},
		"tab indentation": {
			// The invalid token of the tab holds the ":", and the value
			// starts after it.
			input: stringtest.LinesLF(
				"\ta: 1",
				"b: 2",
				"c: 3",
			),
			want: []string{"1:2:2", "1:5:5", "2:2:8", "2:4:10", "3:1:12", "3:2:13", "3:4:15"},
		},
		"unicode escape cut short by the end": {
			// The lexer reads the backslash into the invalid token for the
			// scalar and again into the token after it.
			input: `a: "\u: 1`,
			want:  []string{"1:1:1", "1:2:2", "1:4:4", "1:5:5", "1:7:7", "1:9:9"},
		},
		"long unicode escape cut short by the end": {
			input: `"\U: \U`,
			want:  []string{"1:1:1", "1:2:2", "1:4:4", "1:6:6"},
		},
		"open scalar cut at a header": {
			// The lexer drops "u00e9" and places the scalar at the header,
			// so the tokens after it must not land inside the escape.
			input: openScalarAtHeader,
			want:  []string{"1:1:1", "1:2:2", "1:4:4", "2:1:15", "3:1:19", "3:2:20", "3:4:22"},
		},
		"unknown escape on a later line": {
			input: unknownEscapeOnLaterLine,
			want:  []string{"1:1:1", "1:5:5", "1:7:7", "2:6:23", "3:1:26", "3:5:30", "3:7:32"},
		},
		"hex escape swallows the quote before a header": {
			// The lexer places the cut scalar at the fault, so its Offset
			// does not show where the tokens after it start.
			input: cutEscapeAtHeader,
			want:  []string{"1:1:1", "1:2:2", "1:4:4", "2:1:10", "3:1:14", "3:2:15", "3:4:17"},
		},
		"escaped line break before a tab line that opens with a backslash": {
			input: stringtest.JoinLF(
				`b: "\`,
				"\t\t\\",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:9"},
		},
		"text on the line after a tab line that swallows its indicator": {
			// The token that the lexer makes of the second tab holds the
			// ":" that ends the line. The token of whitespace alone after
			// it sits on the text of the next line.
			input: stringtest.JoinLF(
				`a: "x`,
				"\t\t:",
				"\t,,",
				"\t",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:9", "3:2:12", "3:2:12"},
		},
		"quote on the line after a tab line that swallows its indicator": {
			input: stringtest.JoinLF(
				`a: "x`,
				"\t\t-",
				"\t\"\r",
				"\t",
			),
			want: []string{"1:1:1", "1:2:2", "1:4:4", "2:3:9", "3:2:12", "3:2:12"},
		},
	}

	// PositionCorpus holds sources for the tests of token positions, such
	// as sources with tokens that the lexer misplaces. Those tests read
	// [positionSources], which adds the sources of [positionCases],
	// [droppedWhitespace], [droppedLineBreaks], and [numericEscapes].
	positionCorpus = map[string]string{
		"mapping":                          "a: 1\nb: two\n",
		"trailing spaces on each line":     "a: 1   \nb: 2  \n",
		"trailing spaces before a comment": "a: 1   # c\nb: 2\n",
		"comments": stringtest.LinesLF(
			"# head",
			"a: 1 # line",
			"# foot",
			"b: 2",
		),
		"tag on a value": "t: !!str s\nu: !!int 1\n",
		"tag before a nested map": stringtest.LinesLF(
			"a: !t",
			"  b: 1",
			"c: 2",
		),
		"anchor and alias": "a: &x 1\nb: *x\n",
		"literal with blank lines": stringtest.LinesLF(
			"k: |",
			"  a",
			"",
			"  b",
			"",
			"z: 1",
		),
		"literal with a blank line of spaces": stringtest.LinesLF(
			"k: |",
			"  a",
			"   ",
			"  b",
			"z: 1",
		),
		"literal with a leading blank line": stringtest.LinesLF(
			"k: |",
			"",
			"  b",
			"z: 1",
		),
		"literal with keep": stringtest.LinesLF(
			"k: |+",
			"  a",
			"",
			"",
			"z: 1",
		),
		"literal with an indent indicator": stringtest.LinesLF(
			"k: |2",
			"   a",
			"  b",
		),
		"literal with a comment after": stringtest.LinesLF(
			"k: |",
			"  a",
			"# c",
			"z: 1",
		),
		"nested literal with a comment after": stringtest.LinesLF(
			"a:",
			"  k: |",
			"    x",
			"",
			"  # c",
			"  z: 1",
		),
		"folded": stringtest.LinesLF(
			"k: >",
			"  a",
			"",
			"  b",
			"",
			"z: 1",
		),
		"empty literal with keep": stringtest.LinesLF(
			"a: |+",
			"",
			"b: 1",
		),
		"literal of spaces before a comment": stringtest.LinesLF(
			"a: |+",
			"  ",
			"# c",
			"b: 1",
		),
		"folded of spaces before a comment": stringtest.LinesLF(
			"a: >+",
			"  ",
			"# c",
			"b: 1",
		),
		"literal of a tab before a comment": stringtest.LinesLF(
			"a: |",
			" \t",
			"# c",
			"b: 1",
		),
		"literal of spaces after a header comment": stringtest.LinesLF(
			"a: |+ # h",
			"  ",
			"# c",
			"b: 1",
		),
		"nested literal of spaces before a comment": stringtest.LinesLF(
			"items:",
			"  - script: |+",
			"      ",
			"    # next",
			"  - b",
		),
		"literal of blank lines before a comment": stringtest.LinesLF(
			"a: |+",
			"  ",
			"",
			"  ",
			"# c",
			"b: 1",
		),
		"crlf literal of spaces before a comment": stringtest.LinesCRLF(
			"a: |+",
			"  ",
			"# c",
			"b: 1",
		),
		"tagged literal of spaces before a comment": stringtest.LinesLF(
			"a: !t |+",
			"  ",
			"# c",
			"b: 1",
		),
		"empty folded before a comment": stringtest.LinesLF(
			"x:",
			"  a: >",
			"  # c",
			"  b: 1",
		),
		"empty folded before spaces and a comment": stringtest.LinesLF(
			"x:",
			"  a: >",
			"    ",
			"  # c",
			"  b: 1",
		),
		"quoted multi-line": stringtest.LinesLF(
			"a: 'x",
			"",
			"  y'",
			"b: 1",
		),
		"double-quoted multi-line": stringtest.LinesLF(
			`c: "x`,
			`  y"`,
			"d: 1",
		),
		"escape in a flow sequence": `[!!str "\u00e9", b]` + "\n",
		"escape in a sequence": stringtest.LinesLF(
			`- !!str "\u00e9"`,
			"- b",
		),
		"escaped scalars in a row": stringtest.LinesLF(
			`a: "\u00e9"`,
			`"\u00e8": "\x41 b"`,
			"c: 1",
		),
		"escape that swallows the quote": stringtest.LinesLF(
			`a: "\u12"`,
			"b: 1",
			"c: 2",
		),
		"plain multi-line": stringtest.LinesLF(
			"a: plain",
			"  multi",
			"b: 2",
		),
		"flow collections": "{a: 1, b: [1, 2]}\n",
		"flow sequence over lines": stringtest.LinesLF(
			"a: [",
			"  1,",
			"  2",
			" ]",
		),
		"sequences": stringtest.LinesLF(
			"- a",
			"- b # c",
			"- - c",
			"  - d",
		),
		"complex key": "? k\n: v\n",
		"directive": stringtest.LinesLF(
			"%YAML 1.2",
			"---",
			"a: 1",
		),
		"several documents": stringtest.LinesLF(
			"a: 1",
			"---",
			"b: 2",
			"...",
			"# tail",
			"c: 3",
		),
		"blank lines": stringtest.LinesLF(
			"a: 1",
			"",
			"",
			"b: 2",
		),
		"key with trailing spaces": "a  : 1\n",
		"wide runes in a key": stringtest.LinesLF(
			"a: 日本 x",
			"b: é",
			"日: 1",
		),
		"crlf tag and quoted": stringtest.LinesCRLF(
			"a: !t",
			"  b: 1",
			"c: 'x",
			"  y'",
		),
		"bare cr":              "a: 1\rb: 2\r",
		"no final line ending": "a: 1\nb: 2",
		"colon after trailing spaces on a quoted key": stringtest.LinesLF(
			`"q" `,
			": 1",
		),
		"colon after a trailing tab on a quoted key": stringtest.LinesLF(
			`"q"`+"\t",
			": 1",
		),
		"colon after a blank line of spaces": stringtest.LinesLF(
			`"q"`,
			"  ",
			": 1",
		),
		"colon after trailing spaces crlf": stringtest.LinesCRLF(
			"'q' ",
			": 1",
		),
		"nested colon after trailing spaces": stringtest.LinesLF(
			`- "q" `,
			"  : 1",
		),
		"colon after trailing spaces on a later key": stringtest.LinesLF(
			"a: 1",
			"'q'  ",
			": 2",
		),
		"blank line of a tab before the first key":             "\t\nb: 1\n",
		"blank line of a space and a tab before the first key": " \t\nb: 1\n",
		"blank line of a tab before a quoted first key":        "\t\n\"b\": 1\n",
		"crlf blank line of a tab before the first key":        "\t\r\nb: 1\r\n",
		"text after a block scalar header in a sequence":       "- |ab\n- |cd",
	}
)

func TestTokenize_TabIndentsQuotedLine(t *testing.T) {
	t.Parallel()

	// When a tab indents a later line of a quoted scalar, the scalar's
	// invalid token ends with the tab. The scan continues after the tab.
	// The joined Origins equal the input, and each token on the tab's line
	// starts past the one before it.
	tcs := map[string]struct {
		input string
	}{
		"double-quoted": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\ty\"",
			),
		},
		"single-quoted": {
			input: stringtest.LinesLF(
				"a: 'x",
				"\ty'",
			),
		},
		"scalars in a row": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\ty\"",
				"b: 'x",
				"\ty'",
				`c: "x`,
				"\ty\"",
			),
		},
		"sequence entry": {
			input: stringtest.LinesLF(
				`- "x`,
				"\ty\"",
			),
		},
		"nested sequence entry": {
			input: stringtest.LinesLF(
				"a:",
				`  - "x`,
				"\ty\"",
			),
		},
		"two tabs": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\t\ty\"",
			),
		},
		"space before the tab": {
			input: stringtest.LinesLF(
				"a:",
				`  b: "x`,
				" \ty\"",
			),
		},
		"after a blank line": {
			input: stringtest.LinesLF(
				"a: 'x",
				"",
				"\ty'",
			),
		},
		"crlf": {
			input: stringtest.LinesCRLF(
				`a: "x`,
				"\ty\"",
			),
		},
		"no final line ending": {
			input: stringtest.JoinLF(
				"0:",
				`"`,
				"\t0",
			),
		},
		"escape code": {
			input: stringtest.LinesLF(
				`a: "caf\u00e9`,
				"\t",
				`  more"`,
				"b: 1",
			),
		},
		"escape code and two lines": {
			input: stringtest.LinesLF(
				`a: "caf\u00e9`,
				"\t",
				"\t",
				`  more"`,
				"b: 1",
			),
		},
		"tab line at the end": {input: stringtest.LinesLF(`a: "x`, "\t")},
		"tab lines at the end": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\t",
				"\t",
			),
		},
		"tab that ends the source": {input: stringtest.JoinLF(`a: "x`, "\t")},
		"dropped text on the tab line": {
			input: stringtest.JoinLF(
				`a: "x`,
				"\t!",
			),
		},
		"dropped text before a bare cr on the tab line": {
			input: stringtest.JoinLF(
				"a: \"\t\t\t]",
				"\t?\r\u00e9>",
				"\t",
			),
		},
		"two tabs on a tab line": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\t\t",
				"\ty\"",
			),
		},
		"two tabs on a single-quoted tab line": {
			input: stringtest.LinesLF(
				"- '",
				"\t\t",
				"\ta'",
			),
		},
		"space after the tab on a tab line": {
			input: stringtest.LinesLF(
				`a: "x`,
				"\t ",
				"\ty\"",
			),
		},
		"two tabs on a crlf tab line": {
			input: stringtest.LinesCRLF(
				`a: "x`,
				"\t\t",
				"\ty\"",
			),
		},
		"three tabs in a nested map": {
			input: stringtest.LinesLF(
				"a:",
				`  b: "x`,
				"\t\t\ty\"",
			),
		},
		"tab lines of two tabs that end the source": {
			input: stringtest.JoinLF(
				`a: "x`,
				"\t\t",
				"\t",
				"\t",
			),
		},
		"tab in the first line of a nested scalar": {
			input: stringtest.LinesLF(
				"a:",
				"  b: \"\tx",
				"\t\t\ty\"",
			),
		},
		"hex escape before a backslash": {
			input: stringtest.LinesLF(
				`a: "c\x41`,
				"\t\\x42\"",
			),
		},
		"escaped line break before a backslash": {
			input: stringtest.LinesLF(
				`a: "x\`,
				"\t\\y\"",
			),
		},
		"escaped line break before two tabs": {
			input: stringtest.JoinLF(
				`b: "\`,
				"\t\t\\",
			),
		},
		"hex escapes on tab lines of two tabs": {
			input: stringtest.JoinLF(
				`:: "`,
				`\x4}`,
				"\t\t\\x4|",
				"\t\t",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tks))
			require.NoError(t, yamltest.ValidateLines(line.NewLines(tks)))

			require.NoError(t, yamltest.ValidateTokenLinks(tks))
		})
	}
}

func TestTokenize_TabAfterBlockTextThatOpensWithQuote(t *testing.T) {
	t.Parallel()

	// Some text follows a block scalar header and opens with a quote. When
	// a tab indents the line after such text, the lexer makes an invalid
	// token of the text that looks like a quoted scalar that it cut at a
	// tab. The joined Origins equal the input, and each token on a line
	// starts past the one before it.
	tcs := map[string]struct {
		input string
	}{
		"unicode escape": {
			input: stringtest.LinesLF(
				"a: |",
				`  "caf\u00e9`,
				"\tsome text \\u00e9",
			),
		},
		"hex escape": {
			input: stringtest.JoinLF(
				"a: |",
				`  "\x`,
				"\tx",
			),
		},
		"unicode escape with space": {
			input: stringtest.JoinLF(
				"|",
				` "\u`,
				"\t \\u",
			),
		},
		"after a blank line": {
			input: stringtest.JoinLF(
				"- |",
				"",
				`"\x`,
				"\tx",
			),
		},
		"folded": {
			input: stringtest.LinesLF(
				"a: >",
				`  "\x41`,
				"\t\tx41",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tks))
			require.NoError(t, yamltest.ValidateLines(line.NewLines(tks)))
		})
	}
}

func TestTokenize_TabInDoubleQuotedScalar(t *testing.T) {
	t.Parallel()

	// Each tab between the text of a double-quoted scalar makes the
	// go-yaml lexer step one rune past the text that it reads. But the
	// copy of the scanner does not step past it. The next scan after the
	// invalid token of such a scalar starts where that token ends. The
	// joined Origins equal the input, and each position names the rune of
	// the source where its token starts.
	tcs := map[string]struct {
		input string
		pos   []string
	}{
		"document header after an unclosed scalar": {
			input: stringtest.LinesLF(
				"\"\t1",
				"---",
				"# c",
			),
			pos: []string{"1:1:1", "2:1:5", "3:1:9"},
		},
		"long escape cut short after a hex escape and a tab": {
			input: `k: "\x41` + "\t" + `\U12"` + "\n",
			pos:   []string{"1:1:1", "1:2:2", "1:4:4", "1:10:10"},
		},
		"high surrogate without a low one after a tab": {
			input: stringtest.LinesLF(
				`- ":`+"\t\t"+`\N\uD83D\u`+"\t"+`"`,
				"b: 1",
			),
			pos: []string{"1:1:1", "1:3:3", "1:9:9", "2:1:20", "2:2:21", "2:4:23"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tks))
			assert.Equal(t, tc.pos, positionsOf(tks))
		})
	}
}

func TestTokenize_NumericEscape(t *testing.T) {
	t.Parallel()

	// The go-yaml lexer drops the code of a "\x", "\u", or "\U" escape
	// from a double-quoted scalar's Origin. The copy of the scanner keeps
	// it, so the joined Origins equal the input. An escape that reads the
	// closing quote as a hex digit leaves the scalar open. The lexer then
	// makes an invalid token of the rest of the source. That token keeps
	// the code too. So does the invalid token of a scalar that the lexer
	// cuts at a "---" or "..." line or at an escape that it rejects. When
	// the lexer abandons a "\u" or "\U" escape, the backslash opens the
	// next token alone.
	for name, input := range numericEscapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yamltest.DumpTokenOrigins(tokens.Tokenize(input))
			assert.Equal(t, input, got)
		})
	}
}

func TestTokenize_FinalBlankLines(t *testing.T) {
	t.Parallel()

	// The stream keeps the blank lines that end the file, even where the
	// go-yaml lexer rewrites the last token, cuts it short, or gives it
	// whitespace alone. The whitespace appears once, so a block scalar
	// header that holds the start of it does not repeat it. The joined
	// Origins equal the input.
	tcs := map[string]struct {
		input string
	}{
		"trailing space inside the last scalar": {
			input: stringtest.LinesLF(
				"description: first line ",
				"  second line",
				"",
			),
		},
		"blank line of spaces inside the last scalar": {
			input: stringtest.LinesLF(
				"description: first",
				"  ",
				"  second",
				"",
			),
		},
		"several final blank lines": {
			input: stringtest.LinesLF(
				"k: plain",
				"   ",
				"  more",
				"",
				"",
			),
		},
		"sequence entry": {
			input: stringtest.LinesLF(
				"- a",
				"  ",
				"  b",
				"",
			),
		},
		"invalid tab token": {
			input: stringtest.LinesLF(
				"a:",
				"\t",
				"",
			),
		},
		"invalid tab token after a header": {
			input: stringtest.LinesLF(
				"a: |",
				"\t",
				"",
			),
		},
		"invalid tab token after a trailing space": {
			input: stringtest.LinesLF(
				"a:",
				"  b: 1 ",
				"\t\t",
				"",
			),
		},
		"invalid tab token after a trailing space crlf": {
			input: "  b: 2 \r\n\t\t\n",
		},
		"invalid tab token after a blank line of spaces": {
			input: stringtest.LinesLF(
				"a:",
				"  b: 1",
				"  ",
				"\t\t",
			),
		},
		"invalid tab token of a space and a tab after a trailing space": {
			input: stringtest.LinesLF(
				"a:",
				"  b: 1 ",
				"\t \t",
			),
		},
		"truncated escape": {
			input: `a: "\x41"` + "\n\n",
		},
		"empty block scalar content": {
			input: "a: |\n\n",
		},
		"empty block scalar content crlf": {
			input: "a: |+\r\n\r\n",
		},
		"empty block scalar in a sequence": {
			input: "- |\n\n",
		},
		"header with trailing spaces": {
			input: stringtest.LinesLF(
				"a: |  ",
				"  ",
				" ",
			),
		},
		"tag ends the file": {input: "a: 1\n!"},
		"tab indentation":   {input: "\ta: 1\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tokens.Tokenize(tc.input)))
		})
	}
}

func TestTokenize_FinalTabToken(t *testing.T) {
	t.Parallel()

	// The last token of each source is the invalid token that the lexer
	// makes of a tab used as indentation. It holds the "-" or ":"
	// indicator after the tab, and it ends with the whitespace that ends
	// the source.
	tcs := map[string]struct {
		input string
		want  string // The Origin of the last token.
		// The token is the only one of the stream.
		alone bool
	}{
		"opening tab swallows a sequence entry":                 {input: "\t-", want: "\t-", alone: true},
		"opening tab swallows a mapping value":                  {input: "\t:", want: "\t:", alone: true},
		"opening tab swallows an entry before a line ending":    {input: "\t-\n", want: "\t-\n", alone: true},
		"opening tab swallows an entry before a blank line":     {input: "\t-\n\n", want: "\t-\n\n", alone: true},
		"opening tab swallows an entry before a trailing space": {input: "\t- ", want: "\t- ", alone: true},
		"opening tab after a space swallows an entry":           {input: " \t-", want: " \t-", alone: true},
		"two opening tabs swallow an entry before a crlf":       {input: "\t\t-\r\n", want: "\t\t-\r\n", alone: true},
		"swallowed sequence entry before a space": {
			input: stringtest.LinesLF(
				"# c",
				"\t- ",
			),
			want: "\t- \n",
		},
		"swallowed mapping value before a space": {
			input: stringtest.LinesLF(
				"# c",
				"\t: ",
			),
			want: "\t: \n",
		},
		"swallowed sequence entry before a tab": {
			input: stringtest.LinesLF(
				"# c",
				"\t-\t",
			),
			want: "\t-\t\n",
		},
		"swallowed sequence entry between bare crs": {input: "# c\r\t- \r", want: "\t- \r"},
		"swallowed mapping values in a nested mapping": {
			input: stringtest.JoinLF(
				"a:",
				"  b: 1:\t:\t: \t",
			),
			want: "\t: \t",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			require.NotEmpty(t, tks)

			if tc.alone {
				require.Len(t, tks, 1)
			}

			last := tks[len(tks)-1]
			assert.Equal(t, token.InvalidType, last.Type)
			assert.Equal(t, tc.want, last.Origin)
		})
	}
}

func TestTokenize_LineEndingRepeat(t *testing.T) {
	t.Parallel()

	// The lexer ends a tag that ends its line with the line ending and
	// opens the next token with it again. It does the same after the
	// invalid token that it makes of text after a block scalar header. The
	// copy of the scanner keeps the line ending in the token that it
	// closes and omits the repeat.
	tcs := map[string]struct {
		input string
		want  []string // The Origins of the token that ends the line and the token after it.
	}{
		"tag":                       {input: "a: !t\nb: 1\n", want: []string{" !t\n", "b"}},
		"tag in a sequence":         {input: "- !t\n- x\n", want: []string{" !t\n", "-"}},
		"tag before a crlf":         {input: "a: !t\r\nb: 1\r\n", want: []string{" !t\r\n", "b"}},
		"tag before a cr":           {input: "a: !t\rb: 1\r", want: []string{" !t\r", "b"}},
		"tag before indent":         {input: "a: !t\n  x\n", want: []string{" !t\n", "  x\n"}},
		"header text":               {input: "a: | x\nb: 1\n", want: []string{" | x\n", "b"}},
		"header text before a crlf": {input: "a: | x\r\nb: 1\r\n", want: []string{" | x\r\n", "b"}},
		"tag before a blank line": {
			input: stringtest.LinesLF(
				"a: !t",
				"  ",
				"b: 1",
			),
			want: []string{" !t\n  \n", "b"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)

			i := slices.IndexFunc(tks, func(tk *token.Token) bool {
				return tk.Type == token.TagType || tk.Type == token.InvalidType
			})
			require.GreaterOrEqual(t, i, 0)
			require.Less(t, i+1, len(tks))

			assert.Equal(t, tc.want, []string{tks[i].Origin, tks[i+1].Origin})
		})
	}
}

func TestTokenize_ByteOrderMark(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The joined Origins, where they differ from the input.
		want string
		// The place of the key b, as yamltest.TokenPlace gives it, when
		// the input holds one.
		place string
	}{
		"start of the stream": {
			input: "\ufeffa: 1\n",
			want:  "a: 1\n",
		},
		"before a comment": {
			input: "\ufeff# c\na: 1\n",
			want:  "# c\na: 1\n",
		},
		"after a comment cr": {
			input: "\ufeff# c\r\ufeffa: 1\r",
			want:  "# c\ra: 1\r",
		},
		"after a document marker": {
			input: stringtest.LinesLF(
				"a: 1",
				"---",
				"\ufeffb: 2",
			),
			want: stringtest.LinesLF(
				"a: 1",
				"---",
				"b: 2",
			),
			place: "b@3:1",
		},
		"after a document marker crlf": {
			input: stringtest.LinesCRLF(
				"a: 1",
				"---",
				"\ufeffb: 2",
			),
			want: stringtest.LinesCRLF(
				"a: 1",
				"---",
				"b: 2",
			),
			place: "b@3:1",
		},
		"after a document marker cr": {
			input: "a: 1\r---\r\ufeffb: 2\r",
			want:  "a: 1\r---\rb: 2\r",
			place: "b@3:1",
		},
		"after a document marker and a comment": {
			input: stringtest.LinesLF(
				"a: 1",
				"--- # c",
				"# d",
				"\ufeffb: 2",
			),
			want: stringtest.LinesLF(
				"a: 1",
				"--- # c",
				"# d",
				"b: 2",
			),
			place: "b@4:1",
		},
		"before a document marker": {
			input: stringtest.LinesLF(
				"\ufeff---",
				"a: 1",
				"\ufeff---",
				"\ufeffb: 2",
			),
			want: stringtest.LinesLF(
				"---",
				"a: 1",
				"---",
				"b: 2",
			),
			place: "b@4:1",
		},
		"after a document end marker": {
			input: stringtest.LinesLF(
				"a: 1",
				"...",
				"\ufeffb: 2",
			),
			want: stringtest.LinesLF(
				"a: 1",
				"...",
				"b: 2",
			),
			place: "b@3:1",
		},
		"after a document end marker cr": {
			input: "a: 1\r...\r\ufeffb: 2\r",
			want:  "a: 1\r...\rb: 2\r",
			place: "b@3:1",
		},
		"inside a document":               {input: "a: 1\n\ufeffb: 2\n"},
		"inside a document mixed endings": {input: "# c\ra: 1\n\ufeffb: 2\n"},
		"after a marker with content":     {input: "--- a\n\ufeffb\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			assert.Equal(t, cmp.Or(tc.want, tc.input), yamltest.DumpTokenOrigins(tks))

			if tc.place == "" {
				return
			}

			idx := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk.Value == "b" })
			require.GreaterOrEqual(t, idx, 0)
			assert.Equal(t, tc.place, yamltest.TokenPlace(tks[idx]))
		})
	}
}

func TestTokenize_InvalidUTF8(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"lone byte": {
			input: "\x85",
			want:  "\uFFFD",
		},
		"each byte of a cut rune": {
			input: "a: \xe2\x82\n",
			want:  "a: \uFFFD\uFFFD\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamltest.DumpTokenOrigins(tokens.Tokenize(tc.input)))
		})
	}
}

func FuzzTokenize(f *testing.F) {
	for _, seed := range []string{
		"",
		"a: 1 # one\nb:\n  - x\n  - {y: z, 'w': \"v\"}\n\n",
		"lit: |2-\n   one\n\n  two \nfold: >+\n  three\n\n",
		"a: \"x\\x41\\u00e9\n\ty\"\nb: 'it''s\n  c'\n",
		"a: &x !!str b \t\nc: *x\n<<: *x\n? d\n: e\n",
		"%YAML 1.2\n---\na\n...\n--- !t\nb: [c\n---\nd",
		"a: 1\r\nb: |\r\n  c\r\n\rd: 2\r",
		"\ufeffa: 1\n---\n\ufeffb: \ufeff2\n-\ufeffb:",
		"a: \xff\xe2\x82\n\x85\x00",
		"  \t \n\t- a\n",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		t.Parallel()

		// The scanner reads each byte that is not UTF-8 as U+FFFD, as the
		// conversion to runes does. Tokenize keeps a byte order mark inside
		// a line as text, so both sides drop every mark.
		want := strings.ReplaceAll(string([]rune(text)), "\ufeff", "")
		got := strings.ReplaceAll(yamltest.DumpTokenOrigins(tokens.Tokenize(text)), "\ufeff", "")
		require.Equal(t, want, got)
	})
}

func TestTokenize_OpenFlowAtMarker(t *testing.T) {
	t.Parallel()

	// The go-yaml lexer keeps its counts of open flow collections across a
	// marker. It reads the documents after an unclosed "{" or "[" as the
	// inside of a flow collection. It misses the flow sequence after a "]"
	// that does not close anything. Each head ends in such a document. The
	// copy of the scanner closes the flow collections at the marker. So
	// the tokens from the marker that opens tail on are those of tail as a
	// source of its own, moved to where tail sits in the input. The tail
	// of many cases is markerAndComma. Its comma reads as a flow indicator
	// while the lexer counts a flow as open.
	markerAndComma := stringtest.LinesLF("---", "k: v, w")

	tcs := map[string]struct {
		head string
		tail string
		// The values of the tokens of tail, for a case that lists them.
		want []string
	}{
		"comma and nested mapping after an open mapping": {
			head: stringtest.LinesLF(
				"name: web",
				"labels: {app: web",
			),
			tail: stringtest.LinesLF(
				"---",
				"name: worker",
				"command: sleep 1, 2",
				"spec:",
				"  replicas: 2",
			),
			want: []string{
				"---",
				"name", ":", "worker",
				"command", ":", "sleep 1, 2",
				"spec", ":", "replicas", ":", "2",
			},
		},
		"comma after an open sequence": {
			head: "a: [b, c\n",
			tail: markerAndComma,
			want: []string{"---", "k", ":", "v, w"},
		},
		"flow sequence after a sequence end that closes nothing": {
			head: "a: ]\n",
			tail: stringtest.LinesLF("---", "x: [a, b]"),
			want: []string{"---", "x", ":", "[", "a", ",", "b", "]"},
		},
		"document end marker": {
			head: "a: [b\n",
			tail: stringtest.LinesLF(
				"...",
				"k:",
				"  r: 2",
				"m: x, y",
			),
			want: []string{"...", "k", ":", "r", ":", "2", "m", ":", "x, y"},
		},
		"content on the line of the marker": {
			head: "a: [b\n",
			tail: "--- v, w\n",
			want: []string{"---", "v, w"},
		},
		"crlf": {
			head: "a: {b\r\n",
			tail: stringtest.LinesCRLF(
				"---",
				"k:",
				"  r: 2",
				"m: x, y",
			),
			want: []string{"---", "k", ":", "r", ":", "2", "m", ":", "x, y"},
		},
		// The lexer counts a CRLF after a comment as two lines, so its own
		// Line for the marker is two lines late here.
		"crlf after comments": {
			head: stringtest.LinesCRLF(
				"a: [b # one",
				"# two",
			),
			tail: stringtest.LinesCRLF("---", "k: v, w"),
			want: []string{"---", "k", ":", "v, w"},
		},
		"bare cr": {
			head: "a: {b\r",
			tail: "---\rk: v, w\r",
			want: []string{"---", "k", ":", "v, w"},
		},
		"text of several bytes ahead of the marker": {
			head: "é: [ü,\n",
			tail: markerAndComma,
			want: []string{"---", "k", ":", "v, w"},
		},
		"blank lines ahead of the marker": {
			head: stringtest.LinesLF(
				"a: {b",
				"",
				"  ",
			),
			tail: markerAndComma,
			want: []string{"---", "k", ":", "v, w"},
		},
		"indicator after a tab inside the flow": {
			// The invalid token of the tab holds the ":".
			head: "{\t: \n",
			tail: markerAndComma,
			want: []string{"---", "k", ":", "v, w"},
		},
		"unclosed quote inside the flow": {
			head: `a: ["b` + "\n",
			tail: markerAndComma,
			want: []string{"---", "k", ":", "v, w"},
		},
		"each of several documents leaves a flow open": {
			head: "a: {\n",
			tail: stringtest.LinesLF(
				"---",
				"b: [",
				"---",
				"k: v, w",
				"---",
				"z: ]",
				"---",
				"l: [a, b]",
			),
			want: []string{
				"---", "b", ":", "[",
				"---", "k", ":", "v, w",
				"---", "z", ":", "]",
				"---", "l", ":", "[", "a", ",", "b", "]",
			},
		},
		"open flows far apart": {
			head: "a: {b\n",
			tail: "---\n" +
				strings.Repeat("- item, more\n", 20) +
				stringtest.LinesLF("c: [", "---") +
				strings.Repeat("k: v, w\n", 20),
		},
		"scalars of many lines between open flows": {
			head: "a: [b\n",
			tail: stringtest.LinesLF("---", "s: |") +
				strings.Repeat("  text, more\n", 20) +
				`q: "` + strings.Repeat("text, more\n  ", 20) + stringtest.LinesLF(`"`, "c: {") +
				markerAndComma,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			input := tc.head + tc.tail

			got := tokens.Tokenize(input)
			assert.Equal(t, input, yamltest.DumpTokenOrigins(got))

			want := tokens.Tokenize(tc.tail)
			require.Greater(t, len(got), len(want))

			lines, runes := countLineBreaks(tc.head), utf8.RuneCountInString(tc.head)
			for _, tk := range want {
				tk.Position.Line += lines
				tk.Position.Offset += runes
			}

			tail := got[len(got)-len(want):]

			// The marker keeps the whitespace that the stream holds in
			// front of it, such as the line break after a "{".
			assert.Equal(t, want[0].Origin, strings.TrimLeft(tail[0].Origin, " \t\r\n"))

			want[0].Origin = tail[0].Origin

			yamltest.RequireTokensEqual(t, want, tail)

			if tc.want != nil {
				assert.Equal(t, tc.want, yamltest.TokenValues(tail))
			}

			// The tokens on both sides of the marker link to each other.
			require.NoError(t, yamltest.ValidateTokenLinks(got))
		})
	}
}

func TestIsPlaceholder(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		idx   int
		want  bool
	}{
		"whitespace only":             {input: "\n  \n", want: true},
		"tag alone":                   {input: "!", want: false},
		"plain scalar":                {input: "abc", want: false},
		"plain scalar line":           {input: "abc\n", want: false},
		"mapping":                     {input: "a: 1\n", want: false},
		"empty block scalar content":  {input: "a: |\nb: 1\n", idx: 3, want: false},
		"empty folded scalar content": {input: "a: >\nb: 1\n", idx: 3, want: false},
		"kept blank block scalar lines": {
			input: stringtest.LinesLF(
				"a: |+",
				"",
				"",
				"b: 1",
			),
			idx:  3,
			want: false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			require.Greater(t, len(tks), tc.idx)
			assert.Equal(t, tc.want, tokens.IsPlaceholder(tks[tc.idx]))
		})
	}

	assert.False(t, tokens.IsPlaceholder(nil))
}

func TestTokenize_EmptyContentPastEnd(t *testing.T) {
	t.Parallel()

	// The content of blank lines in a block scalar does not hold text. So
	// when those lines end the file, the token moves to the end of the
	// last line, even after an escape that the lexer abandons and reads
	// again. The empty content of a block scalar without lines sits at the
	// start of the line that ends the scalar, such as "b: 1" or a lone
	// "!".
	tcs := map[string]struct {
		input string
		want  string // Position of the token, as positionsOf gives it.
	}{
		"tag line follows":         {input: "a: |+\n!", want: "2:1:7"},
		"blank line ends the file": {input: "a: |+\n\n", want: "2:1:7"},
		"blank lines end the file": {
			input: stringtest.LinesLF(
				"a: |+",
				"",
				"",
			),
			want: "3:1:8",
		},
		"blank crlf line ends it":   {input: "a: |+\r\n\r\n", want: "2:1:8"},
		"spaces end the file":       {input: "a: >+\n  \n", want: "2:3:9"},
		"clipped blank line ends":   {input: "a: |\n\n", want: "2:1:6"},
		"key follows":               {input: "a: |+\nb: 1\n", want: "2:1:7"},
		"header after a cut escape": {input: `"\u>+: |` + "\n\n", want: "2:1:10"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			empty := slices.IndexFunc(tks, blankOrigin)
			require.GreaterOrEqual(t, empty, 0)

			assert.Equal(t, tc.want, positionsOf(tks)[empty])
		})
	}
}

func TestTokenize_PlaceholderPosition(t *testing.T) {
	t.Parallel()

	// The placeholder of a source of whitespace alone sits at 1:1:1. A
	// fresh stream already counts from 1, so ResetPositions keeps its
	// position.
	tcs := map[string]struct {
		input string
	}{
		"whitespace alone":  {input: "  \n"},
		"line breaks alone": {input: "\n\n"},
		"tab alone":         {input: "\t"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			require.Len(t, tks, 1)
			require.True(t, tokens.IsPlaceholder(tks[0]))

			assert.Equal(t, []string{"1:1:1"}, positionsOf(tks))

			reset := tokens.ResetPositions(tks)
			require.Len(t, reset, 1)
			assert.Equal(t, *tks[0].Position, *reset[0].Position)
		})
	}
}

func TestTokenize_TagAlone(t *testing.T) {
	t.Parallel()

	// The go-yaml lexer drops a tag that ends the source, but Tokenize
	// gives it a token that sits where its text starts.
	tcs := map[string]struct {
		input string
		want  string // Position of the token, as positionsOf gives it.
	}{
		"lone tag marker":   {input: "!", want: "1:1:1"},
		"named tag":         {input: "!t", want: "1:1:1"},
		"spaces before":     {input: "  !", want: "1:3:3"},
		"tab before":        {input: "\t!", want: "1:2:2"},
		"line break before": {input: "\n!", want: "2:1:2"},
		"indented after a break": {
			input: stringtest.JoinLF(
				"",
				"  !",
			),
			want: "2:3:4",
		},
		"indented after two breaks": {
			input: stringtest.JoinLF(
				"",
				"",
				"  !",
			),
			want: "3:3:5",
		},
		"tab after two breaks": {
			input: stringtest.JoinLF(
				"",
				"",
				"\t!",
			),
			want: "3:2:4",
		},
		"byte order mark is dropped": {input: "\ufeff  !", want: "1:3:3"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			require.Len(t, tks, 1)
			assert.Equal(t, token.TagType, tks[0].Type)
			assert.False(t, tokens.IsPlaceholder(tks[0]))

			assert.Equal(t, []string{tc.want}, positionsOf(tks))

			reset := tokens.ResetPositions(tks)
			require.Len(t, reset, 1)
			assert.Equal(t, *tks[0].Position, *reset[0].Position)
		})
	}
}

func TestTokenize_RestoresDroppedLineBreaks(t *testing.T) {
	t.Parallel()

	// The lexer drops the line breaks and indentation between some tokens
	// and a "?" or ":" indicator that follows them. It also drops a blank
	// line from a run of them after a double-quoted scalar that holds a
	// tab. The copy of the scanner keeps them, so the Origins ahead of
	// each token's text hold as many line breaks as the source does.
	// TestTokenize_PositionsLocateText also reads the sources, and it
	// checks the rune that each position names.
	for name, tc := range droppedLineBreaks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var joined strings.Builder

			for i, tk := range tokens.Tokenize(tc.input) {
				require.NotNil(t, tk.Position, "token %d", i)

				if firstTextLine(tk.Origin) != "" {
					// The line breaks in the Origins ahead of the token
					// and in the whitespace that its own Origin opens with
					// add up to the lines above its text.
					lead := tk.Origin[:len(tk.Origin)-len(strings.TrimLeft(tk.Origin, " \t\r\n"))]
					assert.Equal(
						t,
						tk.Position.Line,
						1+countLineBreaks(joined.String()+lead),
						"token %d %q origins",
						i,
						tk.Origin,
					)
				}

				joined.WriteString(tk.Origin)
			}

			assert.Equal(t, tc.input, joined.String())
		})
	}
}

func TestTokenize(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"empty string":     {input: ""},
		"simple key value": {input: "key: value\n"},
		"multi-line": {
			input: stringtest.JoinLF(
				"key1: value1",
				"key2: value2",
				"key3: value3",
			),
		},
		"nested structure": {
			input: stringtest.JoinLF(
				"parent:",
				"  child1: value1",
				"  child2: value2",
			),
		},
		"unicode content":          {input: "greeting: こんにちは\n"},
		"whitespace only":          {input: "\n\n"},
		"spaces and tabs only":     {input: " \t \n"},
		"trailing blank line":      {input: "key: value\n\n"},
		"crlf trailing blank line": {input: "key: value\r\n\r\n"},
		"trailing blank line of spaces": {
			input: stringtest.LinesLF(
				"key: value",
				"   ",
				"",
			),
		},
		"trailing line of spaces": {input: "key: value\n  \n"},
		// The lexer drops a tag that is the whole source, and Tokenize
		// gives it a token.
		"lone tag marker": {input: "!"},
		"named tag alone": {input: "!t"},
		"list": {
			input: stringtest.JoinLF(
				"items:",
				"  - one",
				"  - two",
				"  - three",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := lexer.Tokenize(tc.input)
			got := tokens.Tokenize(tc.input)

			// The stream covers the whole source, including the final line
			// ending that the lexer omits from the last Origin.
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(got))

			if len(want) == 0 {
				// The lexer does not emit a token for whitespace alone or
				// for a tag alone. Tokenize covers each such source with
				// one token.
				if tc.input == "" {
					assert.Empty(t, got)
				} else {
					assert.Len(t, got, 1)
				}

				return
			}

			// The lexer rewrites the whitespace that closes the last
			// Origin. It collapses a blank line of spaces to a bare line
			// ending, so only the text ahead of that whitespace survives
			// into the restored Origin.
			last := len(want) - 1
			lastText := strings.TrimRight(want[last].Origin, " \t\r\n")
			assert.True(t, strings.HasPrefix(got[last].Origin, lastText))

			want[last].Origin = got[last].Origin

			yamltest.RequireTokensEqual(t, want, got)
		})
	}
}

func TestTokenize_RestoresDroppedWhitespace(t *testing.T) {
	t.Parallel()

	// The lexer drops the spaces and tabs that end a line and the spaces
	// of a blank line. It drops the space in front of a ":" after a quoted
	// or alias key and the space between a "-" and a "?". It drops the
	// line breaks in front of a "?" key too. The copy of the scanner keeps
	// them, so the joined Origins equal the input.
	for name, tc := range droppedWhitespace {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tokens.Tokenize(tc.input)))
		})
	}
}

func TestForParser(t *testing.T) {
	t.Parallel()

	// ForParser cuts the blank lines in front of the first text down to
	// their line breaks, and it keeps every other Origin and every
	// position. The tokens that it reads keep their Origins.
	tcs := map[string]struct {
		input string
		want  string // The joined Origins, where they differ from the input.
	}{
		"blank line of a tab": {
			input: "\t\nb: 1\n",
			want:  "\nb: 1\n",
		},
		"indented key after a blank line with a tab": {
			input: stringtest.LinesLF(
				" \t ",
				"  b: 1",
			),
			want: stringtest.LinesLF(
				"",
				"  b: 1",
			),
		},
		"crlf blank lines": {
			input: stringtest.LinesCRLF(
				"\t",
				" ",
				"b: 1",
			),
			want: stringtest.LinesCRLF(
				"",
				"",
				"b: 1",
			),
		},
		"comment after a blank line of a tab": {
			input: stringtest.LinesLF(
				"\t",
				"# c",
				"b: 1",
			),
			want: stringtest.LinesLF(
				"",
				"# c",
				"b: 1",
			),
		},
		"blank line of spaces after the first key": {
			input: stringtest.LinesLF(
				"a: 1",
				"  ",
				"b: 2",
			),
		},
		"invalid tab line of a block scalar above a document": {
			input: stringtest.LinesLF(
				"a: |",
				"\t",
				"---",
				"b: 1",
			),
		},
		"invalid tab lines of a block scalar": {
			input: stringtest.LinesLF(
				"",
				"a: |",
				"\tb",
				"\tc",
			),
		},
		"invalid tab that ends the input after a block scalar header": {
			input: "a: |\n\t",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			got := tokens.ForParser(tks)

			assert.Equal(t, cmp.Or(tc.want, tc.input), yamltest.DumpTokenOrigins(got))
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(tks))

			require.Len(t, got, len(tks))

			for i := range got {
				assert.NotSame(t, tks[i], got[i], "token %d", i)
				assert.Equal(t, *tks[i].Position, *got[i].Position, "token %d", i)
			}
		})
	}
}

func TestForParser_Links(t *testing.T) {
	t.Parallel()

	// The clones of a document cut from a longer stream do not link to any
	// token outside the result, and ForParser drops nil tokens.
	docs := collectGroups(docparse.SplitGroups(tokens.Tokenize(stringtest.LinesLF(
		"a: 1",
		"---",
		"b: 2",
	))))
	require.Len(t, docs, 2)
	require.NotNil(t, docs[1][0].Prev)

	got := tokens.ForParser(append(token.Tokens{nil}, docs[1]...))
	require.Len(t, got, len(docs[1]))

	require.NoError(t, yamltest.ValidateTokenLinks(got))
}

func TestResetPositions(t *testing.T) {
	t.Parallel()

	t.Run("moves each document to line 1", func(t *testing.T) {
		t.Parallel()

		tkb := yamltest.NewTokenBuilder()
		at := func(typ token.Type, value string, line, col, offset int) *token.Token {
			return tkb.Clone().Type(typ).Value(value).
				PositionLine(line).PositionColumn(col).PositionOffset(offset).Build()
		}

		tcs := map[string]struct {
			input token.Tokens
			want  [][]string // Position of each token of each document.
		}{
			// The first token moves to 1:1:1. Each token after it on the
			// first line keeps its distance from the first in columns and
			// in offset.
			"single document": {
				input: token.Tokens{
					at(token.StringType, "key", 5, 3, 100),
					at(token.MappingValueType, ":", 5, 6, 103),
					at(token.StringType, "value", 5, 8, 105),
				},
				want: [][]string{{"1:1:1", "1:4:4", "1:6:6"}},
			},
			// A token on a later line keeps its column, and its offset
			// counts from the first token.
			"multiline tokens within a document": {
				input: token.Tokens{
					at(token.LiteralType, "|", 10, 5, 50),
					at(token.StringType, "line1\nline2", 11, 5, 52),
				},
				want: [][]string{{"1:1:1", "2:5:3"}},
			},
			"each of two documents starts at line 1": {
				input: token.Tokens{
					at(token.StringType, "key1", 1, 1, 0),
					at(token.DocumentHeaderType, "---", 3, 1, 15),
					at(token.StringType, "key2", 4, 1, 20),
				},
				want: [][]string{{"1:1:1"}, {"1:1:1", "2:1:6"}},
			},
			"three documents reset independently": {
				input: token.Tokens{
					at(token.StringType, "doc1", 1, 1, 0),
					at(token.DocumentHeaderType, "---", 5, 1, 20),
					at(token.StringType, "doc2", 6, 1, 25),
					at(token.DocumentHeaderType, "---", 10, 1, 40),
					at(token.StringType, "doc3", 11, 1, 45),
				},
				want: [][]string{{"1:1:1"}, {"1:1:1", "2:1:6"}, {"1:1:1", "2:1:6"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				before := positionsOf(tc.input)
				docs := collectReset(docparse.SplitGroups(tc.input))

				got := make([][]string, 0, len(docs))
				for _, doc := range docs {
					got = append(got, positionsOf(doc))
				}

				assert.Equal(t, tc.want, got)

				// The reset tokens are clones, so the tokens of the input
				// keep their positions.
				clones := slices.Concat(docs...)
				require.Len(t, clones, len(tc.input))

				for i, tk := range tc.input {
					assert.NotSame(t, tk, clones[i], "token %d", i)
				}

				assert.Equal(t, before, positionsOf(tc.input))
			})
		}
	})

	t.Run("keeps a blank line with a tab before the first key", func(t *testing.T) {
		t.Parallel()

		// The first token opens with the whole blank line, so a stream
		// that starts at line 1 keeps its positions.
		got := tokens.ResetPositions(tokens.Tokenize(" \t\na: 1\n"))

		require.NotEmpty(t, got)
		assert.Equal(t, " \t\na", got[0].Origin)
		assert.Equal(t, "2:1:4", positionsOf(got)[0])
	})

	t.Run("keeps the positions of a stream that opens with a tab indicator", func(t *testing.T) {
		t.Parallel()

		// The invalid token of a tab that indents the first line holds the
		// "-" or ":" after the tab. So the clones of the whole stream keep
		// their positions.
		tcs := map[string]struct {
			input string
			want  []string
		}{
			"sequence entry before a key": {
				input: "\t- a\nb: 1\n",
				want:  []string{"1:2:2", "1:4:4", "2:2:7", "2:4:9"},
			},
			"mapping value alone": {
				input: "\t:\n",
				want:  []string{"1:2:2"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				tks := tokens.Tokenize(tc.input)
				got := tokens.ResetPositions(tks)

				assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(got))
				assert.Equal(t, tc.want, positionsOf(tks))
				assert.Equal(t, tc.want, positionsOf(got))
			})
		}
	})

	t.Run("handles nil position", func(t *testing.T) {
		t.Parallel()

		// A token with a nil position does not cause a panic.
		input := token.Tokens{
			&token.Token{Type: token.StringType, Value: "test", Position: nil},
		}

		got := collectReset(docparse.SplitGroups(input))

		require.Len(t, got, 1)
		require.Len(t, got[0], 1)
		assert.Nil(t, got[0][0].Position)
	})

	t.Run("matches a fresh tokenize of the same text", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
		}{
			"after document header": {
				input: stringtest.LinesLF(
					"a: 1",
					"---",
					"b: 2",
				),
			},
			"after document end": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"b: 2",
				),
			},
			"comment after document end": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"# c",
					"b: 2",
				),
			},
			"comment on document end line": {
				input: stringtest.LinesLF(
					"a: 1",
					"... # c",
					"b: 2",
				),
			},
			"indented after document end": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"  b: 2",
				),
			},
			"header after document end": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"---",
					"b: 2",
				),
			},
			"header after directive": {
				input: stringtest.LinesLF(
					"%YAML 1.2",
					"---",
					"a: 1",
				),
			},
			"leading blank lines": {
				input: stringtest.LinesLF(
					"",
					"",
					"a: 1",
				),
			},
			"crlf after document end": {
				input: stringtest.LinesCRLF(
					"a: 1",
					"...",
					"b: 2",
				),
			},
			"bare cr after document end": {input: "a: 1\r...\rb: 2\r"},
			"bare cr blank line":         {input: "a: 1\r...\r\rb: 2\r"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				for i, doc := range docparse.SplitGroups(lexer.Tokenize(tc.input)) {
					doc = tokens.ResetPositions(doc)
					// A document's text is the Origins of its tokens.
					fresh := lexer.Tokenize(yamltest.DumpTokenOrigins(doc))

					assert.Equal(t, positionsOf(fresh), positionsOf(doc), "document %d", i)
				}
			})
		}
	})

	t.Run("counts whitespace tokens ahead of the text", func(t *testing.T) {
		t.Parallel()

		// The go-yaml lexer makes an invalid token of whitespace alone for
		// a tab that indents the line after "...". It also miscounts the
		// columns of some of these lines, such as "\t\tb: 1".
		// [tokens.Tokenize] keeps the tab in the Origin of the marker or
		// of the next token with text, and it counts the columns
		// correctly. So the test reads both streams with Tokenize. It
		// compares the tokens with text.
		withText := func(tks token.Tokens) token.Tokens {
			return slices.DeleteFunc(slices.Clone(tks), blankOrigin)
		}

		tcs := map[string]struct {
			input string
		}{
			"tab before a scalar": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"\tb",
				),
			},
			"tab before a comment": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"\t# c",
					"b: 2",
				),
			},
			"tab on a blank line": {
				input: stringtest.LinesLF(
					"a: 1",
					"...",
					"\t",
					"b: 2",
				),
			},
			"tab after a crlf line end": {
				input: stringtest.LinesLF(
					"a: 1",
					"...\r",
					"\tb\r",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				for i, doc := range docparse.SplitGroups(tokens.Tokenize(tc.input)) {
					doc = tokens.ResetPositions(doc)
					fresh := withText(tokens.Tokenize(yamltest.DumpTokenOrigins(doc)))

					assert.Equal(t, positionsOf(fresh), positionsOf(withText(doc)), "document %d", i)
				}
			})
		}
	})

	t.Run("ends a cut document where its text does", func(t *testing.T) {
		t.Parallel()

		// When the header of the next document closes a block scalar, the
		// lexer emits the content of the scalar before that header. So the
		// content ends the first document. Text does not follow it there,
		// so it sits at the end of the document's last line. A fresh
		// tokenize of the document's text places it there too.
		tcs := map[string]struct {
			input string
			want  string
		}{
			"empty literal": {
				input: stringtest.LinesLF(
					"a: |",
					"---",
					"b: 1",
				),
				want: "1:5:5",
			},
			"empty stripped literal": {
				input: stringtest.LinesLF(
					"a: |-",
					"---",
					"b: 1",
				),
				want: "1:6:6",
			},
			"nested empty literal": {
				input: stringtest.LinesLF(
					"x:",
					"  a: |",
					"---",
					"b: 1",
				),
				want: "2:7:10",
			},
			"blank line": {
				input: stringtest.LinesLF(
					"k: |",
					"",
					"---",
					"b: 1",
				),
				want: "2:1:6",
			},
			"blank line with a tab": {
				input: stringtest.LinesLF(
					"a: |",
					"\t",
					"---",
					"b: 1",
				),
				want: "2:2:7",
			},
			"empty literal in a sequence entry": {
				input: stringtest.LinesLF(
					"- |",
					"---",
					"- b",
				),
				want: "1:4:4",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				docs := collectReset(docparse.SplitGroups(tokens.Tokenize(tc.input)))
				require.Len(t, docs, 2)

				doc := docs[0]
				last := doc[len(doc)-1]
				require.True(t, blankOrigin(last), "last origin %q", last.Origin)

				assert.Equal(t, tc.want, positionsOf(token.Tokens{last})[0])

				// The tokens with text keep the common shift.
				text := len(doc) - 1
				fresh := tokens.Tokenize(yamltest.DumpTokenOrigins(doc))
				require.GreaterOrEqual(t, len(fresh), text)
				assert.Equal(t, positionsOf(fresh)[:text], positionsOf(doc)[:text])
			})
		}
	})

	t.Run("keeps a trailing token of a whole stream in place", func(t *testing.T) {
		t.Parallel()

		// The lexer drops the "!", but Tokenize gives it the last token.
		// The empty content of the block scalar sits on the line of the
		// "!".
		got := tokens.ResetPositions(tokens.Tokenize("k: |+\n!"))
		require.NotEmpty(t, got)

		assert.Equal(t, "2:1:7", positionsOf(got)[len(got)-1])
	})

	t.Run("anchors past an empty token", func(t *testing.T) {
		t.Parallel()

		// The empty content of a block scalar shares the position of the
		// text after it. It does not share the whitespace that opens that
		// text's Origin, so a stream cut at it anchors on the text.
		tcs := map[string]struct {
			input string
		}{
			"empty literal": {
				input: stringtest.LinesLF(
					"a: |",
					"",
					"b: 1",
				),
			},
			"empty stripped literal": {
				input: stringtest.LinesLF(
					"a: |-",
					"",
					"b: 1",
				),
			},
			"empty folded": {
				input: stringtest.LinesLF(
					"a: >",
					"",
					"",
					"b: 1",
				),
			},
			"indented key after it": {
				input: stringtest.LinesLF(
					"a:",
					"  k: |",
					"",
					"  b: 1",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				tks := tokens.Tokenize(tc.input)
				cut := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk.Origin == "" })
				require.GreaterOrEqual(t, cut, 0)

				reset := tokens.ResetPositions(tks[cut:])
				fresh := tokens.Tokenize(yamltest.DumpTokenOrigins(reset))
				require.Len(t, reset, len(fresh)+1)

				// ResetPositions leaves IndentNum and IndentLevel as they
				// are, so compare the line, column, and offset alone.
				got := positionsOf(reset)

				// The empty token shares the position of the token after
				// it.
				assert.Equal(t, got[1], got[0])
				assert.Equal(t, positionsOf(fresh), got[1:])
			})
		}
	})

	t.Run("severs links to neighboring documents", func(t *testing.T) {
		t.Parallel()

		orig := lexer.Tokenize(stringtest.LinesLF(
			"a: 1",
			"...",
			"b: 2",
		))
		docs := collectReset(docparse.SplitGroups(orig))
		require.Len(t, docs, 2)

		// The clones link to each other inside a document, and the chain
		// of each document stops at both of its ends.
		require.NoError(t, yamltest.ValidateTokenLinks(docs[0]))
		require.NoError(t, yamltest.ValidateTokenLinks(docs[1]))

		// The originals keep their links across the boundary.
		assert.Same(t, orig[4], orig[3].Next)
		assert.Same(t, orig[3], orig[4].Prev)
	})

	t.Run("moves a stream holding whitespace alone to the start", func(t *testing.T) {
		t.Parallel()

		// A stream that holds whitespace alone lands at 1:1:1, where
		// [tokens.Tokenize] places the token that it makes of the same
		// text.
		tcs := map[string]struct {
			input string
			want  int
		}{
			"line break":          {input: "\n", want: 1},
			"two line breaks":     {input: "\n\n", want: 1},
			"spaces":              {input: "  ", want: 1},
			"spaces then a break": {input: "   \n", want: 1},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var got token.Tokens

				for i, doc := range docparse.SplitGroups(tokens.Tokenize(tc.input)) {
					if i == 0 {
						got = tokens.ResetPositions(doc)
					}
				}

				require.Len(t, got, tc.want)

				for i, pos := range positionsOf(got) {
					assert.Equal(t, "1:1:1", pos, "token %d", i)
				}
			})
		}
	})

	t.Run("moves the invalid token of a tab indent to the start", func(t *testing.T) {
		t.Parallel()

		// The stream holds only the invalid token that the lexer makes of
		// a tab that indents a key. The token holds whitespace alone.
		tcs := map[string]struct {
			input string
			want  string // The Origin of the invalid token.
		}{
			"tab after a tag":      {input: "a: !!map\n\tb: 1\n", want: "\t"},
			"tab after a key":      {input: "a:\n\tb: 1\n", want: "\n\t"},
			"tab after a tab line": {input: "a:\n\t\n\tb: 1\n", want: "\n\t\n\t"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				tks := tokens.Tokenize(tc.input)
				i := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk.Type == token.InvalidType })
				require.GreaterOrEqual(t, i, 0, "expected an invalid token")
				require.Equal(t, tc.want, tks[i].Origin)

				got := tokens.ResetPositions(tks[i : i+1])

				require.Len(t, got, 1)
				assert.Equal(t, []string{"1:1:1"}, positionsOf(got))
			})
		}
	})

	t.Run("returns an input with no tokens as it is", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, tokens.ResetPositions(token.Tokens{}))
		assert.Nil(t, tokens.ResetPositions(nil))
	})

	t.Run("skips tokens with nil position when finding start", func(t *testing.T) {
		t.Parallel()

		tkb := yamltest.NewTokenBuilder()
		input := token.Tokens{
			&token.Token{Type: token.StringType, Value: "nil-pos", Position: nil},
			tkb.Clone().Type(token.StringType).Value("key").
				PositionLine(5).PositionColumn(3).PositionOffset(100).Build(),
		}

		got := tokens.ResetPositions(input)

		require.Len(t, got, 2)

		// ResetPositions keeps the nil position of the first token.
		assert.Nil(t, got[0].Position)

		// ResetPositions moves the second token to line 1.
		assert.Equal(t, []string{"1:1:1"}, positionsOf(got[1:]))
	})
}

// blankOrigin reports whether the Origin of tk holds whitespace alone.
func blankOrigin(tk *token.Token) bool {
	return strings.Trim(tk.Origin, " \t\r\n") == ""
}

// positionsOf returns the position of each token as "line:column:offset".
func positionsOf(tks token.Tokens) []string {
	got := make([]string, 0, len(tks))
	for _, tk := range tks {
		got = append(got, fmt.Sprintf("%d:%d:%d", tk.Position.Line, tk.Position.Column, tk.Position.Offset))
	}

	return got
}

func TestTokenize_Positions(t *testing.T) {
	t.Parallel()

	// Every token sits on the rune where its text starts. The positions of
	// the go-yaml lexer count the trailing spaces that it drops from a
	// value. They run one rune short after a comment or a tag. The lexer
	// places a multi-line block scalar on its last line, and it counts a
	// CRLF twice when it cuts the CRLF between two tokens.
	for name, tc := range positionCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, positionsOf(tokens.Tokenize(tc.input)))
		})
	}
}

// positionSources returns by name the sources of [positionCorpus] and of
// the tables that hold sources of the same kind. A source that two tables
// hold has the same name in both, so it runs once. The test fails when two
// different sources share a name.
func positionSources(t *testing.T) map[string]string {
	t.Helper()

	sources := maps.Clone(positionCorpus)
	add := func(name, input string) {
		if have, ok := sources[name]; ok {
			require.Equal(t, have, input, "two sources named %q", name)
		}

		sources[name] = input
	}

	for name, tc := range positionCases {
		add(name, tc.input)
	}

	for name, tc := range droppedWhitespace {
		add(name, tc.input)
	}

	for name, tc := range droppedLineBreaks {
		add(name, tc.input)
	}

	for name, input := range numericEscapes {
		add(name, input)
	}

	return sources
}

func TestTokenize_PositionsLocateText(t *testing.T) {
	t.Parallel()

	for name, input := range positionSources(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runes := []rune(input)

			for i, tk := range tokens.Tokenize(input) {
				require.NotNil(t, tk.Position, "token %d", i)

				// The first line of text in the Origin is in the source at
				// Offset. The Origin of a double-quoted scalar holds the
				// text of the source, so all of its text is there.
				text := firstTextLine(tk.Origin)
				if tk.Type == token.DoubleQuoteType {
					text = strings.Trim(tk.Origin, " \t\r\n")
				}

				assertLocates(t, runes, i, tk, text)
			}
		})
	}
}

// assertLocates asserts that the position of tk, the token at index i of
// the stream for the source runes, names one rune of the source. Line and
// Column follow from Offset: one more line per line break before the rune,
// and the runes since the last break. When text is not empty, the source
// holds it at Offset.
func assertLocates(t *testing.T, runes []rune, i int, tk *token.Token, text string) {
	t.Helper()

	at := tk.Position.Offset - 1
	require.GreaterOrEqual(t, at, 0, "token %d %q", i, tk.Origin)
	require.LessOrEqual(t, at, len(runes), "token %d %q", i, tk.Origin)

	before := string(runes[:at])
	lastBreak := strings.LastIndexAny(before, "\r\n")

	assert.Equal(t, 1+countLineBreaks(before), tk.Position.Line, "token %d %q line", i, tk.Origin)

	wantCol := utf8.RuneCountInString(before[lastBreak+1:]) + 1
	assert.Equal(t, wantCol, tk.Position.Column, "token %d %q column", i, tk.Origin)

	if text == "" {
		return
	}

	rest := string(runes[at:])
	assert.True(t, strings.HasPrefix(rest, text), "token %d %q at %d: %q", i, tk.Origin, at, rest)
}

// countLineBreaks counts "\r\n", "\n", and a bare "\r" as one break each.
func countLineBreaks(s string) int {
	return strings.Count(s, "\n") + strings.Count(s, "\r") - strings.Count(s, "\r\n")
}

// firstTextLine returns the first line of origin that holds text, without
// the whitespace around it, or "" when none does.
func firstTextLine(origin string) string {
	for _, ln := range strings.SplitAfter(strings.ReplaceAll(origin, "\r", "\n"), "\n") {
		if text := strings.Trim(ln, " \t\n"); text != "" {
			return text
		}
	}

	return ""
}

func TestTokenize_ParsesAsTheLexerDoes(t *testing.T) {
	t.Parallel()

	// The go-yaml parser reads Column and Line to decide which map or
	// sequence a token belongs to and where a comment attaches. So moving
	// tokens must not change the tree that it builds from the stream that
	// ForParser returns. The lexer drops a tag that ends the source, but
	// Tokenize reads the tag as the lexer reads it before a final line
	// break.
	tagEnds := map[string]bool{
		"lone tag marker at the end":                 true,
		"lone tag marker on the last line":           true,
		"named tag at the end":                       true,
		"secondary tag at the end":                   true,
		"named tag on the last line":                 true,
		"named tag on the line after a plain scalar": true,
	}

	// The lexer refuses a line after a block scalar with keep chomping
	// that holds only empty lines. It refuses a comment line after the
	// blank lines of a block scalar without text. It refuses a blank line
	// that a tab opens inside a block collection too. Tokenize reads each
	// as YAML does.
	lexerRefuses := map[string]bool{
		"empty literal with keep":                                                  true,
		"empty folded before spaces and a comment":                                 true,
		"crlf key after a blank line the lexer rewrites":                           true,
		"key after a bare cr and a line of spaces between tab lines of plain text": true,
	}

	// The lexer reads a CRLF inside a quoted scalar as two line breaks, so
	// it gives the scalar another value than Tokenize gives it. The test
	// compares only the structure of the tree for those sources.
	lexerValues := map[string]bool{
		"crlf tag and quoted": true,
	}

	for name, input := range positionSources(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lexed := input
			if tagEnds[name] {
				lexed += "\n"
			}

			want, wantErr := parser.Parse(lexer.Tokenize(lexed), parser.ParseComments)
			got, gotErr := parser.Parse(tokens.ForParser(tokens.Tokenize(input)), parser.ParseComments)

			if lexerRefuses[name] {
				require.Error(t, wantErr)
				require.NoError(t, gotErr)

				return
			}

			if wantErr != nil {
				require.Error(t, gotErr)

				return
			}

			require.NoError(t, gotErr)
			assert.Equal(t, nodeShape(want), nodeShape(got))

			if lexerValues[name] {
				assert.NotEqual(t, want.String(), got.String())

				return
			}

			// The rendering of a file spaces its nodes by their Lines. The
			// positions of the lexer add or drop blank lines there, and
			// Tokenize does not make any other difference to the
			// rendering.
			assert.Equal(t, withoutBlankLines(want.String()), withoutBlankLines(got.String()))
		})
	}
}

// nodeShape lists every node of file in walk order: its type, its path,
// and the comments attached to it.
func nodeShape(file *ast.File) []string {
	var shape []string

	for _, doc := range file.Docs {
		ast.Walk(shapeVisitor(func(n ast.Node) {
			entry := n.Type().String() + " " + n.GetPath()
			if c := n.GetComment(); c != nil {
				entry += " comment=" + c.String()
			}

			var foot *ast.CommentGroupNode

			switch n := n.(type) {
			case *ast.MappingNode:
				foot = n.FootComment
			case *ast.MappingValueNode:
				foot = n.FootComment
			case *ast.SequenceNode:
				foot = n.FootComment
			}

			if foot != nil {
				entry += " foot=" + foot.String()
			}

			shape = append(shape, entry)
		}), doc)
	}

	return shape
}

// withoutBlankLines returns s with its blank lines removed.
func withoutBlankLines(s string) string {
	var kept []string

	for ln := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			kept = append(kept, ln)
		}
	}

	return strings.Join(kept, "\n")
}

// shapeVisitor is an [ast.Visitor] that calls itself on every node.
type shapeVisitor func(ast.Node)

func (v shapeVisitor) Visit(n ast.Node) ast.Visitor {
	v(n)

	return v
}
