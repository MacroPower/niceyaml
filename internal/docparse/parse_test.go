package docparse_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/tokens"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of each document node of the file.
		want []string
		// The comment of the body of the first document.
		comment string
		// The comment of the first document node.
		docComment string
		failures   int
	}{
		"one document": {
			input: "a: 1\n",
			want:  []string{"a: 1"},
		},
		"a header after a header starts a document": {
			input: stringtest.LinesLF("---", "---", "a: 1"),
			want:  []string{"---", stringtest.JoinLF("---", "a: 1")},
		},
		"a run the parser rejects keeps its place": {
			input:    stringtest.LinesLF("a: [", "---", "b: 1"),
			want:     []string{"", stringtest.JoinLF("---", "b: 1")},
			failures: 1,
		},
		"a run cut by a tab after a tab in a double-quoted scalar keeps the next document": {
			input:    "a: \"x\ty\n\t\n---\nb: 1\n",
			want:     []string{"", stringtest.JoinLF("---", "b: 1")},
			failures: 1,
		},
		"a tab before a '-' on the line after a tag is refused": {
			input:    "!t\n\t- a\n",
			want:     []string{""},
			failures: 1,
		},
		"a tab before a '-' on the line after a comment that ends with a CRLF is refused": {
			input:    "# c\r\n\t- a\r\n",
			want:     []string{""},
			failures: 1,
		},
		"a tab before a key on the line after a comment that ends with a CRLF is refused": {
			input:    "# c\r\n\ta: 1\r\n",
			want:     []string{""},
			failures: 1,
		},
		"a tab before a key on the line after an invalid block scalar header keeps the next document": {
			input:    "|x\n\ta: |\n---\nc: 1\n",
			want:     []string{"", stringtest.JoinLF("---", "c: 1")},
			failures: 1,
		},
		"a tab before a key with an empty block scalar keeps the next document": {
			input:    "\ta: |\n---\nc: 1\n",
			want:     []string{"", stringtest.JoinLF("---", "c: 1")},
			failures: 1,
		},
		"a header on the first line of a block scalar starts a document": {
			input: "--- |\n---\nc\n",
			want:  []string{"---\n|\n", stringtest.JoinLF("---", "c")},
		},
		"a stream of markers holds one document": {
			input: stringtest.LinesLF("...", "..."),
			want:  []string{"..."},
		},
		"an empty file holds one document": {
			input: "",
			want:  []string{""},
		},
		"a comment below a scalar root stays": {
			input:      stringtest.LinesLF("a", "# c"),
			want:       []string{"a"},
			docComment: "# c",
		},
		"a comment between a directive and its header stays": {
			input:   stringtest.LinesLF("%YAML 1.2", "# c", "---", "a: 1"),
			want:    []string{"%YAML 1.2", stringtest.JoinLF("---", "a: 1")},
			comment: "# c",
		},
		"a comment below a '&' without a name in a directive stays": {
			input:   stringtest.LinesLF("%FOO &", "# c", "---", "a: 1"),
			want:    []string{"%FOO &", stringtest.JoinLF("---", "a: 1")},
			comment: "# c",
		},
		"a comment before a ',' of a flow sequence stays": {
			input: stringtest.LinesLF("a: [1", "# c", " , 2]"),
			want:  []string{"a: [1, 2 # c]"},
		},
		// The comment is the foot comment of the mapping, which the
		// printed text does not show.
		"a comment before the '}' of a flow mapping stays": {
			input: stringtest.LinesLF("{a: 1", "# c", "}"),
			want:  []string{"{a: 1}"},
		},
		"a comment where a flow mapping expects a key stays": {
			input: stringtest.LinesLF("a: {b: 1,", "# c", "  d: 2}"),
			want:  []string{stringtest.JoinLF("a: {b: 1, # c", "  d: 2}")},
		},
		"a comment between the entries of a flow sequence stays": {
			input: stringtest.LinesLF("a: [1,", "# c", "  2]"),
			want:  []string{"a: [1, 2 # c]"},
		},
		"a comment after a '?' stays": {
			input: stringtest.LinesLF("? ", "# c", "  a", ": 1"),
			want:  []string{"? a # c: 1"},
		},
		"a comment before the ':' of an explicit key stays": {
			input: stringtest.LinesLF("? a", "# c", ": 1"),
			want:  []string{"? a: 1 # c"},
		},
		"a comment before the ':' of a nested explicit key stays": {
			input: stringtest.LinesLF("m:", "  ? a", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("m:", "  ? a: 1 # c")},
		},
		"a comment before the ':' of an explicit key that holds a flow mapping stays": {
			input: stringtest.LinesLF("? {a: b}", "# c", ": 1"),
			want:  []string{"? {a: b}: 1 # c"},
		},
		"a comment before the ':' of an explicit key that holds a pair stays": {
			input: stringtest.LinesLF("? - a: b", "# c", ": 1"),
			want:  []string{"?   - a: b: 1 # c"},
		},
		"a comment before the ':' of an explicit key stays above a value with a line comment": {
			input: stringtest.LinesLF("? a", "# c", ": 1 # v"),
			want:  []string{stringtest.JoinLF("? a: 1 # c", "# v")},
		},
		"a comment before the ':' of an explicit key stays above a flow sequence with a line comment": {
			input: stringtest.LinesLF("? a", "# c", ": [1,", "  2] # v"),
			want:  []string{stringtest.JoinLF("? a: [1, 2] # c", "# v")},
		},
		// The printer writes only the first of the two comments of a block
		// scalar.
		"a comment before the ':' of an explicit key stays above a block scalar with a line comment": {
			input: stringtest.LinesLF("? a", "# c", ": | # v", "  b"),
			want:  []string{stringtest.JoinLF("? a: | # c", "  b")},
		},
		"a comment before the ':' of an explicit key stays above a value below a line comment": {
			input: stringtest.LinesLF("? a", "# c", ": # v", "  1"),
			want:  []string{"? a: 1 # c"},
		},
		"a comment before the ':' of an empty key stays": {
			input: stringtest.LinesLF("a: b", "# c", ": 1"),
			want:  []string{stringtest.JoinLF("a: b", "# c", ": 1")},
		},
		"a comment before the ':' of an empty key after a flow mapping stays": {
			input: stringtest.LinesLF("a: {b: c}", "# c", ": 1"),
			want:  []string{stringtest.JoinLF("a: {b: c}", "# c", ": 1")},
		},
		"a comment before the ':' of an empty key in an explicit key stays": {
			input: stringtest.LinesLF("?", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("?   # c", "  : 1:")},
		},
		"a comment before the ':' of an empty key below the anchor of an explicit key stays": {
			input: stringtest.LinesLF("? &x", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("? &x", "  # c", "  : 1:")},
		},
		"a comment before the ':' of an empty key below the tag and the anchor of an explicit key stays": {
			input: stringtest.LinesLF("? !t &x", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("? !t &x", "  # c", "  : 1:")},
		},
		"a comment below an anchor after a ':' stays before a ':' further right": {
			input: stringtest.LinesLF("- : &y", "# c", "    : 1"),
			want:  []string{stringtest.JoinLF("- : &y", "    # c", "    : 1")},
		},
		"a comment below a tagged anchor after a ':' stays before a ':' further right": {
			input: stringtest.LinesLF("a: !t &x", "# c", "  : 1"),
			want:  []string{stringtest.JoinLF("a: !t &x", "  # c", "  : 1")},
		},
		"a comment before the ':' of an empty key after a header stays": {
			input: stringtest.LinesLF("---", "# c", ": 1"),
			want:  []string{stringtest.JoinLF("---", "# c", ": 1")},
		},
		"a tagged key above its ':' fails past a comment": {
			input:    stringtest.LinesLF("x: 1", "!t a", "# c", ": 1"),
			want:     []string{""},
			failures: 1,
		},
		"a node after a nested '-' above its ':' fails past a comment": {
			input:    stringtest.LinesLF("- - \"q\"", "    # c", "    : 1"),
			want:     []string{""},
			failures: 1,
		},
		"a comment before a ':' in a flow mapping stays": {
			input: stringtest.LinesLF("{? a", "# c", ": 1}"),
			want:  []string{"{? a: 1 # c}"},
		},
		"a comment left of the key of an anchor above its value stays": {
			input: stringtest.LinesLF("m:", "  a: &x", "# c", "    1"),
			want:  []string{stringtest.JoinLF("m:", "  a: &x 1 # c")},
		},
		"a comment left of the key of an anchor above its sequence stays": {
			input: stringtest.LinesLF("m:", "  a: &x", "# c", "  - 1"),
			want:  []string{stringtest.JoinLF("m:", "  a: &x", "  # c", "  - 1")},
		},
		"a comment at the key of an anchor above its value stays": {
			input: stringtest.LinesLF("a: &x", "# c", "  1"),
			want:  []string{"a: &x 1 # c"},
		},
		"a comment left of the key of an anchor above the next key stays": {
			input: stringtest.LinesLF("m:", "  a: &x", "# c", "  b: 1"),
			want:  []string{stringtest.JoinLF("m:", "  a: &x", "  # c", "  b: 1")},
		},
		"a comment above a key left of the key of an anchor stays": {
			input: stringtest.LinesLF("m:", "  a: &x", "  # c", "b: 1"),
			want:  []string{stringtest.JoinLF("m:", "  a: &x", "  # c", "b: 1")},
		},
		"a comment between an anchor and the next key stays": {
			input: stringtest.LinesLF("a: &x", "# c", "b: 1"),
			want:  []string{stringtest.JoinLF("a: &x", "# c", "b: 1")},
		},
		"a comment on the line of an anchor stays as the one below stays": {
			input: stringtest.LinesLF("a: &x # c", "# d", "b: 1"),
			want:  []string{stringtest.JoinLF("a: &x # c", "# d", "b: 1")},
		},
		"a comment between an anchor in an entry and the next key stays": {
			input: stringtest.LinesLF("- a: &x", "  # c", "  b: 1"),
			want:  []string{stringtest.JoinLF("- a: &x", "  # c", "  b: 1")},
		},
		"a comment between an anchor and the next '?' key stays": {
			input: stringtest.LinesLF("a: &x", "# c", "? b", ": 1"),
			want:  []string{stringtest.JoinLF("a: &x", "# c", "? b: 1")},
		},
		"a flow value at the key of an anchor below a comment fails the run": {
			input:    stringtest.LinesLF("a: &x", "# c", "[1]"),
			want:     []string{""},
			failures: 1,
		},
		"a scalar at the key of an anchor below a comment fails the run": {
			input:    stringtest.LinesLF("a: &x", "# c", "b"),
			want:     []string{""},
			failures: 1,
		},
		"a comment between an anchor and the next '-' stays": {
			input: stringtest.LinesLF("- &x", "# c", "- 1"),
			want:  []string{stringtest.JoinLF("- &x", "# c", "- 1")},
		},
		// The anchor holds a null, and YAML refuses the scalar after the
		// sequence.
		"a scalar at the '-' of an anchor below a comment fails the run": {
			input:    stringtest.LinesLF("- &x", "# c", "a"),
			want:     []string{""},
			failures: 1,
		},
		"a '&' without a name above a comment fails the run": {
			input:    stringtest.LinesLF("a: &", "# c", "b: 1"),
			want:     []string{""},
			failures: 1,
		},
		"a comment below an anchor at the root stays": {
			input: stringtest.LinesLF("&x", "# c", "a: 1"),
			want:  []string{stringtest.JoinLF("&x", "# c", "a: 1")},
		},
		"a comment below an anchor after a tag stays": {
			input: stringtest.LinesLF("a: !t &x", "# c", "  b"),
			want:  []string{"a: !t &x b # c"},
		},
		"a comment between a tag and its ':' stays": {
			input: stringtest.LinesLF("!t", "# c", ": 1"),
			want:  []string{stringtest.JoinLF("!t", "# c", ": 1")},
		},
		"a comment between an anchor and its ':' stays": {
			input: stringtest.LinesLF("&x", "# c", ": 1"),
			want:  []string{stringtest.JoinLF("&x", "# c", ": 1")},
		},
		"a comment between a nested anchor and its ':' stays": {
			input: stringtest.LinesLF("a:", "  &x", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("a: &x", "  # c", "  : 1")},
		},
		"a comment between an anchor in an entry and its ':' stays": {
			input: stringtest.LinesLF("- &x", "  # c", "  : 1"),
			want:  []string{stringtest.JoinLF("- &x", "    # c", "    : 1")},
		},
		"a comment between the anchor of an explicit key and its ':' stays": {
			input: stringtest.LinesLF("? &x", "# c", ": 1"),
			want:  []string{"? &x: 1 # c"},
		},
		"a comment between an anchor below a '?' and its ':' stays": {
			input: stringtest.LinesLF("?", "  &x", "# c", ": 1 # l"),
			want:  []string{stringtest.JoinLF("? &x: 1 # c", "# l")},
		},
		"a comment between an anchor in a flow mapping and its ':' stays": {
			input: stringtest.LinesLF("{&x", "# c", ": 1}"),
			want:  []string{"{&x: 1 # c}"},
		},
		// The anchor holds a null, so the next ":" repeats the empty key.
		"a comment between the anchor of an empty key's value and the next ':' fails the run": {
			input:    stringtest.LinesLF(": &y", "# d", ": 1"),
			want:     []string{""},
			failures: 1,
		},
		"a comment left of the root that closes the document of an anchor stays": {
			input: stringtest.LinesLF("  a: &x", "# c", "---", "b: 1"),
			want:  []string{"  a: &x\n  # c", stringtest.JoinLF("---", "b: 1")},
		},
		// The parser gives the anchor a null and keeps the comment as the
		// foot comment at $.a.
		"a comment left of the root below an anchor on a line of its own stays": {
			input: stringtest.LinesLF("  a:", "    &x", "# c", "---", "b: 1"),
			want:  []string{"  a: &x\n  # c", stringtest.JoinLF("---", "b: 1")},
		},
		// The printer writes a flow collection value of a block explicit
		// key after the ":", as it writes a scalar.
		"a flow sequence value of an explicit key in a block sequence prints after the ':'": {
			input: stringtest.LinesLF("- ? b", "  : [1]"),
			want:  []string{"- ? b: [1]"},
		},
		"a flow mapping value below the ':' of an explicit key prints after the ':'": {
			input: stringtest.LinesLF("? b", ":", "  {a: 1}"),
			want:  []string{"? b: {a: 1}"},
		},
		// On the line of the ":", the comment of the key turns the value
		// into comment text.
		"a flow value of an explicit key that ends in a comment prints below the ':'": {
			input: stringtest.LinesLF("- ? b # c", "  : [1]"),
			want:  []string{stringtest.JoinLF("- ? b # c:", "    [1]")},
		},
		// The printer keeps the comment after the ":" only with the value
		// on a line of its own.
		"a flow value right of the key below a comment after the ':' prints below the ':'": {
			input: stringtest.LinesLF("? b", ": # c", "    [1]"),
			want:  []string{stringtest.JoinLF("? b: # c", "    [1]")},
		},
		"a flow value of an explicit key inside the node of an explicit key prints below the ':'": {
			input: stringtest.LinesLF("? ? b", "  : [1]", ": [2]"),
			want:  []string{stringtest.JoinLF("?   ? b:", "    [1]: [2]")},
		},
		"the empty lines at the end of a block scalar with the keep indicator print": {
			input: stringtest.LinesLF("a: |+", "  x", "", ""),
			want:  []string{stringtest.JoinLF("a: |+", "  x", "  ", "  ")},
		},
		"the last empty line of a block scalar with the keep indicator prints as the blank line before a key": {
			input: stringtest.LinesLF("a: |+", "  x", "", "", "b: 1"),
			want:  []string{stringtest.JoinLF("a: |+", "  x", "  ", "", "b: 1")},
		},
		// A space at the start of an empty line of this scalar makes a line
		// of content, so the printer drops the empty lines.
		"the empty lines at the end of a block scalar without indentation do not print": {
			input: stringtest.LinesLF("--- |+", "x", "", ""),
			want:  []string{stringtest.JoinLF("---", "|+", "x")},
		},
		"a block scalar with the keep indicator that ends in a line of spaces prints without a blank line before a key": {
			input: stringtest.LinesLF("a: |+", "  x", "   ", "b: 1"),
			want:  []string{stringtest.JoinLF("a: |+", "  x", "   ", "b: 1")},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			got := make([]string, len(r.File.Docs))
			for i, doc := range r.File.Docs {
				got[i] = doc.String()
			}

			assert.Equal(t, tc.want, got)
			assert.Len(t, r.Failures, tc.failures)

			var comment string

			if len(r.File.Docs) > 0 && r.File.Docs[0].Body != nil {
				if cm := r.File.Docs[0].Body.GetComment(); cm != nil {
					comment = cm.String()
				}
			}

			assert.Equal(t, tc.comment, comment)

			var docComment string

			if len(r.File.Docs) > 0 && r.File.Docs[0].Comment != nil {
				docComment = r.File.Docs[0].Comment.String()
			}

			assert.Equal(t, tc.docComment, docComment)

			for _, f := range r.Failures {
				require.Error(t, f.Err)
				assert.Nil(t, f.Panic)
				assert.NotEmpty(t, f.Run)
			}
		})
	}
}

