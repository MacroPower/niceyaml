package line_test

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// TestNewLines_Roundtrip verifies that NewLines does not change the tokens
// that it cuts into parts, and that Lines.Tokens returns those same
// tokens. It verifies that the lines hold the content of the input. It
// also checks how NewLines links and places the parts of each line.
func TestNewLines_Roundtrip(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"testdata/full.yaml": yamltest.ReadFile(t, filepath.Join("..", "testdata", "full.yaml")),

		// Simple cases.
		"simple key-value": "key: value\n",
		"multiple keys": stringtest.LinesLF(
			"first: 1",
			"second: 2",
			"third: 3",
		),
		"nested map": stringtest.LinesLF(
			"parent:",
			"  child: value",
		),
		"simple list": stringtest.LinesLF(
			"items:",
			"  - one",
			"  - two",
		),
		"inline map":     "config: {key: value}\n",
		"inline list":    "items: [a, b, c]\n",
		"boolean values": stringtest.LinesLF("enabled: true", "disabled: false"),
		"numeric values": stringtest.LinesLF("integer: 42", "float: 3.14"),
		"double quoted":  "message: \"hello world\"\n",
		"single quoted":  "message: 'hello world'\n",
		"comment only":   "# This is a comment\n",
		"inline comment": "key: value # inline comment\n",
		"anchor and alias": stringtest.LinesLF(
			"defaults: &defaults",
			"  timeout: 30",
			"production:",
			"  <<: *defaults",
		),

		// Split token cases (literal/folded blocks).
		"literal block": stringtest.LinesLF(
			"script: |",
			"  line1",
			"  line2",
		),
		"folded block": stringtest.LinesLF(
			"desc: >",
			"  first",
			"  second",
		),
		"literal block long": stringtest.LinesLF(
			"data: |",
			"  a",
			"  b",
			"  c",
			"  d",
		),

		// Block scalar variants.
		"literal strip": stringtest.LinesLF(
			"text: |-",
			"  line1",
			"  line2",
		),
		"literal keep": stringtest.LinesLF(
			"text: |+",
			"  line1",
			"  line2",
			"",
		),
		"folded strip": stringtest.LinesLF(
			"text: >-",
			"  line1",
			"  line2",
		),
		"folded keep": stringtest.LinesLF(
			"text: >+",
			"  line1",
			"  line2",
			"",
		),
		"literal indent": stringtest.LinesLF(
			"code: |2",
			"    indented",
			"    content",
		),

		// Document markers.
		"document start": stringtest.LinesLF("---", "key: value"),
		"document end":   stringtest.LinesLF("key: value", "..."),
		"multi-document": stringtest.LinesLF(
			"---",
			"doc: 1",
			"...",
			"---",
			"doc: 2",
		),
		"document with directive": stringtest.LinesLF(
			"%YAML 1.2",
			"---",
			"key: value",
		),

		// Tags.
		"explicit string tag": "value: !!str 12345\n",
		"explicit int tag":    "value: !!int \"42\"\n",
		"explicit float tag":  "value: !!float \"3.14\"\n",
		"explicit bool tag":   "value: !!bool \"yes\"\n",
		"explicit null tag":   "value: !!null \"\"\n",
		"custom tag":          "value: !custom data\n",
		"tag with flow map":   "price: !money {amount: 10, currency: USD}\n",

		// Numeric formats.
		"hex number":        "value: 0xFF\n",
		"octal number":      "value: 0o77\n",
		"scientific":        "value: 6.022e23\n",
		"negative float":    "value: -18.5\n",
		"infinity":          "value: .inf\n",
		"negative infinity": "value: -.inf\n",
		"not a number":      "value: .nan\n",

		// Special values.
		"null tilde":  "value: ~\n",
		"null word":   "value: null\n",
		"empty value": "key:\n",

		// Anchors and aliases.
		"anchor definition": stringtest.LinesLF(
			"base: &base",
			"  key: value",
		),
		"alias reference": "ref: *base\n",
		"merge key": stringtest.LinesLF(
			"merged:",
			"  <<: *base",
			"  extra: data",
		),
		"anchor on sequence": stringtest.LinesLF(
			"list: &items",
			"  - one",
			"  - two",
		),

		// Flow styles.
		"nested flow map":  "data: {outer: {inner: value}}\n",
		"nested flow list": "data: [[1, 2], [3, 4]]\n",
		"mixed flow":       "data: {list: [a, b], map: {k: v}}\n",
		"flow with anchor": "data: {key: &val value, ref: *val}\n",
		"flow map in block seq": stringtest.LinesLF(
			"items:",
			"  - {name: a, value: 1}",
		),

		// Complex structures.
		"deeply nested": stringtest.LinesLF(
			"a:",
			"  b:",
			"    c:",
			"      d: value",
		),
		"list of maps": stringtest.LinesLF(
			"items:",
			"  - name: one",
			"    value: 1",
			"  - name: two",
			"    value: 2",
		),
		"map of lists": stringtest.LinesLF(
			"groups:",
			"  a: [1, 2]",
			"  b: [3, 4]",
		),

		// Quoted strings with escapes.
		"double quote escapes": stringtest.LinesLF(`text: "line1\nline2\ttab"`),
		"single quote literal": stringtest.LinesLF(`text: 'no \n escape'`),
		"quote in single":      "text: 'it''s quoted'\n",
		"quote in double":      stringtest.LinesLF(`text: "say \"hello\""`),
		"unicode escape":       stringtest.LinesLF(`text: "\u65E5\u672C"`),

		// Unicode content.
		"unicode value":   "name: 日本語\n",
		"unicode key":     "日本語: value\n",
		"emoji":           "icon: 🎉\n",
		"mixed scripts":   "text: Hello 世界 مرحبا\n",
		"combining marks": "text: Việt Nam\n",
		"rtl text":        "arabic: مرحبا\n",
		"emoji sequence":  "family: 👨‍👩‍👧‍👦\n",
		"flag emoji":      "flag: 🇯🇵\n",

		// Edge cases.
		"colon in value":     "text: \"Note: important\"\n",
		"hash in value":      "text: \"Item #1\"\n",
		"special yaml chars": "text: \"[not] {a} list\"\n",
		"multiline comment": stringtest.LinesLF(
			"# line 1",
			"# line 2",
			"key: value",
		),
		"blank lines": stringtest.LinesLF(
			"key1: value1",
			"",
			"key2: value2",
		),
		"trailing comment": "key: value # comment\n",

		// Directives and custom tags.
		"tag directive": stringtest.LinesLF(
			"%TAG !custom! tag:example.com,2024:",
			"---",
			"value: !custom!price 10",
		),
		"tag with nested flow": "price: !custom!price { amount: 12.50, currency: EUR }\n",

		// Complex keys.
		"emoji as key": stringtest.LinesLF(
			"🍣:",
			"  value: sushi",
		),
		"quoted unicode key": stringtest.LinesLF(
			`"東京":`,
			"  flagship: true",
		),
		"explicit key indicator": stringtest.LinesLF("? complex key", ": value"),

		// Advanced numeric formats.
		"underscore separator": "value: 1_000_000\n",
		"date":                 "date: 2024-03-15\n",
		"timestamp timezone":   "time: 2024-11-20T14:30:00+01:00\n",

		// Binary data.
		"binary tag": stringtest.LinesLF(
			"data: !!binary |",
			"  R0lGODlhAQABAIAAAAAAAP///w==",
		),

		// Merge key variants.
		"merge multiple anchors": stringtest.LinesLF(
			"base1: &b1",
			"  a: 1",
			"base2: &b2",
			"  b: 2",
			"merged:",
			"  <<: [*b1, *b2]",
		),

		// Advanced block scalars.
		"literal indent strip": stringtest.LinesLF(
			"code: |2-",
			"    indented",
			"    content",
		),
		"folded indent": stringtest.LinesLF(
			"text: >2",
			"    folded",
			"    indented",
		),
		"comment after literal header": stringtest.LinesLF(
			"key: | # this is a comment",
			"  line1",
			"  line2",
		),
		"comment after folded header": stringtest.LinesLF(
			"key: > # this is a comment",
			"  line1",
			"  line2",
		),
		"folded with blank lines": stringtest.LinesLF(
			"text: >",
			"  first",
			"",
			"  second",
		),

		// Complex flow structures.
		"flow map in block seq nested": stringtest.LinesLF(
			"items:",
			"  - Pizza: { size: large, toppings: [a, b, c] }",
		),
		"nested flow with anchors": "data: { key: &v value, list: [*v, *v] }\n",
		"deep nested flow":         "a: {b: {c: {d: {e: value}}}}\n",

		// Special unicode characters.
		"zwsp":                  "text: \"foo\u200Bbar\"\n",
		"zwnj":                  "text: \"می\u200Cروم\"\n",
		"zwj emoji":             "icon: 👨\u200D👩\u200D👧\u200D👦\n",
		"box drawing":           "art: ╔═══╗\n",
		"math symbols":          "formula: \"E = mc²\"\n",
		"subscript superscript": "water: H₂O\n",
		"skin tone emoji":       "wave: 👋🏽\n",
		"keycap emoji":          "number: 1️⃣\n",
		"combining zalgo":       "text: \"H̷̭͂ë̶̬l̷̰̐l̴̮̈́o̷̱͝\"\n",

		// Bidirectional text.
		"bidi mixed":   "text: \"Hello مرحبا World\"\n",
		"rtl with ltr": "review: \"המסעדה is great!\"\n",

		// Greek letters.
		"greek text": "letters: [α, β, γ, δ]\n",
		"greek key":  "Ελληνικά: Greek\n",

		// More edge cases.
		"ampersand in value": "text: \"Tom & Jerry\"\n",
		"asterisk in value":  "rating: \"5* rating\"\n",
		"pipe in value":      "options: \"A | B\"\n",
		"greater in value":   "compare: \"A > B\"\n",
		"question in value":  "ask: \"Why? Because!\"\n",
		"empty document":     stringtest.LinesLF("---", "..."),
		"CRLF line endings":  stringtest.LinesCRLF("key: value", "other: data"),
		"block scalar with CRLF": stringtest.LinesCRLF(
			"key: |",
			"  line1",
			"  line2",
		),
		"nested with CRLF": stringtest.LinesCRLF(
			"parent:",
			"  child: value",
		),
		"multiple keys CRLF": stringtest.LinesCRLF(
			"a: 1",
			"b: 2",
			"c: 3",
		),
		"inline comment CRLF": stringtest.LinesCRLF("key: value # comment", "next: data"),
		"folded block CRLF": stringtest.LinesCRLF(
			"key: >",
			"  line1",
			"  line2",
		),
		"literal with keep CRLF": stringtest.LinesCRLF(
			"key: |+",
			"  content",
			"",
		),
		"mixed LF and CRLF":  "key: value\nother: data\r\n",
		"quoted string CRLF": stringtest.LinesCRLF(`key: "line1`, `line2"`),
		"plain multiline CRLF": stringtest.LinesCRLF(
			"key: text",
			"  continued",
		),
		"sequence CRLF": stringtest.LinesCRLF(
			"items:",
			"  - one",
			"  - two",
		),
		"flow map CRLF":        stringtest.LinesCRLF("config: {a: 1, b: 2}", "next: value"),
		"document marker CRLF": stringtest.LinesCRLF("---", "key: value"),
		"comment only CRLF":    stringtest.LinesCRLF("# comment", "key: value"),
		"anchor alias CRLF":    stringtest.LinesCRLF("base: &ref value", "use: *ref"),
		"literal indent CRLF": stringtest.LinesCRLF(
			"code: |2",
			"    indented",
		),
		"literal strip CRLF": stringtest.LinesCRLF(
			"text: |-",
			"  content",
		),
		"deep nesting CRLF": stringtest.LinesCRLF(
			"a:",
			"  b:",
			"    c: val",
		),
		"blank line between CRLF": stringtest.LinesCRLF(
			"key: value",
			"",
			"next: data",
		),
		"list of maps CRLF": stringtest.LinesCRLF(
			"items:",
			"  - name: a",
			"    val: 1",
		),
		"plain multiline string": stringtest.LinesLF(
			"key: this is",
			"  a multiline",
			"  plain string",
		),
		"double quoted multiline": stringtest.LinesLF(`key: "line1`, `line2"`),
		"single quoted multiline": stringtest.LinesLF("key: 'line1", "line2'"),
		"indented double quoted multiline": stringtest.LinesLF(
			`key: "line1`,
			`  line2"`,
		),
		"leading indent then continuation": stringtest.JoinLF(
			"  b",
			"s:",
		),
		"comments between and after keys": stringtest.Input(`
			# Header comment
			key1: value1  # inline comment
			# Middle comment
			key2: value2
			# Footer comment
		`),
		"multiple keys CR":      "a: 1\rb: 2\r",
		"block scalar with CR":  "key: |\r  line1\r  line2\r",
		"blank line between CR": "a: 1\r\rb: 2\r",
		"mixed CR and CRLF":     "a: 1\rb: 2\r\nc: 3\n",

		// The chain of the parts never crosses a line, including after a
		// gap that the builder flushes.
		"gap after multi-part token": stringtest.JoinLF(
			"''",
			"",
			":",
		),
		"quoted scalar before a key": stringtest.LinesLF(
			"s: 'q",
			"r'",
			"\r",
			": v",
			"   ",
			"j: 1",
		),
		"sequence end before a key": stringtest.JoinLF(
			"]",
			"",
			":",
		),
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := requireRoundtrip(t, input)

			contentDiff := yamltest.CompareContent(input, lines.Content())
			require.True(t, contentDiff.Equal(), contentDiff.String())

			var prevOffset int

			for _, ln := range lines.All() {
				// The parts on each line link to their neighbors in column
				// order, and the chain stops at both ends of the line.
				parts := ln.Tokens()
				require.NotEmpty(t, parts, "line %d", ln.Number())
				require.NoError(t, yamltest.ValidateTokenLinks(parts), "line %d", ln.Number())

				// The offsets of the parts strictly increase across the
				// lines.
				for _, part := range parts {
					assert.Greater(t, part.Position.Offset, prevOffset,
						"Offset not increasing at line %d", ln.Number())

					prevOffset = part.Position.Offset
				}
			}
		})
	}
}

