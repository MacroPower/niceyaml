package edit_test

import (
	"context"
	"errors"
	"math"
	"runtime"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestNode_Set(t *testing.T) {
	t.Parallel()

	aliasKey := yamltest.FirstDocument(t, "x: &a k\n*a : c\n").AST()
	aliasKeyMapping, ok := aliasKey.(*ast.MappingNode)
	require.True(t, ok)

	aliasFlowKey := yamltest.FirstDocument(t, "x: &a k\ny: {*a : c}\n").AST()

	namedTag := yamltest.FirstDocument(t, "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n").AST()
	namedTagMapping, ok := namedTag.(*ast.MappingNode)
	require.True(t, ok)

	namedTagValue := namedTagMapping.Values[0].Value

	// Go-yaml's parser reads the tag shorthand "!café" as a local tag.
	badTagFile, err := parser.ParseBytes([]byte("!café v\n"), 0)
	require.NoError(t, err)

	badTagNode, ok := badTagFile.Docs[0].Body.(*ast.TagNode)
	require.True(t, ok)

	undeclaredHandle := "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b, and the parser of niceyaml refuses " +
		"the edited text: no %TAG directive declares the tag handle !e!"

	dupFile, err := niceyaml.NewSourceFromString("a: 1\na: 2\n", niceyaml.WithAllowDuplicateKeys(true)).File()
	require.NoError(t, err)

	dupKeys := dupFile.Docs[0].Body
	dupRefusal := "test.yaml:1:4: $.x: cafe.jacobcolvin.com/v1 cannot write the value of $.x: the encoder's " +
		"marshaler of *ast.MappingNode writes a mapping that repeats the key a, which YAML does not allow"

	anchorRefusal := "test.yaml:1:4: $.x: cafe.jacobcolvin.com/v1 sets $.x to a value whose YAML " +
		"holds the anchor &a, and cafe does not write anchors or aliases"

	tcs := map[string]struct {
		value  any
		before string
		path   paths.Path
		opts   []edit.SetOption
		// A second Set gives the key thenKey below path the value
		// thenValue, when thenKey is set.
		thenKey   string
		thenValue any
		want      string
		err       string
		// The text of a reference document of the document, or "".
		ref string
		// Whether the Source allows duplicate keys.
		dup bool
		// Whether err matches edit.ErrEngine.
		engine bool
		// Whether err matches edit.ErrValue and encoder.ErrEncode.
		encode bool
		// Whether err holds a niceyaml.PanicError, because the Set panics
		// and the Apply recovers the panic.
		panicked bool
	}{
		"AST node with an alias key": {
			// The encoder writes a space after the alias, as in "*a : c",
			// and the check reads that YAML too. So the Set refuses the
			// anchor of the YAML, as for any other value. The MarshalYAML
			// method of the node writes "*a: c", which go-yaml's parser
			// refuses, because YAML reads it as the alias of "a:".
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  aliasKey,
			err:    anchorRefusal,
		},
		"AST node with an alias key inside an interface": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]any{"k": aliasKey},
			err:    anchorRefusal,
		},
		"AST node with an alias key in a map of mapping nodes": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]*ast.MappingNode{"k": aliasKeyMapping},
			err:    anchorRefusal,
		},
		"AST node with an alias key in a flow mapping": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  aliasFlowKey,
			err:    anchorRefusal,
		},
		"AST node with an alias key in a flow mapping inside an interface": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]any{"k": aliasFlowKey},
			err:    anchorRefusal,
		},
		"AST node with a comment on an item of a flow sequence": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  yamltest.FirstDocument(t, "[a # c\n  , 1]\n").AST(),
			want:   "x: [a, 1]\n",
		},
		"AST node with a comment above the second entry of a flow mapping": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			// The YAML of the encoder's marshaler holds the comment, which
			// places the entry below it.
			value: yamltest.FirstDocument(t, "{a: 1,\n # h\n b: 2}\n").AST(),
			err: "test.yaml:1:4: $.x: cafe.jacobcolvin.com/v1 sets $.x to a value whose YAML " +
				"holds a comment inside a flow collection, and cafe does not write comments inside flow collections",
		},
		"AST node that repeats a key": {
			// The check names the marshaler that the encoder gives the
			// node, which writes the YAML that the check reads.
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  dupKeys,
			err:    dupRefusal,
		},
		"AST node that repeats a key inside an interface": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]any{"k": dupKeys},
			err:    dupRefusal,
		},
		"nil AST node inside an interface": {
			// The encoder writes a nil node of a type that it gives a
			// marshaler as null, and the check reads it as null too.
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]any{"k": (*ast.MappingNode)(nil)},
			want:   "x:\n  k: null\n",
		},
		"nil AST node in a field of type ast.Node": {
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value: struct {
				Node ast.Node `yaml:"node"`
			}{Node: (*ast.DocumentNode)(nil)},
			want: "x:\n  node: null\n",
		},
		"item with a tag that ends the text": {
			// The value replaces the tag, which ends the text.
			before: "- !t",
			path:   paths.MustParse("$[0]"),
			value:  "y",
			want:   `- "y"`,
		},
		"value after a double-quoted scalar with a tab": {
			// Go-yaml's lexer skips the line break after the scalar, which
			// moves the tokens after it, and its parser refuses the text.
			// The check reads the text as YAML does.
			before: "a: \"x\ty\"\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: \"x\ty\"\nb: 2\n",
		},
		"value after a value after a tab after an anchor": {
			// Go-yaml's lexer reads the anchor "x1" on an empty value, so
			// it does not find the anchor that b aliases. The check reads
			// the text as YAML does.
			before: "a: &x\t1\nb: *x\nc: 1\n",
			path:   paths.Doc().Child("c"),
			value:  2,
			want:   "a: &x\t1\nb: *x\nc: 2\n",
		},
		"value after a plain value with a tab inside it": {
			// Go-yaml's lexer drops the tab from the value. The check
			// reads the text as YAML does.
			before: "a: b\tc\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: b\tc\nb: 2\n",
		},
		"value after a single-quoted value with a tab before a line break": {
			// Go-yaml's lexer keeps the tab in the value. The check reads
			// the text as YAML does.
			before: "a: 'b\t\n  c'\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: 'b\t\n  c'\nb: 2\n",
		},
		"value after a single-quoted value with an escaped quote that opens a line": {
			// Go-yaml's lexer drops the space after the escaped quote. The
			// check reads the text as YAML does.
			before: "a: 'b\n  '' c'\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: 'b\n  '' c'\nb: 2\n",
		},
		"value after a double-quoted value with an escaped space before a line break": {
			// Go-yaml's lexer drops the escaped space. The check reads the
			// text as YAML does.
			before: "a: \"b\\x20\n  c\"\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: \"b\\x20\n  c\"\nb: 2\n",
		},
		"value after a double-quoted value with a space before an escaped line break and an empty line": {
			// Go-yaml's lexer drops the space. The check reads the text as
			// YAML does.
			before: "a: \"b \\\n\n  c\"\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: \"b \\\n\n  c\"\nb: 2\n",
		},
		"value after a key after a tab in a flow mapping": {
			// Go-yaml's lexer refuses the key after the tab as a key
			// indented by a tab. The check reads the text as YAML does.
			before: "{\tb: 2, c: 3}\n",
			path:   paths.Doc().Child("c"),
			value:  4,
			want:   "{\tb: 2, c: 4}\n",
		},
		"value after a quoted key with a tab before its colon": {
			// Go-yaml's lexer refuses the ":" after the tab. The check
			// reads the text as YAML does.
			before: "\"a\"\t: 1\nb: 2\n",
			path:   paths.Doc().Child("b"),
			value:  3,
			want:   "\"a\"\t: 1\nb: 3\n",
		},
		"value after a flow sequence key with a tab before its colon": {
			// Go-yaml's lexer refuses the ":" after the tab. The check
			// reads the text as YAML does.
			before: "{[a]\t: 1, b: 2}\n",
			path:   paths.Doc().Child("b"),
			value:  3,
			want:   "{[a]\t: 1, b: 3}\n",
		},
		"value after a flow mapping key with a tab before its colon": {
			before: "m:\n  x: {{a: b}\t: 1}\n  b: 2\n",
			path:   paths.Doc().Child("m").Child("b"),
			value:  3,
			want:   "m:\n  x: {{a: b}\t: 1}\n  b: 3\n",
		},
		"value after an explicit key without a value in a flow sequence": {
			// Go-yaml's parser refuses the explicit key without a value.
			// The check reads the text as YAML does.
			before: "a: [? x]\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: [? x]\nb: 2\n",
		},
		"value after a map tag before an anchor": {
			// Go-yaml's parser refuses the anchor after the tag. The check
			// reads the text as YAML does.
			before: "a: !!map &x {k: v}\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: !!map &x {k: v}\nb: 2\n",
		},
		"value inside a mapping with a map tag before its anchor": {
			before: "a: !!map &x\n  k: v\nb: *x\n",
			path:   paths.Doc().Child("a").Child("k"),
			value:  "w",
			want:   "a: !!map &x\n  k: w\nb: *x\n",
		},
		"mapping with a map tag before its anchor and a comment after them": {
			// The Set keeps the anchor and the line comment, as it keeps
			// them after "&x !!map", and drops the tag, as it drops any
			// tag.
			before: "a: !!map &x # old\n  k: v\nb: *x\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]int{"z": 1},
			want:   "a: &x # old\n  z: 1\nb: *x\n",
		},
		"anchored value after a tab after its anchor": {
			// The Set replaces the tab and 1, as it replaces a space
			// and 1.
			before: "a: &x\t1\nb: *x\n",
			path:   paths.Doc().Child("a"),
			value:  2,
			want:   "a: &x 2\nb: *x\n",
		},
		"value after an anchor after a tab after a tag": {
			// Go-yaml's lexer reads the tab and the anchor into the tag,
			// so it does not find the anchor that b aliases. The check
			// reads the text as YAML does.
			before: "a: !t\t&x 1\nb: *x\nc: 1\n",
			path:   paths.Doc().Child("c"),
			value:  2,
			want:   "a: !t\t&x 1\nb: *x\nc: 2\n",
		},
		"value of an anchor whose name starts with an exclamation mark": {
			// Go-yaml's lexer reads the name as a tag, so it reads the 7
			// as a string.
			before: "k: &!r x\n",
			path:   paths.Doc().Child("k"),
			value:  7,
			want:   "k: &!r 7\n",
		},
		"value after a literal block scalar after a tab after a tag": {
			// Go-yaml's lexer reads the tab and the "|" into the tag.
			before: "a: !!str\t|\n  x\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: !!str\t|\n  x\nb: 2\n",
		},
		"value after a tag directive whose words tabs separate": {
			// Go-yaml's lexer reads the directive as one unknown word, so
			// it drops the directive and reads a as the integer 0. The
			// check reads the text as YAML does.
			before: "%TAG\t!!\ttag:example.com,2000:app/\n---\na: !!int 1 - 3\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "%TAG\t!!\ttag:example.com,2000:app/\n---\na: !!int 1 - 3\nb: 2\n",
		},
		"value after a directive that holds a quote": {
			// Go-yaml's lexer opens a quoted scalar at the quote, and its
			// parser refuses the "---" inside that scalar. The check reads
			// the text as YAML does.
			before: "%FOO a 'x\n---\na: 1\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "%FOO a 'x\n---\na: 1\nb: 2\n",
		},
		"value after a tab after a tag": {
			// The Set replaces the tag, the tab, and 5, as it does after a
			// space.
			before: "a: !!int\t5\nb: 1\n",
			path:   paths.Doc().Child("a"),
			value:  6,
			want:   "a: 6\nb: 1\n",
		},
		"value after a double-quoted scalar of two lines with a tab on its first line": {
			// The text after the tab on its line makes go-yaml's lexer
			// skip the line break after the closing quote on the next
			// line.
			before: "a: \"x\tz\n  y\"\nb: 1\n",
			path:   paths.Doc().Child("b"),
			value:  2,
			want:   "a: \"x\tz\n  y\"\nb: 2\n",
		},
		"string of several lines at the end of a document before a comment line deeper than its text": {
			// The comment line above the next "---" belongs to the next
			// document, so the Set writes the new entry above it. The Set
			// indents the lines of the block scalar one space past the
			// comment line.
			before: stringtest.LinesLF("a:", "  b: 1", "    # d", "---", "y: 3"),
			path:   paths.MustParse("$.a.c"),
			value:  "x\n",
			want:   stringtest.LinesLF("a:", "  b: 1", "  c: |", "     x"),
		},
		"string of several lines in place of the last value of a document before a comment line deeper than its text": {
			// The Set indents the lines of the block scalar one space past
			// the comment line of the next document, as at the end of a
			// file.
			before: stringtest.LinesLF("a: 1", "    # d", "---", "y: 3"),
			path:   paths.Doc().Child("a"),
			value:  "x\n",
			want:   stringtest.LinesLF("a: |", "     x"),
		},
		"string of several lines in a new last item before a comment line of the next document deeper than its text": {
			// The Set indents the lines of the block scalar one space past
			// the comment line of the next document.
			before: stringtest.LinesLF("s:", "  - 1", "      # d", "---", "y: 3"),
			path:   paths.MustParse("$.s[1]"),
			value:  "x\n",
			want:   stringtest.LinesLF("s:", "  - 1", "  - |", "       x"),
		},
		"string with blank lines at the end of a document before a later document": {
			// The block scalar takes the place of the blank lines.
			before: stringtest.LinesLF("a: 1", "", "", "---", "y: 3"),
			path:   paths.Doc().Child("b"),
			value:  "q\n\n",
			want:   stringtest.LinesLF("a: 1", "b: |+", "  q", ""),
		},
		"string with a line of spaces": {
			// A block scalar reads the spaces of a line of spaces alone
			// past its indent, so the line keeps them.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  "a\n \nb\n",
			want:   stringtest.LinesLF("a: |", "  a", "   ", "  b"),
		},
		"string with a line of spaces in a new entry": {
			before: "a: 1\n",
			path:   paths.Doc().Child("b"),
			value:  "a\n \nb\n",
			want:   stringtest.LinesLF("a: 1", "b: |", "  a", "   ", "  b"),
		},
		"string with a line of spaces in a nested mapping": {
			before: stringtest.LinesLF("m:", "  a: 1"),
			path:   paths.MustParse("$.m.a"),
			value:  "a\n \nb\n",
			want:   stringtest.LinesLF("m:", "  a: |", "    a", "     ", "    b"),
		},
		"string with a line of spaces in an item": {
			before: "- 1\n",
			path:   paths.Doc().Index(0),
			value:  "a\n \nb\n",
			want:   stringtest.LinesLF("- |", "  a", "   ", "  b"),
		},
		"string with a line of spaces before the blank lines that it keeps": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  "x\n \n\n",
			want:   stringtest.LinesLF("a: |+", "  x", "   ", ""),
		},
		"string with a line of spaces in a text of carriage returns and line feeds": {
			before: "a: 1\r\nb: 2\r\n",
			path:   paths.Doc().Child("a"),
			value:  "a\n \nb\n",
			want:   "a: |\r\n  a\r\n   \r\n  b\r\nb: 2\r\n",
		},
		"string with a line of spaces before a comment line that its lines go past": {
			// The Set indents the lines one space past the comment line,
			// the line of spaces too, so the scalar does not take the
			// comment line.
			before: stringtest.LinesLF("a: 1", "   # d", "b: 2"),
			path:   paths.Doc().Child("a"),
			value:  "a\n \nb\n",
			want:   stringtest.LinesLF("a: |", "    a", "     ", "    b", "   # d", "b: 2"),
		},
		"value of a key without a value in a flow mapping": {
			// Control: the Set writes a ":" right after the key and the
			// value after it.
			before: "{a, b: 1}\n",
			path:   paths.Doc().Child("a"),
			value:  "v",
			want:   "{a: v, b: 1}\n",
		},
		"entry after a block scalar key without a value": {
			before: stringtest.LinesLF("? |", "  k"),
			path:   paths.Doc().Child("z"),
			value:  1,
			err:    "test.yaml:1:1: $.'k\\n': cafe.jacobcolvin.com/v1 sets $.z, which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"key that a lookup through a merge key finds in an entry with an explicit key": {
			// The lookup of p meets the merge key and the explicit key at
			// one step, and the explicit key comes first in the text.
			before: stringtest.LinesLF("p0: &x0", "  ? p", "  : {k: 1}", "<<: [*x0, *x0]"),
			path:   paths.MustParse("$.p.z"),
			value:  1,
			err:    "test.yaml:2:3: $.p0.p: cafe.jacobcolvin.com/v1 sets $.p.z, which reaches an entry with an explicit key",
		},
		"key below a scalar that an alias of an explicit key reads from the value of a merge key": {
			// The path fails at the scalar 2. The step of r3 meets the
			// explicit key and, through the alias, the value of the merge
			// key. The merge key comes first in the text.
			before: stringtest.LinesLF("<<: &x0 {b: 2}", "? r3", ": *x0"),
			path:   paths.MustParse("$.r3.b.z"),
			value:  1,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.r3.b.z, which goes through a merge key whose value has an anchor",
		},
		"key below an explicit key that a later step looks up through a merge key": {
			// Control: the step of r1 meets the explicit key before the
			// step of c looks c up through the merge key.
			before: stringtest.LinesLF("r0: &x0", "  <<: {c: {a: 2}}", "? r1", ": *x0"),
			path:   paths.MustParse("$.r1.c.z"),
			value:  1,
			err:    "test.yaml:3:1: $.r1: cafe.jacobcolvin.com/v1 sets $.r1.c.z, which reaches an entry with an explicit key",
		},
		"key that an explicit merge key brings in": {
			// The explicit "<<" key is a merge key, so the path reaches
			// the entry that it brings in.
			before: stringtest.LinesLF("s: &s {a: 1}", "m:", "  ? <<", "  : *s", "  b: 2"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			err:    "test.yaml:3:3: $.m: cafe.jacobcolvin.com/v1 sets $.m.a, which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"key beside an explicit merge key": {
			before: stringtest.LinesLF("s: &s {a: 1}", "m:", "  ? <<", "  : *s", "  b: 2"),
			path:   paths.MustParse("$.m.b"),
			value:  3,
			want:   stringtest.LinesLF("s: &s {a: 1}", "m:", "  ? <<", "  : *s", "  b: 3"),
		},
		"value of a key << and a colon at the end of the text": {
			before: "<<::",
			path:   paths.Doc().Child("<<:"),
			value:  7,
			want:   "<<:: 7",
		},
		"mapping in place of a mapping under a << key with a tab after its colon": {
			before: stringtest.LinesLF("<<:\t", "  x: q"),
			path:   paths.MustParse("$.<<"),
			value:  map[string]int{"z": 1},
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.<<, which goes through a merge key that merges a mapping written in place, and cafe does not edit through such a merge key",
		},
		"scalar in place of a mapping under a << key with a tab after its colon": {
			before: stringtest.LinesLF("<<:\t", "  x: q"),
			path:   paths.MustParse("$.<<"),
			value:  5,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.<<, which goes through a merge key that merges a mapping written in place, and cafe does not edit through such a merge key",
		},
		"scalar in place of an empty value of a << key with a tab after its colon": {
			before: stringtest.LinesLF("<<:\t", "b: 1"),
			path:   paths.MustParse("$.<<"),
			value:  5,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.<<, which changes the keys of a merge through a merge key without a value, and cafe does not change the keys of such a merge",
		},
		"first entry of an empty flow mapping of a << key after a tab": {
			before: stringtest.LinesLF("<<:\t{}", "b: 1"),
			path:   paths.Doc().Child("<<").Child("z"),
			value:  1,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.<<.z, which changes the keys of a merge through a merge key that merges a mapping written in place, and cafe does not change the keys of such a merge",
		},
		"mapping over a scalar of a << key after a tab": {
			before: stringtest.LinesLF("<<:\tx", "b: 1"),
			path:   paths.Doc().Child("<<"),
			value:  map[string]int{"k": 1},
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.<<, which changes the keys of a merge through a merge key whose value is a scalar, and cafe does not change the keys of such a merge",
		},
		"scalar in place of an empty value with a tab and a comment after its colon": {
			// The Set writes the value after the tab, and a space parts it
			// from the comment.
			before: stringtest.LinesLF("k:\t# c", "z: 1"),
			path:   paths.Doc().Child("k"),
			value:  5,
			want:   stringtest.LinesLF("k:\t5 # c", "z: 1"),
		},
		"string in place of an empty value with a tab and a comment after its colon": {
			before: stringtest.LinesLF("k:\t# c", "z: 1"),
			path:   paths.Doc().Child("k"),
			value:  "x",
			want:   stringtest.LinesLF("k:\tx # c", "z: 1"),
		},
		"flow sequence in place of an empty value with a tab and a comment after its colon": {
			before: stringtest.LinesLF("k:\t# c", "z: 1"),
			path:   paths.Doc().Child("k"),
			value:  []int{1, 2},
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("k:\t[1, 2] # c", "z: 1"),
		},
		"block sequence in place of an empty value with a tab and a comment after its colon": {
			// The Set keeps the tab and the comment on the line of the
			// key.
			before: stringtest.LinesLF("k:\t# c", "z: 1"),
			path:   paths.Doc().Child("k"),
			value:  []int{1, 2},
			want:   stringtest.LinesLF("k:\t# c", "  - 1", "  - 2", "z: 1"),
		},
		"scalar in place of an empty item with a tab and a comment after its dash": {
			before: stringtest.LinesLF("-\t# c", "- 2"),
			path:   paths.Doc().Index(0),
			value:  1,
			want:   stringtest.LinesLF("-\t1 # c", "- 2"),
		},
		"scalar in place of an empty value with two tabs and a comment after its colon": {
			// A control: the second tab parts the value from the comment.
			before: stringtest.LinesLF("k:\t\t# c", "z: 1"),
			path:   paths.Doc().Child("k"),
			value:  5,
			want:   stringtest.LinesLF("k:\t5\t# c", "z: 1"),
		},
		"new key after a tag alone at the end of a mapping": {
			// The tag keeps its null, and the new line stands beside a, as
			// YAML reads it.
			before: stringtest.LinesLF("a: !t"),
			path:   paths.Doc().Child("b"),
			value:  9,
			want:   stringtest.LinesLF("a: !t", "b: 9"),
		},
		"new key after a tag alone at the end of a mapping in a mapping": {
			before: stringtest.LinesLF("m:", "  x:", "    a: !GetAZs"),
			path:   paths.MustParse("$.m.nk"),
			value:  9,
			want:   stringtest.LinesLF("m:", "  x:", "    a: !GetAZs", "  nk: 9"),
		},
		"new key after a block scalar that ends with a line of spaces, in a text without a final newline": {
			// The new key gives the line of spaces a line break, which
			// changes the string of the scalar.
			before: stringtest.JoinLF("a: |+", "  x", "", "   "),
			path:   paths.Doc().Child("b"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 adds lines after this block scalar, which ends the text without a line break, so it changes the string of the scalar, when it sets $.b",
		},
		"new key after a block scalar with keep chomping without text": {
			// Go-yaml's lexer refuses this text, so the check parses the
			// tokenizer's tokens.
			before: stringtest.LinesLF("a: 1", "x: |+"),
			path:   paths.Doc().Child("z"),
			value:  1,
			want:   stringtest.LinesLF("a: 1", "x: |+", "z: 1"),
		},
		"new key after a block scalar with keep chomping that holds an empty line alone": {
			// Go-yaml's lexer refuses this text, so the check parses the
			// tokenizer's tokens.
			before: stringtest.LinesLF("a: 1", "x: |+", ""),
			path:   paths.Doc().Child("z"),
			value:  1,
			want:   stringtest.LinesLF("a: 1", "x: |+", "", "z: 1"),
		},
		"new key after a block scalar with keep chomping that holds an empty line alone, with CRLF": {
			// A control: go-yaml's parser reads a key after such a scalar
			// in a text with "\r\n" line breaks.
			before: stringtest.LinesCRLF("a: 1", "x: |+", ""),
			path:   paths.Doc().Child("z"),
			value:  1,
			want:   stringtest.LinesCRLF("a: 1", "x: |+", "", "z: 1"),
		},
		"literal scalar with \"\\r\\n\" lines that a marshaler writes": {
			// The encoder writes the string of the block, so the block
			// takes the line breaks of the document.
			before: "a: 1\r\n",
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("|\r\n  p\r\n  q\r\n"),
			want:   stringtest.LinesCRLF("a: |", "  p", "  q"),
		},
		"folded scalar with \"\\r\\n\" lines that a marshaler writes in a mapping": {
			// The encoder writes the string of the block as a literal
			// block.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("x: >\r\n  p\r\n  q\r\n"),
			want:   stringtest.LinesLF("a:", "  x: |", "    p q"),
		},
		"literal scalar with \"\\r\\n\" lines that a marshaler writes in a block sequence in a flow mapping": {
			// The encoder writes the block sequence in flow style and the
			// string of the block in double quotes.
			before: "a: 1\r\n",
			path:   paths.Doc().Child("a"),
			value: struct {
				M map[string]yamlMarshaler `yaml:"m,flow"`
			}{M: map[string]yamlMarshaler{"k": "- |\r\n  p\r\n  q\r\n"}},
			want: stringtest.LinesCRLF("a:", `  m: {k: ["p\nq\n"]}`),
		},
		"literal scalar with an indentation indicator that a marshaler writes in a block sequence in a flow mapping": {
			// The encoder writes the block sequence in flow style and the
			// string of the block in double quotes, without the
			// indentation indicator.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value: struct {
				M map[string]yamlMarshaler `yaml:"m,flow"`
			}{M: map[string]yamlMarshaler{"k": "- |2\r\n   p\r\n  q\r\n"}},
			want: stringtest.LinesLF("a:", `  m: {k: [" p\nq\n"]}`),
		},
		"Go string that ends with two line breaks": {
			// A control: the encoder writes the block scalar with keep
			// chomping, and the Set keeps it.
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  "p\n\n",
			want:   stringtest.LinesLF("a: 1", "z: |+", "  p", ""),
		},
		"Go string that YAML reads as a float without quotes": {
			// Go-yaml reads 1e3 as a string, and YAML reads it as a float.
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  "1e3",
			want:   stringtest.LinesLF("a: 1", `z: "1e3"`),
		},
		"Go string that YAML reads as an infinity without quotes": {
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  "+.inf",
			want:   stringtest.LinesLF("a: 1", `z: "+.inf"`),
		},
		"Go string of a hexadecimal number in capitals": {
			// A control: YAML reads 0X1F as a string, as go-yaml does.
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  "0X1F",
			want:   stringtest.LinesLF("a: 1", "z: 0X1F"),
		},
		"Go string key that YAML reads as a float without quotes": {
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  map[string]int{"-1E+3": 1},
			want:   stringtest.LinesLF("a: 1", "z:", `  "-1E+3": 1`),
		},
		"block scalar of the user whose last line ends with a space under strip chomping": {
			// The spaces at the end of the last line belong to the scalar,
			// so the new value replaces them.
			before: stringtest.LinesLF("a: |-", "  x ", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "z",
			want:   stringtest.LinesLF("a: z", "b: 1"),
		},
		"block scalar of the user with a comment on its header whose last line ends with a space": {
			before: stringtest.LinesLF("a: |-   # c", "  x ", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "z",
			want:   stringtest.LinesLF("a: z # c", "b: 1"),
		},
		"mapping with \"\\r\\n\" lines that a marshaler writes": {
			// Control: the encoder writes the mapping with "\n" lines, and
			// the new lines take the line breaks of the file.
			before: "a: 1\r\n",
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("x: 1\r\ny: 2\r\n"),
			want:   "a:\r\n  x: 1\r\n  y: 2\r\n",
		},
		"float that go-yaml's encoder writes in an exponent form": {
			// Go-yaml's encoder writes 1e+06, which its decoder reads as a
			// string, so the encode writes a decimal point into it.
			before: "replicas: 3\n",
			path:   paths.Doc().Child("replicas"),
			value:  1000000.0,
			want:   "replicas: 1.0e+06\n",
		},
		"float that go-yaml's encoder writes in an exponent form in a flow sequence": {
			before: "l: [1]\n",
			path:   paths.MustParse("$.l[0]"),
			value:  1000000.0,
			want:   "l: [1.0e+06]\n",
		},
		"map with an array key, which go-yaml's encoder writes as a collection key": {
			// The encoder writes the key as the collection key "? [1, 2]",
			// which does not read back as the array.
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[[2]int]string{{1, 2}: "x"},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type [2]int as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"map with a struct key, which go-yaml's encoder writes as a collection key": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[struct{ X, Y int }]string{{1, 2}: "x"},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type struct { X int; Y int } as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"map with a go-yaml MapItem key, which go-yaml's encoder writes as a collection key": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[yaml.MapItem]int{{Key: "a", Value: "b"}: 1},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type yaml.MapItem as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"map with an array key inside a slice": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  []any{1, map[[1]string]int{{"a"}: 1}},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type [1]string as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"YAML marshaler that ends in a tag alone above a key of its mapping": {
			// The tag holds a null, and the entry of z stands beside a, as
			// a decode reads the YAML of the marshaler.
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value:  map[string]any{"a": yamlMarshaler("k1: !t"), "z": 1},
			want:   "x:\n  a:\n    k1: !t \n  z: 1\n",
		},
		"struct field with an anchor on an empty slice": {
			// The encoder writes the empty sequence on the line of its
			// anchor, as in "a: &a []", and the Set refuses the anchor.
			before: "x: 1\n",
			path:   paths.Doc().Child("x"),
			value: struct {
				A []string `yaml:"a,anchor"`
			}{A: []string{}},
			err: anchorRefusal,
		},
		"map of any keys with an array key": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[any]int{"a": 1, [2]int{1, 2}: 2},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type [2]int as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"map with a key whose MarshalYAML fails": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[failingMarshaler]int{1: 1},
			err:    "1:4: $.v: cafe.jacobcolvin.com/v1 cannot write the value of $.v: value does not encode: the marshaler fails",
			encode: true,
		},
		"map with a key whose MarshalText writes a string": {
			// Control: the encoder writes the text of the key.
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[textMarshaler]int{"k": 1},
			want:   stringtest.LinesLF("v:", "  k: 1"),
		},
		"small float that go-yaml's encoder writes in an exponent form": {
			before: "replicas: 3\n",
			path:   paths.Doc().Child("replicas"),
			value:  1e-5,
			want:   "replicas: 1.0e-05\n",
		},
		"large float in a new entry that go-yaml's encoder writes in an exponent form": {
			before: "replicas: 3\n",
			path:   paths.MustParse("$.scale.max"),
			value:  map[string]any{"x": -1e20},
			want:   stringtest.LinesLF("replicas: 3", "scale:", "  max:", "    x: -1.0e+20"),
		},
		"mapping with a key that holds a colon in place of a scalar": {
			// Go-yaml reads the key of a block mapping up to the ": ".
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]any{"x:y": 1.0},
			want:   stringtest.LinesLF("a:", "  x:y: 1.0"),
		},
		"mapping with a key that holds a colon in flow style": {
			// Go-yaml's flow encoder quotes the key, because without
			// quotes go-yaml reads it as a key and a value.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]any{"x:y": 1.0},
			opts:   []edit.SetOption{edit.Flow()},
			want:   "a: {\"x:y\": 1.0}\n",
		},
		"mapping with a key that holds a colon as a new item of a flow sequence": {
			before: "s: [1]\n",
			path:   paths.MustParse("$.s[1]"),
			value:  map[string]any{"x:y": 1.0},
			want:   "s: [1, {\"x:y\": 1.0}]\n",
		},
		"byte slice, which go-yaml's encoder writes as a sequence": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  []byte("hi"),
			want:   stringtest.LinesLF("a:", "  - 104", "  - 105"),
		},
		"time in a new entry": {
			// Go-yaml's encoder writes a time.Time as a plain timestamp.
			before: "a: 1\n",
			path:   paths.Doc().Child("x"),
			value:  time.Date(2001, 12, 14, 21, 59, 43, 1e8, time.UTC),
			want:   "a: 1\nx: 2001-12-14T21:59:43.1Z\n",
		},
		"time in a new entry of a flow mapping": {
			// A time.Time is not a Go string, so its flow text is the text
			// of the encoder too.
			before: "a: {b: 1}\n",
			path:   paths.MustParse("$.a.x"),
			value:  time.Date(2001, 12, 14, 21, 59, 43, 1e8, time.UTC),
			want:   "a: {b: 1, x: 2001-12-14T21:59:43.1Z}\n",
		},
		"mapping of a time and a string in a new item of a flow sequence": {
			// The string takes the text of go-yaml's flow encoder, and the
			// time keeps the text of the encoder.
			before: "a: [1]\n",
			path:   paths.MustParse("$.a[1]"),
			value:  map[string]any{"t": time.Date(2001, 12, 14, 21, 59, 43, 1e8, time.UTC), "s": "x:y"},
			want:   "a: [1, {s: \"x:y\", t: 2001-12-14T21:59:43.1Z}]\n",
		},
		"string that reads as a time": {
			// Go-yaml's encoder quotes a Go string, because without quotes
			// a decode reads it as a timestamp.
			before: "a: {b: 1}\n",
			path:   paths.MustParse("$.a.x"),
			value:  "2001-12-14T21:59:43.1Z",
			want:   "a: {b: 1, x: \"2001-12-14T21:59:43.1Z\"}\n",
		},
		"map that holds itself": {
			// The text of the map does not end, so the Set fails before
			// the encoder runs.
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  selfMap(),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"slice that holds itself": {
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  selfSlice(),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"pointer that holds itself": {
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  selfPointer(),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"struct that holds itself through a pointer field": {
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  selfStruct(),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"AST node that holds itself": {
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  selfNode(),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"map with a key that holds itself": {
			// The check asks the encoder for the node of the key, and the
			// encoder refuses the key.
			before: stringtest.LinesLF("a: 1", "b: x # c"),
			path:   paths.Doc().Child("b"),
			value:  map[*link]int{selfStruct(): 1},
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"new value that holds itself": {
			before: "a: {k: 1}\n",
			path:   paths.MustParse("$.a.z.y"),
			value:  selfMap(),
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a.z.y: it refers to itself",
		},
		"marshaler that returns a map that holds itself": {
			// The check calls the marshaler and reads the map that it
			// returns, whose text does not end.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  valueMarshaler{selfMap()},
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"context marshaler that returns a map that holds itself": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  contextMarshaler{selfMap()},
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"marshaler that returns its own value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  selfMarshaler(1),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"marshaler that returns a new pointer to an equal value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  &copyMarshaler{n: 1},
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: it refers to itself",
		},
		"marshalers that return values without end": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  countMarshaler(-1),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the marshalers of " +
				"edit_test.countMarshaler return values with marshalers more than 1,000 levels deep",
		},
		"chain of 1,000 marshalers": {
			// A control: the chain of the limit passes.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  countMarshaler(999),
			want:   stringtest.LinesLF("a: 1", "b: end"),
		},
		"chain of 1,001 marshalers": {
			// The chain does not hold a cycle, so the message names the
			// limit.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  countMarshaler(1000),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the marshalers of " +
				"edit_test.countMarshaler return values with marshalers more than 1,000 levels deep",
		},
		"marshalers that return values to an end": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  countMarshaler(3),
			want:   stringtest.LinesLF("a: 1", "b: end"),
		},
		"marshaler that returns a value with a marshaler": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  valueMarshaler{[]any{1, valueMarshaler{"x"}}},
			want:   stringtest.LinesLF("a: 1", "b:", "  - 1", "  - x"),
		},
		"marshalers that return new pointers to an end": {
			// Each marshaler returns pointers of its own, so the check does
			// not read a later one as a cycle.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  freshChain(50),
			want:   stringtest.LinesLF("a: 1", "b: end"),
		},
		"nil pointer with a marshaler": {
			// Go-yaml's encoder writes a nil pointer as null without a
			// call of its marshaler.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  (*copyMarshaler)(nil),
			want:   stringtest.LinesLF("a: 1", "b: null"),
		},
		"YAML marshaler": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: 1}"),
			want:   stringtest.LinesLF("a: 1", "b: {x: 1}"),
		},
		"context YAML marshaler": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  contextYAMLMarshaler("[1, 2]"),
			want:   stringtest.LinesLF("a: 1", "b: [1, 2]"),
		},
		"YAML marshaler that writes an anchor and its alias": {
			// The finder of the YAML of the value finds the anchor first.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: &x 1, y: *x}"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, and cafe does not write anchors or aliases",
		},
		"text marshaler": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  textMarshaler("*zz"),
			want:   stringtest.LinesLF("a: 1", `b: "*zz"`),
		},
		"YAML marshaler that writes an alias of an anchor that its text lacks": {
			// The program wrote the alias, so the problem is not the
			// document's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("*zz"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the alias *zz, and cafe does not write anchors or aliases",
		},
		"context YAML marshaler that writes an alias of an anchor that its text lacks": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  contextYAMLMarshaler("[1, *zz]"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the alias *zz, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes text that the parser of niceyaml refuses": {
			// The refusal is the engine's, whether YAML allows the text or
			// not.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: ["),
			err: "2:4: $.b: the parser of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: sequence end token ']' not found at 1:4 of that YAML",
			engine: true,
		},
		"YAML marshaler that writes a flow mapping that opens with a comma": {
			// Go-yaml's parser reads {a: 1}, but the parser of niceyaml
			// refuses the text, so the message names the parser of
			// niceyaml.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{, a: 1}"),
			err: "2:4: $.b: the parser of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: expected map entry, but found ',' at 1:2 of that YAML",
			engine: true,
		},
		"YAML marshaler that writes a tab in the indent of the last line of a block scalar": {
			// Go-yaml drops a tab that ends the input and reads {a:
			// "x\n"}, but the tokenizer of niceyaml refuses the tab. So
			// the message names the tokenizer of niceyaml.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: |\n  x\n\t"),
			err: "2:4: $.b: the tokenizer of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: found a tab character where an indentation space is expected at 2:3 of that YAML",
			engine: true,
		},
		"YAML marshaler that writes an anchor after the tag of an anchored value": {
			// Go-yaml's parser reads {a: b}, but the parser of niceyaml
			// refuses the second anchor.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: &x !t &y b"),
			err: "2:4: $.b: the parser of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: anchors cannot be used consecutively at 1:10 of that YAML",
			engine: true,
		},
		"YAML marshaler that writes an explicit collection key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("? [a]\n: 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, " +
				"and cafe does not write explicit keys",
		},
		"YAML marshaler that writes a flow collection key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a]: 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, " +
				"and cafe does not write explicit keys",
		},
		"YAML marshaler that writes an anchored and tagged key with a block scalar in a nested mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a:\n  &k !!str m: |\n    q\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &k, " +
				"and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchored key with a block scalar in a nested mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a:\n  &k m: |\n    q\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &k, " +
				"and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a mapping that repeats a key": {
			// YAML does not allow the text, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: 1\na: 2\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a mapping that repeats the key a, which YAML does not allow",
		},
		"YAML marshaler that writes a sequence entry on the line of a tag": {
			// Go-yaml's parser takes the text, but YAML does not allow it,
			// so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t - 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" on the line of a tag at 1:4 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a repeated key and a sequence entry on the line of a tag": {
			// The tokenizer refuses the "-" after the tag, so the parse
			// fails at that invalid token, also after the repeated key.
			// YAML allows neither, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: 1\na: 2\nb: !t - 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" on the line of a tag at 3:7 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a sequence entry in a flow collection": {
			// Go-yaml's parser takes the text, but YAML does not allow it,
			// so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: - 1}\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" in a flow collection at 1:5 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a dash on a key line below a value of a flow mapping": {
			// The tokenizer cuts the "-" out of the plain scalar at the
			// line of the key and refuses it. YAML does not allow it, so
			// the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{a: b", " - c: d}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" in a flow collection at 2:2 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a dash before a flow indicator": {
			// Go-yaml's parser reads the string "-", but YAML does not
			// allow the text, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: [1, -]}\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" before a flow indicator at 1:9 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a malformed verbatim tag": {
			// Go-yaml's parser reads the local tag "!<a", but YAML does
			// not allow the text, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!<a b"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a malformed tag at 1:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a malformed tag shorthand": {
			// Go-yaml's parser reads the local tag "!e!café", but YAML
			// does not allow a rune of the suffix, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!e!café v"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a malformed tag at 1:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a brace in a tag": {
			// Go-yaml's parser refuses the "{" in the tag, and YAML does
			// not allow it either, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!a{b v"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a malformed tag at 1:1 of that YAML, which YAML does not allow",
		},
		"AST node with a malformed tag shorthand": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  badTagNode,
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the encoder's " +
				"marshaler of *ast.TagNode writes a malformed tag at 1:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a malformed verbatim tag in a flow sequence": {
			// Go-yaml's parser refuses the text, and YAML does not allow
			// it either, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[!<a>x, y]"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a malformed tag at 1:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a question mark before a flow indicator": {
			// Go-yaml's parser reads the string "?", but YAML does not
			// allow the text, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: [1, ?]}\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "?" before a flow indicator at 1:9 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a flow indicator in a plain scalar of a flow sequence": {
			// Go-yaml's parser reads the string "b}", but YAML does not
			// allow the text, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a, b}]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a plain scalar that holds a flow indicator in a flow collection " +
				"at 1:5 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a flow indicator in the name of an anchor": {
			// Go-yaml's parser reads [1, 1], but YAML does not allow the
			// text, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[&x} 1, *x}]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes the name of an anchor or an alias that holds a flow indicator " +
				"at 1:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar in a flow sequence": {
			// Go-yaml's parser reads ["x", "a\n"], but YAML allows a block
			// scalar only in block context, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[x, |\n  a\n]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a block scalar in a flow collection " +
				"at 1:5 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar in a flow sequence that go-yaml refuses": {
			// Go-yaml's parser refuses the text at its second line, but
			// the block scalar already breaks YAML, so the problem is the
			// marshaler's and not the engine's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[x, ? >\n  a\n]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a block scalar in a flow collection " +
				"at 1:7 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a percent sign in a flow sequence": {
			// Go-yaml's parser refuses the "%" too, but YAML does not
			// allow the text, so the problem is the marshaler's and not
			// the engine's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[%x]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a directive in a flow collection " +
				"at 1:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a percent sign before a flow indicator in a flow sequence": {
			// YAML refuses the "}" as well, but the "%" comes first.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[%x, a}]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a directive in a flow collection " +
				"at 1:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a plain scalar that starts with a percent sign": {
			// Go-yaml's lexer reads the "%" on an indented line as text,
			// but YAML does not allow the text, so the problem is the
			// marshaler's and not the engine's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("x:\n  y: %z\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a plain scalar that starts with a "%" at 2:6 of that YAML, ` +
				"which YAML does not allow",
		},
		"YAML marshaler that writes a flow indicator in the name of an anchor that go-yaml refuses": {
			// Go-yaml's parser refuses the "]" after the name "x}", but
			// the name already breaks YAML, so the problem is the
			// marshaler's and not the engine's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[&x}]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes the name of an anchor or an alias that holds a flow indicator " +
				"at 1:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a dash before a flow indicator below an explicit key": {
			// YAML folds the line that starts with the "-" into the key
			// above it, and so does the Source. So the value holds an
			// explicit key, which cafe does not write.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{? x", " -}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an " +
				"explicit key, and cafe does not write explicit keys",
		},
		"YAML marshaler that writes a plain scalar on two lines of an explicit key": {
			// YAML folds the line that starts with the "-" into the key
			// above it, and so does the Source.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{? x", " - y}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an " +
				"explicit key, and cafe does not write explicit keys",
		},
		"YAML marshaler that writes a sequence entry after a key in a flow sequence": {
			// Go-yaml's parser refuses the "-", and so does the finder.
			// YAML does not allow it, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[x: - 1]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" in a flow collection at 1:5 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a sequence entry after an anchor in a flow sequence": {
			// Go-yaml's parser refuses the "-", and so does the finder.
			// YAML does not allow it, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[&x - 1]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" on the line of an anchor at 1:5 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a sequence entry on the line of an anchor": {
			// Go-yaml's parser refuses the "-", and so does the finder.
			// YAML does not allow it, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: &x - 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "-" on the line of an anchor at 1:7 of that YAML, which YAML does not allow`,
		},
		"YAML marshaler that writes a plain scalar on two lines of a flow mapping": {
			// YAML folds the line that starts with the "-" into the scalar
			// above it, and so does the encoder.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: y", " - z}")),
			want:   stringtest.LinesLF("a: 1", "b: {x: y - z}"),
		},
		"YAML marshaler that writes a key on a line that continues a value of a flow mapping": {
			// Go-yaml's parser reads {x: "y z: w"}, but YAML ends the
			// value at the ":" of z, so the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: y", "    z: w}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:5 of that YAML",
		},
		"YAML marshaler that writes a key on two lines of a flow sequence": {
			// Go-yaml's parser reads a pair of the key "x y", but YAML
			// does not take a key on two lines in a flow sequence. So the
			// problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x", " y: z]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		// YAML does not let the plain value of a flow mapping entry or of
		// a pair in a flow sequence hold a key. So the problem is the
		// marshaler's.
		"YAML marshaler that writes a key in the value of a flow mapping entry": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: a: b, y: c}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a key in the value of the last flow mapping entry": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: a: b}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a key on the line of the value of a flow mapping entry": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{a: b c: d, e: f}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a key in the tagged value of a flow mapping entry": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: !t a: b, y: c}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:8 of that YAML",
		},
		"YAML marshaler that writes a key in the tagged value of the last flow mapping entry": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: !t a: b}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:8 of that YAML",
		},
		"YAML marshaler that writes a key in the value of a flow mapping entry before a comment": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: a: b, y: c} # c"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a key in the value of a flow mapping entry below a comment": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("# c\n{x: a: b, y: c}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a flow mapping cannot hold " +
				"an implicit key at 2:5 of that YAML",
		},
		"YAML marshaler that writes a colon after the value of a pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a: b:]"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a pair in a flow sequence cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a colon as the value of a pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a: :]"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: a value of a pair in a flow sequence cannot hold " +
				"an implicit key at 1:5 of that YAML",
		},
		// YAML holds one key in a single pair of a flow sequence, so the
		// parser refuses the second key of each of these texts. The
		// problem is the marshaler's.
		"YAML marshaler that writes a key below a plain value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", " c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a quoted value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: 'b'", " c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a flow sequence value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: [x]", " c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a key without a value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a:", " c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key indented below a key without a value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a:", "  c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:3 of that YAML",
		},
		"YAML marshaler that writes a key on a line that continues a value of a flow mapping with a comment": {
			// The comment does not cause the refusal, so the problem is
			// still the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: y", "    z: w} # c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:5 of that YAML",
		},
		// A comment ends a plain scalar, and YAML does not fold the next
		// line into a quoted scalar, a flow collection, or an alias. So an
		// entry on the next line of each of these texts follows a whole
		// node without a ",", and the problem is the marshaler's.
		"YAML marshaler that writes a key below a commented entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x # c", " y: z]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes an entry below a commented entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x # c", " y]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes an explicit key below a commented entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x # c", " ? y]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a commented value of a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: y # c", "    z: w}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:5 of that YAML",
		},
		"YAML marshaler that writes an entry below a quoted entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF(`["a"`, ` b]`)),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a quoted value of a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF(`{a: "b"`, ` c: d}`)),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes an entry below a flow sequence entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[[a]", " b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes an entry below an alias entry of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[*a", " b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key below a commented line of a value of a single pair in a flow sequence": {
			// The comment ends the plain scalar "b c" that the value of a
			// holds, so d follows a whole node.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "   c # x", "   d: e]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined " +
				"at 3:4 of that YAML",
		},
		"YAML marshaler that writes a key below a commented last line of a value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "   c", "   d # x", "   e: f]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined " +
				"at 4:4 of that YAML",
		},
		"YAML marshaler that writes a key at the start of a line below a quoted value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[ a: 'b'", "c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:1 of that YAML",
		},
		"YAML marshaler that writes a key indented below a flow sequence value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: [b]", "   c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:4 of that YAML",
		},
		"YAML marshaler that writes a key at the start of a line below a plain value of a single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[ a: b", "c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:1 of that YAML",
		},
		"YAML marshaler that writes a key at the start of a line below a plain value of an unspaced single pair in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:1 of that YAML",
		},
		"YAML marshaler that writes a key left of the key of a single pair below its plain value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[ a: b", " c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key left of the key of a single pair below its plain value in a nested flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: [a: b", " c: d]}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a key left of the key of a single pair below its plain value in a flow sequence of a block sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("- [a: b", "  c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or ']' must be specified " +
				"at 2:3 of that YAML",
		},
		"YAML marshaler that writes a key at the start of a line below a plain value in a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{a: b", "c: d}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:1 of that YAML",
		},
		"YAML marshaler that writes a quoted key below the key of a plain value in a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{a: b", ` "c": d}`)),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: ',' or '}' must be specified " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a scalar at the start of a line below a plain value of a single pair in a flow sequence": {
			// Control: YAML folds c into the plain scalar and reads [{a: b
			// c}], and so does the parse of the YAML. So the Set fails at
			// the pair.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "c]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a pair without " +
				"braces in a flow sequence, and cafe does not write pairs without braces in flow sequences",
		},
		"YAML marshaler that writes an entry right of the key of a single pair below its quoted value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: 'b'", "   c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes a scalar entry right of the key of a single pair below its quoted value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: 'b'", "   c]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes an entry right of the key of a single pair below its plain value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "   c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes an entry right of the key of a single pair below its number value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: 1", "   c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes a flow mapping right of the key of a single pair below its value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: b", "   {c: d}]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes an entry right of the key of a single pair one column below its value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a: 'b'", "  c: d]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:3 of that YAML",
		},
		"YAML marshaler that writes an entry right of the key of a single pair in a nested flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x: [a: 'b'", "      c: d]]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:7 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its quoted value": {
			// YAML does not fold the line into the quoted scalar, so the
			// problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: 'b'", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its quoted value and a comment": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: 'b' # x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its plain value and a comment": {
			// The comment ends the plain scalar, so YAML does not fold the
			// line into it.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: b # x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its number value and a comment": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: 1 # x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its alias value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: *x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its tagged quoted value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: !t 'b'", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of an anchored key below its quoted value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("&k a: 'b'", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its quoted value in a sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("- a: 'b'", "   c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 2:4 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its quoted value in a nested mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x:", "  a: 'b'", "   c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context. " +
				"map key-value is pre-defined at 3:4 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its flow sequence value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: [b]", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its flow mapping value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: {b: c}", " d")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a sequence entry below its flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("- [a]", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line below a quoted scalar": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("'b'", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 2:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its quoted value and a comment line": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: 'b'", " # x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 3:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below its flow sequence value and a comment line": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: [b]", "  # x", " c")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: value is not allowed in this context " +
				"at 3:2 of that YAML",
		},
		"YAML marshaler that writes a line right of a key below a block scalar whose content opens with a tab": {
			// YAML reads {a: "\tfoo\nbar\n", x: 1}, and so does the Set.
			// Go-yaml's lexer takes the indent from the rune after the tab
			// and ends the block scalar above "bar".
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: |", "  \tfoo", "  bar", "x: 1")),
			want:   stringtest.LinesLF("a: 1", "b:", `  a: "\tfoo\nbar\n"`, "  x: 1"),
		},
		"YAML marshaler that writes a line right of a key below a plain value that a line opening with a dash continues": {
			// YAML reads {a: b -c -d}, and so does the parse of the YAML.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: b", "    -c", "  -d")),
			want:   stringtest.LinesLF("a: 1", "b:", "  a: b -c -d"),
		},
		"YAML marshaler that writes a block scalar on the line below a commented tag": {
			// A tag does not end a node, even with a comment after it. So
			// YAML reads "foo\n", and so does the parse of the YAML.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("!!str # c", "|", "  foo")),
			want:   stringtest.LinesLF("a: 1", "b: !!str |", "  foo"),
		},
		"YAML marshaler that writes a line right of a key below a block scalar": {
			// Control: YAML refuses the text, but the check does not tell
			// a block scalar that the scanner ends too early from one that
			// YAML ends. So the refusal is the engine's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("a: |", "  q", " c")),
			err: "test.yaml:2:4: $.b: the parser of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: value is not allowed in this context. map key-value is pre-defined " +
				"at 3:2 of that YAML",
			engine: true,
		},
		"YAML marshaler that writes a line that continues an explicit key of a single pair in a flow sequence": {
			// Control: YAML reads [{a: b c}], and so does the parse of the
			// YAML, so the Set fails at the explicit key.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[? a: b", "   c]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, " +
				"and cafe does not write explicit keys",
		},
		"YAML marshaler that writes the colon of a commented key of a flow mapping on the next line": {
			// Control: the parse of the encoder takes the text, so the Set
			// fails at the comment.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x # c", " : y}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a comment " +
				"inside a flow collection, and cafe does not write comments inside flow collections",
		},
		"YAML marshaler that writes a plain scalar on two lines of a flow sequence": {
			// Control: YAML folds the second line into the plain scalar.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x", " y]")),
			want:   stringtest.LinesLF("a: 1", "b: [x y]"),
		},
		"YAML marshaler that writes an explicit key on two lines of a flow sequence": {
			// YAML reads [{"x y": null}], and so does the parse of the
			// YAML, so the Set fails at the explicit key.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[? x", " y]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, " +
				"and cafe does not write explicit keys",
		},
		"YAML marshaler that writes a dash line at the indent of the key of a flow mapping": {
			// Go-yaml's parser reads {y: [z]} after the explicit key, but
			// YAML does not fold a line at the indent of x into the key.
			// So the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x: {? y", "- z}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a line of a flow collection that does not pass the indent " +
				"of the block node of the collection at 2:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes the end of a flow sequence at the indent of its key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x: [y", "]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a line of a flow collection that does not pass the indent " +
				"of the block node of the collection at 2:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a line of a quoted scalar at the indent of its key": {
			// Go-yaml's parser reads {x: "y z"}, but YAML reads each line
			// of the scalar past the indent of x, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x: 'y", "z'")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a line of a quoted scalar that does not pass the indent " +
				"of the block node of the scalar at 1:4 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a # that no white space precedes": {
			// Go-yaml's parser reads [a] with a comment, but YAML opens a
			// comment only after white space, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a,#c\n]\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "#" that no white space precedes at 1:4 of that YAML, ` +
				"which YAML does not allow",
		},
		"YAML marshaler that writes an anchor without a name": {
			// Go-yaml's parser takes the 1 as the name of the anchor, but
			// YAML puts the name right after the "&", so the problem is
			// the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("x: & 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes a "&" or a "*" without a name at 1:4 of that YAML, ` +
				"which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar header at the indent of its key": {
			// Go-yaml's parser reads {x: "y\n"}, but YAML indents the
			// block scalar past the indent of x, so the problem is the
			// marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x:", "|", " y")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a block scalar header that does not pass the indent " +
				"of the block node of the scalar at 2:1 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a plain key of a flow sequence below its anchor": {
			// Go-yaml's parser reads [{a: b}], but YAML keeps the anchor
			// of an implicit key of a flow sequence on the line of the
			// key. So the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[&x", " a: b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes an implicit key of a flow sequence on a line below its tag or anchor " +
				"at 2:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a plain key of a flow sequence below its tag": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[!t", " a: b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes an implicit key of a flow sequence on a line below its tag or anchor " +
				"at 2:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a plain key of a flow sequence below its anchor and a comment": {
			// The refusal names the problem of the marshaler before the
			// check of the comments.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[&x # c", " a: b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes an implicit key of a flow sequence on a line below its tag or anchor " +
				"at 2:2 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a plain key of a flow sequence of a block mapping below its anchor": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x: [&x", "  a: b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes an implicit key of a flow sequence on a line below its tag or anchor " +
				"at 2:3 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar with a leading blank line past its content": {
			// Go-yaml's parser reads "\nfoo\n". YAML refuses a leading
			// blank line with more spaces than the first content line, so
			// the problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("|", "   ", "  foo")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a leading blank line of a block scalar with more spaces than its " +
				"first content line at 3:3 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar with a long leading blank line above a short one": {
			// Go-yaml's parser checks only the last leading blank line.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("|", "    ", "", "  foo")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a leading blank line of a block scalar with more spaces than its " +
				"first content line at 4:3 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar with a leading blank line that go-yaml refuses": {
			// Go-yaml's parser refuses this text too, and the problem is
			// still the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("|", "    ", "  foo")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a leading blank line of a block scalar with more spaces than its " +
				"first content line at 3:3 of that YAML, which YAML does not allow",
		},
		"YAML marshaler that writes a block scalar with a leading blank line as long as its content": {
			// Control: YAML allows the blank line.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("|", "  ", "  foo")),
			want:   stringtest.LinesLF("a: 1", "b: |", "  ", "  foo"),
		},
		"YAML marshaler that writes a block scalar with a leading tab line short of its content": {
			// YAML takes the indent from the tab line and reads "\t\n
			// foo\n", and so does the Set. Go-yaml's lexer takes the
			// indent from the next line and reads "\t\nfoo\n".
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("|", " \t", "  foo")),
			want:   stringtest.LinesLF("a: 1", `b: "\t\n foo\n"`),
		},
		// YAML keeps an implicit key of a flow collection and its ":" on
		// one line, outside the key of a flow mapping entry. So the
		// problem of each of these texts is the marshaler's.
		"YAML marshaler that writes a string key of a flow sequence above its colon": {
			// Go-yaml's parser refuses the key too. YAML keeps an implicit
			// key of a flow sequence and its ":" on one line, so the
			// problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[a", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a number key of a flow sequence above its colon": {
			// Go-yaml's parser reads [{1: b}], but YAML keeps an implicit
			// key of a flow sequence and its ":" on one line, so the
			// problem is the marshaler's.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[1", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a boolean key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[true", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a null key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[null", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a float key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[1.5", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a tagged key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[!t a", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a key of a flow sequence with a standard tag above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[!!str a", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes an anchored key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[&x a", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes an anchored number key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[&x 1", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a commented number key of a flow sequence above its colon": {
			// The refusal names the problem of the marshaler before the
			// check of the comments.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[1 # c", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"map key definition includes an implicit line break at 1:2 of that YAML",
		},
		"YAML marshaler that writes a key of the value of a flow mapping entry above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: a", ": b}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"a value of a flow mapping cannot hold an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a quoted key of the value of a flow mapping entry above its colon": {
			// Go-yaml's parser reads {x: {'a': b}}.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x:", "'a'", ": b}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"a value of a flow mapping cannot hold an implicit key at 2:1 of that YAML",
		},
		"YAML marshaler that writes a quoted key of the value of a flow mapping entry above its indented colon": {
			// Go-yaml's parser reads {x: {'a': b}}.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: 'a'", "  : b}")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"a value of a flow mapping cannot hold an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a quoted key in the value of a flow mapping entry": {
			// Go-yaml's parser reads {x: {a: b}, y: c}.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: \"a\": b, y: c}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"a value of a flow mapping cannot hold an implicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes an explicit key in the value of a flow mapping entry": {
			// Go-yaml's parser reads {x: {a: b}, y: c}.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: ? a : b, y: c}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"a value of a flow mapping cannot hold an explicit key at 1:5 of that YAML",
		},
		"YAML marshaler that writes a single-quoted key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("['a'", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes a double-quoted key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF(`["a"`, ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes an alias key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[*a", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes a tagged quoted key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[!t 'a'", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes an anchored quoted key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[&x 'a'", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes a commented quoted key of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("['a' # c", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes a quoted key of a nested flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[['a'", ": b]]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:1 of that YAML",
		},
		"YAML marshaler that writes a quoted key of a second entry of a flow sequence above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("[x,", "'a'", ": b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 3:1 of that YAML",
		},
		"YAML marshaler that writes a quoted key of a flow sequence above its indented colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("['a'", "  : b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:3 of that YAML",
		},
		"YAML marshaler that writes a quoted key of a flow sequence of a block mapping above its colon": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("x: ['a'", "  : b]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:3 of that YAML",
		},
		"YAML marshaler that writes a single-quoted key on two lines of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("['a", " b': c]")),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:4 of that YAML",
		},
		"YAML marshaler that writes a double-quoted key on two lines of a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF(`["a`, ` b": c]`)),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes YAML that YAML does not allow: " +
				"',' or ']' must be specified at 2:4 of that YAML",
		},
		"YAML marshaler that writes a tab that opens a line of a flow mapping": {
			// Control: YAML drops the tab from the plain scalar, but
			// go-yaml reads it into the scalar. The encoder reads the YAML
			// of a marshaler with the scanner of internal/yamlscan. That
			// scanner drops the tab with the indent of the folded line, as
			// YAML does.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler(stringtest.LinesLF("{x: y", " \tz}")),
			want:   stringtest.LinesLF("a: 1", "b: {x: y z}"),
		},
		"YAML marshaler that writes a float key and a string key of one text": {
			// The parser reads the keys apart, as a decode does, so the
			// Set refuses the key 1.0, which reads as 1.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("1.0: a\n\"1.0\": b\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a key that " +
				"reads as another value than its text, such as 1.0, which reads as 1, and cafe does not write such YAML",
		},
		"YAML marshaler that writes an alias key": {
			// The encoder writes "*a : 1", and the Set fails with the
			// anchor in the YAML of the marshaler.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("n:\n  x: &a k\n  *a : 1\n  z: 2\n"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &a, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a tagged alias inside its own anchor": {
			// Go-yaml's decoder reads a value without end there, and the
			// Set fails with the merge key in the YAML of the marshaler.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("k0:\n  <<: &a !!str *a\n"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a merge key, and cafe does not write merge keys",
		},
		"YAML marshaler that writes an alias key in a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{x: &k a, *k : 2}"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &k, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a byte order mark before a key": {
			// The encoder drops the mark, as YAML does.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("\ufeffk: 1\n"),
			want:   stringtest.LinesLF("a: 1", "b:", "  k: 1"),
		},
		"YAML marshaler that writes a byte order mark after a comment line": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("# c\n\ufeffhello\n"),
			want:   stringtest.LinesLF("a: 1", "b: hello"),
		},
		"YAML marshaler that writes a block scalar with keep chomping at its end": {
			// The encoder writes the string of the block as it writes a Go
			// string, so the block keeps the blank line that the string
			// holds.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("a: |+\n  x\n\n"),
			want:   stringtest.LinesLF("a: 1", "b:", "  a: |+", "    x", ""),
		},
		"YAML marshaler that writes a block scalar without text before a blank line and an indented comment line": {
			// The encoder writes the empty string of the block in double
			// quotes, so the comment line that indents past the key
			// remains a comment.
			before: stringtest.LinesLF("a: 1", "", "  # c", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("|\n"),
			want:   stringtest.LinesLF(`a: ""`, "", "  # c", "b: 1"),
		},
		"YAML marshaler that writes a tagged flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t [1]"),
			want:   stringtest.LinesLF("a: 1", "b: !t [1]"),
		},
		"YAML marshaler that writes a tagged flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t {a: 1}"),
			want:   stringtest.LinesLF("a: 1", "b: !t {a: 1}"),
		},
		"YAML marshaler that writes a flow mapping under the map tag": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!!map {a: 1}"),
			want:   stringtest.LinesLF("a: 1", "b: !!map {a: 1}"),
		},
		"YAML marshaler that writes a flow sequence under the seq tag": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!!seq [1]"),
			want:   stringtest.LinesLF("a: 1", "b: !!seq [1]"),
		},
		"YAML marshaler that writes a tagged flow sequence over a tagged value": {
			before: stringtest.LinesLF("a: 1", "b: !o [2]"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t [1]"),
			want:   stringtest.LinesLF("a: 1", "b: !t [1]"),
		},
		"YAML marshaler that writes a tagged flow sequence in a new entry": {
			before: "a: 1\n",
			path:   paths.MustParse("$.x"),
			value:  yamlMarshaler("!t [1]"),
			want:   stringtest.LinesLF("a: 1", "x: !t [1]"),
		},
		"YAML marshaler that writes a tagged flow sequence below a new entry": {
			before: "a: 1\n",
			path:   paths.MustParse("$.x.z"),
			value:  yamlMarshaler("!t [1]"),
			want:   stringtest.LinesLF("a: 1", "x:", "  z: !t [1]"),
		},
		"YAML marshaler that writes a tagged flow sequence in a new item": {
			before: stringtest.LinesLF("- 1", "- 2"),
			path:   paths.MustParse("$[2]"),
			value:  yamlMarshaler("!t [1]"),
			want:   stringtest.LinesLF("- 1", "- 2", "- !t [1]"),
		},
		"YAML marshaler that writes a tagged flow sequence in a flow mapping": {
			before: "{a: 1, b: 2}\n",
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t [1]"),
			want:   "{a: 1, b: !t [1]}\n",
		},
		"YAML marshaler that writes a tag inside a flow mapping": {
			// A control: the tag below the root of the value passes.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{a: !t [1]}"),
			want:   stringtest.LinesLF("a: 1", "b: {a: !t [1]}"),
		},
		"YAML marshaler that writes a tagged scalar": {
			// A control: a tag on a scalar decodes with the scalar.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!!str 'x'"),
			want:   stringtest.LinesLF("a: 1", "b: !!str 'x'"),
		},
		"YAML marshaler that writes a core tag alone before a line break": {
			// The YAML holds an empty string under the tag, which the
			// engine writes in quotes, as go-yaml and YAML read it.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!!str\n"),
			want:   stringtest.LinesLF("a: 1", "b: !!str ''"),
		},
		"YAML marshaler that writes a core tag on a plain scalar": {
			// Go-yaml's decoder reads the string 1 under the tag, as YAML
			// does.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!!str 1"),
			want:   stringtest.LinesLF("a: 1", "b: !!str 1"),
		},
		"YAML marshaler that writes a local tag before a comment and a number": {
			// The comment does not hide the tag, so the YAML holds the
			// string "1" under the tag, as "!t 1" does.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t # c\n1\n"),
			want:   stringtest.LinesLF("a: 1", "b: !t 1"),
		},
		"YAML marshaler that writes an anchor alone on the line before a block mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z\na: 1"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a tag alone on the line before a block mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t\na: 1"),
			want:   stringtest.LinesLF("a: 1", "b: !t", "  a: 1"),
		},
		"YAML marshaler that writes a tag alone on the line before a block sequence, as an item of a sequence at the column of its key": {
			// YAML nests the sequence below the "-" only past its column,
			// though the sequence of l starts at the column of its key.
			before: stringtest.LinesLF("l:", "- x"),
			path:   paths.MustParse("$.l[0]"),
			value:  yamlMarshaler("!t\n- 1\n- 2"),
			want:   stringtest.LinesLF("l:", "- !t", "  - 1", "  - 2"),
		},
		"YAML marshaler that writes a tag alone on the line before a block mapping with a tagged alias": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!tt\na: &a !t [1]\nc: [x, !u *a]"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &a, and cafe does not write anchors or aliases",
		},
		"YAML marshaler in a map that writes a tagged alias below a tag": {
			// The anchor before the tagged alias comes first.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  map[string]any{"k": yamlMarshaler("!tt\na: &a !t [1]\nc: [x, !u *a]")},
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &a, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor and a tag alone on the line before a block mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z !t\na: 1"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor alone on the line before a block sequence": {
			// The program wrote the anchor, so the Set does not write the
			// sequence below it.
			before: stringtest.LinesLF("s:", "- 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z\n- 1\n- 2"),
			err:    "test.yaml:3:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a tag alone on the line before an indented block sequence": {
			before: stringtest.LinesLF("s:", "  - 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t\n- 1"),
			want:   stringtest.LinesLF("s:", "  - 1", "b: !t", "  - 1"),
		},
		"YAML marshaler that writes an anchor alone on the line before a block mapping in an item": {
			before: stringtest.LinesLF("- 1", "- 2"),
			path:   paths.MustParse("$[1]"),
			value:  yamlMarshaler("&z\na: 1\nc: 2"),
			err:    "test.yaml:2:3: $[1]: cafe.jacobcolvin.com/v1 sets $[1] to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor alone on the line before a block mapping over a block mapping": {
			before: stringtest.LinesLF("a: 1", "b:", "  x: 1"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z\na: 1"),
			err:    "test.yaml:2:1: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor alone on the line before a block mapping with a block scalar": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z\na: |\n  x\nc: 1"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor alone on the line before a block mapping below a new entry": {
			// Go-yaml's encoder writes the mapping at the column of the
			// new key. The Set fails with the anchor in the YAML of the
			// marshaler.
			before: "a: 1\n",
			path:   paths.MustParse("$.x.y"),
			value:  yamlMarshaler("&z\na: 1"),
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.x.y to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor alone on the line before an indented block mapping": {
			// The program wrote the anchor, so the Set does not write the
			// mapping below it.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&z\n  a: 1"),
			err:    "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &z, and cafe does not write anchors or aliases",
		},
		"YAML marshaler that panics": {
			// The check of the value calls the marshaler. The panic leaves
			// the call of the Func, so the error binds at the place of
			// that call.
			before:   stringtest.LinesLF("a: 1", "b: 2"),
			path:     paths.Doc().Child("b"),
			value:    panicYAMLMarshaler{},
			err:      "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 panicked: edit_test.panicYAMLMarshaler",
			panicked: true,
		},
		"context YAML marshaler that panics": {
			before:   stringtest.LinesLF("a: 1", "b: 2"),
			path:     paths.Doc().Child("b"),
			value:    panicContextYAMLMarshaler{},
			err:      "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 panicked: edit_test.panicContextYAMLMarshaler",
			panicked: true,
		},
		"marshaler that panics": {
			before:   stringtest.LinesLF("a: 1", "b: 2"),
			path:     paths.Doc().Child("b"),
			value:    panicMarshaler{},
			err:      "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 panicked: edit_test.panicMarshaler",
			panicked: true,
		},
		"context marshaler that panics": {
			before:   stringtest.LinesLF("a: 1", "b: 2"),
			path:     paths.Doc().Child("b"),
			value:    panicContextMarshaler{},
			err:      "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 panicked: edit_test.panicContextMarshaler",
			panicked: true,
		},
		"text marshaler that panics": {
			// Go-yaml's encoder alone calls the method, and its panic
			// fails the Apply as the panic of any other marshaler does.
			before:   stringtest.LinesLF("a: 1", "b: 2"),
			path:     paths.Doc().Child("b"),
			value:    panicTextMarshaler{},
			err:      "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 panicked: edit_test.panicTextMarshaler",
			panicked: true,
		},
		"struct with a zero omitempty field whose text marshaler panics on the zero value": {
			// Go-yaml's encoder leaves out the field, so it does not call
			// the method, and neither does the check of the value.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  omitsZeroText{Name: "cafe"},
			want:   stringtest.LinesLF("a:", "  name: cafe"),
		},
		"YAML marshaler that writes two documents": {
			// Go-yaml's encoder writes only the first document, so the Set
			// refuses the YAML.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("x: 1\n---\ny: 2"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: the MarshalYAML " +
				"method of edit_test.yamlMarshaler writes more than one document, but a value is one node of YAML",
		},
		"YAML marshaler that writes an anchor without a value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("&a"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &a, " +
				"and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes an anchor without a value in a flow mapping": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("{a: &x, b: *x}"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, " +
				"and cafe does not write anchors or aliases",
		},
		"YAML marshaler that writes a pair without a value in a flow sequence": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("[a: , b]"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a pair without " +
				"braces in a flow sequence, and cafe does not write pairs without braces in flow sequences",
		},
		"YAML marshaler that writes a comment alone": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("# c"),
			err: "2:4: $.b: the parser of niceyaml reads no value from the YAML that the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes: "# c"`,
			engine: true,
		},
		"map with a key whose MarshalYAML method returns no node": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  map[yamlMarshaler]int{"": 1},
			err: "1:4: $.v: the parser of niceyaml reads no value from the YAML that the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes: ""`,
			engine: true,
		},
		"YAML marshaler of a map key that writes a comment alone": {
			before: stringtest.LinesLF("v: 1"),
			path:   paths.Doc().Child("v"),
			value:  map[yamlMarshaler]int{"# c": 1},
			err: "1:4: $.v: the parser of niceyaml reads no value from the YAML that the MarshalYAML method of " +
				`edit_test.yamlMarshaler writes: "# c"`,
			engine: true,
		},
		"YAML marshaler that writes a tag without a value": {
			// The encoder writes "!t ", which go-yaml reads back as "".
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!t"),
			err:    `test.yaml:2:4: $.b: go-yaml reads $.b as "", not null, after cafe.jacobcolvin.com/v1 sets $.b`,
			engine: true,
		},
		"YAML marshaler that writes a %YAML directive": {
			// Go-yaml reads that YAML alone as x, but the encoder refuses
			// YAML with a directive. So the message names the directive in
			// that YAML (fix19 P58).
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("%YAML 1.2\n---\nx\n"),
			err: "2:4: $.b: the YAML that the MarshalYAML method of edit_test.yamlMarshaler writes holds the " +
				"directive %YAML at 1:1 of that YAML, and the encoder refuses YAML with a " +
				"directive\n|-- return the YAML of edit_test.yamlMarshaler without directives\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			engine: true,
		},
		"YAML marshaler that writes a %TAG directive after a comment line": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("# c\n%TAG !e! tag:e,2000:\n---\n!e!a x\n"),
			err: "2:4: $.b: the YAML that the MarshalYAML method of edit_test.yamlMarshaler writes holds the " +
				"directive %TAG at 2:1 of that YAML, and the encoder refuses YAML with a " +
				"directive\n|-- return the YAML of edit_test.yamlMarshaler without directives\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			engine: true,
		},
		"YAML marshaler that writes a %YAML directive after its value": {
			// The encoder refuses a directive after the value too, so the
			// check names it as it names one before the value.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("x\n...\n%YAML 1.2\n---\n"),
			err: "2:4: $.b: the YAML that the MarshalYAML method of edit_test.yamlMarshaler writes holds the " +
				"directive %YAML at 3:1 of that YAML, and the encoder refuses YAML with a directive\n" +
				"|-- return the YAML of edit_test.yamlMarshaler without directives\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			engine: true,
		},
		"YAML marshaler that writes a document start": {
			// Control.
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("--- x\n"),
			want:   stringtest.LinesLF("a: 1", "b: x"),
		},
		"map that holds one map at two places": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  sharedMap(),
			want:   stringtest.LinesLF("a:", "  p:", "    k: 1", "  q:", "    k: 1"),
		},
		"struct that the encoder writes without its field back to itself": {
			// The encoder skips the field that the tag names "-".
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  childStruct(),
			want:   stringtest.LinesLF("a:", "  name: c"),
		},
		"map with a nil key": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[any]any{nil: 1},
			err: "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a to a value whose YAML holds a key that reads " +
				"as the null value, such as null, and cafe does not write such YAML",
		},
		"new mapping with a nil key": {
			before: "a: 1\n",
			path:   paths.MustParse("$.b.c"),
			value:  map[any]any{nil: 1},
			err: "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.b.c to a value whose YAML holds a key that reads " +
				"as the null value, such as null, and cafe does not write such YAML",
		},
		"bare map item": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  yaml.MapItem{Key: "b", Value: 2},
			want:   "a:\n  b: 2\n",
		},
		"bare map item in a sequence": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  []any{yaml.MapItem{Key: "b", Value: 2}},
			want:   "a:\n  - b: 2\n",
		},
		"bare map item under a map": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]any{"x": yaml.MapItem{Key: "b", Value: 2}},
			want:   "a:\n  x:\n    b: 2\n",
		},
		"bare map item in a flow mapping": {
			before: "a: {x: 1}\n",
			path:   paths.MustParse("$.a.x"),
			value:  yaml.MapItem{Key: "b", Value: 2},
			want:   "a: {x: {b: 2}}\n",
		},
		"map item in a map item": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  yaml.MapItem{Key: "b", Value: yaml.MapItem{Key: "c", Value: 1}},
			want:   "a:\n  b:\n    c: 1\n",
		},
		"map slice with a key that is not a string": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  yaml.MapSlice{{Key: 1, Value: 2}},
			want:   "a:\n  1: 2\n",
		},
		"map slice with an array key, which go-yaml's encoder writes as a collection key": {
			before: "v: 1\n",
			path:   paths.Doc().Child("v"),
			value:  yaml.MapSlice{{Key: [2]int{1, 2}, Value: "x"}},
			err:    `1:4: $.v: go-yaml's encoder writes a key of type [2]int as a collection key, which does not read back as a key of that type`,
			engine: true,
		},
		"multi-line string in place of a value with spaces after it": {
			// The Set drops the spaces, because otherwise they end the
			// last line of the block scalar.
			before: stringtest.LinesLF("a: [] ", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "x\n",
			want:   stringtest.LinesLF("a: |", "  x", "b: 1"),
		},
		"block mapping that ends with a block scalar with keep chomping, by a block scalar": {
			// The blank line after the old block scalar belongs to its
			// string, so the new value takes its place.
			before: stringtest.LinesLF("r0:", "  p: |+", "    q", "", "z: 1"),
			path:   paths.Doc().Child("r0"),
			value:  "w\n\n",
			want:   stringtest.LinesLF("r0: |+", "  w", "", "z: 1"),
		},
		"block mapping that ends with a block scalar with keep chomping, by a plain scalar": {
			before: stringtest.LinesLF("r0:", "  p: |+", "    q", "", "z: 1"),
			path:   paths.Doc().Child("r0"),
			value:  "w",
			want:   stringtest.LinesLF("r0: w", "z: 1"),
		},
		"value that holds two keys of one text": {
			// The finder of the YAML of the value refuses the float key
			// 1.0, because a decode reads it as 1. The parser reads the
			// two keys apart.
			before: "m: {}\n",
			path:   paths.MustParse("$.m.x"),
			value:  map[any]any{1.0: "a", "1.0": "b"},
			err:    "test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.x to a value whose YAML holds a key that reads as another value than its text, such as 1.0, which reads as 1, and cafe does not write such YAML",
		},
		"value that holds two keys of one text, with duplicate keys": {
			before: "m: {}\n",
			path:   paths.MustParse("$.m.x"),
			value:  map[any]any{1.0: "a", "1.0": "b"},
			dup:    true,
			err:    "test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.x to a value whose YAML holds a key that reads as another value than its text, such as 1.0, which reads as 1, and cafe does not write such YAML",
		},
		"string of several lines at an entry with a line comment": {
			// The Set writes the comment on the line of the indicator,
			// because the lines after it hold the text of the block
			// scalar.
			before: "a: x # note\n",
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: |- # note", "  line1", "  line2"),
		},
		"string with a line break at its end, at the end of a text without a final newline": {
			// The string of the block scalar ends with the line break of
			// its last line, so that line takes one.
			before: "a: x",
			path:   paths.Doc().Child("a"),
			value:  "x\n",
			want:   stringtest.LinesLF("a: |", "  x"),
		},
		"new string with a line break at its end, at the end of a text without a final newline": {
			before: "a: 1",
			path:   paths.Doc().Child("z"),
			value:  "y\n z\n",
			want:   stringtest.LinesLF("a: 1", "z: |", "  y", "   z"),
		},
		"string of several lines at an entry with a deeper comment line after it": {
			// A block scalar reads each line after it that indents as deep
			// as its lines, so the Set indents its lines past the comment
			// line.
			before: stringtest.LinesLF("a: x", "  # note", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: |-", "   line1", "   line2", "  # note", "b: 1"),
		},
		"string of several lines at an entry with a line comment and a deeper comment line after it": {
			before: stringtest.LinesLF("a: x # note", "  # more", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: |- # note", "   line1", "   line2", "  # more", "b: 1"),
		},
		"string of several lines at a nested entry with a deeper comment line after it": {
			before: stringtest.LinesLF("m:", "  a: x", "    # note", "  b: 1"),
			path:   paths.MustParse("$.m.a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("m:", "  a: |-", "     line1", "     line2", "    # note", "  b: 1"),
		},
		"string of several lines at an item with a deeper comment line after it": {
			before: stringtest.LinesLF("- x", "  # note", "- y"),
			path:   paths.MustParse("$[0]"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("- |-", "   line1", "   line2", "  # note", "- y"),
		},
		"string of several lines at the last entry with a deeper comment line after it": {
			before: stringtest.LinesLF("a: x", "  # note"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: |-", "   line1", "   line2", "  # note"),
		},
		"string with blank lines at its end at an entry with a deeper comment line after it": {
			before: stringtest.LinesLF("a: x", "  # note", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2\n\n",
			want:   stringtest.LinesLF("a: |+", "   line1", "   line2", "", "  # note", "b: 1"),
		},
		"string of several lines at an entry with a blank line and a deeper comment line after it": {
			before: stringtest.LinesLF("a: x", "", "  # note", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: |-", "   line1", "   line2", "", "  # note", "b: 1"),
		},
		"new string of several lines after a deeper comment line of the entry before it": {
			// The comment line that the user indented past the key of a
			// belongs to a, so the Set writes the new entry after it.
			before: stringtest.LinesLF("a: 1", "  # note"),
			path:   paths.Doc().Child("z"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("a: 1", "  # note", "z: |-", "  line1", "  line2"),
		},
		"new item of several lines after a deeper comment line of the item before it": {
			before: stringtest.LinesLF("- 1", "  # note"),
			path:   paths.MustParse("$[1]"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("- 1", "  # note", "- |-", "  line1", "  line2"),
		},
		"new entry after a deeper comment line of the entry before it": {
			before: stringtest.LinesLF("a: x", "  # about a"),
			path:   paths.Doc().Child("b"),
			value:  1,
			want:   stringtest.LinesLF("a: x", "  # about a", "b: 1"),
		},
		"new entry of a nested mapping after a deeper comment line of the entry before it": {
			before: stringtest.LinesLF("m:", "  a: x", "    # about a", "z: 1"),
			path:   paths.MustParse("$.m.b"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  a: x", "    # about a", "  b: 1", "z: 1"),
		},
		"new item after a deeper comment line of the item before it": {
			before: stringtest.LinesLF("s:", "  - x", "    # about x"),
			path:   paths.MustParse("$.s[1]"),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - x", "    # about x", "  - z"),
		},
		"string of several lines at an empty entry with a line comment": {
			before: stringtest.LinesLF("a: # note", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "line1\nline2\n",
			want:   stringtest.LinesLF("a: | # note", "  line1", "  line2", "b: 1"),
		},
		"string of several lines at an item with a line comment": {
			before: stringtest.LinesLF("- x # note", "- y"),
			path:   paths.MustParse("$[0]"),
			value:  "line1\nline2",
			want:   stringtest.LinesLF("- |- # note", "  line1", "  line2", "- y"),
		},
		"string with blank lines at its end over a block scalar that keeps its blank lines": {
			// The blank lines after the old block scalar belong to it, so
			// the new one takes their place.
			before: stringtest.LinesLF("a: |+", "  x", "", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "q\n\n",
			want:   stringtest.LinesLF("a: |+", "  q", "", "b: 1"),
		},
		"scalar over a block scalar with a comment after its indicator": {
			before: stringtest.LinesLF("a: |- # note", "  x", "  y", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "w",
			want:   stringtest.LinesLF("a: w # note", "b: 1"),
		},
		"string of several lines over a block scalar with a comment after its indicator": {
			// The blank line belongs to the old block scalar, so the Set
			// deletes it with the scalar.
			before: stringtest.LinesLF("a: |+ # note", "  x", "", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "w\nz",
			want:   stringtest.LinesLF("a: |- # note", "  w", "  z", "b: 1"),
		},
		"control: value beside a mapping whose merge key holds a tagged mapping": {
			// Control: the check of the merge keys after the Set compares
			// the tagged mapping of the merge key with the one that the
			// Apply found, through its tag.
			before: stringtest.LinesLF("m:", "  <<: !!map {x: 1}", "  y: 2", "z: 1"),
			path:   paths.Doc().Child("z"),
			value:  2,
			want:   stringtest.LinesLF("m:", "  <<: !!map {x: 1}", "  y: 2", "z: 2"),
		},
		"value that holds two keys that a decode reads as one, at a flow root that repeats its first key": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3).
			before: "{a: 1, a: 2}\n",
			path:   paths.Doc().Child("b"),
			value:  map[any]any{1: "x", "1": "y"},
			dup:    true,
			err:    "test.yaml:1:2: $: cafe.jacobcolvin.com/v1 sets $.b, but",
		},
		"value that holds two keys that a decode reads as one, at a block root mapping": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3). The root does not have a key, so the problem binds at
			// its first key under the path $.
			before: stringtest.LinesLF("a:", "b:", "  d: 1"),
			path:   paths.Doc().Child("c"),
			value:  map[any]any{1: "x", "1": "y"},
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.c, but",
		},
		"value that holds two keys that a decode reads as one, at a block root sequence": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3).
			before: stringtest.LinesLF("- q", "- d: 1"),
			path:   paths.Doc().Index(2),
			value:  map[any]any{1: "x", "1": "y"},
			err:    "test.yaml:1:3: $: cafe.jacobcolvin.com/v1 sets $[2], but",
		},
		"value that holds two keys that a decode reads as one, at a block root sequence with an empty first item": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3). The first item does not have text, so the problem binds
			// at its "-".
			before: stringtest.LinesLF("-", "- d: 1"),
			path:   paths.Doc().Index(2),
			value:  map[any]any{1: "x", "1": "y"},
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $[2], but",
		},
		"key at a flow root sequence": {
			// A problem at the root binds at its first item, past the "[".
			before: "[1, 2]\n",
			path:   paths.Doc().Child("x"),
			value:  1,
			err:    "test.yaml:1:2: $: cafe.jacobcolvin.com/v1 sets $.x, but the document holds a sequence",
		},
		"key at a block root sequence": {
			before: "- 1\n",
			path:   paths.Doc().Child("x"),
			value:  1,
			err:    "test.yaml:1:3: $: cafe.jacobcolvin.com/v1 sets $.x, but the document holds a sequence",
		},
		"index at a root mapping": {
			before: "a: 1\n",
			path:   paths.Doc().Index(0),
			value:  1,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $[0], but the document holds a mapping",
		},
		"index past the item after the last of the root": {
			before: "- a\n",
			path:   paths.Doc().Index(2),
			value:  "x",
			err:    "test.yaml:1:3: $: cafe.jacobcolvin.com/v1 sets $[2], but the document holds 1 item",
		},
		"root": {
			before: "a: 1\n",
			path:   paths.Doc(),
			value:  1,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 replaces the root of the document",
		},
		// A tag alone is not an empty document. Its root is a tagged empty
		// value, as YAML reads it.
		"name below a tag alone": {
			// A Set below a null root replaces the root and its tag.
			before: "!t",
			path:   paths.Doc().Child("x"),
			value:  1,
			want:   "x: 1",
		},
		"path of names below a tag alone": {
			before: "!!str",
			path:   paths.Doc().Child("server", "port"),
			value:  1,
			err:    "cafe.jacobcolvin.com/v1 sets $.server.port, but the document holds a scalar",
		},
		"root of a tag after a header": {
			before: "--- !t",
			path:   paths.Doc(),
			value:  1,
			err:    "test.yaml:1:5: $: cafe.jacobcolvin.com/v1 replaces the root of the document",
		},
		"value that holds two keys that a decode reads as one": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3). The int 1 and the float 1.0 read as the key "1". The
			// problem of the value comes before the float key, which reads
			// as another value than its text.
			before: "m: {}\n",
			path:   paths.MustParse("$.m.x"),
			value:  map[any]any{1: "a", 1.0: "b"},
			err: `test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.x, but the value it writes holds two keys ` +
				`that a decode reads as "1"`,
		},
		"string with a byte that is not UTF-8 through a merge key of a mapping written in place": {
			// The encoder refuses the string, which fails the Set before
			// the merge key in a refused form does.
			before: "<<: {8: {}, p: 2}\n",
			path:   paths.MustParse("$.8"),
			value:  "\xff",
			encode: true,
			err:    "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string with a byte that is not UTF-8 that go-yaml's encoder writes in double quotes": {
			// The quotes write the byte as the escape \xff, which YAML
			// reads as U+00FF, so the encoder refuses the string.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  "x: \xff",
			encode: true,
			err: "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a: value does not encode: " +
				"string holds the byte 0xff, which is not UTF-8",
		},
		"new key with a byte that is not UTF-8 that go-yaml's encoder writes in double quotes": {
			// The encoder refuses the key, so the key takes the double
			// quotes that keep the byte as it is. The check of the text
			// names the byte.
			before: "a: 1\n",
			path:   paths.Doc().Child("x: \xff"),
			value:  1,
			engine: true,
			err: "test.yaml:1:1: $: the edit writes the byte 0xff, which is not UTF-8, " +
				"and YAML does not allow that in a text",
		},
		"new key of a flow mapping with a byte that is not UTF-8 that go-yaml's encoder writes in double quotes": {
			before: "{a: 1}\n",
			path:   paths.Doc().Child("x: \xff"),
			value:  1,
			engine: true,
			err: "test.yaml:1:2: $: the edit writes the byte 0xff, which is not UTF-8, " +
				"and YAML does not allow that in a text",
		},
		"key with a byte that is not UTF-8 that go-yaml's encoder writes in double quotes": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]int{"x: \xff": 1},
			encode: true,
			err: "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a: value does not encode: " +
				"string holds the byte 0xff, which is not UTF-8",
		},
		"key with a byte that is not UTF-8 and a line break that the encoder writes in double quotes": {
			// Go-yaml's encoder leaves the key unquoted, and the encoder
			// puts it in double quotes, because a key cannot be a literal
			// block.
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]int{"\xff\n": 1},
			encode: true,
			err: "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a: value does not encode: " +
				"string holds the byte 0xff, which is not UTF-8",
		},
		"string with a byte that is not UTF-8 that go-yaml's encoder writes in double quotes in a flow sequence": {
			before: "a: [1]\n",
			path:   paths.Doc().Child("a"),
			value:  []string{"x: \xff"},
			encode: true,
			err: "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a: value does not encode: " +
				"string holds the byte 0xff, which is not UTF-8",
		},
		"string with a byte that is not UTF-8 beside an anchor in the YAML of a marshaler": {
			// The encoder refuses the string, but the finder refuses the
			// anchor, so the Set fails with the anchor, after the check of
			// its reach.
			before: "a: q\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]any{"m": yamlMarshaler("&x 1"), "s": "\xff"},
			err: "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a to a value whose YAML holds the anchor &x, " +
				"and cafe does not write anchors or aliases",
		},
		"string with a byte that is not UTF-8 beside the YAML of a marshaler that the parser of niceyaml refuses": {
			// The check of the value reads the YAML of the marshaler
			// before the encode refuses the string.
			before: "a: q\n",
			path:   paths.Doc().Child("a"),
			value:  map[string]any{"m": yamlMarshaler("["), "s": "\xff"},
			err: "test.yaml:1:4: $.a: the parser of niceyaml refuses the YAML that the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes: sequence end token ']' not found at 1:1 of that YAML",
			engine: true,
		},
		"string with a control character in place of a quoted scalar through a merge key of a mapping written in place": {
			// Control: the string keeps the double quotes, which escape
			// the character, so the merge key in a refused form fails the
			// Set.
			before: "<<: {a: \"x\", p: 2}\n",
			path:   paths.MustParse("$.a"),
			value:  "\x01",
			err:    "which goes through a merge key that merges a mapping written in place",
		},
		"value of a marshaler with an anchor beside a key that go-yaml's encoder writes as a collection key": {
			// The key fails the round trip of the encode, whatever the
			// YAML of the marshaler holds.
			before: "a: 1\n",
			path:   paths.MustParse("$.b"),
			value:  map[string]any{"x": yamlMarshaler("&q 1\n"), "y": map[[1]int]int{{1}: 1}},
			engine: true,
			err:    `go-yaml's encoder writes a key of type [1]int as a collection key, which does not read back as a key of that type`,
		},
		"value of a marshaler with an alias that the YAML does not anchor": {
			// Control: the alias makes go-yaml's decoder refuse the text
			// of the encode, and the Set fails with the alias.
			before: "a: 1\n",
			path:   paths.MustParse("$.b"),
			value:  map[string]any{"x": yamlMarshaler("*q\n"), "y": 1},
			err:    "sets $.b to a value whose YAML holds the alias *q",
		},
		"string of the text of a block scalar and a line break at the end of a text without a line break": {
			// Go-yaml reads the scalar as "x", so the Set writes the line
			// break that ends the string.
			before: stringtest.JoinLF("a: |", "  x"),
			path:   paths.MustParse("$.a"),
			value:  "x\n",
			want:   stringtest.LinesLF("a: |", "  x"),
		},
		"string with a line break at a block scalar at the end of a text without a line break": {
			// Control.
			before: stringtest.JoinLF("a: |", "  x"),
			path:   paths.MustParse("$.a"),
			value:  "y\n",
			want:   stringtest.LinesLF("a: |", "  y"),
		},
		"value that holds two keys of one text that a decode reads as one": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3). Control: the int 1 and the string "1" read as the key
			// "1".
			before: "m: {}\n",
			path:   paths.MustParse("$.m.x"),
			value:  map[any]any{1: "a", "1": "b"},
			err: stringtest.JoinLF(
				`test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.x, `+
					`but the value it writes holds two keys that a decode reads as "1"`,
				"|-- remove one of the two",
				"`-- cafe.jacobcolvin.com/v1 sets $.m.x",
			),
		},
		"value below an alias that holds two keys of one text that a decode reads as one": {
			// The problem binds below the anchored value, where the text
			// holds the place after the Set writes it (fix19 F6). The
			// detail names the place by the path of the Set.
			before: stringtest.LinesLF("base: &b", "  sub: {k: 1}", "md: *b"),
			path:   paths.MustParse("$.md.sub.z"),
			value:  map[any]any{1: "a", "1": "b"},
			err: stringtest.JoinLF(
				`test.yaml:2:3: $.base.sub: cafe.jacobcolvin.com/v1 sets $.md.sub.z, `+
					`but the value it writes holds two keys that a decode reads as "1"`,
				"|-- remove one of the two",
				"`-- cafe.jacobcolvin.com/v1 sets $.md.sub.z",
			),
		},
		"value at an existing place that holds two keys that a decode reads as one": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3).
			before: "m: 1\n",
			path:   paths.MustParse("$.m"),
			value:  map[any]any{1.0: "a", 1: "b"},
			err: `test.yaml:1:4: $.m: cafe.jacobcolvin.com/v1 sets $.m, but the value it writes holds two keys ` +
				`that a decode reads as "1"`,
		},
		"value at a new nested place that holds two keys that a decode reads as one": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3).
			before: "m: {}\n",
			path:   paths.MustParse("$.m.n.o"),
			value:  map[any]any{1.0: "a", 1: "b"},
			err: `test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.n.o, but the value it writes holds two ` +
				`keys that a decode reads as "1"`,
		},
		"value that holds a mapping of two keys that a decode reads as one": {
			// The user's text does not hold the key. So the problem binds
			// where an error at the value that the Set writes binds (fix19
			// A3).
			before: stringtest.LinesLF("m:", "  a: 1"),
			path:   paths.MustParse("$.m.y"),
			value:  map[string]any{"x": map[any]any{16: "a", 16.0: "b"}},
			err: `test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.y, but the value it writes holds two ` +
				`keys that a decode reads as "16"`,
		},
		"key that a decode reads apart from a key of the same digits": {
			// The decode reads 1e3 as the string "1e3", not as 1000.
			before: stringtest.LinesLF("m:", "  1e3: a"),
			path:   paths.MustParse("$.m.1000"),
			value:  "b",
			want:   stringtest.LinesLF("m:", "  1e3: a", `  "1000": b`),
		},
		"new key of a mapping item of a flow sequence without braces": {
			before: stringtest.LinesLF("f: [0, a: 1, 2] # c"),
			path:   paths.MustParse("$.f[1].b"),
			value:  2,
			err:    "test.yaml:1:8: $.f[1].a: cafe.jacobcolvin.com/v1 sets $.f[1].b, which reaches a pair without braces in a flow sequence, and cafe does not edit inside such a pair",
		},
		"new mapping in a mapping item of a flow sequence without braces": {
			before: stringtest.LinesLF("f: [", "  a: 1,", "  2", " ]"),
			path:   paths.MustParse("$.f[0].b.c"),
			value:  2,
			err:    "test.yaml:2:3: $.f[0].a: cafe.jacobcolvin.com/v1 sets $.f[0].b.c, which reaches a pair without braces in a flow sequence, and cafe does not edit inside such a pair",
		},
		"new key of an anchored mapping that an alias item of a flow sequence reads": {
			before: stringtest.LinesLF("d: &d", "  a: 1", "  b: 2", "s: [*d]"),
			path:   paths.MustParse("$.s[0].z"),
			value:  3,
			want:   stringtest.LinesLF("d: &d", "  a: 1", "  b: 2", "  z: 3", "s: [*d]"),
		},
		"new key of an anchored mapping with an empty first value that an alias item of a flow sequence reads": {
			before: stringtest.LinesLF("defaults: &defaults", "  image:", "  replicas: 1", "services: [*defaults]"),
			path:   paths.MustParse("$.services[0].port"),
			value:  80,
			want: stringtest.LinesLF(
				"defaults: &defaults", "  image:", "  replicas: 1", "  port: 80", "services: [*defaults]",
			),
		},
		"new key of an anchored mapping with an empty last value that an alias item of a flow sequence reads": {
			before: stringtest.LinesLF("x: &x", "  uses: v4", "  with:", "steps: [*x]"),
			path:   paths.MustParse("$.steps[0].name"),
			value:  "checkout",
			want:   stringtest.LinesLF("x: &x", "  uses: v4", "  with:", "  name: checkout", "steps: [*x]"),
		},
		"new key of an anchored mapping with comments that an alias item of a flow sequence reads": {
			before: stringtest.LinesLF(
				"d: &d # d", "  a: # c", "  b: 1 # b", "s: [", "  0, # zero", "  *d, # alias", " ]",
			),
			path:  paths.MustParse("$.s[1].z"),
			value: 2,
			err:   "test.yaml:4:4: $.s: cafe.jacobcolvin.com/v1 sets $.s[1].z, which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"new mapping in an anchored mapping that an alias item of a flow sequence reads": {
			before: stringtest.LinesLF("d: &d", "  a: # c", "  b: 1", "s: [*d] # s"),
			path:   paths.MustParse("$.s[0].z.y"),
			value:  2,
			want:   stringtest.LinesLF("d: &d", "  a: # c", "  b: 1", "  z:", "    \"y\": 2", "s: [*d] # s"),
		},
		"scalar keeps the comment": {
			before: stringtest.LinesLF("spec:", "  cost: 45 # kr"),
			path:   spec.Child("cost"),
			value:  50,
			want:   stringtest.LinesLF("spec:", "  cost: 50 # kr"),
		},
		"NaN": {
			before: stringtest.LinesLF("spec:", "  cost: 45 # kr"),
			path:   spec.Child("cost"),
			value:  math.NaN(),
			want:   stringtest.LinesLF("spec:", "  cost: .nan # kr"),
		},
		"string keeps its quotes": {
			before: stringtest.LinesLF("spec:", `  open: "07:00"`),
			path:   spec.Child("open"),
			value:  "08:00",
			want:   stringtest.LinesLF("spec:", `  open: "08:00"`),
		},
		"string keeps its double quotes in a flow mapping": {
			before: `m: {a: "q", b: 1}` + "\n",
			path:   paths.MustParse("$.m.a"),
			value:  "hello",
			want:   `m: {a: "hello", b: 1}` + "\n",
		},
		"string keeps its single quotes in a flow mapping": {
			before: "m: {a: 'q', b: 1}\n",
			path:   paths.MustParse("$.m.a"),
			value:  "it's",
			want:   "m: {a: 'it''s', b: 1}\n",
		},
		"plain string in a flow mapping takes the text of go-yaml's flow encoder": {
			before: "m: {a: q, b: 1}\n",
			path:   paths.MustParse("$.m.a"),
			value:  "x: y",
			want:   `m: {a: "x: y", b: 1}` + "\n",
		},
		"string keeps its double quotes in a flow sequence": {
			before: `m: ["q", 1]` + "\n",
			path:   paths.MustParse("$.m[0]"),
			value:  "hello",
			want:   `m: ["hello", 1]` + "\n",
		},
		"string keeps its single quotes in a flow sequence": {
			before: "m: ['q', 1]\n",
			path:   paths.MustParse("$.m[0]"),
			value:  "hello",
			want:   "m: ['hello', 1]\n",
		},
		"string with a control character keeps its double quotes in a flow mapping": {
			// The double quotes escape U+0001, so the text reads back.
			before: `m: {a: "q"}` + "\n",
			path:   paths.MustParse("$.m.a"),
			value:  "a\x01b",
			want:   `m: {a: "a\u0001b"}` + "\n",
		},
		"write-back of a decoded string with a control character in a flow mapping": {
			before: `m: {a: "a\u0001b"}` + "\n",
			path:   paths.MustParse("$.m.a"),
			value:  "a\x01b",
			want:   `m: {a: "a\u0001b"}` + "\n",
		},
		"string with a control character over a plain scalar in a flow mapping": {
			// The string takes double quotes, which escape U+0001.
			before: "m: {a: q}\n",
			path:   paths.MustParse("$.m.a"),
			value:  "a\x01b",
			want:   `m: {a: "a\x01b"}` + "\n",
		},
		"string with a byte that is not UTF-8 over a plain scalar in a flow mapping": {
			before: "m: {a: q}\n",
			path:   paths.MustParse("$.m.a"),
			value:  "a\xffb",
			err: "1:8: $.m.a: cafe.jacobcolvin.com/v1 cannot write the value of $.m.a: value does not encode: " +
				"string holds the byte 0xff, which is not UTF-8",
			encode: true,
		},
		"marshaler whose tag holds a control character": {
			// YAML allows only URI characters in a tag, so the problem is
			// the marshaler's.
			before: "a: 1\n",
			path:   paths.MustParse("$.a"),
			value:  yamlMarshaler("!t\x01 v\n"),
			err: "1:4: $.a: cafe.jacobcolvin.com/v1 cannot write the value of $.a: the MarshalYAML method of " +
				"edit_test.yamlMarshaler writes a malformed tag at 1:1 of that YAML, which YAML does not allow",
		},
		"string of several lines keeps its double quotes": {
			before: stringtest.LinesLF(`a: "q" # c`, "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  "x\ny",
			want:   stringtest.LinesLF(`a: "x\ny" # c`, "b: 1"),
		},
		"string of several lines takes double quotes over a single-quoted scalar": {
			// A single-quoted scalar does not have escapes.
			before: "a: 'q'\n",
			path:   paths.Doc().Child("a"),
			value:  "x\ny",
			want:   `a: "x\ny"` + "\n",
		},
		"string with a next line character keeps its single quotes": {
			// YAML allows U+0085 in a text.
			before: "a: 'q'\n",
			path:   paths.Doc().Child("a"),
			value:  "x\u0085y",
			want:   "a: 'x\u0085y'\n",
		},
		"string with a control rune past U+FFFF keeps its quotes": {
			before: stringtest.LinesLF("spec:", `  tag: "q"`),
			path:   spec.Child("tag"),
			value:  "a\U000E0001",
			want:   stringtest.LinesLF("spec:", `  tag: "a\U000e0001"`),
		},
		"number over a quoted string": {
			before: stringtest.LinesLF("spec:", `  size: "3"`),
			path:   spec.Child("size"),
			value:  2,
			want:   stringtest.LinesLF("spec:", "  size: 2"),
		},
		"list over a scalar": {
			before: stringtest.LinesLF(
				"spec:",
				"  tags: vegan",
				"  price: 5",
			),
			path:  spec.Child("tags"),
			value: []string{"vegan"},
			want: stringtest.LinesLF(
				"spec:",
				"  tags:",
				"    - vegan",
				"  price: 5",
			),
		},
		"list over a tagged scalar": {
			// Go-yaml reads a quoted scalar under !!str as YAML does.
			before: stringtest.LinesLF("spec:", "  tags: !!str 'vegan'"),
			path:   spec.Child("tags"),
			value:  []string{"vegan"},
			want:   stringtest.LinesLF("spec:", "  tags:", "    - vegan"),
		},
		"block mapping over a block mapping": {
			before: stringtest.LinesLF(
				"spec:",
				"  wifi: # router",
				"    security: wep",
				"    # old",
				"  price: 5",
			),
			path:  spec.Child("wifi"),
			value: map[string]any{"mode": "wpa3", "ssid": "fika"},
			want: stringtest.LinesLF(
				"spec:",
				"  wifi: # router",
				"    mode: wpa3",
				"    ssid: fika",
				"  price: 5",
			),
		},
		"scalar over a block mapping": {
			before: stringtest.LinesLF(
				"spec:",
				"  wifi: # router",
				"    security: wep",
				"  price: 5",
			),
			path:  spec.Child("wifi"),
			value: "off",
			want: stringtest.LinesLF(
				"spec:",
				`  wifi: "off" # router`,
				"  price: 5",
			),
		},
		"scalar over a block mapping without a comment": {
			before: stringtest.LinesLF(
				"spec:",
				"  wifi:",
				"    security: wep",
				"    mode: open",
				"  price: 5",
			),
			path:  spec.Child("wifi"),
			value: "off",
			want: stringtest.LinesLF(
				"spec:",
				`  wifi: "off"`,
				"  price: 5",
			),
		},
		"scalar over an anchored block mapping": {
			before: stringtest.LinesLF("milk: &oat", "  name: x", "  cost: 5 # kr", "other: 1"),
			path:   paths.Doc().Child("milk"),
			value:  "z",
			want:   stringtest.LinesLF("milk: &oat z", "other: 1"),
		},
		"scalar over an anchored block mapping with a key comment": {
			before: stringtest.LinesLF("milk: &oat # top", "  name: x # n", "  cost: 5 # kr"),
			path:   paths.Doc().Child("milk"),
			value:  "z",
			want:   "milk: &oat z # top\n",
		},
		"scalar over a tagged block mapping": {
			before: stringtest.LinesLF("milk: !!map # top", "  name: x # n", "other: 1"),
			path:   paths.Doc().Child("milk"),
			value:  "z",
			want:   stringtest.LinesLF("milk: z # top", "other: 1"),
		},
		"scalar over a block mapping item": {
			before: stringtest.LinesLF("l:", "  - k: v", "    j: w # c"),
			path:   paths.MustParse("$.l[0]"),
			value:  "z",
			want:   stringtest.LinesLF("l:", "  - z"),
		},
		"scalar over an anchored item": {
			before: stringtest.LinesLF("l:", "  - &a", "    k: v # c"),
			path:   paths.MustParse("$.l[0]"),
			value:  "z",
			want:   stringtest.LinesLF("l:", "  - &a z"),
		},
		"scalar over a mapping item with a comment line after it": {
			before: stringtest.LinesLF("l:", "  - k: v", "    # end", "x: 1"),
			path:   paths.MustParse("$.l[0]"),
			value:  "z",
			want:   stringtest.LinesLF("l:", "  - z", "x: 1"),
		},
		"mapping over an anchored block mapping": {
			before: stringtest.LinesLF("milk: &oat", "  name: x", "other: 1"),
			path:   paths.Doc().Child("milk"),
			value:  map[string]int{"a": 1},
			want:   stringtest.LinesLF("milk: &oat", "  a: 1", "other: 1"),
		},
		"mapping over a tagged block mapping": {
			before: stringtest.LinesLF("milk: !!map", "  name: x"),
			path:   paths.Doc().Child("milk"),
			value:  map[string]int{"a": 1},
			want:   stringtest.LinesLF("milk:", "  a: 1"),
		},
		"mapping over an anchored block mapping that an alias reads": {
			before: stringtest.LinesLF("milk: &oat", "  name: x", "d: *oat"),
			path:   paths.Doc().Child("milk"),
			value:  map[string]int{"a": 1},
			want:   stringtest.LinesLF("milk: &oat", "  a: 1", "d: *oat"),
		},
		"sequence over an anchored block sequence": {
			before: stringtest.LinesLF("s: &q", "  - 1"),
			path:   paths.Doc().Child("s"),
			value:  []int{7, 8},
			want:   stringtest.LinesLF("s: &q", "  - 7", "  - 8"),
		},
		"scalar over a block sequence": {
			before: stringtest.LinesLF(
				"spec:",
				"  tags:",
				"  - vegan",
				"  - oat",
			),
			path:  spec.Child("tags"),
			value: "none",
			want:  stringtest.LinesLF("spec:", "  tags: none"),
		},
		"one-entry mapping over a mapping item": {
			before: stringtest.LinesLF("l:", "  - k: v", "    j: w", "x: 1"),
			path:   paths.MustParse("$.l[0]"),
			value:  map[string]int{"a": 1},
			want:   stringtest.LinesLF("l:", "  - a: 1", "x: 1"),
		},
		"one-item sequence over a sequence item": {
			before: stringtest.LinesLF("l:", "  - - a", "    - b", "x: 1"),
			path:   paths.MustParse("$.l[0]"),
			value:  []string{"z"},
			want:   stringtest.LinesLF("l:", "  - - z", "x: 1"),
		},
		"value of an entry with none": {
			before: stringtest.LinesLF(
				"spec:",
				"  wifi:",
				"  price: 5",
			),
			path:  spec.Child("wifi"),
			value: "open",
			want: stringtest.LinesLF(
				"spec:",
				"  wifi: open",
				"  price: 5",
			),
		},
		"empty value of a flow mapping before a comma": {
			before: stringtest.LinesLF("m: {a: , b: 1}"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			want:   stringtest.LinesLF("m: {a: 3, b: 1}"),
		},
		"empty value at the end of a flow mapping": {
			before: stringtest.LinesLF("m: {b: 1, a:  }"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			want:   stringtest.LinesLF("m: {b: 1, a: 3}"),
		},
		"empty value of a flow mapping of several lines before a comma and a comment": {
			before: stringtest.LinesLF("m: {", "  a: , # c", "  b: 1", " }"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			err:    "test.yaml:1:4: $.m: cafe.jacobcolvin.com/v1 sets $.m.a, which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"empty value with spaces at the end of its line": {
			before: stringtest.LinesCRLF("m:", "  a: \t ", "  b: 1"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			want:   stringtest.LinesCRLF("m:", "  a: 3", "  b: 1"),
		},
		"empty item with spaces at the end of its line": {
			before: stringtest.LinesLF("l:", "  -  ", "  - 1"),
			path:   paths.MustParse("$.l[0]"),
			value:  3,
			want:   stringtest.LinesLF("l:", "  - 3", "  - 1"),
		},
		"empty value with spaces before a comment": {
			before: stringtest.LinesLF("m:", "  a:  # c", "  b: 1"),
			path:   paths.MustParse("$.m.a"),
			value:  3,
			want:   stringtest.LinesLF("m:", "  a: 3  # c", "  b: 1"),
		},
		"new key at the end of a mapping": {
			before: stringtest.LinesLF(
				"spec:",
				"  price: 45 # kr",
				"# trailing",
			),
			path:  spec.Child("currency"),
			value: "SEK",
			want: stringtest.LinesLF(
				"spec:",
				"  price: 45 # kr",
				"  currency: SEK",
				"# trailing",
			),
		},
		"new key in a mapping that starts with a merge key": {
			before: stringtest.LinesLF("base: &b", "  k: 1", "soy:", "  <<: *b", "  z: 3", "x: 1"),
			path:   paths.MustParse("$.soy.price"),
			value:  2,
			want:   stringtest.LinesLF("base: &b", "  k: 1", "soy:", "  <<: *b", "  z: 3", "  price: 2", "x: 1"),
		},
		"new key in a mapping that holds only a merge key": {
			before: stringtest.LinesLF("base: &b", "  k: 1", "soy:", "  <<: *b", "x: 1"),
			path:   paths.MustParse("$.soy.price"),
			value:  2,
			want:   stringtest.LinesLF("base: &b", "  k: 1", "soy:", "  <<: *b", "  price: 2", "x: 1"),
		},
		"key that an earlier merge key also brings in": {
			before: stringtest.LinesLF("d: &d", "  port: 80", "svc:", "  <<: *d", "  port: 8080"),
			path:   paths.MustParse("$.svc.port"),
			value:  9090,
			want:   stringtest.LinesLF("d: &d", "  port: 80", "svc:", "  <<: *d", "  port: 9090"),
		},
		"block sequence through an alias in a flow sequence": {
			before: stringtest.LinesLF("a: &x", "  k:", "    - 1", "b: [*x]"),
			path:   paths.MustParse("$.b[0].k"),
			value:  []int{2, 3},
			want:   stringtest.LinesLF("a: &x", "  k:", "    - 2", "    - 3", "b: [*x]"),
		},
		"anchored entry of the mapping that merges it": {
			before: stringtest.LinesLF("soy:", "  base: &b", "    k: 1", "  <<: *b", "  name: s"),
			path:   paths.MustParse("$.soy.base"),
			value:  "z",
			err:    "test.yaml:4:3: $.soy: cafe.jacobcolvin.com/v1 sets $.soy.base, which leaves <<: *b at 4:3 reading a value other than a mapping, and cafe does not merge a value other than a mapping",
		},
		"new mapping above a key": {
			before: stringtest.LinesLF("metadata:", "    name: yamull"),
			path:   spec.Child("currency"),
			value:  "SEK",
			want: stringtest.LinesLF(
				"metadata:",
				"    name: yamull",
				"spec:",
				"    currency: SEK",
			),
		},
		"new key in a flow mapping": {
			before: "spec: {price: 65}\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			want:   "spec: {price: 65, currency: SEK}\n",
		},
		"new key below an empty mapping that the edit wrote": {
			before: stringtest.LinesLF(
				"spec:",
				"  extras:",
				"    oat: ~",
			),
			path:      spec.Child("extras", "oat"),
			value:     map[string]any{},
			thenKey:   "price",
			thenValue: 0,
			want: stringtest.LinesLF(
				"spec:",
				"  extras:",
				"    oat:",
				"      price: 0",
			),
		},
		"new key below an empty mapping that the edit wrote before a comment": {
			before:    stringtest.LinesLF("spec:", "  oat: ~ # c"),
			path:      spec.Child("oat"),
			value:     map[string]any{},
			thenKey:   "price",
			thenValue: 0,
			want:      stringtest.LinesLF("spec:", "  oat: # c", "    price: 0"),
		},
		"new key below an empty mapping that the edit wrote before a comment in an item": {
			before:    stringtest.LinesLF("l:", "  - ~ # c"),
			path:      paths.MustParse("$.l[0]"),
			value:     map[string]any{},
			thenKey:   "price",
			thenValue: 0,
			want:      stringtest.LinesLF("l:", "  - # c", "    price: 0"),
		},
		"item past the last": {
			before: stringtest.LinesLF(
				"spec:",
				"  tags:",
				"    - a",
			),
			path:  spec.Child("tags").Index(1),
			value: "b",
			want: stringtest.LinesLF(
				"spec:",
				"  tags:",
				"    - a",
				"    - b",
			),
		},
		"string of two lines past the last item": {
			before: stringtest.LinesLF("spec:", "  tags:", "    - a"),
			path:   spec.Child("tags").Index(1),
			value:  "b\nc",
			want:   stringtest.LinesLF("spec:", "  tags:", "    - a", "    - |-", "      b", "      c"),
		},
		"item past the last of a flow sequence": {
			before: stringtest.LinesLF("spec:", "  tags: [a]"),
			path:   spec.Child("tags").Index(1),
			value:  "b",
			want:   stringtest.LinesLF("spec:", "  tags: [a, b]"),
		},
		"new key in a flow mapping with a trailing comma": {
			before: "spec: {price: 65, size: M,}\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			want:   "spec: {price: 65, size: M, currency: SEK,}\n",
		},
		"new key in a flow mapping of several lines with a trailing comma": {
			before: stringtest.LinesLF("{", "  price: 65,", "  size: M,", "}"),
			path:   paths.Doc().Child("currency"),
			value:  "SEK",
			want:   stringtest.LinesLF("{", "  price: 65,", "  size: M, currency: SEK,", "}"),
		},
		"new key in a flow mapping with a comment after its last entry": {
			before: stringtest.LinesLF("spec: {price: 65, # kr", " }"),
			path:   spec.Child("currency"),
			value:  "SEK",
			err:    "test.yaml:1:7: $.spec: cafe.jacobcolvin.com/v1 sets $.spec.currency, which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"item past the last of a flow sequence with a trailing comma": {
			before: stringtest.LinesLF("spec:", "  tags: [a, b,]"),
			path:   spec.Child("tags").Index(2),
			value:  "c",
			want:   stringtest.LinesLF("spec:", "  tags: [a, b, c,]"),
		},
		"item past the last of a flow sequence with a comment after its last item": {
			before: stringtest.LinesLF("spec:", "  tags: [a # last", "   ]"),
			path:   spec.Child("tags").Index(1),
			value:  "b",
			err:    "test.yaml:2:9: $.spec.tags: cafe.jacobcolvin.com/v1 sets $.spec.tags[1], which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"below a scalar": {
			before: "spec: 5\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			err:    "cafe.jacobcolvin.com/v1 sets $.spec.currency, but spec holds a scalar",
		},
		"two levels below a scalar": {
			// The text holds spec, the deepest value on the path, so the
			// problem binds there.
			before: "spec: 5\n",
			path:   spec.Child("currency").Child("code"),
			value:  "SEK",
			err:    "test.yaml:1:7: $.spec: cafe.jacobcolvin.com/v1 sets $.spec.currency.code, but spec holds a scalar",
		},
		"two levels below a scalar that a merge key brings in": {
			// The path looks k up in a mapping that a refused merge key
			// holds, before it meets the scalar, so the refusal comes
			// first.
			before: stringtest.LinesLF("8:", "  <<: &x0 {c: q, k: q}", "<<: *x0"),
			path:   paths.MustParse("$.k.16.y"),
			value:  1,
			err: "test.yaml:2:3: $.8: cafe.jacobcolvin.com/v1 sets $.k.16.y, which goes through a merge key whose " +
				"value has an anchor",
		},
		"two levels below a scalar that a kept merge key brings in": {
			// The problem binds at the value that the merge key brings in,
			// under the path of that value in the user's text (fix19 P56).
			before: stringtest.LinesLF("x0: &x0 {c: q, k: q}", "<<: *x0"),
			path:   paths.MustParse("$.k.16.y"),
			value:  1,
			err:    "test.yaml:1:19: $.x0.k: cafe.jacobcolvin.com/v1 sets $.k.16.y, but k holds a scalar",
		},
		"two levels below an alias of a scalar": {
			before: stringtest.LinesLF("x: &x q", "m: *x"),
			path:   paths.MustParse("$.m.a.b"),
			value:  1,
			err:    "test.yaml:2:4: $.m: cafe.jacobcolvin.com/v1 sets $.m.a.b, but m holds a scalar",
		},
		"below a null": {
			// A null does not hold content, so the Set creates a mapping
			// there.
			before: "spec:\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			want:   stringtest.LinesLF("spec:", "  currency: SEK"),
		},
		"below a null whose entries are comment lines": {
			// The Set writes the new entry above the comment lines, as a
			// Set of an empty mapping and then a Set of the entry do.
			before: stringtest.LinesLF("securityContext:", "  # runAsUser: 1000", "name: web"),
			path:   paths.MustParse("$.securityContext.runAsNonRoot"),
			value:  true,
			want: stringtest.LinesLF(
				"securityContext:", "  runAsNonRoot: true", "  # runAsUser: 1000", "name: web",
			),
		},
		"below a null with a comment after it": {
			before: stringtest.LinesLF("spec: ~ # todo", "  # size: M", "x: 1"),
			path:   spec.Child("price", "amount"),
			value:  65,
			want:   stringtest.LinesLF("spec: # todo", "  price:", "    amount: 65", "  # size: M", "x: 1"),
		},
		"below a null under the null tag": {
			before: stringtest.LinesLF("spec: !!null ~", "x: 1"),
			path:   spec.Child("currency"),
			value:  "SEK",
			want:   stringtest.LinesLF("spec:", "  currency: SEK", "x: 1"),
		},
		"below a scalar under the string tag that reads like null": {
			// A decode reads "~", not null, so the scalar holds content.
			before: "spec: !!str ~\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			err:    "test.yaml:1:13: $.spec: cafe.jacobcolvin.com/v1 sets $.spec.currency, but spec holds a scalar",
		},
		"below an empty value of a flow mapping": {
			before: "{a: , b: 1}\n",
			path:   paths.MustParse("$.a.c"),
			value:  1,
			want:   "{a: {c: 1}, b: 1}\n",
		},
		"below an empty item": {
			before: stringtest.LinesLF("- ", "- 1"),
			path:   paths.MustParse("$[0].c"),
			value:  1,
			want:   stringtest.LinesLF("- c: 1", "- 1"),
		},
		"below a null root": {
			before: "~\n",
			path:   paths.MustParse("$.a"),
			value:  1,
			want:   "a: 1\n",
		},
		"below an alias of a null": {
			// The Set writes the mapping at the anchor, so each alias
			// reads it.
			before: stringtest.LinesLF("a: &x ~", "b: *x"),
			path:   paths.MustParse("$.b.c"),
			value:  1,
			want:   stringtest.LinesLF("a: &x", "  c: 1", "b: *x"),
		},
		"below an anchored null item": {
			// An anchor on the line of a collection in an item keeps the
			// collection in flow style, as for a Set of an empty mapping
			// there and then of the entry.
			before: stringtest.LinesLF("- &x ~", "- *x"),
			path:   paths.MustParse("$[1].c"),
			value:  1,
			want:   stringtest.LinesLF("- &x {c: 1}", "- *x"),
		},
		"item of a null": {
			before: stringtest.LinesLF("tags:   # todo", "  # - a", "x: 1"),
			path:   paths.Doc().Child("tags").Index(0),
			value:  "b",
			want:   stringtest.LinesLF("tags:   # todo", "  - b", "  # - a", "x: 1"),
		},
		"item past the first of a null": {
			before: "tags:\n",
			path:   paths.Doc().Child("tags").Index(1),
			value:  "b",
			err:    "test.yaml:1:6: $.tags: cafe.jacobcolvin.com/v1 sets $.tags[1], but tags holds null",
		},
		"item of a null with a placement": {
			before: "tags:\n",
			path:   paths.Doc().Child("tags").Index(0),
			value:  "b",
			opts:   []edit.SetOption{edit.First()},
			err:    "cafe.jacobcolvin.com/v1 sets $.tags[0] first, but $.tags[0] is an item",
		},
		"below a null in a flow mapping with a comment inside it": {
			// The call reaches the flow mapping before it fills the null,
			// so the zone of the mapping refuses it.
			before: stringtest.LinesLF("a: {", "  b: ~, # c", "  d: 1", " }"),
			path:   paths.MustParse("$.a.b.k"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a.b.k, which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"item of a null in a flow mapping with a comment inside it": {
			before: stringtest.LinesLF("a: {", "  b: ~, # c", "  d: 1", " }"),
			path:   paths.MustParse("$.a.b[0]"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a.b[0], which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"below a null item of a flow sequence with a comment inside it": {
			before: stringtest.LinesLF("a: [", "  ~, # c", "  1", " ]"),
			path:   paths.MustParse("$.a[0].k"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a[0].k, which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"item of a null item of a flow sequence with a comment inside it": {
			before: stringtest.LinesLF("a: [", "  ~, # c", "  1", " ]"),
			path:   paths.MustParse("$.a[0][0]"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 sets $.a[0][0], which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"below a null in a pair without braces": {
			before: "- [a: ~]\n",
			path:   paths.MustParse("$[0][0].a.k"),
			value:  1,
			err:    "test.yaml:1:4: $[0][0].a: cafe.jacobcolvin.com/v1 sets $[0][0].a.k, which reaches a pair without braces in a flow sequence, and cafe does not edit inside such a pair",
		},
		"below a null in an entry with an explicit key": {
			before: stringtest.LinesLF("? a", ": ~", "b: 1"),
			path:   paths.MustParse("$.a.c"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 sets $.a.c, which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"item of a null in an entry with an explicit key": {
			before: stringtest.LinesLF("? a", ": ~", "b: 1"),
			path:   paths.MustParse("$.a[0]"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 sets $.a[0], which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"below an explicit key without a value": {
			// A fill of the null writes text that reads as another key, so
			// the zone of the entry refuses the call before the fill.
			before: stringtest.LinesLF("? a", "b: 1"),
			path:   paths.MustParse("$.a.c"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 sets $.a.c, which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"item of an explicit key without a value": {
			before: stringtest.LinesLF("? a", "b: 1"),
			path:   paths.MustParse("$.a[0]"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 sets $.a[0], which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"below an explicit key without a value in a nested mapping": {
			before: stringtest.LinesLF("x:", "  ? a", "  b: 1"),
			path:   paths.MustParse("$.x.a.c"),
			value:  1,
			err:    "test.yaml:2:3: $.x.a: cafe.jacobcolvin.com/v1 sets $.x.a.c, which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"item of an explicit key without a value in an item": {
			before: stringtest.LinesLF("- ? a", "- 1"),
			path:   paths.MustParse("$[0].a[0]"),
			value:  1,
			err:    "test.yaml:1:3: $[0].a: cafe.jacobcolvin.com/v1 sets $[0].a[0], which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"entry below a null before a key": {
			before: "spec:\n",
			path:   spec.Child("currency"),
			value:  "SEK",
			opts:   []edit.SetOption{edit.Before("price")},
			err:    `cafe.jacobcolvin.com/v1 sets $.spec.currency before "price", but the document holds no $.spec.price`,
		},
		"item far past the last": {
			before: "tags: [a]\n",
			path:   paths.Doc().Child("tags").Index(3),
			value:  "b",
			err:    "cafe.jacobcolvin.com/v1 sets $.tags[3], but tags holds 1 item\n",
		},
		"item far past the last of two": {
			before: "tags: [a, b]\n",
			path:   paths.Doc().Child("tags").Index(3),
			value:  "c",
			err:    "cafe.jacobcolvin.com/v1 sets $.tags[3], but tags holds 2 items",
		},
		"item past the end of an empty sequence": {
			before: "tags: []\n",
			path:   paths.Doc().Child("tags").Index(1),
			value:  "b",
			err:    "cafe.jacobcolvin.com/v1 sets $.tags[1], but tags holds no items",
		},
		"item of a sequence that the document lacks": {
			before: "tags: [a]\n",
			path:   paths.Doc().Child("sizes").Index(0),
			value:  "s",
			want:   stringtest.LinesLF("tags: [a]", "sizes:", "  - s"),
		},
		"item past the first of a sequence that the document lacks": {
			before: "tags: [a]\n",
			path:   paths.Doc().Child("sizes").Index(1),
			value:  "s",
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.sizes[1], but the document holds no $.sizes",
		},
		"key of an item of a sequence that a mapping lacks": {
			before: "spec: {tags: [a]}\n",
			path:   paths.MustParse("$.spec.sizes[0].name"),
			value:  "s",
			want:   "spec: {tags: [a], sizes: [{name: s}]}\n",
		},
		"key of the item past the last": {
			before: stringtest.LinesLF("list:", "  - name: a"),
			path:   paths.MustParse("$.list[1].name"),
			value:  "b",
			want:   stringtest.LinesLF("list:", "  - name: a", "  - name: b"),
		},
		"sequences below a missing key": {
			before: "a: 1\n",
			path:   paths.MustParse("$.b[0].c[0].d"),
			value:  1,
			want:   stringtest.LinesLF("a: 1", "b:", "  - c:", "      - d: 1"),
		},
		"item past the first of a sequence below a missing key": {
			before: "a: 1\n",
			path:   paths.MustParse("$.b[0].c[1]"),
			value:  1,
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.b[0].c[1], but the document holds no $.b[0].c",
		},
		"flow below a sequence that the document lacks": {
			// The collections above the value take block style.
			before: "a: 1\n",
			path:   paths.MustParse("$.b[0].c"),
			value:  map[string]any{"x": 1},
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("a: 1", "b:", "  - c: {x: 1}"),
		},
		"flow item of a sequence that the document lacks": {
			before: "a: 1\n",
			path:   paths.MustParse("$.b[0]"),
			value:  map[string]any{"x": 1},
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("a: 1", "b:", "  - {x: 1}"),
		},
		"item of a sequence below a scalar": {
			before: "spec: 1\n",
			path:   paths.MustParse("$.spec.sizes[0]"),
			value:  "s",
			err:    "test.yaml:1:7: $.spec: cafe.jacobcolvin.com/v1 sets $.spec.sizes[0], but spec holds a scalar",
		},
		"anchored block mapping on one line keeps its alias": {
			before: stringtest.LinesLF(
				"spec:",
				"  oat: &milk",
				"    price: 5",
				"  soy: *milk",
			),
			path:  spec.Child("oat"),
			value: 6,
			want:  stringtest.LinesLF("spec:", "  oat: &milk 6", "  soy: *milk"),
		},
		"anchored block mapping with its alias as the first key of an item": {
			before: stringtest.LinesLF(
				"milk: &oat",
				"  name: x",
				"  cost: 5",
				"drinks:",
				"  - milk: *oat",
				"  - milk: *oat",
			),
			path:  paths.Doc().Child("milk"),
			value: "z",
			want:  stringtest.LinesLF("milk: &oat z", "drinks:", "  - milk: *oat", "  - milk: *oat"),
		},
		"anchored block mapping keeps its inner comments at its alias": {
			before: stringtest.LinesLF(
				"milk: &oat # on key",
				"  # Oat milk.",
				"  name: x # inner",
				"  cost: 5 # kr",
				"d:",
				"  m: *oat # the milk",
			),
			path:  paths.Doc().Child("milk"),
			value: 1,
			want:  stringtest.LinesLF("milk: &oat 1 # on key", "d:", "  m: *oat # the milk"),
		},
		"anchored block mapping with its alias in a flow sequence": {
			before: stringtest.LinesLF("milk: &oat", "  name: x", "d: [*oat]"),
			path:   paths.Doc().Child("milk"),
			value:  1,
			want:   stringtest.LinesLF("milk: &oat 1", "d: [*oat]"),
		},
		"anchored block scalar keeps its alias": {
			before: stringtest.LinesLF("s: &q |", "  text", "d:", "  m: *q"),
			path:   paths.Doc().Child("s"),
			value:  "z",
			want:   stringtest.LinesLF("s: &q z", "d:", "  m: *q"),
		},
		"anchored value keeps its alias": {
			before: stringtest.LinesLF(
				"tags: &diet vegan",
				"labels:",
				"  diet: *diet",
			),
			path:  paths.Doc().Child("tags"),
			value: []string{"vegan"},
			want:  stringtest.LinesLF("tags: &diet", "  - vegan", "labels:", "  diet: *diet"),
		},
		"line endings of the file": {
			before: stringtest.LinesCRLF("spec:", "  price: 45"),
			path:   spec.Child("currency"),
			value:  "SEK",
			want: stringtest.LinesCRLF(
				"spec:",
				"  price: 45",
				"  currency: SEK",
			),
		},
		"AST node with a named tag handle that the document declares": {
			// The encoder takes a named handle that its YAML does not
			// declare, because the document that gets the value can
			// declare it.
			before: "%TAG !e! tag:x,2000:\n---\na: !e!x 1\nb: 2\n",
			path:   paths.Doc().Child("b"),
			value:  namedTagValue,
			want:   "%TAG !e! tag:x,2000:\n---\na: !e!x 1\nb: !e!x 1\n",
		},
		"YAML of a marshaler with a named tag handle that the document declares": {
			before: "%TAG !e! tag:x,2000:\n---\na: !e!x 1\nb: 2\n",
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!e!x 9"),
			want:   "%TAG !e! tag:x,2000:\n---\na: !e!x 1\nb: !e!x 9\n",
		},
		"AST node with a named tag handle that the document does not declare": {
			// YAML allows a named handle only under a %TAG directive of
			// its document, so the check of the edited text refuses it.
			before: "a: 1\nb: 2\n",
			path:   paths.Doc().Child("b"),
			value:  namedTagValue,
			err:    undeclaredHandle,
			engine: true,
		},
		"YAML of a marshaler with a named tag handle that the document does not declare": {
			before: "a: 1\nb: 2\n",
			path:   paths.Doc().Child("b"),
			value:  yamlMarshaler("!e!x 9"),
			err:    undeclaredHandle,
			engine: true,
		},
		"file without a final newline": {
			before: stringtest.JoinLF("spec:", "  price: 45"),
			path:   spec.Child("currency"),
			value:  "SEK",
			want: stringtest.JoinLF(
				"spec:",
				"  price: 45",
				"  currency: SEK",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(tc.dup)}
			if tc.ref != "" {
				opts = append(opts, niceyaml.WithReferences(niceyaml.NewSourceFromString(tc.ref)))
			}

			d := newDoc(t, tc.before, opts...)

			set := func(ctx context.Context, n *edit.Node) error {
				err := n.Set(ctx, tc.value, tc.opts...)
				if err != nil || tc.thenKey == "" {
					return err
				}

				return n.At(paths.Current().Child(tc.thenKey)).Set(ctx, tc.thenValue)
			}

			var err error

			require.NotPanics(t, func() { err = applyAt(t, d, tc.path, set) })

			requireEachCall(t, d, err, tc.before, opts, func(d *edit.Doc) error {
				return applyAt(t, d, tc.path, set)
			})

			switch {
			case tc.panicked:
				require.ErrorAs(t, err, new(*niceyaml.PanicError))
				require.NotErrorIs(t, err, edit.ErrEngine)
				require.NotErrorIs(t, err, edit.ErrValue)
				require.False(t, niceyaml.IsInvalid(err))
				require.Equal(t, tc.before, d.Text())

			case tc.engine:
				require.ErrorIs(t, err, edit.ErrEngine)
				require.NotErrorIs(t, err, edit.ErrValue)
				require.NotErrorIs(t, err, encoder.ErrEncode)

			case tc.err != "":
				require.NotErrorIs(t, err, edit.ErrEngine)
			}

			if tc.encode {
				require.ErrorIs(t, err, edit.ErrValue)
				require.ErrorIs(t, err, encoder.ErrEncode)
			}

			requireEdit(t, d, err, tc.err, tc.want)
		})
	}

	t.Run("YAML of a marshaler that YAML reads otherwise than go-yaml", func(t *testing.T) {
		t.Parallel()

		// The YAML that a marshaler returns is text of the program. The
		// Set writes it into the document as the encoder reads it, with
		// the scanner and the parser of a decode of niceyaml. Each row
		// compares the value at the place with niceyaml's decode of that
		// YAML alone and with niceyaml's decode of the whole document
		// after the Set. So no row names the value that go-yaml reads.
		tcs := map[string]struct {
			yaml string
			want string
			opts []edit.SetOption
			// Whether the Set might fail with ErrEngine instead.
			engine bool
			// Whether the Set fails with ErrEncode.
			encode bool
		}{
			"block scalar under the int tag": {
				// The decoder refuses a block scalar under the tag, so the
				// encoder refuses it, and the Set leaves the text as it
				// was.
				yaml:   "!!int |\n  5\n",
				encode: true,
			},
			"verbatim int tag on a plain scalar": {
				yaml: "!<tag:yaml.org,2002:int> 5",
				want: "a: !<tag:yaml.org,2002:int> 5\n",
			},
			"int tag on a number with a leading zero": {
				yaml: "!!int 017",
				want: "a: !!int 017\n",
			},
			"str tag on a hexadecimal number": {
				yaml: "!!str 0x10",
				want: "a: !!str 0x10\n",
			},
			"str tag on a tilde": {
				yaml: "!!str ~",
				want: "a: !!str \"~\"\n",
			},
			"str tag on a capitalized null": {
				yaml: "!!str Null",
				want: "a: !!str \"Null\"\n",
			},
			"str tag on a tilde in a flow sequence": {
				yaml: "[!!str ~]",
				want: "a: [!!str \"~\"]\n",
			},
			"block scalar whose last line ends with a space under strip chomping": {
				// Go-yaml reads the block as "x". The encoder reads it as
				// "x ", as YAML does, and quotes the space.
				yaml: "|-\n  x \n",
				want: "a: \"x \"\n",
			},
			"int tag on an integer past the range of an int64": {
				// A control: yaml.Unmarshal reads the integer otherwise
				// than niceyaml's decode does. The Set either writes a
				// text that reads as the YAML of the marshaler or fails
				// with ErrEngine.
				yaml:   "!!int 18446744073709551615",
				engine: true,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				d := newDoc(t, "a: 1\n")

				err := applyAt(t, d, paths.Doc().Child("a"), func(ctx context.Context, n *edit.Node) error {
					return n.Set(ctx, yamlMarshaler(tc.yaml), tc.opts...)
				})
				if tc.encode {
					require.ErrorIs(t, err, edit.ErrValue)
					require.ErrorIs(t, err, encoder.ErrEncode)
					require.Equal(t, "a: 1\n", d.Text())

					return
				}

				if err != nil && tc.engine {
					require.ErrorIs(t, err, edit.ErrEngine)
					require.Equal(t, "a: 1\n", d.Text())

					return
				}

				require.NoError(t, err)

				if tc.want != "" {
					require.Equal(t, tc.want, d.Text())
				}

				alone, err := niceyaml.NewSourceFromString(tc.yaml).Document()
				require.NoError(t, err)

				want, err := alone.Decode[any](t.Context())
				require.NoError(t, err)

				whole, err := niceyaml.NewSourceFromString(d.Text()).Document()
				require.NoError(t, err)

				got, err := whole.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				require.Equal(t, want, got["a"])
			})
		}
	})
}

func FuzzNode_Set(f *testing.F) {
	addDocuments(f)

	f.Fuzz(func(t *testing.T, text []byte) {
		t.Parallel()

		editEntries(t, text, func(ctx context.Context, n *edit.Node) error {
			return n.Set(ctx, 7)
		})
	})
}

func TestNode_Set_Anchor(t *testing.T) {
	t.Parallel()

	// Each Set replaces an anchored value, and the value keeps the anchor,
	// so each alias of the anchor reads the new value.
	tcs := map[string]struct {
		value  any
		before string
		path   string
		want   string
		// The paths of the aliases of the anchor, each of which must
		// decode as the value at path does.
		aliases []string
	}{
		"scalar": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   2,
			want:    stringtest.LinesLF("a: &v 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"mapping": {
			// The Set keeps the anchor on the line of the key and writes
			// the mapping below it.
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   map[string]any{"x": 1},
			want:    stringtest.LinesLF("a: &v", "  x: 1", "b: *v"),
			aliases: []string{"$.b"},
		},
		"sequence": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   []any{1, 2},
			want:    stringtest.LinesLF("a: &v", "  - 1", "  - 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"block scalar": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   "x\ny\n",
			want:    stringtest.LinesLF("a: &v |", "  x", "  y", "b: *v"),
			aliases: []string{"$.b"},
		},
		"block scalar over a block scalar": {
			before:  stringtest.LinesLF("a: &v |", "  x", "b: *v"),
			path:    "$.a",
			value:   "y\nz\n",
			want:    stringtest.LinesLF("a: &v |", "  y", "  z", "b: *v"),
			aliases: []string{"$.b"},
		},
		"scalar over a block mapping": {
			before:  stringtest.LinesLF("a: &v", "  x: 1", "b: *v"),
			path:    "$.a",
			value:   5,
			want:    stringtest.LinesLF("a: &v 5", "b: *v"),
			aliases: []string{"$.b"},
		},
		"sequence over a block sequence": {
			before:  stringtest.LinesLF("a: &v", "  - 1", "b: *v"),
			path:    "$.a",
			value:   []any{2, 3},
			want:    stringtest.LinesLF("a: &v", "  - 2", "  - 3", "b: *v"),
			aliases: []string{"$.b"},
		},
		"item": {
			before:  stringtest.LinesLF("l:", "  - &v 1", "b: *v"),
			path:    "$.l[0]",
			value:   2,
			want:    stringtest.LinesLF("l:", "  - &v 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"mapping as an item": {
			// The Set writes the mapping below the "-", so the anchor does
			// not lie on its first key.
			before:  stringtest.LinesLF("l:", "  - &v 1", "b: *v"),
			path:    "$.l[0]",
			value:   map[string]any{"a": 1, "b": 2},
			want:    stringtest.LinesLF("l:", "  - &v", "    a: 1", "    b: 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"sequence as an item": {
			before:  stringtest.LinesLF("l:", "  - &v 1", "b: *v"),
			path:    "$.l[0]",
			value:   []any{1, 2},
			want:    stringtest.LinesLF("l:", "  - &v", "    - 1", "    - 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"sequence as an item of a sequence at the column of its key": {
			// YAML nests the sequence below the "-" only past its column,
			// though the sequence of l starts at the column of its key.
			before:  stringtest.LinesLF("l:", "- &v 1", "b: *v"),
			path:    "$.l[0]",
			value:   []any{1, 2},
			want:    stringtest.LinesLF("l:", "- &v", "  - 1", "  - 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"sequence over a block sequence of an item of a sequence at the column of its key": {
			before:  stringtest.LinesLF("l:", "- &v", "  - 3", "b: *v"),
			path:    "$.l[0]",
			value:   []any{1, 2},
			want:    stringtest.LinesLF("l:", "- &v", "  - 1", "  - 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"block scalar as an item": {
			before:  stringtest.LinesLF("l:", "  - &v 1", "b: *v"),
			path:    "$.l[0]",
			value:   "x\ny\n",
			want:    stringtest.LinesLF("l:", "  - &v |", "    x", "    y", "b: *v"),
			aliases: []string{"$.b"},
		},
		"nil": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   nil,
			want:    stringtest.LinesLF("a: &v null", "b: *v"),
			aliases: []string{"$.b"},
		},
		"item of a flow sequence": {
			before:  "f: [&v 1, *v]\n",
			path:    "$.f[0]",
			value:   2,
			want:    "f: [&v 2, *v]\n",
			aliases: []string{"$.f[1]"},
		},
		"mapping over a flow mapping": {
			// The user wrote the old mapping in flow style, so the new one
			// keeps it.
			before:  stringtest.LinesLF("a: &v {k: 1}", "b: *v"),
			path:    "$.a",
			value:   map[string]any{"k": 2},
			want:    stringtest.LinesLF("a: &v {k: 2}", "b: *v"),
			aliases: []string{"$.b"},
		},
		"mapping over an empty flow mapping": {
			before:  stringtest.LinesLF("a: &v {}", "b: *v"),
			path:    "$.a",
			value:   map[string]any{"k": 2},
			want:    stringtest.LinesLF("a: &v", "  k: 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"value that two aliases read": {
			before:  stringtest.LinesLF("a: &v 1", "b: [*v, *v]"),
			path:    "$.a",
			value:   map[string]any{"k": 1},
			want:    stringtest.LinesLF("a: &v", "  k: 1", "b: [*v, *v]"),
			aliases: []string{"$.b[0]", "$.b[1]"},
		},
		"mapping that a merge key reads": {
			before:  stringtest.LinesLF("d: &d", "  x: 1", "m:", "  <<: *d"),
			path:    "$.d",
			value:   map[string]any{"y": 2},
			want:    stringtest.LinesLF("d: &d", `  "y": 2`, "m:", "  <<: *d"),
			aliases: []string{"$.m"},
		},
		"scalar with a tag after the anchor": {
			// The Set deletes the tag with the old value.
			before:  stringtest.LinesLF("a: &v !t 1", "b: *v"),
			path:    "$.a",
			value:   2,
			want:    stringtest.LinesLF("a: &v 2", "b: *v"),
			aliases: []string{"$.b"},
		},
		"scalar over a mapping with a comment after the anchor": {
			before:  stringtest.LinesLF("a: &v # c", "  x: 1", "b: *v"),
			path:    "$.a",
			value:   3,
			want:    stringtest.LinesLF("a: &v 3 # c", "b: *v"),
			aliases: []string{"$.b"},
		},
		"tagged scalar of a marshaler": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   yamlMarshaler("!t x"),
			want:    stringtest.LinesLF("a: &v !t x", "b: *v"),
			aliases: []string{"$.b"},
		},
		"tagged flow sequence of a marshaler": {
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   yamlMarshaler("!t [1]"),
			want:    stringtest.LinesLF("a: &v !t [1]", "b: *v"),
			aliases: []string{"$.b"},
		},
		"tagged block mapping of a marshaler": {
			// The Set writes the tag on the line of the anchor and the
			// mapping below them.
			before:  stringtest.LinesLF("a: &v 1", "b: *v"),
			path:    "$.a",
			value:   yamlMarshaler("!t\nk: 1\n"),
			want:    stringtest.LinesLF("a: &v !t", "  k: 1", "b: *v"),
			aliases: []string{"$.b"},
		},
		"value without an alias": {
			// The Set keeps the anchor also when no alias reads it.
			before: stringtest.LinesLF("a: &v 1", "b: 2"),
			path:   "$.a",
			value:  3,
			want:   stringtest.LinesLF("a: &v 3", "b: 2"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)
			path := paths.MustParse(tc.path)

			err := applyAt(t, d, path, func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, tc.value)
			})
			requireEdit(t, d, err, "", tc.want)

			err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, root *edit.Node) error {
				want, err := root.At(path).Decode[any](ctx)
				require.NoError(t, err)

				for _, alias := range tc.aliases {
					got, err := root.At(paths.MustParse(alias)).Decode[any](ctx)
					require.NoError(t, err)
					require.Equal(t, want, got, alias)
				}

				return nil
			})
			require.NoError(t, err)
		})
	}
}

func TestNode_Set_Unsupported(t *testing.T) {
	t.Parallel()

	const before = "a: 1\nb: 2\n"

	// Each Set at $.b passes a value whose YAML holds a construct that the
	// engine does not write.
	tcs := map[string]struct {
		value any
		// The first line of the error, or "" for a Set that passes.
		err  string
		want string
		// The construct of the error.
		construct edit.Construct
	}{
		"anchor in the YAML of a marshaler": {
			value:     yamlMarshaler("{x: &x 1}"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"alias in the YAML of a marshaler": {
			// The YAML lacks the anchor of the alias, so the encoder
			// refuses the alias, and the alias explains the failure.
			value:     yamlMarshaler("[*zz]"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the alias *zz, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"explicit key in the YAML of a marshaler": {
			value:     yamlMarshaler("? a\n: 1\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, and cafe does not write explicit keys",
			construct: edit.ConstructExplicitKey,
		},
		"merge key in the YAML of a marshaler": {
			value:     yamlMarshaler("<<: {a: 1}\nb: 2\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a merge key, and cafe does not write merge keys",
			construct: edit.ConstructMergeForm,
		},
		"anchor in the YAML of a context marshaler": {
			value:     contextYAMLMarshaler("{x: &x 1}"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"alias in the YAML of a context marshaler": {
			value:     contextYAMLMarshaler("[*zz]"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the alias *zz, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"explicit key in the YAML of a context marshaler": {
			value:     contextYAMLMarshaler("? a\n: 1\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, and cafe does not write explicit keys",
			construct: edit.ConstructExplicitKey,
		},
		"merge key in the YAML of a context marshaler": {
			value:     contextYAMLMarshaler("<<: {a: 1}\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a merge key, and cafe does not write merge keys",
			construct: edit.ConstructMergeForm,
		},
		"anchor in the YAML of a marshaler that a value marshaler returns": {
			value:     valueMarshaler{v: yamlMarshaler("{x: &x 1}")},
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"explicit key in the YAML of a marshaler that a context value marshaler returns": {
			value:     contextMarshaler{v: yamlMarshaler("? a\n: 1\n")},
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds an explicit key, and cafe does not write explicit keys",
			construct: edit.ConstructExplicitKey,
		},
		"comment inside a flow collection in the YAML of a marshaler": {
			// The encoder drops the comment, and the finder reads the YAML
			// of the marshaler.
			value:     yamlMarshaler("[1, # c\n 2]\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a comment inside a flow collection, and cafe does not write comments inside flow collections",
			construct: edit.ConstructFlowLayout,
		},
		"pair without braces in the YAML of a marshaler": {
			value:     yamlMarshaler("[a: 1]\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a pair without braces in a flow sequence, and cafe does not write pairs without braces in flow sequences",
			construct: edit.ConstructFlowLayout,
		},
		"tag kind in the YAML of a marshaler": {
			value:     yamlMarshaler("!!set {a: null}\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the tag !!set, and cafe does not write such YAML",
			construct: edit.ConstructTagKind,
		},
		"key that reads as another value in the YAML of a marshaler": {
			value:     yamlMarshaler("0x10: a\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a key that reads as another value than its text, such as 0x10, which reads as 16, and cafe does not write such YAML",
			construct: edit.ConstructKeyText,
		},
		"key that reads as the null value in the YAML of a marshaler": {
			// A decode into a map names the key null by its text.
			value: yamlMarshaler("null: 1\n"),
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a key that reads " +
				"as the null value, such as null, and cafe does not write such YAML\n" +
				"|-- quote the key, as in \"null\"",
			construct: edit.ConstructKeyText,
		},
		"anchor before a tagged alias in the YAML of a marshaler": {
			// The anchor comes before the properties of the alias.
			value:     yamlMarshaler("[&x 1, !t *x]\n"),
			err:       "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, and cafe does not write anchors or aliases",
			construct: edit.ConstructValueAlias,
		},
		"float key of a map": {
			// The encoder writes the key as 1.0, which reads as 1.
			value: map[any]any{1.0: "x"},
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a key that reads " +
				"as another value than its text, such as 1.0, which reads as 1, and cafe does not write such YAML\n" +
				"|-- make the key a Go string, as in \"1.0\"\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			construct: edit.ConstructKeyText,
		},
		"nil key of a map": {
			value: map[any]any{nil: "x"},
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds a key that reads " +
				"as the null value, such as null, and cafe does not write such YAML\n" +
				"|-- make the key a Go string, as in \"null\"\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			construct: edit.ConstructKeyText,
		},
		"anchor and alias options of struct tags": {
			value: anchoredFields{A: map[string]int{"k": 1}, B: map[string]int{"k": 1}},
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &x, " +
				"and cafe does not write anchors or aliases\n" +
				"|-- remove the anchor and alias options from the yaml tags of the fields of the value\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.b from this value",
			construct: edit.ConstructValueAlias,
		},
		"string key that YAML reads as a merge key": {
			// Control: the encoder quotes the key, so go-yaml reads the
			// string.
			value: map[string]any{"<<": 1},
			want:  stringtest.LinesLF("a: 1", "b:", `  "<<": 1`),
		},
		"string key that YAML reads as an explicit key": {
			// Control: the encoder quotes the key.
			value: map[string]any{"? x": 1},
			want:  stringtest.LinesLF("a: 1", "b:", `  "? x": 1`),
		},
		"string key that YAML reads as infinity": {
			// Control: the encoder quotes the key.
			value: map[string]any{".inf": 1},
			want:  stringtest.LinesLF("a: 1", "b:", `  ".inf": 1`),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, before)

			err := applyAt(t, d, paths.Doc().Child("b"), func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, tc.value)
			})
			if tc.err == "" {
				requireEdit(t, d, err, "", tc.want)

				return
			}

			require.ErrorIs(t, err, edit.ErrUnsupported)
			require.NotErrorIs(t, err, edit.ErrEngine)
			require.Contains(t, niceyaml.FormatError(err), tc.err)
			require.Equal(t, before, d.Text())

			var u *edit.UnsupportedError

			require.ErrorAs(t, err, &u)
			require.Equal(t, tc.construct, u.Construct)
			assertFix(t, err, u)
			require.True(t, u.InValue)
			require.Empty(t, u.Related)
			require.False(t, niceyaml.IsInvalid(err))
		})
	}
}

func TestNode_Set_AliasLimit(t *testing.T) {
	t.Parallel()

	const before = "a: 1\nb: 2\n"

	// Each Set at $.b passes a value whose aliases expand past the alias
	// limit, in a document whose Source takes limit in WithAliasLimit.
	tcs := map[string]struct {
		value any
		err   string
		// The error that err matches, in addition to edit.ErrValue or
		// edit.ErrUnsupported.
		errIs error
		limit bool
	}{
		"limit on": {
			value: newAnchorChain(),
			limit: true,
			errIs: niceyaml.ErrExcessiveAliasing,
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 cannot write the value of $.b: " +
				"value does not encode: aliases expand the document past the alias limit",
		},
		"limit off": {
			// The encode writes the aliases, and the Set refuses them.
			value: newAnchorChain(),
			errIs: edit.ErrUnsupported,
			err: "test.yaml:2:4: $.b: cafe.jacobcolvin.com/v1 sets $.b to a value whose YAML holds the anchor &l0, " +
				"and cafe does not write anchors or aliases",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := []niceyaml.SourceOption{niceyaml.WithAliasLimit(tc.limit)}
			d := newDoc(t, before, opts...)

			set := func(ctx context.Context, n *edit.Node) error { return n.Set(ctx, tc.value) }

			err := applyAt(t, d, paths.Doc().Child("b"), set)

			requireEachCall(t, d, err, before, opts, func(d *edit.Doc) error {
				return applyAt(t, d, paths.Doc().Child("b"), set)
			})

			require.ErrorIs(t, err, tc.errIs)
			require.Contains(t, niceyaml.FormatError(err), tc.err)
			require.Equal(t, before, d.Text())

			if tc.limit {
				require.ErrorIs(t, err, edit.ErrValue)
				require.ErrorIs(t, err, encoder.ErrEncode)
			} else {
				require.NotErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
			}
		})
	}
}

// selfMap returns a map whose entry holds the map.
func selfMap() map[string]any {
	m := map[string]any{"k": 1}
	m["a"] = m

	return m
}

// selfSlice returns a slice whose item holds the slice.
func selfSlice() []any {
	s := []any{nil}
	s[0] = s

	return s
}

// selfPointer returns a pointer to a value that holds the pointer.
func selfPointer() *any {
	var v any

	p := &v
	v = p

	return p
}

// link is a struct that a field can point back to.
type link struct {
	Parent *link  `yaml:"-"`
	Next   *link  `yaml:"next,omitempty"`
	Name   string `yaml:"name"`
}

// selfNode returns a sequence node that holds itself as its entry.
func selfNode() *ast.SequenceNode {
	pos := &token.Position{Line: 1, Column: 1}
	n := ast.Sequence(token.New("[", "[", pos), true)
	n.End = token.New("]", "]", pos)
	n.Values = []ast.Node{n}

	return n
}

// selfStruct returns a struct whose field points to the struct.
func selfStruct() *link {
	l := &link{Name: "l"}
	l.Next = l

	return l
}

// childStruct returns a struct whose field that the encoder skips points
// to the struct.
func childStruct() *link {
	l := &link{Name: "c"}
	l.Parent = l

	return l
}

// sharedMap returns a map whose two entries hold one map.
func sharedMap() map[string]any {
	inner := map[string]any{"k": 1}

	return map[string]any{"p": inner, "q": inner}
}

// anchoredFields is a struct whose yaml tags write an anchor and an alias.
type anchoredFields struct {
	A map[string]int `yaml:"a,anchor=x"`
	B map[string]int `yaml:"b,alias=x"`
}

// anchorChain is a struct whose yaml tags write a chain of anchors past
// the alias limit of a decode. Each level after L0 lists ten pointers to
// the level before it. The encoder writes each such pointer as an alias of
// the anchor of that level.
type anchorChain struct {
	L0 *[]string             `yaml:"l0,anchor"`
	L1 *[]*[]string          `yaml:"l1,anchor"`
	L2 *[]*[]*[]string       `yaml:"l2,anchor"`
	L3 *[]*[]*[]*[]string    `yaml:"l3,anchor"`
	L4 *[]*[]*[]*[]*[]string `yaml:"l4,anchor"`
}

// newAnchorChain returns an [anchorChain] whose aliases expand it to 10^4
// scalars.
func newAnchorChain() anchorChain {
	l0 := &[]string{"x"}
	l1 := &[]*[]string{l0, l0, l0, l0, l0, l0, l0, l0, l0, l0}
	l2 := &[]*[]*[]string{l1, l1, l1, l1, l1, l1, l1, l1, l1, l1}
	l3 := &[]*[]*[]*[]string{l2, l2, l2, l2, l2, l2, l2, l2, l2, l2}
	l4 := &[]*[]*[]*[]*[]string{l3, l3, l3, l3, l3, l3, l3, l3, l3, l3}

	return anchorChain{L0: l0, L1: l1, L2: l2, L3: l3, L4: l4}
}

// valueMarshaler marshals as the value that it holds.
type valueMarshaler struct{ v any }

// MarshalYAML returns the value of m.
func (m valueMarshaler) MarshalYAML() (any, error) {
	return m.v, nil
}

// contextMarshaler marshals as the value that it holds, with a context.
type contextMarshaler struct{ v any }

// MarshalYAML returns the value of m.
func (m contextMarshaler) MarshalYAML(context.Context) (any, error) {
	return m.v, nil
}

// failingMarshaler is a value whose MarshalYAML method fails.
type failingMarshaler int

// MarshalYAML returns an error.
func (failingMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("the marshaler fails")
}

// arrayKeyMarshaler is a value whose MarshalYAML method returns a map with
// a key of type [2]int, which go-yaml's encoder writes as the collection
// key "? [1, 2]".
type arrayKeyMarshaler int

// MarshalYAML returns a map with a key of type [2]int.
func (arrayKeyMarshaler) MarshalYAML() (any, error) {
	return map[[2]int]int{{1, 2}: 3}, nil
}

// selfMarshaler marshals as itself.
type selfMarshaler int

// MarshalYAML returns m.
func (m selfMarshaler) MarshalYAML() (any, error) {
	return m, nil
}

// copyMarshaler marshals as a new pointer to a copy of itself.
type copyMarshaler struct{ n int }

// MarshalYAML returns a pointer to a copy of m.
func (m *copyMarshaler) MarshalYAML() (any, error) {
	return &copyMarshaler{n: m.n}, nil
}

// countMarshaler marshals as the count before it, and 0 as "end". A
// negative count never reaches 0.
type countMarshaler int

// MarshalYAML returns the count before c, or "end" for 0.
func (c countMarshaler) MarshalYAML() (any, error) {
	if c == 0 {
		return "end", nil
	}

	return c - 1, nil
}

// freshChain marshals as a new pointer to a new pointer to the count before
// it, and 0 as "end". Each call first collects the pointers that the check
// left, so an outer pointer can take the address of a collected one.
type freshChain int

// MarshalYAML returns the outer pointer, or "end" for 0.
func (c freshChain) MarshalYAML() (any, error) {
	runtime.GC()

	if c == 0 {
		return "end", nil
	}

	inner, outer := new(any), new(any)
	*inner = c - 1
	*outer = inner

	return outer, nil
}

func TestNode_Set_Empty(t *testing.T) {
	t.Parallel()

	port := paths.Doc().Child("server", "port")

	// A Set in an empty document writes its first value at the end of the
	// text, after its comment lines and before a "..." marker.
	tcs := map[string]struct {
		value  any
		before string
		path   paths.Path
		opts   []edit.SetOption
		want   string
		err    string
		// The index of the document among the documents of before.
		doc int
	}{
		"path of names in an empty text": {
			before: "",
			path:   port,
			value:  8080,
			want:   "server:\n  port: 8080\n",
		},
		"path of names after a comment": {
			before: "# myapp config\n",
			path:   port,
			value:  8080,
			want:   "# myapp config\nserver:\n  port: 8080\n",
		},
		"commented template with CRLF line breaks": {
			before: "# myapp config\r\n# server:\r\n#   port: 80\r\n",
			path:   port,
			value:  8080,
			want:   "# myapp config\r\n# server:\r\n#   port: 80\r\nserver:\r\n  port: 8080\r\n",
		},
		"comment without a final newline": {
			before: "# c",
			path:   port,
			value:  8080,
			want:   "# c\nserver:\n  port: 8080",
		},
		"block scalar after a comment without a final newline": {
			// The scalar keeps the line break that ends its string.
			before: "# c",
			path:   paths.Doc(),
			value:  "a\nb\n",
			want:   "# c\n|\n  a\n  b\n",
		},
		"header": {
			before: "--- # c\n",
			path:   port,
			value:  8080,
			want:   "--- # c\nserver:\n  port: 8080\n",
		},
		"before the end marker": {
			before: "%YAML 1.2\n---\n...\n",
			path:   port,
			value:  8080,
			want:   "%YAML 1.2\n---\nserver:\n  port: 8080\n...\n",
		},
		"before the end marker and the comments after it": {
			before: "# a\n...\n# b\n",
			path:   paths.Doc().Child("a"),
			value:  1,
			want:   "# a\na: 1\n...\n# b\n",
		},
		"document between two documents": {
			// The comment lines before the next header belong to the
			// document.
			before: "a: 1\n---\n# c\n---\nb: 2\n",
			doc:    1,
			path:   port,
			value:  8080,
			want:   "---\n# c\nserver:\n  port: 8080\n",
		},
		"scalar at the root": {
			before: "# c\n",
			path:   paths.Doc(),
			value:  8080,
			want:   "# c\n8080\n",
		},
		"mapping at the root": {
			before: "# c\n",
			path:   paths.Doc(),
			value:  map[string]any{"a": []any{1, map[string]any{"b": 2}}},
			want:   "# c\na:\n  - 1\n  - b: 2\n",
		},
		"sequence at the root": {
			before: "# c\n",
			path:   paths.Doc(),
			value:  []any{1, 2},
			want:   "# c\n- 1\n- 2\n",
		},
		"null at the root": {
			before: "# c\n",
			path:   paths.Doc(),
			value:  nil,
			want:   "# c\nnull\n",
		},
		"flow at the root": {
			before: "# c\n",
			path:   paths.Doc(),
			value:  map[string]any{"a": 1},
			opts:   []edit.SetOption{edit.Flow()},
			want:   "# c\n{a: 1}\n",
		},
		"flow below the mappings of the path": {
			before: "# c\n",
			path:   port,
			value:  map[string]any{"a": 1},
			opts:   []edit.SetOption{edit.Flow()},
			want:   "# c\nserver:\n  port: {a: 1}\n",
		},
		"first entry": {
			before: "# c\n",
			path:   port,
			value:  1,
			opts:   []edit.SetOption{edit.First()},
			want:   "# c\nserver:\n  port: 1\n",
		},
		"placement at the root": {
			// A Set of $ does not place an entry.
			before: "# c\n",
			path:   paths.Doc(),
			value:  1,
			opts:   []edit.SetOption{edit.Before("q")},
			want:   "# c\n1\n",
		},
		"entry before a key": {
			before: "# c\n",
			path:   port,
			value:  1,
			opts:   []edit.SetOption{edit.Before("q")},
			err:    `test.yaml: $: cafe.jacobcolvin.com/v1 sets $.server.port before "q", but the document holds no $.q`,
		},
		"item of a root sequence": {
			before: "# c\n",
			path:   paths.Doc().Index(0),
			value:  1,
			want:   "# c\n- 1\n",
		},
		"item below a name": {
			before: "# c\n",
			path:   paths.Doc().Child("a").Index(0),
			value:  1,
			want:   "# c\na:\n  - 1\n",
		},
		"flow entry of an item below a name": {
			before: "# c\n",
			path:   paths.MustParse("$.a[0].b"),
			value:  map[string]any{"x": 1},
			opts:   []edit.SetOption{edit.Flow()},
			want:   "# c\na:\n  - b: {x: 1}\n",
		},
		"item past the first of a root sequence": {
			before: "# c\n",
			path:   paths.Doc().Index(1),
			value:  1,
			err:    "test.yaml: $: cafe.jacobcolvin.com/v1 sets $[1], but the document holds no $",
		},
		"item past the first below a name": {
			before: "# c\n",
			path:   paths.Doc().Child("a").Index(1),
			value:  1,
			err:    "test.yaml: $: cafe.jacobcolvin.com/v1 sets $.a[1], but the document holds no $.a",
		},
		"first item of a root sequence": {
			// A placement puts an entry, so it does not apply to an item.
			before: "# c\n",
			path:   paths.Doc().Index(0),
			value:  1,
			opts:   []edit.SetOption{edit.First()},
			err:    "test.yaml: $: cafe.jacobcolvin.com/v1 sets $[0] first, but $[0] is an item",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := niceyaml.NewSourceFromString(tc.before, niceyaml.WithName("test.yaml"))

			d, err := edit.New(src.AllDocuments()[tc.doc])
			require.NoError(t, err)

			err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
				return n.At(tc.path).Set(ctx, tc.value, tc.opts...)
			}, label)

			if tc.err != "" {
				require.Error(t, err)
				assert.True(t, niceyaml.IsInvalid(err))
				require.NotErrorIs(t, err, edit.ErrEngine)
				assert.Contains(t, niceyaml.FormatError(err), tc.err)
				assert.Equal(t, tc.before, d.Text())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, d.Text())

			// The file holds the first value, and New takes it again.
			text, err := edit.FileText(src, d)
			require.NoError(t, err)

			_, err = edit.New(niceyaml.NewSourceFromString(text).AllDocuments()[tc.doc])
			require.NoError(t, err)
		})
	}

	t.Run("second set of the root", func(t *testing.T) {
		t.Parallel()

		d, err := edit.New(yamltest.FirstDocument(t, "# c\n", niceyaml.WithName("test.yaml")))
		require.NoError(t, err)

		err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
			require.NoError(t, n.At(port).Set(ctx, 1))
			require.NoError(t, n.At(paths.Doc().Child("server", "host")).Set(ctx, "h"))

			return n.Set(ctx, 2)
		}, label)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cafe.jacobcolvin.com/v1 replaces the root of the document")
		assert.Equal(t, "# c\n", d.Text())
	})

	t.Run("protected path", func(t *testing.T) {
		t.Parallel()

		d, err := edit.New(yamltest.FirstDocument(t, "# c\n", niceyaml.WithName("test.yaml")),
			edit.WithProtected(paths.Doc().Child("server")))
		require.NoError(t, err)

		err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
			return n.Set(ctx, map[string]any{"server": 1})
		}, label)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cafe.jacobcolvin.com/v1 sets $, which creates the protected value $.server")
	})
}

func TestNode_Insert_Empty(t *testing.T) {
	t.Parallel()

	// An empty document does not hold a sequence, so an Insert at the
	// index 0 creates one, as a Set there does.
	tcs := map[string]struct {
		call func(ctx context.Context, n *edit.Node) error
		want string
		err  string
	}{
		"insert": {
			call: func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Doc().Index(0)).Insert(ctx, 1)
			},
			want: "# c\n- 1\n",
		},
		"insert below a name": {
			call: func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Doc().Child("a").Index(0)).Insert(ctx, 1)
			},
			want: "# c\na:\n  - 1\n",
		},
		"insert past the first item": {
			call: func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Doc().Index(1)).Insert(ctx, 1)
			},
			err: "cafe.jacobcolvin.com/v1 inserts $[1], but the document holds no $",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d, err := edit.New(yamltest.FirstDocument(t, "# c\n"))
			require.NoError(t, err)

			err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
				return tc.call(ctx, n)
			}, label)

			if tc.err != "" {
				require.Error(t, err)
				assert.True(t, niceyaml.IsInvalid(err))
				assert.Contains(t, err.Error(), tc.err)
				assert.Equal(t, "# c\n", d.Text())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, d.Text())
		})
	}
}

func TestNode_Set_CreatedPlace(t *testing.T) {
	t.Parallel()

	const (
		plain = "m:\n  a: 1\n"
		alias = "base: &b\n  a: 1\nmd: *b\n"
		item  = "base: &b\n  a: 1\nl:\n  - *b\n"
	)

	// Each problem of a Set at a place that it creates binds at the key or
	// the "-" of the nearest value above it that the user wrote. The
	// problem has a detail that names the Set and the path that the
	// program gave the Set (fix19 F6 and F8).
	tcs := map[string]struct {
		value  any
		before string
		path   string
		// The first line of the error, and the lines of its last details.
		err, detail string
		// Whether the error matches edit.ErrEngine.
		engine bool
	}{
		"anchor in the YAML of a value at a place that the set creates": {
			before: plain,
			path:   "$.m.z",
			value:  yamlMarshaler("&q 1"),
			err:    "test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.z to a value whose YAML holds the anchor &q",
			detail: "`-- cafe.jacobcolvin.com/v1 sets $.m.z\n",
		},
		"anchor in the YAML of a value at a place that the set creates through an alias": {
			before: alias,
			path:   "$.md.z",
			value:  yamlMarshaler("&q 1"),
			// An alias binds at itself, as an error at its value does
			// (fix20 B2).
			err:    "test.yaml:3:5: $.md: cafe.jacobcolvin.com/v1 sets $.md.z to a value whose YAML holds the anchor &q",
			detail: "test.yaml:3:5: $.md: cafe.jacobcolvin.com/v1 sets $.md.z to a value whose YAML holds the anchor &q, and cafe does not write anchors or aliases\n",
		},
		"control: anchor in the YAML of a value at a place that the set replaces": {
			before: plain,
			path:   "$.m.a",
			value:  yamlMarshaler("&q 1"),
			err:    "test.yaml:2:6: $.m.a: cafe.jacobcolvin.com/v1 sets $.m.a to a value whose YAML holds the anchor &q",
			detail: "|-- return the YAML of edit_test.yamlMarshaler without anchors and aliases\n" +
				"`-- cafe.jacobcolvin.com/v1 sets $.m.a from this value\n",
		},
		"key that the encoder misreads at a place that the set creates through an alias": {
			before: alias,
			path:   "$.md.z",
			value:  map[[1]int]int{{1}: 1},
			err:    "test.yaml:3:5: $.md: go-yaml's encoder writes a key of type [1]int as a collection key",
			detail: "test.yaml:3:5: $.md: go-yaml's encoder writes a key of type [1]int as a collection key, which does not read back as a key of that type\n",
			engine: true,
		},
		"key that the encoder misreads at an item that the set creates through an alias": {
			before: item,
			path:   "$.l[0].z",
			value:  map[[1]int]int{{1}: 1},
			err:    "test.yaml:4:5: $.l[0]: go-yaml's encoder writes a key of type [1]int as a collection key",
			detail: "test.yaml:4:5: $.l[0]: go-yaml's encoder writes a key of type [1]int as a collection key, which does not read back as a key of that type\n",
			engine: true,
		},
		"key that the encoder misreads at a place that the set creates below an alias": {
			before: "base: &b\n  sub: {k: 1}\nmd: *b\n",
			path:   "$.md.sub.z",
			value:  map[[1]int]int{{1}: 1},
			err:    "test.yaml:2:3: $.base.sub: go-yaml's encoder writes a key of type [1]int as a collection key",
			detail: "test.yaml:2:3: $.base.sub: go-yaml's encoder writes a key of type [1]int as a collection key, which does not read back as a key of that type\n",
			engine: true,
		},
		"key that the encoder misreads through an alias of a value that a merge key brings in": {
			// No path names the value of a << merge entry, and $.m.z reads
			// the own z. The detail names the place by the path of the
			// Set.
			before: "m:\n  <<: &b {a: 1}\n  z: 0\nl:\n  - *b\n",
			path:   "$.l[0].z",
			value:  map[[1]int]int{{1}: 1},
			err:    "test.yaml:5:5: $.l[0]: go-yaml's encoder writes a key of type [1]int as a collection key",
			detail: "`-- cafe.jacobcolvin.com/v1 sets $.l[0].z\n",
			engine: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)

			err := applyAt(t, d, paths.MustParse(tc.path), func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, tc.value)
			})
			require.Error(t, err)
			require.Equal(t, tc.engine, errors.Is(err, edit.ErrEngine))

			got := niceyaml.FormatError(err)
			require.Contains(t, got, tc.err)
			require.Contains(t, got, tc.detail)
			require.Equal(t, tc.before, d.Text())
		})
	}
}

// yamlMarshaler marshals as the YAML text that it holds.
type yamlMarshaler string

// MarshalYAML returns the text of m.
func (m yamlMarshaler) MarshalYAML() ([]byte, error) {
	return []byte(m), nil
}

// contextYAMLMarshaler marshals as the YAML text that it holds, with a
// context.
type contextYAMLMarshaler string

// MarshalYAML returns the text of m.
func (m contextYAMLMarshaler) MarshalYAML(context.Context) ([]byte, error) {
	return []byte(m), nil
}

// textMarshaler marshals as the text that it holds.
type textMarshaler string

// MarshalText returns the text of m.
func (m textMarshaler) MarshalText() ([]byte, error) {
	return []byte(m), nil
}

// panicYAMLMarshaler panics with the name of its type when it marshals.
type panicYAMLMarshaler struct{}

// MarshalYAML panics.
func (panicYAMLMarshaler) MarshalYAML() ([]byte, error) {
	panic("edit_test.panicYAMLMarshaler")
}

// panicContextYAMLMarshaler panics with the name of its type when it
// marshals.
type panicContextYAMLMarshaler struct{}

// MarshalYAML panics.
func (panicContextYAMLMarshaler) MarshalYAML(context.Context) ([]byte, error) {
	panic("edit_test.panicContextYAMLMarshaler")
}

// panicMarshaler panics with the name of its type when it marshals.
type panicMarshaler struct{}

// MarshalYAML panics.
func (panicMarshaler) MarshalYAML() (any, error) {
	panic("edit_test.panicMarshaler")
}

// panicContextMarshaler panics with the name of its type when it marshals.
type panicContextMarshaler struct{}

// MarshalYAML panics.
func (panicContextMarshaler) MarshalYAML(context.Context) (any, error) {
	panic("edit_test.panicContextMarshaler")
}

// panicTextMarshaler panics with the name of its type when it marshals.
type panicTextMarshaler struct{}

// MarshalText panics.
func (panicTextMarshaler) MarshalText() ([]byte, error) {
	panic("edit_test.panicTextMarshaler")
}

// panicJSONMarshaler panics with the name of its type when it marshals.
type panicJSONMarshaler struct{}

// MarshalJSON panics.
func (panicJSONMarshaler) MarshalJSON() ([]byte, error) {
	panic("edit_test.panicJSONMarshaler")
}

// zeroPanicText writes its string as its text, and panics with the name of
// its type when it marshals the empty string.
type zeroPanicText string

// MarshalText returns z, and panics for the empty string.
func (z zeroPanicText) MarshalText() ([]byte, error) {
	if z == "" {
		panic("edit_test.zeroPanicText")
	}

	return []byte(z), nil
}

// omitsZeroText holds a zeroPanicText that go-yaml's encoder leaves out
// when it is the empty string.
type omitsZeroText struct {
	Name string        `yaml:"name"`
	Text zeroPanicText `yaml:"text,omitempty"`
}

func TestNode_Set_Placement(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value  any
		before string
		path   paths.Path
		opts   []edit.SetOption
		want   string
		err    string
	}{
		"first after the comment lines at the top of the document": {
			before: stringtest.LinesLF("# top", "# note", "a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("# top", "# note", "z: 0", "a: 1", "b: 2"),
		},
		"first after the header of the document": {
			before: stringtest.LinesLF("---", "a: 1"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("---", "z: 0", "a: 1"),
		},
		"first in a nested mapping": {
			before: stringtest.LinesLF("m:", "  a: 1", "  b: 2"),
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("m:", "  z: 0", "  a: 1", "  b: 2"),
		},
		"first in a mapping item that shares the line of its dash": {
			before: stringtest.LinesLF("- a: 1", "  b: 2"),
			path:   paths.Doc().Index(0).Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("- z: 0", "  a: 1", "  b: 2"),
		},
		"first with a block scalar": {
			before: "a: 1\n",
			path:   paths.Doc().Child("z"),
			value:  "x\ny\n",
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("z: |", "  x", "  y", "a: 1"),
		},
		"first in a CRLF text": {
			before: stringtest.JoinCRLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.JoinCRLF("z: 0", "a: 1", "b: 2"),
		},
		"first in a flow mapping": {
			before: "m: {a: 1, b: 2}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   "m: {z: 0, a: 1, b: 2}\n",
		},
		"first in an empty flow mapping": {
			before: "m: {}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("m:", "  z: 0"),
		},
		"first with the mappings that the Set creates": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("m").Child("x"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("m:", "  x: 0", "a: 1", "b: 2"),
		},
		"first of a Set that replaces a value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  0,
			opts:   []edit.SetOption{edit.First()},
			want:   stringtest.LinesLF("a: 1", "b: 0"),
		},
		"first of a Set that appends an item": {
			before: "s: [a]\n",
			path:   paths.Doc().Child("s").Index(1),
			value:  "b",
			opts:   []edit.SetOption{edit.First()},
			err:    "test.yaml:1:1: $.s: cafe.jacobcolvin.com/v1 sets $.s[1] first, but s holds a sequence",
		},
		"before a key of a Set that appends an item": {
			before: stringtest.LinesLF("s:", "  - a"),
			path:   paths.Doc().Child("s").Index(1),
			value:  "b",
			opts:   []edit.SetOption{edit.Before("a")},
			err:    `cafe.jacobcolvin.com/v1 sets $.s[1] before "a", but s holds a sequence`,
		},
		"first of a Set that replaces an item": {
			before: "s: [a]\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "b",
			opts:   []edit.SetOption{edit.First()},
			want:   "s: [b]\n",
		},
		"before a key that the mapping lacks of a Set that replaces a value": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("b"),
			value:  3,
			opts:   []edit.SetOption{edit.Before("q")},
			want:   stringtest.LinesLF("a: 1", "b: 3"),
		},
		"before a key": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("c")},
			want:   stringtest.LinesLF("a: 1", "b: 2", "z: 0", "c: 3"),
		},
		"before the first key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("a")},
			want:   stringtest.LinesLF("z: 0", "a: 1", "b: 2"),
		},
		"before a key above the comment lines that belong to it": {
			before: stringtest.LinesLF("a: 1", "# about b", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("b")},
			want:   stringtest.LinesLF("a: 1", "z: 0", "# about b", "b: 2"),
		},
		"before a key after a blank line": {
			before: stringtest.LinesLF("a: 1", "", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("b")},
			want:   stringtest.LinesLF("a: 1", "", "z: 0", "b: 2"),
		},
		"before a key in a flow mapping": {
			before: "m: {a: 1, b: 2}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("b")},
			want:   "m: {a: 1, z: 0, b: 2}\n",
		},
		"before a quoted key": {
			before: stringtest.LinesLF("a: 1", `"b": 2`),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("b")},
			want:   stringtest.LinesLF("a: 1", "z: 0", `"b": 2`),
		},
		"before a key that the mapping lacks": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("q")},
			err:    `test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.z before "q", but the document holds no $.q`,
		},
		"before a key that a merge key brings in": {
			before: stringtest.LinesLF("s: &s {k: 1}", "m:", "  <<: *s", "  a: 1"),
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.Before("k")},
			err: "test.yaml:2:1: $.m: cafe.jacobcolvin.com/v1 sets $.m.z before \"k\", but a `<<` merge key " +
				"brings k into m",
		},
		"after a key": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a: 1", "z: 0", "b: 2", "c: 3"),
		},
		"after the last key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("b")},
			want:   stringtest.LinesLF("a: 1", "b: 2", "z: 0"),
		},
		"after a key below the comment lines that belong to it": {
			before: stringtest.LinesLF("a: 1", "  # of a", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a: 1", "  # of a", "z: 0", "b: 2"),
		},
		"after a key before a blank line": {
			before: stringtest.LinesLF("a: 1", "", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a: 1", "z: 0", "", "b: 2"),
		},
		"after a key with a mapping": {
			before: stringtest.LinesLF("a:", "  x: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  map[string]any{"q": 2},
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a:", "  x: 1", "z:", "  q: 2", "b: 2"),
		},
		"after a key in a flow mapping": {
			before: "m: {a: 1, b: 2}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("a")},
			want:   "m: {a: 1, z: 0, b: 2}\n",
		},
		"after a key with an empty value in a flow mapping": {
			before: "m: {a: , b: 1}\n",
			path:   paths.Doc().Child("m").Child("n"),
			value:  9,
			opts:   []edit.SetOption{edit.After("a")},
			want:   "m: {a: , \"n\": 9, b: 1}\n",
		},
		"after a key with spaces before its comma in a flow mapping": {
			before: "m: {a: 1 , b: 1}\n",
			path:   paths.Doc().Child("m").Child("n"),
			value:  9,
			opts:   []edit.SetOption{edit.After("a")},
			want:   "m: {a: 1 , \"n\": 9, b: 1}\n",
		},
		"after a key with a flow sequence in a flow mapping": {
			before: "m: {a: [1, 2], b: 1}\n",
			path:   paths.Doc().Child("m").Child("n"),
			value:  9,
			opts:   []edit.SetOption{edit.After("a")},
			want:   "m: {a: [1, 2], \"n\": 9, b: 1}\n",
		},
		"after the last key in a flow mapping": {
			before: "m: {a: 1, b: 2}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("b")},
			want:   "m: {a: 1, b: 2, z: 0}\n",
		},
		"after the last key in a flow mapping with a trailing comma": {
			before: "m: {a: 1, b: 2,}\n",
			path:   paths.Doc().Child("m").Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("b")},
			want:   "m: {a: 1, b: 2, z: 0,}\n",
		},
		"after a key that the mapping lacks": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.After("q")},
			err:    `test.yaml:1:1: $: cafe.jacobcolvin.com/v1 sets $.z after "q", but the document holds no $.q`,
		},
		"last placement option wins": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   paths.Doc().Child("z"),
			value:  0,
			opts:   []edit.SetOption{edit.First(), edit.After("b")},
			want:   stringtest.LinesLF("a: 1", "b: 2", "z: 0", "c: 3"),
		},
		"no placement": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   paths.Doc().Child("z"),
			value:  0,
			want:   stringtest.LinesLF("a: 1", "b: 2", "z: 0"),
		},
		"block scalar without text from a marshaler after a key before a blank line and a comment line": {
			before: stringtest.LinesLF("a: 1", "", "# c", "b: 1"),
			path:   paths.Doc().Child("z"),
			value:  yamlMarshaler("|\n"),
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a: 1", `z: ""`, "", "# c", "b: 1"),
		},
		"block scalar without text from a marshaler after a key before a comment line": {
			// The encoder writes the empty string of the block in double
			// quotes, so the comment line can come right after it.
			before: stringtest.LinesLF("a: 1", "# c", "b: 1"),
			path:   paths.Doc().Child("z"),
			value:  yamlMarshaler("|\n"),
			opts:   []edit.SetOption{edit.After("a")},
			want:   stringtest.LinesLF("a: 1", `z: ""`, "# c", "b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)

			err := applyAt(t, d, tc.path, func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, tc.value, tc.opts...)
			})
			if tc.err != "" {
				require.NotErrorIs(t, err, edit.ErrEngine)
			}

			requireEdit(t, d, err, tc.err, tc.want)
		})
	}
}