func TestParse_ColonBelowRootNode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"a scalar after a header": {
			input: stringtest.LinesLF("--- a", "# c", ": 1"),
		},
		"an indented scalar": {
			input: stringtest.LinesLF("  a", "# c", ": 1"),
		},
		"a flow sequence": {
			input: stringtest.LinesLF("[a]", "# c", ": 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, "value is not allowed in this context", syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, position.New(2, 0), position.NewFromToken(syntaxErr.Token))
		})
	}
}

// The parser refuses an implicit key above its ":", and the comments
// between the two do not change the error.
func TestParse_ColonBelowKey(t *testing.T) {
	t.Parallel()

	const keyMsg = "unexpected key name"

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at.
		at  position.Position
		msg string
	}{
		"a plain key": {
			input: stringtest.LinesLF("a", "# c", ":"),
			at:    position.New(0, 0),
			msg:   keyMsg,
		},
		"a quoted key": {
			input: stringtest.LinesLF("\"a\"", "# c", ": 1"),
			at:    position.New(0, 0),
			msg:   keyMsg,
		},
		"a tagged key": {
			input: stringtest.LinesLF("x: 1", "!t a", "# c", ": 1"),
			at:    position.New(1, 0),
			msg:   keyMsg,
		},
		"an anchored key": {
			input: stringtest.LinesLF("x: 1", "&a b", "# c", ": 1"),
			at:    position.New(1, 0),
			msg:   keyMsg,
		},
		"an alias key": {
			input: stringtest.LinesLF("x: &x 1", "*x", "# c", ": 1"),
			at:    position.New(1, 0),
			msg:   keyMsg,
		},
		"a tagged key after a '-'": {
			input: stringtest.LinesLF("- !t a", "  # c", "  : 1"),
			at:    position.New(0, 2),
			msg:   keyMsg,
		},
		"a quoted key after a nested '-'": {
			input: stringtest.LinesLF("- - \"q\"", "    # c", "    : 1"),
			at:    position.New(0, 4),
			msg:   keyMsg,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_TagSequence(t *testing.T) {
	t.Parallel()

	const tagMsg = "sequence entries are not allowed after tag on the same line"

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// The message of the failure, when the text does not parse.
		msg string
	}{
		"after a tag on a value": {
			input: stringtest.LinesLF("a: !t - 1", "b: 1"),
			at:    new(position.New(0, 6)),
			msg:   tagMsg,
		},
		"after a tab after a tag": {
			input: stringtest.LinesLF("a: !t\t- 1", "b: 1"),
			at:    new(position.New(0, 6)),
			msg:   tagMsg,
		},
		"after a tag on an entry": {
			input: "- !t - 1\n",
			at:    new(position.New(0, 5)),
			msg:   tagMsg,
		},
		"after a tag at the root": {
			input: "!t - 1\n",
			at:    new(position.New(0, 3)),
			msg:   tagMsg,
		},
		"after a tag after an anchor": {
			input: "a: &x !t - 1\n",
			at:    new(position.New(0, 9)),
			msg:   tagMsg,
		},
		"after a scalar tag": {
			input: "a: !!str - 1\n",
			at:    new(position.New(0, 9)),
			msg:   tagMsg,
		},
		"after a tag in a flow sequence": {
			input: "[!t - 1]\n",
			at:    new(position.New(0, 4)),
			msg:   tagMsg,
		},
		// The run fails with its first invalid token, even after a token
		// that the parser refuses.
		"after an anchor above a tag": {
			input: stringtest.LinesLF("a: &x - 1", "b: !t - 1"),
			at:    new(position.New(0, 6)),
			msg:   "sequence entries are not allowed after anchor on the same line",
		},
		"in a block mapping above a tag": {
			input: stringtest.LinesLF("a: - 1", "b: !t - 1"),
			at:    new(position.New(1, 6)),
			msg:   tagMsg,
		},
		// The line of the tag does not pass the indent of the key of the
		// flow sequence.
		"in an open flow sequence above a tag": {
			input: stringtest.LinesLF("a: [1", "b: !t - 1"),
			at:    new(position.New(1, 0)),
			msg:   docparse.FlowIndentMessage,
		},
		"after a tag above an anchor": {
			input: stringtest.LinesLF("a: !t - 1", "b: &x - 1"),
			at:    new(position.New(0, 6)),
			msg:   tagMsg,
		},
		"after a tag above an open flow sequence": {
			input: stringtest.LinesLF("a: !t - 1", "b: [1"),
			at:    new(position.New(0, 6)),
			msg:   tagMsg,
		},
		"on the line below a tag": {
			input: stringtest.LinesLF("a: !t", "  - 1"),
		},
		"in the column of the key below a tag": {
			input: stringtest.LinesLF("a: !t", "- 1"),
		},
		"below a comment after a tag": {
			input: stringtest.LinesLF("a: !t # c", "  - 1"),
		},
		"a negative number after a tag": {
			input: "a: !t -1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_VerbatimTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// The message of the failure, when the text does not parse.
		msg string
	}{
		"without its closing bracket": {
			input: "a: !<a b\n",
			at:    new(position.New(0, 3)),
			msg:   docparse.InvalidVerbatimTagMessage + ` "!<a"`,
		},
		"with text after its closing bracket": {
			input: "a: !<a>x b\n",
			at:    new(position.New(0, 3)),
			msg:   docparse.InvalidVerbatimTagMessage + ` "!<a>x"`,
		},
		"with a URI": {
			input: "a: !<tag:a> b\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_FlowSequence(t *testing.T) {
	t.Parallel()

	const (
		flowMsg   = "sequence entries are not allowed in a flow collection"
		anchorMsg = "sequence entries are not allowed after anchor on the same line"
		tagMsg    = "sequence entries are not allowed after tag on the same line"
		indMsg    = "a plain scalar cannot start with a \"-\" before a flow indicator"
		indentMsg = "a line of a flow collection must be indented past the block node that holds it"
		scalarMsg = "a plain scalar in a flow collection cannot hold a flow indicator"
	)

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// The message of the failure, when the text does not parse.
		msg string
	}{
		"in a flow sequence": {
			input: "[- 1]\n",
			at:    new(position.New(0, 1)),
			msg:   flowMsg,
		},
		"in a flow mapping": {
			input: "{a: - 1}\n",
			at:    new(position.New(0, 4)),
			msg:   flowMsg,
		},
		"after an entry of a flow sequence": {
			input: "[a, - b]\n",
			at:    new(position.New(0, 4)),
			msg:   flowMsg,
		},
		"after a tab": {
			input: "[-\t1]\n",
			at:    new(position.New(0, 1)),
			msg:   flowMsg,
		},
		"after a tab before it": {
			input: "[\t- a]\n",
			at:    new(position.New(0, 2)),
			msg:   flowMsg,
		},
		"after a tab on the line below an entry": {
			input: stringtest.LinesLF("[a,", "\t- b]"),
			at:    new(position.New(1, 1)),
			msg:   flowMsg,
		},
		"on a line below the start of a flow sequence": {
			input: stringtest.LinesLF("[", "- 1]"),
			at:    new(position.New(1, 0)),
			msg:   flowMsg,
		},
		"before a nested flow sequence": {
			input: "[- [1]]\n",
			at:    new(position.New(0, 1)),
			msg:   flowMsg,
		},
		"after a nested flow sequence": {
			input: "{a: [1], b: - 2}\n",
			at:    new(position.New(0, 12)),
			msg:   flowMsg,
		},
		"in a flow sequence in a block sequence": {
			input: "- [- 1]\n",
			at:    new(position.New(0, 3)),
			msg:   flowMsg,
		},
		"in a flow sequence on a value": {
			input: stringtest.LinesLF("a: 1", "b: [- 1]"),
			at:    new(position.New(1, 4)),
			msg:   flowMsg,
		},
		"after a key of a flow sequence": {
			input: "[a: - 1]\n",
			at:    new(position.New(0, 4)),
			msg:   flowMsg,
		},
		// A "-" right after an anchor or a tag on its line keeps the
		// message of the anchor or the tag.
		"after an anchor in a flow sequence": {
			input: "[&x - 1]\n",
			at:    new(position.New(0, 4)),
			msg:   anchorMsg,
		},
		"after an anchor in a flow mapping": {
			input: "{a: &x - 1}\n",
			at:    new(position.New(0, 7)),
			msg:   anchorMsg,
		},
		"after an anchor after a tag in a flow sequence": {
			input: "[!t &x - 1]\n",
			at:    new(position.New(0, 7)),
			msg:   anchorMsg,
		},
		"after a tag after an anchor in a flow sequence": {
			input: "[&x !t - 1]\n",
			at:    new(position.New(0, 7)),
			msg:   tagMsg,
		},
		"on the line below an anchor in a flow sequence": {
			input: stringtest.LinesLF("[&x", "- 1]"),
			at:    new(position.New(1, 0)),
			msg:   flowMsg,
		},
		// The run fails with its first invalid token.
		"after an anchor above a flow sequence": {
			input: stringtest.LinesLF("a: &x - 1", "b: [- 1]"),
			at:    new(position.New(0, 6)),
			msg:   anchorMsg,
		},
		"in a flow sequence above an anchor": {
			input: stringtest.LinesLF("a: [- 1]", "b: &x - 1"),
			at:    new(position.New(0, 4)),
			msg:   flowMsg,
		},
		// The parser refuses the repeated key, but the tokenizer refuses
		// the "-" after it, and the run fails with that invalid token.
		"after a repeated flow collection key": {
			input: "{[a]: 1, [a]: 2, b: [- c]}\n",
			at:    new(position.New(0, 21)),
			msg:   flowMsg,
		},
		"after a repeated flow collection key in a flow sequence": {
			input: "[{[a]: 1, [a]: 2}, - c]\n",
			at:    new(position.New(0, 19)),
			msg:   flowMsg,
		},
		// The parser refuses the block mapping after the flow sequence
		// ends.
		"in a block mapping after a flow sequence": {
			input: stringtest.LinesLF("a: [1, [2]]", "b: - 3"),
			at:    new(position.New(1, 3)),
			msg:   "block sequence entries are not allowed in this context",
		},
		// YAML folds a line that starts with a "-" into the plain scalar
		// on the line above, and so does the tokenizer.
		"on the line below a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " - c}"),
		},
		"on the line below a value of a flow sequence": {
			input: stringtest.LinesLF("[a: b", " - c]"),
		},
		"on the line below an explicit key of a flow mapping": {
			input: stringtest.LinesLF("{? a", " - b}"),
		},
		"on the line below an explicit key after an entry of a flow mapping": {
			input: stringtest.LinesLF("{a: b, ? c", " - d}"),
		},
		"on the line below an explicit key of a flow sequence": {
			input: stringtest.LinesLF("[? a", " - b]"),
		},
		// The tokenizer refuses a line that does not pass the indent of
		// the block node of the collection.
		"at the indent of the key of a flow sequence": {
			input: stringtest.LinesLF("key: [a", "- c]"),
			at:    new(position.New(1, 0)),
			msg:   indentMsg,
		},
		// The tokenizer cuts the "-" out of the scalar at a line that
		// holds a key, and it refuses the "-".
		"on a key line below a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " - c: d}"),
			at:    new(position.New(1, 1)),
			msg:   flowMsg,
		},
		// The parser reads the "-" after an explicit key as the value of
		// the key, so the run fails at the "-".
		"at the indent of the key of a flow mapping after an explicit key": {
			input: stringtest.LinesLF("key: {? a", "- b}"),
			at:    new(position.New(1, 0)),
			msg:   indentMsg,
		},
		"before a flow indicator at the indent of the key of a flow mapping": {
			input: stringtest.LinesLF("key: {? a", "-}"),
			at:    new(position.New(1, 0)),
			msg:   indentMsg,
		},
		"at the indent of the entry of a flow sequence after an explicit key": {
			input: stringtest.LinesLF("- [", " ? 1", "-]"),
			at:    new(position.New(2, 0)),
			msg:   indentMsg,
		},
		// A comment ends the plain scalar.
		"on the line below a comment in a flow mapping": {
			input: stringtest.LinesLF("{a: b # c", " - d}"),
			at:    new(position.New(1, 1)),
			msg:   flowMsg,
		},
		"on the line below an alias in a flow sequence": {
			input: stringtest.LinesLF("[*x", " - 1]"),
			at:    new(position.New(1, 1)),
			msg:   flowMsg,
		},
		// The lexer reads a "-" right before a flow indicator as a plain
		// scalar, which YAML refuses.
		"before the end of a flow sequence": {
			input: "[-]\n",
			at:    new(position.New(0, 1)),
			msg:   indMsg,
		},
		"before an entry of a flow sequence": {
			input: "[-, 1]\n",
			at:    new(position.New(0, 1)),
			msg:   indMsg,
		},
		"after an entry of a flow sequence before its end": {
			input: "[a, -]\n",
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		"before the end of a flow mapping": {
			input: "{a: -}\n",
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		"before an entry of a flow mapping": {
			input: "{a: -, b: 1}\n",
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		"as a key before the end of a flow mapping": {
			input: "{-}\n",
			at:    new(position.New(0, 1)),
			msg:   indMsg,
		},
		"before the end of a nested flow sequence": {
			input: "[[-]]\n",
			at:    new(position.New(0, 2)),
			msg:   indMsg,
		},
		"on a line below the start of a flow sequence before its end": {
			input: stringtest.LinesLF("[a,", "-]"),
			at:    new(position.New(1, 0)),
			msg:   indMsg,
		},
		"before a flow indicator after a tag": {
			input: "[!t -]\n",
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		"before a flow indicator after an anchor": {
			input: "[&x -]\n",
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		"before the start of a nested flow sequence": {
			input: "[-[]]\n",
			at:    new(position.New(0, 1)),
			msg:   indMsg,
		},
		"before a flow indicator above a sequence entry": {
			input: stringtest.LinesLF("a: [-]", "b: [- 1]"),
			at:    new(position.New(0, 4)),
			msg:   indMsg,
		},
		// YAML folds the "-" into the plain scalar on the line above, and
		// so does the tokenizer.
		"before a flow indicator on the line below a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " -}"),
		},
		"before a flow indicator on the line below an explicit key": {
			input: stringtest.LinesLF("{? a", " -}"),
		},
		// The lexer ends a plain scalar at a "}" only inside a flow
		// mapping, and at a "]" only inside a flow sequence. YAML ends it
		// at each flow indicator inside a flow collection.
		"brace in a plain scalar of a flow sequence": {
			input: "[a}]\n",
			at:    new(position.New(0, 1)),
			msg:   scalarMsg,
		},
		"brace inside a plain scalar of a flow sequence": {
			input: "[a, b}c]\n",
			at:    new(position.New(0, 4)),
			msg:   scalarMsg,
		},
		"dash before a brace in a flow sequence": {
			input: "[-}]\n",
			at:    new(position.New(0, 1)),
			msg:   scalarMsg,
		},
		"brace in a key of a flow sequence": {
			input: "[a}: b]\n",
			at:    new(position.New(0, 1)),
			msg:   scalarMsg,
		},
		"brace in a plain scalar of a nested flow sequence": {
			input: "[[a}]]\n",
			at:    new(position.New(0, 2)),
			msg:   scalarMsg,
		},
		"brace on the second line of a plain scalar of a flow sequence": {
			input: stringtest.LinesLF("[a", "}]"),
			at:    new(position.New(0, 1)),
			msg:   scalarMsg,
		},
		"brace in a plain scalar after a tag": {
			input: "[!t a}]\n",
			at:    new(position.New(0, 4)),
			msg:   scalarMsg,
		},
		"bracket in a value of a flow mapping": {
			input: "{a: b]}\n",
			at:    new(position.New(0, 4)),
			msg:   scalarMsg,
		},
		"bracket in a key of a flow mapping": {
			input: "{a]: 1}\n",
			at:    new(position.New(0, 1)),
			msg:   scalarMsg,
		},
		"brace in a plain scalar above a sequence entry": {
			input: stringtest.LinesLF("a: [b}]", "c: [- 1]"),
			at:    new(position.New(0, 4)),
			msg:   scalarMsg,
		},
		// The lexer reads the second "}" as a plain scalar, and the
		// tokenizer refuses it.
		"brace after the end of a flow mapping": {
			input: "[{a: b}}]\n",
			at:    new(position.New(0, 7)),
			msg:   scalarMsg,
		},
		// The parser refuses the "[" after the first scalar, but the
		// tokenizer refuses the scalar after it, and the run fails with
		// that invalid token.
		"brace in a plain scalar after a refused token": {
			input: "[a[b, c}]]\n",
			at:    new(position.New(0, 6)),
			msg:   scalarMsg,
		},
		"brace in a quoted scalar of a flow sequence": {
			input: "[\"a}\", 'b]']\n",
		},
		"brace in a plain scalar of a block mapping": {
			input: stringtest.LinesLF("a: b}", "c]: d"),
		},
		"a negative number": {
			input: "[-1]\n",
		},
		"a plain scalar of two dashes": {
			input: "[--]\n",
		},
		"a key of a dash in a flow sequence": {
			input: "[-: 1]\n",
		},
		"an alias of the anchor named dash": {
			input: "[*-]\n",
		},
		// The "-" names the anchor, which holds a null.
		"an anchor named dash before a flow indicator": {
			input: "[&-, 1]\n",
		},
		"a quoted dash before a flow indicator": {
			input: "[\"-\", '-']\n",
		},
		"a plain scalar with a dash inside": {
			input: "[a -b]\n",
		},
		"a key of a dash": {
			input: "{-: 1}\n",
		},
		"a quoted dash": {
			input: "[\"- 1\"]\n",
		},
		"a block sequence below a flow sequence": {
			input: stringtest.LinesLF("a: [b]", "c:", "  - 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_AnchorName(t *testing.T) {
	t.Parallel()

	const nameMsg = "the name of an anchor or an alias cannot hold a flow indicator"

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// The message of the failure, when the text does not parse.
		msg string
	}{
		// The lexer ends the name of an anchor or an alias at a "}" only
		// inside a flow mapping, and at a "]" only inside a flow sequence.
		"brace in an anchor of a flow sequence": {
			input: "[&x} 1, *x}]\n",
			at:    new(position.New(0, 1)),
			msg:   nameMsg,
		},
		"brace in an alias of a flow sequence": {
			input: "[&x 1, *x}]\n",
			at:    new(position.New(0, 7)),
			msg:   nameMsg,
		},
		"bracket in an anchor of a flow mapping": {
			input: "{a: &x] 1, b: *x]}\n",
			at:    new(position.New(0, 4)),
			msg:   nameMsg,
		},
		"brace in an anchor of a nested flow sequence": {
			input: "a: [[&x} 1]]\n",
			at:    new(position.New(0, 5)),
			msg:   nameMsg,
		},
		// The parser refuses the "]" after the name, but the error of the
		// name binds before it.
		"brace in an anchor before the end of a flow sequence": {
			input: "[&x}]\n",
			at:    new(position.New(0, 1)),
			msg:   nameMsg,
		},
		// Outside a flow collection, the lexer reads each flow indicator
		// into the name.
		"comma in an anchor of a block mapping": {
			input: "a: &x, 1\n",
			at:    new(position.New(0, 3)),
			msg:   nameMsg,
		},
		"bracket in an anchor of a block sequence": {
			input: "- &x[ 1\n",
			at:    new(position.New(0, 2)),
			msg:   nameMsg,
		},
		"brace in an alias of a block mapping": {
			input: stringtest.LinesLF("a: &x 1", "b: *x{"),
			at:    new(position.New(1, 3)),
			msg:   nameMsg,
		},
		"brace in an anchor of a key": {
			input: "&x} a: 1\n",
			at:    new(position.New(0, 0)),
			msg:   nameMsg,
		},
		// The parser refuses the "-" after the anchor, but the error of
		// the name binds before it.
		"brace in an anchor before a dash": {
			input: "a: &x} - 1\n",
			at:    new(position.New(0, 3)),
			msg:   nameMsg,
		},
		// The parser refuses the "[" after the first scalar, but the
		// tokenizer refuses the "&" of the name after it, and the run
		// fails with that invalid token.
		"brace in an anchor after a refused token": {
			input: "[a[b, &x} 1]]\n",
			at:    new(position.New(0, 6)),
			msg:   docparse.NameIndicatorMessage,
		},
		"brace in an anchor of the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [&x} 1]"),
			at:    new(position.New(2, 4)),
			msg:   nameMsg,
		},
		"anchor and alias in a flow sequence": {
			input: "[&x 1, *x]\n",
		},
		"anchor and alias with a dash in a block mapping": {
			input: stringtest.LinesLF("a: &x-y 1", "b: *x-y"),
		},
		"brace in a quoted scalar after an anchor": {
			input: "[&x '}']\n",
		},
		"brace after an anchor in a literal scalar": {
			input: stringtest.LinesLF("a: |", "  &x} 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_FlowBlockScalar(t *testing.T) {
	t.Parallel()

	const blockMsg = "a flow collection cannot hold a block scalar"

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// The message of the failure, when the text does not parse.
		msg string
	}{
		// Go-yaml's parser takes each of these block scalars, but YAML
		// allows a block scalar only in block context.
		"literal scalar in a flow sequence": {
			input: stringtest.LinesLF("[x, |", "  a", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"folded scalar in a flow sequence": {
			input: stringtest.LinesLF("[x, >", "  a", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"dash in a literal scalar of a flow sequence": {
			input: stringtest.LinesLF("[x, |-", "  -", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"brace in a literal scalar of a flow sequence": {
			input: stringtest.LinesLF("[x, |", "  a}", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"literal scalar in a value of a flow mapping": {
			input: stringtest.LinesLF("{k: |", "  a]", "}"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"folded scalar with a comment in a value of a flow mapping": {
			input: stringtest.LinesLF("{k: > # c", "  a,b]", "}"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"literal scalar in an explicit key of a flow mapping": {
			input: stringtest.LinesLF("{? |", "  a", ": b}"),
			at:    new(position.New(0, 3)),
			msg:   blockMsg,
		},
		"literal scalar after a tag": {
			input: stringtest.LinesLF("[!t |", "  a", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"literal scalar after an anchor": {
			input: stringtest.LinesLF("[&a |", "  a", "]"),
			at:    new(position.New(0, 4)),
			msg:   blockMsg,
		},
		"literal scalar on a line of its own": {
			input: stringtest.LinesLF("[", "|", " a", "]"),
			at:    new(position.New(1, 0)),
			msg:   blockMsg,
		},
		"literal scalar left of the key of a single pair": {
			input: stringtest.LinesLF("[a:", "|", " b]"),
			at:    new(position.New(1, 0)),
			msg:   blockMsg,
		},
		"folded scalar left of the key of a single pair": {
			input: stringtest.LinesLF("[a:", ">", " b]"),
			at:    new(position.New(1, 0)),
			msg:   blockMsg,
		},
		"literal scalar in a nested flow sequence": {
			input: stringtest.LinesLF("a: [[x, |", "    b", "  ]]"),
			at:    new(position.New(0, 8)),
			msg:   blockMsg,
		},
		// The scan reads a tab in column 1 below a header in a flow
		// collection as a tab in the indent, as below a nested header.
		"literal scalar with a tab line in a flow sequence": {
			input: stringtest.LinesLF("[ |", "\t", "]"),
			at:    new(position.New(0, 2)),
			msg:   blockMsg,
		},
		"folded scalar with a tab line in a flow sequence": {
			input: stringtest.LinesLF("[ >", "\t", "]"),
			at:    new(position.New(0, 2)),
			msg:   blockMsg,
		},
		"literal scalar in a flow sequence of the second document": {
			input: stringtest.LinesLF("a: 1", "---", "[|", "  b", "]"),
			at:    new(position.New(2, 1)),
			msg:   blockMsg,
		},
		// The parser refuses the "[" after the first scalar, but the
		// tokenizer refuses the header of the block scalar after it, and
		// the run fails with that invalid token.
		"literal scalar after a refused token": {
			input: stringtest.LinesLF("[a[b, |", "  c", "]]"),
			at:    new(position.New(0, 6)),
			msg:   docparse.FlowBlockScalarMessage,
		},
		"literal scalar in a block mapping": {
			input: stringtest.LinesLF("a: |", "  [x}", "b: [c]"),
		},
		"folded scalar after a flow sequence": {
			input: stringtest.LinesLF("a: [b]", "c: >", "  d"),
		},
		"literal scalar in a block sequence": {
			input: stringtest.LinesLF("- |", "  {a", "- [b]"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_SplitKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"below an anchor": {
			input: stringtest.LinesLF("[&x", "a: b]"),
			at:    new(position.New(1, 0)),
		},
		"below a tag": {
			input: stringtest.LinesLF("[!t", "a: b]"),
			at:    new(position.New(1, 0)),
		},
		"below an anchor in a block mapping": {
			input: stringtest.LinesLF("x: [&x", "  a: b]"),
			at:    new(position.New(1, 2)),
		},
		"on the line of an anchor": {
			input: "[&x a: b]\n",
		},
		"a scalar below an anchor": {
			input: stringtest.LinesLF("[&x", "a]"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.SplitKeyMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_SpaceOnlyIndent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"blank line with one space more than the content": {
			input: stringtest.LinesLF("a: |", "   ", "  foo"),
			at:    new(position.New(2, 2)),
		},
		"long blank line above a short one": {
			input: stringtest.LinesLF("a: |", "    ", "", "  foo"),
			at:    new(position.New(3, 2)),
		},
		"blank line as long as the content": {
			input: stringtest.LinesLF("a: |", "  ", "  foo"),
		},
		// YAML takes the indent from a tab line, so the lines below it are
		// content lines and not leading blank lines.
		"tab line with fewer spaces than the content": {
			input: stringtest.LinesLF("a: |", " \t", "  foo"),
		},
		"long blank line below a tab line": {
			input: stringtest.LinesLF("a: |", "  \t", "   ", "  foo"),
		},
		"long blank line above a tab line": {
			input: stringtest.LinesLF("a: |", "   ", "  \tfoo"),
			at:    new(position.New(2, 3)),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)

			assert.Equal(t, docparse.SpaceOnlyIndentMessage, syntaxErr.Message)

			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_FlowKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"before the end of a flow sequence": {
			input: "[?]\n",
			at:    new(position.New(0, 1)),
		},
		"as a value before the end of a flow mapping": {
			input: "{x: ?}\n",
			at:    new(position.New(0, 4)),
		},
		"before a comma": {
			input: "[a, ?, b]\n",
			at:    new(position.New(0, 4)),
		},
		"before a space": {
			input: "[? ]\n",
		},
		"after a plain scalar": {
			input: "[a ?]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.FlowKeyMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_Nameless(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"block mapping value": {
			input: "a: & 1\nb: 2\n",
			at:    new(position.New(0, 3)),
		},
		"quoted scalar after the anchor": {
			input: "a: & \"s\"\n",
			at:    new(position.New(0, 3)),
		},
		"block sequence entry": {
			input: "- & 1\n- 2\n",
			at:    new(position.New(0, 2)),
		},
		"anchor before a key": {
			input: "&  a: 1\n",
			at:    new(position.New(0, 0)),
		},
		"tag after the anchor": {
			input: "y: & !p\n x",
			at:    new(position.New(0, 3)),
		},
		"alias before a space": {
			input: "x: &x 1\na: * x\n",
			at:    new(position.New(1, 3)),
		},
		"anchor at the end of a line": {
			input: "a: &\n",
			at:    new(position.New(0, 3)),
		},
		"anchor at the end of a flow sequence": {
			input: "[&]\n",
			at:    new(position.New(0, 1)),
		},
		"anchor before a comma": {
			input: "[&, 1]\n",
			at:    new(position.New(0, 1)),
		},
		"anchor at the end of a flow mapping": {
			input: "{a: &}\n",
			at:    new(position.New(0, 4)),
		},
		"alias at the end of a flow sequence": {
			input: "[*]\n",
			at:    new(position.New(0, 1)),
		},
		"anchor before a flow sequence": {
			input: "a: &[1]\n",
			at:    new(position.New(0, 3)),
		},
		"alias before a flow sequence": {
			input: "a: *[x]\n",
			at:    new(position.New(0, 3)),
		},
		"anchor before a comma in block context": {
			input: "a: &, 1\n",
			at:    new(position.New(0, 3)),
		},
		"anchor and alias with names": {
			input: "a: &x 1\nb: *x\n",
		},
		"word of a directive": {
			input: "%FOO & x\n---\na: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.NamelessMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_FlowDirective(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the "%" that the failure binds at, or nil
		// when the text parses.
		at *position.Position
	}{
		"flow sequence": {
			input: "[%x]\n",
			at:    new(position.New(0, 1)),
		},
		"flow mapping": {
			input: "{% x %}\n",
			at:    new(position.New(0, 1)),
		},
		"flow sequence on an indented line": {
			input: "a:\n  b: [%x]\n",
			at:    new(position.New(1, 6)),
		},
		"flow mapping key on an indented line": {
			input: "a:\n  b: {%x: 1}\n",
			at:    new(position.New(1, 6)),
		},
		"flow mapping value on an indented line": {
			input: "a:\n  b: {x: %x}\n",
			at:    new(position.New(1, 9)),
		},
		"line of a plain scalar in a flow sequence": {
			input: "a:\n  b: [x\n    %y]\n",
		},
		"before another invalid token": {
			input: "[%x, a}]\n",
			at:    new(position.New(0, 1)),
		},
		"directive before a flow sequence": {
			input: "%FOO x\n---\n[a]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.FlowDirectiveMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_Percent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the "%" that the failure binds at, or nil
		// when the text parses.
		at *position.Position
	}{
		"block mapping value": {
			input: "a: %x\n",
			at:    new(position.New(0, 3)),
		},
		"block mapping value before a document header": {
			input: "a: %x\n---\nb: 1\n",
			at:    new(position.New(0, 3)),
		},
		"block mapping value on an indented line": {
			input: "a:\n  b: %x\n",
			at:    new(position.New(1, 5)),
		},
		"block sequence entry on an indented line": {
			input: "a:\n  - %x\n",
			at:    new(position.New(1, 4)),
		},
		"key on an indented line": {
			input: "a:\n  %x: 1\n",
			at:    new(position.New(1, 2)),
		},
		"explicit key on an indented line": {
			input: "a:\n  ? %x\n  : 1\n",
			at:    new(position.New(1, 4)),
		},
		"value below its key": {
			input: "a:\n  %x\n",
			at:    new(position.New(1, 2)),
		},
		"value after a tag": {
			input: "a:\n  b: !t %x\n",
			at:    new(position.New(1, 8)),
		},
		"value after an anchor": {
			input: "a:\n  b: &c %x\n",
			at:    new(position.New(1, 8)),
		},
		"value after a tab": {
			input: "a:\t%x\n",
			at:    new(position.New(0, 3)),
		},
		"percent sign alone": {
			input: "a:\n  b: %\n",
			at:    new(position.New(1, 5)),
		},
		"indented directive": {
			input: " %YAML 1.2\n---\na: 1\n",
			at:    new(position.New(0, 1)),
		},
		"content on the line of a document header": {
			input: "--- %x\n---\na: 1\n",
			at:    new(position.New(0, 4)),
		},
		"directive": {
			input: "%FOO x\n---\na: 1\n",
		},
		"percent sign inside a plain scalar": {
			input: "a:\n  b: 5%\n  c: x %y\n",
		},
		"percent sign that opens a line of a plain scalar": {
			input: "a:\n  b: c\n    %x\n",
		},
		"percent sign that opens a line of a block scalar": {
			input: "a:\n  b: |\n    %x\n",
		},
		"percent sign in a quoted scalar": {
			input: "a:\n  b: '%x'\n",
		},
		"percent sign that opens the name of an anchor": {
			input: "a:\n  b: &%x 1\n",
		},
		"percent sign in a comment": {
			input: "a:\n  # %x\n  b: 1 # %y\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.NotEmpty(t, r.Failures)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.PercentMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_KeyBreak(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"string key in a flow sequence": {
			input: stringtest.LinesLF("[a", ": b]"),
			at:    new(position.New(0, 1)),
		},
		"number key in a flow sequence": {
			input: stringtest.LinesLF("[1", ": b]"),
			at:    new(position.New(0, 1)),
		},
		"anchored key in a flow sequence": {
			input: stringtest.LinesLF("[&x a", ": b]"),
			at:    new(position.New(0, 1)),
		},
		"key of a flow mapping entry": {
			input: stringtest.LinesLF("{a", ": b}"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, docparse.KeyBreakMessage, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_FlowPair(t *testing.T) {
	t.Parallel()

	const pairMsg = "',' or ']' must be specified"

	tcs := map[string]struct {
		input string
		// The message of the failure, or empty for pairMsg.
		msg string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
		// Whether the failure matches docparse.ErrFlowPair.
		pair bool
	}{
		"key below a value": {
			input: stringtest.LinesLF("[a: b", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below a value before another entry": {
			input: stringtest.LinesLF("[a: b", " c: d, e]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"two keys below a value": {
			input: stringtest.LinesLF("[a: b", " c: d", " e: f]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below a quoted value": {
			input: stringtest.LinesLF("[a: 'b'", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below a flow sequence value": {
			input: stringtest.LinesLF("[a: [b]", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below a key without a value": {
			input: stringtest.LinesLF("[a:", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key indented below a key without a value": {
			input: stringtest.LinesLF("[a:", "  c: d]"),
			at:    new(position.New(1, 2)),
			pair:  true,
		},
		"keys indented below a key without a value": {
			input: stringtest.LinesLF("[a:", "  c: d", "  e: f]"),
			at:    new(position.New(1, 2)),
			pair:  true,
		},
		"key indented below a key without a value and a key below it": {
			input: stringtest.LinesLF("[a:", "  c: d", " e: f]"),
			at:    new(position.New(1, 2)),
			pair:  true,
		},
		"key below a value in a tagged flow sequence": {
			input: stringtest.LinesLF("!!seq", "[a: b", " c: d]"),
			at:    new(position.New(2, 1)),
			pair:  true,
		},
		"key left of a key without a value": {
			input: stringtest.LinesLF("[ a:", "c: d]"),
			at:    new(position.New(1, 0)),
			pair:  true,
		},
		"key at the column of an explicit key without a value": {
			input: stringtest.LinesLF("[? a:", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key indented below an explicit key without a value": {
			input: stringtest.LinesLF("[? a :", "  c: d]"),
			at:    new(position.New(1, 2)),
			pair:  true,
		},
		"tag without a value at the column of the key": {
			input: stringtest.LinesLF("[a:", " !t]"),
		},
		"tag without a value left of the key before a comma": {
			input: stringtest.LinesLF("[a:", "!t, b]"),
		},
		"secondary tag without a value at the column of the key": {
			input: stringtest.LinesLF("[a:", " !!null]"),
		},
		"tag without a value below a comment": {
			input: stringtest.LinesLF("[a:", " # c", " !t]"),
		},
		"anchor and tag without a value at the column of the key": {
			input: stringtest.LinesLF("[a:", " &x !t", "]"),
		},
		"key indented below a key without a value in a block sequence": {
			input: stringtest.LinesLF("k:", "  - [a:", "      c: d]"),
			at:    new(position.New(2, 6)),
			pair:  true,
		},
		"key below a comment": {
			input: stringtest.LinesLF("[a: b", " # c", " c: d]"),
			at:    new(position.New(2, 1)),
			pair:  true,
		},
		"key below an anchored pair": {
			input: stringtest.LinesLF("[&x a: b", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"explicit key below a value": {
			input: stringtest.LinesLF("[a: b", " ? c : d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below the value of an explicit key": {
			input: stringtest.LinesLF("[? a : b", " c: d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		// The second key stands left of the first key, so the parser
		// refuses it as an entry without a "," before it.
		"key below a value in a block sequence": {
			input: stringtest.LinesLF("- [a: b", "  c: d]"),
			at:    new(position.New(1, 2)),
		},
		"key below a value in a flow mapping": {
			input: stringtest.LinesLF("{x: [a: b", " c: d]}"),
			at:    new(position.New(1, 1)),
		},
		// A flow mapping around the sequence does not change the error.
		"key below a key without a value in a flow mapping": {
			input: stringtest.LinesLF("{x: [a:", " c: d]}"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"key below a comment after a key without a value in a flow mapping": {
			input: stringtest.LinesLF("{x: [a: # c", " c: d]}"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		// The scanner refuses a ":" before a "," or a "]" after the value
		// of a pair. Its message names the pair, even when a flow mapping
		// holds the sequence.
		"colon after a value": {
			input: "[a: b:]\n",
			msg:   docparse.PairValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"colon as the whole value": {
			input: "[a: :]\n",
			msg:   docparse.PairValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"colon after a value in a flow mapping": {
			input: "{x: [a: b:]}\n",
			msg:   docparse.PairValueKeyMessage,
			at:    new(position.New(0, 8)),
		},
		"colon as the whole value in a flow mapping": {
			input: "{x: [a: :]}\n",
			msg:   docparse.PairValueKeyMessage,
			at:    new(position.New(0, 8)),
		},
		// The run fails with its first error in file order.
		"key below a value of a nested pair": {
			input: stringtest.LinesLF("[a: [x: y", "     z: w]", " c: d]"),
			at:    new(position.New(1, 5)),
			pair:  true,
		},
		"misread before a key below a value": {
			input: stringtest.LinesLF("k: [{? A", "- b}, a: x", "      c: d]"),
			msg:   docparse.FlowIndentMessage,
			at:    new(position.New(1, 0)),
		},
		// The parser refuses the key, but the tokenizer refuses the scalar
		// after it, and the run fails with that invalid token.
		"key below a value before a misread": {
			input: stringtest.LinesLF("[a: b", " c: d, x}]"),
			msg:   docparse.FlowScalarMessage,
			at:    new(position.New(1, 7)),
		},
		"keys indented below an anchor without a value": {
			input: stringtest.LinesLF("[a: &x", "  c: d", "  e: f]"),
			at:    new(position.New(1, 2)),
			pair:  true,
		},
		"explicit key on two lines below a value": {
			input: stringtest.LinesLF("[a: b", " ? c", " : d]"),
			at:    new(position.New(1, 1)),
			pair:  true,
		},
		"entry after a quoted scalar without a comma": {
			// The parser refuses the entry with the message of a flow
			// pair, but the text does not hold a pair.
			input: stringtest.LinesLF(`["a"`, " b]"),
			at:    new(position.New(1, 1)),
		},
		"pair below a pair with a comma": {
			input: stringtest.LinesLF("[a: b,", " c: d]"),
		},
		"value on two lines": {
			input: stringtest.LinesLF("[a: b", " c]"),
		},
		"flow mapping on two lines": {
			input: stringtest.LinesLF("[{a: b,", " c: d}]"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			err := r.Failures[0].Err

			var syntaxErr *yaml.SyntaxError

			msg := tc.msg
			if msg == "" {
				msg = pairMsg
			}

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, msg, syntaxErr.Message)
			assert.Equal(t, syntaxErr.Error(), err.Error())
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))

			if tc.pair {
				require.ErrorIs(t, err, docparse.ErrFlowPair)
			} else {
				require.NotErrorIs(t, err, docparse.ErrFlowPair)
			}
		})
	}
}

func TestParse_FlowValueKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The message of the failure.
		msg string
		// The line and column of the token that the failure binds at, or
		// nil when the text parses.
		at *position.Position
	}{
		"key in the value of a flow mapping entry": {
			input: "{x: a: b, y: c}\n",
			msg:   docparse.FlowValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"key on the line of the value of a flow mapping entry": {
			input: "{a: b c: d, e: f}\n",
			msg:   docparse.FlowValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"key in the tagged value of a flow mapping entry": {
			input: "{x: !t a: b}\n",
			msg:   docparse.FlowValueKeyMessage,
			at:    new(position.New(0, 7)),
		},
		"string key above its colon in the value of a flow mapping entry": {
			input: stringtest.LinesLF("{x: a", ": b}"),
			msg:   docparse.FlowValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"quoted key in the value of a flow mapping entry": {
			input: "{x: \"a\": b, y: c}\n",
			msg:   docparse.FlowValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"explicit key in the value of a flow mapping entry": {
			input: "{x: ? a : b, y: c}\n",
			msg:   docparse.FlowExplicitKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"colon after the value of a pair in a flow sequence": {
			input: "[a: b:]\n",
			msg:   docparse.PairValueKeyMessage,
			at:    new(position.New(0, 4)),
		},
		"colon in the value of a flow mapping entry": {
			input: "{x: 12:30, y: c}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.at == nil {
				require.Empty(t, r.Failures)

				return
			}

			require.Len(t, r.Failures, 1)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
		})
	}
}

func TestParse_ExplicitKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The value of the document, when the text parses.
		want any
		// The message of the failure, when the text does not parse.
		msg string
		// The line and column of the token that the failure binds at, or
		// nil to leave it unchecked.
		at *position.Position
	}{
		"without a value in a flow sequence": {
			input: "[? a]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"without a value after its colon in a flow sequence": {
			input: "[? a : , b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"without a value in a flow sequence in a flow mapping": {
			input: "{k: [? a]}\n",
			want:  map[string]any{"k": []any{map[string]any{"a": nil}}},
		},
		// A "]" after the ":" ends the pair, even when the ":" stands on a
		// line below and left of the key.
		"without a value after its colon left of the key": {
			input: stringtest.LinesLF("[  ? a", " :", " ]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"without a value at the indent of its key": {
			input: stringtest.LinesLF("[", "? a", "]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"with a value in a flow sequence": {
			input: "[? a: b]\n",
			want:  []any{map[string]any{"a": "b"}},
		},
		"without a value in a flow mapping": {
			input: "{? a}\n",
			want:  map[string]any{"a": nil},
		},
		// The tag at the end of the line of the "?" tags the node on the
		// line below.
		"with a tag above its node without a value in a flow sequence": {
			input: stringtest.LinesLF("[? !t", " a: ]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"with a tag and a comment above its node in a flow sequence": {
			input: stringtest.LinesLF("[? !t # c", " a", " b: c]"),
			want:  []any{map[string]any{"a b": "c"}},
		},
		"with a tag above its node in a flow mapping": {
			input: stringtest.LinesLF("{? !t", " a}"),
			want:  map[string]any{"a": nil},
		},
		// A tag above a token that is not a scalar tags a null key.
		"with a tag above its colon in a flow sequence": {
			input: stringtest.LinesLF("[? !t", " : b]"),
			want:  []any{map[string]any{"null": "b"}},
		},
		"with a tag above its colon in a flow mapping": {
			input: stringtest.LinesLF("{? !t", " : b}"),
			want:  map[string]any{"null": "b"},
		},
		"with a tag above a comma in a flow sequence": {
			input: stringtest.LinesLF("[? !t", " , b]"),
			want:  []any{map[string]any{"null": nil}, "b"},
		},
		"with a tag above a comma in a flow mapping": {
			input: stringtest.LinesLF("{? !t", " , a: b}"),
			want:  map[string]any{"null": nil, "a": "b"},
		},
		"with a tag above the end of a flow sequence": {
			input: stringtest.LinesLF("[? !t", " ]"),
			want:  []any{map[string]any{"null": nil}},
		},
		// In a block mapping, the tag at the end of the line of the "?"
		// tags a null key, as in go-yaml.
		"with a tag and no node in a block mapping": {
			input: stringtest.LinesLF("? !t", "b: c"),
			want:  map[string]any{"null": nil, "b": "c"},
		},
		"with a tag and no node in a block mapping after a flow sequence": {
			input: stringtest.LinesLF("k: [a]", "? !t", "b: c"),
			want:  map[string]any{"k": []any{"a"}, "null": nil, "b": "c"},
		},
		// A ":" before text is part of the key, whether the key is on one
		// line or on two.
		"with a colon before text on two lines in a flow sequence": {
			input: stringtest.LinesLF("[? a", " c:d]"),
			want:  []any{map[string]any{"a c:d": nil}},
		},
		"with a colon before text on two lines before an item of a flow sequence": {
			input: stringtest.LinesLF("[? a", " c:d, e]"),
			want:  []any{map[string]any{"a c:d": nil}, "e"},
		},
		// A key without a node takes a null.
		"without a node in a flow sequence": {
			input: "[? ]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"without a node in a flow mapping": {
			input: "{? }\n",
			want:  map[string]any{"null": nil},
		},
		"without a node before its colon in a flow sequence": {
			input: "[? :]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"without a node before its value in a flow mapping": {
			input: "{? : b}\n",
			want:  map[string]any{"null": "b"},
		},
		"without a node before a comma in a flow sequence": {
			input: "[? , b]\n",
			want:  []any{map[string]any{"null": nil}, "b"},
		},
		"without a node above the end of a flow sequence": {
			input: stringtest.LinesLF("[? # c", "]"),
			want:  []any{map[string]any{"null": nil}},
		},
		"without a node above a comment line in a flow mapping": {
			input: stringtest.LinesLF("{? ", "# c", ": b}"),
			want:  map[string]any{"null": "b"},
		},
		"without a node twice in a flow mapping": {
			input: "{? , ? }\n",
			msg:   `mapping key "null" already defined at [1:2]`,
		},
		"of a flow sequence without a value in a flow sequence": {
			input: "[? [a]]\n",
			want:  []any{map[string]any{"[a]": nil}},
		},
		"of an anchored flow mapping without a value in a flow sequence": {
			input: "[? &x {a: b}]\n",
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		"of an anchored flow mapping without a value in a flow mapping": {
			input: "{? &x {a: b}}\n",
			want:  map[string]any{"map[a:b]": nil},
		},
		"of a tagged flow mapping without a value in a flow sequence": {
			input: "[? !!map {a: b}]\n",
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		// The tag holds the anchor, and the anchor holds the flow mapping.
		"of a flow mapping after a tag and an anchor in a flow mapping": {
			input: "{? !!map &x {a: b}}\n",
			want:  map[string]any{"map[a:b]": nil},
		},
		"of an anchored flow mapping with a value in a flow sequence": {
			input: "[? &x {a: b}: c]\n",
			want:  []any{map[string]any{"map[a:b]": "c"}},
		},
		"of a flow mapping with a value after its colon in a flow sequence": {
			input: "[? {a: b}: , d]\n",
			want:  []any{map[string]any{"map[a:b]": nil}, "d"},
		},
		// A ":" below a closed flow mapping does not end the explicit key
		// inside it, even at the column of the "?". So a comment line
		// between them does not move the failure to another token.
		"in a closed flow mapping above a colon at its column": {
			input: stringtest.LinesLF("{? a}", " : 1"),
			msg:   "found an invalid key for this map",
			at:    new(position.New(1, 1)),
		},
		"in a closed flow mapping above a comment and a colon at its column": {
			input: stringtest.LinesLF("{? a}", "# c", " : 1"),
			msg:   "found an invalid key for this map",
			at:    new(position.New(2, 1)),
		},
		"in a closed flow mapping in a sequence entry above a comment and a colon at its column": {
			input: stringtest.LinesLF("- {? a}", "  # c", "   : 1"),
			msg:   "found an invalid key for this map",
			at:    new(position.New(2, 3)),
		},
		// The ":" starts a mapping with an empty key, and the tag and the
		// anchor after the "?" belong to that mapping.
		"of an anchor after a tag above a comment and a colon right of the '?'": {
			input: stringtest.LinesLF("? !t &x", "# c", "  : 1"),
			want:  map[string]any{"map[null:1]": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			if tc.msg != "" {
				require.Len(t, r.Failures, 1)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, r.Failures[0].Err, &syntaxErr)
				assert.Equal(t, tc.msg, syntaxErr.Message)

				if tc.at != nil {
					require.NotNil(t, syntaxErr.Token)
					assert.Equal(t, *tc.at, position.NewFromToken(syntaxErr.Token))
				}

				return
			}

			require.Empty(t, r.Failures)
			require.Len(t, r.File.Docs, 1)

			var got any

			require.NoError(t, yaml.NodeToValue(r.File.Docs[0].Body, &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParse_RefusalSentinel(t *testing.T) {
	t.Parallel()

	sentinels := []error{
		docparse.ErrTagSequence,
		docparse.ErrAnchorSequence,
		docparse.ErrFlowSequence,
		docparse.ErrFlowIndicator,
		docparse.ErrFlowScalar,
		docparse.ErrNameIndicator,
		docparse.ErrFlowBlockScalar,
	}

	tcs := map[string]struct {
		input string
		// The sentinel that the failure matches, or nil when it matches
		// none of sentinels.
		err error
		msg string
		at  position.Position
	}{
		"dash after a tag": {
			input: "a: !t - 1\n",
			err:   docparse.ErrTagSequence,
			msg:   docparse.TagSequenceMessage,
			at:    position.New(0, 6),
		},
		"dash after an anchor": {
			input: "a: &x - 1\n",
			err:   docparse.ErrAnchorSequence,
			msg:   docparse.AnchorSequenceMessage,
			at:    position.New(0, 6),
		},
		"sequence entry in a flow sequence": {
			input: "[- 1]\n",
			err:   docparse.ErrFlowSequence,
			msg:   docparse.FlowSequenceMessage,
			at:    position.New(0, 1),
		},
		"dash on a key line below a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " - c: d}"),
			err:   docparse.ErrFlowSequence,
			msg:   docparse.FlowSequenceMessage,
			at:    position.New(1, 1),
		},
		"dash before a flow indicator": {
			input: "[-]\n",
			err:   docparse.ErrFlowIndicator,
			msg:   docparse.FlowIndicatorMessage,
			at:    position.New(0, 1),
		},
		"brace in a plain scalar of a flow sequence": {
			input: "[a}]\n",
			err:   docparse.ErrFlowScalar,
			msg:   docparse.FlowScalarMessage,
			at:    position.New(0, 1),
		},
		"brace in an anchor in a flow sequence": {
			input: "[&x} 1]\n",
			err:   docparse.ErrNameIndicator,
			msg:   docparse.NameIndicatorMessage,
			at:    position.New(0, 1),
		},
		"comma in an anchor outside a flow collection": {
			input: "a: &x, 1\n",
			err:   docparse.ErrNameIndicator,
			msg:   docparse.NameIndicatorMessage,
			at:    position.New(0, 3),
		},
		"block scalar in a flow sequence": {
			input: stringtest.LinesLF("[x, |", "  a", "]"),
			err:   docparse.ErrFlowBlockScalar,
			msg:   docparse.FlowBlockScalarMessage,
			at:    position.New(0, 4),
		},
		"line of a flow collection left of its indent": {
			input: stringtest.LinesLF("key: [a", "]"),
			msg:   docparse.FlowIndentMessage,
			at:    position.New(1, 0),
		},
		"line of a quoted scalar left of its indent": {
			input: stringtest.LinesLF("key: 'a", "b'"),
			msg:   docparse.QuoteIndentMessage,
			at:    position.New(0, 5),
		},
		"block scalar header left of its indent": {
			input: stringtest.LinesLF("key:", "|", " x"),
			msg:   docparse.HeaderIndentMessage,
			at:    position.New(1, 0),
		},
		"comment right after a comma": {
			input: stringtest.LinesLF("[a,#c", "]"),
			msg:   docparse.CommentSpaceMessage,
			at:    position.New(0, 3),
		},
		"verbatim tag of a lone exclamation mark": {
			input: "- !<!> a\n",
			msg:   docparse.InvalidVerbatimTagMessage + ` "!<!>"`,
			at:    position.New(0, 2),
		},
		"verbatim tag without a scheme": {
			input: "a: !<$:?> b\n",
			msg:   docparse.InvalidVerbatimTagMessage + ` "!<$:?>"`,
			at:    position.New(0, 3),
		},
		"tag with a rune that is not a URI character": {
			input: "a: !café 1\n",
			msg:   docparse.InvalidTagMessage + ` "!café"`,
			at:    position.New(0, 3),
		},
		"tag with an exclamation mark in its suffix": {
			input: "a: !e!a!b 1\n",
			msg:   docparse.InvalidTagMessage + ` "!e!a!b"`,
			at:    position.New(0, 3),
		},
		"tag handle without a suffix": {
			input: "a: !! 1\n",
			msg:   docparse.InvalidTagMessage + ` "!!"`,
			at:    position.New(0, 3),
		},
		"tag with a brace outside a flow collection": {
			input: "a: !a{b 1\n",
			msg:   docparse.InvalidTagMessage + " character '{'",
			at:    position.New(0, 3),
		},
		"error of the parser": {
			input: stringtest.LinesLF("a: - 1"),
			msg:   "block sequence entries are not allowed in this context",
			at:    position.New(0, 3),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))
			require.Len(t, r.Failures, 1)

			err := r.Failures[0].Err

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			assert.Equal(t, syntaxErr.Error(), err.Error())
			require.NotNil(t, syntaxErr.Token)
			assert.Equal(t, tc.at, position.NewFromToken(syntaxErr.Token))

			for _, sentinel := range sentinels {
				if errors.Is(sentinel, tc.err) {
					require.ErrorIs(t, err, sentinel)
				} else {
					require.NotErrorIs(t, err, sentinel)
				}
			}
		})
	}
}

func TestParse_TagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// The tag holds the anchor, and the anchor holds the mapping, in the
	// order of the text.
	r := docparse.Parse(tokens.Tokenize("key: !!map &x {a: b}\n"))
	require.Empty(t, r.Failures)

	mapping, ok := r.File.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok, "got %T", r.File.Docs[0].Body)
	require.Len(t, mapping.Values, 1)

	tag, ok := mapping.Values[0].Value.(*ast.TagNode)
	require.True(t, ok, "got %T", mapping.Values[0].Value)
	assert.Equal(t, "!!map", tag.Start.Value)

	anchor, ok := tag.Value.(*ast.AnchorNode)
	require.True(t, ok, "got %T", tag.Value)
	assert.Equal(t, "x", anchor.Name.String())
	assert.IsType(t, &ast.MappingNode{}, anchor.Value)

	// The tokens of the Result keep the order of the input.
	assert.Equal(t, token.TagType, r.Tokens[2].Type)
	assert.Equal(t, token.AnchorType, r.Tokens[3].Type)
}

func TestParse_EmptyAnchor(t *testing.T) {
	t.Parallel()

	// The parser gives an anchor without a value an implicit null when
	// only comment lines follow it up to the end of its document. The tree
	// keeps the comment lines.
	tcs := map[string]struct {
		input string
		// The text of the first document node.
		want string
		// The comment of the first document node.
		comment string
	}{
		"value of a key": {
			input: stringtest.LinesLF("a: &x", "# c"),
			want:  "a: &x\n# c",
		},
		"item": {
			input: stringtest.LinesLF("- &x", "# c"),
			want:  "- &x\n# c",
		},
		"root": {
			input:   stringtest.LinesLF("&x", "# c"),
			want:    "&x",
			comment: "# c",
		},
		"root after a header above the next document": {
			input:   stringtest.LinesLF("--- &x", "# c", "---", "b: 1"),
			want:    "---\n&x",
			comment: "# c",
		},
		"value of a key above a marker": {
			input: stringtest.LinesLF("a: &x", "# c", "..."),
			want:  "a: &x\n# c\n...",
		},
		"explicit key": {
			input: stringtest.LinesLF("? &x", "# c"),
			want:  "? &x:\n# c",
		},
		"value on a line of its own above a comment left of the root": {
			input: stringtest.LinesLF("  a:", "    &x", "# c", "---", "b: 1"),
			want:  "  a: &x\n  # c",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))
			require.Empty(t, r.Failures)
			require.NotEmpty(t, r.File.Docs)

			doc := r.File.Docs[0]

			var anchors int

			ast.Walk(visitFunc(func(n ast.Node) {
				anchor, ok := n.(*ast.AnchorNode)
				if !ok {
					return
				}

				anchors++

				require.IsType(t, &ast.NullNode{}, anchor.Value)
				assert.Equal(t, token.ImplicitNullType, anchor.Value.GetToken().Type)
			}), doc)

			assert.Equal(t, 1, anchors)
			assert.Equal(t, tc.want, doc.String())

			if tc.comment == "" {
				assert.Nil(t, doc.Comment)
			} else {
				require.NotNil(t, doc.Comment)
				assert.Equal(t, tc.comment, doc.Comment.String())
			}
		})
	}
}

// visitFunc is an [ast.Visitor] that calls itself on each node.
type visitFunc func(ast.Node)

// Visit calls v on n.
func (v visitFunc) Visit(n ast.Node) ast.Visitor {
	v(n)

	return v
}

func TestParse_Index(t *testing.T) {
	t.Parallel()

	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "# c", "b: [x, y]"))

	r := docparse.Parse(tks)
	yamltest.RequireTokensEqual(t, tks, r.Tokens)
	require.Len(t, r.Index, len(tks))

	for i, tk := range r.Tokens {
		assert.NotSame(t, tks[i], tk)
		assert.Equal(t, i, r.Index[tk])

		_, ok := r.Index[tks[i]]
		assert.False(t, ok, "token %d of the input", i)
	}
}

func TestParse_ErrorSnippetAfterEmptyNode(t *testing.T) {
	t.Parallel()

	// Parse parses the stream run by run, and the parser inserts a null
	// into a run that holds an empty key or value, as for "a:". The
	// snippet of the error of another run can reach into that run. It must
	// show the lines of the input there, not the text of the null.
	tcs := map[string]struct {
		input string
		// The text of the error of the failed run.
		want string
	}{
		"empty value before a document": {
			input: stringtest.LinesLF("a:", "---", "b: ["),
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | ---\n>  3 | b: [\n          ^\n",
		},
		"empty value between documents": {
			input: stringtest.LinesLF("a: 1", "---", "b:", "---", "c: ["),
			want: "[5:4] sequence end token ']' not found\n" +
				"   2 | ---\n   3 | b:\n   4 | ---\n>  5 | c: [\n          ^\n",
		},
		"empty value in a sequence before a document": {
			input: stringtest.LinesLF("- a:", "---", "b: c: d"),
			want: "[3:4] mapping value is not allowed in this context\n" +
				"   1 | - a:\n   2 | ---\n>  3 | b: c: d\n          ^\n",
		},
		"empty value before a document end": {
			input: stringtest.LinesLF("a:", "...", "b: ["),
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | ...\n>  3 | b: [\n          ^\n",
		},
		"empty value before a comment": {
			input: stringtest.LinesLF("a:", "# c", "---", "b: ["),
			want: "[4:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | # c\n   3 | ---\n>  4 | b: [\n          ^\n",
		},
		"empty value before another key": {
			input: stringtest.LinesLF("a:", "b: 1", "---", "c: ["),
			want: "[4:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | b: 1\n   3 | ---\n>  4 | c: [\n          ^\n",
		},
		"empty value at the end of the stream": {
			input: stringtest.LinesLF("a: [", "---", "b:"),
			want: "[1:4] sequence end token ']' not found\n" +
				">  1 | a: [\n          ^\n   2 | ---\n   3 | b:\n   4 | ",
		},
		"empty key between documents": {
			input: stringtest.LinesLF("a: 1", "---", ": b", "---", "c: ["),
			want: "[5:4] sequence end token ']' not found\n" +
				"   2 | ---\n   3 | : b\n   4 | ---\n>  5 | c: [\n          ^\n",
		},
		"empty key after a document end": {
			input: stringtest.LinesLF("a: 1", "...", ": b", "---", "c: ["),
			want: "[5:4] sequence end token ']' not found\n" +
				"   2 | ...\n   3 | : b\n   4 | ---\n>  5 | c: [\n          ^\n",
		},
		"empty key at the start of the stream": {
			input: stringtest.LinesLF(": a", "---", "b: ["),
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | : a\n   2 | ---\n>  3 | b: [\n          ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.Parse(tokens.Tokenize(tc.input))

			require.Len(t, r.Failures, 1)
			assert.Equal(t, tc.want, r.Failures[0].Err.Error())
		})
	}
}

func TestParse_Panic(t *testing.T) {
	t.Parallel()

	// The go-yaml parser dereferences the position of this token.
	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "b: 2"))
	tks[2].Position = nil

	r := docparse.Parse(tks)
	require.Len(t, r.Failures, 1)

	f := r.Failures[0]
	require.NoError(t, f.Err)
	assert.NotNil(t, f.Panic)
	assert.Contains(t, string(f.Stack), "internal/yamlparse")
	assert.Len(t, f.Run, len(tks))

	// The file holds the stand-in of the run in place of its document.
	require.Len(t, r.File.Docs, 1)
	assert.Nil(t, r.File.Docs[0].Body)
}

func TestParse_PanicTagSequence(t *testing.T) {
	t.Parallel()

	// The go-yaml parser dereferences the position of this token, above
	// the "-" after the tag.
	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "b: !t - 1"))
	tks[2].Position = nil

	r := docparse.Parse(tks)
	require.Len(t, r.Failures, 1)

	// The tokenizer refuses the "-", so the parser refuses the run before
	// it reads the token without a position, and it does not panic.
	f := r.Failures[0]
	assert.Nil(t, f.Panic)

	// The Error method of the error panics on the token without a
	// position, so the test reads the fields of the error alone.
	var syntaxErr *yaml.SyntaxError

	require.ErrorAs(t, f.Err, &syntaxErr)
	assert.Equal(t, docparse.TagSequenceMessage, syntaxErr.Message)
	require.NotNil(t, syntaxErr.Token)
	assert.Equal(t, position.New(1, 6), position.NewFromToken(syntaxErr.Token))
}

func TestParse_PanicAnchorSequence(t *testing.T) {
	t.Parallel()

	// The go-yaml parser dereferences the position of this token, above
	// the "-" after the anchor.
	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "b: &x - 1"))
	tks[2].Position = nil

	r := docparse.Parse(tks)
	require.Len(t, r.Failures, 1)

	// The tokenizer refuses the "-", so the parser refuses the run before
	// it reads the token without a position, and it does not panic.
	f := r.Failures[0]
	assert.Nil(t, f.Panic)

	// The Error method of the error panics on the token without a
	// position, so the test reads the fields of the error alone.
	var syntaxErr *yaml.SyntaxError

	require.ErrorAs(t, f.Err, &syntaxErr)
	assert.Equal(t, docparse.AnchorSequenceMessage, syntaxErr.Message)
	require.NotNil(t, syntaxErr.Token)
	assert.Equal(t, position.New(1, 6), position.NewFromToken(syntaxErr.Token))
}

func TestParse_PanicFlowSequence(t *testing.T) {
	t.Parallel()

	// The go-yaml parser dereferences the position of this token, above
	// the "-" in the flow sequence.
	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "b: [- 1]"))
	tks[2].Position = nil

	r := docparse.Parse(tks)
	require.Len(t, r.Failures, 1)

	// The tokenizer refuses the "-", so the parser refuses the run before
	// it reads the token without a position, and it does not panic.
	f := r.Failures[0]
	assert.Nil(t, f.Panic)

	// The Error method of the error panics on the token without a
	// position, so the test reads the fields of the error alone.
	var syntaxErr *yaml.SyntaxError

	require.ErrorAs(t, f.Err, &syntaxErr)
	assert.Equal(t, docparse.FlowSequenceMessage, syntaxErr.Message)
	require.NotNil(t, syntaxErr.Token)
	assert.Equal(t, position.New(1, 4), position.NewFromToken(syntaxErr.Token))
}

func TestParse_PanicFlowKeyDash(t *testing.T) {
	t.Parallel()

	// The go-yaml parser dereferences the position of this token, above
	// the "-" on the line of a key below a value of the flow mapping.
	tks := tokens.Tokenize(stringtest.LinesLF("a: 1", "b: {x: y", "  - c: d}"))
	tks[2].Position = nil

	r := docparse.Parse(tks)
	require.Len(t, r.Failures, 1)

	// The tokenizer refuses the "-", so the parser refuses the run before
	// it reads the token without a position, and it does not panic.
	f := r.Failures[0]
	assert.Nil(t, f.Panic)

	// The Error method of the error panics on the token without a
	// position, so the test reads the fields of the error alone.
	var syntaxErr *yaml.SyntaxError

	require.ErrorAs(t, f.Err, &syntaxErr)
	assert.Equal(t, docparse.FlowSequenceMessage, syntaxErr.Message)
	require.NotNil(t, syntaxErr.Token)
	assert.Equal(t, position.New(2, 2), position.NewFromToken(syntaxErr.Token))
}

func TestFail(t *testing.T) {
	t.Parallel()

	errRefused := errors.New("refused")

	tcs := map[string]struct {
		input string
	}{
		"one document":      {input: stringtest.LinesLF("# c", "a: 1")},
		"several documents": {input: stringtest.LinesLF("a: 1", "---", "b: [", "---", "c: 3")},
		"no text":           {input: ""},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := tokens.Tokenize(tc.input)
			lines := strings.Count(tc.input, "\n") + 1

			r := docparse.Fail(tks, errRefused)

			require.Len(t, r.Failures, 1)
			require.ErrorIs(t, r.Failures[0].Err, errRefused)
			assert.Nil(t, r.Failures[0].Panic)
			assert.Empty(t, r.Tokens)
			assert.Empty(t, r.Index)

			// The one stand-in holds every token and every line of the
			// stream.
			require.Len(t, r.File.Docs, 1)
			assert.Nil(t, r.File.Docs[0].Body)

			docs := r.Documents(tks, lines)
			require.Len(t, docs, 1)

			assert.Same(t, r.File.Docs[0], docs[0].Root)
			assert.Equal(t, 0, docs[0].Failure)
			assert.Equal(t, position.NewSpan(0, lines), docs[0].Span)
			assert.Equal(t, tc.input, yamltest.DumpTokenOrigins(docs[0].Tokens))

			for i, tk := range docs[0].Tokens {
				assert.Same(t, tks[i], tk, "token %d", i)
			}
		})
	}
}

func TestParseLimits(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		limits docparse.Limits
		// The message of each failure, in file order.
		want []string
		// The line and column of the token each failure binds at.
		at []position.Position
	}{
		"a run past the byte limit": {
			input:  stringtest.LinesLF("a: 1", "---", "# c", "b: "+strings.Repeat("x", 20), "---", "c: 3"),
			limits: docparse.Limits{Bytes: 20, Depth: math.MaxInt},
			want:   []string{"document is larger than 20 bytes"},
			at:     []position.Position{position.New(1, 0)},
		},
		"a run of exactly the byte limit": {
			// The line break before the header ends the last token of the
			// first run, so the second run holds "---\nb: 2\n".
			input:  stringtest.LinesLF("a: 1", "---", "b: 2"),
			limits: docparse.Limits{Bytes: len("---\nb: 2\n"), Depth: math.MaxInt},
		},
		"a run one byte past the byte limit": {
			input:  stringtest.LinesLF("a: 1", "---", "b: 2"),
			limits: docparse.Limits{Bytes: len("---\nb: 2\n") - 1, Depth: math.MaxInt},
			want:   []string{"document is larger than 8 bytes"},
			at:     []position.Position{position.New(1, 0)},
		},
		"the byte limit goes before the depth limit": {
			input:  "a: [[[" + strings.Repeat("x", 20) + "]]]\n",
			limits: docparse.Limits{Bytes: 20, Depth: 2},
			want:   []string{"document is larger than 20 bytes"},
			at:     []position.Position{position.New(0, 0)},
		},
		"a run past the depth limit": {
			input:  "a: [[[1]]]\n",
			limits: docparse.Limits{Bytes: math.MaxInt, Depth: 2},
			want:   []string{"document nests more than 2 levels"},
			at:     []position.Position{position.New(0, 4)},
		},
		"a run with a control character": {
			// The first run parses, and the second fails at the token that
			// holds the character.
			input:  stringtest.LinesLF("a: 1", "---", "k: x\x01y"),
			limits: docparse.Limits{Bytes: math.MaxInt, Depth: math.MaxInt, Printable: true},
			want:   []string{"found character U+0001 that YAML does not allow"},
			at:     []position.Position{position.New(2, 3)},
		},
		"a control character without the check": {
			input:  "k: x\x01y\n",
			limits: docparse.Limits{Bytes: math.MaxInt, Depth: math.MaxInt},
		},
		"the depth limit goes before the character check": {
			input:  "a: [[[x\x01]]]\n",
			limits: docparse.Limits{Bytes: math.MaxInt, Depth: 2, Printable: true},
			want:   []string{"document nests more than 2 levels"},
			at:     []position.Position{position.New(0, 4)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.ParseLimits(tokens.Tokenize(tc.input), tc.limits)

			require.Len(t, r.Failures, len(tc.want))

			for i, f := range r.Failures {
				assert.Equal(t, tc.want[i], f.Err.Error())

				var tk *token.Token

				{
					var (
						err  *docparse.SizeError
						err1 *docparse.DepthError
						err2 *docparse.CharacterError
					)

					switch {
					case errors.As(f.Err, &err):
						tk = err.Token
					case errors.As(f.Err, &err1):
						tk = err1.Token
					case errors.As(f.Err, &err2):
						tk = err2.Token
					default:
						require.Failf(t, "unexpected failure", "%T", f.Err)
					}
				}

				require.NotNil(t, tk)
				assert.Equal(t, tc.at[i], position.NewFromToken(tk))
			}
		})
	}
}

func TestParseWithoutComments(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The keys of the root mapping of the first document.
		want []string
	}{
		"a text without comments parses as Parse parses it": {
			input: stringtest.LinesLF("a: 1", "b: [x, y]"),
			want:  []string{"a", "b"},
		},
		"a comment line after a converting tag before an anchor": {
			// The parser in internal/yamlparse reads the key q. Go-yaml's
			// own parser leaves it out.
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
			want:  []string{"p", "q"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := docparse.ParseWithoutComments(tokens.Tokenize(tc.input))
			require.Empty(t, r.Failures)

			mapping, ok := r.File.Docs[0].Body.(*ast.MappingNode)
			require.True(t, ok, "got %T", r.File.Docs[0].Body)

			got := make([]string, len(mapping.Values))
			for i, e := range mapping.Values {
				got[i] = e.Key.String()
			}

			assert.Equal(t, tc.want, got)
		})
	}
}