// lineCount returns the number of lines of input: one for each line break,
// and one more when text follows the last.
func lineCount(input string) int {
	n := strings.Count(input, "\n")
	if !strings.HasSuffix(input, "\n") {
		n++
	}

	return n
}

// newLines creates [line.Lines] from the tokens of input.
func newLines(input string) line.Lines {
	return line.NewLines(tokens.Tokenize(input))
}

// requireRoundtrip creates [line.Lines] from the tokens of input. It
// requires [line.NewLines] not to change the tokens that it cuts into
// parts, and [line.Lines.Tokens] to return those same tokens. The lines
// hold the tokens passed to NewLines, so the lexer's tokens come from a
// second tokenization.
func requireRoundtrip(t *testing.T, input string) line.Lines {
	t.Helper()

	want := tokens.Tokenize(input)
	tks := tokens.Tokenize(input)
	lines := line.NewLines(tks)

	yamltest.RequireTokensEqual(t, want, tks)

	got := lines.Tokens()
	require.Len(t, got, len(tks))

	for i := range tks {
		assert.Same(t, tks[i], got[i], "token %d", i)
	}

	return lines
}

func TestNewLines_PerLine(t *testing.T) {
	t.Parallel()

	// Each row carries a line number prefix.
	tcs := map[string]struct {
		input string
		want  []string
	}{
		"literal block": {
			input: stringtest.Input(`
				script: |
				  line1
				  line2
				  line3
			`),
			want: []string{
				"   1 | script: |",
				"   2 |   line1",
				"   3 |   line2",
				"   4 |   line3",
			},
		},
		"folded block": {
			input: stringtest.Input(`
				desc: >
				  part1
				  part2
			`),
			want: []string{
				"   1 | desc: >",
				"   2 |   part1",
				"   3 |   part2",
			},
		},
		"single key-value": {
			// The lexer drops the trailing newline on final simple values.
			input: "key: value\n",
			want: []string{
				"   1 | key: value",
			},
		},
		"multiple key-values": {
			input: stringtest.Input(`
				first: 1
				second: 2
			`),
			want: []string{
				"   1 | first: 1",
				"   2 | second: 2",
			},
		},
		"nested map": {
			input: stringtest.Input(`
				parent:
				  child: value
			`),
			want: []string{
				"   1 | parent:",
				"   2 |   child: value",
			},
		},
		"quoted with escaped newline": {
			input: stringtest.Input(`
				special: "line1\nline2"
			`),
			want: []string{
				`   1 | special: "line1\nline2"`,
			},
		},
		"single key-value without a final newline": {
			input: "key: value",
			want: []string{
				"   1 | key: value",
			},
		},
		// The go-yaml lexer drops the line ending ahead of some tokens,
		// such as a "?" after a document header or a value indicator after
		// a directive. Tokenize keeps it, so the token opens a new line
		// and does not join the one before it.
		"explicit key after header": {
			input: stringtest.LinesLF(
				"x: 1",
				"---",
				"? a",
				": b",
			),
			want: []string{
				"   1 | x: 1",
				"   2 | ---",
				"   3 | ? a",
				"   4 | : b",
			},
		},
		"value indicator after directive": {
			input: stringtest.LinesLF(
				"%YAML 1.2",
				": value",
			),
			want: []string{
				"   1 | %YAML 1.2",
				"   2 | : value",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := newLines(tc.input)

			require.Equal(t, len(tc.want), lines.Len(), "wrong number of lines")

			for i, want := range tc.want {
				assert.Equal(t, want, lines.Line(i).String(), "line %d", i)
			}

			// Lines.String joins the rows of its lines.
			assert.Equal(t, stringtest.JoinLF(tc.want...), lines.String())
		})
	}
}

