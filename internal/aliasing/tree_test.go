package aliasing_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/fault"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

// anchoredAliasLevels returns the list that [yamltest.AliasLevels] returns
// for seven levels, with one change. Each alias is a block item under a
// tag and an anchor of its own, such as `&p1_0 !foo *l0`.
func anchoredAliasLevels() string {
	var sb strings.Builder

	sb.WriteString(stringtest.LinesLF("a:", "  - &l0 [x]"))

	for level := 1; level <= 7; level++ {
		fmt.Fprintf(&sb, "  - &l%d\n", level)

		for i := range 10 {
			fmt.Fprintf(&sb, "    - &p%d_%d !foo *l%d\n", level, i, level-1)
		}
	}

	return sb.String()
}

var (
	// A line that anchors a scalar of 2000 bytes as a.
	longScalar = "a: &a " + strings.Repeat("x", 2000)

	// A binary scalar of 2000 bytes under its tag.
	binaryScalar = "!!binary " + base64.StdEncoding.EncodeToString(make([]byte, 2000))
)

// anchoredInMapping returns the lines of a mapping anchored as base that
// holds a scalar of 2000 bytes under an anchor of its own.
func anchoredInMapping() string {
	return stringtest.JoinLF(
		"base: &base",
		"  name: &n "+strings.Repeat("x", 2000),
		"  x: 1",
	)
}

// taggedAliasChain returns the lines of a chain of tagged aliases, where
// links is the number of aliases. Key a0 holds end. Each later key up to
// a<links> holds an alias to the key before it, under the tag !t. Each key
// anchors its value under its own name.
func taggedAliasChain(end string, links int) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "a0: &a0 %s\n", end)

	for link := 1; link <= links; link++ {
		fmt.Fprintf(&sb, "a%d: &a%d !t *a%d\n", link, link, link-1)
	}

	return sb.String()
}

// thousandEntries returns the lines of 1000 entries of a block mapping,
// each indented under a key.
func thousandEntries() string {
	return strings.TrimSuffix(yamltest.GenerateLines(1000, "  k%d: v"), "\n")
}

