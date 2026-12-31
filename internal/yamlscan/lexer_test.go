package yamlscan_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// Reading names a patch of the copy that changes the token types or values
// that go-yaml's lexer gives an input.
type reading string

const (
	// The copy closes an unclosed flow collection at the document marker,
	// but go-yaml's lexer reads the later documents as the inside of the
	// collection.
	readFlow reading = "flow collection closed at a document marker"
	// The copy emits a tag that ends the input, but go-yaml's lexer drops
	// it.
	readTag reading = "tag that ends the input"
	// The copy keeps the rune after a double-quoted scalar that holds a
	// tab between its text, but go-yaml's lexer skips that rune.
	readTab reading = "rune after a double-quoted scalar with a tab"
	// The copy keeps a tab after the text of a plain scalar on its line in
	// the value, but go-yaml's lexer drops it.
	readPlainTab reading = "tab inside a plain scalar"
	// The copy reads a "?" before a line break as the indicator of an
	// explicit key, but go-yaml's lexer reads it as a plain scalar.
	readKey reading = "explicit key before a line break"
	// The copy reads a ":" right after a quoted key or a flow collection
	// key in a flow sequence as an indicator. Go-yaml's lexer reads it and
	// the text after it as a plain scalar.
	readAdjacent reading = "value right after the colon of a JSON-like key"
	// The copy reads a block scalar with keep chomping and without a line
	// as "", but go-yaml's lexer reads it as "\n".
	readKeepEmpty reading = "block scalar with keep chomping without a line"
	// The copy takes the indent of a value from a ":" that does not have a
	// key on its line. Go-yaml's lexer keeps the column of the last key or
	// indicator before the ":".
	readColon reading = "colon that opens its line"
	// The copy ends the value after a flow collection key of a block
	// mapping at the line break, but go-yaml's lexer folds the next line
	// into the value.
	readFlowKey reading = "value after a flow collection key of a block mapping"
	// The copy ends the value after an alias key or an empty key with a
	// tag or an anchor at the column of the key. Go-yaml's lexer folds the
	// next key of the mapping into the value.
	readPropertiesKey reading = "value after an alias key or an empty key with properties"
	// The copy drops the blank lines after a block scalar without text
	// under clip or strip chomping. Go-yaml's lexer reads them as text of
	// the next token.
	readEmptyBlock reading = "blank lines after a block scalar without text"
	// The copy reads a CRLF inside a quoted scalar as one line break, but
	// go-yaml's lexer reads the "\r" and the "\n" as two.
	readCRLF reading = "CRLF inside a quoted scalar"
	// The copy reads a "<<" that ends a plain scalar on several lines as
	// text of the scalar, but go-yaml's lexer reads it as a merge key.
	readMergeText reading = "plain scalar that ends in <<"
	// The copy reads an indicator inside a directive as a rune of a word,
	// but go-yaml's lexer reads it as in content.
	readDirective reading = "indicator inside a directive"
)

// Readings holds each input of the corpus whose token types or values
// differ from those of go-yaml's lexer, with the patch that makes them
// differ.
var readings = map[string]reading{
	"testdata/corpus/goyaml/2121a7c2c099b713.yaml":                                readDirective,
	"testdata/corpus/ny/00120d396df24ffe.yaml":                                    readPlainTab,
	"testdata/corpus/ny/020e1d155680ba18.yaml":                                    readTab,
	"testdata/corpus/ny/0a63f443bad091c2.yaml":                                    readFlow,
	"testdata/corpus/ny/170ab8343bfa65b2.yaml":                                    readFlow,
	"testdata/corpus/ny/17f762b9c537e335.yaml":                                    readEmptyBlock,
	"testdata/corpus/ny/1969605d538f4b9b.yaml":                                    readMergeText,
	"testdata/corpus/ny/1c1e6fbd6da10194.yaml":                                    readFlow,
	"testdata/corpus/ny/1c811ebbe7b2f54a.yaml":                                    readFlow,
	"testdata/corpus/ny/20c58616970d86e2.yaml":                                    readMergeText,
	"testdata/corpus/ny/2e75ad2905deeab3.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/311777353507d156.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/372d2e9802b34509.yaml":                                    readTag,
	"testdata/corpus/ny/37767ad8a8c8bb88.yaml":                                    readFlow,
	"testdata/corpus/ny/49633592044d7a83.yaml":                                    readTag,
	"testdata/corpus/ny/4ef13dcd7ba968bc.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/58ff94c6d6941ae1.yaml":                                    readTag,
	"testdata/corpus/ny/59e054ac018c07b2.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/667e2d6f550c0d3d.yaml":                                    readEmptyBlock,
	"testdata/corpus/ny/679407d47a809df9.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/6fe609943a0f0183.yaml":                                    readFlow,
	"testdata/corpus/ny/7616ef43fae08e8b.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/7639c9a81a881762.yaml":                                    readFlow,
	"testdata/corpus/ny/7ded788bd03ad325.yaml":                                    readMergeText,
	"testdata/corpus/ny/8389eaccdfc90948.yaml":                                    readTag,
	"testdata/corpus/ny/873ef8d7ce64ae87.yaml":                                    readFlow,
	"testdata/corpus/ny/8c8891b0297506d0.yaml":                                    readFlow,
	"testdata/corpus/ny/8cf93a89ea05cbf0.yaml":                                    readFlow,
	"testdata/corpus/ny/8d700bfa14c0a453.yaml":                                    readTag,
	"testdata/corpus/ny/9452d566d558341c.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/9e82b5ac83955dec.yaml":                                    readFlow,
	"testdata/corpus/ny/9e265f25b7ca24dc.yaml":                                    readFlowKey,
	"testdata/corpus/ny/a929cabe658d45dd.yaml":                                    readKeepEmpty,
	"testdata/corpus/ny/bce30c8a70314e21.yaml":                                    readFlow,
	"testdata/corpus/ny/c48f78e6fb5fa6fd.yaml":                                    readTag,
	"testdata/corpus/ny/c5cd9ce6e5f815f1.yaml":                                    readFlow,
	"testdata/corpus/ny/c72f638b107edba4.yaml":                                    readFlow,
	"testdata/corpus/ny/cd9937f542fa35fe.yaml":                                    readFlow,
	"testdata/corpus/ny/ce997ec7fd45f7f0.yaml":                                    readCRLF,
	"testdata/corpus/ny/d1891338a74debe0.yaml":                                    readTag,
	"testdata/corpus/ny/d3b1448f35c9e6d8.yaml":                                    readFlow,
	"testdata/corpus/ny/da44b184c7cf3b21.yaml":                                    readTag,
	"testdata/corpus/ny/f309731e7ef738c9.yaml":                                    readTag,
	"testdata/corpus/suite/anchors-on-empty-scalars.yaml":                         readPropertiesKey,
	"testdata/corpus/suite/invalid-document-markers-in-flow-style.yaml":           readFlow,
	"testdata/corpus/suite/single-pair-implicit-entries.yaml":                     readAdjacent,
	"testdata/corpus/suite/spec-example-7-16-flow-mapping-entries.yaml":           readKey,
	"testdata/corpus/suite/tags-on-empty-scalars.yaml":                            readPropertiesKey,
	"testdata/corpus/suite/various-combinations-of-explicit-block-mappings.yaml":  readColon,
	"testdata/corpus/suite/zero-indented-sequences-in-explicit-mapping-keys.yaml": readKey,
}

// place is the line, the column, and the rune offset of a rune, each
// counted from 1.
type place struct {
	Line, Column, Offset int
}

// joined returns the Origins of tks joined.
func joined(tks token.Tokens) string {
	var sb strings.Builder

	for _, tk := range tks {
		sb.WriteString(tk.Origin)
	}

	return sb.String()
}

// wantPlaces returns the place where each token of tks belongs in the
// joined Origins. A token that holds text belongs at the first rune of its
// text. A token without text belongs where the next text starts, or at the
// end of the last line when no text follows it. When the Origins hold
// whitespace alone, every token belongs at the first rune.
func wantPlaces(tks token.Tokens) []place {
	text := joined(tks)
	if strings.Trim(text, " \t\r\n") == "" {
		out := make([]place, len(tks))
		for i := range out {
			out[i] = place{Line: 1, Column: 1, Offset: 1}
		}

		return out
	}

	// The place of each rune of text, and of the rune past its end.
	places := make([]place, 0, utf8.RuneCountInString(text)+1)
	line, col := 1, 1

	for ln := range lineend.Lines(text) {
		for range ln {
			places = append(places, place{Line: line, Column: col, Offset: len(places) + 1})
			col++
		}

		if lineend.Trim(ln) != ln {
			line, col = line+1, 1
		}
	}

	places = append(places, place{Line: line, Column: col, Offset: len(places) + 1})

	endLine, endCol := lineend.Advance(1, 1, lineend.Trim(text))
	end := place{Line: endLine, Column: endCol, Offset: utf8.RuneCountInString(lineend.Trim(text)) + 1}

	out := make([]place, len(tks))
	pending := []int{}
	off := 0

	for i, tk := range tks {
		rest := strings.TrimLeft(tk.Origin, " \t\r\n")
		if rest == "" {
			pending = append(pending, i)
			off += utf8.RuneCountInString(tk.Origin)

			continue
		}

		at := places[off+utf8.RuneCountInString(tk.Origin)-utf8.RuneCountInString(rest)]
		for _, j := range append(pending, i) {
			out[j] = at
		}

		pending = pending[:0]
		off += utf8.RuneCountInString(tk.Origin)
	}

	for _, j := range pending {
		out[j] = end
	}

	return out
}

// typedValue holds the type and the value of a token.
type typedValue struct {
	Value string
	Type  token.Type
}

// typedValues returns the type and the value of each token of tks, and
// reports whether tks holds an invalid token.
func typedValues(tks token.Tokens) ([]typedValue, bool) {
	out := make([]typedValue, len(tks))
	invalid := false

	for i, tk := range tks {
		out[i] = typedValue{Type: tk.Type, Value: tk.Value}
		invalid = invalid || tk.Type == token.InvalidType
	}

	return out, invalid
}

// gotPlaces returns the place that the position of each token of tks
// names.
func gotPlaces(tks token.Tokens) []place {
	out := make([]place, len(tks))
	for i, tk := range tks {
		out[i] = place{Line: tk.Position.Line, Column: tk.Position.Column, Offset: tk.Position.Offset}
	}

	return out
}

// TestTokenize reads every input of the corpus. The Origins join to the
// source, no two tokens cut a CRLF, and each position names the place
// where its token belongs. The tokens have the types and values that
// go-yaml's lexer gives them, except for the inputs of readings. The test
// skips that check where either stream holds an invalid token, and where
// the lexer does not give a token, as for a source of whitespace alone.
func TestTokenize(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("testdata", "corpus", "*", "*.yaml"))
	require.NoError(t, err)
	require.Len(t, files, 1583)

	for _, file := range files {
		name := filepath.ToSlash(file)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := os.ReadFile(file)
			require.NoError(t, err)

			tks := yamlscan.Tokenize(string(src))

			want, wantInvalid := typedValues(lexer.Tokenize(string(src)))
			got, gotInvalid := typedValues(tks)

			switch {
			case len(want) == 0 || wantInvalid || gotInvalid:
			case readings[name] != "":
				assert.NotEqual(t, want, got, "types and values of a %s", readings[name])
			default:
				assert.Equal(t, want, got, "types and values")
			}

			assert.Equal(t, string(src), joined(tks))

			// One Origin holds the whole CRLF.
			for i := 1; i < len(tks); i++ {
				if strings.HasSuffix(tks[i-1].Origin, "\r") && strings.HasPrefix(tks[i].Origin, "\n") {
					assert.Fail(t, "CRLF cut", "token %d %q", i, tks[i].Origin)
				}
			}

			// A diff of the whole stream of a large input takes minutes,
			// so the test reports the first token that differs.
			wantAt, gotAt := wantPlaces(tks), gotPlaces(tks)
			for i := range wantAt {
				if !assert.Equal(t, wantAt[i], gotAt[i], "token %d %q", i, tks[i].Origin) {
					break
				}
			}
		})
	}
}

// tok holds the type and the Origin of a token.
type tok struct {
	Type   token.Type
	Origin string
}

// toks returns the type and the Origin of each token of tks.
func toks(tks token.Tokens) []tok {
	out := make([]tok, len(tks))
	for i, tk := range tks {
		out[i] = tok{Type: tk.Type, Origin: tk.Origin}
	}

	return out
}