// TestNewLines_LineNumbers verifies that each line takes its number from
// the Position.Line of the tokens on it, wherever the stream starts and
// whichever lines the stream skips. An input yields one line for each of
// its own lines, the blank ones too, numbered from 1.
func TestNewLines_LineNumbers(t *testing.T) {
	t.Parallel()

	strTkb := yamltest.NewTokenBuilder().Type(token.StringType).PositionColumn(1)

	tcs := map[string]struct {
		input string       // Tokenized when tks is nil.
		tks   token.Tokens // Tokens with numbers of their own.
		want  []int        // Nil for 1 through the line count of input.
	}{
		"tokens starting at line 1": {
			input: stringtest.Input(`
				key1: value1
				key2: value2
				key3: value3
			`),
			want: []int{1, 2, 3},
		},
		"tokens starting at line 10": {
			tks: tokenizeAt(stringtest.Input(`
				key: value
				other: data
			`), 10),
			want: []int{10, 11},
		},
		"tokens starting at line 100": {
			tks:  tokenizeAt("single: line\n", 100),
			want: []int{100},
		},
		"nested map starting at line 50": {
			tks: tokenizeAt(stringtest.Input(`
				parent:
				  child: value
				  sibling: another
			`), 50),
			want: []int{50, 51, 52},
		},
		"literal block starting at line 20": {
			tks: tokenizeAt(stringtest.Input(`
				script: |
				  line1
				  line2
			`), 20),
			want: []int{20, 21, 22},
		},
		"folded block starting at line 30": {
			tks: tokenizeAt(stringtest.Input(`
				desc: >
				  part1
				  part2
			`), 30),
			want: []int{30, 31, 32},
		},
		"list starting at line 25": {
			tks: tokenizeAt(stringtest.Input(`
				items:
				  - one
				  - two
			`), 25),
			want: []int{25, 26, 27},
		},
		"comment and key at line 15": {
			tks: tokenizeAt(stringtest.Input(`
				# comment
				key: value
			`), 15),
			want: []int{15, 16},
		},
		"gap between two sections": {
			tks: joinTokens(
				tokenizeAt(stringtest.LinesLF("key1: value1", "key2: value2"), 10),
				tokenizeAt(stringtest.LinesLF("key3: value3", "key4: value4"), 40),
			),
			want: []int{10, 11, 40, 41},
		},
		"large gap": {
			tks: joinTokens(
				tokenizeAt("first: value\n", 5),
				tokenizeAt("second: value\n", 100),
			),
			want: []int{5, 100},
		},
		"multiple gaps": {
			tks: joinTokens(
				tokenizeAt("keya: value\n", 10),
				tokenizeAt("keyb: value\n", 20),
				tokenizeAt("keyc: value\n", 30),
			),
			want: []int{10, 20, 30},
		},
		"lone hand-built token": {
			tks: token.Tokens{
				strTkb.Clone().Origin("value\n").Value("value").PositionLine(42).Build(),
			},
			want: []int{42},
		},
		"hand-built tokens with a gap": {
			tks: joinTokens(token.Tokens{
				strTkb.Clone().Origin("first\n").Value("first").PositionLine(100).Build(),
				strTkb.Clone().Origin("second\n").Value("second").PositionLine(200).Build(),
			}),
			want: []int{100, 200},
		},
		// Without a Position to read, NewLines numbers the stream from
		// line 1 and gives the parts that number.
		"token with nil position": {
			tks:  token.Tokens{{Type: token.StringType, Origin: "test\n", Value: "test"}},
			want: []int{1},
		},

		"blank line between keys": {
			input: stringtest.LinesLF(
				"key: value",
				"",
				"next: data",
			),
		},

		// A "<<" after plain lines continues their scalar. So the lexer
		// gives one string token that spans the lines and stands at the
		// first of them.
		"plain lines before a <<": {
			input: stringtest.LinesLF(
				"x",
				"x",
				"<<: *an",
			),
		},
		"indented text before a <<": {input: stringtest.LinesLF("  text", "<<: *an")},
		"alias and blank line before a <<": {
			input: stringtest.LinesLF(
				"x",
				"*a",
				"",
				"<<: *an",
			),
		},
		// The blank lines open the Origin of the first token, which stands
		// at the line of its text.
		"blank lines before the first key": {
			input: stringtest.LinesLF(
				"",
				"",
				"foo: 1",
			),
		},
		"quoted scalar of two lines": {input: stringtest.LinesLF(`"a`, ` b"`)},
		"bare literal block": {
			input: stringtest.LinesLF(
				"|",
				"  a",
				"  b",
			),
		},
		"comment before the first key": {input: stringtest.LinesLF("# c", "k: v")},

		// The lexer emits the blank line after a bare block scalar header
		// as a token that holds only a line ending, with a position on a
		// line of its own. NewLines ends the header's line with that token
		// and does not sync past the line, so the blank line keeps its
		// row.
		"blank line after a bare folded header": {
			input: stringtest.LinesLF(
				">",
				"",
				"a: 1",
			),
		},
		"blank line after a bare literal header": {
			input: stringtest.LinesLF(
				"|",
				"",
				"r",
			),
		},
		"blank lines after bare folded headers": {
			input: stringtest.LinesLF(
				"",
				">",
				"",
				">",
				"# c",
			),
		},

		// The lexer puts the position of a block scalar content token on
		// the last line of the content. The builder must not treat the
		// distance to that line as a gap to sync past.
		"blank content then key": {
			input: stringtest.LinesLF(
				"b: |",
				"  ",
				"last: 1",
				"# c",
			),
		},
		"blank content then marker": {
			input: stringtest.LinesLF(
				"b: |",
				"  ",
				"---",
			),
		},
		"content then marker": {
			input: stringtest.LinesLF(
				"b: |",
				"   y",
				"---",
				"---",
				"last: 1",
			),
		},
		"blank content then tagged": {
			input: stringtest.LinesLF(
				"b: |",
				"",
				"!!str s: 1",
			),
		},

		// A file that ends in blank lines yields one line for each text
		// line, the blank ones too.
		"no trailing newline":     {input: "a: 1"},
		"trailing newline":        {input: "a: 1\n"},
		"one trailing blank line": {input: "a: 1\n\n"},
		"two trailing blank lines": {
			input: stringtest.LinesLF(
				"a: 1",
				"",
				"",
			),
		},
		"crlf trailing blank line": {input: stringtest.LinesCRLF("a: 1", "")},
		"comment then blank line": {
			input: stringtest.LinesLF(
				"a: 1",
				"# c",
				"",
			),
		},

		// The lexer starts the token after a comment with the line ending.
		// NewLines must still keep the columns of each line in order.
		"inline comment followed by next line": {
			input: stringtest.Input(`
				items:
				  - key: value # inline comment
				    next: data
			`),
		},
		"sequence entry with merge key and comment": {
			input: stringtest.Input(`
				items:
				  - <<: *anchor # comment
				    key: value
			`),
		},
		"nested map with trailing comment": {
			input: stringtest.Input(`
				parent:
				  child: value # note
				  sibling: other
			`),
		},
		"multiple inline comments": {
			input: stringtest.Input(`
				a: 1 # first
				b: 2 # second
				c: 3 # third
			`),
		},
		"comment block after content": {
			input: stringtest.Input(`
				key: value

				# Comment block
				# More comments
				next: data
			`),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tc.tks
			if tks == nil {
				tks = tokens.Tokenize(tc.input)
			}

			want := tc.want
			if want == nil {
				for i := range lineCount(tc.input) {
					want = append(want, i+1)
				}
			}

			lines := line.NewLines(tks)

			// Every part carries the number of its line.
			require.NoError(t, yamltest.ValidateLines(lines))

			assert.Equal(t, want, yamltest.LineNumbers(lines))

			// The tokens come back whole, and Prev and Next still link
			// them across the gaps.
			gotTokens := lines.Tokens()
			assert.Equal(t, yamltest.DumpTokenOrigins(tks), yamltest.DumpTokenOrigins(gotTokens))
			require.NoError(t, yamltest.ValidateTokenLinks(gotTokens))
		})
	}
}

// tokenizeAt tokenizes input and moves its tokens down so that the first
// line of input has the line number first.
func tokenizeAt(input string, first int) token.Tokens {
	tks := tokens.Tokenize(input)
	for _, tk := range tks {
		tk.Position.Line += first - 1
	}

	return tks
}

// joinTokens links the tokens of streams into one stream, in order.
func joinTokens(streams ...token.Tokens) token.Tokens {
	var joined token.Tokens

	for _, tks := range streams {
		joined.Add(tks...)
	}

	return joined
}

func TestNewLines_PartPositionsMatchLexer(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"simple key-value": "key: value\n",
		"nested": stringtest.LinesLF(
			"parent:",
			"  child: value",
		),
		"sequence": stringtest.LinesLF(
			"items:",
			"  - one",
			"  - two",
		),
		"deep nesting": stringtest.LinesLF(
			"a:",
			"  b:",
			"    c: val",
		),
		"multiple keys": stringtest.LinesLF(
			"first: 1",
			"second: 2",
			"third: 3",
		),
		"inline map":       "config: {key: value}\n",
		"inline list":      "items: [a, b, c]\n",
		"comment":          "key: value  # comment\n",
		"anchor and alias": stringtest.LinesLF("anchor: &name value", "ref: *name"),
		"unindent after nest": stringtest.LinesLF(
			"parent:",
			"  child: value",
			"sibling: other",
		),
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The lines hold the tokens passed to NewLines, so the lexer's
			// positions come from a second tokenization.
			originalTks := tokens.Tokenize(input)
			lines := newLines(input)

			// Index the lexer's positions by the (Line, Column) where the
			// text of each token starts.
			type posKey struct {
				line, col int
			}

			origByPos := make(map[posKey]*token.Position, len(originalTks))
			for _, tk := range originalTks {
				origByPos[posKey{tk.Position.Line, tk.Position.Column}] = tk.Position
			}

			require.Len(t, origByPos, len(originalTks), "lexer tokens should start at distinct positions")

			// The part that holds a token's text sits at the token's
			// position. A part that holds only a line ending or the
			// indentation cut from an Origin sits where no text starts.
			for _, ln := range lines.All() {
				for _, part := range ln.Tokens() {
					key := posKey{part.Position.Line, part.Position.Column}

					orig, ok := origByPos[key]
					if !ok {
						continue
					}

					delete(origByPos, key)

					assert.Equal(t, orig.Offset, part.Position.Offset,
						"Offset mismatch at line %d col %d", key.line, key.col)
					assert.Equal(t, orig.IndentNum, part.Position.IndentNum,
						"IndentNum mismatch at line %d col %d", key.line, key.col)
					assert.Equal(t, orig.IndentLevel, part.Position.IndentLevel,
						"IndentLevel mismatch at line %d col %d", key.line, key.col)
				}
			}

			assert.Empty(t, origByPos, "every lexer position should match a part")
		})
	}
}

