package docparse_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/tokens"
)

func TestResult_Documents(t *testing.T) {
	t.Parallel()

	type doc struct {
		// The text of the tokens of the document.
		text string
		span position.Span
		// The index of the root of the document in the Docs of the file,
		// which preamble nodes that fold into documents can shift.
		fileIndex int
		preamble  int
		failure   int
	}

	tcs := map[string]struct {
		input string
		want  []doc
	}{
		"one document": {
			input: "a: 1\n",
			want: []doc{
				{text: "a: 1\n", span: position.NewSpan(0, 2), failure: -1},
			},
		},
		"an empty file": {
			input: "",
			want: []doc{
				{span: position.NewSpan(0, 1), failure: -1},
			},
		},
		"a header after a header": {
			input: stringtest.LinesLF("---", "---", "a: 1"),
			want: []doc{
				{text: "---", span: position.NewSpan(0, 1), preamble: 1, failure: -1},
				{
					text:      stringtest.LinesLF("", "---", "a: 1"),
					span:      position.NewSpan(1, 4),
					fileIndex: 1,
					preamble:  1,
					failure:   -1,
				},
			},
		},
		"a document that did not parse names its failure": {
			input: stringtest.LinesLF("a: 1", "---", "b: ["),
			want: []doc{
				{text: "a: 1\n", span: position.NewSpan(0, 1), failure: -1},
				{text: stringtest.LinesLF("---", "b: ["), span: position.NewSpan(1, 4), fileIndex: 1, preamble: 1},
			},
		},
		"comments above the first header fold into the document below": {
			input: stringtest.LinesLF("# c", "---", "a: 1"),
			want: []doc{
				{
					text:      stringtest.LinesLF("# c", "---", "a: 1"),
					span:      position.NewSpan(0, 4),
					fileIndex: 1,
					preamble:  2,
					failure:   -1,
				},
			},
		},
		"a comment above a header moves to the document below": {
			input: stringtest.LinesLF("a: 1", "# about b", "---", "b: 2"),
			want: []doc{
				{text: "a: 1\n", span: position.NewSpan(0, 1), failure: -1},
				{
					text:      stringtest.LinesLF("# about b", "---", "b: 2"),
					span:      position.NewSpan(1, 5),
					fileIndex: 1,
					preamble:  2,
					failure:   -1,
				},
			},
		},
		// The parser reads each directive as a document of its own, but
		// the splitter puts both of them in the group above the header.
		// The document below the header must hold that group only once.
		"two directives above a header": {
			input: stringtest.LinesLF("%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---", "a: 1"),
			want: []doc{
				{
					text:      stringtest.LinesLF("%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---", "a: 1"),
					span:      position.NewSpan(0, 5),
					fileIndex: 2,
					preamble:  8,
					failure:   -1,
				},
			},
		},
		"three directives above a header": {
			input: stringtest.LinesLF(
				"%TAG !e! tag:e.com,2000:",
				"%TAG !f! tag:f.com,2000:",
				"%TAG !g! tag:g.com,2000:",
				"---",
				"a: 1",
			),
			want: []doc{
				{
					text: stringtest.LinesLF(
						"%TAG !e! tag:e.com,2000:",
						"%TAG !f! tag:f.com,2000:",
						"%TAG !g! tag:g.com,2000:",
						"---",
						"a: 1",
					),
					span:      position.NewSpan(0, 6),
					fileIndex: 3,
					preamble:  13,
					failure:   -1,
				},
			},
		},
		"directives above the header of a later document": {
			input: stringtest.LinesLF(
				"a: 1",
				"...",
				"%YAML 1.2",
				"%TAG !e! tag:e.com,2000:",
				"---",
				"b: 2",
			),
			want: []doc{
				{text: stringtest.JoinLF("a: 1", "..."), span: position.NewSpan(0, 2), failure: -1},
				{
					text:      stringtest.LinesLF("", "%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---", "b: 2"),
					span:      position.NewSpan(2, 7),
					fileIndex: 3,
					preamble:  8,
					failure:   -1,
				},
			},
		},
		"a comment on the line of a marker stays with the document above": {
			input: stringtest.LinesLF("a: 1", "... # end", "b: 2"),
			want: []doc{
				{text: stringtest.LinesLF("a: 1", "... # end"), span: position.NewSpan(0, 2), failure: -1},
				{text: "b: 2\n", span: position.NewSpan(2, 4), fileIndex: 1, failure: -1},
			},
		},
		"a comment below a marker after an empty explicit key": {
			input: "?\n...\n#",
			want: []doc{
				{text: "?\n...\n#", span: position.NewSpan(0, 3), failure: -1},
			},
		},
		"a comment below a marker after an empty implicit key": {
			input: ":\n...\n# c\n",
			want: []doc{
				{text: ":\n...\n# c\n", span: position.NewSpan(0, 4), failure: -1},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			r := docparse.Parse(tks)
			docs := r.Documents(tks, strings.Count(tc.input, "\n")+1)

			require.Len(t, docs, len(tc.want))

			for i, d := range docs {
				want := tc.want[i]

				assert.Equal(t, want.text, yamltest.DumpTokenOrigins(d.Tokens), "text of document %d", i)
				assert.Equal(t, want.span, d.Span, "span of document %d", i)
				assert.Equal(t, want.preamble, d.Preamble, "preamble of document %d", i)
				assert.Equal(t, want.failure, d.Failure, "failure of document %d", i)
				assert.Same(t, r.File.Docs[want.fileIndex], d.Root, "root of document %d", i)
				assert.Len(t, d.Positioned, len(d.Tokens), "every token of document %d has a position", i)
			}
		})
	}
}