func TestCheckDecode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		path  paths.Path
		opts  []niceyaml.SourceOption
		// Whether the case checks the node through CheckDecodeText in
		// place of CheckDecode.
		text bool
	}{
		"no alias":                  {input: "a: [x, y]\n"},
		"alias to a small sequence": {input: stringtest.LinesLF("s: &s [a, b]", "t: *s")},
		"aliases to a small mapping in a long sequence": {
			// Each alias is a node of the document as well as a read of
			// its anchor. So the 150 aliases add 150 nodes to the 13 that
			// the document holds without them.
			input: stringtest.LinesLF(
				"base: &b {os: linux, arch: amd64, go: stable, cgo: false}",
				"matrix: "+yamltest.FlowSequence("*b", 150),
			),
		},
		"aliases to a mapping of 200 keys under keys of their own": {
			input: yamltest.AliasedMapping(200, 150),
		},
		"aliases to a mapping of 1000 keys under keys of their own": {
			// The aliases still repeat far more than the document holds.
			input: yamltest.AliasedMapping(1000, 300),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"alias bomb as mapping key": {
			input: yamltest.AliasLevels(7) + yamltest.AliasKey("kind", 7),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"anchored alias bomb as mapping key": {
			input: anchoredAliasLevels() + yamltest.AliasKey("kind", 7),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"merge key bomb": {
			input: yamltest.MergeLevels(7),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"node holding an alias with a bomb outside it": {
			// The limit applies to the whole document, even where a decode
			// of the node reads only the anchor that the node needs.
			input: "k: &k a\n" + yamltest.AliasLevels(7) + yamltest.AliasKey("b", 7) + "c: [*k]\n",
			path:  paths.Current().Child("c"),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"node without an alias beside a bomb": {
			input: yamltest.AliasLevels(7) + yamltest.AliasKey("b", 7) + "c: [x]\n",
			path:  paths.Current().Child("c"),
		},
		"aliases inside their own anchor": {
			input: "x: &x [" + strings.Repeat("a, ", 10) + strings.Repeat("*x, ", 299) + "*x]\n",
		},
		"aliases to an anchor holding an alias to the anchor around it": {
			// The decoder reads *A inside A as null, so each *B reads {c:
			// null}.
			input: stringtest.LinesLF(
				"a: &A",
				"  b: &B {c: *A}",
				thousandEntries(),
				"d: "+yamltest.FlowSequence("*B", 300),
			),
		},
		"same aliases after one inside the anchor around it": {
			// The count does not depend on which alias to B comes first.
			input: stringtest.LinesLF(
				"a: &A",
				"  b: &B {c: *A}",
				thousandEntries(),
				"  e: *B",
				"d: "+yamltest.FlowSequence("*B", 300),
			),
		},
		"aliases to an anchor on a tagged alias to the anchor around it": {
			// P reads null, so each *Q reads [null].
			input: stringtest.LinesLF(
				"a: &A",
				"  p: &P !foo *A",
				"  q: &Q [*P]",
				thousandEntries(),
				"d: "+yamltest.FlowSequence("*Q", 300),
			),
		},
		"scalar aliases written out in a key": {
			// The decoder spells the key as text, with a copy of the
			// scalar for each alias.
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 500),
				"m: {? *k : 1}",
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"scalar aliases in a value": {
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 500),
				"m: {n: *k}",
			),
		},
		"aliases to a tag over an alias to a mapping": {
			// Each *s reads all of k through the alias under the tag.
			input: stringtest.LinesLF(
				"k: &k",
				thousandEntries(),
				"s: &s !foo *k",
				"l: "+yamltest.FlowSequence("*s", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"a few aliases to a tag over an alias to a mapping": {
			input: stringtest.LinesLF(
				"k: &k",
				thousandEntries(),
				"s: &s !foo *k",
				"l: "+yamltest.FlowSequence("*s", 2),
			),
		},
		"aliases to chained tags over an alias to a mapping": {
			// Each *t reads all of k through *s and then *k.
			input: stringtest.LinesLF(
				"k: &k",
				thousandEntries(),
				"s: &s !foo *k",
				"t: &t !bar *s",
				"l: "+yamltest.FlowSequence("*t", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a string tag over an alias to scalar aliases": {
			// The check counts k as text at each *s, with a copy of a for
			// each *a.
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 50),
				"s: &s !!str *k",
				"l: "+yamltest.FlowSequence("*s", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a verbatim string tag over an alias to scalar aliases": {
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 50),
				"s: &s !<tag:yaml.org,2002:str> *k",
				"l: "+yamltest.FlowSequence("*s", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias key to a tag over an alias to scalar aliases": {
			// The key decodes to a sequence, so the decoder spells it as
			// text, with a copy of the scalar for each *a.
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 500),
				"s: &s !foo *k",
				"m: {? *s : 1}",
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a chain of string tags over an alias to a scalar": {
			// Each *u converts the text under the tag of each anchor of
			// the chain, so each *u copies the text of a.
			input: stringtest.LinesLF(
				longScalar,
				"s: &s !!str *a",
				"t: &t !!str *s",
				"u: &u !!str *t",
				"l: "+yamltest.FlowSequence("*u", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"a few aliases to a chain of string tags over an alias to a scalar": {
			input: stringtest.LinesLF(
				longScalar,
				"s: &s !!str *a",
				"t: &t !!str *s",
				"u: &u !!str *t",
				"l: "+yamltest.FlowSequence("*u", 2),
			),
		},
		"aliases to chained tags over an alias to the anchor around them": {
			// P reads null, and so does each alias that leads to P through
			// the tags, so each *Q reads [null].
			input: stringtest.LinesLF(
				"a: &A",
				"  p: &P !foo *A",
				"  r: &R !bar *P",
				"  q: &Q [*R]",
				thousandEntries(),
				"d: "+yamltest.FlowSequence("*Q", 300),
			),
		},
		"aliases to a tag over an alias to its own anchor in a merge": {
			// The *b under the tag leads back to b, so *b does not
			// resolve, and each *b in y counts as one unaliased node. The
			// aliases of k reach almost the limit, so a count of one
			// aliased node for each *b in y passes it.
			input: stringtest.LinesLF(
				"k: &k",
				strings.TrimSuffix(yamltest.GenerateLines(100, "  k%d: v"), "\n"),
				"l: "+yamltest.FlowSequence("*k", 398),
				"x: {<<: &b !!str *b}",
				"y: "+yamltest.FlowSequence("*b", 200),
			),
		},
		"one more alias beside aliases to a tag over an alias to its own anchor": {
			input: stringtest.LinesLF(
				"k: &k",
				strings.TrimSuffix(yamltest.GenerateLines(100, "  k%d: v"), "\n"),
				"l: "+yamltest.FlowSequence("*k", 399),
				"x: {<<: &b !!str *b}",
				"y: "+yamltest.FlowSequence("*b", 200),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"scalar aliases under a string tag": {
			input: stringtest.LinesLF(
				longScalar,
				"k: &k "+yamltest.FlowSequence("*a", 500),
				"m: !!str *k",
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a string-tagged scalar": {
			// A decode into a named string type converts the scalar again
			// at each *s, so each *s copies its text.
			input: stringtest.LinesLF(
				"s: &s !!str "+strings.Repeat("x", 2000),
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to an int-tagged scalar": {
			input: stringtest.LinesLF(
				"s: &s !!int "+strings.Repeat("1", 2000),
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a string tag over an alias to a scalar": {
			// A decode into a named string type converts a again at each
			// *s, so each *s copies its text.
			input: stringtest.LinesLF(
				longScalar,
				"s: &s !!str *a",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a custom tag under a secondary tag directive": {
			// After a %TAG directive that redefines the "!!" handle, the
			// decoder reads the scalar under a "!!" tag as text, so each
			// *s copies its text.
			input: stringtest.LinesLF(
				"%TAG !! tag:example.com,2000:",
				"---",
				"s: &s !!foo "+strings.Repeat("x", 2000),
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a custom tag on a sequence under a secondary tag directive": {
			// A sequence under a "!!" tag of the directive reads as it
			// does without the tag, so the decoder shares its scalar at
			// each *s.
			input: stringtest.LinesLF(
				"%TAG !! tag:example.com,2000:",
				"---",
				"s: &s !!foo ["+strings.Repeat("x", 2000)+"]",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
		},
		"a few aliases to a string-tagged scalar": {
			input: stringtest.LinesLF(
				"s: &s !!str "+strings.Repeat("x", 2000),
				"l: "+yamltest.FlowSequence("*s", 2),
			),
		},
		"aliases to a custom tag over a string-tagged scalar": {
			// The decoder shares the value of s at each *t.
			input: stringtest.LinesLF(
				"s: &s !!str "+strings.Repeat("x", 2000),
				"t: &t !foo *s",
				"l: "+yamltest.FlowSequence("*t", 500),
			),
		},
		"alias keys to a binary scalar": {
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"l: "+yamltest.FlowSequence("{? *b : 1}", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias keys to a verbatim binary scalar": {
			input: stringtest.LinesLF(
				"b: &b !<tag:yaml.org,2002:binary> "+base64.StdEncoding.EncodeToString(make([]byte, 2000)),
				"l: "+yamltest.FlowSequence("{? *b : 1}", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias keys to a binary scalar under a %TAG handle": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n" + stringtest.LinesLF(
				"b: &b !e!binary "+base64.StdEncoding.EncodeToString(make([]byte, 2000)),
				"l: "+yamltest.FlowSequence("{? *b : 1}", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias keys to a tag over an alias to a binary scalar": {
			// Each key decodes to the bytes under b, so the decoder spells
			// it as text.
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("{? *s : 1}", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias keys to a string tag over an alias to a binary scalar": {
			// The decoder spells the bytes under b as text at each key.
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !!str *b",
				"l: "+yamltest.FlowSequence("{? *s : 1}", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"a few alias keys to a tag over an alias to a binary scalar": {
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("{? *s : 1}", 2),
			),
		},
		"aliases to a tag over an alias to a binary scalar": {
			// A decode shares the bytes under b between the aliases to s,
			// but the schema validator spells them as text at each.
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a tag over an alias to a verbatim binary scalar": {
			input: stringtest.LinesLF(
				"b: &b !<tag:yaml.org,2002:binary> "+base64.StdEncoding.EncodeToString(make([]byte, 2000)),
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a tag over an alias to a binary scalar under a %TAG handle": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n" + stringtest.LinesLF(
				"b: &b !e!binary "+base64.StdEncoding.EncodeToString(make([]byte, 2000)),
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to chained tags over an alias to a binary scalar": {
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"t: &t ! *s",
				"l: "+yamltest.FlowSequence("*t", 500),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a tag over an alias to a custom binary tag under a secondary tag directive": {
			// After a %TAG directive that redefines the "!!" handle,
			// !!binary names a tag of that prefix. The decoder reads the
			// scalar under it as text and shares that text at each *s, as
			// it does for a !!str scalar.
			input: stringtest.LinesLF(
				"%TAG !! tag:example.com,2000:",
				"---",
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("*s", 500),
			),
		},
		"a few aliases to a tag over an alias to a binary scalar": {
			input: stringtest.LinesLF(
				"b: &b "+binaryScalar,
				"s: &s !foo *b",
				"l: "+yamltest.FlowSequence("*s", 2),
			),
		},
		"alias keys to a plain scalar": {
			input: stringtest.LinesLF(
				longScalar,
				"l: "+yamltest.FlowSequence("{? *a : 1}", 500),
			),
		},
		"one scalar alias written out in a key": {
			input: stringtest.LinesLF(
				longScalar,
				"k: &k [*a]",
				"m: {? *k : 1}",
			),
		},
		"aliases to a mapping holding an anchored scalar": {
			// The decoder shares the scalar under n at each *base.
			input: stringtest.LinesLF(
				anchoredInMapping(),
				"items: "+yamltest.FlowSequence("*base", 300),
			),
		},
		"aliases to a mapping holding an anchored scalar under a string tag": {
			// The check counts the mapping as text at each *base, with a
			// copy of the scalar under n.
			input: stringtest.LinesLF(
				anchoredInMapping(),
				"items: "+yamltest.FlowSequence("!!str *base", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to a mapping holding an anchored scalar under a string tag of a %TAG handle": {
			// The directive makes !e!str the tag !!str, so the check
			// counts the mapping as text at each *base, as under !!str.
			input: "%TAG !e! tag:yaml.org,2002:\n---\n" + stringtest.LinesLF(
				anchoredInMapping(),
				"items: "+yamltest.FlowSequence("!e!str *base", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"alias keys to a mapping holding an anchored scalar": {
			// Each key decodes to a mapping, so the decoder spells it as
			// text, with a copy of the scalar under n.
			input: stringtest.LinesLF(
				anchoredInMapping(),
				"items: "+yamltest.FlowSequence("{? *base : 1}", 300),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"chain of 300 tagged aliases over a mapping": {
			input: taggedAliasChain("{x: 1}", 300),
		},
		"chain of 1000 tagged aliases over a mapping": {
			// Each alias counts the aliases between it and the mapping, so
			// the count grows with the square of the length of the chain.
			input: taggedAliasChain("{x: 1}", 1000),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"chain of 1000 tagged aliases over a sequence": {
			input: taggedAliasChain("[1]", 1000),
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"aliases to the end of a chain of tagged aliases": {
			input: taggedAliasChain("{x: 1}", 300) +
				"l: " + yamltest.FlowSequence("!t *a300", 300) + "\n",
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"100 aliases to a sequence of aliases to an empty mapping": {
			input: stringtest.LinesLF(
				"a: &a {}",
				"b: &b "+yamltest.FlowSequence("*a", 100),
				"c: "+yamltest.FlowSequence("*b", 100),
			),
		},
		"150 aliases to a sequence of aliases to an empty mapping": {
			// Each *a inside b counts as a node beside the mapping that it
			// refers to, so each *b repeats 201 nodes.
			input: stringtest.LinesLF(
				"a: &a {}",
				"b: &b "+yamltest.FlowSequence("*a", 100),
				"c: "+yamltest.FlowSequence("*b", 150),
			),
			err: aliaslimit.ErrExcessiveAliasing,
		},
		"source with the limit off": {
			input: yamltest.MergeLevels(7),
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
		"node of a source with the limit off": {
			input: yamltest.MergeLevels(7),
			path:  paths.Current().Child("m7"),
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
		"text with no alias": {
			input: stringtest.LinesLF(longScalar, "kind: x"),
			path:  paths.Current().Child("kind"),
			text:  true,
		},
		"text of many aliases to a long scalar": {
			input: stringtest.LinesLF(longScalar, "kind: "+yamltest.FlowSequence("*a", 500)),
			path:  paths.Current().Child("kind"),
			text:  true,
			err:   aliaslimit.ErrExcessiveAliasing,
		},
		"text of a few aliases to a long scalar": {
			input: stringtest.LinesLF(longScalar, "kind: "+yamltest.FlowSequence("*a", 2)),
			path:  paths.Current().Child("kind"),
			text:  true,
		},
		"text past the document byte limit read into a value": {
			// A read into a value shares the scalar between the aliases,
			// so the document byte limit does not refuse it.
			input: yamltest.AliasedScalar(100, 20),
			path:  paths.Current().Child("l"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"text of a source with the limit off": {
			input: stringtest.LinesLF(longScalar, "kind: "+yamltest.FlowSequence("*a", 500)),
			path:  paths.Current().Child("kind"),
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
			text:  true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.opts...), tc.path)

			check := aliasing.CheckDecode
			if tc.text {
				check = aliasing.CheckDecodeText
			}

			require.ErrorIs(t, check(doc), tc.err)
		})
	}

	t.Run("nil node", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, aliasing.CheckDecode((*niceyaml.Node)(nil)))
		require.NoError(t, aliasing.CheckDecodeText((*niceyaml.Node)(nil)))
	})
}

func TestCheckDecodeText(t *testing.T) {
	t.Parallel()

	// The decoder and the layer merge count the text that they write
	// against the bounds of the document byte limit and the depth limit,
	// so CheckDecodeText applies the alias limit alone.
	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
	}{
		"aliases past the document byte limit": {
			input: yamltest.AliasedScalar(100, 20),
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"alias chain past the depth limit": {
			input: yamltest.AliasChain(20),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(10)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, tc.opts...)

			require.NoError(t, aliasing.CheckDecodeText(doc))
		})
	}
}

func TestExpansionError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  *aliasing.ExpansionError
		want string
	}{
		"document byte limit": {
			err:  &aliasing.ExpansionError{Limit: 256 << 10},
			want: "aliases repeat more than 256 KiB of text",
		},
		"depth limit": {
			err:  &aliasing.ExpansionError{Limit: 100, Depth: true},
			want: "aliases nest the document more than 100 levels",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.EqualError(t, tc.err, tc.want)
			require.ErrorIs(t, tc.err, aliaslimit.ErrExcessiveAliasing)
			require.ErrorIs(t, tc.err, fault.ErrLimit)
			require.NotErrorIs(t, tc.err, fault.ErrInvalid)
		})
	}
}

func TestRatioError(t *testing.T) {
	t.Parallel()

	// A sequence of 1000 scalars that 200 aliases repeat, so the aliases
	// make up more than 99 percent of the read.
	repeated := stringtest.LinesLF("s: &s "+yamltest.FlowSequence("x", 1000), "l:") +
		strings.Repeat("  - *s\n", 200)

	// A mapping of 1000 entries that 200 merge keys bring in.
	merged := "base: &base\n" + yamltest.GenerateLines(1000, "  k%d: v") + "l:\n" +
		strings.Repeat("  - <<: *base\n", 200)

	tcs := map[string]struct {
		input string
		// The position of the alias that the error names, as line:col.
		want string
		opts []niceyaml.SourceOption
		// Whether the case checks the document through CheckDecodeText in
		// place of CheckDecode.
		text bool
	}{
		"alias that reads the chain": {
			// The use reads ten aliases of the last level, so it repeats
			// more nodes than each of them.
			input: yamltest.AliasLevels(7) + "use: *l7\n",
			want:  "10:6",
		},
		"chain without a use": {
			// Every alias of the last level repeats the same count, so the
			// first of them wins.
			input: yamltest.AliasLevels(7),
			want:  "9:10",
		},
		"aliases that repeat the same count": {
			input: repeated,
			want:  "3:5",
		},
		"heavier alias after the others": {
			input: repeated + stringtest.LinesLF("t: &t [*s, *s]", "u: *t"),
			want:  "204:4",
		},
		"merge keys": {
			input: merged,
			want:  "1003:9",
		},
		"aliases past the count cap": {
			// The counts of the last level and of the use stop at the cap,
			// so the use wins as the one alias outside every anchor.
			input: yamltest.AliasLevels(11) + "use: *l11\n",
			want:  "14:6",
		},
		"aliases past the count cap without a use": {
			input: yamltest.AliasLevels(11),
			want:  "12:11",
		},
		"text of many aliases to a long scalar": {
			// The document byte limit is off, but the text of the aliases
			// still makes up too much of the read.
			input: stringtest.LinesLF(longScalar, "kind: "+yamltest.FlowSequence("*a", 500)),
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(niceyaml.NoLimit)},
			want:  "2:8",
			text:  true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, tc.opts...)

			check := aliasing.CheckDecode
			if tc.text {
				check = aliasing.CheckDecodeText
			}

			err := check(doc)
			require.ErrorIs(t, err, aliaslimit.ErrExcessiveAliasing)
			require.NotErrorIs(t, err, fault.ErrLimit)
			require.EqualError(t, err, "aliases expand the document past the alias limit")

			var ratio *aliasing.RatioError

			require.ErrorAs(t, err, &ratio)

			at := ratio.Alias.GetToken().Position
			assert.Equal(t, tc.want, fmt.Sprintf("%d:%d", at.Line, at.Column))
		})
	}
}

func TestPastLimit(t *testing.T) {
	t.Parallel()

	bomb := yamltest.AliasLevels(7) + yamltest.AliasKey("b", 7)

	tcs := map[string]struct {
		input string
		path  paths.Path
		opts  []niceyaml.SourceOption
		want  bool
	}{
		"no alias":               {input: "a: [x, y]\n"},
		"alias within the limit": {input: stringtest.LinesLF("s: &s [a, b]", "t: *s")},
		"alias bomb":             {input: bomb, want: true},
		// The verdict is that of the document, even for a node that does
		// not hold an alias.
		"node without an alias beside a bomb": {
			input: bomb + "c: [x]\n",
			path:  paths.Current().Child("c"),
			want:  true,
		},
		"alias bomb with the limit off": {
			input: bomb,
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, tc.opts...)
			node := yamltest.AtOrSelf(t, doc, tc.path)

			assert.Equal(t, tc.want, aliasing.PastLimit(node))
			assert.Equal(t, tc.want, aliasing.PastLimit(node), "second call")
		})
	}

	t.Run("nil node", func(t *testing.T) {
		t.Parallel()

		assert.False(t, aliasing.PastLimit((*niceyaml.Node)(nil)))
	})
}