func TestNewLines_OffsetRuneCount(t *testing.T) {
	t.Parallel()

	// Part Offsets count runes, not bytes, as the go-yaml lexer does. The
	// rune 日 takes 3 bytes, so a count of bytes puts the ":" after it at
	// offset 4 instead of 2.
	wide := "日: value\n"

	// Continuation parts of a multi-line token take their offset from the
	// builder's running count, which must advance by runes like the lexer.
	// "key: héllo\n" is 11 runes, so the continuation starts at offset 12.
	accented := stringtest.LinesLF(
		"key: h\u00e9llo",
		"  w\u00f6rld",
		"next: v",
	)

	tcs := map[string]struct {
		input  string
		origin string // Origin of the part.
		line   int    // Index of the line that holds the part.
		part   int    // Index of the part on its line.
		want   int    // Offset of the part.
	}{
		"wide rune key":           {input: wide, part: 0, origin: "日", want: 1},
		"colon after a wide rune": {input: wide, part: 1, origin: ":", want: 2},
		"value after a wide rune": {input: wide, part: 2, origin: " value\n", want: 4},
		"continuation after an accented line": {
			input:  accented,
			line:   1,
			origin: "  w\u00f6rld\n",
			want:   12,
		},
		"key after an accented continuation": {
			input:  accented,
			line:   2,
			origin: "next",
			want:   20,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := requireRoundtrip(t, tc.input)

			part := lines.Line(tc.line).Token(tc.part)
			assert.Equal(t, tc.origin, part.Origin)
			assert.Equal(t, tc.want, part.Position.Offset)

			// The parts hold the Origins of the lexer's tokens, byte for
			// byte.
			var origins strings.Builder

			for _, ln := range lines.All() {
				origins.WriteString(yamltest.DumpTokenOrigins(ln.Tokens()))
			}

			assert.Equal(t, yamltest.DumpTokenOrigins(lines.Tokens()), origins.String())
		})
	}
}