func TestNode_Set_Style(t *testing.T) {
	t.Parallel()

	one := map[string]int{"k": 1}
	two := map[string]int{"j": 2, "k": 1}

	tcs := map[string]struct {
		value  any
		before string
		path   paths.Path
		opts   []edit.SetOption
		want   string
	}{
		"mapping over a scalar": {
			before: stringtest.LinesLF("mode: none", "b: 1"),
			path:   paths.Doc().Child("mode"),
			value:  two,
			want:   stringtest.LinesLF("mode:", "  j: 2", "  k: 1", "b: 1"),
		},
		"mapping over a scalar with a comment": {
			// The Set keeps the comment on the line of the key.
			before: stringtest.LinesLF("a: x # c", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  two,
			want:   stringtest.LinesLF("a: # c", "  j: 2", "  k: 1", "b: 1"),
		},
		"mapping over an empty value with a comment": {
			// The Set keeps the blanks before the comment as the user
			// wrote them.
			before: stringtest.LinesLF("resources:   # fill me", "b: 1"),
			path:   paths.Doc().Child("resources"),
			value:  map[string]map[string]string{"limits": {"cpu": "200m"}},
			want:   stringtest.LinesLF("resources:   # fill me", "  limits:", "    cpu: 200m", "b: 1"),
		},
		"mapping over an empty value with spaces after its colon": {
			before: stringtest.LinesLF("a:   ", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"mapping over null": {
			before: stringtest.LinesLF("a: null", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"mapping over an empty flow mapping": {
			before: stringtest.LinesLF("a: {}", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"sequence over an empty flow sequence": {
			before: stringtest.LinesLF("a: []", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  []int{80, 443},
			want:   stringtest.LinesLF("a:", "  - 80", "  - 443", "b: 1"),
		},
		"sequence over a flow sequence with an item": {
			// The user wrote the old sequence in flow style, so the new
			// one keeps it.
			before: stringtest.LinesLF("ports: [80] # web", "b: 1"),
			path:   paths.Doc().Child("ports"),
			value:  []int{80, 443},
			want:   stringtest.LinesLF("ports: [80, 443] # web", "b: 1"),
		},
		"mapping in a flow collection": {
			before: "a: {x: [1], y: 2}\n",
			path:   paths.MustParse("$.a.x"),
			value:  one,
			want:   "a: {x: {k: 1}, y: 2}\n",
		},
		"mapping over a block scalar with a comment on its header": {
			before: stringtest.LinesLF("a: |- # note", "  text", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a: # note", "  k: 1", "b: 1"),
		},
		"mapping over a scalar below its key": {
			// The Set writes the comment of the old value at the end of
			// the first line of the new value.
			before: stringtest.LinesLF("a: # top", "  x # c", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  two,
			want:   stringtest.LinesLF("a: # top", "  j: 2 # c", "  k: 1", "b: 1"),
		},
		"mapping over a scalar of several lines": {
			before: stringtest.LinesLF("a: 'p", "  q' # c", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a: # c", "  k: 1", "b: 1"),
		},
		"mapping over a tagged scalar": {
			before: stringtest.LinesLF("a: !t x", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"mapping with a string of several lines over a scalar": {
			before: stringtest.LinesLF("a: x", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  map[string]string{"script": "line1\nline2\n"},
			want:   stringtest.LinesLF("a:", "  script: |", "    line1", "    line2", "b: 1"),
		},
		"mapping over an item": {
			before: stringtest.LinesLF("s:", "  - x", "  - y"),
			path:   paths.MustParse("$.s[0]"),
			value:  two,
			want:   stringtest.LinesLF("s:", "  - j: 2", "    k: 1", "  - y"),
		},
		"mapping over an item with a comment": {
			// The Set keeps the comment on the line of the "-", so it
			// writes the lines of the mapping below that line.
			before: stringtest.LinesLF("s:", "  - x # c", "  - y"),
			path:   paths.MustParse("$.s[0]"),
			value:  two,
			want:   stringtest.LinesLF("s:", "  - # c", "    j: 2", "    k: 1", "  - y"),
		},
		"mapping over an empty item": {
			before: stringtest.LinesLF("s:", "  -", "  - y"),
			path:   paths.MustParse("$.s[0]"),
			value:  one,
			want:   stringtest.LinesLF("s:", "  - k: 1", "  - y"),
		},
		"sequence over an item": {
			before: stringtest.LinesLF("s:", "  - x", "  - y"),
			path:   paths.MustParse("$.s[0]"),
			value:  []int{1, 2},
			want:   stringtest.LinesLF("s:", "  - - 1", "    - 2", "  - y"),
		},
		"first entry of an empty flow mapping": {
			// The empty mapping takes block lines, although the user wrote
			// it in flow style.
			before: stringtest.LinesLF("m: {}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first item of an empty flow sequence with a comment": {
			before: stringtest.LinesLF("s: [] # c", "b: 1"),
			path:   paths.MustParse("$.s[0]"),
			value:  "z",
			want:   stringtest.LinesLF("s: # c", "  - z", "b: 1"),
		},
		"first entry of an empty flow mapping with a space inside": {
			before: stringtest.LinesLF("m: { }", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping below its key": {
			// The lines take the place of the line of the mapping.
			before: stringtest.LinesLF("m:", "  {}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping below its key with a comment": {
			// The comment keeps its line, and the Set writes the new lines
			// below it.
			before: stringtest.LinesLF("m:", "  {} # c", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  # c", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping below a key with a comment": {
			before: stringtest.LinesLF("m: # top", "  {}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m: # top", "  z: 1", "b: 1"),
		},
		"first entry of an anchored empty flow mapping below its key": {
			before: stringtest.LinesLF("m: &x", "  {}", "b: *x"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m: &x", "  z: 1", "b: *x"),
		},
		"first entry of a tagged empty flow mapping below its key": {
			before: stringtest.LinesLF("m: !t", "  {}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m: !t", "  z: 1", "b: 1"),
		},
		"first entry of a nested empty flow mapping below its key": {
			before: stringtest.LinesLF("a:", "  m:", "    {}", "b: 1"),
			path:   paths.MustParse("$.a.m.z"),
			value:  1,
			want:   stringtest.LinesLF("a:", "  m:", "    z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping below its key in a CRLF text": {
			before: stringtest.JoinCRLF("m:", "  {}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.JoinCRLF("m:", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping below its dash": {
			before: stringtest.LinesLF("s:", "  -", "    {}", "  - y"),
			path:   paths.MustParse("$.s[0].z"),
			value:  1,
			want:   stringtest.LinesLF("s:", "  -", "    z: 1", "  - y"),
		},
		"first entry of an empty flow mapping with a line break inside": {
			before: stringtest.LinesLF("m: {", "  }", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping with spaces after it": {
			// The Set deletes the spaces with the "{}", so the new line
			// does not end with them.
			before: stringtest.LinesLF("m: {}   ", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping after a tab after its dash": {
			before: stringtest.LinesLF("s:", "  -\t{}", "  - y"),
			path:   paths.MustParse("$.s[0].z"),
			value:  1,
			want:   stringtest.LinesLF("s:", "  - z: 1", "  - y"),
		},
		"first entry of an empty flow mapping at the root with a comment": {
			// The comment keeps its line, and the Set writes the new lines
			// below it.
			before: "{} # c\n",
			path:   paths.MustParse("$.z"),
			value:  1,
			want:   stringtest.LinesLF("# c", "z: 1"),
		},
		"first entry of an empty flow mapping after the document header": {
			before: "--- {}\n",
			path:   paths.MustParse("$.z"),
			value:  1,
			want:   stringtest.LinesLF("---", "z: 1"),
		},
		"first entry of an empty flow mapping at the root below its anchor": {
			// Only an anchor on the line of the mapping keeps it in flow
			// style.
			before: stringtest.LinesLF("&x", "{}"),
			path:   paths.MustParse("$.z"),
			value:  1,
			want:   stringtest.LinesLF("&x", "z: 1"),
		},
		"first entry of an empty flow mapping at the root below its tag": {
			before: stringtest.LinesLF("--- !!map", "{}"),
			path:   paths.MustParse("$.z"),
			value:  1,
			want:   stringtest.LinesLF("--- !!map", "z: 1"),
		},
		"first entry of an empty flow mapping in an item below its anchor": {
			before: stringtest.LinesLF("- &x", "  {}"),
			path:   paths.MustParse("$[0].z"),
			value:  1,
			want:   stringtest.LinesLF("- &x", "  z: 1"),
		},
		"first entry of an anchored empty flow mapping in an item": {
			before: "- &x {}\n",
			path:   paths.MustParse("$[0].z"),
			value:  1,
			want:   "- &x {z: 1}\n",
		},
		"first entry of an empty flow mapping after a tab": {
			// The Set deletes the tab with the "{}", so the line of the
			// key ends at the ":".
			before: stringtest.LinesLF("m:\t{}", "b: 1"),
			path:   paths.MustParse("$.m.z"),
			value:  1,
			want:   stringtest.LinesLF("m:", "  z: 1", "b: 1"),
		},
		"first item of an empty flow sequence after a tab and spaces": {
			before: stringtest.LinesLF("s:\t[]  ", "b: 1"),
			path:   paths.MustParse("$.s[0]"),
			value:  1,
			want:   stringtest.LinesLF("s:", "  - 1", "b: 1"),
		},
		"mapping over a scalar after a tab": {
			before: stringtest.LinesLF("a:\tx", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"mapping over an empty value with a tab after its colon": {
			before: stringtest.LinesLF("a:\t", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:", "  k: 1", "b: 1"),
		},
		"mapping over a scalar after a tab with a comment": {
			before: stringtest.LinesLF("a:\tx # c", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  one,
			want:   stringtest.LinesLF("a:\t# c", "  k: 1", "b: 1"),
		},
		"mapping over a scalar of a double-quoted << key after a tab": {
			before: stringtest.LinesLF(`"<<":	x`, "b: 1"),
			path:   paths.Doc().Child("<<"),
			value:  one,
			want:   stringtest.LinesLF(`"<<":`, "  k: 1", "b: 1"),
		},
		"mapping over a scalar of a single-quoted << key after a tab": {
			before: stringtest.LinesLF("'<<':	x", "b: 1"),
			path:   paths.Doc().Child("<<"),
			value:  one,
			want:   stringtest.LinesLF("'<<':", "  k: 1", "b: 1"),
		},
		"first entry of an empty flow mapping of a double-quoted << key after a tab": {
			before: stringtest.LinesLF(`"<<":	{}`, "b: 1"),
			path:   paths.Doc().Child("<<").Child("z"),
			value:  1,
			want:   stringtest.LinesLF(`"<<":`, "  z: 1", "b: 1"),
		},
		"first entry of an empty flow mapping of a single-quoted << key after a tab": {
			before: stringtest.LinesLF("'<<':	{}", "b: 1"),
			path:   paths.Doc().Child("<<").Child("z"),
			value:  1,
			want:   stringtest.LinesLF("'<<':", "  z: 1", "b: 1"),
		},
		"flow mapping of a marshaler over a block mapping": {
			// The YAML of the marshaler gives the style of the value.
			before: stringtest.LinesLF("a:", "  y: 2", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("{x: 1}"),
			want:   stringtest.LinesLF("a: {x: 1}", "b: 1"),
		},
		"first entry of an anchored empty flow mapping after the document header": {
			// The anchor keeps the mapping in flow style.
			before: "--- &x {}\n",
			path:   paths.MustParse("$.z"),
			value:  1,
			want:   "--- &x {z: 1}\n",
		},
		"mapping with a block scalar over a scalar before a line of spaces": {
			// The Set writes the line of spaces as an empty line, because
			// the block scalar otherwise reads the spaces as text.
			before: stringtest.LinesLF("a: x", "   ", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  map[string]string{"s": "x\n"},
			want:   stringtest.LinesLF("a:", "  s: |", "    x", "", "b: 1"),
		},
		"mapping with a block scalar over a scalar before a deeper comment line": {
			// The Set indents the lines of the block scalar one space past
			// the comment line, because the scalar otherwise reads that
			// line as text.
			before: stringtest.LinesLF("a: x", "      # deep", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  map[string]string{"s": "x\n"},
			want:   stringtest.LinesLF("a:", "  s: |", "       x", "      # deep", "b: 1"),
		},
		"flow mapping of a marshaler in a new entry": {
			// The YAML of the marshaler gives the style of the value.
			before: "b: 1\n",
			path:   paths.Doc().Child("a"),
			value:  yamlMarshaler("{x: 1}"),
			want:   stringtest.LinesLF("b: 1", "a: {x: 1}"),
		},
		"flow over a scalar": {
			before: stringtest.LinesLF("tags: vegan # diet", "b: 1"),
			path:   paths.Doc().Child("tags"),
			value:  []string{"vegan"},
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("tags: [vegan] # diet", "b: 1"),
		},
		"flow over a block mapping": {
			before: stringtest.LinesLF("a:", "  x: 1", "b: 1"),
			path:   paths.Doc().Child("a"),
			value:  two,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("a: {j: 2, k: 1}", "b: 1"),
		},
		"flow over an item": {
			before: stringtest.LinesLF("s:", "  - x", "  - y"),
			path:   paths.MustParse("$.s[0]"),
			value:  one,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("s:", "  - {k: 1}", "  - y"),
		},
		"flow in a new entry": {
			before: "b: 1\n",
			path:   paths.Doc().Child("a"),
			value:  one,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", "a: {k: 1}"),
		},
		"flow with the mappings that the Set creates": {
			// The new mappings above the value take block style.
			before: "b: 1\n",
			path:   paths.MustParse("$.a.b.c"),
			value:  one,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", "a:", "  b:", "    c: {k: 1}"),
		},
		"flow in a new item": {
			before: stringtest.LinesLF("s:", "  - 1"),
			path:   paths.MustParse("$.s[1]"),
			value:  one,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("s:", "  - 1", "  - {k: 1}"),
		},
		"flow in a new entry of an empty flow mapping": {
			// The mapping takes block lines, and the value takes flow
			// style.
			before: "m: {}\n",
			path:   paths.MustParse("$.m.z"),
			value:  one,
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("m:", "  z: {k: 1}"),
		},
		"flow string with a line break": {
			before: "a: 1\n",
			path:   paths.Doc().Child("a"),
			value:  "x\ny\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   "a: \"x\\ny\\n\"\n",
		},
		"flow string that keeps its line breaks in a new item before a blank line": {
			before: stringtest.LinesLF("s:", "  - 1", ""),
			path:   paths.MustParse("$.s[1]"),
			value:  "x\n\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("s:", "  - 1", `  - "x\n\n"`, ""),
		},
		"flow string that keeps its line breaks in a new entry before a blank line": {
			before: stringtest.LinesLF("b: 1", ""),
			path:   paths.Doc().Child("a"),
			value:  "x\n\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", `a: "x\n\n"`, ""),
		},
		"flow string that keeps its line breaks in a mapping that the Set creates": {
			before: stringtest.LinesLF("b: 1", ""),
			path:   paths.MustParse("$.a.b"),
			value:  "x\n\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", "a:", `  b: "x\n\n"`, ""),
		},
		"flow string that keeps its line breaks in a new item of a sequence that the Set creates": {
			before: stringtest.LinesLF("b: 1", ""),
			path:   paths.MustParse("$.s[0]"),
			value:  "x\n\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", "s:", `  - "x\n\n"`, ""),
		},
		"flow string with a line break in a mapping that the Set creates before a line of spaces": {
			before: stringtest.LinesLF("b: 1", "   "),
			path:   paths.MustParse("$.a.b"),
			value:  "x\n",
			opts:   []edit.SetOption{edit.Flow()},
			want:   stringtest.LinesLF("b: 1", "a:", `  b: "x\n"`, "   "),
		},
		"flow with a placement option": {
			before: "b: 1\n",
			path:   paths.Doc().Child("a"),
			value:  []int{1},
			opts:   []edit.SetOption{edit.Flow(), edit.First()},
			want:   stringtest.LinesLF("a: [1]", "b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)

			err := applyAt(t, d, tc.path, func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, tc.value, tc.opts...)
			})

			requireEdit(t, d, err, "", tc.want)
		})
	}
}

func TestNode_Set_Removals(t *testing.T) {
	t.Parallel()

	// The Func that setAt returns sets the value at path to v.
	setAt := func(path string, v any, opts ...edit.SetOption) edit.Func {
		return func(ctx context.Context, n *edit.Node) error {
			return n.At(paths.MustParse(path)).Set(ctx, v, opts...)
		}
	}

	// The Func that updateAt returns updates the value at path to v.
	updateAt := func(path string, v any) edit.Func {
		return func(ctx context.Context, n *edit.Node) error {
			return n.At(paths.MustParse(path)).Update(ctx, v)
		}
	}

	// The Func that removeAt returns removes the value at path.
	removeAt := func(path string, opts ...edit.EditOption) edit.Func {
		return func(_ context.Context, n *edit.Node) error {
			return n.At(paths.MustParse(path)).Remove(opts...)
		}
	}

	// The Func that moveTo returns moves the value at from to the path to.
	moveTo := func(from, to string) edit.Func {
		return func(_ context.Context, n *edit.Node) error {
			return n.At(paths.MustParse(from)).Move(paths.MustParse(to))
		}
	}

	// The Func that renameTo returns renames the key of the entry at path
	// to key.
	renameTo := func(path, key string) edit.Func {
		return func(_ context.Context, n *edit.Node) error {
			return n.At(paths.MustParse(path)).SetKey(key)
		}
	}

	// The Func that failing returns runs fn, which must fail. It returns
	// nil when fn fails, so the Apply continues, and an error when fn
	// passes.
	failing := func(fn edit.Func) edit.Func {
		return func(ctx context.Context, n *edit.Node) error {
			if fn(ctx, n) == nil {
				return errors.New("the call passed")
			}

			return nil
		}
	}

	// A spec, a value that drops its motto, and a value that keeps it.
	cafe := stringtest.LinesLF("spec:", "  seats: 4", "  motto: hi")
	seats := map[string]int{"seats": 4}
	both := ms("seats", 4, "motto", "hi")
	// A mapping with two entries that the moves of a row put in a mapping
	// that the moves create.
	abc := stringtest.LinesLF("s:", "  a: 1", "  b: 2", "  c: 3")
	// An anchored item of a flow sequence that a move takes to $.spec.v.
	item := stringtest.LinesLF("spec:", "  a: 1", "f: {l: [1, &x 2]}")
	// An entry that a move takes into the spec.
	a1 := stringtest.LinesLF("a: 1", "spec:", "  seats: 4")
	// A mapping that repeats a key, which the Source allows with dup.
	repeats := stringtest.LinesLF("spec:", "  a: 1", "  a: 2", "  b: 3")
	dup := []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)}

	// A spec with another number of seats, which keeps the motto.
	grown := ms("seats", 5, "motto", "hi")
	// A mapping whose entry a holds an entry that a move takes into b.
	moved := stringtest.LinesLF("s:", "  a:", "    q: 1", "    r: 2", "  b:", "    z: 2")
	hosts := stringtest.LinesLF("l:", "  - host: a", "    motto: m")
	// A mapping whose entry a holds an anchor that an alias outside it
	// reads.
	anchoredSpec := stringtest.LinesLF("spec:", "  a: &x 1", "  b: 2", "u: *x")

	mottoRemoval := `$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 2:2-2:7`
	seatsRemoval := `$.spec.seats~ "cafe.jacobcolvin.com/v1" "" key="seats" item=false 1:2-1:7`
	abcA := `$.s.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`
	abcB := `$.s.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 2:2-2:3`

	tcs := map[string]struct {
		before string
		// The options of the Source of the text.
		opts []niceyaml.SourceOption
		// The calls of one Apply at the root, in order, and of a second
		// Apply after it when later holds any. The first Apply takes the
		// label of the tests, and the second the label of v2.
		calls []edit.Func
		later []edit.Func
		want  string
		// The removals of the Doc, as removalString writes them.
		removals []string
	}{
		"block mapping": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"block mapping with comment lines": {
			before: stringtest.LinesLF(
				"spec:",
				"  # how many",
				"  seats: 4",
				"  # what we say",
				"  motto: hi # a greeting",
				"open: true",
			),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4", "open: true"),
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 4:2-4:7`},
		},
		"block mapping with CRLF line breaks": {
			before:   stringtest.LinesCRLF("spec:", "  seats: 4", "  motto: hi"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesCRLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"flow mapping": {
			before:   "spec: {seats: 4, motto: hi}\n",
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     "spec: {seats: 4}\n",
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 0:17-0:22`},
		},
		"set in flow style": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", seats, edit.Flow())},
			want:     "spec: {seats: 4}\n",
			removals: []string{mottoRemoval},
		},
		"mappings inside the place": {
			before: stringtest.LinesLF("spec:", "  a:", "    x: 1", "    y: 2", "  b: 3"),
			calls:  []edit.Func{setAt("$.spec", map[string]any{"a": map[string]int{"x": 1}})},
			want:   stringtest.LinesLF("spec:", "  a:", "    x: 1"),
			removals: []string{
				`$.spec.a.y~ "cafe.jacobcolvin.com/v1" "" key="y" item=false 3:4-3:5`,
				`$.spec.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 4:2-4:3`,
			},
		},
		"mapping to a scalar at the place": {
			before: stringtest.LinesLF("price:", "  amount: 5", "  currency: SEK"),
			calls:  []edit.Func{setAt("$.price", 5)},
			want:   "price: 5\n",
			removals: []string{
				`$.price.amount~ "cafe.jacobcolvin.com/v1" "" key="amount" item=false 1:2-1:8`,
				`$.price.currency~ "cafe.jacobcolvin.com/v1" "" key="currency" item=false 2:2-2:10`,
			},
		},
		"mapping to a scalar at a paired key": {
			before: stringtest.LinesLF("p:", "  price:", "    amount: 5", "    currency: SEK"),
			calls:  []edit.Func{setAt("$.p", map[string]int{"price": 5})},
			want:   stringtest.LinesLF("p:", "  price: 5"),
			removals: []string{
				`$.p.price.amount~ "cafe.jacobcolvin.com/v1" "" key="amount" item=false 2:4-2:10`,
				`$.p.price.currency~ "cafe.jacobcolvin.com/v1" "" key="currency" item=false 3:4-3:12`,
			},
		},
		"mapping to null": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", nil)},
			want:     "spec: null\n",
			removals: []string{seatsRemoval, mottoRemoval},
		},
		"mapping to an empty mapping": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", map[string]int{})},
			want:     "spec: {}\n",
			removals: []string{seatsRemoval, mottoRemoval},
		},
		"mapping to a sequence": {
			before: stringtest.LinesLF("a:", "  '': 1", "  b: 2"),
			calls:  []edit.Func{setAt("$.a", []int{1})},
			want:   stringtest.LinesLF("a:", "  - 1"),
			removals: []string{
				`$.a.''~ "cafe.jacobcolvin.com/v1" "" key="" item=false 1:2-1:4`,
				`$.a.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 2:2-2:3`,
			},
		},
		"scalar that changes and keys in another order": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", ms("motto", "bye", "seats", 5))},
			want:   stringtest.LinesLF("spec:", "  motto: bye", "  seats: 5"),
		},
		"quoted key": {
			before:   stringtest.LinesLF("spec:", "  seats: 4", `  "motto": hi`),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 2:2-2:9`},
		},
		"explicit key": {
			before:   stringtest.LinesLF("spec:", "  seats: 4", "  ? motto", "  : hi"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 2:4-2:9`},
		},
		"null key": {
			before:   stringtest.LinesLF("spec:", "  seats: 4", "  ~: hi"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.spec.'~'~ "cafe.jacobcolvin.com/v1" "" key="~" item=false 2:2-2:3`},
		},
		"integer key": {
			before:   stringtest.LinesLF("spec:", "  seats: 4", "  1: hi"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.spec.1~ "cafe.jacobcolvin.com/v1" "" key="1" item=false 2:2-2:3`},
		},
		"hex key that the new mapping decodes to": {
			before: stringtest.LinesLF("spec:", "  0x10: a"),
			calls:  []edit.Func{setAt("$.spec", map[int]string{16: "a"})},
			want:   stringtest.LinesLF("spec:", "  16: a"),
		},
		"hex key that the new mapping holds as a string": {
			before:   stringtest.LinesLF("spec:", "  0x10: a"),
			calls:    []edit.Func{setAt("$.spec", map[string]string{"0x10": "a"})},
			want:     stringtest.LinesLF("spec:", `  "0x10": a`),
			removals: []string{`$.spec.0x10~ "cafe.jacobcolvin.com/v1" "" key="0x10" item=false 1:2-1:6`},
		},
		"flow key without a value": {
			before:   "spec: {seats, motto: hi}\n",
			calls:    []edit.Func{setAt("$.spec", map[string]string{"motto": "hi"})},
			want:     "spec: {motto: hi}\n",
			removals: []string{`$.spec.seats~ "cafe.jacobcolvin.com/v1" "" key="seats" item=false 0:7-0:12`},
		},
		"dropped entry whose value is an alias": {
			before:   stringtest.LinesLF("b: &b hi", "spec:", "  seats: 4", "  motto: *b"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("b: &b hi", "spec:", "  seats: 4"),
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 3:2-3:7`},
		},
		"place is an item of a block sequence": {
			before:   stringtest.LinesLF("l:", "  - host: a", "    motto: m"),
			calls:    []edit.Func{setAt("$.l[0]", map[string]string{"host": "a"})},
			want:     stringtest.LinesLF("l:", "  - host: a"),
			removals: []string{`$.l[0].motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 2:4-2:9`},
		},
		"place is an item of a flow sequence": {
			before:   "l: [{host: a, motto: m}]\n",
			calls:    []edit.Func{setAt("$.l[0]", map[string]string{"host": "a"})},
			want:     "l: [{host: a}]\n",
			removals: []string{`$.l[0].motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 0:14-0:19`},
		},
		"mapping at an anchor that an alias reads": {
			before:   stringtest.LinesLF("spec: &s", "  seats: 4", "  motto: hi", "u: *s"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec: &s", "  seats: 4", "u: *s"),
			removals: []string{mottoRemoval},
		},
		"mapping at a tag": {
			before:   stringtest.LinesLF("spec: !t", "  seats: 4", "  motto: hi"),
			calls:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"place reached through an alias": {
			before: stringtest.LinesLF("base: &m", "  v:", "    k: 1", "    j: 2", "md: *m"),
			calls:  []edit.Func{setAt("$.md.v", map[string]int{"k": 1})},
			want:   stringtest.LinesLF("base: &m", "  v:", "    k: 1", "md: *m"),
			removals: []string{
				`$.base.v.j~ "cafe.jacobcolvin.com/v1" "" key="j" item=false 3:4-3:5`,
			},
		},
		"place reached through an alias in a flow mapping": {
			before: stringtest.LinesLF("base: &m {v: {k: 1, j: 2}}", "md: *m"),
			calls:  []edit.Func{setAt("$.md.v", map[string]int{"k": 1})},
			want:   stringtest.LinesLF("base: &m {v: {k: 1}}", "md: *m"),
			removals: []string{
				`$.base.v.j~ "cafe.jacobcolvin.com/v1" "" key="j" item=false 0:20-0:21`,
			},
		},
		"place reached through a merge key": {
			before: stringtest.LinesLF("b: &b", "  m:", "    x: 1", "    y: 2", "spec:", "  <<: *b", "  seats: 4"),
			calls:  []edit.Func{setAt("$.spec.m", map[string]int{"x": 1})},
			want:   stringtest.LinesLF("b: &b", "  m:", "    x: 1", "spec:", "  <<: *b", "  seats: 4"),
			removals: []string{
				`$.b.m.y~ "cafe.jacobcolvin.com/v1" "" key="y" item=false 3:4-3:5`,
			},
		},
		"value is a node": {
			before: stringtest.LinesLF("a:", "  x: 1", "  y: 2", "b:", "  x: 1", "  z: 3"),
			calls: []edit.Func{func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.MustParse("$.b")).Set(ctx, n.At(paths.MustParse("$.a")))
			}},
			want:     stringtest.LinesLF("a:", "  x: 1", "  y: 2", "b:", "  x: 1", `  "y": 2`),
			removals: []string{`$.b.z~ "cafe.jacobcolvin.com/v1" "" key="z" item=false 5:2-5:3`},
		},
		"renamed key that the set keeps": {
			before: cafe,
			calls: []edit.Func{
				renameTo("$.spec.motto", "slogan"),
				setAt("$.spec", ms("seats", 4, "slogan", "hi")),
			},
			want: stringtest.LinesLF("spec:", "  seats: 4", "  slogan: hi"),
		},
		"renamed key that the set drops": {
			before:   cafe,
			calls:    []edit.Func{renameTo("$.spec.motto", "slogan"), setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"key renamed twice that the set drops": {
			before: cafe,
			calls: []edit.Func{
				renameTo("$.spec.motto", "slogan"),
				renameTo("$.spec.slogan", "tagline"),
				setAt("$.spec", seats),
			},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"moved entry that the set drops": {
			before:   a1,
			calls:    []edit.Func{moveTo("$.a", "$.spec.a"), setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 0:0-0:1`},
		},
		"entry moved in an earlier apply that the set drops": {
			before:   a1,
			calls:    []edit.Func{moveTo("$.a", "$.spec.a")},
			later:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.a~ "cafe.jacobcolvin.com/v2" "" key="a" item=false 0:0-0:1`},
		},
		"entry moved into a flow mapping and out of it": {
			before: a1 + "f: {k: 1}\n",
			calls: []edit.Func{
				moveTo("$.a", "$.f.a"),
				moveTo("$.f.a", "$.spec.a"),
				setAt("$.spec", seats),
			},
			want:     stringtest.LinesLF("spec:", "  seats: 4", "f: {k: 1}"),
			removals: []string{`$.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 0:0-0:1`},
		},
		"item moved to a key": {
			before:   stringtest.LinesLF("l:", "  - p: 1", "  - q: 2", "spec:", "  seats: 4"),
			calls:    []edit.Func{moveTo("$.l[1]", "$.spec.it"), setAt("$.spec", seats)},
			want:     stringtest.LinesLF("l:", "  - p: 1", "spec:", "  seats: 4"),
			removals: []string{`$.l[1] "cafe.jacobcolvin.com/v1" "" key="" item=true 2:2-2:8`},
		},
		"mapping that a move took to another place": {
			before:   cafe + stringtest.LinesLF("g:", "  k: 0"),
			calls:    []edit.Func{moveTo("$.spec", "$.g.spec"), setAt("$.g.spec", seats)},
			want:     stringtest.LinesLF("g:", "  k: 0", "  spec:", "    seats: 4"),
			removals: []string{mottoRemoval},
		},
		"remove with a reason before the set": {
			before: cafe,
			calls: []edit.Func{
				removeAt("$.spec.motto", edit.WithReason("v2 has no motto")),
				setAt("$.spec", seats),
			},
			want: stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{
				`$.spec.motto~ "cafe.jacobcolvin.com/v1" "v2 has no motto" key="motto" item=false 2:2-2:7`,
			},
		},
		"key of the user whose value an earlier set replaced": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec.motto", map[string]int{"x": 1}), setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"created entry": {
			before: cafe,
			calls: []edit.Func{
				setAt("$.spec.extra", map[string]int{"x": 1}),
				setAt("$.spec", ms("motto", "hi", "seats", 4)),
			},
			want: stringtest.LinesLF("spec:", "  motto: hi", "  seats: 4"),
		},
		"created entry after a move": {
			before: cafe,
			calls: []edit.Func{
				setAt("$.spec.extra", map[string]int{"x": 1}),
				moveTo("$.spec.extra", "$.spec.more"),
				setAt("$.spec", ms("motto", "hi", "seats", 4)),
			},
			want: stringtest.LinesLF("spec:", "  motto: hi", "  seats: 4"),
		},
		"created entry after a rename": {
			before: cafe,
			calls: []edit.Func{
				setAt("$.spec.extra", map[string]int{"x": 1}),
				renameTo("$.spec.extra", "more"),
				setAt("$.spec", ms("motto", "hi", "seats", 4)),
			},
			want: stringtest.LinesLF("spec:", "  motto: hi", "  seats: 4"),
		},
		"created mapping that holds two moved entries": {
			before: abc,
			calls: []edit.Func{
				moveTo("$.s.a", "$.s.n.a"),
				moveTo("$.s.b", "$.s.n.b"),
				setAt("$.s", map[string]int{"c": 3}),
			},
			want:     stringtest.LinesLF("s:", "  c: 3"),
			removals: []string{abcA, abcB},
		},
		"created mapping that holds two moved entries replaced by a scalar": {
			before: abc,
			calls: []edit.Func{
				moveTo("$.s.a", "$.s.n.a"),
				moveTo("$.s.b", "$.s.n.b"),
				setAt("$.s", ms("c", 3, "n", 1)),
			},
			want:     stringtest.LinesLF("s:", "  c: 3", `  "n": 1`),
			removals: []string{abcA, abcB},
		},
		"entry of the user that holds a moved entry": {
			before:   stringtest.LinesLF("s:", "  h:", "    k: 1", "  a: 2", "  c: 3"),
			calls:    []edit.Func{moveTo("$.s.a", "$.s.h.a"), setAt("$.s", map[string]int{"c": 3})},
			want:     stringtest.LinesLF("s:", "  c: 3"),
			removals: []string{`$.s.h~ "cafe.jacobcolvin.com/v1" "" key="h" item=false 1:2-1:3`},
		},
		"entry moved out of an entry that the set drops": {
			before: moved,
			calls: []edit.Func{
				moveTo("$.s.a.q", "$.s.b.q"),
				setAt("$.s", map[string]any{"b": map[string]int{"z": 2}}),
			},
			want: stringtest.LinesLF("s:", "  b:", "    z: 2"),
			removals: []string{
				`$.s.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`,
				`$.s.a.q~ "cafe.jacobcolvin.com/v1" "" key="q" item=false 2:4-2:5`,
			},
		},
		"entry moved out of an entry that the set drops with both dropped": {
			before: moved,
			calls:  []edit.Func{moveTo("$.s.a.q", "$.s.b.q"), setAt("$.s", map[string]int{})},
			want:   "s: {}\n",
			removals: []string{
				`$.s.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`,
				`$.s.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 4:2-4:3`,
			},
		},
		"created first key of a mapping set where a moved flow item was": {
			before: item,
			calls: []edit.Func{
				moveTo("$.f.l[1]", "$.spec.v"),
				setAt("$.spec.v", ms("p", nil, "q", 1)),
				setAt("$.spec.v", map[string]int{"q": 1}),
			},
			want: stringtest.LinesLF("spec:", "  a: 1", "  v: &x", "    q: 1", "f: {l: [1]}"),
		},
		"moved flow item that a set dropped": {
			before: item,
			calls: []edit.Func{
				moveTo("$.f.l[1]", "$.spec.v"),
				setAt("$.spec.v", ms("p", nil, "q", 1)),
				setAt("$.spec", map[string]int{"a": 1}),
			},
			want:     stringtest.LinesLF("spec:", "  a: 1", "f: {l: [1]}"),
			removals: []string{`$.f.l[1] "cafe.jacobcolvin.com/v1" "" key="" item=true 2:11-2:15`},
		},
		"renamed created key in a mapping set where a moved flow item was": {
			before: item,
			calls: []edit.Func{
				moveTo("$.f.l[1]", "$.spec.v"),
				setAt("$.spec.v", map[string]any{"q": map[string]int{"x": 1}}),
				renameTo("$.spec.v.q", "r2"),
				setAt("$.spec.v", map[string]int{}),
			},
			want: stringtest.LinesLF("spec:", "  a: 1", "  v: &x {}", "f: {l: [1]}"),
		},
		"remove inside before the set": {
			before: stringtest.LinesLF("spec:", "  m:", "    x: 1", "  seats: 4"),
			calls:  []edit.Func{removeAt("$.spec.m.x"), setAt("$.spec", seats)},
			want:   stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{
				`$.spec.m.x~ "cafe.jacobcolvin.com/v1" "" key="x" item=false 2:4-2:5`,
				`$.spec.m~ "cafe.jacobcolvin.com/v1" "" key="m" item=false 1:2-1:3`,
			},
		},
		"same set in a later apply": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", seats)},
			later:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"set that writes the dropped entry back": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", seats), setAt("$.spec", both)},
			want:     cafe,
			removals: []string{mottoRemoval},
		},
		"set after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown), setAt("$.spec", map[string]int{"seats": 5})},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"set in a later apply after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown)},
			later:  []edit.Func{setAt("$.spec", map[string]int{"seats": 5})},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"remove after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown), removeAt("$.spec.motto")},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"remove in a later apply after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown)},
			later:  []edit.Func{removeAt("$.spec.motto")},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"update after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown), updateAt("$.spec", map[string]int{"seats": 5})},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"update in a later apply after a set that changed the text": {
			before: cafe,
			calls:  []edit.Func{setAt("$.spec", grown)},
			later:  []edit.Func{updateAt("$.spec", map[string]int{"seats": 5})},
			want:   stringtest.LinesLF("spec:", "  seats: 5"),
		},
		"set after a set that left the text as it found it": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", both), setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"set in a later apply after a set that left the text as it found it": {
			before:   cafe,
			calls:    []edit.Func{setAt("$.spec", both)},
			later:    []edit.Func{setAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{`$.spec.motto~ "cafe.jacobcolvin.com/v2" "" key="motto" item=false 2:2-2:7`},
		},
		"merge key of an alias": {
			before: stringtest.LinesLF("b: &b", "  motto: hi", "spec:", "  <<: *b", "  seats: 4"),
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("b: &b", "  motto: hi", "spec:", "  seats: 4"),
		},
		"merge key of a mapping written in place": {
			before: stringtest.LinesLF("spec:", "  <<: {motto: hi}", "  seats: 4"),
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("spec:", "  seats: 4"),
		},
		"place holds an alias": {
			before: stringtest.LinesLF("b: &b", "  motto: hi", "  seats: 4", "spec: *b"),
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("b: &b", "  motto: hi", "  seats: 4", "spec:", "  seats: 4"),
		},
		"paired key whose old value is an alias": {
			before: stringtest.LinesLF("b: &b", "  x: 1", "  y: 2", "spec:", "  m: *b"),
			calls:  []edit.Func{setAt("$.spec", map[string]any{"m": map[string]int{"x": 1}})},
			want:   stringtest.LinesLF("b: &b", "  x: 1", "  y: 2", "spec:", "  m:", "    x: 1"),
		},
		"sequence of mappings": {
			before: hosts,
			calls:  []edit.Func{setAt("$.l", []map[string]string{{"host": "a"}})},
			want:   stringtest.LinesLF("l:", "  - host: a"),
		},
		"sequence of mappings to an empty sequence": {
			before: hosts,
			calls:  []edit.Func{setAt("$.l", []int{})},
			want:   "l: []\n",
		},
		"created entry whose value is a sequence that holds a moved value": {
			before: a1,
			calls:  []edit.Func{moveTo("$.a", "$.spec.l[0]"), setAt("$.spec", seats)},
			want:   stringtest.LinesLF("spec:", "  seats: 4"),
		},
		"place holds no value": {
			before: "a: 1\n",
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("a: 1", "spec:", "  seats: 4"),
		},
		"place holds an empty value": {
			before: "spec:\n",
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("spec:", "  seats: 4"),
		},
		"place holds a null": {
			before: "spec: null\n",
			calls:  []edit.Func{setAt("$.spec", seats)},
			want:   stringtest.LinesLF("spec:", "  seats: 4"),
		},
		"repeated key": {
			before: repeats,
			opts:   dup,
			calls:  []edit.Func{setAt("$.spec", map[string]int{"a": 2})},
			want:   stringtest.LinesLF("spec:", "  a: 2"),
			removals: []string{
				`$.spec.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`,
				`$.spec.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 3:2-3:3`,
			},
		},
		"repeated key whose earlier entry holds a mapping": {
			before:   stringtest.LinesLF("spec:", "  a:", "    x: 1", "  a: 2"),
			opts:     dup,
			calls:    []edit.Func{setAt("$.spec", map[string]int{"a": 2})},
			want:     stringtest.LinesLF("spec:", "  a: 2"),
			removals: []string{`$.spec.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`},
		},
		"repeated key that the new mapping lacks": {
			before: repeats,
			opts:   dup,
			calls:  []edit.Func{setAt("$.spec", map[string]int{"b": 3})},
			want:   stringtest.LinesLF("spec:", "  b: 3"),
			removals: []string{
				`$.spec.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`,
				`$.spec.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 2:2-2:3`,
			},
		},
		"dropped entry that holds a repeated key": {
			before:   stringtest.LinesLF("t:", "  spec:", "    a: 1", "    a: 2", "  z: 1"),
			opts:     dup,
			calls:    []edit.Func{setAt("$.t", map[string]int{"z": 1})},
			want:     stringtest.LinesLF("t:", "  z: 1"),
			removals: []string{`$.t.spec~ "cafe.jacobcolvin.com/v1" "" key="spec" item=false 1:2-1:6`},
		},
		"repeated key below a renamed key": {
			before: repeats,
			opts:   dup,
			calls:  []edit.Func{renameTo("$.spec", "s2"), setAt("$.s2", map[string]int{"a": 2})},
			want:   stringtest.LinesLF("s2:", "  a: 2"),
			removals: []string{
				`$.spec.a~ "cafe.jacobcolvin.com/v1" "" key="a" item=false 1:2-1:3`,
				`$.spec.b~ "cafe.jacobcolvin.com/v1" "" key="b" item=false 3:2-3:3`,
			},
		},
		"set that fails": {
			// The Set drops the anchor that the alias reads, so it fails
			// when it checks its value, before it compares the mappings.
			// It thus does not record a removal.
			// TestNode_Set_Removals_Failed covers a call that fails after
			// its Set records a removal.
			before: anchoredSpec,
			calls:  []edit.Func{failing(setAt("$.spec", map[string]int{"b": 2}))},
			want:   anchoredSpec,
		},
		"update that replaces a mapping with a scalar": {
			before: stringtest.LinesLF("price:", "  amount: 5", "  currency: SEK"),
			calls:  []edit.Func{updateAt("$", map[string]int{"price": 5})},
			want:   "price: 5\n",
			removals: []string{
				`$.price.amount~ "cafe.jacobcolvin.com/v1" "" key="amount" item=false 1:2-1:8`,
				`$.price.currency~ "cafe.jacobcolvin.com/v1" "" key="currency" item=false 2:2-2:10`,
			},
		},
		"update that removes an entry": {
			before:   cafe,
			calls:    []edit.Func{updateAt("$.spec", seats)},
			want:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: []string{mottoRemoval},
		},
		"update that removes an entry and replaces a mapping": {
			before: stringtest.LinesLF("spec:", "  price:", "    amount: 5", "  motto: hi"),
			calls:  []edit.Func{updateAt("$.spec", map[string]int{"price": 5})},
			want:   stringtest.LinesLF("spec:", "  price: 5"),
			removals: []string{
				`$.spec.motto~ "cafe.jacobcolvin.com/v1" "" key="motto" item=false 3:2-3:7`,
				`$.spec.price.amount~ "cafe.jacobcolvin.com/v1" "" key="amount" item=false 2:4-2:10`,
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before, tc.opts...)

			labels := []edit.ApplyOption{label, edit.WithLabel("cafe.jacobcolvin.com/v2")}

			var err error

			for i, calls := range [][]edit.Func{tc.calls, tc.later} {
				if len(calls) == 0 || err != nil {
					continue
				}

				err = d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, root *edit.Node) error {
					for _, call := range calls {
						err := call(ctx, root)
						if err != nil {
							return err
						}
					}

					return nil
				}, labels[i])
			}

			requireEdit(t, d, err, "", tc.want)

			var got []string

			for _, rm := range d.Removals() {
				got = append(got, removalString(rm))
			}

			assert.Equal(t, tc.removals, got)
		})
	}
}

func TestNode_Set_Removals_Failed(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		v      any
		ret    error
		before string
		path   paths.Path
		// The text and the number of removals of the Doc right after the
		// Set, inside the Func.
		text     string
		removals int
		// The error of the Apply.
		err string
	}{
		"func that fails after the set": {
			// The Apply fails after the Set, so it drops the removal of
			// the Set with its text.
			before:   stringtest.LinesLF("spec:", "  seats: 4", "  motto: hi"),
			path:     spec,
			v:        map[string]int{"seats": 4},
			ret:      errors.New("too late"),
			text:     stringtest.LinesLF("spec:", "  seats: 4"),
			removals: 1,
			err:      "too late",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)

			err := applyAt(t, d, tc.path, func(ctx context.Context, n *edit.Node) error {
				err := n.Set(ctx, tc.v)
				require.NoError(t, err)
				assert.Equal(t, tc.text, d.Text())
				assert.Len(t, d.Removals(), tc.removals)

				return tc.ret
			})
			require.ErrorContains(t, err, tc.err)
			assert.Equal(t, tc.before, d.Text())
			assert.Empty(t, d.Removals())
		})
	}
}

func TestNode_Insert(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value  any
		before string
		path   paths.Path
		want   string
		err    string
		// Whether the error matches edit.ErrProtected.
		protected bool
		// Whether the error matches edit.ErrEngine.
		engine bool
	}{
		"first item of a block sequence": {
			before: stringtest.LinesLF("s:", "  - a", "  - b"),
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z", "  - a", "  - b"),
		},
		"bare map item": {
			before: "a:\n  - 1\n",
			path:   paths.Doc().Child("a").Index(0),
			value:  yaml.MapItem{Key: "b", Value: 2},
			want:   "a:\n  - b: 2\n  - 1\n",
		},
		"item between two items": {
			before: stringtest.LinesLF("s:", "  - a", "  - b"),
			path:   paths.Doc().Child("s").Index(1),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - a", "  - z", "  - b"),
		},
		"item past the last": {
			before: stringtest.LinesLF("s:", "  - a", "  - b"),
			path:   paths.Doc().Child("s").Index(2),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - a", "  - b", "  - z"),
		},
		"item two past the last": {
			before: stringtest.LinesLF("s:", "  - a", "  - b"),
			path:   paths.Doc().Child("s").Index(3),
			value:  "z",
			err:    "test.yaml:1:1: $.s: cafe.jacobcolvin.com/v1 inserts $.s[3], but s holds 2 items",
		},
		"item above the comment lines of the item that it goes before": {
			before: stringtest.LinesLF("s:", "  - a", "  # about b", "  - b"),
			path:   paths.Doc().Child("s").Index(1),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - a", "  - z", "  # about b", "  - b"),
		},
		"first item after the comment lines at the top of the document": {
			before: stringtest.LinesLF("# top", "- a"),
			path:   paths.Doc().Index(0),
			value:  "z",
			want:   stringtest.LinesLF("# top", "- z", "- a"),
		},
		"mapping item": {
			before: stringtest.LinesLF("s:", "  - a"),
			path:   paths.Doc().Child("s").Index(0),
			value:  map[string]any{"k": 1},
			want:   stringtest.LinesLF("s:", "  - k: 1", "  - a"),
		},
		"item of a nested sequence that shares the line of its dash": {
			before: stringtest.LinesLF("- - a", "  - b"),
			path:   paths.Doc().Index(0).Index(0),
			value:  "z",
			want:   stringtest.LinesLF("- - z", "  - a", "  - b"),
		},
		"item of a block sequence in a CRLF text": {
			before: stringtest.JoinCRLF("s:", "  - a", "  - b"),
			path:   paths.Doc().Child("s").Index(1),
			value:  "z",
			want:   stringtest.JoinCRLF("s:", "  - a", "  - z", "  - b"),
		},
		"item of a flow sequence": {
			before: "s: [a, b]\n",
			path:   paths.Doc().Child("s").Index(1),
			value:  "z",
			want:   "s: [a, z, b]\n",
		},
		"first item of a flow sequence": {
			before: "s: [a, b]\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   "s: [z, a, b]\n",
		},
		"item of an empty flow sequence": {
			before: "s: []\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z"),
		},
		"item of an empty flow sequence with a space inside": {
			before: "s: [ ]\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z"),
		},
		"item of an empty flow sequence below its key": {
			before: stringtest.LinesLF("s:", "  []", "b: 1"),
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z", "b: 1"),
		},
		"item of an empty flow sequence below its key with a comment": {
			before: stringtest.LinesLF("s:", "  [] # c", "b: 1"),
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  # c", "  - z", "b: 1"),
		},
		"item of an empty flow sequence with a line break inside": {
			before: stringtest.LinesLF("s: [", " ]", "b: 1"),
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z", "b: 1"),
		},
		"item of an empty flow sequence at the root with a comment": {
			before: "[] # c\n",
			path:   paths.Doc().Index(0),
			value:  "z",
			want:   stringtest.LinesLF("# c", "- z"),
		},
		"item of an empty flow sequence after the document header with a comment": {
			before: "--- [] # c\n",
			path:   paths.Doc().Index(0),
			value:  "z",
			want:   stringtest.LinesLF("--- # c", "- z"),
		},
		"item of an anchored sequence that an alias reads": {
			before: stringtest.LinesLF("s: &s", "  - a", "t: *s"),
			path:   paths.Doc().Child("t").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s: &s", "  - z", "  - a", "t: *s"),
		},
		"path of an entry": {
			before: stringtest.LinesLF("m:", "  a: 1"),
			path:   paths.Doc().Child("m").Child("a"),
			value:  "z",
			err:    "test.yaml:2:6: $.m.a: cafe.jacobcolvin.com/v1 inserts $.m.a, which is no path of an item",
		},
		"root": {
			before: "- a\n",
			path:   paths.Doc(),
			value:  "z",
			err:    "test.yaml:1:3: $: cafe.jacobcolvin.com/v1 inserts $, which is no path of an item",
		},
		"index of a mapping": {
			before: stringtest.LinesLF("m:", "  a: 1"),
			path:   paths.Doc().Child("m").Index(0),
			value:  "z",
			err:    "test.yaml:1:1: $.m: cafe.jacobcolvin.com/v1 inserts $.m[0], but m holds a mapping",
		},
		"item of a sequence that the document lacks": {
			before: "a: 1\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("a: 1", "s:", "  - z"),
		},
		"item past the first of a sequence that the document lacks": {
			before: "a: 1\n",
			path:   paths.Doc().Child("s").Index(1),
			value:  "z",
			err:    "test.yaml:1:1: $: cafe.jacobcolvin.com/v1 inserts $.s[1], but the document holds no $.s",
		},
		"item of null": {
			before: stringtest.LinesLF("s:", "a: 1"),
			path:   paths.Doc().Child("s").Index(0),
			value:  "z",
			want:   stringtest.LinesLF("s:", "  - z", "a: 1"),
		},
		"item of a null in a flow mapping with a comment inside it": {
			before: stringtest.LinesLF("a: {", "  b: ~, # c", "  d: 1", " }"),
			path:   paths.MustParse("$.a.b[0]"),
			value:  1,
			err:    "test.yaml:1:4: $.a: cafe.jacobcolvin.com/v1 inserts $.a.b[0], which reaches a flow collection with a comment inside it, and cafe does not edit inside such a collection",
		},
		"item of a null in a pair without braces": {
			before: "- [a: ~]\n",
			path:   paths.MustParse("$[0][0].a[0]"),
			value:  1,
			err:    "test.yaml:1:4: $[0][0].a: cafe.jacobcolvin.com/v1 inserts $[0][0].a[0], which reaches a pair without braces in a flow sequence, and cafe does not edit inside such a pair",
		},
		"item of a null in an entry with an explicit key": {
			before: stringtest.LinesLF("? a", ": ~", "b: 1"),
			path:   paths.MustParse("$.a[0]"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 inserts $.a[0], which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"item of an explicit key without a value": {
			before: stringtest.LinesLF("? a", "b: 1"),
			path:   paths.MustParse("$.a[0]"),
			value:  1,
			err:    "test.yaml:1:1: $.a: cafe.jacobcolvin.com/v1 inserts $.a[0], which reaches an entry with an explicit key, and cafe does not edit such an entry other than by removing it",
		},
		"item of a sequence in the item past the last": {
			before: "s: [a]\n",
			path:   paths.MustParse("$.s[1][0]"),
			value:  "z",
			want:   "s: [a, [z]]\n",
		},
		"item of a protected sequence": {
			before: stringtest.LinesLF("kind:", "  - a"),
			path:   paths.Doc().Child("kind").Index(0),
			value:  "z",
			err:    "test.yaml:2:5: $.kind[0]: cafe.jacobcolvin.com/v1 inserts $.kind[0], but kind is a protected value",
		},
		"item of a sequence inside a protected value": {
			before: stringtest.LinesLF("kind:", "  s: [a]"),
			path:   paths.Doc().Child("kind").Child("s").Index(0),
			value:  "z",
			err: "test.yaml:2:7: $.kind.s[0]: cafe.jacobcolvin.com/v1 inserts $.kind.s[0], but s lies inside a " +
				"protected value",
		},
		"item of a sequence that the document lacks inside an anchored mapping that a protected value reads": {
			before:    stringtest.LinesLF("x: &a {}", "kind: *a"),
			path:      paths.MustParse("$.x.y[0]"),
			value:     1,
			err:       "test.yaml:1:1: $.x: cafe.jacobcolvin.com/v1 inserts $.x.y[0], which lies inside a protected value",
			protected: true,
		},
		"item of an anchored null that a protected value reads": {
			before:    stringtest.LinesLF("a: &x ~", "kind: *x"),
			path:      paths.MustParse("$.a[0]"),
			value:     1,
			err:       "test.yaml:1:7: $.a: cafe.jacobcolvin.com/v1 inserts $.a[0], which lies inside a protected value",
			protected: true,
		},
		"item of a sequence in an anchored null item that a protected value reads": {
			before:    stringtest.LinesLF("a:", "  - &x ~", "kind: *x"),
			path:      paths.MustParse("$.a[0][0]"),
			value:     1,
			err:       "test.yaml:2:8: $.a[0]: cafe.jacobcolvin.com/v1 inserts $.a[0][0], which lies inside a protected value",
			protected: true,
		},
		"string with a control character": {
			before: "s: [a]\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "\x01",
			want:   `s: ["\x01", a]` + "\n",
		},
		"string with a byte that is not UTF-8": {
			before: "s: [a]\n",
			path:   paths.Doc().Child("s").Index(0),
			value:  "\xff",
			err:    "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"item past a block scalar with keep chomping without text": {
			// Go-yaml's lexer refuses this text, so the check parses the
			// tokenizer's tokens.
			before: stringtest.LinesLF("s:", "- |+"),
			path:   paths.Doc().Child("s").Index(1),
			value:  1,
			want:   stringtest.LinesLF("s:", "- |+", "- 1"),
		},
		"block scalar without text from a marshaler past the last item before a blank line and a comment line": {
			before: stringtest.LinesLF("s:", "- 1", "", "# c"),
			path:   paths.Doc().Child("s").Index(1),
			value:  yamlMarshaler("|\n"),
			want:   stringtest.LinesLF("s:", "- 1", `- ""`, "", "# c"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, tc.before)

			err := applyAt(t, d, tc.path, func(ctx context.Context, n *edit.Node) error {
				return n.Insert(ctx, tc.value)
			})
			if tc.err != "" {
				require.Equal(t, tc.engine, errors.Is(err, edit.ErrEngine))
			}

			requireEdit(t, d, err, tc.err, tc.want)

			if tc.protected {
				require.ErrorIs(t, err, edit.ErrProtected)
				assert.Equal(t, tc.before, d.Text())
			}
		})
	}
}

func TestNode_Insert_Nodes(t *testing.T) {
	t.Parallel()

	d := newDoc(t, stringtest.LinesLF("s:", "  - a", "  - b"))

	err := d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, root *edit.Node) error {
		first := root.At(paths.Doc().Child("s").Index(0))
		second := root.At(paths.Doc().Child("s").Index(1))
		past := root.At(paths.Doc().Child("s").Index(2))

		err := first.Insert(ctx, "z")
		if err != nil {
			return err
		}

		// The node of the Insert reads the new item, and the nodes on the
		// items from its index on follow their items.
		assert.Equal(t, paths.Doc().Child("s").Index(0), first.Path())
		assert.Equal(t, "z", scalar(t, first))
		assert.Equal(t, paths.Doc().Child("s").Index(2), second.Path())
		assert.Equal(t, "b", scalar(t, second))
		assert.Equal(t, paths.Doc().Child("s").Index(3), past.Path())
		assert.False(t, exists(t, past))

		got, err := first.Decode[string](ctx)
		if err != nil {
			return err
		}

		assert.Equal(t, "z", got)

		err = second.Set(ctx, "B")
		if err != nil {
			return err
		}

		return first.Set(ctx, "Z")
	}, label)

	requireEdit(t, d, err, "", stringtest.LinesLF("s:", "  - Z", "  - a", "  - B"))
}

func TestNode_Insert_SharedItems(t *testing.T) {
	t.Parallel()

	// Both $.s and $.t read the items of the anchored sequence, so the
	// nodes on the later items follow their items through either path.
	tcs := map[string]struct {
		path paths.Path
	}{
		"through the alias path": {
			path: paths.Doc().Child("t").Index(0),
		},
		"through the anchor path": {
			path: paths.Doc().Child("s").Index(0),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := newDoc(t, stringtest.LinesLF("s: &x", "  - a", "  - b", "t: *x"))

			err := d.Apply(t.Context(), paths.Doc(), func(ctx context.Context, root *edit.Node) error {
				s := root.At(paths.Doc().Child("s").Index(1))
				tt := root.At(paths.Doc().Child("t").Index(1))

				err := root.At(tc.path).Insert(ctx, "x")
				if err != nil {
					return err
				}

				for n, want := range map[*edit.Node]paths.Path{
					s:  paths.Doc().Child("s").Index(2),
					tt: paths.Doc().Child("t").Index(2),
				} {
					assert.Equal(t, want, n.Path())
					assert.True(t, exists(t, n))
					assert.Equal(t, "b", scalar(t, n))
				}

				return nil
			}, label)

			requireEdit(t, d, err, "", stringtest.LinesLF("s: &x", "  - x", "  - a", "  - b", "t: *x"))
		})
	}
}