// TestTokenize_Patches reads one input for each patch of the copy.
func TestTokenize_Patches(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  []tok
	}{
		"trailing spaces before a key": {
			input: "a: b  \n? c\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b  \n"},
				{token.MappingKeyType, "?"},
				{token.StringType, " c\n"},
			},
		},
		"explicit key in line with the first key after a map tag": {
			// Go-yaml reads the string "1 ? B" and a second ":".
			input: "!!map a: 1\n      ? b\n      : 2\n",
			want: []tok{
				{token.TagType, "!!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n      "},
				{token.MappingKeyType, "?"},
				{token.StringType, " b\n      "},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"implicit key in line with the first key after a map tag": {
			input: "!!map a: 1\n      b: 2\n",
			want: []tok{
				{token.TagType, "!!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n      "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"later key in line with the anchor of the first key after a map tag": {
			input: "!!map &x a: 1\r\n      ?\r\n",
			want: []tok{
				{token.TagType, "!!map "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n      "},
				{token.MappingKeyType, "?\r\n"},
			},
		},
		"later key after a verbatim set tag and a tab": {
			input: "!<tag:yaml.org,2002:set>\ta: !t 1\n                         &x b:\n",
			want: []tok{
				{token.TagType, "!<tag:yaml.org,2002:set>\t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.StringType, "1\n                         "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " b"},
				{token.MappingValueType, ":\n"},
			},
		},
		"later quoted keys after a map tag": {
			// The " #" and the ": " inside the quotes do not end the key.
			input: "!!map a: 1\n      'b # ''c': 2\n      \"d\\\" # e: f\": 3\n",
			want: []tok{
				{token.TagType, "!!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n      "},
				{token.SingleQuoteType, "'b # ''c'"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n      "},
				{token.DoubleQuoteType, "\"d\\\" # e: f\""},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 3\n"},
			},
		},
		"later key after a map tag of a handle": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n!e!map a: 1\n       b: 2\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, " tag:yaml.org,2002:"},
				{token.DocumentHeaderType, "\n---"},
				{token.TagType, "\n!e!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n       "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"later key after a map tag of a custom secondary handle": {
			// Control: "!!map" is a local tag here.
			input: "%TAG !! tag:x,1:\n---\n!!map a: 1\n      ? b\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !!"},
				{token.StringType, " tag:x,1:"},
				{token.DocumentHeaderType, "\n---"},
				{token.TagType, "\n!!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 1\n      ? b\n"},
			},
		},
		"later key after a local tag": {
			// Control: the parser does not read a key in this column.
			input: "!t a: 1\n   ? b\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 1\n   ? b\n"},
			},
		},
		"text that does not start a key in line with the first key after a map tag": {
			// Control: each line continues the plain value.
			input: "!!map a: 1\n      ?b\n      - c:d\n      'e # f: g\n",
			want: []tok{
				{token.TagType, "!!map "},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 1\n      ?b\n      - c:d\n      'e "},
				{token.CommentType, "# f: g\n"},
			},
		},
		"whitespace alone": {
			input: "  \n",
			want:  []tok{{token.StringType, "  \n"}},
		},
		"three dots before a rune of a plain scalar": {
			// Go-yaml reads a document end marker and the string x.
			input: "...x\n",
			want:  []tok{{token.StringType, "...x\n"}},
		},
		"three dots before a hash": {
			// Go-yaml reads a document end marker and a comment.
			input: "...#c\n",
			want:  []tok{{token.StringType, "...#c\n"}},
		},
		"tab at the indent of the parent of a block scalar": {
			// Go-yaml reads the tab as content of the block.
			input: "a:\n  b: |\n  \tfoo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  b"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "  \t"},
				{token.StringType, "foo\n"},
			},
		},
		"text right after a header that ends the input": {
			// Go-yaml drops the last rune and reads an empty value.
			input: "a: >-x",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " >-x"},
			},
		},
		"tag with a colon at its end that ends the input": {
			// Go-yaml drops the tag.
			input: "a: !t:",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t:"},
			},
		},
		"hash right after the chomping indicator of a header": {
			input: "a: >-#c\n  x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " >-#c\n"},
				{token.StringType, "  x\n"},
			},
		},
		"comment after a header at the end": {
			input: "a: | #c",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " | "},
				{token.CommentType, "#c"},
			},
		},
		"hash right after a comma of a flow sequence": {
			// Go-yaml reads a comment after the comma.
			input: "[a,#c\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.InvalidType, "#c"},
				{token.SequenceEndType, "\n]\n"},
			},
		},
		"hash right after the end of a flow sequence": {
			// Go-yaml reads a comment after the "]".
			input: "[a]#c\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.InvalidType, "#c\n"},
			},
		},
		"hash right after a closing quote": {
			// Go-yaml reads a comment after the quoted scalar.
			input: "key: 'x'#c\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SingleQuoteType, " 'x'"},
				{token.InvalidType, "#c\n"},
			},
		},
		"hash right after the colon of a JSON-like key": {
			// Go-yaml reads a comment after the colon.
			input: "{\"a\":#c\n}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.DoubleQuoteType, "\"a\""},
				{token.MappingValueType, ":"},
				{token.InvalidType, "#c"},
				{token.MappingEndType, "\n}\n"},
			},
		},
		"hash inside a plain scalar of a flow sequence": {
			input: "[a#c\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a#c\n"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"hash after a space after a comma of a flow sequence": {
			input: "[a, #c\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.CommentType, " #c\n"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"space before the colon of an alias key": {
			input: "*a : 2\n",
			want: []tok{
				{token.AliasType, "*"},
				{token.StringType, "a"},
				{token.MappingValueType, " :"},
				{token.IntegerType, " 2\n"},
			},
		},
		"value after an alias key": {
			// Go-yaml folds the next line into the value, as " b\nc".
			input: "*x : b\nc: d\n",
			want: []tok{
				{token.AliasType, "*"},
				{token.StringType, "x"},
				{token.MappingValueType, " :"},
				{token.StringType, " b\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after a tagged empty key": {
			// Go-yaml folds the next line into the value, as " b\nc".
			input: "!!str : b\nc: d\n",
			want: []tok{
				{token.TagType, "!!str "},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after a tagged empty key below a sequence entry": {
			// Go-yaml ends the value at the column of the "-", so it folds
			// the next key into the value, as " a\n  b".
			input: "-\n  !!null : a\n  b: c\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.TagType, "\n  !!null "},
				{token.MappingValueType, ":"},
				{token.StringType, " a\n  "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c\n"},
			},
		},
		"value after an empty key in a sequence entry": {
			// Go-yaml ends the value at the column of the "-", so it folds
			// the next key into the value, as " b\n  c".
			input: "- : b\n  c: d\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.MappingValueType, " :"},
				{token.StringType, " b\n  "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after an empty key in a sequence entry before the next entry": {
			input: "- : b\n  c: d\n- e\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.MappingValueType, " :"},
				{token.StringType, " b\n  "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
				{token.SequenceEntryType, "-"},
				{token.StringType, " e\n"},
			},
		},
		"value after an empty key in an explicit key": {
			// Go-yaml ends the value at the column of the "?", so it folds
			// the next key into the value, as " b\n  c".
			input: "? : b\n  c: d\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MappingValueType, " :"},
				{token.StringType, " b\n  "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after an empty key in an explicit key before its value": {
			input: "? : b\n  c: d\n: e\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MappingValueType, " :"},
				{token.StringType, " b\n  "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " e\n"},
			},
		},
		"value after a flow collection key of a block mapping": {
			// Go-yaml folds the next line into the value, as " b\nc".
			input: "[a]: b\nc: d\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after a nested flow collection key of a block mapping": {
			// The value of the outer key ends at the outer "[".
			input: "[[a]: b]: c\nd: e\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " c\n"},
				{token.StringType, "d"},
				{token.MappingValueType, ":"},
				{token.StringType, " e\n"},
			},
		},
		"value after a flow collection key of a compact mapping": {
			// The key is the first key of a compact mapping in the node of
			// an explicit key. Go-yaml folds the next line into the value,
			// as " b\n  c".
			input: "? [a]: b\n  c: d\n: e\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " e\n"},
			},
		},
		"value after a flow collection key of a compact mapping in a nested explicit key": {
			// The node of the inner key is a compact mapping whose first
			// key is a flow collection. Go-yaml folds the next line into
			// the value, as " b\n    c".
			input: "? ? [a]: b\n    c: d\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MappingKeyType, " ?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n    "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after a stray flow sequence end": {
			// A "]" that does not close a collection is not a key, so the
			// value folds the next line as go-yaml folds it.
			input: "[a]]: b\nc: d\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\nc"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"value after an explicit flow collection key": {
			// The ":" opens a line below the key, so the value spans
			// lines.
			input: "? [a]\n: b\n  c\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " b\n  c\n"},
			},
		},
		"hex escape": {
			input: `a: "\x41"` + "\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, ` "\x41"` + "\n"},
			},
		},
		"unicode escape that swallows the quote": {
			input: `a: "\u12"` + "\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, ` "\u12"` + "\n"},
			},
		},
		"abandoned unicode escape": {
			// The scan reads the escape again from its backslash.
			input: `a: "\u: 1`,
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, ` "`},
				{token.StringType, `\u`},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
			},
		},
		"crlf after a comment": {
			input: "# c\r\nd: 1\r\n",
			want: []tok{
				{token.CommentType, "# c\r\n"},
				{token.StringType, "d"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"crlf after an alias": {
			input: "- *a\r\n- b\r\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.AliasType, " *"},
				{token.StringType, "a"},
				{token.SequenceEntryType, "\r\n-"},
				{token.StringType, " b\r\n"},
			},
		},
		"crlf after a tag": {
			input: "a: !t\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\r\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"text after a block scalar header": {
			input: "a: |x\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " |x\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"text after a block scalar header that ends the input": {
			input: `key: >"q"`,
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, ` >"q"`},
			},
		},
		"tab before a sequence entry": {
			input: "\t- a\n",
			want: []tok{
				{token.InvalidType, "\t-"},
				{token.StringType, " a\n"},
			},
		},
		"tab that indents the last line of a block scalar at the end of the input": {
			input: "a: |\n  x\n\t",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "  x\n\t"},
			},
		},
		"blank line with more spaces than a content rune that ends the input": {
			input: "a: |\n    \n  x",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "    \n  x"},
			},
		},
		"tab that indents a later line of a quoted scalar": {
			input: "a: \"x\n\ty\"\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"x\n\t"},
				{token.StringType, "y\"\n"},
			},
		},
		"tab that indents a line after a tab in a double-quoted scalar": {
			input: "a: \"x\ty\n\t\n---\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"x\ty\n\t"},
				{token.DocumentHeaderType, "\n---"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"comment on a line that a tab indents after a tab in a double-quoted scalar": {
			input: "a: \"\t]\n\t#c\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"\t]\n\t"},
				{token.CommentType, "#c\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a sequence entry on the line after a tag is refused": {
			input: "!t\n\t- a\n",
			want: []tok{
				{token.TagType, "!t\n"},
				{token.InvalidType, "\t-"},
				{token.StringType, " a\n"},
			},
		},
		"tab before a key on the line after a comment that ends with a crlf is refused": {
			input: "# c\r\n\ta: 1\r\n",
			want: []tok{
				{token.CommentType, "# c\r\n"},
				{token.InvalidType, "\ta:"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"tab before a key on the line after an invalid block scalar header is refused": {
			input: "|x\n\ta: |\n---\nc: 1\n",
			want: []tok{
				{token.InvalidType, "|x\n"},
				{token.InvalidType, "\ta:"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.DocumentHeaderType, "---"},
				{token.StringType, "\nc"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a key on the line after a document header is refused": {
			input: "---\n\tb: 2\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.InvalidType, "\n\tb:"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a sequence entry on the line after a document header is refused": {
			input: "---\n\t- 1\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.InvalidType, "\n\t-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a key on the line after a blank line is refused": {
			input: "\n\tb: 2\n",
			want: []tok{
				{token.InvalidType, "\n\tb:"},
				{token.IntegerType, " 2\n"},
			},
		},
		"space and a tab before a key in a block mapping is refused": {
			input: "a:\n \tb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n \tb:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab on a later line of a plain scalar before a ':' keeps the scalar": {
			input: "a: 1\n \tb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 1\n \tb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab on a later line of a plain scalar in a sequence entry before a ':' keeps the scalar": {
			input: "- a\n \tb: 1\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.StringType, " a\n \tb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a key on the line after a flow mapping start": {
			input: "{\n\tb: 2}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "\n\tb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab before a sequence entry on the line after a flow sequence entry": {
			input: "[a,\n\t- b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.InvalidType, "\n\t-"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tab before an explicit key is refused": {
			input: "\t? a\n: 1\n",
			want: []tok{
				{token.InvalidType, "\t?"},
				{token.StringType, " a\n"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before an explicit key after a sequence entry is refused": {
			input: "- \t? a\n  : 1\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " \t?"},
				{token.StringType, " a\n  "},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before an explicit key in a flow mapping": {
			input: "{\t? a : 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "\t?"},
				{token.StringType, " a "},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab before an explicit key on the line after a flow mapping start": {
			input: "{\n\t? a : 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "\n\t?"},
				{token.StringType, " a "},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab before a sequence entry in a flow sequence": {
			input: "[\t- a]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "\t-"},
				{token.StringType, " a"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"two spaces and a tab before a key are refused": {
			input: "  \tb: 1\n",
			want: []tok{
				{token.InvalidType, "  \tb:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a double-quoted key is refused": {
			input: "\t\"b\": 2\n",
			want: []tok{
				{token.InvalidType, "\t\"b\":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a single-quoted key is refused": {
			input: "\t'b': 2\n",
			want: []tok{
				{token.InvalidType, "\t'b':"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a quoted key on the line after a document header is refused": {
			input: "---\n\t\"b\": 2\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.InvalidType, "\n\t\"b\":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a quoted key after a sequence entry is refused": {
			input: "- \t\"b\": 2\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " \t\"b\":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"space and a tab before a quoted key in a block mapping are refused": {
			input: "a:\n \t\"b\": 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n \t\"b\":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a tagged key is refused": {
			input: "\t!t b: 2\n",
			want: []tok{
				{token.InvalidType, "\t!t b:"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before an anchored quoted key is refused": {
			input: "\t&x \"b\": 2\n",
			want: []tok{
				{token.InvalidType, "\t&x \"b\":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before an alias key is refused": {
			input: "\t*x : 2\n",
			want: []tok{
				{token.InvalidType, "\t*x :"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before an empty tagged key is refused": {
			input: "\t!!null : a\n",
			want: []tok{
				{token.InvalidType, "\t!!null :"},
				{token.StringType, " a\n"},
			},
		},
		"tab before a flow sequence key is refused": {
			input: "\t[a]: 1\n",
			want: []tok{
				{token.InvalidType, "\t[a]:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a flow mapping key is refused": {
			input: "\t{a: b}: 1\n",
			want: []tok{
				{token.InvalidType, "\t{a: b}:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a nested flow collection key is refused": {
			input: "\t[[a], {b: c}]: 1\n",
			want: []tok{
				{token.InvalidType, "\t[[a], {b: c}]:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a flow sequence key after a sequence entry is refused": {
			input: "- \t[a]: 1\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " \t[a]:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a tagged flow sequence key is refused": {
			input: "\t!t [a]: 1\n",
			want: []tok{
				{token.InvalidType, "\t!t [a]:"},
				{token.IntegerType, " 1\n"},
			},
		},
		// A tab after the "[" of a flow key separates the items of the
		// flow collection, so it does not indent the key.
		"tab after the start of a flow sequence key": {
			input: "[\ta]: 1\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "\ta"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		// The flow key opens on the line above its ":", so the tab does not
		// indent a key on the line of the ":".
		"tab before a flow sequence key that spans lines": {
			input: "\t[a,\nb]: 1\n",
			want: []tok{
				{token.SequenceStartType, "\t["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.StringType, "\nb"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before a quoted key with a tab before its colon is refused": {
			input: "\t\"a\"\t: 1\n",
			want: []tok{
				{token.InvalidType, "\t\"a\"\t:"},
				{token.IntegerType, " 1\n"},
			},
		},
		// The anchor stands on the line above the key, so the line of the
		// key does not hold a tab.
		"tab before an anchor on the line above a key": {
			input: "\t&x\nb: 1\n",
			want: []tok{
				{token.AnchorType, "\t&"},
				{token.StringType, "x"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		// A tab after a property is separation, not indentation.
		"tab between an anchor and a quoted key": {
			input: "&x \t\"b\": 2\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x \t"},
				{token.DoubleQuoteType, "\"b\""},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a quoted key on the line after a flow mapping start": {
			input: "{\n\t\"b\": 2}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.DoubleQuoteType, "\n\t\"b\""},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2"},
				{token.MappingEndType, "}\n"},
			},
		},
		// The ":" stands on the line below the key, so the tab after the
		// "?" is separation.
		"tab before a quoted explicit key": {
			input: "? \t\"b\"\n: 1\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.DoubleQuoteType, " \t\"b\""},
				{token.MappingValueType, "\n:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before a key on the line after a document header are refused": {
			input: "---\n  \tb: 2\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.InvalidType, "\n  \tb:"},
				{token.IntegerType, " 2\n"},
			},
		},
		"two spaces and a tab before a key in a block mapping are refused": {
			input: "a:\n  \tb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n  \tb:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"three spaces and a tab before a key in a block mapping are refused": {
			input: "a:\n   \tb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n   \tb:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before a sequence entry are refused": {
			input: "  \t- 1\n",
			want: []tok{
				{token.InvalidType, "  \t-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before a sequence entry in a block mapping are refused": {
			input: "a:\n  \t- 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n  \t-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before a key after a sequence entry are refused": {
			input: "-  \tb: 1\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, "  \tb:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before a sequence entry after a sequence entry are refused": {
			input: "-  \t- 1\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, "  \t-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"two spaces and a tab before an explicit key are refused": {
			input: "  \t?  b\n",
			want: []tok{
				{token.InvalidType, "  \t?"},
				{token.StringType, "  b\n"},
			},
		},
		"document header on the first line of a literal block scalar": {
			input: "--- |\n---\nc\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.DocumentHeaderType, "---"},
				{token.StringType, "\nc\n"},
			},
		},
		"document end on the first line of a folded block scalar": {
			input: "--- >\n...\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.FoldedType, " >\n"},
				{token.StringType, ""},
				{token.DocumentEndType, "...\n"},
			},
		},
		"document header on the first line of a block scalar in a flow sequence": {
			input: "[ |\n---\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, " |\n"},
				{token.StringType, ""},
				{token.DocumentHeaderType, "---"},
				{token.SequenceEndType, "\n]\n"},
			},
		},
		"flow sequence open at a header": {
			input: "a: [b\n---\nk: v, w\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b\n"},
				{token.DocumentHeaderType, "---"},
				{token.StringType, "\nk"},
				{token.MappingValueType, ":"},
				{token.StringType, " v, w\n"},
			},
		},
		"flow sequence open at a document end": {
			input: "a: [b\n...\nm: x, y\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b\n"},
				{token.DocumentEndType, "..."},
				{token.StringType, "\nm"},
				{token.MappingValueType, ":"},
				{token.StringType, " x, y\n"},
			},
		},
		"flow sequence after a sequence end that closes nothing": {
			input: "a: ]\n---\nx: [a, b]\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, " ]"},
				{token.DocumentHeaderType, "\n---"},
				{token.StringType, "\nx"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag that ends the input": {
			input: "a: !t",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t"},
			},
		},
		"tag before the key of the next line": {
			input: "a: !t\n1: x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.IntegerType, "1"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"verbatim core tag": {
			// Go-yaml reads the 3 as a string, as after a local tag.
			input: "a: !<tag:yaml.org,2002:int> 3\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !<tag:yaml.org,2002:int> "},
				{token.IntegerType, "3\n"},
			},
		},
		"tag of a handle of the core prefix": {
			// Go-yaml reads the 3 as a string, as after a local tag.
			input: "%TAG !e! tag:yaml.org,2002:\n---\na: !e!int 3\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, " tag:yaml.org,2002:"},
				{token.DocumentHeaderType, "\n---"},
				{token.StringType, "\na"},
				{token.MappingValueType, ":"},
				{token.TagType, " !e!int "},
				{token.IntegerType, "3\n"},
			},
		},
		"tag of a handle of another prefix": {
			input: "%TAG !e! tag:a,2000:\n---\na: !e!int 3\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, " tag:a,2000:"},
				{token.DocumentHeaderType, "\n---"},
				{token.StringType, "\na"},
				{token.MappingValueType, ":"},
				{token.TagType, " !e!int "},
				{token.StringType, "3\n"},
			},
		},
		"tag of a primary handle in a later document": {
			// The directive governs only the document right after it.
			input: "%TAG ! tag:yaml.org,2002:\n---\n!int 3\n---\n!int 4\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !"},
				{token.StringType, " tag:yaml.org,2002:"},
				{token.DocumentHeaderType, "\n---"},
				{token.TagType, "\n!int "},
				{token.IntegerType, "3\n"},
				{token.DocumentHeaderType, "---"},
				{token.TagType, "\n!int "},
				{token.StringType, "4\n"},
			},
		},
		"verbatim tag outside the core": {
			input: "a: !<tag:yaml.org,2002:x> 3\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !<tag:yaml.org,2002:x> "},
				{token.StringType, "3\n"},
			},
		},
		"verbatim merge tag on an explicit merge key": {
			input: "? !<tag:yaml.org,2002:merge> <<\n: *b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !<tag:yaml.org,2002:merge> "},
				{token.MergeKeyType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "b\n"},
			},
		},
		"tag on a mapping": {
			input: "!t\n1: x\n",
			want: []tok{
				{token.TagType, "!t\n"},
				{token.IntegerType, "1"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"tagged value of a flow mapping on a line left of the key": {
			// Indentation does not close the tag inside a flow collection.
			input: "{a: !t\n 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.StringType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged value of a nested flow mapping on a line left of the key": {
			input: "a: {b: !t\n    1}\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.StringType, "    1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged boolean of a flow mapping on a line left of the key": {
			input: "{a: !t\n true}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.StringType, " true"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged entry of a flow sequence on a line left of the key": {
			input: "{a: [!t\n 1]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.TagType, "!t\n"},
				{token.StringType, " 1"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged value of a single pair on a line left of the key": {
			input: "[a: !t\n 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.StringType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tagged explicit key above its colon in a flow mapping": {
			input: "{? !t 1\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.StringType, "1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged null explicit key above its colon in a flow mapping": {
			input: "{? !t null\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.StringType, "null\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged explicit key above its colon in a flow sequence": {
			input: "[? !t 1\n  : b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.StringType, "1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tagged and anchored explicit key above its colon in a flow mapping": {
			input: "{? !t &x 1\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " 1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit key below its tag and above its colon in a flow mapping": {
			input: "{? !t\n  1\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !t\n"},
				{token.StringType, "  1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged implicit key above its colon in a flow mapping": {
			input: "{!t 1\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t "},
				{token.StringType, "1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below its tag and above its colon in a flow mapping": {
			input: "{!t\n  0x10\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t\n"},
				{token.StringType, "  0x10\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below its tag in a flow mapping": {
			// In block context, the tag belongs to the mapping.
			input: "{!t\n0x10: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t\n"},
				{token.StringType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below its tag in a flow mapping of a value": {
			input: "a: {!t\n  0x10: 1}\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.TagType, "!t\n"},
				{token.StringType, "  0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below its empty tag in a flow mapping": {
			input: "{!\n0x10: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!\n"},
				{token.StringType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below its tag after a pair in a flow mapping": {
			// The key line starts left of the key before it.
			input: "{a: 1, !t\n0x10: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.CollectEntryType, ","},
				{token.TagType, " !t\n"},
				{token.StringType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"implicit key below a comment after its tag in a flow mapping": {
			input: "{!t # m\n0x10: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t "},
				{token.CommentType, "# m\n"},
				{token.StringType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tagged explicit key above its indented colon": {
			input: "? !t 1\n  : b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.StringType, "1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
			},
		},
		"explicit key below its tag above its indented colon": {
			input: "? !t\n  1\n  : b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !t\n"},
				{token.StringType, "  1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
			},
		},
		"explicit key under a core tag above its colon in a flow mapping": {
			input: "{? !!int 1\n  : b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !!int "},
				{token.IntegerType, "1\n  "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"scalar after a comment after a tag": {
			// Go-yaml reads the integer 1, because the comment hides the
			// tag.
			input: "a: !t # m\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.CommentType, "# m\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after an anchor after a tag": {
			// Go-yaml reads the integer 1, because the anchor hides the
			// tag.
			input: "a: !t &x 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " 1\n"},
			},
		},
		"scalar after a comment after an anchor after a tag": {
			input: "a: !t &x # m\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.CommentType, " # m\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after a comment line after a tag": {
			input: "a: !t\n  # c\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.CommentType, "  # c\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after a comment line at column 0 after a tag": {
			input: "a: !t\n# c\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.CommentType, "# c\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after a comment line at column 0 and a blank line after a tag": {
			input: "a: !t\n# c\n\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.CommentType, "# c\n"},
				{token.StringType, "\n  1\n"},
			},
		},
		"key after a comment line at column 0 after a tag": {
			input: "a: !t\n# c\nb: 0x10\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.CommentType, "# c\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.HexIntegerType, " 0x10\n"},
			},
		},
		"scalar after a comment after a tag after an anchor": {
			input: "a: &x !t # m\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.TagType, " !t "},
				{token.CommentType, "# m\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after a comment after a non-specific tag": {
			input: "a: ! # m\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " ! "},
				{token.CommentType, "# m\n"},
				{token.StringType, "  1\n"},
			},
		},
		"scalar after a comment after a core tag": {
			input: "a: !!int # m\n  1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !!int "},
				{token.CommentType, "# m\n"},
				{token.IntegerType, "  1\n"},
			},
		},
		"scalar after a comment after a tag in a flow sequence": {
			input: "[!t # m\n 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.CommentType, "# m\n"},
				{token.StringType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"scalar after a comment after a tag in a flow mapping": {
			input: "{a: !t # m\n 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.CommentType, "# m\n"},
				{token.StringType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key after a comment after a tag": {
			// Go-yaml reads the key 16, because the comment hides the tag.
			input: "!t # m\n0x10: 1\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.CommentType, "# m\n"},
				{token.HexIntegerType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a comment after an anchor after a tag": {
			input: "!t &x # m\n0x10: 1\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.CommentType, " # m\n"},
				{token.HexIntegerType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key below a comment after a tag on a value": {
			input: "a: !t # m\n  0x10: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.CommentType, "# m\n"},
				{token.HexIntegerType, "  0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after an anchor on the line below a tag": {
			input: "!t\n&x 0x10: 1\n",
			want: []tok{
				{token.TagType, "!t\n"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.HexIntegerType, " 0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after an anchor on the line below a comment after a tag": {
			input: "!t # m\n&x 0x10: 1\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.CommentType, "# m\n"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.HexIntegerType, " 0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after an anchor below a tag on a value": {
			input: "a: !t\n  &x 0x10: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\n"},
				{token.AnchorType, "  &"},
				{token.StringType, "x"},
				{token.HexIntegerType, " 0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a tag on the line below a tag": {
			input: "!t\n!u 0x10: 1\n",
			want: []tok{
				{token.TagType, "!t\n"},
				{token.TagType, "!u "},
				{token.StringType, "0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after an anchor after a tag": {
			input: "!t &x 0x10: 1\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " 0x10"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor after a tab after a tag": {
			input: "a: !t\t&x 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\t"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " 1\n"},
			},
		},
		"block scalar header after a tab after a tag": {
			input: "a: !!str\t|\n  x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !!str\t"},
				{token.LiteralType, "|\n"},
				{token.StringType, "  x\n"},
			},
		},
		"scalar after a tab after a tag in a flow sequence": {
			input: "[!t\t1, 2]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t\t"},
				{token.StringType, "1"},
				{token.CollectEntryType, ","},
				{token.IntegerType, " 2"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag before the end of a flow sequence": {
			input: "[a: !t]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag before the end of a flow mapping": {
			input: "{a: !t}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tag before the ends of nested flow sequences": {
			input: "[[!t]]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.TagType, "!t"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"verbatim tag with a bracket in a flow sequence": {
			input: "[!<tag:a]b>]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!<tag:a]b>"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"verbatim tag without its closing bracket": {
			input: "a: !<a b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !<a "},
				{token.StringType, "b\n"},
			},
		},
		"verbatim tag with text after its closing bracket": {
			input: "a: !<a>x b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !<a>x "},
				{token.StringType, "b\n"},
			},
		},
		"verbatim tag without its closing bracket in a flow sequence": {
			input: "[!<a] b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "!<a] "},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"verbatim tag without its closing bracket before a line break": {
			input: "a: !<a\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !<a\n"},
			},
		},
		"empty verbatim tag before the end of a flow sequence": {
			input: "[!<>]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "!<>"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"verbatim tag without its closing bracket at the end of the input": {
			input: "a: !<a",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !<a"},
			},
		},
		"verbatim tag of the non-specific tag": {
			input: "- !<!> foo\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " !<!> "},
				{token.StringType, "foo\n"},
			},
		},
		"verbatim tag without a scheme or a leading exclamation mark": {
			input: "- !<$:?> bar\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " !<$:?> "},
				{token.StringType, "bar\n"},
			},
		},
		"verbatim tag without a colon in a flow sequence": {
			input: "[!<a>]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "!<a>"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"verbatim local tag": {
			input: "a: !<!!> b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !<!!> "},
				{token.StringType, "b\n"},
			},
		},
		"verbatim tag with a scheme of every rune": {
			input: "a: !<a+1.b-c:d> b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !<a+1.b-c:d> "},
				{token.StringType, "b\n"},
			},
		},
		"verbatim tag with a comma in a flow sequence": {
			input: "[!<tag:yaml.org,2002:str> x]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!<tag:yaml.org,2002:str> "},
				{token.StringType, "x"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag shorthand with a rune that is not a URI character": {
			input: "a: !café 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !café "},
				{token.IntegerType, "1\n"},
			},
		},
		"secondary tag handle without a suffix": {
			input: "a: !! 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !! "},
				{token.IntegerType, "1\n"},
			},
		},
		"tag shorthand with a bracket before the end of a flow sequence": {
			input: "[!a[b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "!a[b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag shorthand with a comma at the end of the input": {
			input: "a: !t,",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " !t,"},
			},
		},
		"tag shorthand with an escape": {
			input: "a: !a%41 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !a%41 "},
				{token.StringType, "1\n"},
			},
		},
		"comment after a tab after a tag": {
			input: "a: !t\t#c\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t\t"},
				{token.CommentType, "#c\n"},
			},
		},
		"value after a tab after an anchor": {
			input: "a: &x\t1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t"},
				{token.IntegerType, "1\n"},
			},
		},
		"value after a tab and a space after an anchor": {
			input: "a: &x\t 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t"},
				{token.IntegerType, " 1\n"},
			},
		},
		"value after a tab after an anchor in a flow sequence": {
			input: "[&x\t1, *x]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x\t"},
				{token.IntegerType, "1"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tag after a tab after an anchor": {
			input: "a: &x\t!t 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t"},
				{token.TagType, "!t "},
				{token.StringType, "1\n"},
			},
		},
		"colon after a tab after an alias": {
			input: "*a\t: 2\n",
			want: []tok{
				{token.AliasType, "*"},
				{token.StringType, "a\t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"colon after a tab after a tag": {
			input: "!t\t: 1\n",
			want: []tok{
				{token.TagType, "!t\t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a tab after an anchor": {
			input: "&x\ta: 1\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x\t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after tabs and a space after an anchor": {
			input: "&x\t \ta: 1\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x\t \t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab after the name of a directive": {
			// Go-yaml reads the words as the one word "YAML\t1.2".
			input: "%YAML\t1.2\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "YAML"},
				{token.FloatType, "\t1.2\n"},
			},
		},
		"tab between the parameters of a directive": {
			// Go-yaml reads the parameters as the one word "!e!\ttag:x:".
			input: "%TAG !e!\ttag:x:\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, "\ttag:x:\n"},
			},
		},
		"tabs between the words of a directive": {
			input: "%TAG\t!e!\t\ttag:x:\t\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, "\t!e!"},
				{token.StringType, "\t\ttag:x:\t\n"},
			},
		},
		"tab before a comment after a directive": {
			input: "%YAML\t1.2\t# c\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "YAML"},
				{token.FloatType, "\t1.2"},
				{token.CommentType, "\t# c\n"},
			},
		},
		"tab after the last word of a directive": {
			input: "%YAML 1.2\t\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "YAML"},
				{token.FloatType, " 1.2\t\n"},
			},
		},
		"space and tab before a comment after a directive": {
			input: "%YAML 1.2 \t# c\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "YAML"},
				{token.FloatType, " 1.2"},
				{token.CommentType, " \t# c\n"},
			},
		},
		"dash after a tab between the words of a directive": {
			// Go-yaml reads the "-" as an entry of a block sequence.
			input: "%FOO a\t-\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.StringType, "\t-\n"},
			},
		},
		"question mark after a tab between the words of a directive": {
			input: "%FOO a\t?\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.StringType, "\t?\n"},
			},
		},
		"quote after a tab between the words of a directive": {
			// Go-yaml opens a quoted scalar at the quote.
			input: "%FOO a\t'x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.StringType, "\t'x\n"},
			},
		},
		"reserved character after a tab between the words of a directive": {
			// Go-yaml refuses the "@".
			input: "%FOO a\t@x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.StringType, "\t@x\n"},
			},
		},
		"key after a tab and a space after an anchor": {
			input: "&x\t a: 1\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x\t"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"colon after a tab and a space after an alias": {
			input: "*a\t : 2\n",
			want: []tok{
				{token.AliasType, "*"},
				{token.StringType, "a"},
				{token.MappingValueType, "\t :"},
				{token.IntegerType, " 2\n"},
			},
		},
		"colon after a tab and a space after a tag": {
			input: "!t\t : 1\n",
			want: []tok{
				{token.TagType, "!t"},
				{token.MappingValueType, "\t :"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a space and a tab after an anchor": {
			input: "&x \ta: 1\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x \t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a space, a tab, and a space after an anchor": {
			input: "&x \t a: 1\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x \t"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"value after a space and a tab after an anchor": {
			input: "a: &x \t1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x \t"},
				{token.IntegerType, "1\n"},
			},
		},
		"colon after a space and a tab after an alias": {
			input: "*a \t: 2\n",
			want: []tok{
				{token.AliasType, "*"},
				{token.StringType, "a \t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"colon after a space and a tab after a tag": {
			input: "!t \t: 1\n",
			want: []tok{
				{token.TagType, "!t \t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"line break after a space and a tab after an anchor": {
			input: "a: &x \t\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x \t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a space and a tab after a tag": {
			input: "!t \ta: 1\n",
			want: []tok{
				{token.TagType, "!t \t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after tabs and a space after a tag": {
			input: "!t\t \t a: 1\n",
			want: []tok{
				{token.TagType, "!t\t \t"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"value after a space and a tab after a tag": {
			input: "a: !t \t1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t \t"},
				{token.StringType, "1\n"},
			},
		},
		"line break after a space and a tab after a tag": {
			input: "a: !t \t\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t \t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab before the colon of a quoted key": {
			input: "\"a\"\t: 1\n",
			want: []tok{
				{token.DoubleQuoteType, "\"a\"\t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab and a space before the colon of a quoted key": {
			input: "\"a\"\t : 1\n",
			want: []tok{
				{token.DoubleQuoteType, "\"a\""},
				{token.MappingValueType, "\t :"},
				{token.IntegerType, " 1\n"},
			},
		},
		"comment after a tab after a quoted scalar": {
			input: "\"a\"\t# c\n",
			want: []tok{
				{token.DoubleQuoteType, "\"a\"\t"},
				{token.CommentType, "# c\n"},
			},
		},
		"comma after a tab after a quoted scalar": {
			input: "[\"a\"\t, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.DoubleQuoteType, "\"a\"\t"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"tab before the colon of a flow sequence key": {
			input: "{[a]\t: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]\t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab and a space before the colon of a flow sequence key": {
			input: "{[a]\t : 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, "\t :"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab before the colon of a flow mapping key": {
			input: "{{a: b}\t: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\t"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"comma after a tab after a flow sequence": {
			input: "{[a]\t, b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]\t"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"comment after a tab after a flow sequence": {
			input: "[a]\t# c\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]\t"},
				{token.CommentType, "# c\n"},
			},
		},
		"tab before the colon of a merge key": {
			input: "<<\t: {a: 1}\n",
			want: []tok{
				{token.MergeKeyType, "<<\t"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab and a space before the colon of a merge key": {
			input: "<<\t : {a: 1}\n",
			want: []tok{
				{token.MergeKeyType, "<<\t "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"merge key without a value at the end of the text": {
			// Go-yaml reads the string key "<<".
			input: "<<:",
			want: []tok{
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
			},
		},
		"merge key without a value in a flow mapping": {
			input: "{<<:}",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.MappingEndType, "}"},
			},
		},
		"merge key without a value in a flow sequence": {
			input: "[<<:]",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]"},
			},
		},
		"merge key before a flow mapping that touches its colon": {
			input: "{<<:{q: 1}}",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, "{"},
				{token.StringType, "q"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}"},
			},
		},
		"key that ends in <<": {
			// Go-yaml reads the "<<" as a merge key.
			input: "b<<: 1\n",
			want: []tok{
				{token.StringType, "b<<"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key that ends in <<<": {
			input: "b<<<: 1\n",
			want: []tok{
				{token.StringType, "b<<<"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor name that ends in << and a colon": {
			// Go-yaml cuts the name at the "<<".
			input: "a: &a<<: b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "a<<:"},
				{token.StringType, " b\n"},
			},
		},
		"anchor name that starts with a quote": {
			// Go-yaml opens a quoted scalar at the quote.
			input: "a: &'x 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "'x"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor name that starts with an exclamation mark": {
			// Go-yaml reads the name as a tag.
			input: "a: &!x 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "!x"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor named with a dash": {
			// Go-yaml reads the "-" as a sequence entry.
			input: "a: &- 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor name << and a colon": {
			// Go-yaml reads the "<<" as a merge key.
			input: "a: &<<: b\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "<<:"},
				{token.StringType, " b\n"},
			},
		},
		"alias name that starts with a quote": {
			// Go-yaml opens a quoted scalar at the quote.
			input: "b: *'x\n",
			want: []tok{
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "'x\n"},
			},
		},
		"key << and a colon": {
			// Go-yaml reads the "<<" as a merge key and the first ":" as a string.
			input: "<<:: 1\n",
			want: []tok{
				{token.StringType, "<<:"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key << and a colon without a value": {
			input: "<<::\n",
			want: []tok{
				{token.StringType, "<<:"},
				{token.MappingValueType, ":\n"},
			},
		},
		"space and a tab before the colon of a merge key": {
			input: "<< \t: x\n",
			want: []tok{
				{token.MergeKeyType, "<< \t"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"tab after the colon of a merge key": {
			input: "<<:\t{a: 1}\n",
			want: []tok{
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, "\t{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"merge key text after a str tag": {
			// Go-yaml reads a merge key, and its parser refuses the tag.
			input: "!!str <<: x\n",
			want: []tok{
				{token.TagType, "!!str "},
				{token.StringType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"merge key text after an anchor and a str tag": {
			input: "&x !!str <<: |\n  x\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.TagType, " !!str "},
				{token.StringType, "<<"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  x\n"},
			},
		},
		"merge key text below a str tag in a flow mapping": {
			input: "{!!str\n<<: x}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!!str\n"},
				{token.StringType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x"},
				{token.MappingEndType, "}\n"},
			},
		},
		"merge key below a str tag": {
			// Control: the tag belongs to the mapping.
			input: "!!str\n<<: *a\n",
			want: []tok{
				{token.TagType, "!!str\n"},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "a\n"},
			},
		},
		"merge key text after a local tag": {
			// Go-yaml reads a merge key.
			input: "!t <<: x\n",
			want: []tok{
				{token.TagType, "!t "},
				{token.StringType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"merge key text after a local tag and an anchor in a flow mapping": {
			input: "{!t &x <<: x}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " <<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x"},
				{token.MappingEndType, "}\n"},
			},
		},
		"merge key after the non-specific tag": {
			input: "! <<: x\n",
			want: []tok{
				{token.TagType, "! "},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"merge key after a verbatim merge tag": {
			input: "!<tag:yaml.org,2002:merge> <<: x\n",
			want: []tok{
				{token.TagType, "!<tag:yaml.org,2002:merge> "},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"merge key below a local tag": {
			// Control: the tag belongs to the mapping.
			input: "!t\n<<: *a\n",
			want: []tok{
				{token.TagType, "!t\n"},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "a\n"},
			},
		},
		"explicit merge key": {
			// Go-yaml reads the string key "<<".
			input: "? <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MergeKeyType, " <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key in a flow mapping": {
			input: "{? <<\n : {a: 1}}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.MergeKeyType, " <<\n "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key in a flow mapping at the column of its indicator": {
			input: "{?\n<<\n: {a: 1}}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.MergeKeyType, "\n<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key on the line below its indicator": {
			input: "?\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MergeKeyType, "\n  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key with a merge tag": {
			input: "? !!merge <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge "},
				{token.MergeKeyType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below a merge tag": {
			input: "? !!merge\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge\n"},
				{token.MergeKeyType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below a merge tag in a flow mapping": {
			input: "{? !!merge\n <<\n : {a: 1}}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge\n"},
				{token.MergeKeyType, " <<\n "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below a non-specific tag": {
			input: "? !\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !\n"},
				{token.MergeKeyType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"anchored explicit merge key below a merge tag": {
			input: "? &x !!merge\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.TagType, " !!merge\n"},
				{token.MergeKeyType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below a merge tag and an anchor": {
			input: "? !!merge &x\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.MergeKeyType, "\n  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"anchored explicit key below a local tag": {
			// Control: a tag other than "!" and "!!merge" keeps the "<<" a
			// plain scalar below an anchor too.
			input: "? &x !t\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.TagType, " !t\n"},
				{token.StringType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit key below a local tag": {
			// Control: a tag other than "!" and "!!merge" keeps the "<<" a
			// plain scalar.
			input: "? !t\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !t\n"},
				{token.StringType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key after a comment": {
			input: "? # c\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.CommentType, " # c\n"},
				{token.MergeKeyType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"anchored explicit merge key": {
			// Go-yaml reads the string key "<<".
			input: "? &x <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.MergeKeyType, " <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"anchored explicit merge key in a flow mapping": {
			input: "{? &x <<\n : {a: 1}}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.MergeKeyType, " <<\n "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key with an anchor after a merge tag": {
			input: "? !!merge &x <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.MergeKeyType, " <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key with an anchor before a merge tag": {
			input: "? &x !!merge <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.TagType, " !!merge "},
				{token.MergeKeyType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key with an anchor whose name reads as an integer": {
			input: "? &1 <<\n: 1\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.IntegerType, "1"},
				{token.MergeKeyType, " <<\n"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"merge key text after two anchors": {
			input: "? &x &y <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.AnchorType, " &"},
				{token.StringType, "y"},
				{token.StringType, " <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below an anchor": {
			input: "? &x\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.MergeKeyType, "\n  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below an anchor and a comment line": {
			input: "? &x\n  # c\n  <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.CommentType, "\n  # c\n"},
				{token.MergeKeyType, "  <<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key below an anchor in a flow mapping": {
			input: "{? &x\n <<\n : {a: 1}}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.MergeKeyType, "\n <<\n "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit key text left of its key indicator below an anchor": {
			// Control: a "<<" at the column of the "?" does not stand in
			// the node of the key.
			input: "? &x\n<<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, "\n<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key with the non-specific tag": {
			input: "? ! <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " ! "},
				{token.MergeKeyType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit merge key text with a local tag": {
			// The implicit key "!t <<: {a: 1}" reads the same way.
			input: "? !t <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !t "},
				{token.StringType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"merge key text after a merge tag under a secondary tag directive": {
			// The directive makes "!!merge" a tag of its prefix.
			input: "%TAG !! tag:a,2000:\n---\n!!merge <<: x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !!"},
				{token.StringType, " tag:a,2000:"},
				{token.DocumentHeaderType, "\n---"},
				{token.TagType, "\n!!merge "},
				{token.StringType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"explicit merge key text after a merge tag under a secondary tag directive": {
			input: "%TAG !! tag:a,2000:\n---\n? !!merge <<\n: x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !!"},
				{token.StringType, " tag:a,2000:"},
				{token.DocumentHeaderType, "\n---"},
				{token.MappingKeyType, "\n?"},
				{token.TagType, " !!merge "},
				{token.StringType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"merge key after a merge tag of a handle of the core prefix": {
			// Control: "!e!merge" names the merge tag.
			input: "%TAG !e! tag:yaml.org,2002:\n---\n!e!merge <<: x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, " tag:yaml.org,2002:"},
				{token.DocumentHeaderType, "\n---"},
				{token.TagType, "\n!e!merge "},
				{token.MergeKeyType, "<<"},
				{token.MappingValueType, ":"},
				{token.StringType, " x\n"},
			},
		},
		"explicit merge key text after two merge tags": {
			input: "? !!merge !!merge <<\n: {a: 1}\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.TagType, " !!merge "},
				{token.TagType, "!!merge "},
				{token.StringType, "<<\n"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit key that continues the merge key text on the next line": {
			input: "? <<\n  x\n: 1\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.StringType, " <<\n  x\n"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"merge key text at the column of its indicator": {
			input: "?\n<<\n: 1\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.StringType, "\n<<\n"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a tab after the start of a flow mapping": {
			input: "{\tb: 2}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "\tb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key after a space and a tab after a tag in a flow mapping": {
			input: "{!t \ta: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.TagType, "!t \t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key after a tab after an anchor in a flow mapping": {
			input: "{&x\ta: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.AnchorType, "&"},
				{token.StringType, "x\t"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"line break after a tab after an anchor": {
			input: "a: &x\t\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"line break after a tab after an alias": {
			input: "a: *x\t\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "x\t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"crlf after a tab after an anchor": {
			input: "a: &x\t\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t\r\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"line break after tabs and a space after an anchor": {
			input: "a: &x\t \t\n  b: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x\t \t\n"},
				{token.StringType, "  b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab after an anchor name with an exclamation mark and a brace": {
			// The name takes the "!" and the brace, and it ends at the
			// tab. A name cannot hold a brace, so the "&" is invalid.
			input: "a: &!{\t1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.StringType, "!{\t"},
				{token.IntegerType, "1\n"},
			},
		},
		"tab in a scalar after an anchor name that starts with an exclamation mark": {
			input: "a: &!t 1\t2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "!t"},
				{token.StringType, " 1\t2\n"},
			},
		},
		"tab in a scalar after a tag in a flow sequence right after an anchor name": {
			// The "[" ends the name, so the scalar keeps its tab.
			input: "[&x[!t 1\t2]]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.StringType, "1\t2"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"space after a double-quoted scalar with a tab": {
			input: "a: \"t\tb\" \nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, " \"t\tb\" \n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"invalid escape after a tab in a double-quoted scalar": {
			// Go-yaml steps one rune past the text after the tab, so its
			// invalid token holds the "q".
			input: "a: \"x\t\\q\"\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"x\t\\"},
				{token.StringType, "q\"\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"crlf after an invalid double-quoted scalar with two tabs": {
			// Go-yaml steps one rune past the text after each tab, so it
			// skips the "q" and the "\r" of the CRLF.
			input: "a: \"\tx\ty\\q\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"\tx\ty\\"},
				{token.StringType, "q\r\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"crlf after a double-quoted scalar with two tabs": {
			// Go-yaml steps one rune past the text after each tab, so it
			// skips the "y" and the "\r" of the CRLF.
			input: "a: \"\t\tx\"y\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, " \"\t\tx\""},
				{token.StringType, "y\r\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"crlf after a double-quoted scalar with a tab": {
			input: "a: \"t\tb\"\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, " \"t\tb\""},
				{token.StringType, "\r\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"dash that continues a value of a flow mapping": {
			input: "{a: b\n - c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n - c"},
				{token.MappingEndType, "}\n"},
			},
		},
		"dash that continues a value right of its key": {
			input: "{a: b\n    - c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n    - c"},
				{token.MappingEndType, "}\n"},
			},
		},
		"dash that continues an explicit key of a flow mapping": {
			input: "{? a\n - b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n - b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on two lines of a flow mapping": {
			input: "{x: y, a\n b: c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.StringType, " y"},
				{token.CollectEntryType, ","},
				{token.StringType, " a\n b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML ends a plain value at a ":" that a blank or a flow
		// indicator follows, but go-yaml's lexer reads the ":" into the
		// value. The copy reports the value and the ":" as invalid.
		"key on the line of a value of a flow mapping": {
			input: "{a: b c: d, e: f}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " b c:"},
				{token.StringType, " d"},
				{token.CollectEntryType, ","},
				{token.StringType, " e"},
				{token.MappingValueType, ":"},
				{token.StringType, " f"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before the end on the line of a value of a flow mapping": {
			input: "{a: b c:}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " b c:"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A tag or an anchor in front of the value does not change where
		// YAML ends it. Go-yaml's lexer reads the ":" after a tag or an
		// anchor as an indicator. The copy reports the value and the ":"
		// as invalid.
		"key on the line of a tagged value of a flow mapping": {
			input: "{a: !t b c: d, e: f}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.InvalidType, "b c:"},
				{token.StringType, " d"},
				{token.CollectEntryType, ","},
				{token.StringType, " e"},
				{token.MappingValueType, ":"},
				{token.StringType, " f"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on the line of an anchored value of a flow mapping": {
			input: "{a: &x b c: d, e: f}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.InvalidType, " b c:"},
				{token.StringType, " d"},
				{token.CollectEntryType, ","},
				{token.StringType, " e"},
				{token.MappingValueType, ":"},
				{token.StringType, " f"},
				{token.MappingEndType, "}\n"},
			},
		},
		// The value of a pair in a flow sequence keeps the tokens of a
		// flow sequence that stands alone, also when a flow mapping holds
		// the sequence. The parser refuses the second key.
		"key on the line of a value of a pair in a flow sequence of a flow mapping": {
			input: "{x: [a: c: d]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key below a key without a value of a pair in a flow sequence of a flow mapping": {
			input: "{x: [a:\n c: d]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML keeps a ":" that text follows in the plain value.
		"colon before text in a value of a flow mapping": {
			input: "{a: 12:30}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 12:30"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text in a tagged value of a flow mapping": {
			input: "{a: !t b c:d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.StringType, "b c:d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text in an anchored value of a flow mapping": {
			input: "{a: &x b c:d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " b c:d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text in an item of a flow sequence in a flow mapping": {
			input: "{a: [b c:d]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b c:d"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text in a later item of a flow sequence in a flow mapping": {
			input: "{a: [b, c d:e]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b"},
				{token.CollectEntryType, ","},
				{token.StringType, " c d:e"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon that opens an item of a flow sequence in a flow mapping": {
			input: "{a: [:b]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, ":b"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML lets a plain scalar start with a ":" that an ns-plain-safe
		// character follows, so the key of the entry is ":b". Go-yaml's
		// lexer reads the ":" as an indicator.
		"colon that opens the first key of a flow mapping": {
			input: "{:b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, ":b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon that opens a later key of a flow mapping": {
			input: "{a: b, :c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.CollectEntryType, ","},
				{token.StringType, " :c"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon that opens an explicit key of a flow mapping": {
			input: "{? :b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.StringType, " :b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon that opens a key of a flow mapping after an anchor": {
			input: "{&x :b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " :b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon inside the key of a flow mapping": {
			input: "{a:b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML reads a ":" right after a quoted scalar as an indicator.
		"colon before text after a quoted key of a flow sequence in a flow mapping": {
			input: "{a: [\"b\":c]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.DoubleQuoteType, "\"b\""},
				{token.MappingValueType, ":"},
				{token.StringType, "c"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML ends the value at the ":" of the key below it. The copy
		// cuts the value at the line of the key, as go-yaml's lexer does,
		// so the parser refuses the key.
		"key on the line below a value of a flow mapping": {
			input: "{a: b\n c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on the line below a tagged value of a flow mapping": {
			input: "{a: !t b\n c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.StringType, "b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML takes a key on two lines in a flow mapping but not in a
		// flow sequence.
		"key on two lines of a flow sequence in a flow mapping": {
			input: "{x: [a\n b: c]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"tab that opens a line of a value of a flow mapping": {
			input: "{a: b\n\tc}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n\tc"},
				{token.MappingEndType, "}\n"},
			},
		},
		"explicit key on two lines before its value": {
			input: "{? a\n b: c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on the line below an anchored value of a flow mapping": {
			input: "{a: &x b\n c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		// The lexer types the anchor name 1 as an integer.
		"key on the line below a value with a number anchor name": {
			input: "{a: &1 b\n c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.IntegerType, "1"},
				{token.StringType, " b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on two lines of a flow mapping in a flow sequence": {
			input: "[{x: [y], a\n b: c}]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "y"},
				{token.SequenceEndType, "]"},
				{token.CollectEntryType, ","},
				{token.StringType, " a\n b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingEndType, "}"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"key on two lines of a flow sequence after a flow mapping": {
			input: "{x: [{y: z}, a\n b: c]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.MappingStartType, "{"},
				{token.StringType, "y"},
				{token.MappingValueType, ":"},
				{token.StringType, " z"},
				{token.MappingEndType, "}"},
				{token.CollectEntryType, ","},
				{token.StringType, " a\n "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// The line of the key does not pass the indent of the key of the
		// flow sequence, so its first rune is invalid.
		"key below an item of an open flow sequence": {
			input: "a: [1\nb: 2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.IntegerType, "1\n"},
				{token.InvalidType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		// The copy reports each token that the go-yaml parser misreads as
		// an invalid token. YAML puts a line break between the properties
		// of a block sequence and its first "-".
		"dash after a tag on its line": {
			input: "a: !t - 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.InvalidType, "-"},
				{token.IntegerType, " 1\n"},
			},
		},
		"dash after an anchor on its line": {
			input: "a: &x - 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.InvalidType, " -"},
				{token.IntegerType, " 1\n"},
			},
		},
		// A flow collection does not hold a block sequence.
		"sequence entry in a flow sequence": {
			input: "[- 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "-"},
				{token.IntegerType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A plain scalar starts with a "-" only before a character of the
		// scalar.
		"dash before the end of a flow sequence": {
			input: "[-]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "-"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// YAML ends a plain scalar in a flow collection at each flow
		// indicator. The scan ends it at a "}" only inside a flow mapping.
		"brace in a plain scalar of a flow sequence": {
			input: "[a}]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "a}"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The name of an anchor or an alias does not hold a flow
		// indicator. The copy reports the "&" or the "*" of such a name.
		"brace in an anchor in a flow sequence": {
			input: "[&x} 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "&"},
				{token.StringType, "x}"},
				{token.IntegerType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"comma in an anchor outside a flow collection": {
			input: "a: &x, 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.StringType, "x,"},
				{token.IntegerType, " 1\n"},
			},
		},
		// The name of an anchor or an alias stands right after the
		// indicator. The copy reports a "&" or a "*" without a name.
		"anchor without a name before a scalar": {
			input: "a: & 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor without a name before a tab": {
			input: "a: &\t1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.IntegerType, "\t1\n"},
			},
		},
		"anchor without a name at a line break": {
			input: "a: &\r\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.StringType, "\r\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"anchor without a name at the end of the text": {
			input: "a: &",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
			},
		},
		"anchor without a name in a flow sequence": {
			input: "[&, 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "&"},
				{token.CollectEntryType, ","},
				{token.IntegerType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"anchor without a name before a flow sequence": {
			input: "a: &[1]\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " &"},
				{token.SequenceStartType, "["},
				{token.IntegerType, "1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"alias without a name": {
			input: "a: * x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " *"},
				{token.StringType, " x\n"},
			},
		},
		"ampersand between the words of a directive": {
			input: "%FOO & x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " &"},
				{token.StringType, " x\n"},
			},
		},
		"block scalar header with an unknown option in a directive": {
			// Go-yaml refuses the header.
			input: "%FOO |x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " |x\n"},
			},
		},
		"folded header with an unknown option in a directive": {
			input: "%FOO a >x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.StringType, " >x\n"},
			},
		},
		"block scalar header at the end of a directive": {
			// Go-yaml reads the next directive as the text of a block
			// scalar.
			input: "%FOO |\n%TAG !e! x\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " |"},
				{token.DirectiveType, "\n%"},
				{token.StringType, "TAG"},
				{token.StringType, " !e!"},
				{token.StringType, " x\n"},
			},
		},
		"ampersand at the end of a directive": {
			input: "%FOO &\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " &\n"},
			},
		},
		"asterisk at the end of a directive": {
			input: "%FOO *\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " *\n"},
			},
		},
		"ampersand before a comment after a directive": {
			input: "%FOO & #c\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " &"},
				{token.CommentType, " #c\n"},
			},
		},
		"ampersand and a comma in a word of a directive": {
			input: "%FOO &x,\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " &x,\n"},
			},
		},
		"bracket between the words of a directive": {
			// Go-yaml opens a flow collection at the "[".
			input: "%FOO [ a}\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " ["},
				{token.StringType, " a}\n"},
			},
		},
		"hash after a brace in a word of a directive": {
			input: "%FOO {#b\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " {#b\n"},
			},
		},
		"percent sign after a space in a directive": {
			// Go-yaml reads a second directive.
			input: "%FOO %a\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " %a\n"},
			},
		},
		"percent sign in a flow sequence": {
			// A flow collection cannot hold a directive, so the copy
			// reports the "%", and the "]" is not a rune of a word.
			input: "[%x]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "%"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"percent sign in a flow sequence on an indented line": {
			// Go-yaml reads the plain scalar "%x".
			input: "a:\n  b: [%x]\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  b"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.InvalidType, "%"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"percent sign that opens a value on an indented line": {
			// Go-yaml reads the plain scalar "%x".
			input: "a:\n  b: %x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  b"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " %"},
				{token.StringType, "x\n"},
			},
		},
		"percent sign that opens an indented line": {
			// Go-yaml reads the plain scalar "%YAML 1.2".
			input: " %YAML 1.2\n",
			want: []tok{
				{token.InvalidType, " %"},
				{token.StringType, "YAML 1.2\n"},
			},
		},
		"percent sign after a tab that opens the line": {
			// Go-yaml reads the plain scalar "%x".
			input: "\t%x\n",
			want: []tok{
				{token.InvalidType, "\t%"},
				{token.StringType, "x\n"},
			},
		},
		"percent sign that opens a value": {
			// Go-yaml reads a directive.
			input: "a: %x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " %"},
				{token.StringType, "x\n"},
			},
		},
		"directives with carriage returns": {
			input: "%FOO a\r\n%BAR b\r%BAZ c\n",
			want: []tok{
				{token.DirectiveType, "%"},
				{token.StringType, "FOO"},
				{token.StringType, " a"},
				{token.DirectiveType, "\r\n%"},
				{token.StringType, "BAR"},
				{token.StringType, " b"},
				{token.DirectiveType, "\r%"},
				{token.StringType, "BAZ"},
				{token.StringType, " c\n"},
			},
		},
		"percent sign that opens a line of a plain scalar": {
			input: "a: b\n  %x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  %x\n"},
			},
		},
		// YAML allows a block scalar only in block context. The copy
		// reports the header of the scalar.
		"block scalar in a flow sequence": {
			input: "[x, |\n  a\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.InvalidType, " |\n"},
				{token.StringType, "  a\n"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The content of a block scalar is not a plain scalar, so a flow
		// indicator in it does not make it an invalid token.
		"flow indicators in a block scalar in a flow sequence": {
			input: "[x, |\n  a, b}\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.InvalidType, " |\n"},
				{token.StringType, "  a, b}\n"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A "]" that the copy reports at the indent of the block node of
		// its flow sequence still closes the sequence. So the text after
		// it is in block context.
		"block nodes after a flow sequence that closes at the indent": {
			input: "key: [a\n]\nb:\n- 1\nc: |\n  x\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.InvalidType, "]"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.SequenceEntryType, "\n-"},
				{token.IntegerType, " 1\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  x\n"},
			},
		},
		"block nodes after a flow mapping that closes at the indent": {
			input: "key: {a: b\n}\nc:\n- 1\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
				{token.InvalidType, "}"},
				{token.StringType, "\nc"},
				{token.MappingValueType, ":"},
				{token.SequenceEntryType, "\n-"},
				{token.IntegerType, " 1\n"},
			},
		},
		// The copy reads the bracket of such a "]" or "}" also when blanks
		// follow it on its line.
		"block nodes after a flow sequence that closes at the indent before a blank": {
			input: "key: [a\n] \nb:\n- 1\nc: |\n  x\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.InvalidType, "] \n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.SequenceEntryType, "\n-"},
				{token.IntegerType, " 1\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  x\n"},
			},
		},
		"block nodes after a flow mapping that closes at the indent before a tab": {
			input: "key: {a: b\n}\t\nc:\n- 1\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
				{token.InvalidType, "}\t\n"},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.SequenceEntryType, "\n-"},
				{token.IntegerType, " 1\n"},
			},
		},
		// YAML refuses a key on a line that continues a value, also right
		// of the key of the value. The copy cuts the value at the line,
		// and it reports a "-" that opens the line as an invalid token,
		// because a flow collection does not hold a sequence entry.
		"key on a dash line right of the key of a value": {
			input: "{a: b\n    - c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n    "},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on a dash line below an item of a nested flow sequence": {
			input: "{a: [b\n    - c: d]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b\n    "},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on a dash line below a value of a single pair": {
			input: "[a: b\n - c: d]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A tab after the "-" or "?" that opens the cut line is the blank
		// of the indicator, and the next token keeps it in its origin. The
		// scan reads the key after the tab, and the copy reports the "-"
		// as an invalid token.
		"key on a dash line with a tab below a value of a single pair": {
			input: "[a: b\n -\tc: d]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.InvalidType, "-"},
				{token.StringType, "\tc"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"key on a question mark line below a value of a single pair": {
			input: "[a: b\n ? c: d]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.MappingKeyType, "?"},
				{token.StringType, " c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"key on a question mark line with a tab below a value of a single pair": {
			input: "[a: b\n ?\tc: d]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.MappingKeyType, "?"},
				{token.StringType, "\tc"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"key without a value below a value of a single pair": {
			input: "[a: b\n c:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"key on two lines of a flow sequence right of its start": {
			input: "[a\n b: c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a\n "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// YAML reads a line of a flow collection only when the line is
		// indented past the block node that holds the collection. The copy
		// reports the first rune of any other line as invalid.
		"dash line at the indent of the key of a flow sequence": {
			input: "key: [a\n- c]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A "]" or "}" at the indent still closes its collection, so the
		// text after it scans outside the collection.
		"end of a flow sequence at the indent of its key": {
			input: "key: [a\n]\nb: c\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.InvalidType, "]"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.StringType, " c\n"},
			},
		},
		"end of a flow mapping at the indent of its key": {
			input: "key: {a: b\n}\nc: d\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
				{token.InvalidType, "}"},
				{token.StringType, "\nc"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		// A "---" or "..." marker ends the document, so the check skips
		// it, and the parser fails the collection as one that the text
		// never closes.
		"document header in an open flow sequence": {
			input: "key: [a\n---\nb: c\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.DocumentHeaderType, "---"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.StringType, " c\n"},
			},
		},
		"document end in an open flow sequence": {
			input: "key: [a\n...\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n"},
				{token.DocumentEndType, "...\n"},
			},
		},
		"colon line at the indent of the key of a flow mapping": {
			input: "key: {? a\n:}\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n"},
				{token.InvalidType, ":"},
				{token.MappingEndType, "}\n"},
			},
		},
		"entry after a comma at the indent of the key of a flow sequence": {
			input: "flow: [a,\nb]\n",
			want: []tok{
				{token.StringType, "flow"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.InvalidType, "\nb"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A tab does not count toward the indent of a line.
		"end of a flow sequence after a tab at the indent of its key": {
			input: "key: [a,\n\t]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.InvalidType, "\n\t]\n"},
			},
		},
		// A comment line is not text of the collection, so it can start at
		// any column.
		"comment line at the indent of the key of a flow sequence": {
			input: "key: [a,\n# c\n b]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.CommentType, "\n# c\n"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The root node of a document holds its lines at any indent.
		"end of a root flow sequence at the start of a line": {
			input: "[a\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a\n"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"end of a flow sequence past the indent of its key": {
			input: "key: [a\n ]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a\n "},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A quoted scalar with a line at the indent is invalid as a whole.
		// The rune after its closing quote does not open its line, so it
		// scans as it does after a quoted scalar on one line.
		"double-quoted item with a line at the indent of the key of a flow sequence": {
			input: "key: [\"a\nb\", d]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.InvalidType, "\"a\nb\""},
				{token.CollectEntryType, ","},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"double-quoted key with a line at the indent of the key of a flow mapping": {
			input: "key: {\"a\nb\": c}\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.InvalidType, "\"a\nb\""},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingEndType, "}\n"},
			},
		},
		"single-quoted item that closes at the indent of the key of a flow sequence": {
			input: "key: ['a\n']\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.InvalidType, "'a\n'"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"single-quoted item with escaped quotes on a line at the indent of the key of a flow sequence": {
			input: "key: ['a\n''''']\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.InvalidType, "'a\n'''''"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"single-quoted item with escaped quotes on a line past the indent of the key of a flow sequence": {
			input: "key: ['a\n ''''']\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.SingleQuoteType, "'a\n '''''"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The line after an escaped line break is a line of the scalar
		// too.
		"double-quoted item with an escaped line break before a line at the indent of the key of a flow sequence": {
			input: "key: [\"a\\\nb\"]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.InvalidType, "\"a\\\nb\""},
				{token.SequenceEndType, "]\n"},
			},
		},
		"double-quoted item with a line past the indent of the key of a flow sequence": {
			input: "key: [\"a\n b\", d]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.DoubleQuoteType, "\"a\n b\""},
				{token.CollectEntryType, ","},
				{token.StringType, " d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A blank line of a quoted scalar does not hold text.
		"double-quoted item with a blank line at the indent of the key of a flow sequence": {
			input: "key: [\"a\n\n b\"]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.DoubleQuoteType, "\"a\n\n b\""},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Outside a flow collection, YAML reads each line of a quoted
		// scalar past the indent of the block node that holds the scalar.
		// A scalar with any other line is invalid as a whole.
		"double-quoted value with a line at the indent of its key": {
			input: "key: \"a\nb\"\nc: d\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"a\nb\""},
				{token.StringType, "\nc"},
				{token.MappingValueType, ":"},
				{token.StringType, " d\n"},
			},
		},
		"single-quoted value that closes at the indent of its key": {
			input: "key: 'a\n'\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " 'a\n'\n"},
			},
		},
		"double-quoted value with an escaped line break before a line at the indent of its key": {
			input: "key: \"a\\\nb\"\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"a\\\nb\"\n"},
			},
		},
		"single-quoted value with a line past the indent of its key": {
			input: "key: 'a\n b'\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SingleQuoteType, " 'a\n b'\n"},
			},
		},
		"double-quoted value with a blank line at the indent of its key": {
			input: "key: \"a\n\n b\"\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, " \"a\n\n b\"\n"},
			},
		},
		"double-quoted value with a line at the indent of a nested key": {
			input: "a:\n  key: \"b\n  c\"\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " \"b\n  c\"\n"},
			},
		},
		"single-quoted item with a line at the indent of its sequence entry": {
			input: "- 'a\nb'\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.InvalidType, " 'a\nb'\n"},
			},
		},
		"single-quoted item with a line past the indent of its sequence entry": {
			input: "- 'a\n b'\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.SingleQuoteType, " 'a\n b'\n"},
			},
		},
		// The key of a mapping on the line of a "-" sets the indent of the
		// mapping.
		"single-quoted value with a line at the indent of its key after a sequence entry": {
			input: "- key: 'a\n  b'\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.StringType, " key"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " 'a\n  b'\n"},
			},
		},
		"single-quoted explicit key with a line at the indent of its question mark": {
			input: "? 'a\nb'\n: c\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.InvalidType, " 'a\nb'"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " c\n"},
			},
		},
		// A ":" that opens its line sets the indent of its value, so the
		// line below it belongs to the value.
		"folded value below the colon of a block sequence key": {
			input: "? - a\n: >\n  b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.SequenceEntryType, " -"},
				{token.StringType, " a\n"},
				{token.MappingValueType, ":"},
				{token.FoldedType, " >\n"},
				{token.StringType, "  b\n"},
			},
		},
		// The first folded scalar spans more lines than its value.
		"folded value on a line below the colon of a folded scalar": {
			input: "? - >\n   t\n   u\n:\n  >\n    t\n    u\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.SequenceEntryType, " -"},
				{token.FoldedType, " >\n"},
				{token.StringType, "   t\n   u\n"},
				{token.MappingValueType, ":"},
				{token.FoldedType, "\n  >\n"},
				{token.StringType, "    t\n    u\n"},
			},
		},
		"plain value on two lines below the colon of a block sequence key": {
			input: "? - a\n: b\n  c\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.SequenceEntryType, " -"},
				{token.StringType, " a\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  c\n"},
			},
		},
		// A ":" without a key on its line sets the indent of its value.
		// Go-yaml's lexer keeps the column of the last key, or 0. So it
		// folds the next key into the value, as "1 a". After a quoted
		// value above the ":", it ends the value at the column of that
		// quoted value.
		"plain value of an empty key above a key": {
			input: ": 1\na: b\n",
			want: []tok{
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n"},
			},
		},
		"plain value of an empty key after the colon of an explicit key above a key": {
			input: "? a\n: : 1\n  b: 2\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n"},
				{token.MappingValueType, ":"},
				{token.MappingValueType, " :"},
				{token.IntegerType, " 1\n  "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"plain value on two lines of an empty key below a quoted value": {
			input: "a: 'q'\n: x\n  y\nb: c\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SingleQuoteType, " 'q'"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " x\n  y\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c\n"},
			},
		},
		"double-quoted value with a tag and an anchor and a line at the indent of its key": {
			input: "key: !t &x \"a\nb\"\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.InvalidType, " \"a\nb\"\n"},
			},
		},
		"double-quoted value below its key with a line right of the key": {
			input: "key:\n  \"a\n b\"\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, "\n  \"a\n b\"\n"},
			},
		},
		// The root node of a document holds its lines at any indent.
		"root double-quoted scalar with a line at the start": {
			input: "\"a\nb\"\n",
			want:  []tok{{token.DoubleQuoteType, "\"a\nb\"\n"}},
		},
		"dash line right of the key of a nested flow mapping": {
			input: "x:\n  key: {a: b\n   - c}\n",
			want: []tok{
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n   - c"},
				{token.MappingEndType, "}\n"},
			},
		},
		// The indent of the block node is the column of the anchor of the
		// key, so a line at that column is invalid.
		"dash line at the indent of an anchored key of a nested flow mapping": {
			input: "x:\n  &k key: {a: b\n  - c}\n",
			want: []tok{
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.AnchorType, "\n  &"},
				{token.StringType, "k"},
				{token.StringType, " key"},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  "},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A key without content starts at its tag, so the indent of the
		// block node is the column of the tag.
		"line right of a tagged key without content of a nested flow sequence": {
			input: "x:\n  !t : [a,\n   b]\n",
			want: []tok{
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.TagType, "\n  !t "},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.StringType, "\n   b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"double-quoted value of a tagged key without content with a line right of the tag": {
			input: "x:\n  !t : \"a\n   b\"\n",
			want: []tok{
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.TagType, "\n  !t "},
				{token.MappingValueType, ":"},
				{token.DoubleQuoteType, " \"a\n   b\"\n"},
			},
		},
		"dash line at the indent of a tagged key without content of a nested flow mapping": {
			input: "x:\n  !t : {a: b\n  - c}\n",
			want: []tok{
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.TagType, "\n  !t "},
				{token.MappingValueType, ":"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  "},
				{token.InvalidType, "-"},
				{token.StringType, " c"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML keeps a ":" in a plain scalar when a character other than a
		// blank or a flow indicator follows it. So the value spans the
		// lines.
		"colon before text on the line below a tagged value of a flow mapping": {
			input: "{a: !t b\n c :d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.StringType, "b\n c :d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text on the line below an anchored value of a flow mapping": {
			input: "{a: &x b\n c :d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " b\n c :d"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A comment line between the ":" of the key and its value does not
		// change the reading of a ":" on a folded line of the value.
		"colon before text on the line below a value below a comment line": {
			input: "{a: # c\n b\n c:d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.CommentType, " # c\n"},
				{token.StringType, " b\n c:d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon before text on the line below a tagged value below a comment line": {
			input: "{a: !t # c\n b\n c:d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.CommentType, "# c\n"},
				{token.StringType, " b\n c:d"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key on the line below a value below a comment line": {
			input: "{a: # c\n !t b\n c: d}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.CommentType, " # c\n"},
				{token.TagType, " !t "},
				{token.StringType, "b\n "},
				{token.StringType, "c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
				{token.MappingEndType, "}\n"},
			},
		},
		// YAML takes a key on two lines after a "?", also below a comment
		// line.
		"key on two lines after an explicit key below a comment line": {
			input: "[? # c\n a\n b: c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.CommentType, " # c\n"},
				{token.StringType, " a\n b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Such a ":" ends a key of a flow mapping, as go-yaml reads it in
		// "{a b:c}" on one line.
		"colon before text on the line below a key of a flow mapping": {
			input: "{a\n b:c}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a\n b"},
				{token.MappingValueType, ":"},
				{token.StringType, "c"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A ":" before a flow indicator ends an explicit key on two lines
		// of a flow sequence.
		"colon before the end of a flow sequence after an explicit key on two lines": {
			input: "key: [? a\n c:]\n",
			want: []tok{
				{token.StringType, "key"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n c"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// An explicit key on two lines of a flow sequence keeps a ":"
		// before text, as the scan of one line keeps it in the key.
		"colon before text after an explicit key on two lines of a flow sequence": {
			input: "[? a\n c:d]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a\n c:d"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream keeps a ":" before a flow indicator on one line in the
		// scalar of the key.
		"colon before the end of a flow sequence after an explicit key": {
			input: "[? a:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after a space after an anchored explicit key": {
			input: "[? &x a :, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " a "},
				{token.MappingValueType, ":"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream reads the ":" after a quoted key or an alias as a plain
		// scalar.
		"colon before the end of a flow sequence after a quoted explicit key": {
			input: "[? 'a':]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SingleQuoteType, " 'a'"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after an alias as an explicit key": {
			input: "[&x a, ? *x :, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.MappingKeyType, " ?"},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.MappingValueType, " :"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below a comment after an explicit key": {
			input: "[? a # c\n:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a "},
				{token.CommentType, "# c\n"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an explicit key below a comment line": {
			input: "[? # c\n a:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.CommentType, " # c\n"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an explicit key with an anchor below a comment line": {
			input: "[? # c\n &x a:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.CommentType, " # c\n"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream reads the ":" after a flow collection as a plain
		// scalar.
		"colon before the end of a flow sequence after a flow mapping as an explicit key": {
			input: "[? {a: b}:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after a space after a nested flow sequence as an explicit key": {
			input: "[? &x [a, [b]] :, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.SequenceStartType, " ["},
				{token.StringType, "b"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, " :"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below a comment after a flow mapping as an explicit key": {
			input: "[? {a: b} # c\n:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}"},
				{token.CommentType, " # c\n"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A flow collection at the start of an entry of a flow sequence is
		// the implicit key of a single pair when a ":" follows it on its
		// line. So the ":" is an indicator. Upstream reads it as a plain
		// scalar.
		"colon before the end of a flow sequence after a flow mapping after an item": {
			input: "[? a, {b: c}:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.MappingStartType, " {"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.MappingEndType, "}"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence after a flow sequence that holds an explicit key": {
			input: "[? a, [? [b]]:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.SequenceStartType, " ["},
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence after a flow sequence": {
			input: "[[a]:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after an anchored flow sequence": {
			input: "[&x [a]:, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence in a flow mapping": {
			input: "{x: [[a]:]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A flow collection in the value of a pair is not a key, so the
		// scan keeps the ":" in a scalar, as upstream does.
		"colon before the end of a flow sequence after a flow sequence in a value": {
			input: "[a: [b]:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.StringType, "b"},
				{token.SequenceEndType, "]"},
				{token.StringType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A flow indicator ends the name of an anchor or an alias.
		// Upstream reads a ":" after the "]" or "}" that ends such a name
		// as a plain scalar. It reads a ":" after the "," that ends one
		// into the key.
		"colon after a flow sequence that ends with an alias": {
			input: "{? [*x]: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.AliasType, "*"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon after a flow sequence that ends with an alias after an item": {
			input: "{? [a, *x]: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon after a flow mapping that ends with an alias": {
			input: "{? {k: *x}: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.MappingStartType, " {"},
				{token.StringType, "k"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.MappingEndType, "}"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"colon after a flow sequence that ends with an anchor": {
			input: "{? [&x]: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key right after a comma after an alias in a flow mapping": {
			input: "{a: *x,b: 1}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.MappingEndType, "}\n"},
			},
		},
		"key right after a comma after an alias in a flow sequence": {
			input: "[*x,b: 1]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AliasType, "*"},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence after an empty explicit key": {
			input: "[? :]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.MappingValueType, " :"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream keeps a ":" before a flow indicator on one line in the
		// scalar of the implicit key of a single pair. So it reads "[b:]"
		// as ["b:"].
		"colon before the end of a flow sequence after an implicit key": {
			input: "[b:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after an implicit key on two words": {
			input: "[x, a b:, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.StringType, " a b"},
				{token.MappingValueType, ":"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an implicit key with a tag and an anchor": {
			input: "[!t &x b:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " b"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an implicit key below a comment line": {
			input: "[x, # c\n b:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.CommentType, " # c\n"},
				{token.StringType, " b"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after a colon in an implicit key": {
			input: "[b::]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "b:"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence after a quoted implicit key": {
			input: "[\"b\":]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.DoubleQuoteType, "\"b\""},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after an alias as an implicit key": {
			input: "[&x a, *x :, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.MappingValueType, " :"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// YAML reads a ":" right after a quoted key or a flow collection
		// that is an explicit key as an indicator, whatever follows it.
		// Upstream reads the ":" and the text after it as a plain scalar.
		"colon before text after a quoted explicit key": {
			input: "[? 'a':b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SingleQuoteType, " 'a'"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a double-quoted implicit key": {
			input: "[\"a\":b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.DoubleQuoteType, "\"a\""},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a flow sequence after a space after an anchored quoted implicit key": {
			input: "[x, &y 'a' :[b]]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.AnchorType, " &"},
				{token.StringType, "y"},
				{token.SingleQuoteType, " 'a'"},
				{token.MappingValueType, " :"},
				{token.SequenceStartType, "["},
				{token.StringType, "b"},
				{token.SequenceEndType, "]"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text below a comment after a quoted explicit key": {
			input: "[? 'a' # c\n:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SingleQuoteType, " 'a'"},
				{token.CommentType, " # c\n"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a flow mapping as an explicit key": {
			input: "[? {a: b}:c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}"},
				{token.MappingValueType, ":"},
				{token.StringType, "c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a flow sequence as an explicit key": {
			input: "[? [a]:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SequenceStartType, " ["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a flow mapping as an implicit key": {
			input: "[x, {a: b}:c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.MappingStartType, " {"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}"},
				{token.MappingValueType, ":"},
				{token.StringType, "c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a tagged flow sequence as an implicit key": {
			input: "[!t [a]:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// YAML takes an implicit key on one line only. So the scan keeps a
		// ":" off the line of the flow collection and its properties in a
		// scalar.
		"colon before text below a flow sequence": {
			input: "[[a]\n:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.StringType, "\n:b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text below a comment after a flow sequence": {
			input: "[[a] # c\n:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.CommentType, " # c\n"},
				{token.StringType, ":b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a flow sequence on two lines": {
			input: "[[a,\n b]:c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.StringType, "\n b"},
				{token.SequenceEndType, "]"},
				{token.StringType, ":c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a flow sequence below its anchor": {
			input: "[&x\n[a]:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SequenceStartType, "\n["},
				{token.StringType, "a"},
				{token.SequenceEndType, "]"},
				{token.StringType, ":b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The line break before an implicit key does not take the key off
		// the line of its ":".
		"colon before text after a quoted implicit key below a comma": {
			input: "[x,\n 'a':b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.SingleQuoteType, "\n 'a'"},
				{token.MappingValueType, ":"},
				{token.StringType, "b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// YAML takes an implicit key on one line only. So the scan keeps a
		// ":" on the line below the key, or after a key that spans two
		// lines, in a scalar, as upstream does.
		"colon before text below a quoted implicit key": {
			input: "[\"a\"\n :b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.DoubleQuoteType, "\"a\""},
				{token.StringType, "\n :b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a quoted implicit key over two lines": {
			input: "['a\n b':c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SingleQuoteType, "'a\n b'"},
				{token.StringType, ":c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream reads a ":" below a quoted implicit key as an indicator
		// only before a blank. The copy keeps that ":" in a scalar there
		// too, so the parser refuses the text. Before a "," or a "]", both
		// keep the ":" in a scalar.
		"colon before a blank below a quoted implicit key": {
			input: "['a'\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SingleQuoteType, "'a'"},
				{token.StringType, "\n: b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end below a quoted implicit key": {
			input: "['a'\n:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SingleQuoteType, "'a'"},
				{token.StringType, "\n:"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma below a quoted implicit key after a comma": {
			input: "[x, \"a\"\n :, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.DoubleQuoteType, " \"a\""},
				{token.StringType, "\n :"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a blank below a comment after a quoted implicit key": {
			input: "['a' # c\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SingleQuoteType, "'a'"},
				{token.CommentType, " # c\n"},
				{token.StringType, ": b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// A quoted scalar that spans lines is not an implicit key either,
		// so the scan keeps the ":" after it in a scalar too.
		"colon before a blank after a quoted implicit key over two lines": {
			input: "['a\n b': c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.SingleQuoteType, "'a\n b'"},
				{token.StringType, ": c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The tags and anchors of a quoted implicit key stand on the line
		// of the key too. So the scan keeps the ":" after a key below them
		// in a scalar.
		"colon after a quoted implicit key below its anchor": {
			input: "[&x\n'a': b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SingleQuoteType, "\n'a'"},
				{token.StringType, ": b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after a quoted implicit key below its tag": {
			input: "[!t\n'a': b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t\n"},
				{token.SingleQuoteType, "'a'"},
				{token.StringType, ": b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after a quoted implicit key below a comment after its anchor": {
			input: "[&x # c\n'a': b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.CommentType, " # c\n"},
				{token.SingleQuoteType, "'a'"},
				{token.StringType, ": b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an anchored quoted implicit key below a comment": {
			input: "[ # c\n&x 'a': b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.CommentType, " # c\n"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.SingleQuoteType, " 'a'"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The tags and anchors of a plain implicit key stand on the line
		// of the key too. YAML ends the plain key at a ":" before a blank,
		// a "," or a "]", so the copy reports the key and the ":" as
		// invalid.
		"colon after a plain implicit key below its anchor": {
			input: "[&x\na: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.InvalidType, "\na:"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after a plain implicit key below its tag": {
			input: "[!t\na: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t\n"},
				{token.InvalidType, "a:"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after a plain implicit key below its anchor": {
			input: "[x, &x\na:, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "x"},
				{token.CollectEntryType, ","},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.InvalidType, "\na:"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after a plain implicit key below a comment after its anchor": {
			input: "[&x # c\na: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.CommentType, " # c\n"},
				{token.InvalidType, "a:"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon after an anchored plain implicit key below a comment": {
			input: "[ # c\n&x a: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.CommentType, " # c\n"},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text after a plain scalar below its anchor": {
			input: "[&x\na:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, "\na:b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below an anchored plain explicit key": {
			input: "[? &x a\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "x"},
				{token.StringType, " a\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text below an anchored plain scalar": {
			input: "[&x a\n:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a\n:b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The parser refuses an implicit key of a pair in a flow sequence
		// above its ":". So the copy leaves the tokens of the key to it.
		"colon below a plain implicit key without properties": {
			input: "[a\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below an integer explicit key": {
			input: "[? 1\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.IntegerType, " 1\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below an integer implicit key of a flow mapping": {
			input: "[{1\n: b}]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingStartType, "{"},
				{token.IntegerType, "1\n"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text below an integer": {
			input: "[1\n:b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "1\n:b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"integer implicit key on the line of its colon": {
			input: "[1 : b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.IntegerType, "1 "},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Text in front of the ":" on its line belongs to the entry, so
		// the ":" does not stand below the key.
		"colon after the second line of an anchored plain entry": {
			input: "[&x a\n b: c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a\n "},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// An explicit key can stand on a line above its ":".
		"colon before a blank below a quoted explicit key": {
			input: "[? 'a'\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SingleQuoteType, " 'a'"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// An alias implicit key and its ":" stand on one line too.
		// Upstream reads a ":" below such a key as an indicator before a
		// blank.
		"colon before a blank below an alias implicit key": {
			input: "[&x a, *x\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.StringType, "\n: b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma below an alias implicit key": {
			input: "[&x a, *x\n:, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.StringType, "\n:"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a blank below a comment after an alias implicit key": {
			input: "[&x a, *x # c\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.CommentType, " # c\n"},
				{token.StringType, ": b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a blank below an alias explicit key": {
			input: "[&x a, ? *x\n: b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.MappingKeyType, " ?"},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// An alias is not a JSON-like node, so the scan keeps the ":" in a
		// scalar, as upstream does.
		"colon before text after an alias as an explicit key": {
			input: "[&x a, ? *x :b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.StringType, " a"},
				{token.CollectEntryType, ","},
				{token.MappingKeyType, " ?"},
				{token.AliasType, " *"},
				{token.StringType, "x"},
				{token.StringType, " :b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream keeps a ":" before a flow indicator after the value of
		// a pair in the value, so it reads "[a: b:]" as [{a: "b:"}]. YAML
		// reads the ":" as an indicator and refuses the text, so the copy
		// reports the value and the ":" as invalid.
		"colon before the end of a flow sequence after a value": {
			input: "[a: b:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " b:"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after a tagged value": {
			input: "[a: !t b:, c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.InvalidType, "b:"},
				{token.CollectEntryType, ","},
				{token.StringType, " c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence after the value of an explicit key": {
			input: "[? a: b :]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " b :"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before the end of a flow sequence as the whole value": {
			input: "[a: :]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " :"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before a comma after a tag as the whole value": {
			input: "[a: !t :, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.TagType, " !t "},
				{token.InvalidType, ":"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon before text in a value of a single pair": {
			input: "[a: b:c]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b:c"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Upstream reads the ":" of an empty implicit key as a scalar.
		"colon of an empty implicit key": {
			input: "[:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon of an empty implicit key before a comma": {
			input: "[:, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingValueType, ":"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon of an empty implicit key after a comma": {
			input: "[a, :]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.CollectEntryType, ","},
				{token.MappingValueType, " :"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon of an empty implicit key below a comment line": {
			input: "[\n# c\n:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.CommentType, "\n# c\n"},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon of an empty implicit key in a flow mapping": {
			input: "{a: [:]}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.SequenceStartType, " ["},
				{token.MappingValueType, ":"},
				{token.SequenceEndType, "]"},
				{token.MappingEndType, "}\n"},
			},
		},
		// A tag before the ":" gives the key a node, and the scan keeps the
		// ":" in a scalar, as upstream does.
		"colon after a tag at the start of an entry": {
			input: "[!t :]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.StringType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"colon below a comment after an implicit key": {
			input: "[a # c\n:]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a "},
				{token.CommentType, "# c\n"},
				{token.StringType, ":"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The value above the key becomes two tokens, so the go-yaml
		// parser refuses the key after the single pair.
		"key below a value on two lines of a single pair in a flow sequence": {
			input: "[a: b\n c\n d: e]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n "},
				{token.StringType, "c\n "},
				{token.StringType, "d"},
				{token.MappingValueType, ":"},
				{token.StringType, " e"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// The value "1\t2" keeps the tab, so the scalar is a string.
		// Go-yaml's lexer drops the tab and reads the integer 12.
		"tab inside a plain scalar": {
			input: "a: 1\t2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " 1\t2\n"},
			},
		},
		// Go-yaml's lexer reads each "?" before a line break or the end of
		// the input as a plain scalar.
		"question mark before a line break in a flow sequence": {
			input: "[?\n]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SequenceEndType, "\n]\n"},
			},
		},
		"question mark before a crlf in a flow sequence": {
			input: "[?\r\n]\r\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.MappingKeyType, "?"},
				{token.SequenceEndType, "\r\n]\r\n"},
			},
		},
		"question mark before a line break in a flow mapping": {
			input: "{ ?\n: b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, " ?"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"question mark above a key in a flow mapping": {
			input: "{?\n a: b}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.MappingKeyType, "?"},
				{token.StringType, "\n a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b"},
				{token.MappingEndType, "}\n"},
			},
		},
		"question mark before a line break as a value in a flow mapping": {
			input: "{a: ?\n}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.MappingKeyType, " ?"},
				{token.MappingEndType, "\n}\n"},
			},
		},
		"question mark before a line break in a block mapping": {
			input: "?\n: b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MappingValueType, "\n:"},
				{token.StringType, " b\n"},
			},
		},
		"question mark before a crlf in a block mapping": {
			input: "?\r\n: b\r\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.MappingValueType, "\r\n:"},
				{token.StringType, " b\r\n"},
			},
		},
		"question mark at the end of the input": {
			input: "?",
			want: []tok{
				{token.MappingKeyType, "?"},
			},
		},
		"question mark before a line break as a value in a block mapping": {
			input: "a: ?\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.MappingKeyType, " ?\n"},
			},
		},
		// Go-yaml's lexer reads each "?" right before a ",", a "]", or a
		// "}" in a flow collection as a plain scalar.
		"question mark before the end of a flow sequence is refused": {
			input: "[?]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "?"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"question mark before a comma in a flow sequence is refused": {
			input: "[?, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.InvalidType, "?"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"question mark as a value before the end of a flow mapping is refused": {
			input: "{x: ?}\n",
			want: []tok{
				{token.MappingStartType, "{"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " ?"},
				{token.MappingEndType, "}\n"},
			},
		},
		"question mark after a tag before a comma is refused": {
			input: "[!t ?, b]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.TagType, "!t "},
				{token.InvalidType, "?"},
				{token.CollectEntryType, ","},
				{token.StringType, " b"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Control: a "?" after the text of a plain scalar continues the
		// scalar.
		"question mark after a plain scalar in a flow sequence": {
			input: "[a ?]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a ?"},
				{token.SequenceEndType, "]\n"},
			},
		},
		"question mark on a later line of a plain scalar in a flow sequence": {
			input: "[a\n ?]\n",
			want: []tok{
				{token.SequenceStartType, "["},
				{token.StringType, "a\n ?"},
				{token.SequenceEndType, "]\n"},
			},
		},
		// Control: a "?" that opens a later line of a plain scalar belongs
		// to the scalar, as in go-yaml's lexer.
		"question mark on a later line of a plain scalar": {
			input: "a: b\n  ?\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  ?\n"},
			},
		},
		// The key stands after a block scalar with keep chomping that holds
		// only empty lines or does not hold a line. Go-yaml refuses the key
		// with "could not find multi-line content".
		"key after a block scalar with keep chomping and an empty line": {
			input: "a: |+\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |+\n"},
				{token.StringType, "\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a block scalar with keep chomping without a line": {
			input: "a: |+\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |+\n"},
				{token.StringType, ""},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		// A block scalar with keep chomping and without a line reads as "".
		// So it does not emit a content token at the end of the input, as a
		// block with clip chomping does not. Go-yaml emits a content token
		// with the value "\n" and without text.
		"block scalar with keep chomping without a line": {
			input: "a: |+\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |+\n"},
			},
		},
		"block scalar with keep chomping without a line, with CRLF": {
			input: "a: |+\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |+\r\n"},
			},
		},
		"item of a block scalar with keep chomping without a line": {
			input: "- |+\n",
			want: []tok{
				{token.SequenceEntryType, "-"},
				{token.LiteralType, " |+\n"},
			},
		},
		// A block scalar header at or left of the column of its key is
		// invalid, with keep chomping too. The invalid token holds the
		// header line, and the lines below it scan as ordinary tokens.
		"key after a block scalar header in column 1 with keep chomping": {
			input: "a:\n|+\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|+\n"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a block scalar header in column 1 with keep chomping and a comment": {
			input: "a:\n|+ # c\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|+ # c\n"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a block scalar header in column 1": {
			input: "a:\n|\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|\n"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a block scalar header in column 1 with keep chomping and a line of spaces": {
			input: "a:\n|+\n  \nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|+\n  \n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"key after a block scalar header in column 1 with keep chomping and crlf": {
			input: "a:\r\n|+\r\n\r\nb: 1\r\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\r\n|+\r\n"},
				{token.StringType, "\r\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"leading blank line with one space more than the block content": {
			input: "a: |\n   \n  foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "   \n  f"},
				{token.StringType, "oo\n"},
			},
		},
		"leading blank line with more spaces above a shorter blank line": {
			input: "a: |\n    \n\n  foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "    \n\n  f"},
				{token.StringType, "oo\n"},
			},
		},
		// The tab line sets the content indent, so the deeper line below it
		// belongs to the block.
		"leading tab line with fewer spaces than the block content": {
			input: "a: |\n \t\n  foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, " \t\n  foo\n"},
			},
		},
		// Go-yaml takes the indent from the rune after the tab. So it cuts
		// the block before "bar" and reads "bar" as a value of its own.
		"first content line of a block scalar that opens with a tab": {
			input: "a: |\n  \tfoo\n  bar\nx: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  \tfoo\n  bar\n"},
				{token.StringType, "x"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		// Control: a leading tab line that opens with the content indent
		// belongs to the block.
		"leading tab line at the block content indent": {
			input: "a: |\n  \t\n  foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  \t\n  foo\n"},
			},
		},
		// Control: a leading tab line that opens with the content indent
		// belongs to the block when the content line opens with a tab too.
		"leading tab line above content that opens with a tab": {
			input: "a: |\n  \t\n  \tfoo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  \t\n  \tfoo\n"},
			},
		},
		// Control: a leading blank line with as many spaces as the content
		// belongs to the block.
		"leading blank line with as many spaces as the block content": {
			input: "a: |\n  \n  foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  \n  foo\n"},
			},
		},
		"block scalar header in column 1 under a key": {
			input: "a:\n|\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|\n"},
			},
		},
		"block scalar header at the column of a nested key": {
			input: "a:\n  b:\n  |\n\n  c: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  b"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n  |\n"},
				{token.StringType, "\n  c"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"block scalar header after an anchor in column 1 under a key": {
			input: "a:\n&x |\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.AnchorType, "\n&"},
				{token.StringType, "x"},
				{token.InvalidType, " |\n"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"block scalar header in column 1 under a key above its text": {
			input: "a:\n|\n foo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|\n"},
				{token.StringType, " foo\n"},
			},
		},
		"block scalar header in column 1 under a key with a comment": {
			input: "a:\n| # c\n\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n| # c\n"},
				{token.StringType, "\nb"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"block scalar header in column 1 under a key that ends the input": {
			input: "a:\n|",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, "\n|"},
			},
		},
		"tab line in a mapping": {
			input: "a: 1\n\t\nb: 2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n\t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab before a comment in a mapping": {
			input: "a: 1\n\t# c\nb: 2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n\t"},
				{token.CommentType, "# c\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"tab line after a plain scalar that a dash line continues": {
			input: "a: b\n  -c\n\t\nd: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  -c\n\t\n"},
				{token.StringType, "d"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"tab line inside a plain scalar": {
			// Control: the next line continues the scalar, so the tab is
			// invalid, as in go-yaml.
			input: "a: x\n\t\n  y\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " x\n\t"},
				{token.StringType, "\n  y\n"},
			},
		},
		"comment on a line that opens with a dash inside a plain scalar": {
			// Go-yaml reads the rest of the scalar as a folded block, so
			// it reads the comment as text of the scalar.
			input: "a: b\n  -c #x\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  -c "},
				{token.CommentType, "#x\n"},
			},
		},
		"key on a line that opens with a dash inside a plain scalar": {
			// Go-yaml reads the ":" and the text after it into the scalar.
			input: "a: b\n  -c: d",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  -c"},
				{token.MappingValueType, ":"},
				{token.StringType, " d"},
			},
		},
		"line that opens with a dash left of the dash line above inside a plain scalar": {
			// Go-yaml ends the folded block at the second dash line, and
			// its parser refuses that line.
			input: "a: b\n    -c\n  -d",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n    -c\n  -d"},
			},
		},
		"tab line inside a plain scalar that a dash line continues": {
			// Control: the next line continues the scalar, so the tab is
			// invalid, as in go-yaml.
			input: "a: b\n  -c\n\t\n  d\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " b\n  -c\n\t"},
				{token.StringType, "\n  d\n"},
			},
		},
		"plain value on two lines below an anchored key": {
			// Go-yaml ends the value at the column of the key's scalar, so
			// it splits the value in two.
			input: "&k a: b\n  c\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "k"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  c\n"},
			},
		},
		"literal value below an anchored key": {
			// Go-yaml ends the block scalar before its content.
			input: "&k a: |\n  x\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "k"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  x\n"},
			},
		},
		"literal value below an anchored merge key": {
			// Go-yaml ends the block scalar before its content.
			input: "&x <<: |\n  x\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.MergeKeyType, " <<"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, "  x\n"},
			},
		},
		"plain value on two lines below an anchored merge key": {
			// Go-yaml ends the value before the second line.
			input: "&x <<: b\n  c\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "x"},
				{token.MergeKeyType, " <<"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n  c\n"},
			},
		},
		"plain value on two lines below an anchored key of an explicit key": {
			input: "? &k a: b\n   c\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.AnchorType, " &"},
				{token.StringType, "k"},
				{token.StringType, " a"},
				{token.MappingValueType, ":"},
				{token.StringType, " b\n   c\n"},
			},
		},
		// YAML gives the root node the parent indent -1. So the text of a
		// root block scalar can start in column 1, and a line in column 1
		// does not end it. Go-yaml refuses the text with "could not find
		// multi-line content", or the tab with "found a tab character
		// where an indentation space is expected".
		"root literal scalar with text in column 1": {
			input: "|\nfoo\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, "foo\n"},
			},
		},
		"root literal scalar with empty lines before text in column 1": {
			input: "|\n\n\nfoo\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, "\n\nfoo\n"},
			},
		},
		"root literal scalar with keep chomping and text in column 1": {
			input: "|+\n\nfoo\n",
			want: []tok{
				{token.LiteralType, "|+\n"},
				{token.StringType, "\nfoo\n"},
			},
		},
		"root literal scalar with keep chomping and a comment line in column 1, with CRLF": {
			input: "|+\r\n\r\n# c\r\n",
			want: []tok{
				{token.LiteralType, "|+\r\n"},
				{token.StringType, "\r\n# c\r\n"},
			},
		},
		"root literal scalar that holds a key line": {
			input: "|\nfoo\nbar: 1\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, "foo\nbar: 1\n"},
			},
		},
		"root literal scalar that holds a tab line": {
			input: "|\n\t\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, "\t\n"},
			},
		},
		"root literal scalar after a marker with a tab in column 1": {
			input: "--- |\n\tx\n",
			want: []tok{
				{token.DocumentHeaderType, "---"},
				{token.LiteralType, " |\n"},
				{token.StringType, "\tx\n"},
			},
		},
		"root literal scalar in a bare document after a marker": {
			input: "a: 1\n...\n|\nfoo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
				{token.DocumentEndType, "..."},
				{token.LiteralType, "\n|\n"},
				{token.StringType, "foo\n"},
			},
		},
		// A "..." marker clears the indent state of the document before
		// it, as "---" does. Go-yaml keeps that state. So it reads a later
		// line of a root scalar at or left of the last indicator as an
		// indent-down. It refuses "a: 1\n...\n!!str |\nfoo\n".
		"tagged root literal scalar in a bare document after a marker": {
			input: "a: 1\n...\n!!str |\nfoo\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
				{token.DocumentEndType, "..."},
				{token.TagType, "\n!!str "},
				{token.LiteralType, "|\n"},
				{token.StringType, "foo\n"},
			},
		},
		"root plain scalar in a bare document after a nested mapping": {
			input: "a:\n  b: 1\n...\nfoo\n bar\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.StringType, "\n  b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
				{token.DocumentEndType, "..."},
				{token.StringType, "\nfoo\n bar\n"},
			},
		},
		"tab line in a bare document after a marker": {
			input: "a: 1\n...\n\t\nb: 2\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
				{token.DocumentEndType, "...\n\t\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 2\n"},
			},
		},
		"root literal scalar below an anchor": {
			input: "&a\n|\nfoo\n",
			want: []tok{
				{token.AnchorType, "&"},
				{token.StringType, "a"},
				{token.LiteralType, "\n|\n"},
				{token.StringType, "foo\n"},
			},
		},
		"root literal scalar below a reserved scalar tag": {
			input: "!!str\n|\nfoo\n",
			want: []tok{
				{token.TagType, "!!str\n"},
				{token.LiteralType, "|\n"},
				{token.StringType, "foo\n"},
			},
		},
		// A document marker on the line below a root header ends the empty
		// block. Go-yaml refuses the marker with "could not find
		// multi-line content".
		"document end marker below a root literal scalar header": {
			input: "|\n...\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, ""},
				{token.DocumentEndType, "...\n"},
			},
		},
		"document start marker below a root literal scalar header": {
			input: "|\n---\nfoo\n",
			want: []tok{
				{token.LiteralType, "|\n"},
				{token.StringType, ""},
				{token.DocumentHeaderType, "---"},
				{token.StringType, "\nfoo\n"},
			},
		},
		// The value of a key whose ":" does not set an indent is not a root
		// node, so a tab in column 1 of its text is invalid.
		"tab in column 1 of a literal scalar under a tagged empty key": {
			input: "!!str : |\n\tx\n",
			want: []tok{
				{token.TagType, "!!str "},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.InvalidType, "\t"},
				{token.StringType, "x\n"},
			},
		},
		// A header in column 1 after a refused header of a key does not
		// open its document. So it sits at the column of the key and is
		// invalid.
		"literal scalar header in column 1 after an invalid header": {
			input: "a: |x\n|\nfoo\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.InvalidType, " |x\n"},
				{token.InvalidType, "|\n"},
				{token.StringType, "foo\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"literal scalar with an indentation indicator whose text ends with an empty line": {
			// Go-yaml refuses the empty line, which sits left of the
			// indent that the indicator sets.
			input: "a: |2\n  x\n\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |2\n"},
				{token.StringType, "  x\n\n"},
			},
		},
		"literal scalar with keep chomping and an indentation indicator that ends with an empty line": {
			input: "a: |+2\n\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |+2\n"},
				{token.StringType, "\n"},
			},
		},
		"literal scalar with an indentation indicator whose text ends the input left of its indent": {
			// Content left of the indent is invalid at the end of the input
			// too.
			input: "a: |2\n x",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |2\n"},
				{token.InvalidType, " x"},
			},
		},
		"comment after a root scalar with an indentation indicator without text": {
			// Go-yaml refuses a comment line left of the indent that the
			// indicator sets when no content line comes before it.
			input: "|2\n\n# d\n",
			want: []tok{
				{token.LiteralType, "|2\n"},
				{token.StringType, ""},
				{token.CommentType, "\n# d\n"},
			},
		},
		"comment that ends the input after a root scalar with an indentation indicator without text": {
			input: "|2\n#",
			want: []tok{
				{token.LiteralType, "|2\n"},
				{token.StringType, ""},
				{token.CommentType, "#"},
			},
		},
		"comment after a root scalar with an indentation indicator and a line of spaces": {
			input: "|2\n   \n# d\n",
			want: []tok{
				{token.LiteralType, "|2\n"},
				{token.StringType, "   \n"},
				{token.CommentType, "# d\n"},
			},
		},
		"comment right of the key of a scalar with an indentation indicator without text": {
			input: "a: |2\n\n # d\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |2\n"},
				{token.StringType, ""},
				{token.CommentType, "\n # d\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"hash at the indent of a root scalar with an indentation indicator": {
			// Control: a "#" at the indent is text.
			input: "|2\n  # d\n",
			want: []tok{
				{token.LiteralType, "|2\n"},
				{token.StringType, "  # d\n"},
			},
		},
		"text left of the indent of a root scalar with an indentation indicator": {
			// Control: only a comment can stand left of the indent.
			input: "|2\n\n x\n",
			want: []tok{
				{token.LiteralType, "|2\n"},
				{token.InvalidType, "\n x\n"},
			},
		},
		"colon after the blank line of an explicit key without text": {
			// Go-yaml reads the blank line as a second key "\n".
			input: "? |\n\n: 1\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.MappingValueType, "\n:"},
				{token.IntegerType, " 1\n"},
			},
		},
		"colon after the blank CRLF line of an explicit key without text": {
			input: "? |\r\n\r\n: 1\r\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.LiteralType, " |\r\n"},
				{token.StringType, ""},
				{token.MappingValueType, "\r\n:"},
				{token.IntegerType, " 1\r\n"},
			},
		},
		"explicit key after the blank line of an explicit key without text": {
			// Go-yaml reads the whole line of the second key as one plain
			// scalar.
			input: "? |\n\n? b\n",
			want: []tok{
				{token.MappingKeyType, "?"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.MappingKeyType, "\n?"},
				{token.StringType, " b\n"},
			},
		},
		"comment after the blank line of a value without text": {
			// Go-yaml emits a stray string "\n" before the comment.
			input: "a: |\n\n# c\nb: 1\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.CommentType, "\n# c\n"},
				{token.StringType, "b"},
				{token.MappingValueType, ":"},
				{token.IntegerType, " 1\n"},
			},
		},
		"directive after the blank line of a value without text": {
			// Go-yaml reads the directive line as the plain scalar "%YAML
			// 1.2".
			input: "a: |\n\n%YAML 1.2\n---\nb\n",
			want: []tok{
				{token.StringType, "a"},
				{token.MappingValueType, ":"},
				{token.LiteralType, " |\n"},
				{token.StringType, ""},
				{token.DirectiveType, "\n%"},
				{token.StringType, "YAML"},
				{token.FloatType, " 1.2"},
				{token.DocumentHeaderType, "\n---"},
				{token.StringType, "\nb\n"},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, toks(yamlscan.Tokenize(tc.input)))
		})
	}
}

// TestTokenize_IndentationIndicator reads the text of a block scalar whose
// header holds an indentation indicator. Without a delimiter column before
// the header, the indicator counts from column 1. Go-yaml's lexer counts
// from column 0 after "---" or a tag, so it reads "  x\n" for those
// inputs. The ":" of an alias key, of an empty key with properties, or of
// a flow collection key sets the delimiter column at the column of the
// key. The ":" of an empty key right after a "-" or a "?", and the ":"
// below an explicit key, set it at the column of the ":". Go-yaml keeps
// the column of the last key or indicator before the ":" there, or column
// 0 when none stands before it.
func TestTokenize_IndentationIndicator(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"root literal scalar": {
			input: "|2\n   x\n",
			want:  " x\n",
		},
		"root literal scalar after a marker": {
			input: "--- |2\n   x\n",
			want:  " x\n",
		},
		"root literal scalar after a tag": {
			input: "!!str |2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under a tagged empty key": {
			input: "!!str : |2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under an alias key": {
			input: "*x : |2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under a flow sequence key": {
			input: "[a]: |2\n   x\n",
			want:  " x\n",
		},
		"folded scalar under a flow sequence key": {
			input: "[a]: >2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under a flow mapping key": {
			// The ":" after the key sets the delimiter column at the "{".
			// Go-yaml takes the column of the key inside the mapping, so
			// it reads "x\n".
			input: "{a: b}: |2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under a plain key": {
			// Control: the ":" of a plain key sets a delimiter column, and
			// go-yaml reads the same text.
			input: "a: |2\n   x\n",
			want:  " x\n",
		},
		"literal scalar under a nested alias key": {
			// Go-yaml counts from the column of "a" and reads "   x\n".
			input: "a:\n  *x : |2\n     x\n",
			want:  " x\n",
		},
		"literal scalar under a nested tagged empty key": {
			input: "a:\n  !!str : |2\n     x\n",
			want:  " x\n",
		},
		"literal scalar under a nested anchored and tagged empty key": {
			input: "a:\n  !!str &k : |2\n     x\n",
			want:  " x\n",
		},
		"folded scalar under a nested alias key": {
			input: "a:\n  *x : >2\n     x\n",
			want:  " x\n",
		},
		"literal scalar under a nested flow sequence key": {
			// Go-yaml counts from the column of "a" and reads "   x\n".
			input: "a:\n  [b]: |2\n     x\n",
			want:  " x\n",
		},
		"literal scalar under a nested flow mapping key": {
			// Go-yaml counts from the column of "b" and reads "x\n".
			input: "a:\n  {b: c}: |2\n     x\n",
			want:  " x\n",
		},
		"literal scalar under a flow sequence key in a sequence entry": {
			// Go-yaml counts from the column of the "-" and reads "  x\n".
			input: "- [a]: |2\n    x\n",
			want:  "x\n",
		},
		"literal scalar under an alias key in a sequence entry": {
			input: "- *x : |2\n    x\n",
			want:  "x\n",
		},
		"literal scalar under a tagged empty key in a sequence entry": {
			input: "- !!str : |2\n    x\n",
			want:  "x\n",
		},
		"literal scalar under an empty key in a sequence entry": {
			// Go-yaml counts from the column of the "-" and reads "  x\n".
			input: "- : |2\n    x\n",
			want:  "x\n",
		},
		"folded scalar under an empty key in a sequence entry": {
			input: "- : >2\n    x\n",
			want:  "x\n",
		},
		"literal scalar under an empty key after spaces in a sequence entry": {
			input: "-   : |2\n      x\n",
			want:  "x\n",
		},
		"literal scalar under an empty key in a nested sequence entry": {
			input: "- - : |2\n      x\n",
			want:  "x\n",
		},
		"literal scalar under an empty key in an explicit key": {
			// Go-yaml counts from the column of the "?" and reads "  x\n".
			input: "? : |2\n    x\n",
			want:  "x\n",
		},
		"folded scalar under an empty key in an explicit key": {
			input: "? : >2\n    x\n",
			want:  "x\n",
		},
		"literal scalar under an empty key in an explicit key in a sequence entry": {
			input: "- ? : |2\n      x\n",
			want:  "x\n",
		},
		"literal scalar as the value of an explicit key that ends in an empty block": {
			// Go-yaml counts from the column of the "-" and reads "x\n".
			input: "? - |-\n: |1\n   x\n",
			want:  "  x\n",
		},
		"folded scalar as the value of an explicit key that ends in an empty block with a comment": {
			input: "? a: >- # c\n: >1\n   x\n",
			want:  "  x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)
			require.NotEmpty(t, tks)

			last := tks[len(tks)-1]
			assert.Equal(t, token.StringType, last.Type)
			assert.Equal(t, tc.want, last.Value)
		})
	}
}

// TestTokenize_KeepChompingBlankLine reads the value of a block scalar
// with keep chomping whose last line holds spaces alone and ends the
// input. Such a line is an empty line when it is the only line of the
// block, as the YAML test suite reads "- |+\n   ".
func TestTokenize_KeepChompingBlankLine(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"literal scalar in a sequence entry": {
			input: "- |+\n   ",
			want:  "\n",
		},
		"literal scalar under a key": {
			input: "a: |+\n  ",
			want:  "\n",
		},
		"folded scalar under a key": {
			input: "a: >+\n  ",
			want:  "\n",
		},
		"root literal scalar": {
			input: "|+\n   ",
			want:  "\n",
		},
		"literal scalar with CRLF": {
			input: "a: |+\r\n  ",
			want:  "\n",
		},
		"literal scalar with an indentation indicator": {
			input: "- |+2\n  ",
			want:  "\n",
		},
		"literal scalar with an indentation indicator and a space of content": {
			// Control: the third space passes the indent, so it is text.
			input: "- |+2\n   ",
			want:  " ",
		},
		"literal scalar after an empty line": {
			// Control: only the empty line reads as a line feed.
			input: "a: |+\n\n  ",
			want:  "\n",
		},
		"literal scalar after text": {
			// Control: the line of spaces after the text does not add a
			// line feed.
			input: "a: |+\n  x\n  ",
			want:  "x\n",
		},
		"literal scalar with clip chomping": {
			// Control: clip chomping drops the empty line.
			input: "a: |\n  ",
			want:  "",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)
			require.NotEmpty(t, tks)

			last := tks[len(tks)-1]
			assert.Equal(t, token.StringType, last.Type)
			assert.Equal(t, tc.want, last.Value)
		})
	}
}

// TestTokenize_Values reads the value of the last token of an input whose
// scalar go-yaml's lexer reads with another value.
func TestTokenize_Values(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"crlf inside a double-quoted scalar": {
			// Go-yaml reads the "\r" and the "\n" as two line breaks, so
			// it reads "b\nc".
			input: "a: \"b\r\n  c\"",
			want:  "b c",
		},
		"empty crlf line inside a single-quoted scalar": {
			// Go-yaml reads "b\n\n\nc".
			input: "a: 'b\r\n\r\n  c'",
			want:  "b\nc",
		},
		"tab before a line break inside a single-quoted scalar": {
			// Go-yaml reads "b\t c".
			input: "a: 'b\t\n  c'",
			want:  "b c",
		},
		"tab between spaces before a line break inside a single-quoted scalar": {
			// Go-yaml reads "b \t c".
			input: "a: 'b \t \n  c'",
			want:  "b c",
		},
		"tab before an empty line inside a single-quoted scalar": {
			// Go-yaml reads "b\t\nc".
			input: "a: 'b\t\n\n  c'",
			want:  "b\nc",
		},
		"tab before a crlf inside a single-quoted scalar": {
			// Go-yaml reads "b\t\nc".
			input: "a: 'b\t\r\n  c'",
			want:  "b c",
		},
		"tab alone on the first line of a single-quoted scalar": {
			// Go-yaml reads "\t c".
			input: "a: '\t\n  c'",
			want:  " c",
		},
		"tab inside a line and before the closing quote of a single-quoted scalar": {
			// Control: go-yaml reads the same text.
			input: "a: 'b\tc\n  d\t'",
			want:  "b\tc d\t",
		},
		"space after an escaped quote that opens a line": {
			// Go-yaml drops the space and reads "a 'b".
			input: "v: 'a\n '' b'",
			want:  "a ' b",
		},
		"tab after an escaped quote that opens a line": {
			// Go-yaml drops the tab and reads "a 'b".
			input: "v: 'a\n ''\tb'",
			want:  "a '\tb",
		},
		"spaces after two escaped quotes that open a line": {
			// Go-yaml drops the spaces and reads "a ''b".
			input: "v: 'a\n ''''  b'",
			want:  "a ''  b",
		},
		"space between an escaped quote that opens a line and the closing quote": {
			// Go-yaml drops the space and reads "a '".
			input: "v: 'a\n '' '",
			want:  "a ' ",
		},
		"escaped quote alone on a line": {
			// Go-yaml reads the second line break as an empty line, so it
			// reads "a '\nb".
			input: "v: 'a\n ''\n b'",
			want:  "a ' b",
		},
		"escaped quote alone on a line that ends with crlf": {
			// Go-yaml reads "a\n'\n\nb".
			input: "v: 'a\r\n ''\r\n b'",
			want:  "a ' b",
		},
		"escaped quote alone on a line above an empty line": {
			// Go-yaml reads "a '\n\nb".
			input: "v: 'a\n ''\n\n b'",
			want:  "a '\nb",
		},
		"spaces after an escaped quote on the first line of a scalar": {
			// Control: go-yaml reads the same text.
			input: "v: '''  a\n b'",
			want:  "'  a b",
		},
		"spaces after an escaped double quote that opens a line": {
			// Control: go-yaml reads the same text.
			input: "v: \"a\n \\\"  b\"",
			want:  "a \"  b",
		},
		"tab before a line break inside a double-quoted scalar": {
			// Control: go-yaml reads the same text.
			input: "a: \"b\t\n  c\"",
			want:  "b c",
		},
		"escaped tab before a line break inside a double-quoted scalar": {
			// Control: folding keeps an escaped tab.
			input: "a: \"b\\t\n  c\"",
			want:  "b\t c",
		},
		"escaped space before a line break": {
			// Go-yaml drops the escaped space and reads "a b".
			input: "v: \"a\\ \n b\"",
			want:  "a  b",
		},
		"hex escape of a space before a line break": {
			// Go-yaml reads "a b".
			input: "v: \"a\\x20\n b\"",
			want:  "a  b",
		},
		"utf-16 escape of a space before a line break": {
			// Go-yaml reads "a b".
			input: "v: \"a\\u0020\n b\"",
			want:  "a  b",
		},
		"utf-32 escape of a space before a line break": {
			// Go-yaml reads "a b".
			input: "v: \"a\\U00000020\n b\"",
			want:  "a  b",
		},
		"escaped space before a crlf": {
			// Go-yaml reads "a\nb".
			input: "v: \"a\\ \r\n b\"",
			want:  "a  b",
		},
		"escaped space before an empty line": {
			// Go-yaml reads "a\nb".
			input: "v: \"a\\x20\n\n b\"",
			want:  "a \nb",
		},
		"escaped space before spaces, a tab, and a line break": {
			// Go-yaml reads "a b". Folding drops the blanks of the source.
			input: "v: \"a\\x20 \t \n b\"",
			want:  "a  b",
		},
		"space before an escaped space before a line break": {
			// Go-yaml reads "a b".
			input: "v: \"a \\x20\n b\"",
			want:  "a   b",
		},
		"escaped space alone on a line": {
			// Go-yaml reads "a b".
			input: "v: \"a\n \\x20\n b\"",
			want:  "a   b",
		},
		"escaped space before an escaped line break and an empty line": {
			// Go-yaml reads "a\nb".
			input: "v: \"a\\x20\\\n\n b\"",
			want:  "a \nb",
		},
		"space before an escaped line break and an empty line": {
			// Go-yaml reads "a\nb".
			input: "v: \"a \\\n\n b\"",
			want:  "a \nb",
		},
		"spaces before an escaped line break and two empty lines": {
			// Go-yaml reads "a\n\nb".
			input: "v: \"a  \\\n\n\n b\"",
			want:  "a  \n\nb",
		},
		"space before an escaped crlf and an empty line": {
			// Go-yaml reads "a\n\nb".
			input: "v: \"a \\\r\n\r\n b\"",
			want:  "a \nb",
		},
		"space before an escaped line break and a line of blanks": {
			// Go-yaml reads "a\nb".
			input: "v: \"a \\\n \t \n b\"",
			want:  "a \nb",
		},
		"space before two escaped line breaks and an empty line": {
			// Go-yaml reads "a\nb".
			input: "v: \"a \\\n \\\n\n b\"",
			want:  "a \nb",
		},
		"space of a folded line break before an escaped line break and an empty line": {
			// Go-yaml reads "a\nb".
			input: "v: \"a\n \\\n\n b\"",
			want:  "a \nb",
		},
		"space alone before an escaped line break and an empty line": {
			// Go-yaml reads "\nb".
			input: "v: \" \\\n\n b\"",
			want:  " \nb",
		},
		"space before an escaped line break and an empty line at the end": {
			// Go-yaml reads "a\n".
			input: "v: \"a \\\n\n \"",
			want:  "a \n",
		},
		"space before an escaped line break and text": {
			// Control: go-yaml reads the same text.
			input: "v: \"a \\\n b \n c\"",
			want:  "a b c",
		},
		"space after an escaped backslash before a line break": {
			// Control: go-yaml reads the same text.
			input: "v: \"a\\\\ \n b\"",
			want:  "a\\ b",
		},
		"escaped space on a line that ends in text": {
			// Control: go-yaml reads the same text.
			input: "v: \"a\\x20b \n c\"",
			want:  "a b c",
		},
		"tab inside a plain scalar": {
			// Go-yaml drops the tab and reads "bc".
			input: "a: b\tc",
			want:  "b\tc",
		},
		"tab inside a plain scalar of digits": {
			// Go-yaml drops the tab and reads the integer 12.
			input: "a: 1\t2",
			want:  "1\t2",
		},
		"folded scalar whose last line holds one rune that ends the input": {
			// Go-yaml does not fold the line break above the last rune,
			// so it reads "x\ny".
			input: "a: >\n  x\n  y",
			want:  "x y",
		},
		"folded scalar with an empty line above a last rune that ends the input": {
			// Go-yaml reads "x\n\ny".
			input: "a: >\n  x\n\n  y",
			want:  "x\ny",
		},
		"folded scalar whose last line holds two runes": {
			// Control: go-yaml reads the same text.
			input: "a: >\n  x\n  yz",
			want:  "x yz",
		},
		"space and a tab that open a line of a value of a flow mapping": {
			// Go-yaml keeps the tab and reads "b \tc".
			input: "{a: b\n \tc",
			want:  "b c",
		},
		"spaces that end a line that opens with a dash inside a plain scalar": {
			// Go-yaml keeps the spaces and reads "b -c   dd".
			input: "a: b\n  -c  \n  dd",
			want:  "b -c dd",
		},
		"line with more spaces than the tab line that opens a literal scalar": {
			// Go-yaml takes the indent from the rune after the tab and
			// reads "\tfoo\nbar\n".
			input: "a: |\n  \tfoo\n   bar\n",
			want:  "\tfoo\n bar\n",
		},
		"space that ends the last line under strip chomping": {
			// Go-yaml drops the space and reads "x".
			input: "a: |-\n  x \n",
			want:  "x ",
		},
		"tab that ends the input in a literal scalar": {
			// Go-yaml drops the tab and reads "x".
			input: "a: |\n  x\t",
			want:  "x\t",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)
			require.NotEmpty(t, tks)

			assert.Equal(t, tc.want, tks[len(tks)-1].Value)
		})
	}
}

// TestTokenize_VerbatimTagScaling checks that the bytes that a scan of a
// verbatim tag in a flow collection allocates grow linearly with the number
// of flow indicators in the tag. A copy of the tag at each indicator makes
// the bytes grow with the square of the number. The test reads the
// allocations of the whole process, so it does not run in parallel.
//
//nolint:paralleltest // The test reads the allocations of the whole process.
func TestTokenize_VerbatimTagScaling(t *testing.T) {
	tcs := map[string]struct {
		prefix string
		unit   string
		want   token.Type
	}{
		"commas": {
			prefix: "!<tag:x",
			unit:   ",",
			want:   token.TagType,
		},
		"closing brackets": {
			prefix: "!<tag:x",
			unit:   "]",
			want:   token.TagType,
		},
		"closing brackets after the end of the name": {
			prefix: "!<tag:x>",
			unit:   "y]",
			want:   token.InvalidType,
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // The test reads the allocations of the whole process.
		t.Run(name, func(t *testing.T) {
			allocated := func(count int) uint64 {
				tag := tc.prefix + strings.Repeat(tc.unit, count) + "> "

				var tks token.Tokens

				got := yamltest.AllocatedBytes(func() {
					tks = yamlscan.Tokenize("[" + tag + "b]\n")
				})

				require.Len(t, tks, 4)
				assert.Equal(t, tok{Type: tc.want, Origin: tag}, toks(tks)[1])

				return got
			}

			small, large := allocated(1000), allocated(16000)

			// Sixteen times the indicators take about 16 times the bytes, or
			// up to 50 times when only the scan of the short tag reuses the
			// buffers of an earlier scan. A copy of the tag for each
			// indicator takes more than 200 times the bytes.
			assert.Less(t, large, 100*small, "bytes for 1000 indicators: %d, for 16000: %d", small, large)
		})
	}
}