func TestNewLines_IndentLevelProgression(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		root:
		  level1:
		    level2:
		      level3: value
		    back2: val
		  back1: val
		end: val
	`)
	lines := newLines(input)

	// Expected indent levels per line (based on go-yaml scanner behavior):
	// Line 1: root: -> level 0.
	// Line 2:   level1: -> level 1.
	// Line 3:     level2: -> level 2.
	// Line 4:       level3: value -> level 3.
	// Line 5:     back2: val -> level 2.
	// Line 6:   back1: val -> level 1.
	// Line 7: end: val -> level 0.
	wantLevels := []int{0, 1, 2, 3, 2, 1, 0}

	require.Equal(t, len(wantLevels), lines.Len())

	for i, ln := range lines.All() {
		require.NotEmpty(t, ln.Tokens(), "line %d", i+1)
		assert.Equal(t, wantLevels[i], ln.Token(0).Position.IndentLevel, "IndentLevel mismatch at line %d", i+1)
	}
}

func TestNewLines_BlockScalars(t *testing.T) {
	t.Parallel()

	// Tests for block scalar (literal | and folded >) handling.

	t.Run("position semantics", func(t *testing.T) {
		t.Parallel()

		// Block scalar content has one part on each line that it spans.
		// The part on the first line that holds text keeps the content's
		// Column, which names the text past the indentation, and its
		// Offset. Every later part starts at column 1 with the indentation
		// inside it, as a blank line before the text does. The last part
		// that holds content carries the Value, whether content follows
		// the scalar or not.
		type part struct {
			value string
			col   int
		}

		tcs := map[string]struct {
			input string
			want  []part // The content's part on each line from line on.
			line  int    // Line of the content's first part.
		}{
			"literal one line followed by a key": {
				input: stringtest.LinesLF(
					"key: |",
					"  content",
					"next: value",
				),
				line: 2,
				want: []part{{col: 3, value: "content\n"}},
			},
			"literal one line with a final newline": {
				input: stringtest.LinesLF(
					"key: |",
					"  content",
				),
				line: 2,
				want: []part{{col: 3, value: "content\n"}},
			},
			"literal two lines": {
				input: stringtest.Input(`
					key: |
					  line1
					  line2
				`),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "line1\nline2"}},
			},
			"literal two lines with a final newline": {
				input: stringtest.LinesLF(
					"key: |",
					"  line1",
					"  line2",
				),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "line1\nline2\n"}},
			},
			"literal three lines": {
				input: stringtest.Input(`
					key: |
					  a
					  b
					  c
				`),
				line: 2,
				want: []part{{col: 3}, {col: 1}, {col: 1, value: "a\nb\nc"}},
			},
			"literal three lines with a final newline": {
				input: stringtest.LinesLF(
					"key: |",
					"  a",
					"  b",
					"  c",
				),
				line: 2,
				want: []part{{col: 3}, {col: 1}, {col: 1, value: "a\nb\nc\n"}},
			},
			"literal three lines followed by a key": {
				input: stringtest.LinesLF(
					"key: |",
					"  a",
					"  b",
					"  c",
					"next: data",
				),
				line: 2,
				want: []part{{col: 3}, {col: 1}, {col: 1, value: "a\nb\nc\n"}},
			},
			"folded two lines": {
				input: stringtest.Input(`
					key: >
					  first
					  second
				`),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "first second"}},
			},
			"literal with strip": {
				input: stringtest.Input(`
					key: |-
					  line1
					  line2
				`),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "line1\nline2"}},
			},
			"literal with keep and trailing blank": {
				input: stringtest.LinesLF(
					"key: |+",
					"  line1",
					"  line2",
					"",
				),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "line1\nline2\n\n"}, {col: 1}},
			},
			"literal followed by a key": {
				input: stringtest.LinesLF(
					"key: |",
					"  line1",
					"  line2",
					"next: 1",
				),
				line: 2,
				want: []part{{col: 3}, {col: 1, value: "line1\nline2\n"}},
			},
			"deeper indentation": {
				input: stringtest.LinesLF(
					"a:",
					"  key: |",
					"    line1",
					"    line2",
					"  next: 1",
				),
				line: 3,
				want: []part{{col: 5}, {col: 1, value: "line1\nline2\n"}},
			},
			"leading blank line": {
				input: stringtest.LinesLF(
					"key: |",
					"",
					"  line2",
					"next: 1",
				),
				line: 2,
				want: []part{{col: 1}, {col: 3, value: "\nline2\n"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := requireRoundtrip(t, tc.input)

				require.NoError(t, yamltest.ValidateLines(lines))
				require.Equal(t, lineCount(tc.input), lines.Len())

				content := blockScalarContent(t, tc.input)
				text := false

				for i, want := range tc.want {
					parts := lines.Line(tc.line - 1 + i).Tokens()
					require.Len(t, parts, 1, "line %d", tc.line+i)

					got := parts[0]
					assert.Equal(t, token.StringType, got.Type, "part %q", got.Origin)
					assert.Equal(t, tc.line+i, got.Position.Line, "part %q", got.Origin)
					assert.Equal(t, want.col, got.Position.Column, "part %q", got.Origin)
					assert.Equal(t, want.value, got.Value, "part %q", got.Origin)

					if !text && strings.TrimSpace(got.Origin) != "" {
						text = true

						assert.Equal(t, content.Position.Column, got.Position.Column, "part %q", got.Origin)
						assert.Equal(t, content.Position.Offset, got.Position.Offset, "part %q", got.Origin)
					}
				}

				assert.True(t, text, "a part holds the text of the content")
			})
		}
	})

	t.Run("empty content edge cases", func(t *testing.T) {
		t.Parallel()

		// A block scalar can lack content, as when another key or the end
		// of the document follows "key: |\n".

		tcs := map[string]string{
			"literal empty followed by key": stringtest.Input(`
				key: |
				next: value
			`),
			"folded empty followed by key": stringtest.Input(`
				key: >
				next: value
			`),
			"literal empty at end": stringtest.Input(`
				key: |
			`),
			"literal strip empty": stringtest.Input(`
				key: |-
				next: value
			`),
			"literal keep empty at end":      "key: |+\n",
			"folded keep empty at end":       "- >+\n",
			"literal keep then dropped line": "key: |+\n!",
		}

		for name, input := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := requireRoundtrip(t, input)

				require.NoError(t, yamltest.ValidateLines(lines))

				// The lexer places the empty content of a scalar that
				// keeps its trailing lines past the end of the source.
				// That content must not add a line that the file does not
				// have.
				assert.Equal(t, lineCount(input), lines.Len())
			})
		}
	})

	t.Run("values after chomping and folding", func(t *testing.T) {
		t.Parallel()

		// The chomping indicator decides which trailing line breaks the
		// Value keeps.
		// - strip (-): Remove all trailing newlines.
		// - clip (default): Keep single trailing newline.
		// - keep (+): Keep all trailing newlines.

		tcs := map[string]struct {
			input string
			want  string // Value of the block scalar.
		}{
			"literal keep with trailing blanks": {
				input: stringtest.LinesLF(
					"key: |+",
					"  content",
					"",
				),
				want: "content\n\n",
			},
			"literal strip with content": {
				input: stringtest.LinesLF(
					"key: |-",
					"  content",
				),
				want: "content",
			},
			"literal clip default": {
				input: stringtest.LinesLF(
					"key: |",
					"  content",
				),
				want: "content\n",
			},
			"folded keep with trailing blanks": {
				input: stringtest.LinesLF(
					"key: >+",
					"  line1",
					"  line2",
					"",
				),
				want: "line1 line2\n\n",
			},
			"folded strip": {
				input: stringtest.LinesLF(
					"key: >-",
					"  line1",
					"  line2",
				),
				want: "line1 line2",
			},
			"literal keep multiple trailing": {
				input: stringtest.LinesLF(
					"key: |+",
					"  content",
					"",
					"",
				),
				want: "content\n\n\n",
			},

			// Adjacent lines of a folded scalar fold to a space. A blank
			// line between them keeps a line break instead, and each blank
			// line after the first keeps one more.
			"folded without a blank line": {
				input: stringtest.LinesLF(
					"text: >",
					"  first",
					"  second",
				),
				want: "first second\n",
			},
			"folded with a blank line": {
				input: stringtest.LinesLF(
					"text: >",
					"  first",
					"",
					"  second",
				),
				want: "first\nsecond\n",
			},
			"folded with multiple blank lines": {
				input: stringtest.LinesLF(
					"text: >",
					"  first",
					"",
					"",
					"  second",
				),
				want: "first\n\nsecond\n",
			},
			// A literal scalar keeps its blank lines as they are.
			"literal with a blank line": {
				input: stringtest.LinesLF(
					"text: |",
					"  first",
					"",
					"  second",
				),
				want: "first\n\nsecond\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := requireRoundtrip(t, tc.input)

				assert.Equal(t, lineCount(tc.input), lines.Len())
				assert.Equal(t, tc.want, blockScalarValue(t, lines))
			})
		}
	})
}

// blockScalarValue returns the Value of the one part that carries a Value
// on the lines after the first. The input behind lines holds a block
// scalar whose header ends the first line and whose content fills every
// line after it.
func blockScalarValue(t *testing.T, lines line.Lines) string {
	t.Helper()

	var values []string

	for _, ln := range lines.Within(position.NewSpan(1, lines.Len())) {
		for _, part := range ln.Tokens() {
			if part.Value != "" {
				values = append(values, part.Value)
			}
		}
	}

	require.Len(t, values, 1, "one content part should carry the Value")

	return values[0]
}

// blockScalarContent returns the lexer's token for the content of the
// first block scalar of input, which follows its header.
func blockScalarContent(t *testing.T, input string) *token.Token {
	t.Helper()

	tks := tokens.Tokenize(input)

	i := slices.IndexFunc(tks, func(tk *token.Token) bool {
		return tk.Type == token.LiteralType || tk.Type == token.FoldedType
	})
	require.GreaterOrEqual(t, i, 0, "expected a block scalar header")
	require.Less(t, i+1, len(tks), "expected content after the block scalar header")

	return tks[i+1]
}

func TestNewLines_MultilineFlowScalars(t *testing.T) {
	t.Parallel()

	// A plain or quoted scalar that spans lines has one part on each of
	// them, and that part is the last on its line. The first part keeps
	// the scalar's Column and Offset and carries its Value, which block
	// scalars put on their last content part instead. Every later part is
	// alone on its line, starts at column 1 with the indentation inside
	// it, and has an empty Value.
	tcs := map[string]struct {
		input string
		want  []string // Value of the scalar's part on each line from line on.
		typ   token.Type
		line  int // Line of the scalar's first part.
		col   int // Column of the scalar's first part.
	}{
		"plain multiline two lines": {
			input: stringtest.Input(`
				key: this is
				  continued
			`),
			typ:  token.StringType,
			line: 1,
			col:  6,
			want: []string{"this is continued", ""},
		},
		"plain multiline three lines": {
			input: stringtest.Input(`
				key: first
				  second
				  third
			`),
			typ:  token.StringType,
			line: 1,
			col:  6,
			want: []string{"first second third", "", ""},
		},
		"plain multiline with more indent": {
			input: stringtest.Input(`
				parent:
				  child: line one
				    continued line
			`),
			typ:  token.StringType,
			line: 2, // First line of the value.
			col:  10,
			want: []string{"line one continued line", ""},
		},
		// The quoted scalars hold actual line breaks, not escaped ones.
		"double quoted with actual newline": {
			input: stringtest.LinesLF(
				`key: "line1`,
				`  line2"`,
			),
			typ:  token.DoubleQuoteType,
			line: 1,
			col:  6,
			want: []string{"line1 line2", ""},
		},
		"double quoted with multiple newlines": {
			input: stringtest.LinesLF(
				`key: "a`,
				"  b",
				`  c"`,
			),
			typ:  token.DoubleQuoteType,
			line: 1,
			col:  6,
			want: []string{"a b c", "", ""},
		},
		"single quoted with actual newline": {
			input: stringtest.LinesLF(
				"key: 'line1",
				"  line2'",
			),
			typ:  token.SingleQuoteType,
			line: 1,
			col:  6,
			want: []string{"line1 line2", ""},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := requireRoundtrip(t, tc.input)
			require.Equal(t, tc.line-1+len(tc.want), lines.Len())

			scalar := multilineToken(t, tc.input, tc.typ)

			for i, want := range tc.want {
				parts := lines.Line(tc.line - 1 + i).Tokens()
				require.NotEmpty(t, parts, "line %d", tc.line+i)

				part := parts[len(parts)-1]
				assert.Equal(t, tc.typ, part.Type, "part %q", part.Origin)
				assert.Equal(t, tc.line+i, part.Position.Line, "part %q", part.Origin)
				assert.Equal(t, want, part.Value, "part %q", part.Origin)

				if i == 0 {
					assert.Equal(t, tc.col, part.Position.Column, "part %q", part.Origin)
					assert.Equal(t, scalar.Position.Column, part.Position.Column, "part %q", part.Origin)
					assert.Equal(t, scalar.Position.Offset, part.Position.Offset, "part %q", part.Origin)
					assert.Equal(t, scalar.Value, part.Value, "part %q", part.Origin)

					continue
				}

				require.Len(t, parts, 1, "line %d", tc.line+i)
				assert.Equal(t, 1, part.Position.Column, "part %q", part.Origin)
			}
		})
	}
}

// multilineToken returns the lexer's token for the first scalar of type
// typ in input whose text crosses a line break.
func multilineToken(t *testing.T, input string, typ token.Type) *token.Token {
	t.Helper()

	tks := tokens.Tokenize(input)

	i := slices.IndexFunc(tks, func(tk *token.Token) bool {
		return tk.Type == typ && strings.Contains(strings.TrimSpace(tk.Origin), "\n")
	})
	require.GreaterOrEqual(t, i, 0, "expected a %s scalar whose text crosses a line break", typ)

	return tks[i]
}

func TestLines_Empty(t *testing.T) {
	t.Parallel()

	// These Lines do not hold any line, and neither does a view over them.
	tcs := map[string]line.Lines{
		"zero value":                 {},
		"NewLines with nil tokens":   line.NewLines(nil),
		"NewLines with empty tokens": newLines(""),
		"Collect with no lines":      line.Collect(),
	}

	for name, lines := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.True(t, lines.IsEmpty())
			assert.Equal(t, 0, lines.Len())
			assert.Equal(t, 0, lines.Width())
			assert.Nil(t, lines.Tokens())
			assert.Empty(t, lines.Content())
			assert.Empty(t, lines.String())
			assert.Nil(t, lines.SliceLines(yamltest.LineRange(0, 0, 3)))

			for range lines.All() {
				t.Fatal("expected no lines")
			}

			for range lines.Runes() {
				t.Fatal("expected no runes")
			}

			require.NoError(t, yamltest.ValidateLines(lines))

			view := line.NewView(lines)

			assert.Equal(t, 0, view.Count())
			assert.Panics(t, func() { view.Line(0) })
			assert.Empty(t, view.String())

			for range view.All() {
				t.Fatal("expected no lines in the view")
			}
		})
	}
}

// TestNewLines_BlankLineAbsorption documents how the go-yaml lexer handles
// blank lines. The lexer absorbs a blank line into the Origin of the token
// before it and does not emit a separate token. Lines.Tokens still returns
// the tokens unchanged, and TestNewLines_LineNumbers checks that NewLines
// yields one Line per source line.
func TestNewLines_BlankLineAbsorption(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string // Origin of the token for "value".
	}{
		"single blank line": {
			input: stringtest.LinesLF(
				"key: value",
				"",
				"next: data",
			),
			want: " value\n\n",
		},
		"multiple blank lines": {
			input: stringtest.LinesLF(
				"key: value",
				"",
				"",
				"next: data",
			),
			want: " value\n\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := requireRoundtrip(t, tc.input).Tokens()

			i := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk.Value == "value" })
			require.GreaterOrEqual(t, i, 0, "expected to find value token")
			assert.Equal(t, tc.want, tks[i].Origin)
		})
	}
}

func TestLines_TokenAt(t *testing.T) {
	t.Parallel()

	t.Run("returns the token that holds the position", func(t *testing.T) {
		t.Parallel()

		lines := newLines("key: value\n")

		tcs := map[string]struct {
			pos  position.Position
			want string
		}{
			"start of the line": {pos: position.New(0, 0), want: "key"},
			// Column 5 is the "v" of "value".
			"inside a later token": {pos: position.New(0, 5), want: "value"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				tk := lines.TokenAt(tc.pos)
				require.NotNil(t, tk)
				assert.Equal(t, tc.want, tk.Value)
			})
		}
	})

	t.Run("multiline token returns same source", func(t *testing.T) {
		t.Parallel()

		input := stringtest.Input(`
			key: |
			  line1
			  line2
		`)
		lines := newLines(input)

		// Get the source token from two lines of the literal block.
		tk1 := lines.TokenAt(position.New(1, 0))
		tk2 := lines.TokenAt(position.New(2, 0))

		require.NotNil(t, tk1)
		require.NotNil(t, tk2)
		// Both lines belong to the same source token, so TokenAt returns
		// the same original pointer for each.
		assert.Same(t, tk1, tk2)
	})

	t.Run("indentation returns the token after it", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			line  int
		}{
			"after plain value": {
				input: stringtest.LinesLF(
					"parent:",
					"  child: x",
					"  other: 1",
				),
				line: 2,
			},
			"after quoted value": {
				input: stringtest.LinesLF(
					"parent:",
					`  child: "x"`,
					"  other: 1",
				),
				line: 2,
			},
			"after bool value": {
				input: stringtest.LinesLF(
					"parent:",
					"  child: true",
					"  other: 1",
				),
				line: 2,
			},
			"after block scalar": {
				input: stringtest.LinesLF(
					"parent:",
					"  child: |",
					"    a",
					"  other: 1",
				),
				line: 3,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := newLines(tc.input)

				for col := range 2 {
					tk := lines.TokenAt(position.New(tc.line, col))
					require.NotNil(t, tk)
					assert.Equal(t, "other", tk.Value)
					assert.Equal(t,
						position.Ranges{yamltest.LineRange(tc.line, 2, 7)},
						lines.ContentRanges(tk))
				}
			})
		}
	})

	t.Run("blank line returns the scalar before it", func(t *testing.T) {
		t.Parallel()

		// The scalar before a blank line holds the line in its Origin,
		// whether spaces or a tab fill the line.
		tcs := map[string]struct {
			input string
			pos   position.Position
			want  string // Origin of the token.
		}{
			"space line in mapping": {
				input: stringtest.LinesLF(
					"a: 1",
					"  ",
					"b: 2",
				),
				pos:  position.New(1, 0),
				want: " 1\n  \n",
			},
			"tab line in mapping": {
				input: stringtest.LinesLF(
					"a: 1",
					"\t",
					"b: 2",
				),
				pos:  position.New(1, 0),
				want: " 1\n\t\n",
			},
			"tab line in sequence": {
				input: stringtest.LinesLF(
					"- a",
					"\t",
					"- b",
				),
				pos:  position.New(1, 0),
				want: " a\n\t\n",
			},
			"tab line in nested sequence": {
				input: stringtest.LinesLF(
					"a:",
					"  - 1",
					"\t",
					"  - 2",
				),
				pos:  position.New(2, 0),
				want: " 1\n\t\n",
			},
			"tab line with CRLF": {
				input: stringtest.LinesCRLF(
					"a: 1",
					"\t",
					"b: 2",
				),
				pos:  position.New(1, 0),
				want: " 1\r\n\t\r\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := newLines(tc.input)

				tk := lines.TokenAt(tc.pos)
				require.NotNil(t, tk)
				assert.Equal(t, tc.want, tk.Origin)
			})
		}
	})

	t.Run("a position no token holds returns nil", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			pos   position.Position
		}{
			"line before the first": {input: "key: value\n", pos: position.New(-1, 0)},
			"line past the last":    {input: "key: value\n", pos: position.New(999, 0)},
			"column past the line":  {input: "key: value\n", pos: position.New(0, 100)},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				lines := newLines(tc.input)

				assert.Nil(t, lines.TokenAt(tc.pos))
			})
		}
	})
}

func TestLines_TokenRanges(t *testing.T) {
	t.Parallel()

	// One line, where each token has one range. A position resolves to the
	// lexer's own token.
	singleTks := tokens.Tokenize("key: value\n")
	single := line.NewLines(singleTks)
	require.Same(t, singleTks[0], single.TokenAt(position.New(0, 0)))

	// A block scalar whose content is one lexer token on lines 1 and 2,
	// and the same two lines collected in reverse order. A position inside
	// the content resolves to the whole token.
	srcTks := tokens.Tokenize(stringtest.LinesLF(
		"key: |",
		"  line1",
		"  line2",
	))
	src := line.NewLines(srcTks)
	reversed := line.Collect(src.Line(2), src.Line(1))

	block := src.TokenAt(position.New(1, 2))
	require.Same(t, srcTks[len(srcTks)-1], block)
	require.Contains(t, block.Origin, "line1")

	// Two sections whose line numbers jump from 11 to 40, so the line
	// numbers of the tokens differ from the indices of their lines.
	gapped := line.NewLines(joinTokens(
		tokenizeAt(stringtest.LinesLF("key1: value1", "key2: value2"), 10),
		tokenizeAt(stringtest.LinesLF(
			"key3: |",
			"  a",
			"  b",
		), 40),
	))
	require.Equal(t, 5, gapped.Len())
	require.Equal(t, 40, gapped.Line(2).Number())

	// Two revisions interleaved as a diff shows them, where the deleted
	// and inserted lines each hold a "b" key at the same position.
	before := newLines(stringtest.LinesLF("a: 1", "b: 2"))
	after := newLines(stringtest.LinesLF("a: 1", "b: 3"))
	revisions := line.Collect(after.Line(0), before.Line(1), after.Line(1))

	// The same on lines that hold enough tokens to index them. The value 3
	// sits at the same position in each revision.
	longBefore := newLines(stringtest.LinesLF("a: 1", "b: [1, 2, 3, 4]"))
	longAfter := newLines(stringtest.LinesLF("a: 1", "b: [1, 2, 3, 5]"))
	longRevisions := line.Collect(longAfter.Line(0), longBefore.Line(1), longAfter.Line(1))
	require.Greater(t, len(longRevisions.Line(2).Tokens()), 8)

	// Values with spaces or tabs around their text, which the content
	// ranges leave out, and a position in the spaces that resolves to the
	// value.
	spacedTks := tokens.Tokenize("key:   value  \n")
	spaced := line.NewLines(spacedTks)
	require.Len(t, spacedTks, 3)
	require.Same(t, spacedTks[2], spaced.TokenAt(position.New(0, 6)))

	tabbed := newLines("a:\tb\t# c\n")
	tabbedValue := tabbed.TokenAt(position.New(0, 3))
	require.NotNil(t, tabbedValue)
	require.Equal(t, "\tb\t", tabbedValue.Origin)

	// A quoted scalar whose middle line holds only spaces.
	quotedTks := tokens.Tokenize(stringtest.LinesLF(
		"a: 'x",
		"   ",
		"  y'",
	))
	quoted := line.NewLines(quotedTks)
	require.Len(t, quotedTks, 3)
	require.Same(t, quotedTks[2], quoted.TokenAt(position.New(1, 0)))

	// A block scalar with a blank line between its lines.
	blankTks := tokens.Tokenize(stringtest.LinesLF(
		"key: |",
		"  a",
		"",
		"  b",
	))
	blank := line.NewLines(blankTks)
	require.Equal(t, "  a\n\n  b\n", blankTks[len(blankTks)-1].Origin)

	// A plain scalar that holds the indentation of the line after it.
	indentedTks := tokens.Tokenize(stringtest.LinesLF(
		"parent:",
		"  child: x",
		"  other: 1",
	))
	indented := line.NewLines(indentedTks)
	require.Equal(t, " x\n  ", indentedTks[4].Origin)

	// The ranges name indices in the collection, whatever the line numbers
	// of the tokens.
	tcs := map[string]struct {
		lines       line.Lines
		tk          *token.Token
		wantToken   position.Ranges
		wantContent position.Ranges
	}{
		// The lexer's own token matches by pointer identity.
		"lexer token": {
			lines:       single,
			tk:          singleTks[0],
			wantToken:   position.Ranges{yamltest.LineRange(0, 0, 3)},
			wantContent: position.Ranges{yamltest.LineRange(0, 0, 3)},
		},
		// The range of the value starts after the key, with the space
		// between them.
		"value token": {
			lines:       single,
			tk:          single.TokenAt(position.New(0, 5)),
			wantToken:   position.Ranges{yamltest.LineRange(0, 4, 10)},
			wantContent: position.Ranges{yamltest.LineRange(0, 5, 10)},
		},
		"multiline token has one range per line": {
			lines:       src,
			tk:          block,
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 7), yamltest.LineRange(2, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(1, 2, 7), yamltest.LineRange(2, 2, 7)},
		},
		"part token from Line.Tokens matches its own line": {
			lines:       src,
			tk:          src.Line(2).Token(0),
			wantToken:   position.Ranges{yamltest.LineRange(2, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(2, 2, 7)},
		},
		// A parser returns copies of the tokens that the caller gave it,
		// and a copy finds the same ranges as the original.
		"copy of a multiline token matches by its fields": {
			lines:       src,
			tk:          block.Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 7), yamltest.LineRange(2, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(1, 2, 7), yamltest.LineRange(2, 2, 7)},
		},
		"copy of a part token matches by its fields": {
			lines:       src,
			tk:          src.Line(1).Token(0).Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(1, 2, 7)},
		},
		"collected lexer token": {
			lines:       reversed,
			tk:          block,
			wantToken:   position.Ranges{yamltest.LineRange(0, 0, 7), yamltest.LineRange(1, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(0, 2, 7), yamltest.LineRange(1, 2, 7)},
		},
		"collected part token": {
			lines:       reversed,
			tk:          src.Line(1).Token(0),
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(1, 2, 7)},
		},
		"collected copy of a token": {
			lines:       reversed,
			tk:          block.Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(0, 0, 7), yamltest.LineRange(1, 0, 7)},
			wantContent: position.Ranges{yamltest.LineRange(0, 2, 7), yamltest.LineRange(1, 2, 7)},
		},
		"gapped lexer token": {
			lines:       gapped,
			tk:          gapped.TokenAt(position.New(3, 2)),
			wantToken:   position.Ranges{yamltest.LineRange(3, 0, 3), yamltest.LineRange(4, 0, 3)},
			wantContent: position.Ranges{yamltest.LineRange(3, 2, 3), yamltest.LineRange(4, 2, 3)},
		},
		"gapped part token": {
			lines:       gapped,
			tk:          gapped.Line(4).Token(0),
			wantToken:   position.Ranges{yamltest.LineRange(4, 0, 3)},
			wantContent: position.Ranges{yamltest.LineRange(4, 2, 3)},
		},
		"gapped copy of a token": {
			lines:       gapped,
			tk:          gapped.TokenAt(position.New(1, 6)).Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(1, 5, 12)},
			wantContent: position.Ranges{yamltest.LineRange(1, 6, 12)},
		},
		"inserted revision token": {
			lines:       revisions,
			tk:          revisions.TokenAt(position.New(2, 0)),
			wantToken:   position.Ranges{yamltest.LineRange(2, 0, 1)},
			wantContent: position.Ranges{yamltest.LineRange(2, 0, 1)},
		},
		"deleted revision token": {
			lines:       revisions,
			tk:          revisions.TokenAt(position.New(1, 0)),
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 1)},
			wantContent: position.Ranges{yamltest.LineRange(1, 0, 1)},
		},
		"revision part token": {
			lines:       revisions,
			tk:          revisions.Line(2).Token(0),
			wantToken:   position.Ranges{yamltest.LineRange(2, 0, 1)},
			wantContent: position.Ranges{yamltest.LineRange(2, 0, 1)},
		},
		"copy of a revision token": {
			// A copy does not hold a pointer to tell the revisions apart,
			// so it matches the token of each.
			lines:       revisions,
			tk:          revisions.TokenAt(position.New(2, 0)).Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 1), yamltest.LineRange(2, 0, 1)},
			wantContent: position.Ranges{yamltest.LineRange(1, 0, 1), yamltest.LineRange(2, 0, 1)},
		},
		"inserted revision token on a long line": {
			lines:       longRevisions,
			tk:          longRevisions.TokenAt(position.New(2, 10)),
			wantToken:   position.Ranges{yamltest.LineRange(2, 9, 11)},
			wantContent: position.Ranges{yamltest.LineRange(2, 10, 11)},
		},
		"deleted revision token on a long line": {
			lines:       longRevisions,
			tk:          longRevisions.TokenAt(position.New(1, 10)),
			wantToken:   position.Ranges{yamltest.LineRange(1, 9, 11)},
			wantContent: position.Ranges{yamltest.LineRange(1, 10, 11)},
		},
		"revision part token on a long line": {
			lines:       longRevisions,
			tk:          longRevisions.Line(2).Token(7),
			wantToken:   position.Ranges{yamltest.LineRange(2, 9, 11)},
			wantContent: position.Ranges{yamltest.LineRange(2, 10, 11)},
		},
		"copy of a revision token on a long line": {
			lines:       longRevisions,
			tk:          longRevisions.TokenAt(position.New(2, 10)).Clone(),
			wantToken:   position.Ranges{yamltest.LineRange(1, 9, 11), yamltest.LineRange(2, 9, 11)},
			wantContent: position.Ranges{yamltest.LineRange(1, 10, 11), yamltest.LineRange(2, 10, 11)},
		},
		"content excludes leading and trailing spaces": {
			lines:       spaced,
			tk:          spacedTks[2],
			wantToken:   position.Ranges{yamltest.LineRange(0, 4, 14)},
			wantContent: position.Ranges{yamltest.LineRange(0, 7, 12)},
		},
		"content excludes leading and trailing tabs": {
			lines:       tabbed,
			tk:          tabbedValue,
			wantToken:   position.Ranges{yamltest.LineRange(0, 2, 5)},
			wantContent: position.Ranges{yamltest.LineRange(0, 3, 4)},
		},
		"space-only part contributes no content range": {
			lines: quoted,
			tk:    quotedTks[2],
			wantToken: position.Ranges{
				yamltest.LineRange(0, 2, 5),
				yamltest.LineRange(1, 0, 3),
				yamltest.LineRange(2, 0, 4),
			},
			wantContent: position.Ranges{yamltest.LineRange(0, 3, 5), yamltest.LineRange(2, 2, 4)},
		},
		"line with only the line ending contributes no range": {
			lines:       blank,
			tk:          blankTks[len(blankTks)-1],
			wantToken:   position.Ranges{yamltest.LineRange(1, 0, 3), yamltest.LineRange(3, 0, 3)},
			wantContent: position.Ranges{yamltest.LineRange(1, 2, 3), yamltest.LineRange(3, 2, 3)},
		},
		"indentation of the next line is a range of its own": {
			lines:       indented,
			tk:          indentedTks[4],
			wantToken:   position.Ranges{yamltest.LineRange(1, 8, 10), yamltest.LineRange(2, 0, 2)},
			wantContent: position.Ranges{yamltest.LineRange(1, 9, 10)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.tk)
			assert.Equal(t, tc.wantToken, tc.lines.TokenRanges(tc.tk))
			assert.Equal(t, tc.wantContent, tc.lines.ContentRanges(tc.tk))
		})
	}

	t.Run("a token the lines do not hold has no ranges", func(t *testing.T) {
		t.Parallel()

		// The last token of other sits at the same position as the block
		// scalar content of src, but its text differs. So it does not
		// match any token.
		other := tokens.Tokenize(stringtest.LinesLF(
			"key: |",
			"  other",
			"  lines",
		))

		tcs := map[string]struct {
			lines line.Lines
			tk    *token.Token
		}{
			"nil token":                       {lines: single},
			"token of another stream":         {lines: single, tk: tokens.Tokenize("other: data\n")[0]},
			"same position in another stream": {lines: src, tk: other[len(other)-1]},
			"empty collection":                {lines: line.Lines{}, tk: singleTks[0]},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.Nil(t, tc.lines.TokenRanges(tc.tk))
				assert.Nil(t, tc.lines.ContentRanges(tc.tk))
			})
		}
	})
}

// TestNewLines_WhitespaceType verifies that NewLines assigns SpaceType to
// each part that holds only spaces and tabs. A part that belongs to a
// block scalar keeps the type of its token instead.
//
// The go-yaml lexer bundles whitespace such as the indentation of a line
// into the token that ends on the line before.
func TestNewLines_WhitespaceType(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		line  int // Index of the line whose first part is the indentation.
		want  token.Type
	}{
		// The lexer bundles " true\n  " into one boolean token, where "  "
		// is the indentation of "other". After splitting, the "  " part on
		// line 3 is SpaceType, not BoolType.
		"trailing whitespace becomes SpaceType": {
			input: stringtest.Input(`
				parent:
				  child: true
				  other: 1
			`),
			line: 2,
			want: token.SpaceType,
		},
		// The lexer bundles the indentation of "next" into the block
		// scalar token. Whitespace parts of block scalar content keep
		// StringType, so the "  " part on line 4 is not SpaceType.
		"block scalar whitespace preserved as StringType": {
			input: stringtest.Input(`
				root:
				  text: |
				    a
				  next: x
			`),
			line: 3,
			want: token.StringType,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := newLines(tc.input)
			require.Greater(t, lines.Len(), tc.line)

			parts := lines.Line(tc.line).Tokens()
			require.NotEmpty(t, parts)
			assert.Equal(t, "  ", parts[0].Origin)
			assert.Equal(t, tc.want, parts[0].Type)
		})
	}

	t.Run("nested indentation with boolean", func(t *testing.T) {
		t.Parallel()

		// A nested structure with boolean values.
		input := stringtest.Input(`
			root:
			  nested:
			    enabled: true
			    disabled: false
		`)
		lines := newLines(input)

		// Every part that holds only spaces and tabs is SpaceType.
		checked := 0
		for i, ln := range lines.All() {
			for _, tk := range ln.Tokens() {
				if strings.TrimSpace(tk.Origin) == "" && tk.Origin != "" && !strings.Contains(tk.Origin, "\n") {
					checked++

					assert.Equal(t, token.SpaceType, tk.Type,
						"pure horizontal whitespace should be SpaceType on line %d, got %s for Origin %q",
						i, tk.Type, tk.Origin)
				}
			}
		}

		// The indentation of "disabled" is one such part.
		require.Positive(t, checked)
	})
}

func TestLines(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		key: value
		list:
		  - one
	`)

	lines := newLines(input)

	t.Run("Len and IsEmpty", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, 3, lines.Len())
		assert.False(t, lines.IsEmpty())
	})

	t.Run("Width is the widest line", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, len("key: value"), lines.Width())
	})

	t.Run("Runes round-trips the input", func(t *testing.T) {
		t.Parallel()

		var sb strings.Builder

		for _, r := range lines.Runes() {
			sb.WriteRune(r)
		}

		assert.Equal(t, input, sb.String())
	})

	t.Run("RunesIn yields each rune once in content order", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			ranges []position.Range
			want   []position.Position
		}{
			"no ranges": {},
			"overlapping": {
				ranges: []position.Range{yamltest.LineRange(0, 0, 3), yamltest.LineRange(0, 1, 4)},
				want: []position.Position{
					position.New(0, 0), position.New(0, 1), position.New(0, 2), position.New(0, 3),
				},
			},
			"reverse line order": {
				ranges: []position.Range{yamltest.LineRange(2, 0, 2), yamltest.LineRange(0, 0, 2)},
				want: []position.Position{
					position.New(0, 0), position.New(0, 1), position.New(2, 0), position.New(2, 1),
				},
			},
			"reverse column order on one line": {
				ranges: []position.Range{yamltest.LineRange(1, 3, 5), yamltest.LineRange(1, 0, 2)},
				want: []position.Position{
					position.New(1, 0), position.New(1, 1), position.New(1, 3), position.New(1, 4),
				},
			},
			"across lines with the line ending": {
				ranges: []position.Range{
					position.NewRange(position.New(0, 8), position.New(1, 2)),
				},
				want: []position.Position{
					position.New(0, 8), position.New(0, 9), position.New(0, 10),
					position.New(1, 0), position.New(1, 1),
				},
			},
			"ending at the start of the next line": {
				ranges: []position.Range{
					position.NewRange(position.New(0, 9), position.New(1, 0)),
				},
				want: []position.Position{position.New(0, 9), position.New(0, 10)},
			},
			"a wide range and a narrow one that starts later": {
				ranges: []position.Range{
					position.NewRange(position.New(0, 0), position.New(2, 1)),
					position.NewRange(position.New(1, 4), position.New(2, 3)),
				},
				want: []position.Position{
					position.New(0, 0), position.New(0, 1), position.New(0, 2), position.New(0, 3),
					position.New(0, 4), position.New(0, 5), position.New(0, 6), position.New(0, 7),
					position.New(0, 8), position.New(0, 9), position.New(0, 10),
					position.New(1, 0), position.New(1, 1), position.New(1, 2), position.New(1, 3),
					position.New(1, 4), position.New(1, 5),
					position.New(2, 0), position.New(2, 1), position.New(2, 2),
				},
			},
			"negative start column": {
				ranges: []position.Range{yamltest.LineRange(1, -2, 1)},
				want:   []position.Position{position.New(1, 0)},
			},
			"inverted": {
				ranges: []position.Range{
					position.NewRange(position.New(1, 3), position.New(0, 0)),
					yamltest.LineRange(2, 3, 1),
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var got []position.Position

				for pos := range lines.RunesIn(tc.ranges...) {
					got = append(got, pos)
				}

				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("RunesIn yields the runes the ranges contain", func(t *testing.T) {
		t.Parallel()

		// Every range of the content, from every start to every end in
		// both orders, one at a time and all together.
		var ranges []position.Range

		for startLine := range 3 {
			for endLine := range 3 {
				for startCol := -1; startCol < 12; startCol += 3 {
					for endCol := 0; endCol < 12; endCol += 4 {
						ranges = append(ranges, position.NewRange(
							position.New(startLine, startCol),
							position.New(endLine, endCol),
						))
					}
				}
			}
		}

		contained := func(rs ...position.Range) []position.Position {
			var out []position.Position

			for pos := range lines.Runes() {
				if slices.ContainsFunc(rs, func(r position.Range) bool { return r.Contains(pos) }) {
					out = append(out, pos)
				}
			}

			return out
		}

		collect := func(rs ...position.Range) []position.Position {
			var out []position.Position

			for pos := range lines.RunesIn(rs...) {
				out = append(out, pos)
			}

			return out
		}

		for _, r := range ranges {
			assert.Equal(t, contained(r), collect(r), "range %s", r)
		}

		assert.Equal(t, contained(ranges...), collect(ranges...), "all ranges")
		assert.Empty(t, collect(), "no ranges")
	})

	t.Run("CRLF endings do not count toward width or runes", func(t *testing.T) {
		t.Parallel()

		lines := newLines(stringtest.LinesCRLF("key: value", "other: data"))

		assert.Equal(t, len("other: data"), lines.Width())

		var sb strings.Builder

		for pos, r := range lines.Runes() {
			if r == '\n' {
				assert.Equal(t, lines.Line(pos.Line).Width(), pos.Col)
			}

			sb.WriteRune(r)
		}

		assert.Equal(t, stringtest.LinesLF("key: value", "other: data"), sb.String())
	})
}

func TestCollect(t *testing.T) {
	t.Parallel()

	before := newLines(stringtest.LinesLF("a: 1", "b: 2"))
	after := newLines(stringtest.LinesLF("a: 1", "c: 3"))

	t.Run("holds the lines in the order given", func(t *testing.T) {
		t.Parallel()

		got := line.Collect(after.Line(0), before.Line(1), after.Line(1))

		require.Equal(t, 3, got.Len())
		assert.Same(t, after.Line(0), got.Line(0))
		assert.Same(t, before.Line(1), got.Line(1))
		assert.Same(t, after.Line(1), got.Line(2))
	})

	t.Run("copies the slice it is given", func(t *testing.T) {
		t.Parallel()

		ls := []*line.Line{before.Line(0), before.Line(1)}
		got := line.Collect(ls...)
		ls[0] = after.Line(0)

		assert.Same(t, before.Line(0), got.Line(0))
	})

	t.Run("panics on a nil line", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t, "line: Collect: line 1 is nil", func() {
			line.Collect(before.Line(0), nil)
		})
	})

	t.Run("Tokens returns a repeated line's tokens once", func(t *testing.T) {
		t.Parallel()

		got := line.Collect(before.Line(0), before.Line(1), before.Line(0)).Tokens()

		want := append(
			token.Tokens{},
			append(before.Line(0).SourceTokens(), before.Line(1).SourceTokens()...)...,
		)
		assert.Equal(t, want, got)
	})
}

func TestLines_Line(t *testing.T) {
	t.Parallel()

	lines := newLines(stringtest.LinesLF("a: 1", "b: 2"))

	assert.Equal(t, "a: 1", lines.Line(0).Content())
	assert.Equal(t, "b: 2", lines.Line(1).Content())
	assert.Panics(t, func() { lines.Line(2) })
	assert.Panics(t, func() { line.Lines{}.Line(0) })
}

func TestLines_SliceLines(t *testing.T) {
	t.Parallel()

	// Widths 4, 6, and 8.
	lines := newLines(stringtest.LinesLF(
		"a: 1",
		"bb: 22",
		"ccc: 333",
	))

	tcs := map[string]struct {
		input position.Range
		want  position.Ranges
	}{
		"single line range": {
			input: yamltest.LineRange(1, 1, 3),
			want:  position.Ranges{yamltest.LineRange(1, 1, 3)},
		},
		"every line but the last ends at its width": {
			input: position.NewRange(position.New(0, 3), position.New(2, 3)),
			want: position.Ranges{
				yamltest.LineRange(0, 3, 4),
				yamltest.LineRange(1, 0, 6),
				yamltest.LineRange(2, 0, 3),
			},
		},
		"end at column 0 stops on the line before": {
			input: position.NewRange(position.New(0, 1), position.New(2, 0)),
			want:  position.Ranges{yamltest.LineRange(0, 1, 4), yamltest.LineRange(1, 0, 6)},
		},
		"columns clamp to the line": {
			input: yamltest.LineRange(1, -2, 100),
			want:  position.Ranges{yamltest.LineRange(1, 0, 6)},
		},
		"lines outside the collection are left out": {
			input: position.NewRange(position.New(-1, 0), position.New(5, 2)),
			want: position.Ranges{
				yamltest.LineRange(0, 0, 4),
				yamltest.LineRange(1, 0, 6),
				yamltest.LineRange(2, 0, 8),
			},
		},
		"start past the width covers nothing on that line": {
			input: position.NewRange(position.New(0, 9), position.New(1, 2)),
			want:  position.Ranges{yamltest.LineRange(1, 0, 2)},
		},
		"empty range": {
			input: yamltest.LineRange(1, 3, 3),
			want:  nil,
		},
		"inverted columns on one line": {
			input: yamltest.LineRange(1, 3, 1),
			want:  nil,
		},
		"inverted lines": {
			input: position.NewRange(position.New(2, 0), position.New(1, 5)),
			want:  nil,
		},
		"inverted columns at the MinInt line": {
			input: yamltest.LineRange(math.MinInt, 5, 2),
			want:  nil,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, lines.SliceLines(tc.input))
		})
	}
}
