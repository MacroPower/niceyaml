package yamldecode_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	up "github.com/goccy/go-yaml"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/format"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// textValue decodes itself from the text that UnmarshalText gets.
type textValue struct{ s string }

func (t *textValue) UnmarshalText(b []byte) error {
	t.s = string(b)

	return nil
}

// bytesValue decodes itself from the YAML that UnmarshalYAML gets.
type bytesValue struct{ s string }

func (b *bytesValue) UnmarshalYAML(p []byte) error {
	b.s = string(p)

	return nil
}

// nodeValue decodes itself from the text of the node that UnmarshalYAML
// gets.
type nodeValue struct{ s string }

func (n *nodeValue) UnmarshalYAML(node ast.Node) error {
	n.s = node.String()

	return nil
}

// anyValue decodes itself into an interface through the callback of an
// InterfaceUnmarshaler, and holds that value printed with %v.
type anyValue struct{ s string }

func (a *anyValue) UnmarshalYAML(unmarshal func(any) error) error {
	var v any

	err := unmarshal(&v)
	if err != nil {
		return err
	}

	a.s = fmt.Sprint(v)

	return nil
}

// twiceValue decodes itself into an interface through the callback of an
// InterfaceUnmarshaler, and holds that value printed with %v. It then
// decodes itself again into a map of ints, and ignores the result.
type twiceValue string

func (t *twiceValue) UnmarshalYAML(unmarshal func(any) error) error {
	var v any

	err := unmarshal(&v)
	if err != nil {
		return err
	}

	*t = twiceValue(fmt.Sprint(v))

	var m map[string]int

	_ = unmarshal(&m) //nolint:errcheck // Only the side effect of the decode matters.

	return nil
}

// bytesCallbackValue decodes itself into a [bytesValue] through the
// callback of an InterfaceUnmarshaler, and does not keep that value.
type bytesCallbackValue struct{}

func (*bytesCallbackValue) UnmarshalYAML(unmarshal func(any) error) error {
	var b bytesValue

	return unmarshal(&b)
}

// reparsed decodes the YAML that it gets again with the copy, and wraps the
// error of that decode.
type reparsed struct{ V int }

func (r *reparsed) UnmarshalYAML(b []byte) error {
	var v struct{ V int }

	err := yaml.Unmarshal(b, &v)
	if err != nil {
		return fmt.Errorf("my wrapper: %w", err)
	}

	r.V = v.V

	return nil
}

// bareReparsed decodes the YAML that it gets again with the copy, and
// returns the error of that decode unchanged.
type bareReparsed struct{ V int }

func (r *bareReparsed) UnmarshalYAML(b []byte) error {
	var v struct{ V int }

	err := yaml.Unmarshal(b, &v)
	if err != nil {
		return err
	}

	r.V = v.V

	return nil
}

// customReparsed is a type that a function from CustomUnmarshaler decodes.
type customReparsed struct{ V int }

// errSentinel is the error that failing returns.
var errSentinel = errors.New("sentinel")

// failing is a type whose UnmarshalYAML returns errSentinel.
type failing struct{}

func (*failing) UnmarshalYAML([]byte) error { return errSentinel }

// callbackHolder decodes a struct whose field holds T through the callback
// of an InterfaceUnmarshaler, and keeps the error of the callback.
type callbackHolder[T any] struct{ err error }

func (c *callbackHolder[T]) UnmarshalYAML(unmarshal func(any) error) error {
	var v struct{ X T }

	c.err = unmarshal(&v)

	return c.err
}

// callbackContextHolder is a callbackHolder that implements
// InterfaceUnmarshalerContext.
type callbackContextHolder[T any] struct{ err error }

func (c *callbackContextHolder[T]) UnmarshalYAML(_ context.Context, unmarshal func(any) error) error {
	var v struct{ X T }

	c.err = unmarshal(&v)

	return c.err
}

// selfPointer and the pair of pointerA and pointerB are pointer types that
// never end in a type that is not a pointer.
type (
	selfPointer *selfPointer
	pointerA    *pointerB
	pointerB    *pointerA
)

// aliasBomb returns a document of depth anchors. Each anchor after the
// first is a sequence of nine aliases of the one before it, so 9^depth
// strings stand behind the last anchor.
func aliasBomb(depth int) string {
	var b strings.Builder

	b.WriteString("a: &a [x,x,x,x,x,x,x,x,x]\n")

	for i := 1; i < depth; i++ {
		cur, prev := string(rune('a'+i)), string(rune('a'+i-1))
		alias := "*" + prev
		fmt.Fprintf(&b, "%s: &%s [%s]\n", cur, cur, strings.Join([]string{
			alias, alias, alias, alias, alias, alias, alias, alias, alias,
		}, ","))
	}

	return b.String()
}

// aliasKeys returns a document whose key a holds the anchor a, and whose
// key l holds a sequence of two hundred flow mappings. Each mapping has
// the one key *a.
func aliasKeys() string {
	return "a: &a x\nl:\n" + strings.Repeat("- {*a : 1}\n", 200)
}

// aliasTextKeys returns a document whose key a holds the anchor a of a
// scalar of a thousand bytes. Its key l holds a sequence of a hundred flow
// mappings. Each mapping has the one key *a.
func aliasTextKeys() string {
	return "a: &a " + strings.Repeat("x", 1000) + "\nl:\n" + strings.Repeat("- {*a : 1}\n", 100)
}

// anchorAliases returns a document whose key a holds the anchor of a plain
// scalar of 100 bytes. Its key l holds a sequence of count aliases of that
// anchor.
func anchorAliases(count int) string {
	return "a: &a " + strings.Repeat("x", 100) + "\nl:\n" + strings.Repeat("- *a\n", count)
}

// mergedAnchors returns a document whose key b holds the anchor of a flow
// mapping with the key v, whose value is a plain scalar of 100 bytes. Its
// key l holds a sequence of count mappings that each merge that anchor
// through merge, such as "*b" or "[*b]".
func mergedAnchors(count int, merge string) string {
	return "b: &b {v: " + strings.Repeat("x", 100) + "}\nl:\n" + strings.Repeat("- {<<: "+merge+"}\n", count)
}

// nestedAliases returns a document whose key a holds the anchor of a plain
// scalar of 100 bytes. Its key c holds the anchor of a flow sequence of
// two aliases of a. Its key l holds a sequence of count aliases of c. The
// text of each alias of c is 204 bytes, and 200 of them come from the
// aliases of a inside it.
func nestedAliases(count int) string {
	return "a: &a " + strings.Repeat("x", 100) + "\nc: &c [*a, *a]\nl:\n" + strings.Repeat("- *c\n", count)
}

// anchorMerges returns a document whose key base holds the anchor k of a
// mapping of twenty entries, after head, such as "&k !t". The mapping is a
// flow mapping when flow is true, and a block mapping otherwise. Twenty
// more keys each hold a mapping that merges k through merge, such as "*k"
// or "[*k]".
func anchorMerges(head string, flow bool, merge string) string {
	keys := make([]string, 20)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%d: %d", i, i)
	}

	var b strings.Builder

	if flow {
		fmt.Fprintf(&b, "base: %s {%s}\n", head, strings.Join(keys, ", "))
	} else {
		fmt.Fprintf(&b, "base: %s\n  %s\n", head, strings.Join(keys, "\n  "))
	}

	for i := range 20 {
		fmt.Fprintf(&b, "m%d:\n  <<: %s\n", i, merge)
	}

	return b.String()
}

// parseBody parses the first document of src with its comments.
func parseBody(t *testing.T, src string) ast.Node {
	t.Helper()

	f, err := parser.ParseBytes([]byte(src), parser.ParseComments)
	require.NoError(t, err)

	return f.Docs[0].Body
}

func TestUnmarshalInlineMapUnknownFields(t *testing.T) {
	t.Parallel()

	type inner struct {
		Hosts      map[string]string `yaml:",inline"`
		RoundRobin bool              `yaml:"roundRobin"`
	}

	var v struct {
		Extra   map[string]any `yaml:",inline"`
		Name    string         `yaml:"name"`
		Details inner          `yaml:"details"`
	}

	src := "name: x\nfoo: 1\ndetails: {roundRobin: true, h1: a}\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &v, yaml.DisallowUnknownField()))
	assert.Equal(t, "x", v.Name)
	assert.True(t, v.Details.RoundRobin)
	assert.Equal(t, "a", v.Details.Hosts["h1"])
	assert.Equal(t, uint64(1), v.Extra["foo"])

	// A struct without an inline map still rejects a key that it does not
	// know, below a struct that holds one.
	var w struct {
		Extra  map[string]any  `yaml:",inline"`
		Strict struct{ A int } `yaml:"strict"`
	}

	err := yaml.UnmarshalWithOptions([]byte("strict: {a: 1, b: 2}\n"), &w, yaml.DisallowUnknownField())

	var unknown *up.UnknownFieldError

	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, `unknown field "b"`, unknown.Message)

	// A field with the alias option that is not inline reads its own key.
	// The decoder knows that key when another struct holds the field's
	// struct inline.
	type ref struct{ A int }

	type held struct {
		Ref *ref `yaml:"ref,alias"`
	}

	var x struct {
		In held `yaml:",inline"`
		B  int  `yaml:"b"`
	}

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("ref: {a: 1}\nb: 2\n"), &x, yaml.DisallowUnknownField()))
	require.NotNil(t, x.In.Ref)
	assert.Equal(t, 1, x.In.Ref.A)
	assert.Equal(t, 2, x.B)
}

func TestUnmarshalIntegerTag(t *testing.T) {
	t.Parallel()

	var v struct {
		D any
		A int
		C int64
		E float64
		B uint8
	}

	src := "a: !!int 5\nb: !!int 6\nc: !!int -7\nd: !!int 8\ne: !!int 9\n"
	require.NoError(t, yaml.Unmarshal([]byte(src), &v))
	assert.Equal(t, 5, v.A)
	assert.Equal(t, uint8(6), v.B)
	assert.Equal(t, int64(-7), v.C)
	assert.Equal(t, 8, v.D)
	assert.InDelta(t, 9.0, v.E, 0)

	// An integer past the range of int keeps its value.
	var wide struct {
		D any
		A uint64
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: !!int 18446744073709551615\nd: !!int 18446744073709551615\n"), &wide))
	assert.Equal(t, uint64(18446744073709551615), wide.A)
	assert.Equal(t, uint64(18446744073709551615), wide.D)

	// A quoted string that spells an integer reads as that integer.
	var quoted struct {
		D any
		A int
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: !!int \"0x10\"\nd: !!int '-5'\n"), &quoted))
	assert.Equal(t, 16, quoted.A)
	assert.Equal(t, -5, quoted.D)

	// The range check still applies.
	tcs := map[string]struct {
		input string
	}{
		"too large": {input: "b: !!int 300\n"},
		"negative":  {input: "b: !!int -1\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var o struct{ B uint8 }

			var overflow *up.OverflowError

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.input), &o), &overflow)
		})
	}

	// A value under !!int that is not an integer fails, into an integer
	// field and into an interface.
	rejected := map[string]struct {
		input string
	}{
		"string":                   {input: "a: !!int abc\n"},
		"quoted fraction":          {input: "a: !!int \"1.5\"\n"},
		"quoted string past int64": {input: "a: !!int \"-99999999999999999999\"\n"},
		"fraction":                 {input: "a: !!int 1.5\n"},
		"past uint64":              {input: "a: !!int 99999999999999999999\n"},
		"null":                     {input: "a: !!int null\n"},
		"empty value":              {input: "a: !!int\n"},
		"boolean":                  {input: "a: !!int true\n"},
		"string into an interface": {input: "d: !!int abc\n"},
	}

	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var o struct {
				D any
				A int64
			}

			var typeErr *up.TypeError

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.input), &o), &typeErr)
			assert.Equal(t, reflect.TypeFor[int](), typeErr.DstType)
		})
	}
}

func TestUnmarshalFloatAndTimestampTag(t *testing.T) {
	t.Parallel()

	// A value under !!float or !!timestamp that converts keeps its value.
	var kept struct {
		A any
		B any
		C any
		D any
		E any
		F any
		G any
		H any
	}

	src := "a: !!float 1e400\nb: !!float 0x10\nc: !!float \"1.5\"\nd: !!timestamp 2001-12-14\n" +
		"e: !!float \"0x10\"\nf: !!float \"1_000\"\ng: !!float \".inf\"\nh: !!float \".nan\"\n"
	require.NoError(t, yaml.Unmarshal([]byte(src), &kept))

	inf, ok := kept.A.(float64)
	require.True(t, ok)
	assert.True(t, math.IsInf(inf, 1))
	assert.InDelta(t, 16.0, kept.B, 0)
	assert.InDelta(t, 1.5, kept.C, 0)
	assert.Equal(t, time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC), kept.D)

	e, ok := kept.E.(float64)
	require.True(t, ok)
	assert.InDelta(t, 16.0, e, 0)

	f, ok := kept.F.(float64)
	require.True(t, ok)
	assert.InDelta(t, 1000.0, f, 0)

	g, ok := kept.G.(float64)
	require.True(t, ok)
	assert.True(t, math.IsInf(g, 1))

	h, ok := kept.H.(float64)
	require.True(t, ok)
	assert.True(t, math.IsNaN(h))

	// A value under !!float or !!timestamp that does not convert fails,
	// and so does text that is not a time in a time.Time.
	tcs := map[string]struct {
		input string
		want  reflect.Type
	}{
		"float string":       {input: "p: !!float abc\nq: 1\n", want: reflect.TypeFor[float64]()},
		"float sequence":     {input: "p: !!float &k [1]\n# c\nq: 1\n", want: reflect.TypeFor[float64]()},
		"float null":         {input: "p: !!float ~\n", want: reflect.TypeFor[float64]()},
		"float empty value":  {input: "p: !!float\n", want: reflect.TypeFor[float64]()},
		"float empty string": {input: "p: !!float \"\"\n", want: reflect.TypeFor[float64]()},
		"float boolean":      {input: "p: !!float true\n", want: reflect.TypeFor[float64]()},
		"timestamp string":   {input: "p: !!timestamp abc\nq: 1\n", want: reflect.TypeFor[time.Time]()},
		"timestamp mapping": {
			input: "p: !!timestamp &k {a: 1}\n# c\nq: 1\n",
			want:  reflect.TypeFor[time.Time](),
		},
		"timestamp null":         {input: "p: !!timestamp ~\n", want: reflect.TypeFor[time.Time]()},
		"timestamp empty value":  {input: "p: !!timestamp\n", want: reflect.TypeFor[time.Time]()},
		"timestamp empty string": {input: "p: !!timestamp \"\"\n", want: reflect.TypeFor[time.Time]()},
		"timestamp integer":      {input: "p: !!timestamp 5\n", want: reflect.TypeFor[time.Time]()},
		"timestamp zone without a colon": {
			input: "p: !!timestamp 2001-12-14T21:59:43+0500\n",
			want:  reflect.TypeFor[time.Time](),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v any

			var typeErr *up.TypeError

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.input), &v), &typeErr)
			assert.Equal(t, tc.want, typeErr.DstType)
		})
	}

	t.Run("text into time.Time", func(t *testing.T) {
		t.Parallel()

		var v struct{ P time.Time }

		var typeErr *up.TypeError

		require.ErrorAs(t, yaml.Unmarshal([]byte("p: abc\n"), &v), &typeErr)
		assert.Equal(t, reflect.TypeFor[time.Time](), typeErr.DstType)
	})
}

func TestUnmarshalBinaryTagWithoutContent(t *testing.T) {
	t.Parallel()

	// A null that the document leaves out under !!binary reads as empty
	// bytes, the value of the empty base64 text, as it reads as "" under
	// !!str. So the empty content of the tag reads the same in block and
	// in flow context.
	tcs := map[string]struct {
		input string
		want  any
	}{
		"block mapping value": {
			input: "a: !!binary\nb: 1\n",
			want:  map[string]any{"a": []byte{}, "b": uint64(1)},
		},
		"flow mapping value": {
			input: "{a: !!binary , b: 1}\n",
			want:  map[string]any{"a": []byte{}, "b": uint64(1)},
		},
		"block sequence item": {
			input: "- !!binary\n- 1\n",
			want:  []any{[]byte{}, uint64(1)},
		},
		"flow sequence item": {
			input: "[!!binary , 1]\n",
			want:  []any{[]byte{}, uint64(1)},
		},
		"alias of an anchored tag": {
			input: "a: &x !!binary\nb: *x\n",
			want:  map[string]any{"a": []byte{}, "b": []byte{}},
		},
		"verbatim tag": {
			input: "a: !<tag:yaml.org,2002:binary>\n",
			want:  map[string]any{"a": []byte{}},
		},
		"tag over an alias of a null": {
			input: "x: &x\na: !!binary *x\n",
			want:  map[string]any{"a": []byte{}, "x": nil},
		},
		"tag over an alias of a written null": {
			input: "x: &x ~\na: !!binary *x\n",
			want:  map[string]any{"a": []byte{}, "x": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	// A collection under the tag still fails, and the error leaves the
	// value out.
	var got any

	require.ErrorContains(t, yaml.Unmarshal([]byte("a: !!binary [1]\n"), &got),
		"cannot unmarshal []interface {} into Go value of type []uint8")
}

func TestUnmarshalBinaryTagOverResolvedScalar(t *testing.T) {
	t.Parallel()

	// The parser types a plain scalar as a number, a boolean, or a null by
	// its text. The tag still reads that text as base64. Go-yaml refuses
	// each of these inputs.
	num, null, yes := []byte{0xd7, 0x6d, 0xf8}, []byte{0x9e, 0xe9, 0x65}, []byte{0xb6, 0xbb, 0x9e}
	hex := []byte{0xd3, 0x1d, 0x74}

	tcs := map[string]struct {
		want  any
		input string
		err   string
	}{
		"integer":             {input: "!!binary 1234\n", want: num},
		"hexadecimal integer": {input: "!!binary 0x10\n", want: hex},
		"float":               {input: "!!binary 1e10\n", want: []byte{0xd5, 0xed, 0x74}},
		"boolean":             {input: "!!binary true\n", want: yes},
		"capitalized boolean": {input: "!!binary True\n", want: []byte{0x4e, 0xbb, 0x9e}},
		"null":                {input: "!!binary null\n", want: null},
		"uppercase null":      {input: "!!binary NULL\n", want: []byte{0x35, 0x42, 0xcb}},
		"verbatim tag":        {input: "!<tag:yaml.org,2002:binary> null\n", want: null},
		"anchor after tag":    {input: "!!binary &a null\n", want: null},
		"anchor before tag":   {input: "&a !!binary 1234\n", want: num},
		"alias of the anchor": {
			input: "a: !!binary &a null\nb: *a\n",
			want:  map[string]any{"a": null, "b": null},
		},
		"key": {
			input: "!!binary null: 1\n",
			want:  map[string]any{"[158 233 101]": uint64(1)},
		},
		"flow items": {
			input: "[!!binary 1234, !!binary null, !!binary true]\n",
			want:  []any{num, null, yes},
		},
		"tag over an alias of an integer": {
			input: "x: &x 0x10\na: !!binary *x\n",
			want:  map[string]any{"x": uint64(16), "a": hex},
		},
		"tag over an alias of a local tag": {
			input: "w: &w True\nx: &x !t *w\na: !!binary *x\n",
			want:  map[string]any{"w": true, "x": true, "a": []byte{0x4e, 0xbb, 0x9e}},
		},
		"tag over an alias of a converted integer": {
			// The tag of the anchor reads 4660, whose text is base64.
			input: "x: &x !!int 0x1234\na: !!binary *x\n",
			want:  map[string]any{"x": 4660, "a": []byte{0xe3, 0xae, 0xb4}},
		},
		"tilde":            {input: "!!binary ~\n", err: "value is not base64"},
		"short integer":    {input: "!!binary 1\n", err: "value is not base64"},
		"infinity":         {input: "!!binary .inf\n", err: "value is not base64"},
		"alias of a tilde": {input: "a: !!binary &a ~\nb: *a\n", err: "value is not base64"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.input), &got)

			want, scalar := tc.want.([]byte)
			if !scalar && tc.err == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				return
			}

			var (
				data []byte
				str  string
			)

			dataErr := yaml.Unmarshal([]byte(tc.input), &data)
			strErr := yaml.Unmarshal([]byte(tc.input), &str)

			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				require.Error(t, dataErr)
				require.Error(t, strErr)

				return
			}

			require.NoError(t, err)
			require.NoError(t, dataErr)
			require.NoError(t, strErr)
			assert.Equal(t, want, got)
			assert.Equal(t, want, data)
			assert.Equal(t, string(want), str)
		})
	}

	// A map or a struct refuses a written null under the tag, as it refuses
	// any other scalar under it.
	var entries struct{ E map[string]int }

	require.ErrorContains(t, yaml.Unmarshal([]byte("e: !!binary null\n"), &entries),
		"string was used where mapping is expected")
	require.ErrorContains(t, yaml.Unmarshal([]byte("a: 1\n<<: !!binary null\n"), new(any)),
		"string was used where mapping is expected")
}

func TestUnmarshalerBytesBinaryTagOverResolvedScalar(t *testing.T) {
	t.Parallel()

	// The copy and go-yaml read the text that an unmarshaler gets for v as
	// the document reads v. Go-yaml refuses a plain number, bool, or null
	// under "!!binary", so the text writes such a scalar in double quotes.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"integer": {
			src:  "v: !!binary 1234\n",
			want: "!!binary \"1234\"",
		},
		"uppercase null": {
			src:  "v: !!binary NULL\n",
			want: "!!binary \"NULL\"",
		},
		"uppercase null in a flow mapping": {
			src:  "v: {k: !!binary NULL}\n",
			want: "{k: !!binary \"NULL\"}",
		},
		"null in a block mapping": {
			src:  "v:\n  k: !!binary null\n  b: 1\n",
			want: "k: !!binary \"null\"\nb: 1",
		},
		"bool": {
			src:  "v: !!binary true\n",
			want: "!!binary \"true\"",
		},
		"integer after an anchor": {
			src:  "v: !!binary &x 1234\n",
			want: "&x !!binary \"1234\"",
		},
		"integer key": {
			src:  "v:\n  !!binary 1234: 1\n",
			want: "!!binary \"1234\": 1",
		},
		"integer key before a tab": {
			src:  "v:\n  !!binary 1234\t: 1\n",
			want: "!!binary \"1234\" : 1",
		},
		"null explicit key": {
			src:  "v:\n  ? !!binary null\n  : 1\n",
			want: "? !!binary \"null\"\n: 1",
		},
		"integer under a verbatim tag": {
			src:  "v: !<tag:yaml.org,2002:binary> 1234\n",
			want: "!!binary \"1234\"",
		},
		"alias of a binary null": {
			src:  "x: &x !!binary null\nv: [*x]\n",
			want: "[!!binary \"null\"]",
		},
		"scalar that go-yaml takes as a string": {
			src:  "v: !!binary aGk=\n",
			want: "!!binary aGk=",
		},
		"tag without a scalar": {
			src:  "v: !!binary\n",
			want: "!!binary \"\"",
		},
		"alias of an integer": {
			src:  "x: &x 0x10\nv: !!binary *x\n",
			want: "!!binary \"0x10\"\n",
		},
		"alias of a converted integer": {
			src:  "x: &x !!int 0x1234\nv: !!binary *x\n",
			want: "!!binary \"4660\"\n",
		},
		"string alias of an integer": {
			src:  "x: &x !!binary 1234\nv: !!str *x\n",
			want: "!!str \"[215 109 248]\"\n",
		},
		"string alias of a null": {
			src:  "x: &x !!binary null\nv: !!str *x\n",
			want: "!!str \"[158 233 101]\"",
		},
		"string alias of an alias of an integer": {
			src:  "x: &x 0x10\ny: &y !!binary *x\nv: !!str *y\n",
			want: "!!str \"[211 29 116]\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := unmarshalerTextAt(t, tc.src, "v")
			assert.Equal(t, tc.want, text)

			var (
				doc   map[string]any
				got   any
				stock any
			)

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &doc))
			require.NoError(t, yaml.Unmarshal([]byte(text), &got))
			assert.Equal(t, doc["v"], got)

			require.NoError(t, up.Unmarshal([]byte(text), &stock))
			assert.Equal(t, doc["v"], stock)
		})
	}
}

func TestUnmarshalBinaryTagIntoBytes(t *testing.T) {
	t.Parallel()

	// A scalar under !!binary reads as its bytes into a byte slice too.
	// Go-yaml reads only a sequence into a slice.
	tcs := map[string]struct {
		input string
		err   string
		want  []byte
	}{
		"scalar": {
			input: "!!binary aGk=\n",
			want:  []byte("hi"),
		},
		"anchored scalar": {
			input: "&x !!binary aGk=\n",
			want:  []byte("hi"),
		},
		"empty scalar": {
			input: "!!binary ''\n",
			want:  []byte{},
		},
		"folded scalar": {
			input: "!!binary >-\n  aGVs\n  bG8=\n",
			want:  []byte("hello"),
		},
		"scalar that is not base64": {
			input: "!!binary aGk*\n",
			err:   "value is not base64",
		},
		"anchored scalar that is not base64": {
			input: "&x !!binary aGk*\n",
			err:   "value is not base64",
		},
		"sequence of integers": {
			input: "[104, 105]\n",
			want:  []byte("hi"),
		},
		"scalar without the tag": {
			input: "hi\n",
			err:   "string was used where sequence is expected",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []byte

			err := yaml.Unmarshal([]byte(tc.input), &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// The decoder refuses a mapping without a read of its entries, so the
	// entries do not count against the budget of the aliases.
	var got struct{ C []byte }

	err := yaml.UnmarshalWithOptions(
		[]byte("x: &k {p: [1, 2, 3, 4, 5, 6, 7, 8, 9]}\nc: *k\n"),
		&got,
		yaml.AliasBudget(5, 1<<20, math.MaxInt),
	)
	require.ErrorContains(t, err, "mapping was used where sequence is expected")
}

func TestUnmarshalTimestampForms(t *testing.T) {
	t.Parallel()

	east := time.FixedZone("", 5*60*60)
	west := time.FixedZone("", -5*60*60)

	// Each form of the YAML timestamp type reads as its time under
	// !!timestamp. The test compares the instant and the offset, because
	// time.Parse returns time.Local when the offset matches the zone of
	// the host.
	tcs := map[string]struct {
		want  time.Time
		input string
	}{
		"space before a one-digit zone": {
			input: "2001-12-14 21:59:43.10 -5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"zone after a space-separated time": {
			input: "2001-12-14 21:59:43.10-05:00",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"utc after a space-separated time": {
			input: "2001-12-14 21:59:43.10Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"zone of hours only": {
			input: "2001-12-14T21:59:43.10+05",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, east),
		},
		"time after t without a zone": {
			input: "2001-12-14T21:59:43",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 0, time.UTC),
		},
		"one-digit zone after t": {
			input: "2001-12-14T21:59:43.10-5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"space before a zone after t": {
			input: "2001-12-14T21:59:43.10 -5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"space before utc after t": {
			input: "2001-12-14T21:59:43.10 Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"spaces before utc": {
			input: "2001-12-14 21:59:43.10   Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"space before a full zone": {
			input: "2001-12-14 21:59:43.10 -05:00",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		// The escape of a double-quoted scalar spells the tab.
		"tab before the time": {
			input: `"2001-12-14\t21:59:43.10"`,
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"fraction point without digits": {
			input: "2001-12-14T21:59:43.",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 0, time.UTC),
		},
		"short date fields": {
			input: "2001-1-2",
			want:  time.Date(2001, 1, 2, 0, 0, 0, 0, time.UTC),
		},
		"comma before the fraction": {
			input: "2001-12-14T21:59:43,10Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"fraction past nanoseconds": {
			input: "2001-12-14T21:59:43.1234567891234Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 123456789, time.UTC),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v struct{ P any }

			require.NoError(t, yaml.Unmarshal([]byte("p: !!timestamp "+tc.input+"\n"), &v))

			got, ok := v.P.(time.Time)
			require.True(t, ok, "got %T", v.P)
			assert.True(t, tc.want.Equal(got), "got %v, want %v", got, tc.want)

			_, gotOffset := got.Zone()
			_, wantOffset := tc.want.Zone()
			assert.Equal(t, wantOffset, gotOffset)
		})
	}

	// A date that does not exist still fails.
	var v struct{ P any }

	var typeErr *up.TypeError

	require.ErrorAs(t, yaml.Unmarshal([]byte("p: !!timestamp 2001-02-30\n"), &v), &typeErr)
	assert.Equal(t, reflect.TypeFor[time.Time](), typeErr.DstType)
}

func TestUnmarshalScalarTagOnCollection(t *testing.T) {
	t.Parallel()

	mapping := reflect.TypeFor[map[string]any]()
	sequence := reflect.TypeFor[[]any]()

	// A mapping or a sequence under !!str or !!null fails, under an anchor
	// or through an alias too.
	tcs := map[string]struct {
		dst   reflect.Type
		src   reflect.Type
		input string
	}{
		"str on a flow mapping":   {input: "!!str &x {a: 1}\n", dst: reflect.TypeFor[string](), src: mapping},
		"str on a block sequence": {input: "!!str &x\n- 1\n", dst: reflect.TypeFor[string](), src: sequence},
		"str on a block mapping":  {input: "!!str &x\na: 1\n", dst: reflect.TypeFor[string](), src: mapping},
		"str on a nested block mapping": {
			input: "p: !!str &x\n  a: 1\n",
			dst:   reflect.TypeFor[string](),
			src:   mapping,
		},
		"str on a flow sequence":         {input: "p: !!str [1]\n", dst: reflect.TypeFor[string](), src: sequence},
		"null on a flow sequence":        {input: "!!null &x [1]\n", dst: nil, src: sequence},
		"null on a nested flow sequence": {input: "p: !!null &x [1]\n", dst: nil, src: sequence},
		"str on an alias of a sequence": {
			input: "a: &k [1]\np: !!str *k\n",
			dst:   reflect.TypeFor[string](),
			src:   sequence,
		},
		"null on an alias of a sequence": {input: "a: &k [1]\np: !!null *k\n", dst: nil, src: sequence},
		"null on an alias of a tagged alias": {
			input: "a: &k [1]\nb: &j !t *k\np: !!null *j\n",
			dst:   nil,
			src:   sequence,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v any

			var typeErr *up.TypeError

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.input), &v), &typeErr)
			assert.Equal(t, tc.dst, typeErr.DstType)
			assert.Equal(t, tc.src, typeErr.SrcType)
		})
	}

	// The check reads the nodes under the tag, so !!str reads the bytes of
	// a !!binary scalar. A merge key reads a mapping through every tag. An
	// alias inside its own anchor reads as null.
	kept := map[string]struct {
		want  any
		input string
	}{
		"str on an alias of binary data": {
			input: "a: &k !!binary aGk=\np: !!str *k\n",
			want:  map[string]any{"a": []byte("hi"), "p": "[104 105]"},
		},
		"merge of a mapping under str": {
			input: "a: &k {x: 1}\nb:\n  <<: !!str *k\n  y: 2\n",
			want: map[string]any{
				"a": map[string]any{"x": uint64(1)},
				"b": map[string]any{"x": uint64(1), "y": uint64(2)},
			},
		},
		"merge of a mapping under null": {
			input: "a: &k {x: 1}\nb:\n  <<: !!null *k\n  y: 2\n",
			want: map[string]any{
				"a": map[string]any{"x": uint64(1)},
				"b": map[string]any{"x": uint64(1), "y": uint64(2)},
			},
		},
		"null on an alias inside its own anchor": {
			input: "a: &k [!!null *k]\n",
			want:  map[string]any{"a": []any{nil}},
		},
		"str on an alias inside its own anchor": {
			input: "a: &k {b: !!str *k}\n",
			want:  map[string]any{"a": map[string]any{"b": ""}},
		},
	}

	for name, tc := range kept {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &v))
			assert.Equal(t, tc.want, v)
		})
	}

	t.Run("alias inside the collection that does not resolve", func(t *testing.T) {
		t.Parallel()

		// The decode of the collection fails first.
		var v any

		err := yaml.Unmarshal([]byte("A: !!str &k2 [*k1, 4]\n"), &v)
		require.ErrorContains(t, err, `could not find alias "k1"`)
	})
}

func TestUnmarshalCompactMappingKey(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a compact
	// mapping. Go-yaml reads the first key of that mapping as the key of
	// the pair, and it refuses a ":" below the key.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"above a key": {
			src:  "v:\n  ? c: d\n  b: 2\n",
			want: map[string]any{"v": map[string]any{"map[c:d]": nil, "b": uint64(2)}},
		},
		"with a value": {
			src:  "? c: d\n: e\n",
			want: map[string]any{"map[c:d]": "e"},
		},
		"of two entries": {
			src:  "? c: d\n  e: f\n: g\n",
			want: map[string]any{"map[c:d e:f]": "g"},
		},
		"below the indicator": {
			src:  "? \n  c: d\n: e\n",
			want: map[string]any{"map[c:d]": "e"},
		},
		"with a tagged key": {
			src:  "? !t a: b\n: c\n",
			want: map[string]any{"map[a:b]": "c"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalFlowCollectionKeyValue(t *testing.T) {
	t.Parallel()

	// A flow collection can be the implicit key of a pair of a block
	// mapping. Each line of the value of the pair stands right of the
	// column of the key, and the indentation indicator of a block scalar
	// counts from that column. The decoder refuses a line of the value at
	// or left of that column.
	tcs := map[string]struct {
		src  string
		want any
		err  string
	}{
		"block scalar in a sequence entry": {
			src:  "- [a]: |\n   x\n",
			want: []any{map[string]any{"[a]": "x\n"}},
		},
		"value that spans lines in a sequence entry": {
			src:  "- [a]: b\n   c\n",
			want: []any{map[string]any{"[a]": "b c"}},
		},
		"block scalar with an indentation indicator": {
			src:  "[a]: |2\n  x\n",
			want: map[string]any{"[a]": "x\n"},
		},
		"block scalar with an indentation indicator in a sequence entry": {
			src:  "- [a]: |2\n    x\n",
			want: []any{map[string]any{"[a]": "x\n"}},
		},
		"block scalar with an indentation indicator with lone carriage returns": {
			// A lone "\r" breaks a line too.
			src:  "- [a]: |2\r\r    x\r",
			want: []any{map[string]any{"[a]": "\nx\n"}},
		},
		"block scalar after a blank line with lone carriage returns": {
			src:  "[a]: |\r\r  x\r",
			want: map[string]any{"[a]": "\nx\n"},
		},
		"scalar at the column of the key with lone carriage returns": {
			src: "- [a]: b\r  c\r",
			err: "[2:3] non-map value is specified",
		},
		"block scalar left of its indentation indicator in a sequence entry": {
			src: "- [a]: |2\n   x\n",
			err: "invalid number of indent is specified in the multi-line header",
		},
		"block scalar at the column of the key in a sequence entry": {
			src: "- [a]: |\n  x\n",
			err: "non-map value is specified",
		},
		"scalar at the column of the key in a sequence entry": {
			src: "- [a]: b\n  c\n",
			err: "non-map value is specified",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalExplicitKeyMappingKey(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a block
	// mapping whose first key is an explicit key. Go-yaml groups the outer
	// "?" with the inner one, and it refuses the inner "?" as a scalar.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"mapping as an explicit key": {
			src:  "? ? a\n",
			want: map[string]any{"map[a:<nil>]": nil},
		},
		"mapping as an explicit key with a value": {
			src:  "? ? a\n: b\n",
			want: map[string]any{"map[a:<nil>]": "b"},
		},
		"mapping with a value as an explicit key": {
			src:  "? ? a\n  : b\n: c\n",
			want: map[string]any{"map[a:b]": "c"},
		},
		"mapping as an explicit key in a sequence entry": {
			src:  "- ? ? a\n",
			want: []any{map[string]any{"map[a:<nil>]": nil}},
		},
		"mapping as an explicit key in a nested mapping": {
			src:  "a:\n  ? ? b\n",
			want: map[string]any{"a": map[string]any{"map[b:<nil>]": nil}},
		},
		"mapping as an explicit key in the value of an explicit key": {
			src:  "? a\n: ? ? b\n",
			want: map[string]any{"a": map[string]any{"map[b:<nil>]": nil}},
		},
		"mapping below the indicator of an explicit key": {
			src:  "? \n  ? a\n",
			want: map[string]any{"map[a:<nil>]": nil},
		},
		"mapping below the indicator of an explicit key with a value": {
			src:  "? \n  ? a\n: b\n",
			want: map[string]any{"map[a:<nil>]": "b"},
		},
		"mapping below the indicator of an explicit key with another value": {
			src:  "? \n  ? a\n: c\n",
			want: map[string]any{"map[a:<nil>]": "c"},
		},
		"mapping of an explicit flow sequence key as an explicit key": {
			src:  "? ? [a]\n",
			want: map[string]any{"map[[a]:<nil>]": nil},
		},
		"mapping of an explicit flow sequence key as an explicit key with a value": {
			src:  "? ? [a]\n: b\n",
			want: map[string]any{"map[[a]:<nil>]": "b"},
		},
		"mapping as an explicit key above a comment line": {
			src:  "? ? a\n# c\n: b\n",
			want: map[string]any{"map[a:<nil>]": "b"},
		},
		"mapping of an explicit flow sequence key as an explicit key above a comment line": {
			src:  "? ? [a]\n# c\n: b\n",
			want: map[string]any{"map[[a]:<nil>]": "b"},
		},
		"mapping nested twice as an explicit key": {
			src:  "? ? ? a\n",
			want: map[string]any{"map[map[a:<nil>]:<nil>]": nil},
		},
		"mapping nested twice as an explicit key with a value": {
			src:  "? ? ? a\n: b\n",
			want: map[string]any{"map[map[a:<nil>]:<nil>]": "b"},
		},
		"mapping of two keys as an explicit key": {
			src:  "? ? a\n  ? b\n: c\n",
			want: map[string]any{"map[a:<nil> b:<nil>]": "c"},
		},
		"mapping with a value below the indicator of an explicit key": {
			src:  "? \n  ? a\n  : b\n: c\n",
			want: map[string]any{"map[a:b]": "c"},
		},
		"mapping of an explicit compact mapping key as an explicit key": {
			src:  "? ? a: b\n",
			want: map[string]any{"map[map[a:b]:<nil>]": nil},
		},
		"mapping of an explicit block sequence key as an explicit key": {
			src:  "? ? - a\n: b\n",
			want: map[string]any{"map[[a]:<nil>]": "b"},
		},
		"mapping of an explicit compact mapping key with a flow sequence key as an explicit key": {
			src:  "? ? [a]: b\n",
			want: map[string]any{"map[map[[a]:b]:<nil>]": nil},
		},
		"mapping of an explicit compact mapping key with a flow sequence key as an explicit key with a value": {
			src:  "? ? [a]: b\n: c\n",
			want: map[string]any{"map[map[[a]:b]:<nil>]": "c"},
		},
		"mapping of an explicit compact mapping key with a flow mapping key as an explicit key": {
			src:  "? ? {a: 1}: b\n",
			want: map[string]any{"map[map[map[a:1]:b]:<nil>]": nil},
		},
		"mapping of an explicit compact mapping key with a flow sequence key in a sequence entry": {
			src:  "- ? ? [a]: b\n  : c\n",
			want: []any{map[string]any{"map[map[[a]:b]:<nil>]": "c"}},
		},
		"mapping nested twice of a compact mapping key with a flow sequence key": {
			src:  "? ? ? [a]: b\n",
			want: map[string]any{"map[map[map[[a]:b]:<nil>]:<nil>]": nil},
		},
		"mapping of an explicit compact mapping key with a flow sequence key and a value of the inner key": {
			src:  "? ? [a]: b\n  : c\n: d\n",
			want: map[string]any{"map[map[[a]:b]:c]": "d"},
		},
		"mapping of two keys with a flow sequence key of a compact mapping": {
			src:  "? ? [a]: b\n  c: d\n: e\n",
			want: map[string]any{"map[c:d map[[a]:b]:<nil>]": "e"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalPropertiesOfExplicitKeyBelowIndicator(t *testing.T) {
	t.Parallel()

	// In a block mapping, the anchors and tags of an explicit key without
	// content can stand on lines below the "?", right of its column. They
	// hold a null key. Go-yaml reads "? !t\n  &x\nb: 1" as {null: {b: 1}},
	// and it refuses most other such texts.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"anchor below the tag of an explicit key before a key": {
			src:  "? !t\n  &x\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"tag below the anchor of an explicit key before a key": {
			src:  "? &x\n  !t\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"anchor below the tag of an explicit key before a colon": {
			src:  "? !t\n  &x\n: 1\n",
			want: map[string]any{"null": uint64(1)},
		},
		"anchor below the tag of an explicit key in a nested mapping": {
			src:  "v:\n  ? !t\n    &x\n  b: 1\n",
			want: map[string]any{"v": map[string]any{"null": nil, "b": uint64(1)}},
		},
		"anchor below the tag of an explicit key in a sequence entry": {
			src:  "- ? !t\n    &x\n  : 1\n",
			want: []any{map[string]any{"null": uint64(1)}},
		},
		"anchor below the tag of an explicit key before an explicit key": {
			src:  "? !t\n  &x\n? b\n",
			want: map[string]any{"null": nil, "b": nil},
		},
		"anchor below the tag of an explicit key above a comment line": {
			src:  "? !t\n  &x\n# c\n: 1\n",
			want: map[string]any{"null": uint64(1)},
		},
		"anchor below the tag of an explicit key above an indented comment line": {
			src:  "? !t\n  &x\n  # c\n: 1\n",
			want: map[string]any{"null": uint64(1)},
		},
		"tag below the anchor of an explicit key above a comment line": {
			src:  "? &x\n  !t\n# c\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"anchor below the indicator of an explicit key before a key": {
			src:  "? \n  &x\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"anchor below the indicator of an explicit key before a colon": {
			src:  "? \n  &x\n: 1\n",
			want: map[string]any{"null": uint64(1)},
		},
		"tag and anchor below the indicator of an explicit key": {
			src:  "? \n  !t\n  &x\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"anchor and tag below the indicator of an explicit key": {
			src:  "? \n  &x\n  !t\nb: 1\n",
			want: map[string]any{"null": nil, "b": uint64(1)},
		},
		"anchor below the sequence tag of an explicit key": {
			src:  "? !!seq\n  &x\n: c\n",
			want: map[string]any{"null": "c"},
		},
		"sequence tag below the anchor of an explicit key": {
			src:  "? &x\n  !!seq\n: c\n",
			want: map[string]any{"null": "c"},
		},
		"anchor below the ordered map tag of an explicit key": {
			src:  "? !!omap\n  &x\n: c\n",
			want: map[string]any{"null": "c"},
		},
		"anchor below the mapping tag of an explicit key": {
			src:  "? !!map\n  &x\n: c\n",
			want: map[string]any{"null": "c"},
		},
		"set tag below the anchor of an explicit key": {
			src:  "? &x\n  !!set\n: c\n",
			want: map[string]any{"null": "c"},
		},
		"anchor below the sequence tag of an explicit key and an alias": {
			src:  "v:\n  ? !!seq\n    &x\n  : c\n  d: *x\n",
			want: map[string]any{"v": map[string]any{"null": "c", "d": nil}},
		},
		"anchor below the tag of an explicit key above a document end marker": {
			src:  "? !t\n  &x\n...\n",
			want: map[string]any{"null": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalPropertiesAboveBlockExplicitKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, the tag and the anchor of an explicit key on the
	// line of the "?", or on lines below it, belong to the node below them.
	// Go-yaml refuses most of these texts, and it reads the others with the
	// tag on a null key and the node in the value of the pair. YAML refuses
	// a tag on an alias, so the decoder refuses a tag above an alias.
	tcs := map[string]struct {
		src  string
		want any
		// The start of the message of the error, when the decoder refuses the
		// text.
		err string
	}{
		"tag above a scalar": {
			src:  "? !t\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"anchor and tag above a scalar": {
			src:  "? &x !t\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"anchor and tag above a scalar without a colon": {
			src:  "? &x !t\n  a\n",
			want: map[string]any{"a": nil},
		},
		"anchor above a tag line above a scalar": {
			src:  "? &x\n  !t\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"anchor above a tag line above a scalar without a colon": {
			src:  "? &x\n  !t\n  a\n",
			want: map[string]any{"a": nil},
		},
		"tag above an anchor line above a scalar": {
			src:  "? !t\n  &x\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"comment line above a tag line above a scalar": {
			src:  "?\n  # c\n  !t\n  a\n: b\n",
			want: map[string]any{"a": "b"},
		},
		"comment line above a tag line above a scalar without a colon": {
			src:  "?\n  # c\n  !t\n  a\n",
			want: map[string]any{"a": nil},
		},
		"comment line above an anchor line and a tag line above a scalar": {
			src:  "?\n  # c\n  &x\n  !t\n  a\n: b\n",
			want: map[string]any{"a": "b"},
		},
		"tag above a comment line above a scalar": {
			src:  "? !t\n  # c\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"tag above a scalar in the value of a key": {
			src:  "x:\n  ? !t\n    a\n  : c\n",
			want: map[string]any{"x": map[string]any{"a": "c"}},
		},
		"tag above a scalar in a sequence entry": {
			src:  "- ? !t\n    a\n  : c\n",
			want: []any{map[string]any{"a": "c"}},
		},
		"secondary tag above a block sequence": {
			src:  "? !!seq\n  - a\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"anchor above a block sequence": {
			src:  "? &x\n  - a\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"anchor above a compact mapping without a colon": {
			src:  "? &x\n  a: b\n",
			want: map[string]any{"map[a:b]": nil},
		},
		"anchor and tag above a compact mapping without a colon": {
			src:  "? &x !t\n  a: b\n",
			want: map[string]any{"map[a:b]": nil},
		},
		"tag above a scalar that spans lines": {
			src:  "? !t\n  a\n  b\n: c\n",
			want: map[string]any{"a b": "c"},
		},
		"tag above a scalar without a colon": {
			src:  "? !t\n  a\n",
			want: map[string]any{"a": nil},
		},
		"tag above an integer without a colon": {
			src:  "? !t\n  1\n",
			want: map[string]any{"1": nil},
		},
		"tag and anchor above a scalar without a colon": {
			src:  "? !t &x\n  a\n",
			want: map[string]any{"a": nil},
		},
		"string tag above a scalar without a colon": {
			src:  "? !!str\n  a\n",
			want: map[string]any{"a": nil},
		},
		"string tag and anchor above a scalar without a colon": {
			src:  "? !!str &x\n  a\n",
			want: map[string]any{"a": nil},
		},
		"string tag above a comment line above a scalar without a colon": {
			src:  "? !!str\n  # c\n  a\n",
			want: map[string]any{"a": nil},
		},
		"tag above a double-quoted scalar without a colon": {
			src:  "? !t\n  \"a\"\n",
			want: map[string]any{"a": nil},
		},
		"tag above a double-quoted scalar": {
			src:  "? !t\n  \"a\"\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"tag above a single-quoted scalar": {
			src:  "? !t\n  'a'\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"tag above an anchored scalar": {
			src:  "? !t\n  &x a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"string tag above an integer": {
			src:  "? !!str\n  1\n: c\n",
			want: map[string]any{"1": "c"},
		},
		"integer tag above an integer": {
			src:  "? !!int\n  1\n: c\n",
			want: map[string]any{"1": "c"},
		},
		"tag above a scalar with a line comment": {
			src:  "? !t\n  a # c\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"tag with a line comment above an integer": {
			src:  "? !t # m\n  1\n: v\n",
			want: map[string]any{"1": "v"},
		},
		"tag above a literal scalar without a colon": {
			src:  "? !t\n  |\n  a\n",
			want: map[string]any{"a\n": nil},
		},
		"tag above a literal scalar": {
			src:  "? !t\n  |\n   k\n: v\n",
			want: map[string]any{"k\n": "v"},
		},
		"string tag above a literal scalar": {
			src:  "? !!str\n  |\n   k\n: v\n",
			want: map[string]any{"k\n": "v"},
		},
		"tag above a block sequence without a colon": {
			src:  "? !t\n  - a\n",
			want: map[string]any{"[a]": nil},
		},
		"tag above a compact mapping without a colon": {
			src:  "? !t\n  a: b\n",
			want: map[string]any{"map[a:b]": nil},
		},
		"tag and anchor above a compact mapping without a colon": {
			src:  "? !t &x\n  a: b\n",
			want: map[string]any{"map[a:b]": nil},
		},
		"tag above an anchor line above a flow sequence without a colon": {
			src:  "? !t\n  &x\n  [a]\n",
			want: map[string]any{"[a]": nil},
		},
		"tag above an anchor line above a block sequence without a colon": {
			src:  "? !t\n  &x\n  - a\n",
			want: map[string]any{"[a]": nil},
		},
		"tag above an anchor line above a compact mapping without a colon": {
			src:  "? !t\n  &x\n  a: b\n",
			want: map[string]any{"map[a:b]": nil},
		},
		"tag above a scalar that spans lines without a colon": {
			src:  "? !t\n  a\n  b\n",
			want: map[string]any{"a b": nil},
		},
		"tag above a flow sequence": {
			src:  "? !t\n  [a]\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"tag above a flow mapping": {
			src:  "? !t\n  {a: b}\n: c\n",
			want: map[string]any{"map[a:b]": "c"},
		},
		"anchor above a flow sequence": {
			src:  "? &x\n  [a]\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"anchor above a flow sequence without a colon": {
			src:  "? &x\n  [a]\n",
			want: map[string]any{"[a]": nil},
		},
		"tag above an anchor line above a flow sequence": {
			src:  "? !t\n  &x\n  [a]\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"anchor above a tag line above a flow sequence": {
			src:  "? &x\n  !t\n  [a]\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"tag above a flow sequence without a colon": {
			src:  "? !t\n  [a]\n",
			want: map[string]any{"[a]": nil},
		},
		"tag above an anchor line above a block sequence": {
			src:  "? !t\n  &x\n  - a\n: c\n",
			want: map[string]any{"[a]": "c"},
		},
		"tag below the indicator above a scalar": {
			src:  "? \n  !t\n  a\n: c\n",
			want: map[string]any{"a": "c"},
		},
		"tag above a compact mapping with a flow sequence key": {
			src:  "? !t\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"anchor above a compact mapping with a flow sequence key": {
			src:  "? &x\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag above a compact mapping with a flow sequence key without a colon": {
			src:  "? !t\n  [a]: b\n",
			want: map[string]any{"map[[a]:b]": nil},
		},
		"tag above a compact mapping with a flow mapping key without a colon": {
			src:  "? !t\n  {a: b}: c\n",
			want: map[string]any{"map[map[a:b]:c]": nil},
		},
		"secondary map tag above a compact mapping with a flow sequence key": {
			src:  "? !!map\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag and anchor above a compact mapping with a flow sequence key": {
			src:  "? !t &x\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag above an anchor line above a compact mapping with a flow sequence key": {
			src:  "? !t\n  &x\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag below the indicator above a compact mapping with a flow sequence key": {
			src:  "? \n  !t\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"anchor below the indicator above a compact mapping with a flow sequence key": {
			src:  "? \n  &x\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag above a compact mapping with an anchored flow sequence key": {
			src:  "? !t\n  &x [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag above a comment line above a compact mapping with a flow sequence key": {
			src:  "? !t\n  # c\n  [a]: b\n: c\n",
			want: map[string]any{"map[[a]:b]": "c"},
		},
		"tag above a compact mapping with a flow sequence key in the value of a key": {
			src:  "x:\n  ? !t\n    [a]: b\n  : c\n",
			want: map[string]any{"x": map[string]any{"map[[a]:b]": "c"}},
		},
		"tag above a compact mapping with a flow sequence key in a sequence entry": {
			src:  "- ? !t\n    [a]: b\n  : c\n",
			want: []any{map[string]any{"map[[a]:b]": "c"}},
		},
		"tag above a compact mapping with a flow sequence key and a second pair": {
			src:  "? !t\n  [a]: b\n  c: d\n: e\n",
			want: map[string]any{"map[[a]:b c:d]": "e"},
		},
		"tag above an alias": {
			src: "? !t\n  *y\n",
			err: "[1:3] tag is not allowed in this context",
		},
		"tag above an alias after its anchor": {
			src: "m: &m x\n? !t\n  *m\n",
			err: "[2:3] tag is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			if tc.err != "" {
				require.Error(t, err)
				assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalPropertiesKeyBeforePair(t *testing.T) {
	t.Parallel()

	// The plain value of an implicit key of only anchors and tags ends at
	// the line break before the next key of the mapping. Go-yaml's lexer
	// folds that key into the value, so go-yaml refuses the ":" after it.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"anchor": {
			src:  "&a : a\nb: 1\n",
			want: map[string]any{"null": "a", "b": uint64(1)},
		},
		"tag": {
			src:  "!t : a\nb: 1\n",
			want: map[string]any{"null": "a", "b": uint64(1)},
		},
		"anchor and tag": {
			src:  "&a !t : a\nb: 1\n",
			want: map[string]any{"null": "a", "b": uint64(1)},
		},
		"anchor in a sequence entry": {
			src:  "- &a : a\n  b: 1\n",
			want: []any{map[string]any{"null": "a", "b": uint64(1)}},
		},
		"anchor in a nested mapping": {
			src:  "x:\n  &a : a\n  b: 1\nc: 2\n",
			want: map[string]any{"x": map[string]any{"null": "a", "b": uint64(1)}, "c": uint64(2)},
		},
		"value on two lines": {
			src:  "&a : a\n  b\nc: 1\n",
			want: map[string]any{"null": "a b", "c": uint64(1)},
		},
		// The indentation indicator of a block scalar value counts from
		// the column of the key, as YAML and the parse of a Source count
		// it.
		"block scalar with an indentation indicator": {
			src:  "!!str : |2\n   x\n",
			want: map[string]any{"": " x\n"},
		},
		"block scalar with an indentation indicator in a sequence entry": {
			src:  "- &a : |2\n     x\n  b: 1\n",
			want: []any{map[string]any{"null": " x\n", "b": uint64(1)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalEmptyKeyBeforePair(t *testing.T) {
	t.Parallel()

	// The plain value of an empty key ends at the line break before a line
	// at or left of the column of its ":". Go-yaml's lexer folds that line
	// into the value when no key stands before the ":" on its line, so
	// go-yaml refuses the ":" after it.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"empty key": {
			src:  ": b\nc: d\n",
			want: map[string]any{"null": "b", "c": "d"},
		},
		"anchor above the colon": {
			src:  "&a\n: b\nc: d\n",
			want: map[string]any{"null": "b", "c": "d"},
		},
		"in a nested mapping": {
			src:  "x:\n  : a\n  b: 1\nc: 2\n",
			want: map[string]any{"x": map[string]any{"null": "a", "b": uint64(1)}, "c": uint64(2)},
		},
		"in a sequence entry": {
			src:  "- : a\n  b: 1\n",
			want: []any{map[string]any{"null": "a", "b": uint64(1)}},
		},
		"value on two lines": {
			src:  ": a\n  b\nc: 1\n",
			want: map[string]any{"null": "a b", "c": uint64(1)},
		},
		// The indentation indicator of a block scalar value counts from
		// the column of the ":".
		"block scalar with an indentation indicator": {
			src:  ": |2\n   x\n",
			want: map[string]any{"null": " x\n"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalAliasKeyBeforePair(t *testing.T) {
	t.Parallel()

	// The plain value of an alias key of a block mapping ends at the line
	// break before the next key of the mapping. Go-yaml's lexer folds that
	// key into the value when the alias key opens its block mapping, so
	// go-yaml refuses the ":" after it.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"alias key in a sequence entry": {
			src:  "- &a x\n- *a : b\n  c: d\n",
			want: []any{"x", map[string]any{"x": "b", "c": "d"}},
		},
		"alias key in a nested mapping": {
			src: "&a k: v\nx:\n  *a : b\n  c: d\n",
			want: map[string]any{
				"k": "v",
				"x": map[string]any{"k": "b", "c": "d"},
			},
		},
		"value on two lines": {
			src:  "- &a x\n- *a : b\n    c\n  d: e\n",
			want: []any{"x", map[string]any{"x": "b c", "d": "e"}},
		},
		// The indentation indicator of a block scalar value counts from
		// the column of the key.
		"block scalar with an indentation indicator": {
			src:  "- &a x\n- *a : |2\n     y\n  c: d\n",
			want: []any{"x", map[string]any{"x": " y\n", "c": "d"}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalAliasInsideItsAnchor(t *testing.T) {
	t.Parallel()

	var text struct{ A map[string]textValue }

	require.NoError(t, yaml.Unmarshal([]byte("a: &x {k: *x}\n"), &text))
	assert.Equal(t, map[string]textValue{"k": {}}, text.A)

	type node struct{ K *node }

	var tree struct{ A *node }

	require.NoError(t, yaml.Unmarshal([]byte("a: &x {k: *x}\n"), &tree))
	require.NotNil(t, tree.A)
	assert.Nil(t, tree.A.K)

	// The formatter writes the alias as null in the text that it hands an
	// unmarshaler. Go-yaml writes the anchor again for each such alias, and
	// that text never ends.
	var raw struct{ A bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte("a: &x {k: *x, j: 1}\n"), &raw))
	assert.Equal(t, "{k: null, j: 1}", raw.A.s)
}

func TestUnmarshalMergeInsideItsAnchor(t *testing.T) {
	t.Parallel()

	// Without a resolver too, a merge of an alias inside the anchor that
	// it names fails with a MergeLoopError at the alias. Go-yaml does not
	// find the anchor there.
	docs := map[string]struct {
		src string
		col int
	}{
		"alias":    {src: "a: &a {<<: *a, x: 1}\n", col: 12},
		"sequence": {src: "a: &a {<<: [*a], x: 1}\n", col: 13},
	}

	targets := map[string]func() any{
		"any": func() any { return new(any) },
		"map": func() any { return new(map[string]map[string]int) },
	}

	for docName, doc := range docs {
		for targetName, target := range targets {
			t.Run(docName+"/"+targetName, func(t *testing.T) {
				t.Parallel()

				err := yaml.NewDecoder(strings.NewReader(doc.src)).Decode(target())

				var loop *yaml.MergeLoopError

				require.ErrorAs(t, err, &loop)
				assert.Equal(t, doc.col, loop.Alias.GetToken().Position.Column)
				assert.EqualError(t, loop, "merge key loops back to anchor a")
			})
		}
	}
}

func TestUnmarshalAnchorOnItsOwnAlias(t *testing.T) {
	t.Parallel()

	// The anchor x holds the alias *x itself under a tag. The alias *x of
	// b reads the anchor, and the alias inside reads as null in each typed
	// target. A null sets a pointer to nil, and it leaves a value that is
	// not a pointer or an interface at its start. Under a tag that reads a
	// null as another value, such as "!!str", an any value, a scalar, and
	// a pointer to a scalar read the tag of the alias. A local tag keeps
	// the null, so those targets read the alias as null too.
	const (
		tagged = "a: &x !!str *x\nb: *x\n"
		local  = "a: &x !t *x\nb: *x\n"
	)

	type pair struct{ K, J int }

	tcs := map[string]struct {
		target func() any
		want   any
		src    string
		err    string
	}{
		"local tag any": {
			src:    local,
			target: func() any { return new(map[string]any) },
			want:   map[string]any{"a": nil, "b": nil},
		},
		"local tag map": {
			src:    local,
			target: func() any { return new(map[string]map[string]int) },
			want:   map[string]map[string]int{"a": nil, "b": nil},
		},
		"local tag struct": {
			src:    local,
			target: func() any { return new(map[string]pair) },
			want:   map[string]pair{"a": {}, "b": {}},
		},
		"local tag slice": {
			src:    local,
			target: func() any { return new(map[string][]int) },
			want:   map[string][]int{"a": nil, "b": nil},
		},
		"local tag pointer to struct": {
			src:    local,
			target: func() any { return new(map[string]*pair) },
			want:   map[string]*pair{"a": nil, "b": nil},
		},
		"local tag pointer field": {
			src:    local,
			target: func() any { return new(struct{ A, B *pair }) },
			want:   struct{ A, B *pair }{},
		},
		"local tag pointer to any": {
			// A pointer to an interface other than the AST node interface
			// reads the null as nil.
			src:    local,
			target: func() any { return new(map[string]*any) },
			want:   map[string]*any{"a": nil, "b": nil},
		},
		"document pointer to a type that decodes itself": {
			// The pointer of the document reads the text of the tagged
			// null, as a pointer under a key does.
			src:    "&x !!str *x\n",
			target: func() any { return new(*bytesValue) },
			want:   &bytesValue{s: "!!str \"\""},
		},
		"tagged any": {
			src:    tagged,
			target: func() any { return new(map[string]any) },
			want:   map[string]any{"a": "", "b": ""},
		},
		"tagged map": {
			src:    tagged,
			target: func() any { return new(map[string]map[string]int) },
			want:   map[string]map[string]int{"a": nil, "b": nil},
		},
		"tagged struct": {
			src:    tagged,
			target: func() any { return new(map[string]pair) },
			want:   map[string]pair{"a": {}, "b": {}},
		},
		"tagged slice": {
			src:    tagged,
			target: func() any { return new(map[string][]int) },
			want:   map[string][]int{"a": nil, "b": nil},
		},
		"tagged pointer to struct": {
			src:    tagged,
			target: func() any { return new(map[string]*pair) },
			want:   map[string]*pair{"a": nil, "b": nil},
		},
		"tagged array": {
			src:    tagged,
			target: func() any { return new(map[string][2]int) },
			want:   map[string][2]int{"a": {}, "b": {}},
		},
		"tagged string": {
			src:    tagged,
			target: func() any { return new(map[string]string) },
			want:   map[string]string{"a": "", "b": ""},
		},
		"tagged pointer to string": {
			src:    tagged,
			target: func() any { return new(map[string]*string) },
			want:   map[string]*string{"a": new(string), "b": new(string)},
		},
		"tagged integer": {
			src:    tagged,
			target: func() any { return new(map[string]int) },
			err:    "cannot unmarshal string into Go value of type int",
		},
		"tagged pointer to integer": {
			src:    tagged,
			target: func() any { return new(map[string]*int) },
			err:    "cannot unmarshal string into Go value of type int",
		},
		"local tag integer": {
			src:    local,
			target: func() any { return new(map[string]int) },
			want:   map[string]int{"a": 0, "b": 0},
		},
		"local tag unsigned integer": {
			src:    local,
			target: func() any { return new(map[string]uint8) },
			want:   map[string]uint8{"a": 0, "b": 0},
		},
		"local tag string": {
			src:    local,
			target: func() any { return new(map[string]string) },
			want:   map[string]string{"a": "", "b": ""},
		},
		"local tag pointer to integer": {
			src:    local,
			target: func() any { return new(map[string]*int) },
			want:   map[string]*int{"a": nil, "b": nil},
		},
		"local tag pointer to string": {
			src:    local,
			target: func() any { return new(map[string]*string) },
			want:   map[string]*string{"a": nil, "b": nil},
		},
		"local tag pointer to bool": {
			src:    local,
			target: func() any { return new(map[string]*bool) },
			want:   map[string]*bool{"a": nil, "b": nil},
		},
		"local tag pointer to float": {
			src:    local,
			target: func() any { return new(map[string]*float64) },
			want:   map[string]*float64{"a": nil, "b": nil},
		},
		"converting tag over a local tag pointer to string": {
			// The "!!str" tag of b still applies to the alias inside a,
			// though the local tag of a comes after it on the walk.
			src:    "a: &x !t *x\nb: !!str *x\n",
			target: func() any { return new(map[string]*string) },
			want:   map[string]*string{"a": nil, "b": new(string)},
		},
		"null tag pointer to integer": {
			src:    "a: &x !!null *x\nb: *x\n",
			target: func() any { return new(map[string]*int) },
			want:   map[string]*int{"a": nil, "b": nil},
		},
		"local tag time": {
			src:    local,
			target: func() any { return new(map[string]time.Time) },
			want:   map[string]time.Time{"a": {}, "b": {}},
		},
		"local tag duration": {
			src:    local,
			target: func() any { return new(map[string]time.Duration) },
			want:   map[string]time.Duration{"a": 0, "b": 0},
		},
		"local tag pointer to time": {
			src:    local,
			target: func() any { return new(map[string]*time.Time) },
			want:   map[string]*time.Time{"a": nil, "b": nil},
		},
		"local tag pointer to duration": {
			src:    local,
			target: func() any { return new(map[string]*time.Duration) },
			want:   map[string]*time.Duration{"a": nil, "b": nil},
		},
		"tagged time": {
			// A time is a struct, so it reads the alias as null under
			// "!!str", as a struct does.
			src:    tagged,
			target: func() any { return new(map[string]time.Time) },
			want:   map[string]time.Time{"a": {}, "b": {}},
		},
		"tagged pointer to time": {
			src:    tagged,
			target: func() any { return new(map[string]*time.Time) },
			want:   map[string]*time.Time{"a": nil, "b": nil},
		},
		"tagged duration": {
			// A duration is an integer, so it reads the tag of the alias,
			// as an integer does.
			src:    tagged,
			target: func() any { return new(map[string]time.Duration) },
			err:    `time: invalid duration ""`,
		},
		"local tag pointer to a type that decodes itself": {
			// The type reads the text of the null without the local tag,
			// because the decoder reads the alias as if the tag were not
			// there. Go-yaml reads "!t null" as the string "null".
			src:    local,
			target: func() any { return new(map[string]*bytesValue) },
			want:   map[string]*bytesValue{"a": {s: "null"}, "b": {s: "null"}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.target()
			err := yaml.Unmarshal([]byte(tc.src), got)

			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, reflect.ValueOf(got).Elem().Interface())
		})
	}

	// A custom unmarshaler of a time type reads the text of the null
	// without the local tag, as a type that decodes itself does. It reads
	// the anchor once, and the alias of b takes the value that the anchor
	// read.
	t.Run("custom time", func(t *testing.T) {
		t.Parallel()

		var texts []string

		opt := yaml.CustomUnmarshaler[time.Time](func(dst *time.Time, b []byte) error {
			texts = append(texts, string(b))
			*dst = time.Unix(1, 0).UTC()

			return nil
		})

		var times map[string]time.Time

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(local), &times, opt))
		assert.Equal(t, []string{"null"}, texts)
		assert.Equal(t, map[string]time.Time{"a": time.Unix(1, 0).UTC(), "b": time.Unix(1, 0).UTC()}, times)

		texts = nil

		var pointers map[string]*time.Time

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(local), &pointers, opt))
		assert.Equal(t, []string{"null"}, texts)
		require.NotNil(t, pointers["a"])
		require.NotNil(t, pointers["b"])
		assert.Equal(t, time.Unix(1, 0).UTC(), *pointers["a"])
		assert.Equal(t, time.Unix(1, 0).UTC(), *pointers["b"])
	})

	t.Run("custom duration", func(t *testing.T) {
		t.Parallel()

		var texts []string

		opt := yaml.CustomUnmarshaler[time.Duration](func(dst *time.Duration, b []byte) error {
			texts = append(texts, string(b))
			*dst = time.Second

			return nil
		})

		var durations map[string]time.Duration

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(local), &durations, opt))
		assert.Equal(t, []string{"null"}, texts)
		assert.Equal(t, map[string]time.Duration{"a": time.Second, "b": time.Second}, durations)

		texts = nil

		var pointers map[string]*time.Duration

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(local), &pointers, opt))
		assert.Equal(t, []string{"null"}, texts)
		require.NotNil(t, pointers["a"])
		require.NotNil(t, pointers["b"])
		assert.Equal(t, time.Second, *pointers["a"])
		assert.Equal(t, time.Second, *pointers["b"])
	})

	// A target of an AST node type holds the tag over the alias that the
	// anchor holds, as it holds the node of any other anchor. A target of
	// the alias node type holds the alias under the tag.
	wantLines := map[string]int{"a": 1, "b": 1}

	t.Run("node", func(t *testing.T) {
		t.Parallel()

		var got map[string]ast.Node

		require.NoError(t, yaml.Unmarshal([]byte(local), &got))

		for key, line := range wantLines {
			require.IsType(t, &ast.TagNode{}, got[key], key)
			assert.Equal(t, "!t *x", got[key].String(), key)
			assert.Equal(t, line, got[key].GetToken().Position.Line, key)
		}
	})

	t.Run("pointer to alias", func(t *testing.T) {
		t.Parallel()

		var got map[string]*ast.AliasNode

		require.NoError(t, yaml.Unmarshal([]byte(local), &got))

		for key, line := range wantLines {
			require.NotNil(t, got[key], key)
			assert.Equal(t, "*x", got[key].String(), key)
			assert.Equal(t, line, got[key].GetToken().Position.Line, key)
		}
	})

	t.Run("pointer to node", func(t *testing.T) {
		t.Parallel()

		var got map[string]*ast.Node

		require.NoError(t, yaml.Unmarshal([]byte(local), &got))

		for key, line := range wantLines {
			require.NotNil(t, got[key], key)
			require.IsType(t, &ast.TagNode{}, *got[key], key)
			assert.Equal(t, "!t *x", (*got[key]).String(), key)
			assert.Equal(t, line, (*got[key]).GetToken().Position.Line, key)
		}
	})

	t.Run("node of an alias to a tagged alias", func(t *testing.T) {
		t.Parallel()

		var got map[string]ast.Node

		require.NoError(t, yaml.Unmarshal([]byte("c: &c {k: 1}\nb: &b !t *c\na: &a !t *b\n"), &got))
		assert.Equal(t, "!t *b", got["a"].String())
		assert.Equal(t, "!t *c", got["b"].String())
	})

	// A merge of the alias reads the anchor, and the alias inside closes
	// the loop. So does a merge of an alias whose anchor holds a tagged
	// alias of a sequence with the loop.
	merges := map[string]struct {
		src  string
		name string
		col  int
	}{
		"alias":             {src: "a: &x !t *x\nb: {<<: *x}\n", col: 10, name: "x"},
		"sequence":          {src: "a: &x !t *x\nb: {<<: [*x]}\n", col: 10, name: "x"},
		"alias of sequence": {src: "c: &c [*c]\nb: &b !t *c\nd: {<<: *b}\n", col: 8, name: "c"},
	}

	for name, tc := range merges {
		t.Run("merge "+name, func(t *testing.T) {
			t.Parallel()

			var loop *yaml.MergeLoopError

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.src), new(map[string]any)), &loop)
			assert.Equal(t, tc.col, loop.Alias.GetToken().Position.Column)
			assert.EqualError(t, loop, "merge key loops back to anchor "+tc.name)
		})
	}

	// A merge of an alias whose anchor holds a tagged alias of a sequence
	// reads the entries inside both anchors, as a merge of the inner alias
	// does.
	t.Run("merge alias of sequence without a loop", func(t *testing.T) {
		t.Parallel()

		for _, src := range []string{
			"c: &c [{k: *c}]\nb: &b !t *c\nd: {<<: *b}\n",
			"c: &c [{k: *c}]\nd: {<<: *c}\n",
		} {
			var got map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(src), &got), src)
			assert.Equal(t, map[string]any{"k": nil}, got["d"], src)
		}
	})
}

func TestUnmarshalContextEnds(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var v struct{ D [][][][]string }

	err := yaml.UnmarshalContext(ctx, []byte(aliasBomb(4)), &v)
	require.ErrorIs(t, err, context.Canceled)

	// A decoder that a context stopped decodes again under a live one.
	dec := yaml.NewDecoder(bytes.NewReader(nil))
	body := parseBody(t, strings.Repeat("- x\n", 1000))

	var stopped, live any

	require.ErrorIs(t, dec.DecodeFromNodeContext(ctx, body, &stopped), context.Canceled)
	require.NoError(t, dec.DecodeFromNodeContext(t.Context(), body, &live))
}

func TestAliasBudget(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		decode func() error
		err    error
		// Line is the line of the alias of the *AliasBudgetError, or 0.
		line int
		// Col is the column of that alias, or 0 to leave it unchecked.
		col   int
		depth bool
	}{
		"nodes past the budget": {
			decode: func() error {
				var v struct{ D [][][][]string }

				return yaml.UnmarshalWithOptions([]byte(aliasBomb(4)), &v, yaml.AliasBudget(10_000, 1<<20, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"nodes inside the budget": {
			decode: func() error {
				var v struct{ C [][][]string }

				err := yaml.UnmarshalWithOptions([]byte(aliasBomb(3)), &v, yaml.AliasBudget(10_000, 1<<20, math.MaxInt))
				if err == nil && len(v.C) != 9 {
					return fmt.Errorf("got %d elements", len(v.C))
				}

				return err
			},
		},
		"merges of an anchor before a tag on a block mapping": {
			decode: func() error {
				var v map[string]map[string]int

				return yaml.UnmarshalWithOptions(
					[]byte(anchorMerges("&k !t", false, "*k")),
					&v,
					yaml.AliasBudget(50, 1<<20, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"merges of an anchor before a tag on a flow mapping": {
			decode: func() error {
				var v map[string]map[string]int

				return yaml.UnmarshalWithOptions(
					[]byte(anchorMerges("&k !t", true, "*k")),
					&v,
					yaml.AliasBudget(50, 1<<20, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"merges of an anchor before a map tag": {
			decode: func() error {
				var v map[string]map[string]int

				return yaml.UnmarshalWithOptions(
					[]byte(anchorMerges("&k !!map", false, "*k")),
					&v,
					yaml.AliasBudget(50, 1<<20, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"merge sequences of an anchor before a tag": {
			decode: func() error {
				var v map[string]map[string]int

				return yaml.UnmarshalWithOptions(
					[]byte(anchorMerges("&k !t", false, "[*k]")),
					&v,
					yaml.AliasBudget(50, 1<<20, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"merges of an anchor before a tag inside the budget": {
			decode: func() error {
				var v map[string]map[string]int

				err := yaml.UnmarshalWithOptions(
					[]byte(anchorMerges("&k !t", false, "*k")),
					&v,
					yaml.AliasBudget(1000, 1<<20, math.MaxInt),
				)
				if err == nil && len(v) != 21 {
					return fmt.Errorf("got %d entries", len(v))
				}

				return err
			},
		},
		"text past the budget": {
			decode: func() error {
				var v struct{ D bytesValue }

				return yaml.UnmarshalWithOptions([]byte(aliasBomb(4)), &v, yaml.AliasBudget(1<<30, 1000, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"text of an UnmarshalText past the budget": {
			decode: func() error {
				var v struct{ D textValue }

				return yaml.UnmarshalWithOptions([]byte(aliasBomb(4)), &v, yaml.AliasBudget(1<<30, 1000, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"alias keys of a bytes unmarshaler past the budget": {
			decode: func() error {
				var v struct{ L []map[bytesValue]int }

				return yaml.UnmarshalWithOptions([]byte(aliasKeys()), &v, yaml.AliasBudget(100, 1<<20, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"alias keys of a node unmarshaler past the budget": {
			decode: func() error {
				var v struct{ L []map[nodeValue]int }

				return yaml.UnmarshalWithOptions([]byte(aliasKeys()), &v, yaml.AliasBudget(100, 1<<20, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"alias keys of a callback unmarshaler past the budget": {
			decode: func() error {
				var v struct{ L []map[anyValue]int }

				return yaml.UnmarshalWithOptions([]byte(aliasKeys()), &v, yaml.AliasBudget(100, 1<<20, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"alias keys of an UnmarshalText past the budget": {
			decode: func() error {
				var v struct{ L []map[textValue]int }

				return yaml.UnmarshalWithOptions([]byte(aliasKeys()), &v, yaml.AliasBudget(100, 1<<20, math.MaxInt))
			},
			err: yaml.ErrAliasBudget,
		},
		"text of alias keys of a bytes unmarshaler past the budget": {
			decode: func() error {
				var v struct{ L []map[bytesValue]int }

				return yaml.UnmarshalWithOptions(
					[]byte(aliasTextKeys()),
					&v,
					yaml.AliasBudget(1<<30, 10_000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
			// The budget runs out at the key of the tenth entry.
			line: 12,
			col:  4,
		},
		"text of alias keys of an UnmarshalText past the budget": {
			decode: func() error {
				var v struct{ L []map[textValue]int }

				return yaml.UnmarshalWithOptions(
					[]byte(aliasTextKeys()),
					&v,
					yaml.AliasBudget(1<<30, 10_000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
			// The budget runs out at the key of the tenth entry.
			line: 12,
			col:  4,
		},
		// A callback decodes the key as a value of its own type, which
		// reads the text of the alias as an alias value of that type does.
		"text of alias keys of a callback unmarshaler past the budget": {
			decode: func() error {
				var v struct{ L []map[bytesCallbackValue]int }

				return yaml.UnmarshalWithOptions(
					[]byte(aliasTextKeys()),
					&v,
					yaml.AliasBudget(1<<30, 10_000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"alias keys of a bytes unmarshaler inside the budget": {
			decode: func() error {
				var v struct{ L []map[bytesValue]int }

				err := yaml.UnmarshalWithOptions([]byte(aliasKeys()), &v, yaml.AliasBudget(1000, 1<<20, math.MaxInt))
				if err == nil && len(v.L) != 200 {
					return fmt.Errorf("got %d elements", len(v.L))
				}

				return err
			},
		},
		"alias values of an UnmarshalYAML past the text budget": {
			decode: func() error {
				var v struct{ L []bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte(anchorAliases(100)),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"alias values of an UnmarshalText past the text budget": {
			decode: func() error {
				var v struct{ L []textValue }

				return yaml.UnmarshalWithOptions(
					[]byte(anchorAliases(100)),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"values below an alias past the text budget": {
			decode: func() error {
				var v struct{ L []struct{ V bytesValue } }

				return yaml.UnmarshalWithOptions(
					[]byte(
						"a: &a {v: "+strings.Repeat("x", 100)+"}\nl: [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a]\n",
					),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"values of a merge past the text budget": {
			decode: func() error {
				var v struct{ L []struct{ V bytesValue } }

				return yaml.UnmarshalWithOptions(
					[]byte(mergedAnchors(100, "*b")),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"values of a merge of a sequence past the text budget": {
			decode: func() error {
				var v struct{ L []map[string]textValue }

				return yaml.UnmarshalWithOptions(
					[]byte(mergedAnchors(100, "[*b]")),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"values of a merge inside the text budget": {
			decode: func() error {
				var v struct{ L []struct{ V bytesValue } }

				err := yaml.UnmarshalWithOptions(
					[]byte(mergedAnchors(9, "*b")),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
				if err == nil && (len(v.L) != 9 || v.L[8].V.s != strings.Repeat("x", 100)) {
					return fmt.Errorf("got %d elements, the last %q", len(v.L), v.L[len(v.L)-1].V.s)
				}

				return err
			},
		},
		// The error names the outermost alias that repeats the text, whether a
		// merge or a value holds that alias.
		"merge in the content of a merge past the text budget": {
			decode: func() error {
				var v struct{ D struct{ V bytesValue } }

				return yaml.UnmarshalWithOptions(
					[]byte("a: &a {v: "+strings.Repeat("x", 100)+"}\nb: &b {<<: *a}\nd: {<<: *b}\n"),
					&v,
					yaml.AliasBudget(math.MaxInt, 50, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 3,
		},
		"anchor in the content of a merge past the text budget": {
			decode: func() error {
				var v struct{ D struct{ V bytesValue } }

				return yaml.UnmarshalWithOptions(
					[]byte("a: &a {v: &x "+strings.Repeat("x", 100)+"}\nd: {<<: *a}\n"),
					&v,
					yaml.AliasBudget(math.MaxInt, 50, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 2,
		},
		"merge below an alias past the text budget": {
			decode: func() error {
				var v struct{ D struct{ V bytesValue } }

				return yaml.UnmarshalWithOptions(
					[]byte("a: &a {v: "+strings.Repeat("x", 100)+"}\nb: &b {<<: *a}\nd: *b\n"),
					&v,
					yaml.AliasBudget(math.MaxInt, 50, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 3,
		},
		"alias values of an UnmarshalYAML inside the text budget": {
			decode: func() error {
				var v struct{ L []bytesValue }

				err := yaml.UnmarshalWithOptions(
					[]byte(anchorAliases(9)),
					&v,
					yaml.AliasBudget(1<<30, 1000, math.MaxInt),
				)
				if err == nil && (len(v.L) != 9 || v.L[8].s != strings.Repeat("x", 100)+"\n") {
					return fmt.Errorf("got %d elements, the last %q", len(v.L), v.L[len(v.L)-1].s)
				}

				return err
			},
		},
		"alias values with aliases inside at the text budget": {
			decode: func() error {
				var v struct{ L []bytesValue }

				err := yaml.UnmarshalWithOptions(
					[]byte(nestedAliases(4)),
					&v,
					yaml.AliasBudget(1<<30, 816, math.MaxInt),
				)
				if err == nil && len(v.L) != 4 {
					return fmt.Errorf("got %d elements", len(v.L))
				}

				return err
			},
		},
		"alias values with aliases inside past the text budget": {
			decode: func() error {
				var v struct{ L []bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte(nestedAliases(4)),
					&v,
					yaml.AliasBudget(1<<30, 815, math.MaxInt),
				)
			},
			err: yaml.ErrAliasBudget,
		},
		"indent of an alias deep in its line past the text budget": {
			decode: func() error {
				var v struct{ B bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte(deepAlias("- x", 5000)),
					&v,
					yaml.AliasBudget(math.MaxInt, 1<<20, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 2004,
		},
		"nested aliases at the text budget": {
			decode: func() error {
				var v struct{ D bytesValue }

				err := yaml.UnmarshalWithOptions(
					[]byte(chainedAliases()),
					&v,
					yaml.AliasBudget(math.MaxInt, 104, math.MaxInt),
				)
				if err == nil && v.D.s != "[[["+strings.Repeat("x", 100)+"]]]" {
					return fmt.Errorf("got %q", v.D.s)
				}

				return err
			},
		},
		"nested aliases past the text budget": {
			decode: func() error {
				var v struct{ D bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte(chainedAliases()),
					&v,
					yaml.AliasBudget(math.MaxInt, 103, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 4,
		},
		"alias value at the text budget": {
			decode: func() error {
				var v struct{ D bytesValue }

				err := yaml.UnmarshalWithOptions(
					[]byte("a: &a [1,2]\nd: *a\n"),
					&v,
					yaml.AliasBudget(math.MaxInt, 5, math.MaxInt),
				)
				if err == nil && v.D.s != "[1,2]" {
					return fmt.Errorf("got %q", v.D.s)
				}

				return err
			},
		},
		"alias value past the text budget": {
			decode: func() error {
				var v struct{ D bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte("a: &a [1,2]\nd: *a\n"),
					&v,
					yaml.AliasBudget(math.MaxInt, 4, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 2,
		},
		"alias elements past the text budget": {
			decode: func() error {
				var v struct{ L []bytesValue }

				return yaml.UnmarshalWithOptions(
					[]byte(yamltest.AliasedScalar(100, 20)),
					&v,
					yaml.AliasBudget(math.MaxInt, 1024, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 13,
		},
		"text past the budget with a value after it": {
			decode: func() error {
				var v struct {
					D bytesValue
					E string
				}

				return yaml.UnmarshalWithOptions(
					[]byte(aliasBomb(4)+"e: x\n"),
					&v,
					yaml.CollectErrors(),
					yaml.AliasBudget(math.MaxInt, 1000, math.MaxInt),
				)
			},
			err:  yaml.ErrAliasBudget,
			line: 4,
		},
		"alias chain past the depth bound": {
			decode: func() error {
				var v bytesValue

				return yaml.UnmarshalWithOptions(
					[]byte(yamltest.AliasChain(20)),
					&v,
					yaml.AliasBudget(math.MaxInt, math.MaxInt, 10),
				)
			},
			err:   yaml.ErrAliasBudget,
			line:  10,
			depth: true,
		},
		"alias chain inside the depth bound": {
			decode: func() error {
				var v bytesValue

				return yaml.UnmarshalWithOptions(
					[]byte(yamltest.AliasChain(8)),
					&v,
					yaml.AliasBudget(math.MaxInt, math.MaxInt, 10),
				)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode()
			if tc.err == nil {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, tc.err)

			if tc.line == 0 {
				return
			}

			var list yaml.Errors

			require.NotErrorAs(t, err, &list)

			budget, ok := errors.AsType[*yaml.AliasBudgetError](err)
			require.True(t, ok, "got %T", err)
			require.NotNil(t, budget.Alias)
			assert.Equal(t, tc.line, budget.Alias.GetToken().Position.Line)

			if tc.col != 0 {
				assert.Equal(t, tc.col, budget.Alias.GetToken().Position.Column)
			}

			assert.Equal(t, tc.depth, budget.Depth)
		})
	}
}

// TestAliasBudgetAllocations checks that the decoder does not write the
// indent of an alias in front of each line of its text before it counts
// the text against the budget. The document holds an alias of 2000 lines
// behind 200,000 spaces, so such a text takes about 400 MB. The test reads
// the allocations of the whole process, so it does not run in parallel.
//
//nolint:paralleltest // See above.
func TestAliasBudgetAllocations(t *testing.T) {
	var (
		v   struct{ B bytesValue }
		err error
	)

	src := []byte(deepAlias("- x", 200_000))

	got := yamltest.AllocatedBytes(func() {
		err = yaml.UnmarshalWithOptions(src, &v, yaml.AliasBudget(math.MaxInt, 1<<20, math.MaxInt))
	})

	assert.Less(t, got, uint64(256<<20))
	require.ErrorIs(t, err, yaml.ErrAliasBudget)

	var list yaml.Errors

	require.NotErrorAs(t, err, &list)

	budget, ok := errors.AsType[*yaml.AliasBudgetError](err)
	require.True(t, ok, "got %T", err)
	require.NotNil(t, budget.Alias)
	assert.Equal(t, 2004, budget.Alias.GetToken().Position.Line)
	assert.False(t, budget.Depth)
}

// deepAlias returns a document whose key a holds the anchor of 2000 lines
// of item, each indented by two spaces. The key k under b holds an alias
// of a after spaces spaces, on line 2004. Each line of the text of that
// alias takes the indent of the alias, so with 5000 spaces a document of
// 17017 bytes writes about 10 MB of text.
func deepAlias(item string, spaces int) string {
	return "a: &a\n" + strings.Repeat("  "+item+"\n", 2000) + "b:\n  k:\n" + strings.Repeat(" ", spaces) + "*a\n"
}

// chainedAliases returns a document whose key a holds the anchor of a
// plain scalar of 100 bytes. The key b holds the anchor of a flow sequence
// of an alias of a. The key c holds the anchor of a flow sequence of an
// alias of b. The key d holds a flow sequence of an alias of c. The text
// of the alias of c is 104 bytes, and it holds the 102 bytes of the alias
// of b.
func chainedAliases() string {
	return "a: &a " + strings.Repeat("x", 100) + "\nb: &b [*a]\nc: &c [*b]\nd: [*c]\n"
}

func TestUnmarshalWrappedTypeError(t *testing.T) {
	t.Parallel()

	reparse := yaml.CustomUnmarshaler(func(_ *customReparsed, _ []byte) error {
		var v struct{ V int }

		return yaml.Unmarshal([]byte("v: x\n"), &v)
	})

	tcs := map[string]struct {
		decode func() error
		prefix string
	}{
		"unmarshaler that wraps the error": {
			decode: func() error {
				var v struct{ W reparsed }

				return yaml.Unmarshal([]byte("w:\n  v: x\n"), &v)
			},
			prefix: "my wrapper: ",
		},
		"unmarshaler that returns the error as it is": {
			decode: func() error {
				var v struct{ W bareReparsed }

				return yaml.Unmarshal([]byte("w:\n  v: x\n"), &v)
			},
		},
		"function that returns the error as it is": {
			decode: func() error {
				var v struct{ W customReparsed }

				return yaml.UnmarshalWithOptions([]byte("w:\n  v: x\n"), &v, reparse)
			},
		},
		"field below an inline struct": {
			decode: func() error {
				var v struct {
					In struct{ W bareReparsed } `yaml:",inline"`
				}

				return yaml.Unmarshal([]byte("w:\n  v: x\n"), &v)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode()
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.prefix), err.Error())

			// The decoder does not write the name of the outer field into
			// the TypeError of the inner decode.
			var te *up.TypeError

			require.ErrorAs(t, err, &te)
			require.NotNil(t, te.StructFieldName)
			assert.Equal(t, ".V", *te.StructFieldName)
		})
	}
}

func TestUnmarshalExplicitKeyRejectionToken(t *testing.T) {
	t.Parallel()

	// The error of a block mapping sits at the "?" of its first key, and
	// the error of the key sits at the node of the key. Go-yaml puts both
	// at a token of the key when the text leaves out the ":".
	tcs := map[string]struct {
		target any
		input  string
		want   string
	}{
		"mapping":              {input: "? a\n", target: new(int), want: "?"},
		"mapping with a value": {input: "? a\n: 1\n", target: new(int), want: "?"},
		"mapping for a slice":  {input: "? [1]\n", target: new([]int), want: "?"},
		"key":                  {input: "? a\n", target: new(map[int]int), want: "a"},
		"mapping for a string": {input: "? a\n", target: new(string), want: "?"},
		"implicit key":         {input: "a: 1\n", target: new(int), want: ":"},
		"flow mapping":         {input: "{? a}\n", target: new(int), want: "{"},
		"mapping under a tag":  {input: "!!int\n? a\n", target: new(int), want: "!!int"},
		"boolean tag":          {input: "!!bool\n? a\n", target: new(bool), want: "!!bool"},
		"surplus element":      {input: "- ? a\n", target: new([0]int), want: "?"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var yamlErr up.Error

			require.ErrorAs(t, yaml.Unmarshal([]byte(tc.input), tc.target), &yamlErr)
			assert.Equal(t, tc.want, yamlErr.GetToken().Value)
		})
	}
}

func TestUnmarshalInterfaceUnmarshalerCallback(t *testing.T) {
	t.Parallel()

	// The callback returns the error of an inner unmarshaler at the node
	// of the inner value. An outer unmarshaler that returns that error
	// unchanged leaves it at that node.
	tcs := map[string]struct {
		decode func() (callbackErr, err error)
		check  func(t *testing.T, err error)
	}{
		"sentinel": {
			decode: func() (error, error) {
				var c callbackHolder[failing]

				err := yaml.Unmarshal([]byte("x: 1\n"), &c)

				return c.err, err
			},
			check: func(t *testing.T, err error) {
				t.Helper()

				assert.ErrorIs(t, err, errSentinel)
			},
		},
		"sentinel with a context": {
			decode: func() (error, error) {
				var c callbackContextHolder[failing]

				err := yaml.Unmarshal([]byte("x: 1\n"), &c)

				return c.err, err
			},
			check: func(t *testing.T, err error) {
				t.Helper()

				assert.ErrorIs(t, err, errSentinel)
			},
		},
		"bare TypeError": {
			decode: func() (error, error) {
				var c callbackHolder[bareReparsed]

				err := yaml.Unmarshal([]byte("x: {v: x}\n"), &c)

				return c.err, err
			},
			check: func(t *testing.T, err error) {
				t.Helper()

				var te *up.TypeError

				require.ErrorAs(t, err, &te)
				require.NotNil(t, te.StructFieldName)
				assert.Equal(t, ".V", *te.StructFieldName)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			callbackErr, err := tc.decode()
			require.Error(t, callbackErr)
			tc.check(t, callbackErr)

			var own *yaml.UnmarshalerError

			require.ErrorAs(t, callbackErr, &own)
			assert.Equal(t, 4, own.Node.GetToken().Position.Column)

			// The decode returns the error that the outer unmarshaler
			// returned.
			assert.Same(t, callbackErr, err)
		})
	}
}

// failingText is a text type whose UnmarshalText returns errSentinel.
type failingText struct{}

func (*failingText) UnmarshalText([]byte) error { return errSentinel }

// failingKey is a text type that returns errSentinel for the key "bad".
type failingKey string

func (k *failingKey) UnmarshalText(b []byte) error {
	if string(b) == "bad" {
		return errSentinel
	}

	*k = failingKey(b)

	return nil
}

// failingHolder decodes a struct whose field fails through the callback of
// an InterfaceUnmarshaler.
type failingHolder struct{ In failing }

func (h *failingHolder) UnmarshalYAML(unmarshal func(any) error) error {
	type plain failingHolder

	return unmarshal((*plain)(h))
}

// wrappingHolder decodes a struct whose field fails through the callback
// of an InterfaceUnmarshaler, and wraps the error of the callback.
type wrappingHolder struct{ In failing }

func (h *wrappingHolder) UnmarshalYAML(unmarshal func(any) error) error {
	type plain wrappingHolder

	err := unmarshal((*plain)(h))
	if err != nil {
		return fmt.Errorf("holder: %w", err)
	}

	return nil
}

func TestUnmarshalUnmarshalerErrorNode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		decode func() error
		cause  error
		msg    string
		line   int
		col    int
	}{
		"bytes unmarshaler": {
			decode: func() error {
				var v struct {
					X int
					B failing
				}

				return yaml.Unmarshal([]byte("x: 1\nb: 2\n"), &v)
			},
			cause: errSentinel,
			line:  2,
			col:   4,
		},
		"element": {
			decode: func() error {
				var v struct{ L []failing }

				return yaml.Unmarshal([]byte("l:\n  - 1\n"), &v)
			},
			cause: errSentinel,
			line:  2,
			col:   5,
		},
		"text unmarshaler in a map": {
			decode: func() error {
				var v struct{ M map[string]failingText }

				return yaml.Unmarshal([]byte("m:\n  k: v\n"), &v)
			},
			cause: errSentinel,
			line:  2,
			col:   6,
		},
		"duration": {
			decode: func() error {
				var v struct{ T time.Duration }

				return yaml.Unmarshal([]byte("t: soon\n"), &v)
			},
			msg:  `time: invalid duration "soon"`,
			line: 1,
			col:  4,
		},
		"map key": {
			decode: func() error {
				var v map[failingKey]int

				return yaml.Unmarshal([]byte("a: 1\nbad: 2\n"), &v)
			},
			cause: errSentinel,
			line:  2,
			col:   1,
		},
		"deepest value": {
			decode: func() error {
				var v struct{ O failingHolder }

				return yaml.Unmarshal([]byte("o:\n  in: 5\n"), &v)
			},
			cause: errSentinel,
			line:  2,
			col:   7,
		},
		"wrapped by the outer unmarshaler": {
			decode: func() error {
				var v struct{ O wrappingHolder }

				return yaml.Unmarshal([]byte("o:\n  in: 5\n"), &v)
			},
			cause: errSentinel,
			msg:   "holder: sentinel",
			line:  2,
			col:   5,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode()

			var own *yaml.UnmarshalerError

			require.ErrorAs(t, err, &own)

			if tc.cause != nil {
				require.ErrorIs(t, err, tc.cause)
			}

			if tc.msg != "" {
				require.EqualError(t, err, tc.msg)
			}

			pos := own.Node.GetToken().Position
			assert.Equal(t, []int{tc.line, tc.col}, []int{pos.Line, pos.Column})
		})
	}
}

func TestUnmarshalPointerBelowTarget(t *testing.T) {
	t.Parallel()

	type one struct{ A int }

	type two struct{ A, B int }

	var nilPtr *one

	require.NoError(t, yaml.Unmarshal([]byte("a: 1\n"), &nilPtr))
	assert.Equal(t, &one{A: 1}, nilPtr)

	var nilPtrPtr **one

	require.NoError(t, yaml.Unmarshal([]byte("a: 2\n"), &nilPtrPtr))
	require.NotNil(t, nilPtrPtr)
	assert.Equal(t, &one{A: 2}, *nilPtrPtr)

	// The decode keeps the fields of the held value that the document
	// omits.
	held := &two{B: 7}

	require.NoError(t, yaml.Unmarshal([]byte("a: 1\n"), &held))
	assert.Equal(t, &two{A: 1, B: 7}, held)

	// A null leaves a nil pointer nil, and clears one that holds a value.
	var null *one

	require.NoError(t, yaml.Unmarshal([]byte("null\n"), &null))
	assert.Nil(t, null)

	cleared := &one{A: 3}

	require.NoError(t, yaml.Unmarshal([]byte("~\n"), &cleared))
	assert.Nil(t, cleared)
}

func TestUnmarshalEndlessPointerType(t *testing.T) {
	t.Parallel()

	// The TypeError reports the Go type of the value that the document holds.
	tcs := map[string]struct {
		target any
		want   reflect.Type
		input  string
	}{
		"self": {
			target: &struct{ P selfPointer }{},
			input:  "p: 1\n",
			want:   reflect.TypeFor[uint64](),
		},
		"cycle": {
			target: &struct{ P pointerA }{},
			input:  "p: 1\n",
			want:   reflect.TypeFor[uint64](),
		},
		"string": {
			target: &struct{ P selfPointer }{},
			input:  "p: x\n",
			want:   reflect.TypeFor[string](),
		},
		"mapping": {
			target: &struct{ P selfPointer }{},
			input:  "p: {a: 1}\n",
			want:   reflect.TypeFor[map[string]any](),
		},
		"sequence": {
			target: new(selfPointer),
			input:  "[1]\n",
			want:   reflect.TypeFor[[]any](),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			done := make(chan error, 1)

			go func() {
				done <- yaml.Unmarshal([]byte(tc.input), tc.target)
			}()

			select {
			case err := <-done:
				var te *up.TypeError

				require.ErrorAs(t, err, &te)
				assert.Equal(t, tc.want, te.SrcType)

			case <-time.After(10 * time.Second):
				require.FailNow(t, "the decode did not return")
			}
		})
	}
}

func TestDecodeFromNodeAliasToNull(t *testing.T) {
	t.Parallel()

	body := parseBody(t, "a: &x null\nb: *x\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	// The decoder reads the anchor in the first decode, as a decode of a
	// node below the document needs.
	dec := yaml.NewDecoder(bytes.NewReader(nil))

	var sink any

	require.NoError(t, dec.DecodeFromNode(body, &sink))

	n := 5
	p := &n

	require.NoError(t, dec.DecodeFromNode(mapping.Values[1].Value, &p))
	assert.Nil(t, p)
}

// TestUnmarshalTextReadsTokensOnce decodes a sequence of n values into a
// type that reads text. Go-yaml's decoder reads every token of the parse
// for each such value, so the bytes that it allocates for a value grow
// with n.
//
// The test reads the allocations of the whole process, so it does not run
// in parallel.
//
//nolint:paralleltest // See above.
func TestUnmarshalTextReadsTokensOnce(t *testing.T) {
	const long, short = 2000, 200

	source := func(n int) []byte {
		return []byte("l:\n" + strings.Repeat("  - v\n", n))
	}

	longSrc, shortSrc := source(long), source(short)

	var got struct{ L []textValue }

	longBytes := yamltest.AllocatedBytes(func() {
		require.NoError(t, yaml.Unmarshal(longSrc, &got))
	})

	require.Len(t, got.L, long)
	assert.Equal(t, "v", got.L[long-1].s)

	shortBytes := yamltest.AllocatedBytes(func() {
		for range long / short {
			var v struct{ L []textValue }

			require.NoError(t, yaml.Unmarshal(shortSrc, &v))
		}
	})

	perLong := float64(longBytes) / long
	perShort := float64(shortBytes) / long
	assert.Less(t, perLong, 2*perShort,
		"a value of %d allocated %.0f bytes, a value of %d %.0f", long, perLong, short, perShort)
}

func TestUnmarshalMissingMergeAnchor(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		target any
	}{
		"map":    {target: &map[string]map[string]int{}},
		"struct": {target: &struct{ M struct{ A int } }{}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := yaml.Unmarshal([]byte("m: {<<: *nope}\n"), tc.target)

			var missing *yaml.MissingAnchorError

			require.ErrorAs(t, err, &missing)
			assert.Equal(t, 9, missing.Alias.GetToken().Position.Column)
			assert.EqualError(t, err, "cannot find anchor by alias name nope")
		})
	}
}

func TestUnmarshalNullTagOnMissingAnchor(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		target any
	}{
		"any":    {target: new(any)},
		"string": {target: &struct{ M string }{}},
		"slice":  {target: &struct{ M []int }{}},
		"struct": {target: &struct{ M struct{ A int } }{}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := yaml.Unmarshal([]byte("m: !!null *b\n"), tc.target)
			require.ErrorContains(t, err, `could not find alias "b"`)

			var missing *yaml.MissingAnchorError

			assert.NotErrorAs(t, err, &missing)
		})
	}

	// The alias reads null when an anchor above it has its name.
	var v any

	require.NoError(t, yaml.Unmarshal([]byte("a: &b 1\nm: !!null *b\n"), &v))
	assert.Equal(t, map[string]any{"a": uint64(1), "m": nil}, v)
}

func TestDecodeFromNodeAliasWithComment(t *testing.T) {
	t.Parallel()

	body := parseBody(t, "a: &x 1\nb: *x # note\n")

	var v any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, &v))
	assert.Equal(t, map[string]any{"a": uint64(1), "b": uint64(1)}, v)
}

// binder binds each alias to the last anchor of its name that starts
// before the alias, as the resolver of the paths package binds it. It
// binds each alias on a line of nulls to a null that holds the token of
// the alias.
type binder struct {
	last  map[string]ast.Node
	bound map[*ast.AliasNode]ast.Node
	nulls map[int]bool
}

func (b *binder) Visit(n ast.Node) ast.Visitor {
	switch n := n.(type) {
	case *ast.AnchorNode:
		b.last[n.Name.GetToken().Value] = n.Value

	case *ast.AliasNode:
		if b.nulls[n.Start.Position.Line] {
			b.bound[n] = ast.Null(n.Start)
		} else if node, ok := b.last[n.Value.GetToken().Value]; ok {
			b.bound[n] = node
		}
	}

	return b
}

// documentOrder returns a [yaml.ResolveAlias] option that binds the
// aliases of root as [binder] binds them, with each alias on a line of
// nulls bound to a null.
func documentOrder(root ast.Node, nulls ...int) yaml.DecodeOption {
	b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
	for _, line := range nulls {
		b.nulls[line] = true
	}

	ast.Walk(b, root)

	return yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
		node, ok := b.bound[alias]

		return node, ok
	})
}

func TestResolveAliasReusedAnchorName(t *testing.T) {
	t.Parallel()

	const src = "a: &x 1\nb: *x\nc: &x 2\nd: *x\n"

	type target struct{ D, C, B, A int }

	// Go-yaml reads the fields in the order of the struct, so B reads the
	// second anchor.
	var stock target

	require.NoError(t, up.Unmarshal([]byte(src), &stock))
	assert.Equal(t, 2, stock.B)

	body := parseBody(t, src)

	var v target

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &v))
	assert.Equal(t, target{D: 2, C: 2, B: 1, A: 1}, v)
}

func TestResolveAliasDocumentOrder(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchor on a merge value": {
			src:  "m: {<<: &x {p: 1}}\nb: *x\nc: &x 2\n",
			want: "map[b:map[p:1] c:2 m:map[p:1]]",
		},
		"alias inside a merged mapping": {
			src:  "k1: &k 1\nb: &b {v: *k}\nk2: &k 2\nm: {<<: *b}\n",
			want: "map[b:map[v:1] k1:1 k2:2 m:map[v:1]]",
		},
		"inner anchor of the outer name": {
			src:  "r1: &x0 {z1: [&x0 d, *x0]}\n",
			want: "map[r1:map[z1:[d d]]]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := parseBody(t, tc.src)

			var v any

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &v))
			assert.Equal(t, tc.want, fmt.Sprint(v))
		})
	}
}

func TestResolveAliasUnmarshalerBytesOfAliasChain(t *testing.T) {
	t.Parallel()

	// Each entry aN of a chain reads the entry before it through a tagged
	// alias. The text of an entry writes out the rest of the chain, so the
	// texts of n entries hold n*n aliases. The decoder follows each alias of
	// a text a fixed number of times, so twice the entries take about 4
	// times the calls to the resolver. The calls stand in for the time of
	// the decode. The line comment of an entry must not add a walk of the
	// rest of the chain at each alias of a text.
	chain := func(start, indent, comment string, n int) string {
		var sb strings.Builder

		sb.WriteString(start)

		for i := range n {
			fmt.Fprintf(&sb, "%sa%d: &a%d !t *a%d%s\n", indent, i+1, i+1, i, comment)
		}

		return sb.String()
	}

	entries := func() any { return &map[string]bytesValue{} }

	tcs := map[string]struct {
		target  func() any
		start   string
		indent  string
		comment string
	}{
		"end at a string": {
			start:  "a0: &a0 x\n",
			target: entries,
		},
		"end at a null": {
			start:  "a0: &a0 ~\n",
			target: entries,
		},
		"end at a mapping": {
			start:  "a0: &a0 {a: 1}\n",
			target: entries,
		},
		"end at an alias under a string tag": {
			start:  "z: &z x\na0: &a0 !!str *z\n",
			target: entries,
		},
		"end at an alias under an integer tag": {
			start:  "z: &z 1\na0: &a0 !!int *z\n",
			target: entries,
		},
		"end at an alias of its own anchor": {
			start:  "a0: &a0 !t *a0\n",
			target: entries,
		},
		"end at the anchor around each text": {
			start:  "r: &r\n  a0: &a0 !t *r\n",
			indent: "  ",
			target: func() any { return &map[string]map[string]bytesValue{} },
		},
		"end at the anchor of the text": {
			start:  "r: &r\n  a0: &a0 !t *r\n",
			indent: "  ",
			target: entries,
		},
		"end at a string with comments": {
			start:   "a0: &a0 x\n",
			comment: " # c",
			target:  entries,
		},
		"end at a block scalar with comments": {
			start:   "a0: &a0 |\n  x\n",
			comment: " # c",
			target:  entries,
		},
		"end at a block mapping with comments": {
			start:   "a0: &a0\n  k: 1\n",
			comment: " # c",
			target:  entries,
		},
		"end at an alias of its own anchor with comments": {
			start:   "a0: &a0 !t *a0\n",
			comment: " # c",
			target:  entries,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := func(n int) int {
				body := parseBody(t, chain(tc.start, tc.indent, tc.comment, n))
				b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
				ast.Walk(b, body)

				count := 0
				dec := yaml.NewDecoder(
					bytes.NewReader(nil),
					yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
						count++

						node, ok := b.bound[alias]

						return node, ok
					}),
					yaml.CommentToMap(yaml.CommentMap{}),
				)
				require.NoError(t, dec.DecodeFromNode(body, tc.target()))

				return count
			}

			small, large := calls(50), calls(100)
			t.Logf("%d calls for 50 aliases, %d calls for 100 aliases", small, large)
			assert.Less(t, large, 5*small)
		})
	}
}

func TestResolveAliasBelowDocument(t *testing.T) {
	t.Parallel()

	body := parseBody(t, "base: &b {port: 1, tags: [x]}\nsvc: {<<: *b, name: n}\nlist: [*b]\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	type svc struct {
		Name string
		Tags []string
		Port int
	}

	var s svc

	dec := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body))
	require.NoError(t, dec.DecodeFromNode(mapping.Values[1].Value, &s))
	assert.Equal(t, svc{Port: 1, Name: "n", Tags: []string{"x"}}, s)

	var l []svc

	dec = yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body))
	require.NoError(t, dec.DecodeFromNode(mapping.Values[2].Value, &l))
	assert.Equal(t, []svc{{Port: 1, Tags: []string{"x"}}}, l)

	// Without the resolver, the decoder has not read the anchor.
	err := yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(mapping.Values[2].Value, &l)
	require.ErrorContains(t, err, `could not find alias "b"`)
}

func TestUnmarshalerBytesFlowPlainKeyAboveColon(t *testing.T) {
	t.Parallel()

	// The copy of the parser reads a plain flow key above its colon, which
	// go-yaml refuses. The text of the value writes the colon right after
	// the key, so go-yaml reads it.
	var v struct{ V bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte("v: {a\n  : 1}\n"), &v))
	assert.Equal(t, "{a: 1}", strings.TrimSpace(v.V.s))

	var reread map[string]any

	require.NoError(t, up.Unmarshal([]byte(v.V.s), &reread))
	assert.Equal(t, map[string]any{"a": uint64(1)}, reread)
}

func TestUnmarshalerBytesFlowKeyCommentAboveColon(t *testing.T) {
	t.Parallel()

	// A quoted key or the node of an explicit key of a flow mapping can
	// end its line with a line comment, with the colon on a later line.
	// Go-yaml writes the line after the comment at column 0, left of the
	// block node that holds the mapping. The text of the value keeps that
	// line at the indent of the colon line. The parser refuses a line of a
	// flow collection left of the block node that holds it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"quoted key": {
			src:  "v:\n  a: {k: 1, 'j' # lc\n    : 2}\n",
			want: "a: {k: 1, 'j': # lc\n   2}",
		},
		"explicit key": {
			src:  "v:\n  a: {? j # lc\n    : 2}\n",
			want: "a: {? j # lc\n  : 2}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestResolveAliasUnmarshalerBytes(t *testing.T) {
	t.Parallel()

	const src = "a: &x 1\nb: [*x]\nc: &x 2\n"

	// Go-yaml writes out the last anchor of the name.
	var stock struct{ B bytesValue }

	require.NoError(t, up.Unmarshal([]byte(src), &stock))
	assert.Contains(t, stock.B.s, "2")

	body := parseBody(t, src)

	var v struct{ B bytesValue }

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &v))
	assert.Contains(t, v.B.s, "1")
	assert.NotContains(t, v.B.s, "2")
}

func TestResolveAliasNull(t *testing.T) {
	t.Parallel()

	// A merge key copies the entry of the alias inside the anchor, and the
	// decoder reads the copy after it has read the anchor. The resolver
	// binds that alias to a null.
	const src = "a: &x {k: *x}\nb: {<<: *x}\nc: [*x]\n"

	body := parseBody(t, src)

	var v struct {
		B struct{ K any }
		C bytesValue
	}

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body, 1)).DecodeFromNode(body, &v))
	assert.Nil(t, v.B.K)
	assert.Equal(t, "[{k: null}]", v.C.s)
}

func TestResolveAliasUnbound(t *testing.T) {
	t.Parallel()

	body := parseBody(t, "a: &x {p: 1}\nm: {<<: *y}\n")

	var v any

	err := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &v)

	var missing *yaml.MissingAnchorError

	require.ErrorAs(t, err, &missing)
	assert.Equal(t, "y", missing.Alias.Value.GetToken().Value)
}

func TestResolveAliasUnreadAnchor(t *testing.T) {
	t.Parallel()

	// The resolver binds the alias to an anchor of another parse, which
	// the decoder has not read. The alias inside that anchor reads as
	// null.
	ref := parseBody(t, "r: &r {a: *r}\n")
	refMapping, ok := ref.(*ast.MappingNode)
	require.True(t, ok)

	anchor, ok := refMapping.Values[0].Value.(*ast.AnchorNode)
	require.True(t, ok)

	resolve := yaml.ResolveAlias(func(*ast.AliasNode) (ast.Node, bool) { return anchor.Value, true })
	body := parseBody(t, "m: *r\n")
	want := map[string]any{"m": map[string]any{"a": nil}}

	var typed map[string]any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &typed))
	assert.Equal(t, want, typed)

	var untyped any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &untyped))
	assert.Equal(t, want, untyped)
}

func TestResolveAliasUnmarshalerBytesOtherParse(t *testing.T) {
	t.Parallel()

	// The resolver binds the alias to an anchor of another parse. The text
	// that an unmarshaler gets holds the value of that anchor, without the
	// space and the line breaks that end the other parse.
	tcs := map[string]struct {
		ref  string
		want string
	}{
		"flow mapping": {
			ref:  "r: &r {k: 1, j: 2}\n",
			want: "{a: {k: 1, j: 2}}",
		},
		"plain scalar": {
			ref:  "r: &r x  \n\n",
			want: "{a: x}",
		},
		"block mapping": {
			ref:  "r: &r\n  k: 1\n  j: 2\n",
			want: "{a: {k: 1, j: 2}}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ref := parseBody(t, tc.ref)
			refMapping, ok := ref.(*ast.MappingNode)
			require.True(t, ok)

			anchor, ok := refMapping.Values[0].Value.(*ast.AnchorNode)
			require.True(t, ok)

			resolve := yaml.ResolveAlias(func(*ast.AliasNode) (ast.Node, bool) { return anchor.Value, true })
			body := parseBody(t, "m: {a: *r}\n")

			var v struct{ M bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &v))
			assert.Equal(t, tc.want, strings.TrimSpace(v.M.s))
		})
	}
}

func TestUnmarshalerBytesAliasInFlow(t *testing.T) {
	t.Parallel()

	// An alias inside a flow collection writes its anchor in flow style,
	// so the text that an unmarshaler gets reads as the value of the
	// document.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping": {
			src:  "m: &m\n  k: 1\n  j: 2\nv: {a: *m}\n",
			want: "{a: {k: 1, j: 2}}",
		},
		"block sequence": {
			src:  "m: &m\n  - 1\n  - 2\nv: [*m, *m]\n",
			want: "[[1, 2], [1, 2]]",
		},
		"nested block collections": {
			src:  "m: &m\n  k:\n    - a\n    - j: ~\nv: [*m]\n",
			want: "[{k: [a, {j: ~}]}]",
		},
		"alias inside the anchor": {
			src:  "x: &x\n  - 1\nm: &m\n  k: *x\nv: [*m]\n",
			want: "[{k: [1]}]",
		},
		"anchor and tag inside the anchor": {
			src:  "m: &m\n  k: &x !!str 1\n  j: !t\n    z: 1\nv: [*m]\n",
			want: "[{k: &x !!str 1, j: !t {z: 1}}]",
		},
		"comment in the anchor": {
			src:  "m: &m\n  k: 1 # c\n  j: 2\nv: [*m]\n",
			want: "[{k: 1, j: 2}]",
		},
		"explicit key and merge key": {
			src:  "m: &m\n  ? k\n  : 1\n  <<: {j: 2}\nv: [*m]\n",
			want: "[{k: 1, <<: {j: 2}}]",
		},
		"literal": {
			src:  "m: &m |\n  a\n  b\nv: [*m]\n",
			want: `["a\nb\n"]`,
		},
		"folded in a block mapping": {
			src:  "m: &m\n  k: >-\n    a\n    b\nv: [*m]\n",
			want: `[{k: "a b"}]`,
		},
		"plain with a flow indicator": {
			src:  "m: &m a,b\nv: [*m]\n",
			want: `["a,b"]`,
		},
		"plain with a colon": {
			src:  "m: &m\n  - a:b\nv: [*m]\n",
			want: `[["a:b"]]`,
		},
		"plain on two lines": {
			src:  "m: &m\n  - a\n    b\nv: [*m]\n",
			want: `[["a b"]]`,
		},
		"quoted on two lines": {
			src:  "m: &m\n  - 'a\n    b'\nv: [*m]\n",
			want: `[["a b"]]`,
		},
		"quoted on one line": {
			src:  "m: &m\n  - 'a, b'\nv: [*m]\n",
			want: "[['a, b']]",
		},
		"empty value": {
			src:  "m: &m\n  k:\nv: [*m]\n",
			want: "[{k: null}]",
		},
		"bool, float, infinity, and nan": {
			// NaN sits in a key, because a NaN value never compares equal.
			src:  "m: &m\n  .nan: true\n  k: 1.5\n  j: -.inf\nv: [*m]\n",
			want: "[{.nan: true, k: 1.5, j: -.inf}]",
		},
		"white space other than spaces and tabs": {
			// A plain scalar keeps a no-break space and a next line in its
			// value, but not the spaces and the tabs around it.
			src:  "m: &m\n  k: x \t\n  j: \u0085x\n  i: !!str \u00a0y\u00a0\nv: [*m]\n",
			want: "[{k: x, j: \u0085x, i: !!str \u00a0y\u00a0}]",
		},
		"comment in the flow collection": {
			src:  "m: &m\n  k: 1 # c\nv: [*m, # d\n  2]\n",
			want: "[{k: 1}, # d\n  2]",
		},
		"flow mapping with a comment": {
			src:  "m: &m {k: 1, # c\n  j: 2}\nv: [*m]\n",
			want: "[{k: 1, j: 2}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets holds the whole key of each entry.
	// An alias that is a key writes its anchor in flow style on one line,
	// as an implicit key sits on one line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"alias in a flow mapping": {
			src:  "m: &m x\nv: {*m : 1}\n",
			want: "{x: 1}",
		},
		"alias in a block mapping": {
			src:  "m: &m x\nv:\n  *m : 1\n",
			want: "x: 1",
		},
		"alias before a key": {
			src:  "m: &m x\nv:\n  *m : 1 # c\n  b: 2\n",
			want: "x: 1 # c\nb: 2",
		},
		"alias to a literal": {
			src:  "m: &m |\n  text\nv:\n  *m : 1\n",
			want: "\"text\\n\": 1",
		},
		"alias with a comment after the colon": {
			src:  "m: &m x\nv:\n  *m : # c\n    1\n",
			want: "x: # c\n  1",
		},
		"alias under an explicit key": {
			src:  "m: &m x\nv:\n  ? *m\n  : 1\n",
			want: "? x\n: 1",
		},
		"alias under an explicit key after a key": {
			src:  "m: &m x\nv:\n  a: 1\n  ? *m\n  : 2\n",
			want: "a: 1\n? x\n: 2",
		},
		"alias under an explicit key before a blank line": {
			src:  "m: &m x\nv:\n  ? *m\n\n  : 1\n",
			want: "? x\n\n: 1",
		},
		"alias under an explicit key without a value": {
			src:  "m: &m x\nv:\n  ? *m\n",
			want: "? x\n: null",
		},
		"alias under an explicit key without a value before a key": {
			src:  "m: &m x\nv:\n  ? *m\n  b: 2\n",
			want: "? x\n: null\nb: 2",
		},
		"anchor": {
			src:  "m: &m x\nv:\n  &k a: 1\n",
			want: "&k a: 1",
		},
		"tag before a key": {
			src:  "m: &m x\nv:\n  !!str a: 1\n  b: 2\n",
			want: "!!str a: 1\nb: 2",
		},
		"explicit key before a key": {
			src:  "m: &m x\nv:\n  ? a\n  : 1\n  b: 2\n",
			want: "? a\n: 1\nb: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerKeyReadsAsValue(t *testing.T) {
	t.Parallel()

	// A key of a type that decodes itself reaches its unmarshaler as a
	// value of that type does, past its "?" and each anchor and through
	// each alias. The unmarshaler gets a tag together with the node under
	// it. The text of an explicit key ends with the line break before its
	// colon, so the test compares the text without the spaces around it.
	tcs := map[string]struct {
		key   string
		value string
	}{
		"anchored key": {
			key:   "m:\n  &a x: 1\n",
			value: "v: &a x\n",
		},
		"explicit key": {
			key:   "m:\n  ? x\n  : 1\n",
			value: "v: x\n",
		},
		"alias key": {
			key:   "b: &k x\nm:\n  *k : 1\n",
			value: "b: &k x\nv: *k\n",
		},
		"tag on an anchored key": {
			key:   "m:\n  !t &a x: 1\n",
			value: "v: !t &a x\n",
		},
		"anchored key that holds an alias of its anchor": {
			key:   "m:\n  ? &k {a: *k}\n  : 1\n",
			value: "v: &k {a: *k}\n",
		},
		"alias key whose anchor holds an alias of itself": {
			key:   "b: &k {a: *k}\nm:\n  ? *k\n  : 1\n",
			value: "b: &k {a: *k}\nv: *k\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			key, value := keyAndValueTexts(t, tc.key, tc.value, func(b bytesValue) string { return b.s })
			assert.Equal(t, strings.TrimSpace(value), strings.TrimSpace(key), "bytes")

			key, value = keyAndValueTexts(t, tc.key, tc.value, func(n nodeValue) string { return n.s })
			assert.Equal(t, value, key, "node")

			key, value = keyAndValueTexts(t, tc.key, tc.value, func(a anyValue) string { return a.s })
			assert.Equal(t, value, key, "callback")
		})
	}
}

func TestUnmarshalerBlockScalarKey(t *testing.T) {
	t.Parallel()

	// The text of a block scalar under a "?" keeps the indent of its
	// content below the "?", as the text of a value keeps it below its
	// key. A node unmarshaler gets the node itself, whose text keeps the
	// column of the document, so the test reads only the text of the
	// decode.
	tcs := map[string]struct {
		key   string
		value string
	}{
		"literal": {
			key:   "m:\n  ? |\n    x\n  : 1\n",
			value: "v: |\n  x\n",
		},
		"folded": {
			key:   "m:\n  ? >-\n    x\n    y\n  : 1\n",
			value: "v: >-\n  x\n  y\n",
		},
		"tagged literal": {
			key:   "m:\n  ? !t |\n    x\n  : 1\n",
			value: "v: !t |\n  x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			key, value := keyAndValueTexts(t, tc.key, tc.value, func(b bytesValue) string { return b.s })
			assert.Equal(t, value, key, "bytes")

			key, value = keyAndValueTexts(t, tc.key, tc.value, func(a anyValue) string { return a.s })
			assert.Equal(t, value, key, "callback")
		})
	}
}

func TestUnmarshalerBlockScalarKeyText(t *testing.T) {
	t.Parallel()

	// The text of a block scalar key after an anchor keeps the indent of
	// its content, as the text of the block scalar alone keeps it. So does
	// a key that reads such an anchor through an alias, and a comment
	// between the anchor or the "?" and the block scalar.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchored literal of an explicit key": {
			src:  "m:\n  ? &a |\n    x\n  : 1\n",
			want: "x\n",
		},
		"alias key of an anchored literal": {
			src:  "b: &k |\n  x\nm:\n  *k : 1\n",
			want: "x\n",
		},
		"alias key of an anchored folded scalar": {
			src:  "b: &k >-\n  x\n  y\nm:\n  *k : 1\n",
			want: "x y",
		},
		"alias key of an anchor with a line comment": {
			src:  "b: &k # c\n  |\n  x\nm:\n  *k : 1\n",
			want: "x\n",
		},
		"alias key of an anchor with a comment line": {
			src:  "b: &k\n  # c\n  |\n  x\nm:\n  *k : 1\n",
			want: "x\n",
		},
		"explicit key with a line comment": {
			src:  "m:\n  ? # c\n    |\n    x\n  : 1\n",
			want: "x\n",
		},
		"explicit key with a comment line": {
			src:  "m:\n  ?\n    # c\n    |\n    x\n  : 1\n",
			want: "x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := blockScalarText(t, tc.src, func(v textValue) string { return v.s })
			assert.Equal(t, tc.want, text, "text")

			b := blockScalarText(t, tc.src, func(v bytesValue) string { return v.s })

			var reread string

			require.NoError(t, yaml.Unmarshal([]byte(b), &reread))
			assert.Equal(t, tc.want, reread, "bytes")
		})
	}
}

// blockScalarText decodes src into a mapping m with one key of T. It
// returns the text of that key, as text reads it.
func blockScalarText[T comparable](t *testing.T, src string, text func(T) string) string {
	t.Helper()

	var got struct{ M map[T]int }

	require.NoError(t, yaml.Unmarshal([]byte(src), &got))
	require.Len(t, got.M, 1)

	for k := range got.M {
		return text(k)
	}

	return ""
}

// keyAndValueTexts decodes keySrc into a mapping m with one key of T, and
// valueSrc into a field v of T. It returns the text of each, as text reads
// it.
func keyAndValueTexts[T comparable](t *testing.T, keySrc, valueSrc string, text func(T) string) (string, string) {
	t.Helper()

	var (
		k   struct{ M map[T]int }
		key string
	)

	require.NoError(t, yaml.Unmarshal([]byte(keySrc), &k))
	require.Len(t, k.M, 1)

	for got := range k.M {
		key = text(got)
	}

	var v struct{ V T }

	require.NoError(t, yaml.Unmarshal([]byte(valueSrc), &v))

	return key, text(v.V)
}

func TestUnmarshalerKeyAnchor(t *testing.T) {
	t.Parallel()

	// The anchor of a key that decodes itself binds each later alias of
	// its name, up to the next anchor of the name.
	const src = "&a x: 1\nz: *a\n&a y: 2\n"

	var bytesKeys map[bytesValue]any

	require.NoError(t, yaml.Unmarshal([]byte(src), &bytesKeys))
	assert.Equal(t, "x", bytesKeys[bytesValue{s: "z"}])

	var anyKeys map[anyValue]any

	require.NoError(t, yaml.Unmarshal([]byte(src), &anyKeys))
	assert.Equal(t, "x", anyKeys[anyValue{s: "z"}])

	// The key takes the node of its anchor, and not the value that the
	// decoder kept for an earlier anchor of the name.
	var after map[anyValue]any

	require.NoError(t, yaml.Unmarshal([]byte("v: &a 1\n&a x: 2\nz: *a\n"), &after))
	assert.Equal(t, "x", after[anyValue{s: "z"}])

	// An anchor after a tag binds the tag, as it does for a value.
	var tagged map[bytesValue]any

	require.NoError(t, yaml.Unmarshal([]byte("!t &a x: 1\nz: *a\n&a y: 2\n"), &tagged))
	assert.Equal(t, "x", tagged[bytesValue{s: "z"}])

	// The tag binds the anchor for the read of the key, so a nested decode
	// of the callback does not keep a value for a later alias.
	var nested map[twiceValue]any

	require.NoError(t, yaml.Unmarshal([]byte("? !!map &a {b: 1}\n: 1\nz: *a\n"), &nested))
	assert.Equal(t, map[string]any{"b": uint64(1)}, nested["z"])
}

func TestUnmarshalTextExplicitKey(t *testing.T) {
	t.Parallel()

	// A type that reads text decodes the node of an explicit key.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping": {
			src:  "? x\n: 1\n",
			want: "x",
		},
		"flow mapping": {
			src:  "{? x : 1}\n",
			want: "x",
		},
		"block scalar": {
			src:  "? |\n  x\n: 1\n",
			want: "x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[textValue]int

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, map[textValue]int{{s: tc.want}: 1}, got)
		})
	}
}

func TestUnmarshalerKeyInsideItsAnchor(t *testing.T) {
	t.Parallel()

	// An alias key inside the anchor that it names reaches the unmarshaler
	// as the alias itself, and the text of the alias reads as null.
	const src = "v: &k {*k : 1}\n"

	var bytesKeys struct{ V map[bytesValue]any }

	require.NoError(t, yaml.Unmarshal([]byte(src), &bytesKeys))
	assert.Equal(t, map[bytesValue]any{{s: "null"}: uint64(1)}, bytesKeys.V)

	var nodeKeys struct{ V map[nodeValue]any }

	require.NoError(t, yaml.Unmarshal([]byte(src), &nodeKeys))
	assert.Equal(t, map[nodeValue]any{{s: "*k"}: uint64(1)}, nodeKeys.V)
}

func TestUnmarshalerBytesExplicitKeyWithoutColon(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes ": null" on the line after
	// each explicit key of a block mapping that the document writes
	// without a colon. Each next entry starts on a line of its own.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"before a key": {
			src:  "v:\n  ? a\n  b: 2\n",
			want: "? a\n: null\nb: 2",
		},
		"before a blank line": {
			src:  "v:\n  ? a\n\n  b: 2\n",
			want: "? a\n\n: null\nb: 2",
		},
		"before an explicit key": {
			src:  "v:\n  ? a\n  ? b\n",
			want: "? a\n: null\n? b\n: null",
		},
		"last key": {
			src:  "v:\n  ? a\n",
			want: "? a\n: null",
		},
		"with a comment": {
			src:  "v:\n  ? a # c\n  b: 2\n",
			want: "? a \n: null\nb: 2",
		},
		"before a comment line": {
			src:  "v:\n  ? a\n  # c\n  b: 2\n",
			want: "? a\n: null\n\nb: 2",
		},
		"literal with keep chomping": {
			src:  "v:\n  ? |+\n    a\n\n  b: 2\n",
			want: "? \"a\\n\\n\"\n: null\nb: 2",
		},
		"flow sequence": {
			src:  "v:\n  ? [a]\n  b: 2\n",
			want: "? [a]\n: null\nb: 2",
		},
		"compact mapping": {
			src:  "v:\n  ? c: d\n  b: 2\n",
			want: "? c: d\n: null\nb: 2",
		},
		"compact mapping with an alias key": {
			src:  "m: &m x\nv:\n  ? *m : 1\n  b: 2\n",
			want: "? x: 1\n: null\nb: 2",
		},
		"alias": {
			src:  "m: &m x\nv:\n  ? *m\n  b: 2\n",
			want: "? x\n: null\nb: 2",
		},
		"nested mapping": {
			src:  "v:\n  w:\n    a: 1\n    ? b\n    c: 2\n  d: 3\n",
			want: "w:\n  a: 1\n  ? b\n  : null\n  c: 2\nd: 3",
		},
		"value below a tag": {
			src:  "v:\n  ? !!str\n    a\n  b: 2\n",
			want: "? \n  !!str a\n: null\nb: 2",
		},
		"value below a tag as the last key": {
			src:  "v:\n  ? !t\n    a\n",
			want: "? \n  !t a\n: null",
		},
		"value below a tag in a nested mapping": {
			src:  "v:\n  w:\n    a: 1\n    ? !t\n      x\n    c: 2\n",
			want: "w:\n  a: 1\n  ? \n    !t x\n  : null\n  c: 2",
		},
		"value below a tag in a sequence entry": {
			src:  "v:\n  - a: 1\n    ? !t\n      x\n    b: 2\n",
			want: "- a: 1\n  ? \n    !t x\n  : null\n  b: 2",
		},
		"literal with keep chomping below a tag": {
			src:  "v:\n  ? !t\n    |+\n     a\n\n  b: 2\n",
			want: "? \n  !t \"a\\n\\n\"\n: null\nb: 2",
		},
		"block sequence below a tag": {
			src:  "v:\n  ? !t\n    - a\n    - b\n  b: 2\n",
			want: "? !t\n  - a\n  - b\n: null\nb: 2",
		},
		"value below a tag with a comment": {
			src:  "v:\n  ? !t # c\n    a\n  b: 2\n",
			want: "? \n  !t a\n: null\nb: 2",
		},
		"tag with a comment before a key": {
			src:  "v:\n  ? !t # c\n  b: 2\n",
			want: "? !t \n: null\nb: 2",
		},
		"string tag with a comment before a key": {
			src:  "v:\n  ? !!str # c\n  b: 2\n",
			want: "? !!str \n: null\nb: 2",
		},
		"tag with a comment before an explicit key": {
			src:  "v:\n  ? !t # c\n  ? b\n",
			want: "? !t \n: null\n? b\n: null",
		},
		"tag before a key": {
			src:  "v:\n  ? !t\n  b: 2\n",
			want: "? !t\n: null\nb: 2",
		},
		"anchor after a tag": {
			src:  "v:\n  ? !t &x\n  b: 2\n",
			want: "? &x null\n: null\nb: 2",
		},
		"anchor after a tag with a comment": {
			src:  "v:\n  ? !t &x # c\n  b: 2\n",
			want: "? &x null\n: null\nb: 2",
		},
		"anchor before a key": {
			src:  "v:\n  ? &x\n  b: 2\n",
			want: "? &x null\n: null\nb: 2",
		},
		"anchor with a comment before a key": {
			src:  "v:\n  ? &x # c\n  b: 2\n",
			want: "? &x null\n: null\nb: 2",
		},
		"anchor before an explicit key": {
			src:  "v:\n  ? &x\n  ? b\n",
			want: "? &x null\n: null\n? b\n: null",
		},
		"anchor after a tag before an explicit key": {
			src:  "v:\n  ? !t &x\n  ? b\n",
			want: "? &x null\n: null\n? b\n: null",
		},
		"anchor before an explicit key with a value": {
			src:  "v:\n  ? &x\n  ? b\n  : 1\n",
			want: "? &x null\n: null\n? b\n: 1",
		},
		"anchor before an explicit key in a sequence entry": {
			src:  "v:\n  - ? &x\n    ? b\n",
			want: "- ? &x null\n  : null\n  ? b\n  : null",
		},
		"double-quoted scalar before an explicit key": {
			src:  "v:\n  ? \"a\"\n  ? b\n",
			want: "? \"a\"\n: null\n? b\n: null",
		},
		"flow sequence before an explicit key": {
			src:  "v:\n  ? [a]\n  ? b\n",
			want: "? [a]\n: null\n? b\n: null",
		},
		"alias before an explicit key": {
			src:  "m: &m x\nv:\n  ? *m\n  ? b\n",
			want: "? x\n: null\n? b\n: null",
		},
		"anchor before a comment line and an explicit key": {
			src:  "v:\n  ? &x\n  # c\n  ? b\n",
			want: "? &x null\n: null\n\n? b\n: null",
		},
		"double-quoted scalar before comment lines and an explicit key": {
			src:  "v:\n  ? \"a\"\n  # c\n  # d\n  ? b\n",
			want: "? \"a\"\n: null\n\n\n? b\n: null",
		},
		"flow sequence before a comment line and an explicit key": {
			src:  "v:\n  ? [a]\n  # c\n  ? b\n",
			want: "? [a]\n: null\n\n? b\n: null",
		},
		"comment line between explicit keys in a sequence entry": {
			src:  "v:\n  - ? a\n    # c\n    ? b\n",
			want: "- ? a\n  : null\n  \n  ? b\n  : null",
		},
		"comment lines between explicit keys with a value in a sequence entry": {
			src:  "v:\n  - ? a\n    # c\n\n    # d\n    ? b\n    : 1\n",
			want: "- ? a\n  : null\n  \n\n\n  ? b\n  : 1",
		},
		"line comment between explicit keys in a sequence entry": {
			src:  "v:\n  - ? a # lc\n    ? b\n",
			want: "- ? a \n  : null\n  ? b\n  : null",
		},
		"anchor before a comment line and an explicit key in a sequence entry": {
			src:  "v:\n  - ? &x\n    # c\n    ? b\n",
			want: "- ? &x null\n  : null\n\n  ? b\n  : null",
		},
		"anchor with a line comment before an explicit key in a sequence entry": {
			src:  "v:\n  - ? &x # lc\n    ? b\n",
			want: "- ? &x null\n  : null\n  ? b\n  : null",
		},
		"comment line between explicit keys in a nested mapping": {
			src:  "v:\n  w:\n    x: 1\n    ? a\n    # c\n    ? b\n",
			want: "w:\n  x: 1\n  ? a\n  : null\n  \n  ? b\n  : null",
		},
		"line comment between explicit keys in a nested sequence entry": {
			src:  "v:\n  - - ? a # lc\n      ? b\n",
			want: "- - ? a \n    : null\n    ? b\n    : null",
		},
		"comment line before the first explicit key of a sequence entry": {
			src:  "v:\n  -\n    # c\n    ? a\n    ? b\n",
			want: "-\n\n  ? a\n  : null\n  ? b\n  : null",
		},
		"comment line between explicit keys with values in a sequence entry": {
			src:  "v:\n  - ? a\n    : 1\n    # c\n    ? b\n    : 2\n",
			want: "- ? a\n  : 1\n  \n  ? b\n  : 2",
		},
		"alias of a commented anchor with a comment line before an explicit key": {
			src:  "a: &x # c\n  a: 1\n  # d\n  ? b\nv:\n  - *x\n",
			want: "- # c\n  a: 1\n  ? b\n  : null",
		},
		"alias of an anchor with comment lines before an explicit key": {
			src:  "a: &x\n  # c\n  a: 1\n  # d\n  ? b\nv:\n  - k: *x\n",
			want: "- k:\n   # c\n   a: 1\n   ? b\n   : null",
		},
		"alias of a commented anchor with a comment line between explicit keys": {
			src:  "a: &x # c\n  ? a\n  # d\n  ? b\nv:\n  - *x\n",
			want: "- # c\n  ? a\n  : null\n  ? b\n  : null",
		},
		"comment line between explicit keys of a tagged mapping": {
			src:  "v: !!map\n  ? a\n  # c\n  ? b\n",
			want: "!!map\n  ? a\n  : null\n  \n  ? b\n  : null",
		},
		"alias below a key of an anchor with a comment line between explicit keys": {
			src:  "a: &x\n  ? a\n  # d\n  ? b\nv:\n  - k:\n      *x\n",
			want: "- k:\n      ? a\n      : null\n      \n      ? b\n      : null",
		},
		"str tag after an anchor before a key": {
			src:  "v:\n  ? &x !!str\n  b: c\n",
			want: "? &x \"\"\n: null\nb: c",
		},
		"custom tag after an anchor before a key": {
			src:  "v:\n  ? &x !t\n  b: 2\n",
			want: "? &x null\n: null\nb: 2",
		},
		"anchor below a tag before a key": {
			src:  "v:\n  ? !t\n    &x\n  b: 2\n",
			want: "? \n  &x null\n: null\nb: 2",
		},
		"tag below an anchor before a key": {
			src:  "v:\n  ? &x\n    !t\n  b: 2\n",
			want: "? \n  &x null\n: null\nb: 2",
		},
		"anchor below a tag before a colon": {
			src:  "v:\n  ? !t\n    &x\n  : 1\n",
			want: "? \n  &x null\n: 1",
		},
		"literal below a tag with a comment": {
			src:  "v:\n  ? !t # c\n    |\n     a\n  b: 2\n",
			want: "? \n  !t \"a\\n\"\n: null\nb: 2",
		},
		"nested explicit keys": {
			src:  "v:\n  w:\n    ? a\n    ? b\n",
			want: "w:\n  ? a\n  : null\n  ? b\n  : null",
		},
		"nested explicit keys with a line comment": {
			src:  "v:\n  w:\n    ? a\n    ? b # lc\n",
			want: "w:\n  ? a\n  : null\n  ? b \n  : null",
		},
		"nested explicit key with a value": {
			src:  "v:\n  w:\n    ? a\n    : 1 # lc\n",
			want: "w:\n  ? a\n  : 1",
		},
		"nested anchor before an explicit key": {
			src:  "v:\n  w:\n    ? &x\n    ? b # lc\n",
			want: "w:\n  ? &x null\n  : null\n  ? b \n  : null",
		},
		"nested explicit key before a key of the parent": {
			src:  "v:\n  w:\n    ? a\n  x: 1\n",
			want: "w:\n  ? a\n  : null\nx: 1",
		},
		"anchored nested mapping": {
			src:  "v:\n  w: &x\n    ? a\n    ? b\n",
			want: "w: &x\n  ? a\n  : null\n  ? b\n  : null",
		},
		"tagged nested mapping": {
			src:  "v:\n  w: !t\n    ? a\n    ? b\n",
			want: "w: !t\n  ? a\n  : null\n  ? b\n  : null",
		},
		"tagged nested mapping with a line comment": {
			src:  "v:\n  w: !t # c\n    ? a\n",
			want: "w: !t \n  ? a\n  : null",
		},
		"mapping below a dash": {
			src:  "v:\n  -\n    ? a\n    ? b # lc\n",
			want: "-\n  ? a\n  : null\n  ? b \n  : null",
		},
		"mapping below an explicit colon": {
			src:  "v:\n  ? x\n  :\n    ? a\n",
			want: "? x\n:\n  ? a\n  : null",
		},
		"alias of a mapping": {
			src:  "m: &m\n  ? a\n  ? b # lc\nv:\n  w: *m\n",
			want: "w:\n  ? a\n  : null\n  ? b \n  : null",
		},
		"nested explicit key on the line of a colon": {
			src:  "v:\n  ? a\n  : ? b\n",
			want: "? a\n: ? b\n  : null",
		},
		"nested explicit keys on the line of a colon": {
			src:  "v:\n  ? x\n  : ? a\n    ? b # lc\n",
			want: "? x\n: ? a\n  : null\n  ? b \n  : null",
		},
		"nested explicit keys two blanks after a colon": {
			src:  "v:\n  ? x\n  :  ? a\n     ? b\n",
			want: "? x\n:  ? a\n   : null\n   ? b\n   : null",
		},
		"nested explicit keys on the line of a dash": {
			src:  "v:\n  - ? a\n    ? b\n",
			want: "- ? a\n  : null\n  ? b\n  : null",
		},
		"nested explicit keys on the line of a key": {
			src:  "v:\n  ? ? a\n    ? b\n  : c\n",
			want: "? ? a\n  : null\n  ? b\n  : null\n: c",
		},
		"explicit key below the start of a flow sequence": {
			src:  "v: [\n  ? a : b\n  ]\n",
			want: "[\n  {? a : b\n  }]",
		},
		"explicit key below an entry of a flow sequence": {
			src:  "v: [x,\n  ? a : b\n  ]\n",
			want: "[x,\n  {? a : b\n  }]",
		},
		"flow sequence key below a key": {
			src:  "v:\n  w:\n    [a]: 1\n",
			want: "w:\n  [a]: 1",
		},
		"no node as the last key": {
			src:  "v:\n  ? \n",
			want: "? null\n: null",
		},
		"no node with a comment": {
			src:  "v:\n  ? # c\n  b: 2\n",
			want: "? null\n: null\nb: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshal_KeyIndicatorBeforeLineBreak(t *testing.T) {
	t.Parallel()

	// A "?" before a line break is the indicator of an explicit key, and
	// the node on the lines below it is the node of the key. Go-yaml reads
	// that "?" as a plain scalar. The text that an unmarshaler gets reads
	// back as the same value.
	tcs := map[string]struct {
		src string
		// The value of v.
		want any
		// The text of v that an unmarshaler gets.
		text string
	}{
		"mapping key": {
			src:  "v:\n  ?\n    a: 1\n",
			want: map[string]any{"map[a:1]": nil},
			text: "? \n  a: 1\n: null",
		},
		"mapping key with a value": {
			src:  "v:\n  ?\n    a: 1\n  : b\n",
			want: map[string]any{"map[a:1]": "b"},
			text: "? \n  a: 1\n: b",
		},
		"explicit key in the key": {
			src:  "v:\n  ?\n    ? a\n",
			want: map[string]any{"map[a:<nil>]": nil},
			text: "? \n  ? a\n  : null\n: null",
		},
		"explicit key with colons in the key": {
			src:  "v:\n  ?\n    ? a\n    :\n  :\n",
			want: map[string]any{"map[a:<nil>]": nil},
			text: "? \n  ? a\n  : null\n: null",
		},
		"comment line before an explicit key in the key": {
			src:  "v:\n  ?\n    # c\n    ? a\n",
			want: map[string]any{"map[a:<nil>]": nil},
			text: "? \n\n  ? a\n  : null\n: null",
		},
		"comment line before a mapping key": {
			src:  "v:\n  ?\n    # c\n    a: 1\n",
			want: map[string]any{"map[a:1]": nil},
			text: "? \n\n  a: 1\n: null",
		},
		"scalar key": {
			src:  "v:\n  ?\n    a\n",
			want: map[string]any{"a": nil},
			text: "? \n  a\n: null",
		},
		"block sequence key": {
			src:  "v:\n  ?\n    - a\n",
			want: map[string]any{"[a]": nil},
			text: "? \n  - a\n: null",
		},
		"mapping key in a sequence entry": {
			src:  "v:\n  - ?\n      a: 1\n",
			want: []any{map[string]any{"map[a:1]": nil}},
			text: "- ? \n    a: 1\n  : null",
		},
		"mapping key after a byte that is not UTF-8": {
			src:  "a: \"\xff\"\nv:\n  ?\n    a: 1\n",
			want: map[string]any{"map[a:1]": nil},
			text: "? \n  a: 1\n: null",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var stock any

			err := up.Unmarshal([]byte(tc.src), &stock)
			if err == nil {
				assert.NotEqual(t, map[string]any{"v": tc.want}, stock)
			}

			var v struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &v))
			assert.Equal(t, tc.want, v.V)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.text, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, tc.want, reread)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyWithoutColonCommentToMap(t *testing.T) {
	t.Parallel()

	// With CommentToMap, the text that an unmarshaler gets writes the
	// comment lines between two explicit keys after the colon line of the
	// first key. Each comment line ends its own line. The parser keeps
	// comments only with CommentToMap.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchor before a comment line and an explicit key": {
			src:  "v:\n  ? &x\n  # c\n  ? b\n",
			want: "? &x null\n: null\n# c\n? b\n: null",
		},
		"double-quoted scalar before comment lines and an explicit key": {
			src:  "v:\n  ? \"a\"\n  # c\n  # d\n  ? b\n",
			want: "? \"a\"\n: null\n# c\n# d\n? b\n: null",
		},
		"flow sequence before a comment line and an explicit key": {
			src:  "v:\n  ? [a]\n  # c\n  ? b\n",
			want: "? [a]\n: null\n# c\n? b\n: null",
		},
		"comment line between explicit keys in a sequence entry": {
			src:  "v:\n  - ? a\n    # c\n    ? b\n",
			want: "- ? a\n  : null\n  # c\n  ? b\n  : null",
		},
		"line comment between explicit keys in a sequence entry": {
			src:  "v:\n  - ? a # lc\n    ? b\n",
			want: "- ? a # lc\n  : null\n  ? b\n  : null",
		},
		"anchor with a line comment before an explicit key in a sequence entry": {
			src:  "v:\n  - ? &x # lc\n    ? b\n",
			want: "- ? &x null # lc\n  : null\n  ? b\n  : null",
		},
		"comment lines between explicit keys with a value in a sequence entry": {
			src:  "v:\n  - ? a\n    # c\n\n    # d\n    ? b\n    : 1\n",
			want: "- ? a\n  : null\n  # c\n\n  # d\n  ? b\n  : 1",
		},
		"comment line before the first explicit key of a sequence entry": {
			src:  "v:\n  -\n    # c\n    ? a\n    ? b\n",
			want: "-\n  # c\n  ? a\n  : null\n  ? b\n  : null",
		},
		"comment line between explicit keys with values in a sequence entry": {
			src:  "v:\n  - ? a\n    : 1\n    # c\n    ? b\n    : 2\n",
			want: "- ? a\n  : 1\n  # c\n  ? b\n  : 2",
		},
		"alias of a commented anchor with a comment line before an explicit key": {
			src:  "a: &x # c\n  a: 1\n  # d\n  ? b\nv:\n  - *x\n",
			want: "- # c\n  a: 1\n  # d\n  ? b\n  : null",
		},
		"alias of an anchor with comment lines before an explicit key": {
			src:  "a: &x\n  # c\n  a: 1\n  # d\n  ? b\nv:\n  - k: *x\n",
			want: "- k:\n   # c\n   a: 1\n   # d\n   ? b\n   : null",
		},
		"alias of a commented anchor with a comment line between explicit keys": {
			src:  "a: &x # c\n  ? a\n  # d\n  ? b\nv:\n  - *x\n",
			want: "- # c\n  ? a\n  : null\n  # d\n  ? b\n  : null",
		},
		"line comment before an explicit key in a flow mapping": {
			src:  "v:\n  - {a: 1, # c\n    ? b}\n",
			want: "- {a: 1, # c\n  ? b: null}",
		},
		"comment line between explicit keys of a tagged mapping": {
			src:  "v: !!map\n  ? a\n  # c\n  ? b\n",
			want: "!!map\n  ? a\n  : null\n  # c\n  ? b\n  : null",
		},
		"alias below a key of an anchor with a comment line between explicit keys": {
			src:  "a: &x\n  ? a\n  # d\n  ? b\nv:\n  - k:\n      *x\n",
			want: "- k:\n      ? a\n      : null\n      # d\n      ? b\n      : null",
		},
		"line comment of a key before explicit keys": {
			src:  "v:\n  k: # c\n    ? a\n    ? b\n",
			want: "k: # c\n  ? a\n  : null\n  ? b\n  : null",
		},
		"line comment of an anchor in a sequence entry before explicit keys": {
			src:  "v:\n  - &x # c\n    ? a\n    ? b\n",
			want: "- &x # c\n  ? a\n  : null\n  ? b\n  : null",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalExplicitKeyColonBeforeFlowSequenceEnd(t *testing.T) {
	t.Parallel()

	// In a flow sequence, a ":" that a "," or a "]" follows ends an
	// explicit key, as YAML reads it, and the key takes a null value.
	tcs := map[string]struct {
		src string
		// The value of the decode, into a target of its type.
		want any
	}{
		"before the end of a flow sequence": {
			src:  "[? a:]",
			want: []any{map[string]any{"a": nil}},
		},
		"before a comma": {
			src:  "[? a:, b]",
			want: []any{map[string]any{"a": nil}, "b"},
		},
		"after a space": {
			src:  "[? a :]",
			want: []any{map[string]any{"a": nil}},
		},
		"after a quoted key": {
			src:  "[? 'a':]",
			want: []any{map[string]any{"a": nil}},
		},
		"on a line below the key": {
			src:  "[? a\n:]",
			want: []any{map[string]any{"a": nil}},
		},
		"after an integer key": {
			src:  "[? 1:]",
			want: []map[int]any{{1: nil}},
		},
		"before a character": {
			src:  "[? a:b]",
			want: []any{map[string]any{"a:b": nil}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := reflect.New(reflect.TypeOf(tc.want))

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), got.Interface()))
			assert.Equal(t, tc.want, got.Elem().Interface())
		})
	}
}

func TestUnmarshalerBytesFlowPairExplicitKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets for the single pair of a flow
	// sequence writes the colon of an explicit key on the line below the
	// key. Outside the flow sequence, a colon on the line of the key turns
	// the key into a compact mapping.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"colon after a space": {
			src:  "v: [? a : b]\n",
			want: "? a\n: b",
		},
		"colon after the key": {
			src:  "v: [? a: b]\n",
			want: "? a\n: b",
		},
		"flow sequence key": {
			src:  "v: [? [a] : b]\n",
			want: "? [a]\n: b",
		},
		"colon below the key": {
			src:  "v: [? a\n  : b]\n",
			want: "? a\n: b",
		},
		// This row is a control. The "?" that the parser puts in front of a
		// flow collection key does not have a text, so the text keeps the
		// colon on the line of the key.
		"implicit flow sequence key": {
			src:  "v: [[a]: b]\n",
			want: "[a]: b",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V []any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))
			require.Len(t, want.V, 1)

			var got struct{ V []bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			require.Len(t, got.V, 1)
			assert.Equal(t, tc.want, strings.TrimSpace(got.V[0].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V[0].s), &reread))
			assert.Equal(t, want.V[0], reread)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyWithoutNode(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" after the "?" of an
	// explicit key without a node, in a block mapping and in a flow
	// collection. The colon after the key takes a line of its own. The
	// text "?: 1" reads as the key "?". The lexer of go-yaml reads a `?`
	// that ends its line as a plain scalar, so each key here has a space
	// after its `?`.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"value": {
			src:  "v:\n  ? \n  : 1\n",
			want: "? null\n: 1",
		},
		"blank line before the colon": {
			src:  "v:\n  ? \n\n  : 1\n",
			want: "? null\n: 1",
		},
		"anchor": {
			src:  "v:\n  ? &x\n  : 1\n",
			want: "? &x null\n: 1",
		},
		"merge tag and anchor": {
			src:  "v:\n  ? !!merge &x\n  : c\n",
			want: "? &x null\n: c",
		},
		"anchor and str tag": {
			src:  "v:\n  ? &x !!str\n  : b\n",
			want: "? &x \"\"\n: b",
		},
		"comment after the key": {
			src:  "v:\n  ? # c\n  : 1\n",
			want: "? null\n: 1",
		},
		"comment after the colon": {
			src:  "v:\n  ? \n  : # c\n    1\n",
			want: "? null\n:\n  1",
		},
		"no value before a key": {
			src:  "v:\n  ? \n  :\n  b: 2\n",
			want: "? null\n: null\nb: 2",
		},
		"value before a key": {
			src:  "v:\n  ? \n  : 1\n  b: 2\n",
			want: "? null\n: 1\nb: 2",
		},
		"after a key": {
			src:  "v:\n  a: 0\n  ? \n  : 1\n",
			want: "a: 0\n? null\n: 1",
		},
		"block mapping value": {
			src:  "v:\n  ? \n  :\n    a: 1\n",
			want: "? null\n:\n  a: 1",
		},
		"nested mapping": {
			src:  "v:\n  w:\n    a: 0\n    ? \n    : 1\n",
			want: "w:\n  a: 0\n  ? null\n  : 1",
		},
		"sequence entry": {
			src:  "v:\n  - a: 0\n    ? \n    : 1\n",
			want: "- a: 0\n  ? null\n  : 1",
		},
		"tag with a comment": {
			src:  "v:\n  ? !t # c\n  : 1\n",
			want: "? !t\n: 1",
		},
		"flow mapping": {
			src:  "v: {? : 1}\n",
			want: "{? null\n    : 1}",
		},
		"flow sequence": {
			src:  "v: [? : 1]\n",
			want: "[{? null\n    : 1}]",
		},
		"flow mapping after a key": {
			src:  "v: {a: 0, ? : 1}\n",
			want: "{a: 0, ? null\n          : 1}",
		},
		"flow mapping without a colon": {
			src:  "v: {? , a: 1}\n",
			want: "{? null\n    : null , a: 1}",
		},
		"flow mapping with an anchor": {
			src:  "v: {? &a , a: 1}\n",
			want: "{? &a null\n    : null , a: 1}",
		},
		"flow sequence with an anchor": {
			src:  "v: [? &a ]\n",
			want: "[{? &a null\n    : null }]",
		},
		"flow mapping with a tag and an anchor": {
			src:  "v: {? !t &a\n , a: 1}\n",
			want: "{? &a null\n    : null\n , a: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesFlowPairWithoutValue(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes each pair of a flow
	// sequence in braces. Without them, the copy reads the text as a pair
	// with the key "a:".
	var got struct{ V bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte("v: [? a]\n"), &got))
	assert.Equal(t, "[{? a: null}]", strings.TrimSpace(got.V.s))

	var reread any

	require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
	assert.Equal(t, []any{map[string]any{"a": nil}}, reread)
}

func TestUnmarshalerBytesFlowPlainScalarOnSeveralLines(t *testing.T) {
	t.Parallel()

	// In a flow collection, the text that an unmarshaler gets writes a
	// plain scalar on several lines as a double-quoted scalar on one line.
	// The text keeps the document column of each later line, which an
	// alias before the scalar can put left of the key in the text. Go-yaml
	// ends a plain scalar at such a line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"value after an alias in a flow mapping": {
			src:  "x: &x aaaaaaaaaaaa\nv: {k: *x, a: b\n             c}\n",
			want: "{k: aaaaaaaaaaaa, a: \"b c\"}",
		},
		"value after an alias in a flow sequence": {
			src:  "x: &x aaaaaaaaaaaa\nv: [*x, a: b\n          c]\n",
			want: "[aaaaaaaaaaaa, {a: \"b c\"}]",
		},
		"explicit key after an alias": {
			src:  "x: &x aaaaaaaaaaaa\nv: [*x, ? a\n            b\n  : 1]\n",
			want: "[aaaaaaaaaaaa, {? \"a b\"\n  : 1}]",
		},
		"implicit key after an alias": {
			src:  "x: &x aaaaaaaaaaaa\nv: {k: *x, a\n             b: 1}\n",
			want: "{k: aaaaaaaaaaaa, \"a b\": 1}",
		},
		"explicit key with a later line right of the key": {
			src:  "v: [x, ? a\n         b\n  : 1]\n",
			want: "[x, {? \"a b\"\n  : 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread, upstream any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &upstream))
			assert.Equal(t, want.V, upstream)
		})
	}
}

func TestUnmarshalerBytesEmptyKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" in place of the
	// empty key of a pair in a block mapping. Go-yaml reads a colon
	// without a key on its line only at the start of the text. So go-yaml
	// reads the text as the copy reads the document. The lexer of go-yaml
	// leaves the whitespace before a colon out of the colon, so each colon
	// here opens its line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"after a pair": {
			src:  "v:\n  a: b\n  : 1\n",
			want: "a: b\nnull: 1",
		},
		"below a comment line": {
			src:  "v:\n  a: b\n  # c\n  : 1\n",
			want: "a: b\n\nnull: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesEmptyTagInFlow(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a value for a tag without
	// content in a flow collection. Go-yaml reads that text as the copy
	// reads the document. The copy also reads the tag without content, so
	// the test rereads the text with go-yaml.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"custom tag before a space": {
			src:  "v: [!t ]\n",
			want: "[null ]",
		},
		"custom tag before a comma": {
			src:  "v: [!t, a]\n",
			want: "[null, a]",
		},
		"str tag": {
			src:  "v: [!!str ]\n",
			want: `[!!str "" ]`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesEmptySequenceTagInFlow(t *testing.T) {
	t.Parallel()

	// The copy of the parser reads a "!!seq" tag without content in a flow
	// key as an empty sequence, where go-yaml reads a null. The text that
	// an unmarshaler gets writes "[]" after the tag, so go-yaml refuses
	// the key, as it refuses every sequence key, and does not read a null.
	var v struct{ V bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte("v: {? !!seq\n : 1}\n"), &v))
	assert.Equal(t, "{? !!seq []\n : 1}", strings.TrimSpace(v.V.s))

	var reread any

	require.ErrorContains(t, up.Unmarshal([]byte(v.V.s), &reread), "found an invalid key for this map")
}

func TestUnmarshalerBytesExplicitKeyBeforeColonLine(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the line breaks between an
	// explicit key of a block mapping and a colon on a later line. The
	// lexer leaves the line break after a quoted scalar or a flow
	// collection out of its text. The text "? [a]: 1" reads as a key that
	// holds the mapping {[a]: 1}.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow sequence": {
			src:  "v:\n  ? [a]\n  : 1\n",
			want: "? [a]\n: 1",
		},
		"flow mapping": {
			src:  "v:\n  ? {a: b}\n  : 1\n",
			want: "? {a: b}\n: 1",
		},
		"double-quoted scalar": {
			src:  "v:\n  ? \"a\"\n  : 1\n",
			want: "? \"a\"\n: 1",
		},
		"single-quoted scalar": {
			src:  "v:\n  ? 'a'\n  : 1\n",
			want: "? 'a'\n: 1",
		},
		"blank line before the colon": {
			src:  "v:\n  ? [a]\n\n  : 1\n",
			want: "? [a]\n\n: 1",
		},
		"flow sequence on two lines": {
			src:  "v:\n  ? [a,\n    b]\n  : 1\n",
			want: "? [a,\n  b]\n: 1",
		},
		"double-quoted scalar on two lines": {
			src:  "v:\n  ? \"a\n    b\"\n  : 1\n",
			want: "? \"a\n  b\"\n: 1",
		},
		"comment after the key": {
			src:  "v:\n  ? [a] # c\n  : 1\n",
			want: "? [a]\n: 1",
		},
		"tag": {
			src:  "v:\n  ? !!seq [a]\n  : 1\n",
			want: "? !!seq [a]\n: 1",
		},
		"anchor": {
			src:  "v:\n  ? &x [a]\n  : 1\n",
			want: "? &x [a]\n: 1",
		},
		"value before a key": {
			src:  "v:\n  ? [a]\n  : 1\n  b: 2\n",
			want: "? [a]\n: 1\nb: 2",
		},
		"block mapping value": {
			src:  "v:\n  ? \"a\"\n  :\n    x: 1\n",
			want: "? \"a\"\n:\n  x: 1",
		},
		"nested mapping": {
			src:  "v:\n  w:\n    a: 0\n    ? [a]\n    : 1\n",
			want: "w:\n  a: 0\n  ? [a]\n  : 1",
		},
		"colon on the line of the key in a flow mapping": {
			src:  "v: {? [a]\n  : 1}\n",
			want: "{? [a]: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyCommentBeforeColonLine(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the colon after an explicit
	// key of a block mapping at the column where the document puts it. It
	// does so also when a line comment ends the line of the key. A colon
	// at column 0 ends the mapping that nests the key.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain scalar": {
			src:  "w:\n  v:\n    a: 0\n    ? k # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? k # d\n  : 1\nu: 2",
		},
		"single-quoted scalar": {
			src:  "w:\n  v:\n    a: 0\n    ? 'k' # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? 'k' # d\n  : 1\nu: 2",
		},
		"flow sequence": {
			src:  "w:\n  v:\n    a: 0\n    ? [k] # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? [k] # d\n  : 1\nu: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentOfExplicitKeyOnSeveralLines(t *testing.T) {
	t.Parallel()

	// With comments, the text that an unmarshaler gets keeps the comment
	// on the last line of an explicit key on several lines at the end of
	// that line, before the colon. The content of a block scalar keeps the
	// comment lines below it out of its text.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain scalar": {
			src:  "w:\n  v:\n    a: 0\n    ? k\n      m # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? k\n    m # d\n  : 1\nu: 2",
		},
		"single-quoted scalar": {
			src:  "w:\n  v:\n    a: 0\n    ? 'k\n      m' # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? 'k\n    m' # d\n  : 1\nu: 2",
		},
		"double-quoted scalar": {
			src:  "w:\n  v:\n    a: 0\n    ? \"k\n      m\" # d\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? \"k\n    m\" # d\n  : 1\nu: 2",
		},
		"comment line below a folded scalar with a header comment": {
			src:  "w:\n  s: >- # h\n    a\n    b\n    c\n\n  # x\n  t: 1\n",
			want: "s: >- # h\n  a\n  b\n  c\n\n# x\nt: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterAlias(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the line comment after an
	// alias that the decoder writes out as its anchor, and the line break
	// of that comment. The comment follows the last line of the value, or
	// the header of a block scalar. Without the line break, the colon line
	// of an explicit key joins the next entry.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain scalar": {
			src:  "x: &x z\nw:\n  v:\n    - a\n    - *x # d\n    - e\n",
			want: "v:\n  - a\n  - z # d\n  - e",
		},
		"plain scalar on two lines": {
			src:  "x: &x z\n  y\nw:\n  v:\n    - a\n    - *x # d\n    - e\n",
			want: "v:\n  - a\n  - z\n    y # d\n  - e",
		},
		"literal": {
			src:  "x: &x |\n  lit\nw:\n  v:\n    - *x # d\n    - e\n",
			want: "v:\n  - | # d\n    lit\n  - e",
		},
		"explicit key without a value": {
			src:  "x: &x z\nw:\n  v:\n    ? *x # d\n    u: 2\n",
			want: "v:\n  ? z # d\n  : null\n  u: 2",
		},
		"single-quoted scalar on two lines": {
			src:  "x: &x 'z\n  y'\nw:\n  v:\n    - a\n    - *x # d\n    - e\n",
			want: "v:\n  - a\n  - 'z\n    y' # d\n  - e",
		},
		"explicit key of a flow sequence pair": {
			src:  "x: &x z\nw:\n  v: [a, ? *x # d\n    : 1]\n",
			want: "v: [a, {? z # d\n  : 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesSequenceEntryExplicitKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the blanks between the dash
	// of a block sequence entry and the "?" of an explicit key that the
	// entry holds. It also keeps the blanks between two "?" on one line.
	// The parser refuses a key after "-?" or "??".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain scalar": {
			src:  "w:\n  - ? k\n    : 1\n  - e\n",
			want: "- ? k\n  : 1\n- e",
		},
		"line comment": {
			src:  "w:\n  - ? k # d\n    : 1\n  - e\n",
			want: "- ? k # d\n  : 1\n- e",
		},
		"flow sequence": {
			src:  "w:\n  - ? [k]\n    : 1\n  - e\n",
			want: "- ? [k]\n  : 1\n- e",
		},
		"anchor": {
			src:  "w:\n  - ? &a k\n    : 1\n  - e\n",
			want: "- ? &a k\n  : 1\n- e",
		},
		"blanks after the dash": {
			src:  "w:\n  -   ? k\n      : 1\n  - e\n",
			want: "-   ? k\n    : 1\n- e",
		},
		"nested sequence": {
			src:  "w:\n  - - ? k\n      : 1\n  - e\n",
			want: "- - ? k\n    : 1\n- e",
		},
		"null key with a tag": {
			src:  "w:\n  - ? !t\n    : 1\n  - e\n",
			want: "- ? !t\n  : 1\n- e",
		},
		"null key with a comment": {
			src:  "w:\n  - ? # c\n    : 1\n  - e\n",
			want: "- ? null # c\n  : 1\n- e",
		},
		"explicit key of an explicit key": {
			src:  "w:\n  ? ? k\n    : 1\n  : 2\n",
			want: "? ? k\n  : 1\n: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesAliasOfBlockScalar(t *testing.T) {
	t.Parallel()

	// The content of a block scalar ends with its line breaks, and so does
	// the text of an alias to it. The text leaves out the line breaks and
	// the blank lines after the alias, so a block scalar with keep chomping
	// keeps its value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"keep literal before a key": {
			src:  "m: &m |+\n  text\n\nv:\n  a: *m\n  b: 1",
			want: "a: |+\n  text\n\nb: 1",
		},
		"keep literal without a blank line": {
			src:  "m: &m |+\n  text\nv:\n  a: *m\n  b: 1",
			want: "a: |+\n  text\nb: 1",
		},
		"keep folded before a key": {
			src:  "m: &m >+\n  text\n\nv:\n  a: *m\n  b: 1",
			want: "a: >+\n  text\n\nb: 1",
		},
		"keep literal before a sequence entry": {
			src:  "m: &m |+\n  text\n\nv:\n  - *m\n  - 1",
			want: "- |+\n  text\n\n- 1",
		},
		"keep literal before a blank line": {
			src:  "m: &m |+\n  text\n\nv:\n  a: *m\n\n  b: 1",
			want: "a: |+\n  text\n\nb: 1",
		},
		"keep literal before a comment": {
			src:  "m: &m |+\n  text\n\nv:\n  a: *m\n\n  # c\n  b: 1",
			want: "a: |+\n  text\n\n# c\nb: 1",
		},
		"keep literal inside an alias": {
			src:  "m: &m |+\n  text\n\nn: &n\n  x: *m\nv:\n  a: *n\n  b: 1",
			want: "a:\n  x: |+\n    text\n\nb: 1",
		},
		"keep literal at the end": {
			src:  "m: &m |+\n  text\n\nv:\n  a: *m\nw: 1",
			want: "a: |+\n  text\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAnchoredNull(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" after an anchor
	// without a node and before any comment of the anchor. In a parse with
	// comments, go-yaml writes "null" after the comment, at the start of
	// the line of the next entry. In a parse without comments, go-yaml
	// leaves the "null" out until an unmarshaler of the null reads it.
	tcs := map[string]struct {
		src  string
		want string
		// NoComments parses src without its comments.
		noComments bool
	}{
		"mapping value without a comment": {
			src:        "v:\n  k: &x\n  b: 2\n",
			want:       "k: &x null\nb: 2",
			noComments: true,
		},
		"last mapping value without a comment": {
			src:        "v:\n  k: &x\nw: 2\n",
			want:       "k: &x null",
			noComments: true,
		},
		"sequence entry in a parse without comments": {
			src:        "v:\n  - &x # c\n  - 2\n",
			want:       "- &x null\n- 2",
			noComments: true,
		},
		"mapping value": {
			src:  "v:\n  k: &x # c\n  b: 2\n",
			want: "k: &x null # c\nb: 2",
		},
		"sequence entry": {
			src:  "v:\n  - &x # c\n  - 2\n",
			want: "- &x null # c\n- 2",
		},
		"before a blank line": {
			src:  "v:\n  k: &x # c\n\n  b: 2\n",
			want: "k: &x null # c\n\nb: 2",
		},
		"last mapping value": {
			src:  "v:\n  k: &x # c\nw: 2\n",
			want: "k: &x null # c",
		},
		"last sequence entry": {
			src:  "v:\n  - &x # c\nw: 2\n",
			want: "- &x null # c",
		},
		"mapping value at the end of the document": {
			src:        "v:\n  k: &x\n",
			want:       "k: &x null",
			noComments: true,
		},
		"sequence entry at the end of the document": {
			src:        "v:\n  - &x\n",
			want:       "- &x null",
			noComments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			if tc.noComments {
				require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			} else {
				require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, tc.src), &got))
			}

			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAnchoredNullAfterItsText(t *testing.T) {
	t.Parallel()

	// The decoder reads the tokens of a parse once and keeps their text
	// for each later unmarshaler. The text of a later unmarshaler writes
	// the null of an anchor alone before the comment of the anchor too.
	// Go-yaml writes "null" after the comment in the text of the alias.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"with a comment": {
			src:  "a: &m\n  k: &x # c\n  b: 2\nv: *m\n",
			want: "k: &x null # c\nb: 2",
		},
		"without a comment": {
			src:  "a: &m\n  k: &x\n  b: 2\nv: *m\n",
			want: "k: &x null\nb: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				A struct {
					K bytesValue
					B int
				}
				V bytesValue
			}

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, tc.src), &got))
			assert.Equal(t, "null", strings.TrimSpace(got.A.K.s))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))
		})
	}
}

func TestUnmarshalerBytesNullAfterExplicitColonComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" before the comment
	// after the colon of an explicit key without a value. Go-yaml writes
	// "null" after the comment, at the start of the line of the next
	// entry. The decode reads the comments, so the parser copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"key": {
			src:  "v:\n  ? a\n  : # c\n  b: 2\n",
			want: "? a\n: null # c\nb: 2",
		},
		"key without a node": {
			src:  "v:\n  ? \n  : # c\n  b: 2\n",
			want: "? null\n: null # c\nb: 2",
		},
		"tag key": {
			src:  "v:\n  ? !t\n  : # c\n  b: 2\n",
			want: "? !t\n: null # c\nb: 2",
		},
		"tag key with a comment": {
			src:  "v:\n  ? !t # k\n  : # c\n  b: 2\n",
			want: "? !t # k\n: null # c\nb: 2",
		},
		"key with a comment": {
			src:  "v:\n  ? a # k\n  : # c\n  b: 2\n",
			want: "? a # k\n: null # c\nb: 2",
		},
		"comment after spaces": {
			src:  "v:\n  ? a\n  :   # c\n  b: 2\n",
			want: "? a\n: null   # c\nb: 2",
		},
		"before a blank line": {
			src:  "v:\n  ? a\n  : # c\n\n  b: 2\n",
			want: "? a\n: null # c\n\nb: 2",
		},
		"flow sequence key": {
			src:  "v:\n  ? [a]\n  : # c\n  b: 2\n",
			want: "? [a]\n: null # c\nb: 2",
		},
		"last entry": {
			src:  "v:\n  ? a\n  : # c\nw: 1\n",
			want: "? a\n: null # c",
		},
		"alias of the mapping": {
			src:  "m: &m\n  ? a\n  : # c\n  b: 2\nv: *m\n",
			want: "? a\n: null # c\nb: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesNullBeforeEntryComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" after the dash of an
	// empty sequence item and before the comment on the line of the dash.
	// Go-yaml writes "null" after the comment, at the start of the line of
	// the next entry. The decode reads the comments, so the parser copy
	// keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"last entry": {
			src:  "v:\n  - a\n  - # c\nw: 1\n",
			want: "- a\n- null # c",
		},
		"entry before another": {
			src:  "v:\n  - a\n  - # c\n  - b\n",
			want: "- a\n- null # c\n- b",
		},
		"comment after spaces": {
			src:  "v:\n  - a\n  -   # c\n  - b\n",
			want: "- a\n- null   # c\n- b",
		},
		"before a blank line": {
			src:  "v:\n  - a\n  - # c\n\n  - b\n",
			want: "- a\n- null # c\n\n- b",
		},
		"crlf line breaks": {
			src:  "v:\n  - a\n  - # c\r\n  - b\r\n",
			want: "- a\n- null # c\r\n- b",
		},
		"before a comment line": {
			src:  "v:\n  - a\n  - # c\n  # d\n  - b\n",
			want: "- a\n- null # c\n# d\n- b",
		},
		"last entry before a comment line": {
			src:  "v:\n  - a\n  - # c\n  # d\n",
			want: "- a\n- null # c\n# d",
		},
		"sequence at indent 0": {
			src:  "v:\n- a\n- # c\n- b\n",
			want: "- a\n- null # c\n- b",
		},
		"alias of the sequence": {
			src:  "v: &s\n  - a\n  - # c\n  - b\nw: *s\n",
			want: "- a\n- null # c\n- b",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesNullAfterLastItem(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" after the dash of an
	// empty item that ends the document. The "null" comes before the
	// blanks, the line breaks, and the comment that end the line of the
	// dash. The tokens of yamlscan put the line breaks that end the input
	// in the dash token. Go-yaml's lexer leaves them out of the dash, so
	// the test parses the tokens of yamlscan.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"last item": {
			src:  "v:\n  - a\n  -\n",
			want: "- a\n- null\n",
		},
		"only item": {
			src:  "v:\n  -\n",
			want: "- null\n",
		},
		"sequence at indent 0": {
			src:  "v:\n- a\n-\n",
			want: "- a\n- null\n",
		},
		"space after the dash": {
			src:  "v:\n  - a\n  - \n",
			want: "- a\n- null \n",
		},
		"blank lines after the dash": {
			src:  "v:\n  - a\n  -\n\n\n",
			want: "- a\n- null\n\n\n",
		},
		"crlf line breaks": {
			src:  "v:\r\n  - a\r\n  -\r\n",
			want: "- a\r\n- null\r\n",
		},
		"nested sequence": {
			src:  "v:\n  - - a\n    -\n",
			want: "- - a\n  - null\n",
		},
		"sequence under a compact mapping": {
			src:  "v:\n  - a:\n    -\n",
			want: "- a:\n  - null\n",
		},
		"comment on the line of the dash": {
			src:  "v:\n  - a\n  - # c\n",
			want: "- a\n- null # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAliasBelowLineComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the value of an anchor at
	// the place and the indent of its alias. The alias sits on the line
	// below a dash or a colon that has a line comment. Go-yaml writes the
	// value at column 0, left of the entries of the collection. The decode
	// reads the comments, so the parser copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"sequence entry": {
			src:  "w:\n  x: &x z\n  v:\n    - a\n    - # c\n      *x\n    - e\n",
			want: "x: &x z\nv:\n  - a\n  - # c\n    z\n  - e",
		},
		"mapping value": {
			src:  "w:\n  x: &x z\n  v:\n    k: # c\n      *x\n    j: e\n",
			want: "x: &x z\nv:\n  k: # c\n    z\n  j: e",
		},
		"block scalar": {
			src:  "w:\n  x: &x |\n    lit\n  v:\n    - a\n    - # c\n      *x\n    - e\n",
			want: "x: &x |\n  lit\nv:\n  - a\n  - # c\n    |\n        lit\n  - e",
		},
		"carriage return and line feed": {
			src:  "w:\n  x: &x z\n  v:\n    - a\n    - # c\n      *x\r\n    - e\r\n",
			want: "x: &x z\nv:\n  - a\n  - # c\n    z\n  - e",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ W any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ W bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.W.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.W.s), &reread))
			assert.Equal(t, want.W, reread)
		})
	}
}

func TestUnmarshalerBytesAliasPastItsBlockNode(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the later lines of an
	// anchor past the block node that holds its alias. The alias can sit
	// right of the first block node of its line, as in "- - a: *x".
	// Go-yaml indents those lines only by the indent of the line, so they
	// start left of that block node.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow sequence under a nested mapping": {
			src:  "x: &x [1,\n  2]\nw:\n  - - a: *x\n",
			want: "- - a: [1,\n     2]",
		},
		"double-quoted scalar": {
			src:  "x: &x \"a\n  b\"\nw:\n  - - a: *x\n",
			want: "- - a: \"a\n     b\"",
		},
		"literal block scalar": {
			src:  "x: &x |\n  a\n  b\nw:\n  - - a: *x\n",
			want: "- - a: |\n     a\n     b\n",
		},
		"block mapping under a mapping in a sequence": {
			src:  "x: &x\n  p: 1\n  q: 2\nw:\n  - k: *x\n",
			want: "- k:\n   p: 1\n   q: 2\n",
		},
		"block sequence under a dash": {
			src:  "x: &x\n- a\nw:\n  - *x\n",
			want: "-\n - a\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ W any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ W bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.W.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.W.s), &reread))
			assert.Equal(t, want.W, reread)
		})
	}
}

func TestUnmarshalerBytesCommentAfterFlowCollectionStart(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment after the
	// opening bracket of a flow collection right after that bracket.
	// Go-yaml writes it after the closing bracket, so the next "]" starts
	// a line at column 0. The decode reads the comments, so the parser
	// copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"sequence in a sequence": {
			src:  "v: [[ # c\n  1]]\n",
			want: "[[ # c\n  1]]",
		},
		"sequence in a mapping": {
			src:  "v: {k: [ # c\n  1]}\n",
			want: "{k: [ # c\n  1]}",
		},
		"comment after the closing bracket": {
			src:  "v: [[1] # c\n  ]\n",
			want: "[[1] # c\n  ]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesHeadCommentBeforeScalar(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines above a
	// scalar, a block scalar, or a flow collection before the value. It
	// writes the line comment of the value after it. Go-yaml writes them
	// after the value, so the next entry loses its indent, or the comment
	// becomes the first line of a block scalar. The decode reads the
	// comments, so the parser copy keeps them. The text of the document is
	// the input without its last line break.
	tcs := map[string]string{
		"sequence item below a line comment":       "v:\n  - a\n  - # c\n    # d\n    b\n  - e\n",
		"sequence item":                            "v:\n  - a\n  -\n    # d\n    b\n  - e\n",
		"mapping value":                            "v:\n  k:\n    # d\n    b\n  j: e\n",
		"mapping value below a line comment":       "v:\n  k: # c\n    # d\n    b\n  j: e\n",
		"sequence item with a line comment":        "v:\n  - a\n  -\n    # d\n    b # x\n  - e\n",
		"mapping value with a line comment":        "v:\n  k:\n    # d\n    b # x\n  j: e\n",
		"scalar on several lines":                  "v:\n  - a\n  -\n    # d\n    b\n    c # x\n  - e\n",
		"two comment lines":                        "v:\n  - a\n  - # c\n    # d\n    # f\n    b\n  - e\n",
		"literal sequence item":                    "v:\n  - a\n  -\n    # d\n    |\n      lit\n  - e\n",
		"literal mapping value":                    "v:\n  k:\n    # d\n    |\n      lit\n  j: e\n",
		"literal sequence item with a comment":     "v:\n  - a\n  -\n    # d\n    | # h\n      lit\n  - e\n",
		"literal mapping value with a comment":     "v:\n  k:\n    # d\n    | # h\n      lit\n  j: e\n",
		"folded sequence item with a comment":      "v:\n  - a\n  -\n    # d\n    > # h\n      lit\n  - e\n",
		"CRLF line breaks":                         "v:\n  - a\n  -\r\n    # d\r\n    b\r\n  - e\r\n",
		"blank line below the comment line":        "v:\n  - a\n  -\n    # d\n\n    b\n  - e\n",
		"blank line above the comment line":        "v:\n  - a\n  -\n\n    # d\n    b\n  - e\n",
		"flow sequence entry":                      "v: [\n  # d\n  b, 1]\n",
		"flow sequence entry after another":        "v: [a,\n  # d\n  b]\n",
		"flow mapping value":                       "v: {k:\n  # d\n  b, j: 1}\n",
		"integer sequence item below a comment":    "v:\n  - a\n  - # c\n    # d\n    1\n  - e\n",
		"float sequence item below a comment":      "v:\n  - a\n  - # c\n    # d\n    1.5\n  - e\n",
		"bool sequence item below a comment":       "v:\n  - a\n  - # c\n    # d\n    true\n  - e\n",
		"infinity sequence item below a comment":   "v:\n  - a\n  - # c\n    # d\n    .inf\n  - e\n",
		"NaN sequence item below a comment":        "v:\n  - a\n  - # c\n    # d\n    .nan\n  - e\n",
		"null sequence item below a comment":       "v:\n  - a\n  - # c\n    # d\n    null\n  - e\n",
		"tilde sequence item below a comment":      "v:\n  - a\n  - # c\n    # d\n    ~\n  - e\n",
		"quoted sequence item below a comment":     "v:\n  - a\n  - # c\n    # d\n    \"q\"\n  - e\n",
		"folded mapping value with a strip header": "w:\n  k:\n    # c\n    >-\n     a\n  z: 1\n",
		"flow sequence item with a line comment":   "v:\n  - a\n  -\n    # d\n    [b] # x\n  - e\n",
		"flow mapping item with a line comment":    "v:\n  - a\n  -\n    # d\n    {b: 1} # x\n  - e\n",
		"flow sequence value with a line comment":  "v:\n  k:\n    # d\n    [b] # x\n  j: e\n",
	}

	for name, src := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(src), &want))

			var got bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, strings.TrimSpace(src), strings.TrimSpace(got.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			// NaN is not equal to itself, so the values compare by their
			// Go syntax.
			assert.Equal(t, fmt.Sprintf("%#v", want), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestUnmarshalerBytesPropsAboveHeadComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets moves the properties that end the
	// line of a "?" to the line of the node of the key. The text keeps the
	// comment lines between the properties and the node above the node, so
	// the properties come after them. The decode reads the comments, so the
	// parser copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchor": {
			src:  "v:\n  ? &k\n    # c\n    a\n  : x\n",
			want: "? \n  # c\n  &k a\n: x",
		},
		"tag": {
			src:  "v:\n  ? !!str\n    # c\n    a\n  : x\n",
			want: "? \n  # c\n  !!str a\n: x",
		},
		"anchor and tag": {
			src:  "v:\n  ? &k !!str\n    # c\n    a\n  : x\n",
			want: "? \n  # c\n  &k !!str a\n: x",
		},
		"anchor with a line comment": {
			src:  "v:\n  ? &k # e\n    # c\n    a\n  : x\n",
			want: "? # e\n  # c\n  &k a\n: x",
		},
		"anchor above a literal": {
			src:  "v:\n  ? &k\n    # c\n    |\n     lit\n  : x\n",
			want: "? \n  # c\n  &k \"lit\\n\"\n: x",
		},
		"anchor in a flow mapping": {
			src:  "v: {? &k\n    # c\n    a : x}\n",
			want: "{? \n    # c\n    &k a : x}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentOfKeyBelowCommentLine(t *testing.T) {
	t.Parallel()

	// The parser gives the comment lines between the "?" of an explicit key
	// and its node to the node, ahead of the line comment of the node.
	// Go-yaml's parser drops that line comment. The text that an
	// unmarshaler gets keeps that line comment after the node, and it keeps
	// the colon on its own line. The decode reads the comments, so the
	// parser copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping": {
			src:  "v:\n  ?\n    # c\n    a # d\n  : 1\n",
			want: "? \n  # c\n  a # d\n: 1",
		},
		"block sequence item": {
			src:  "v:\n  - ?\n      # c\n      a # d\n    : 1\n",
			want: "- ? \n    # c\n    a # d\n  : 1",
		},
		"literal key": {
			src:  "v:\n  ?\n    # c\n    | # d\n      x\n  : 1\n",
			want: "? \n  # c\n  \"x\\n\" # d\n: 1",
		},
		"flow mapping": {
			src:  "v: {?\n    # c\n    a # d\n  : 1}\n",
			want: "{? \n    # c\n    a # d\n  : 1}",
		},
		"flow sequence": {
			src:  "v: [?\n    # c\n    a # d\n  : 1]\n",
			want: "[{? \n    # c\n    a # d\n  : 1}]",
		},
		"flow sequence with an anchor": {
			src:  "v: [? &k\n    # c\n    a # d\n  : 1]\n",
			want: "[{? \n    # c\n    &k a # d\n  : 1}]",
		},
		"flow sequence with a tag": {
			src:  "v: [? !t\n    # c\n    a # d\n  : 1]\n",
			want: "[{? \n    # c\n    !t a # d\n  : 1}]",
		},
		"flow sequence with a quoted key": {
			src:  "v: [?\n    # c\n    \"a\" # d\n  : 1]\n",
			want: "[{? \n    # c\n    \"a\" # d\n  : 1}]",
		},
		"flow sequence with an empty value": {
			src:  "v: [?\n    # c\n    a # d\n  :]\n",
			want: "[{? \n    # c\n    a # d\n  : null}]",
		},
		"flow sequence with a later entry": {
			src:  "v: [?\n    # c\n    a # d\n  : 1, b]\n",
			want: "[{? \n    # c\n    a # d\n  : 1}, b]",
		},
		"flow sequence with a flow-sequence key": {
			src:  "v: [?\n    # c\n    [a] # d\n  : 1]\n",
			want: "[{? \n    # c\n    [a] # d\n  : 1}]",
		},
		"flow mapping with a flow-sequence key": {
			src:  "v: {?\n    # c\n    [a] # d\n  : 1}\n",
			want: "{? \n    # c\n    [a] # d\n  : 1}",
		},
		"flow mapping with a flow-sequence key and an empty value": {
			src:  "v: {?\n    # c\n    [a] # d\n  :}\n",
			want: "{? \n    # c\n    [a] # d\n  : null}",
		},
		"block mapping with a flow-sequence key": {
			src:  "v:\n  ?\n    # c\n    [a] # d\n  : 1\n",
			want: "? \n  # c\n  [a] # d\n: 1",
		},
		"block mapping with a flow-mapping key": {
			src:  "v:\n  ?\n    # c\n    {a: 1} # d\n  : 1\n",
			want: "? \n  # c\n  {a: 1} # d\n: 1",
		},
		"block mapping with a flow-sequence key with a tag": {
			src:  "v:\n  ? !!seq\n    # c\n    [a] # d\n  : 1\n",
			want: "? \n  # c\n  !!seq [a] # d\n: 1",
		},
		"flow sequence with a flow-sequence key and an empty value": {
			src:  "v: [?\n    # c\n    [a] # d\n  :]\n",
			want: "[{? \n    # c\n    [a] # d\n  : null}]",
		},
		"flow sequence with a flow-mapping key and an empty value": {
			src:  "v: [?\n    # c\n    {a: 1} # d\n  :]\n",
			want: "[{? \n    # c\n    {a: 1} # d\n  : null}]",
		},
		"flow sequence key without a colon": {
			src:  "v: [?\n    # c\n    a # d\n  ]\n",
			want: "[{? \n    # c\n    a : null # d\n  }]",
		},
		"flow sequence key without a colon with an anchor": {
			src:  "v: [? &k\n    # c\n    a # d\n  ]\n",
			want: "[{? \n    # c\n    &k a : null # d\n  }]",
		},
		"flow sequence key without a colon with a tag": {
			src:  "v: [? !t\n    # c\n    a # d\n  ]\n",
			want: "[{? \n    # c\n    !t a : null # d\n  }]",
		},
		"flow sequence key without a colon with an anchor and a later entry": {
			src:  "v: [? &k\n    # c\n    a # d\n  , b]\n",
			want: "[{? \n    # c\n    &k a : null # d\n  }, b]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestUnmarshalerBytesTagAboveKeyNode(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer writes the line break after a tag into the text of
	// the tag and into the text of the token after it. In the text that an
	// unmarshaler gets, a tag among the props of the node of an explicit
	// key holds that line break once, as TestUnmarshalerBytesTagAboveNode
	// describes. A tag above a scalar, or after an anchor on the line of
	// the "?", moves to the line of the node. A tag or an anchor above a
	// block collection keeps its place.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag": {
			src:  "v:\n  ? !!str\n    a\n  : x\n",
			want: "? \n  !!str a\n: x",
		},
		"anchor before the tag": {
			src:  "v:\n  ? &k !!str\n    a\n  : x\n",
			want: "? \n  &k !!str a\n: x",
		},
		"anchor below the tag": {
			src:  "v:\n  ? !!str\n    &k\n    a\n  : x\n",
			want: "? \n\n  &k !!str a\n: x",
		},
		"tag below the anchor": {
			src:  "v:\n  ? &k\n    !!str\n    a\n  : x\n",
			want: "? \n\n  &k !!str a\n: x",
		},
		"empty line below the tag": {
			src:  "v:\n  ? !!str\n\n    a\n  : x\n",
			want: "? \n\n  !!str a\n: x",
		},
		"crlf line breaks": {
			src:  "v:\r\n  ? !!str\r\n    a\r\n  : x\r\n",
			want: "? \r\n  !!str a\r\n: x",
		},
		"mapping": {
			src:  "v:\n  ? !!map\n    a: 1\n  : x\n",
			want: "? !!map\n  a: 1\n: x",
		},
		"sequence": {
			src:  "v:\n  ? !!seq\n    - a\n  : x\n",
			want: "? !!seq\n  - a\n: x",
		},
		"anchor alone below the tag": {
			src:  "v:\n  ? !t\n    &x\n  : 1\n",
			want: "? \n  &x null\n: 1",
		},
		"anchor before the tag above a mapping": {
			src:  "v:\n  ? &x !!map\n    a: 1\n  : x\n",
			want: "? &x !!map\n  a: 1\n: x",
		},
		"anchor before the tag above a mapping of an explicit key": {
			src:  "v:\n  ? &x !!map\n    ? a\n    : b\n  : c\n",
			want: "? &x !!map\n  ? a\n  : b\n: c",
		},
		"anchor before the tag above a sequence": {
			src:  "v:\n  ? &x !t\n    - a\n  : c\n",
			want: "? &x !t\n  - a\n: c",
		},
		"anchor above a sequence": {
			src:  "v:\n  ? &x\n    - a\n  : c\n",
			want: "? &x\n  - a\n: c",
		},
		"flow sequence": {
			src:  "v: [? !!str\n    a\n  : x]\n",
			want: "[{? \n    !!str a\n  : x}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.CommentToMap(yaml.CommentMap{})}} {
				var got struct {
					V bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
				assert.Equal(t, tc.want, got.V.s)

				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
				assert.Equal(t, want["v"], reread)
			}
		})
	}
}

func TestUnmarshalerBytesTagAboveNode(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer writes the line break after a tag into the text of
	// the tag and into the text of the token after it. The text that an
	// unmarshaler gets holds that line break once, so it keeps the line
	// count of the value in the document. Go-yaml writes both line breaks,
	// as in "k: !!str\n\n  a" for the value of "v:\n  k: !!str\n    a".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"scalar below a tag in a sequence": {
			src:  "v:\n  - !!str\n    a\n",
			want: "- !!str\n  a",
		},
		"scalar below a tag in a mapping": {
			src:  "v:\n  k: !!str\n    a\n",
			want: "k: !!str\n  a",
		},
		"block mapping below a tag": {
			src:  "v:\n  k: !!map\n    a: 1\n",
			want: "k: !!map\n  a: 1",
		},
		"block sequence below a tag": {
			src:  "v:\n  k: !!seq\n    - a\n",
			want: "k: !!seq\n  - a",
		},
		"empty line below a tag": {
			src:  "v:\n  k: !!str\n\n    a\n",
			want: "k: !!str\n\n  a",
		},
		"literal below a tag": {
			src:  "v:\n  k: !t\n    |\n     a\n",
			want: "k: !t\n  |\n   a",
		},
		"tag of an empty value": {
			src:  "v:\n  k: !t\n  j: 1\n",
			want: "k: null\nj: 1",
		},
		"crlf line breaks": {
			src:  "v:\r\n  k: !!str\r\n    a\r\n",
			want: "k: !!str\r\n  a",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.CommentToMap(yaml.CommentMap{})}} {
				var got struct {
					V bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
				assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
				assert.Equal(t, want["v"], reread)
			}
		})
	}
}

func TestErrorSnippetBelowTag(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer writes the line break after a tag into the text of
	// the tag and into the text of the token after it. The snippet of an
	// error counts the line breaks of those texts to number its lines. The
	// snippet of an error of the copy shows each line below such a tag
	// with its own number. Its caret stands below the node of the error.
	// Go-yaml shows an empty line below the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"type mismatch below a tag": {
			src: "v:\n  k: !!str\n    [a]\n",
			want: "[3:5] cannot unmarshal []interface {} into Go value of type string\n" +
				"   1 | v:\n   2 |   k: !!str\n>  3 |     [a]\n           ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v struct{ V struct{ K string } }

			err := yaml.Unmarshal([]byte(tc.src), &v)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}

func TestUnmarshalerBytesHeadCommentBeforeFlowMapping(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines above a
	// flow mapping before its opening brace. Go-yaml writes them after the
	// brace, so the first key starts a line at column 0. The decode reads
	// the comments, so the parser copy keeps them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping value": {
			src:  "v:\n  # h\n  {a: 1}\n",
			want: "# h\n  {a: 1}",
		},
		"flow sequence entry": {
			src:  "v: [\n  # h\n  {a: 1}]\n",
			want: "[\n  # h\n  {a: 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesFlowImplicitKeyComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" and a space before
	// the line comment of an implicit key in a flow mapping that the
	// document writes without a colon. It writes that comment once.
	// Go-yaml writes "null" right before the copy of the comment that the
	// parser gives the null, so the value reads as the string "null# c".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow mapping": {
			src:  "v: {a # c\n  }\n",
			want: "{a : null # c\n  }",
		},
		"flow mapping in a block sequence": {
			src:  "v:\n  - {a # c\n    }\n",
			want: "- {a : null # c\n  }",
		},
		"quoted key": {
			src:  "v: {'a' # c\n  }\n",
			want: "{'a': null # c\n  }",
		},
		"two keys": {
			src:  "v: {a # c\n  , b # d\n  }\n",
			want: "{a : null # c\n  , b : null # d\n  }",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesFlowExplicitKeyComment(t *testing.T) {
	t.Parallel()

	// The document writes an explicit key in a flow collection without a
	// colon. The text that an unmarshaler gets writes ": null" before the
	// line comment of the key, on the line of the key. It writes that
	// comment once. The copy writes the colon at the start of the line
	// after the comment, then "null" and the copy of the comment that the
	// parser gives the null. So the value reads as the string "null# c".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow sequence": {
			src:  "v: [? a # c\n  ]\n",
			want: "[{? a : null # c\n  }]",
		},
		"flow sequence in a block sequence": {
			src:  "v:\n  - [? a # c\n    ]\n",
			want: "- [{? a : null # c\n  }]",
		},
		"flow mapping": {
			src:  "v: {? a # c\n  }\n",
			want: "{? a : null # c\n  }",
		},
		"str tag key": {
			src:  "v: [? !!str # c\n  ]\n",
			want: "[{? !!str \"\" : null # c\n  }]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesFlowExplicitKeyOnSeveralLines(t *testing.T) {
	t.Parallel()

	// With comments kept, the text that an unmarshaler gets holds the line
	// comment that ends an explicit key on several lines in a flow
	// collection. A plain key becomes a double-quoted scalar on one line,
	// and a key without a colon gets ": null" before the comment. The
	// plain keys start each later line right of the "?", because the copy
	// cuts a plain key at a line that starts at or left of it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"quoted key with a colon in a flow sequence": {
			src:  "v: [? \"a\n  b\" # c\n  : 1]\n",
			want: "[{? \"a\n  b\" # c\n  : 1}]",
		},
		"quoted key with a colon in a block sequence": {
			src:  "v:\n  - [? \"a\n    b\" # c\n    : 1]\n",
			want: "- [{? \"a\n  b\" # c\n  : 1}]",
		},
		"quoted key with a colon in a flow mapping": {
			src:  "v: {? 'a\n  b' # c\n  : 1}\n",
			want: "{? 'a\n  b' # c\n  : 1}",
		},
		"quoted key without a colon in a flow mapping": {
			src:  "v: {? 'a\n  b' # c\n  }\n",
			want: "{? 'a\n  b': null # c\n  }",
		},
		"quoted key without a colon before an entry": {
			src:  "v: {? \"a\n  b\" # c\n  , d: 1}\n",
			want: "{? \"a\n  b\": null # c\n  , d: 1}",
		},
		"quoted key without a colon in a block mapping": {
			src:  "v:\n  k: {? \"a\n    b\" # c\n    }\n",
			want: "k: {? \"a\n  b\": null # c\n  }",
		},
		"plain key with a colon in a flow sequence": {
			src:  "v: [? a\n     b # c\n  : 1]\n",
			want: "[{? \"a b\" # c\n  : 1}]",
		},
		"plain key without a colon in a flow mapping": {
			src:  "v: {? a\n     b # c\n  }\n",
			want: "{? \"a b\" : null # c\n  }",
		},
		"plain key without a colon in a flow sequence": {
			src:  "v: [? a\n     b # c\n  ]\n",
			want: "[{? \"a b\" : null # c\n  }]",
		},
		"quoted key without a colon in a block sequence": {
			src:  "v:\n  - [? \"a\n    b\" # c\n    ]\n",
			want: "- [{? \"a\n  b\": null # c\n  }]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesCommentBetweenFlowEntries(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a comment between two
	// entries of a flow collection where the document puts it. The parser
	// gives the comment to a node of the later entry, and go-yaml writes
	// it after the text of that node. The line break of the comment then
	// puts the closing bracket at column 0, and the parser refuses the
	// text under a block node.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"line comment after a comma in a flow mapping": {
			src:  "v:\n  a: {k: 1, # lc\n    j: 2}\n",
			want: "a: {k: 1, # lc\n  j: 2}",
		},
		"comment line in a flow sequence": {
			src:  "v:\n  a: [1,\n      # c\n    2]\n",
			want: "a: [1,\n    # c\n  2]",
		},
		"anchored value": {
			src:  "v:\n  a: {k: 1, # lc\n    j: &x 2}\n",
			want: "a: {k: 1, # lc\n  j: &x 2}",
		},
		"tagged value": {
			src:  "v:\n  a: {k: 1, # lc\n    j: !!str 2}\n",
			want: "a: {k: 1, # lc\n  j: !!str 2}",
		},
		"flow mapping value": {
			src:  "v:\n  a: {k: 1, # lc\n    j: {m: 2}}\n",
			want: "a: {k: 1, # lc\n  j: {m: 2}}",
		},
		"flow sequence value": {
			src:  "v:\n  a: {k: 1, # lc\n    j: [3]}\n",
			want: "a: {k: 1, # lc\n  j: [3]}",
		},
		"anchored entry": {
			src:  "v:\n  a: [1,\n    # c\n    &x 2]\n",
			want: "a: [1,\n  # c\n  &x 2]",
		},
		"entry after a line comment": {
			src:  "v:\n  a: [1, # lc\n    # c\n    2]\n",
			want: "a: [1, # lc\n  # c\n  2]",
		},
		"nested flow sequence": {
			src:  "v:\n  a: [1,\n    [2,\n      # c\n      3]]\n",
			want: "a: [1,\n  [2,\n    # c\n    3]]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesKeptEmptyLines(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes each empty line at the end
	// of a block scalar with the keep indicator "+" without spaces. A line
	// that holds more spaces than the indentation is content, and it keeps
	// its spaces.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"indented empty lines before a key": {
			src:  "v:\n  b: |+\n    lit\n    \n    \n  c: 2\n",
			want: "b: |+\n  lit\n\n\nc: 2",
		},
		"indented empty lines at the end": {
			src:  "v:\n  b: >+\n    lit\n    \n",
			want: "b: >+\n  lit",
		},
		"line of spaces past the indentation": {
			src:  "v:\n  b: |+\n    lit\n     \n    \n  c: 2\n",
			want: "b: |+\n  lit\n   \n\nc: 2",
		},
		"indented empty lines of a scalar without the keep indicator": {
			src:  "v:\n  b: |\n    lit\n    \n  c: 2\n",
			want: "b: |\n  lit\n  \nc: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesCommentLineInFlowSequence(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps a comment line before a ","
	// or the "]" of a flow sequence. The parser does not read such a line,
	// and go-yaml writes an empty line in its place.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"before a comma": {
			src:  "v:\n  a: [1\n      # c\n    , 2]\n",
			want: "a: [1\n    # c\n  , 2]",
		},
		"before the closing bracket": {
			src:  "v: [1\n  # c\n  ]\n",
			want: "[1\n  # c\n  ]",
		},
		"after a trailing comma": {
			src:  "v: [1,\n  # c\n  ]\n",
			want: "[1\n  # c\n  ]",
		},
		"before a trailing comma": {
			src:  "v: [1\n  # c\n  ,]\n",
			want: "[1\n  # c\n  ]",
		},
		"empty sequence": {
			src:  "v: [\n  # c\n  ]\n",
			want: "[\n  # c\n  ]",
		},
		"explicit key without a colon": {
			src:  "v: [? a\n  # c\n  ]\n",
			want: "[{? a: null\n  # c\n  }]",
		},
		"explicit keys before and after a comma": {
			src:  "v:\n  - [? a\n    # c\n    , ? b]\n",
			want: "- [{? a: null\n  # c\n  }, {? b: null}]",
		},
		"quoted explicit key after a comma": {
			src:  "v: [? a\n  # c\n  , ? 'b']\n",
			want: "[{? a: null\n  # c\n  }, {? 'b': null}]",
		},
		"integer explicit key after a comma": {
			src:  "v: [? a\n  # c\n  , ? 1]\n",
			want: "[{? a: null\n  # c\n  }, {? 1: null}]",
		},
		"trailing comma before blanks": {
			src:  "v: [1, \n# c\n  ]\n",
			want: "[1\n# c\n  ]",
		},
		"empty explicit key before blanks": {
			src:  "v: [? \n# c\n  ]\n",
			want: "[{? null\n    : null\n# c\n  }]",
		},
		"alias entry before blanks": {
			src:  "x: &x a\nv: [*x \n# c\n  ]\n",
			want: "[a\n# c\n  ]",
		},
		"alias key before blanks": {
			src:  "x: &x a\nv: [? *x \n  # c\n  ]\n",
			want: "[{? a : null\n  # c\n  }]",
		},
		"nested flow sequence": {
			src:  "v: [[1\n  # c\n  ], 2]\n",
			want: "[[1\n  # c\n  ], 2]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterFlowSequenceEntry(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the line comment after the
	// value of a flow sequence entry. Go-yaml's parser gives the comment
	// lines above the value to the value as its head comment in place of
	// the line comment of the value. Go-yaml then writes the head comment
	// alone. The parser copy keeps both comments in one group.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"last entry": {
			src:  "v: [1,\n  # c\n  2 # d\n  ]\n",
			want: "[1,\n  # c\n  2 # d\n  ]",
		},
		"entry before a comma": {
			src:  "v: [\n  # c\n  2 # d\n  , 3]\n",
			want: "[\n  # c\n  2 # d\n  , 3]",
		},
		"flow sequence entry": {
			src:  "v: [\n  # c\n  [1] # d\n  ]\n",
			want: "[\n  # c\n  [1] # d\n  ]",
		},
		"before a trailing comma": {
			src:  "v: [\n  # c\n  2 # d\n  ,]\n",
			want: "[\n  # c\n  2 # d\n  ]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAliasToCommentedAnchor(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comments of the anchor
	// of an alias where the anchor puts them. It does so also when the node
	// that it reads does not hold a comment of its own. Go-yaml then writes
	// each comment that a node of the anchor holds and an empty line in its
	// place too. It drops the line comment after a flow sequence entry,
	// because no node holds that comment. The text also keeps the line
	// comments of a tag, of the name of the anchor, and of an alias, whose
	// line breaks go-yaml leaves out when the text holds comments.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow sequence": {
			src:  "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  a: *x\n",
			want: "a: [\n  # c\n  2 # d\n  ]",
		},
		"block mapping": {
			src:  "x: &x\n  # c\n  k: 1 # d\n  j: 2\nv:\n  a: *x\n",
			want: "a:\n  # c\n  k: 1 # d\n  j: 2",
		},
		"tag with a line comment": {
			src:  "x: &x !!seq # c\n  - 1\nv:\n  a: *x\n  b: 1\n",
			want: "a: !!seq # c\n  - 1\nb: 1",
		},
		"name of the anchor with a line comment": {
			src:  "x: &x # c\n  k: 1 # d\nv:\n  a: *x\n  b: 1\n",
			want: "a: # c\n  k: 1 # d\nb: 1",
		},
		"alias with a line comment": {
			src:  "y: &y {a: 1}\nx: &x\n  k: *y # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want: "a:\n  k: {a: 1} # c\n  j: 2\nb: 1",
		},
		"alias inside its anchor with a line comment": {
			src:  "x: &x\n  k: *x # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want: "a:\n  k: null # c\n  j: 2\nb: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesHeadCommentBeforeAlias(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the comment lines above an
	// alias, below a dash or a flow indicator. The value of the anchor
	// follows them at the indent of the alias. Go-yaml drops the comment
	// lines.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"sequence entry": {
			src:  "x: &x z\nw:\n  v:\n    - a\n    -\n      # d\n      *x\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    z\n  - e",
		},
		"flow sequence": {
			src:  "x: &x z\nw:\n  v: [\n    # d\n    *x, 1]\n",
			want: "v: [\n  # d\n  z, 1]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}

	// An alias inside the anchor that it names writes "null" in the text
	// of that anchor, below its comment lines. The anchor names itself, so
	// the text of the anchor does not read as the anchor reads.
	selfTcs := map[string]struct {
		src  string
		want string
	}{
		"mapping value": {
			src:  "a: &x\n  k:\n    # d\n    *x\n",
			want: "k:\n  # d\n  null",
		},
		"sequence entry": {
			src:  "a: &x\n  - p\n  -\n    # d\n    *x\n",
			want: "- p\n-\n  # d\n  null",
		},
	}

	for name, tc := range selfTcs {
		t.Run("alias inside its own anchor/"+name, func(t *testing.T) {
			t.Parallel()

			var got struct{ A bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.A.s)
		})
	}
}

func TestUnmarshalerBytesCommentLineAboveColon(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines between a
	// key and its colon above the colon. The parser gives those lines to
	// the value as its head comment, and go-yaml writes them after the
	// text of the value. The value then reads as a string that holds the
	// comment.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"explicit key": {
			src:  "v:\n  ? j\n  # c\n  : 2\n",
			want: "? j\n# c\n: 2",
		},
		"quoted key": {
			src:  "v:\n  ? 'j'\n  # c\n  : 2\n",
			want: "? 'j'\n# c\n: 2",
		},
		"comment lines between blank lines": {
			src:  "v:\n  ? j\n\n  # c\n\n  # d\n\n  : 2\n",
			want: "? j\n\n# c\n\n# d\n\n: 2",
		},
		"block mapping value": {
			src:  "v:\n  ? j\n  # c\n  :\n    a: 1\n",
			want: "? j\n# c\n:\n  a: 1",
		},
		// Go-yaml's parser lets the head comment take the place of the
		// line comment of the value. The line break of that comment ended
		// the line of the value. The parser copy keeps both comments in
		// one group.
		"value with a line comment": {
			src:  "v:\n  ? j\n  # c\n  : 2 # v\n  k: 1\n",
			want: "? j\n# c\n: 2 # v\nk: 1",
		},
		"quoted value with a line comment": {
			src:  "v:\n  ? j\n  # c\n  : \"2\" # v\n  k: 1\n",
			want: "? j\n# c\n: \"2\" # v\nk: 1",
		},
		"value below the colon with a line comment": {
			src:  "v:\n  ? j\n  # c\n  :\n    2 # v\n  k: 1\n",
			want: "? j\n# c\n:\n  2 # v\nk: 1",
		},
		"flow mapping with a line comment": {
			src:  "v:\n  ? j\n  # c\n  : {a: 1,\n    b: 2} # v\n  k: 1\n",
			want: "? j\n# c\n: {a: 1,\n  b: 2} # v\nk: 1",
		},
		"block scalar with a line comment": {
			src:  "v:\n  ? j\n  # c\n  : | # v\n    lit\n  k: 1\n",
			want: "? j\n# c\n: | # v\n  lit\nk: 1",
		},
		"tag without content": {
			src:  "v:\n  ? j\n  # c\n  : !!str\n",
			want: "? j\n# c\n: \"\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentOfValueBelowCommentLines(t *testing.T) {
	t.Parallel()

	// With comments, the text that an unmarshaler gets keeps the line
	// comment of a value below comment lines at the end of the last line
	// of the value, once. Go-yaml's parser gives the comment lines to the
	// value as its head comment in place of the line comment. The parser
	// copy keeps both comments in one group.
	tcs := map[string]struct {
		src string
		// Line of the text that ends with the line comment.
		kept string
	}{
		"plain scalar on several lines": {
			src:  "w:\n  k:\n    # c\n    a\n    b # v\n  z: 1\n",
			kept: "  b # v\n",
		},
		"single-quoted scalar on several lines": {
			src:  "w:\n  k:\n    # c\n    'a\n    b' # v\n  z: 1\n",
			kept: "  b' # v\n",
		},
		"sequence item": {
			src:  "w:\n  - k:\n      # c\n      a\n      b # v\n  - z\n",
			kept: "    b # v\n",
		},
		"tagged scalar": {
			src:  "w:\n  k: !t\n    # c\n    a\n    b # v\n  z: 1\n",
			kept: "  b # v\n",
		},
		"end of the document": {
			src:  "w:\n  k:\n    # c\n    a\n    b # v\n",
			kept: "  b # v\n",
		},
		"scalar on one line": {
			src:  "w:\n  k:\n    # c\n    a # v\n  z: 1\n",
			kept: "a # v\n",
		},
		"flow mapping": {
			src:  "w:\n  k:\n    # c\n    {a: 1} # v\n  z: 1\n",
			kept: "  {a: 1} # v\n",
		},
		"flow sequence": {
			src:  "w:\n  k:\n    # c\n    [a] # v\n  z: 1\n",
			kept: "  [a] # v\n",
		},
		"flow sequence with a comment after its bracket": {
			src:  "w:\n  k:\n    # c\n    [ # b\n     a] # v\n  z: 1\n",
			kept: "   a] # v\n",
		},
		"flow sequence value of an explicit key": {
			src:  "w:\n  ? k\n  # c\n  : [a] # v\n  z: 1\n",
			kept: ": [a] # v\n",
		},
		"pair of a flow mapping": {
			src:  "w:\n  {k:\n    # c\n    a\n    b # v\n  }\n",
			kept: "\"a b\" # v\n",
		},
		"pair of a flow sequence": {
			src:  "w:\n  [k:\n    # c\n    a\n    b # v\n  ]\n",
			kept: "# v\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Contains(t, got["w"].s, tc.kept)
			assert.Equal(t, 1, strings.Count(got["w"].s, "# v"), got["w"].s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesCommentOfExplicitKeyIndicator(t *testing.T) {
	t.Parallel()

	// In the text that an unmarshaler gets, the comment on the line of the
	// "?" of an explicit key follows the "?". The key starts on the next
	// line. Go-yaml writes the comment after the colon, which moves the
	// value to the next line. In a flow mapping under a block node, the
	// line of that value falls left of the block node. A key of a flow
	// mapping without a colon gets ": null" on its line. The text keeps a
	// key of a flow sequence without a colon on the line of the "?", and
	// the comment follows its null. When the text of a key without a colon
	// ends its line, the colon starts the next line at the column of the
	// "?". A line comment of the colon remains after the colon. In a flow
	// mapping, the colon can share the line of the "?".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping": {
			src:  "v:\n  ? # x\n    a\n  : 1\n",
			want: "? # x\n  a\n: 1",
		},
		"mapping value": {
			src:  "v:\n  ? # x\n    a\n  :\n    b: 1\n",
			want: "? # x\n  a\n:\n  b: 1",
		},
		"value with a line comment": {
			src:  "v:\n  ? # x\n    a\n  : 1 # w\n",
			want: "? # x\n  a\n: 1 # w",
		},
		"flow mapping": {
			src:  "v: {? # x\n a: 1}\n",
			want: "{? # x\n a: 1}",
		},
		"flow mapping under a block mapping": {
			src:  "v:\n  a: {? # x\n    j: 2}\n",
			want: "a: {? # x\n  j: 2}",
		},
		"flow mapping with a comment after a colon on the line of the key": {
			src:  "v:\n  a: {? j: # x\n    2}\n",
			want: "a: {? j: # x\n  2}",
		},
		"flow mapping key without a colon": {
			src:  "v:\n  a: {? # x\n    j, k: 1}\n",
			want: "a: {? # x\n  j: null, k: 1}",
		},
		"flow sequence key without a colon": {
			src:  "v:\n  a: [? # x\n    j]\n",
			want: "a: [{?    j: null # x\n   }]",
		},
		"tagged flow mapping key without a colon": {
			src:  "v:\n  a: {? # x\n    !!str j # w\n    }\n",
			want: "a: {? # x\n  !!str j # w\n    : null    }",
		},
		"anchored flow sequence key without a colon": {
			src:  "v:\n  a: [? # x\n    &y j # w\n    ]\n",
			want: "a: [{?    &y j # w\n    : null # x\n  }]",
		},
		"block scalar key": {
			src:  "v:\n  ? # x\n    |\n    a\n  : 1\n",
			want: "? # x\n  \"a\\n\"\n: 1",
		},
		"colon with a line comment": {
			src:  "v:\n  ? # x\n    a\n  : # v\n    1\n",
			want: "? # x\n  a\n: # v\n  1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyNodeBelowIndicator(t *testing.T) {
	t.Parallel()

	// In the text that an unmarshaler gets, the "?" of an explicit key
	// keeps the blanks after it when the node starts on a later line. A
	// space follows the "?" when a line comment follows it. Without
	// CommentToMap, the text leaves the comment out, and go-yaml's lexer
	// reads a "?" that ends its line as a plain scalar. With CommentToMap,
	// the comment remains on the line of the "?", and the node of the key
	// keeps its own line. A key without a colon in a flow sequence is the
	// exception, and it remains on the line of its "?". On the line of the
	// "?", the first line of the node takes another column than the lines
	// after it. The want field holds the text without CommentToMap, and the
	// wantComments field holds the text with it.
	tcs := map[string]struct {
		src          string
		want         string
		wantComments string
	}{
		"explicit key in a sequence entry": {
			src:          "v:\n  - ? # c\n      ? a\n",
			want:         "- ? \n    ? a\n    : null\n  : null",
			wantComments: "- ? # c\n    ? a\n    : null\n  : null",
		},
		"explicit key": {
			src:          "v:\n  ? # c\n    ? a\n",
			want:         "? \n  ? a\n  : null\n: null",
			wantComments: "? # c\n  ? a\n  : null\n: null",
		},
		"explicit key with values": {
			src:          "v:\n  ? # c\n    ? a\n    : 1\n  : 2\n",
			want:         "? \n  ? a\n  : 1\n: 2",
			wantComments: "? # c\n  ? a\n  : 1\n: 2",
		},
		"comment line before an explicit key": {
			src:          "v:\n  - ? # c\n      # d\n      ? a\n",
			want:         "- ? \n\n    ? a\n    : null\n  : null",
			wantComments: "- ? # c\n    # d\n    ? a\n    : null\n  : null",
		},
		"explicit key with a comment": {
			src:          "v:\n  - ? # c\n      ? # d\n        a\n",
			want:         "- ? \n    ? \n      a\n    : null\n  : null",
			wantComments: "- ? # c\n    ? # d\n      a\n    : null\n  : null",
		},
		"explicit keys": {
			src:          "v:\n  ? # c\n    ? b\n    ? a\n",
			want:         "? \n  ? b\n  : null\n  ? a\n  : null\n: null",
			wantComments: "? # c\n  ? b\n  : null\n  ? a\n  : null\n: null",
		},
		"nested explicit key": {
			src:          "v:\n  ? # c\n    ? ? a\n",
			want:         "? \n  ? ? a\n    : null\n  : null\n: null",
			wantComments: "? # c\n  ? ? a\n    : null\n  : null\n: null",
		},
		"explicit keys with comments": {
			src:          "v:\n  - ? # c\n      ? # d\n        ? a\n",
			want:         "- ? \n    ? \n      ? a\n      : null\n    : null\n  : null",
			wantComments: "- ? # c\n    ? # d\n      ? a\n      : null\n    : null\n  : null",
		},
		"block sequence under explicit keys with comments": {
			src:          "v:\n  ? # c\n    ? # d\n      - a\n",
			want:         "? \n  ? \n    - a\n  : null\n: null",
			wantComments: "? # c\n  ? # d\n    - a\n  : null\n: null",
		},
		"block sequence": {
			src:          "v:\n  - ? # c\n      - a\n",
			want:         "- ? \n    - a\n  : null",
			wantComments: "- ? # c\n    - a\n  : null",
		},
		"block mapping": {
			src:          "v:\n  - ? # c\n      a: 1\n",
			want:         "- ? \n    a: 1\n  : null",
			wantComments: "- ? # c\n    a: 1\n  : null",
		},
		"block mapping with two entries": {
			src:          "v:\n  ? # c\n    a: 1\n    b: 2\n",
			want:         "? \n  a: 1\n  b: 2\n: null",
			wantComments: "? # c\n  a: 1\n  b: 2\n: null",
		},
		"scalar with a value": {
			src:          "v:\n  ? # c\n    a\n  : 1\n",
			want:         "? \n  a\n: 1",
			wantComments: "? # c\n  a\n: 1",
		},
		"tab before the comment": {
			src:          "v:\n  ? \t# c\n    a\n",
			want:         "? \n  a\n: null",
			wantComments: "? # c\n  a\n: null",
		},
		"flow mapping": {
			src:          "v: {? # c\n  a: 1}\n",
			want:         "{? \n  a: 1}",
			wantComments: "{? # c\n  a: 1}",
		},
		"tag of a null key": {
			src:          "v:\n  ? # c\n    !!str\n  : 1\n",
			want:         "? \n  !!str\n: 1",
			wantComments: "? # c\n  !!str\n: 1",
		},
		"anchor of a null key": {
			src:          "v:\n  ? # c\n    &x\n  : 1\n",
			want:         "? \n  &x null\n: 1",
			wantComments: "? # c\n  &x null\n: 1",
		},
		"tag of a null key in a sequence entry": {
			src:          "v:\n  - ? # c\n      !!null\n",
			want:         "- ? \n    !!null\n  : null",
			wantComments: "- ? # c\n    !!null\n  : null",
		},
		"tag of a null key after a blank line": {
			src:          "v:\n  ? # c\n\n    !!str\n  : 1\n",
			want:         "? \n\n  !!str\n: 1",
			wantComments: "? # c\n\n  !!str\n: 1",
		},
		"anchor of a null key in a flow mapping": {
			src:          "v: {? # c\n  &x : 1}\n",
			want:         "{? \n  &x null\n    : 1}",
			wantComments: "{? # c\n  &x null\n    : 1}",
		},
		"blank after the indicator in a sequence entry": {
			src:          "v:\n  - ? \n      ? a\n",
			want:         "- ? \n    ? a\n    : null\n  : null",
			wantComments: "- ? \n    ? a\n    : null\n  : null",
		},
		"blank after the indicator above a block sequence": {
			src:          "v:\n  - ? \n      - a\n",
			want:         "- ? \n    - a\n  : null",
			wantComments: "- ? \n    - a\n  : null",
		},
		"blanks after the indicator above explicit keys": {
			src:          "v:\n  ?  \n    ? b\n    ? a\n",
			want:         "?  \n  ? b\n  : null\n  ? a\n  : null\n: null",
			wantComments: "?  \n  ? b\n  : null\n  ? a\n  : null\n: null",
		},
		"tab after the indicator": {
			src:          "v:\n  ? \t\n    a\n  : 1\n",
			want:         "? \t\n  a\n: 1",
			wantComments: "? \t\n  a\n: 1",
		},
		"blank after the indicator of a null key": {
			src:          "v:\n  ? \n    !!str\n  : 1\n",
			want:         "? \n  !!str\n: 1",
			wantComments: "? \n  !!str\n: 1",
		},
		"blank after the indicator in a flow mapping": {
			src:          "v: {? \n  a: 1}\n",
			want:         "{? \n  a: 1}",
			wantComments: "{? \n  a: 1}",
		},
		"blank after the indicator of a null key in a flow mapping": {
			src:          "v: {? \n  &x : 1}\n",
			want:         "{? \n  &x null\n    : 1}",
			wantComments: "{? \n  &x null\n    : 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got, gotComments struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			require.NoError(
				t,
				yaml.UnmarshalWithOptions([]byte(tc.src), &gotComments, yaml.CommentToMap(yaml.CommentMap{})),
			)
			assert.Equal(t, tc.wantComments, strings.TrimSpace(gotComments.V.s))

			for _, text := range []string{got.V.s, gotComments.V.s} {
				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(text), &reread))
				assert.Equal(t, want.V, reread)
			}
		})
	}
}

func TestUnmarshalerBytesBlanksAfterColon(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the blanks and the line
	// break after the colon of a pair. The tokens of yamlscan put that
	// line break in the colon token, and the next entry keeps only its
	// indent. Go-yaml's lexer never puts a line break in a colon token, so
	// the test parses the tokens of yamlscan.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"implicit key": {
			src:  "v:\n  k: \n  j: 2\n",
			want: "k: null \nj: 2\n",
		},
		"explicit key without a node": {
			src:  "v:\n  ?\n  : \n  j: 2\n",
			want: "? null\n: null \nj: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, got.V.s)
		})
	}
}

func TestUnmarshalerBytesHeadCommentBeforeAnchorOrTag(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines above an
	// anchored or tagged value before the anchor or the tag. It writes
	// them after the line break that ends the line of the "-", the colon,
	// or the "[". Go-yaml leaves out the comment lines and that line
	// break. The parser keeps comments only with CommentToMap.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchored scalar in a sequence": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      &x b\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    &x b\n  - e",
		},
		"tagged scalar in a sequence": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      !!str b\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    !!str b\n  - e",
		},
		"anchored block mapping": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      &x\n      k: b\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    &x\n    k: b\n  - e",
		},
		"anchored mapping value": {
			src:  "x:\n  v:\n    k:\n      # d\n      &x b\n    j: e\n",
			want: "v:\n  k:\n    # d\n    &x b\n  j: e",
		},
		"tag with a line comment": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      !t # c\n      k: b\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    !t # c\n    k: b\n  - e",
		},
		"tagged block scalar": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      !!str |\n        lit\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    !!str |\n      lit\n  - e",
		},
		"anchor alone": {
			src:  "x:\n  v:\n    - a\n    -\n      # d\n      &x\n    - e\n",
			want: "v:\n  - a\n  -\n    # d\n    &x null\n  - e",
		},
		"anchor alone in a flow sequence": {
			src:  "x:\n  v: [\n    # d\n    &x , 1]\n",
			want: "v: [\n  # d\n  &x null , 1]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got["x"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["x"].s), &reread))
			assert.Equal(t, want["x"], reread)
		})
	}
}

func TestDecodeFromNodePointerToNodeType(t *testing.T) {
	t.Parallel()

	// Go-yaml sets a pointer to a node type to a copy of the node. The
	// field A reads x first, so the decoder keeps a value of x before the
	// alias of b reads it. The fields T, U and V read a mapping under a
	// tag.
	body := parseBody(t, "m: {k: 1}\na: &x [1]\nb: *x\nc: &y {k: 2}\nl: [&z {k: 3}, *z]\n"+
		"t: !!map {k: 4}\nu: &w !!map {k: 5}\nv: *w\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	x, ok := mapping.Values[1].Value.(*ast.AnchorNode)
	require.True(t, ok)

	y, ok := mapping.Values[3].Value.(*ast.AnchorNode)
	require.True(t, ok)

	l, ok := mapping.Values[4].Value.(*ast.SequenceNode)
	require.True(t, ok)

	z, ok := l.Values[0].(*ast.AnchorNode)
	require.True(t, ok)

	tagged, ok := mapping.Values[5].Value.(*ast.TagNode)
	require.True(t, ok)

	wAnchor, ok := mapping.Values[6].Value.(*ast.AnchorNode)
	require.True(t, ok)

	wTagged, ok := wAnchor.Value.(*ast.TagNode)
	require.True(t, ok)

	var v struct {
		M *ast.MappingNode
		A *ast.SequenceNode
		B *ast.SequenceNode
		C *ast.MappingNode
		T *ast.MappingNode
		U *ast.MappingNode
		V *ast.MappingNode
		L []*ast.MappingNode
	}

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, &v))
	assert.Same(t, mapping.Values[0].Value, v.M)
	assert.Same(t, x.Value, v.A)
	assert.Same(t, x.Value, v.B)
	assert.Same(t, y.Value, v.C)
	require.Len(t, v.L, 2)
	assert.Same(t, z.Value, v.L[0])
	assert.Same(t, z.Value, v.L[1])
	assert.Same(t, tagged.Value, v.T)
	assert.Same(t, wTagged.Value, v.U)
	assert.Same(t, wTagged.Value, v.V)

	var w map[string]*ast.MappingNode

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(parseBody(t, "a: &x {k: 1}\nb: *x\n"), &w))
	assert.Same(t, w["a"], w["b"])

	var m *ast.MappingNode

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(mapping.Values[0].Value, &m))
	assert.Same(t, mapping.Values[0].Value, m)
}

func TestResolveAliasMergeLoop(t *testing.T) {
	t.Parallel()

	// The resolver binds each alias of b to the anchor b of another parse,
	// which merges itself. The document merges b alone or in a sequence.
	sources := map[string]string{
		"alias":    "b: &b {<<: *b, y: 2}\n",
		"sequence": "b: &b {<<: [*b], y: 2}\n",
	}

	docs := map[string]string{
		"alias":    "m: {<<: *b}\n",
		"sequence": "m: {<<: [*b]}\n",
	}

	targets := map[string]func() any{
		"any":       func() any { return new(any) },
		"map":       func() any { return new(map[string]map[string]int) },
		"struct":    func() any { return new(struct{ M struct{ Y int } }) },
		"map slice": func() any { return new(yaml.MapSlice) },
	}

	for srcName, src := range sources {
		ref := parseBody(t, src)
		refMapping, ok := ref.(*ast.MappingNode)
		require.True(t, ok)

		anchor, ok := refMapping.Values[0].Value.(*ast.AnchorNode)
		require.True(t, ok)

		anchored, ok := anchor.Value.(*ast.MappingNode)
		require.True(t, ok)

		merged := anchored.Values[0].Value
		if seq, ok := merged.(*ast.SequenceNode); ok {
			merged = seq.Values[0]
		}

		inner, ok := merged.(*ast.AliasNode)
		require.True(t, ok)

		resolve := yaml.ResolveAlias(func(*ast.AliasNode) (ast.Node, bool) { return anchor.Value, true })

		for docName, doc := range docs {
			body := parseBody(t, doc)

			for targetName, target := range targets {
				for _, ordered := range []bool{false, true} {
					name := fmt.Sprintf("%s/%s/%s/ordered=%t", srcName, docName, targetName, ordered)
					t.Run(name, func(t *testing.T) {
						t.Parallel()

						opts := []yaml.DecodeOption{resolve}
						if ordered {
							opts = append(opts, yaml.UseOrderedMap())
						}

						err := yaml.NewDecoder(bytes.NewReader(nil), opts...).DecodeFromNode(body, target())

						var loop *yaml.MergeLoopError

						require.ErrorAs(t, err, &loop)
						assert.Same(t, inner, loop.Alias)
						assert.EqualError(t, loop, "merge key loops back to anchor b")
					})
				}
			}
		}
	}
}

func TestResolveMergeAlias(t *testing.T) {
	t.Parallel()

	// The resolver from ResolveAlias binds the inner alias of e to a null,
	// as an alias inside its own anchor reads outside a merge. The
	// resolver from ResolveMergeAlias binds both aliases to the sequence
	// of e. So the merge reads the inner alias inside e, and the merge
	// loops back to e.
	body := parseBody(t, "e: &e [*e]\nv: {<<: *e}\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	anchor, ok := mapping.Values[0].Value.(*ast.AnchorNode)
	require.True(t, ok)

	seq, ok := anchor.Value.(*ast.SequenceNode)
	require.True(t, ok)

	inner, ok := seq.Values[0].(*ast.AliasNode)
	require.True(t, ok)

	null := ast.Null(inner.Start)
	resolve := yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
		if alias == inner {
			return null, true
		}

		return seq, true
	})
	resolveMerge := yaml.ResolveMergeAlias(func(*ast.AliasNode) (ast.Node, bool) { return seq, true })

	t.Run("merge", func(t *testing.T) {
		t.Parallel()

		var v any

		err := yaml.NewDecoder(bytes.NewReader(nil), resolve, resolveMerge).DecodeFromNode(body, &v)

		var loop *yaml.MergeLoopError

		require.ErrorAs(t, err, &loop)
		assert.Same(t, inner, loop.Alias)
		assert.EqualError(t, loop, "merge key loops back to anchor e")
	})

	t.Run("without the merge resolver", func(t *testing.T) {
		t.Parallel()

		var v any

		err := yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &v)
		require.Error(t, err)

		var loop *yaml.MergeLoopError

		assert.NotErrorAs(t, err, &loop)
	})

	t.Run("read outside a merge", func(t *testing.T) {
		t.Parallel()

		var v any

		dec := yaml.NewDecoder(bytes.NewReader(nil), resolve, resolveMerge)
		require.NoError(t, dec.DecodeFromNode(mapping.Values[0].Value, &v))
		assert.Equal(t, []any{nil}, v)
	})
}

func TestResolveAliasMergeSequence(t *testing.T) {
	t.Parallel()

	// The entries of b merge a, which the sequence also merges. The merge
	// of a inside b does not close a loop. The key that both b and a bring
	// in comes from b, the earlier mapping of the sequence.
	body := parseBody(t, "a: &a {x: 1}\nb: &b {<<: *a, y: 2}\nm: {<<: [*b, *a]}\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	node := mapping.Values[2].Value
	slice := yaml.MapSlice{{Key: "x", Value: uint64(1)}, {Key: "y", Value: uint64(2)}}

	tcs := map[string]struct {
		target  func() any
		want    any
		ordered bool
	}{
		"any": {
			target: func() any { return new(any) },
			want:   map[string]any{"x": uint64(1), "y": uint64(2)},
		},
		"any ordered": {
			target:  func() any { return new(any) },
			want:    slice,
			ordered: true,
		},
		"map": {
			target: func() any { return new(map[string]int) },
			want:   map[string]int{"x": 1, "y": 2},
		},
		"map slice": {
			target: func() any { return new(yaml.MapSlice) },
			want:   slice,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := []yaml.DecodeOption{documentOrder(body), yaml.AllowDuplicateMapKey()}
			if tc.ordered {
				opts = append(opts, yaml.UseOrderedMap())
			}

			got := tc.target()

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), opts...).DecodeFromNode(node, got))
			assert.Equal(t, tc.want, reflect.ValueOf(got).Elem().Interface())
		})
	}
}

func TestResolveAliasInsideMergedAnchor(t *testing.T) {
	t.Parallel()

	// The resolver binds each alias to the anchor of its name in another
	// parse. In that parse, b holds an alias to itself and s is a sequence
	// of an alias to b. The document merges b alone, in a sequence, or
	// through s, and the alias inside b reads as null in each.
	ref := parseBody(t, "b: &b {x: *b, y: 1}\ns: &s [*b]\n")
	refMapping, ok := ref.(*ast.MappingNode)
	require.True(t, ok)

	anchors := map[string]ast.Node{}

	for _, value := range refMapping.Values {
		anchor, ok := value.Value.(*ast.AnchorNode)
		require.True(t, ok)

		anchors[anchor.Name.GetToken().Value] = anchor.Value
	}

	resolve := yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
		node, ok := anchors[alias.Value.GetToken().Value]
		return node, ok
	})

	docs := map[string]string{
		"alias":             "m: {<<: *b}\n",
		"sequence":          "m: {<<: [*b]}\n",
		"alias to sequence": "m: {<<: *s}\n",
	}

	type Entry struct {
		X any
		Y int
	}

	type inlineEntry struct {
		Entry `yaml:",inline"`
	}

	type inlineMap struct {
		R map[string]any `yaml:",inline"`
	}

	entries := yaml.MapSlice{{Key: "x", Value: nil}, {Key: "y", Value: uint64(1)}}

	tcs := map[string]struct {
		target  func() any
		want    any
		ordered bool
	}{
		"any": {
			target: func() any { return new(any) },
			want:   map[string]any{"m": map[string]any{"x": nil, "y": uint64(1)}},
		},
		"any ordered": {
			target:  func() any { return new(any) },
			want:    yaml.MapSlice{{Key: "m", Value: entries}},
			ordered: true,
		},
		"map": {
			target: func() any { return new(map[string]map[string]any) },
			want:   map[string]map[string]any{"m": {"x": nil, "y": uint64(1)}},
		},
		"map slice": {
			target: func() any { return new(map[string]yaml.MapSlice) },
			want:   map[string]yaml.MapSlice{"m": entries},
		},
		"struct": {
			target: func() any { return new(map[string]Entry) },
			want:   map[string]Entry{"m": {Y: 1}},
		},
		"inline struct": {
			target: func() any { return new(map[string]inlineEntry) },
			want:   map[string]inlineEntry{"m": {Entry{Y: 1}}},
		},
		"inline map": {
			target: func() any { return new(map[string]inlineMap) },
			want:   map[string]inlineMap{"m": {R: map[string]any{"x": nil, "y": uint64(1)}}},
		},
	}

	for docName, doc := range docs {
		body := parseBody(t, doc)

		for name, tc := range tcs {
			t.Run(docName+"/"+name, func(t *testing.T) {
				t.Parallel()

				opts := []yaml.DecodeOption{resolve}
				if tc.ordered {
					opts = append(opts, yaml.UseOrderedMap())
				}

				got := tc.target()

				err := yaml.NewDecoder(bytes.NewReader(nil), opts...).DecodeFromNode(body, got)
				require.NoError(t, err)
				assert.Equal(t, tc.want, reflect.ValueOf(got).Elem().Interface())
			})
		}
	}
}

func TestResolveAliasLoopAcrossAnchors(t *testing.T) {
	t.Parallel()

	// The anchors b and c of another parse alias each other. An alias
	// reads its anchor with the alias inside that closes the loop as null.
	// Each alias of the document reads the same value whichever alias the
	// decode reads first.
	ref := parseBody(t, "b: &b {k: *c, y: 2}\nc: &c {k: *b, y: 3}\n")
	refMapping, ok := ref.(*ast.MappingNode)
	require.True(t, ok)

	anchors := map[string]ast.Node{}

	for _, value := range refMapping.Values {
		anchor, ok := value.Value.(*ast.AnchorNode)
		require.True(t, ok)

		anchors[anchor.Name.GetToken().Value] = anchor.Value
	}

	resolve := yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
		node, ok := anchors[alias.Value.GetToken().Value]
		return node, ok
	})

	type entry struct {
		K *entry
		Y int
	}

	wantAny := map[string]any{
		"b": map[string]any{"k": map[string]any{"k": nil, "y": uint64(3)}, "y": uint64(2)},
		"c": map[string]any{"k": map[string]any{"k": nil, "y": uint64(2)}, "y": uint64(3)},
	}
	wantTyped := struct{ B, C entry }{
		B: entry{K: &entry{Y: 3}, Y: 2},
		C: entry{K: &entry{Y: 2}, Y: 3},
	}

	sources := map[string]string{
		"b first": "b: *b\nc: *c\n",
		"c first": "c: *c\nb: *b\n",
	}

	for name, src := range sources {
		body := parseBody(t, src)

		t.Run(name+"/any", func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &got))
			assert.Equal(t, wantAny, got)
		})

		t.Run(name+"/typed", func(t *testing.T) {
			t.Parallel()

			var got struct{ B, C entry }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &got))
			assert.Equal(t, wantTyped, got)
		})
	}
}

func TestResolveAliasAnchorsOnEachOthersAlias(t *testing.T) {
	t.Parallel()

	// The anchors x and y of another parse each hold the alias of the
	// other. The alias *x of the document reads x, which reads y through
	// its alias, and the alias *x inside y reads as null.
	ref := parseBody(t, "x: &x\n  *y\ny: &y\n  *x\n")
	refMapping, ok := ref.(*ast.MappingNode)
	require.True(t, ok)

	anchors := map[string]ast.Node{}

	for _, value := range refMapping.Values {
		anchor, ok := value.Value.(*ast.AnchorNode)
		require.True(t, ok)

		anchors[anchor.Name.GetToken().Value] = anchor.Value
	}

	resolve := yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
		node, ok := anchors[alias.Value.GetToken().Value]
		return node, ok
	})

	type pair struct{ K, J int }

	tcs := map[string]struct {
		target func() any
		want   any
	}{
		"any": {
			target: func() any { return new(map[string]any) },
			want:   map[string]any{"v": nil},
		},
		"map": {
			target: func() any { return new(map[string]map[string]int) },
			want:   map[string]map[string]int{"v": nil},
		},
		"struct": {
			target: func() any { return new(map[string]pair) },
			want:   map[string]pair{"v": {}},
		},
		"slice": {
			target: func() any { return new(map[string][]int) },
			want:   map[string][]int{"v": nil},
		},
		"pointer to struct": {
			target: func() any { return new(map[string]*pair) },
			want:   map[string]*pair{"v": nil},
		},
		"pointer field": {
			target: func() any { return new(struct{ V *pair }) },
			want:   struct{ V *pair }{},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.target()
			body := parseBody(t, "v: *x\n")

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, got))
			assert.Equal(t, tc.want, reflect.ValueOf(got).Elem().Interface())
		})
	}

	t.Run("filled pointer", func(t *testing.T) {
		t.Parallel()

		// A decode of the alias alone into a pointer that holds a value
		// reads the null too, and sets the pointer to nil.
		got := &pair{K: 1}
		body := parseBody(t, "*x\n")

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &got))
		assert.Nil(t, got)
	})

	t.Run("pointer to alias", func(t *testing.T) {
		t.Parallel()

		// A pointer to the type of the node that the anchor holds points
		// to that node.
		var got *ast.AliasNode

		body := parseBody(t, "*x\n")

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &got))
		assert.Same(t, anchors["x"], got)
	})

	t.Run("pointer to node", func(t *testing.T) {
		t.Parallel()

		// A pointer to the AST node interface points to the alias of the
		// document, as an [ast.Node] value holds it.
		var got *ast.Node

		body := parseBody(t, "*x\n")

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, &got))
		require.NotNil(t, got)
		assert.Same(t, body, *got)
	})

	t.Run("merge", func(t *testing.T) {
		t.Parallel()

		body := parseBody(t, "v: {<<: *x}\n")

		var loop *yaml.MergeLoopError

		err := yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(body, new(map[string]map[string]int))
		require.ErrorAs(t, err, &loop)
		assert.EqualError(t, loop, "merge key loops back to anchor x")
	})
}

func TestResolveAliasBelowDocumentReadsAnchorOnce(t *testing.T) {
	t.Parallel()

	// Each anchor holds two aliases of the anchor before it, so the value
	// of the last anchor doubles at each step. The decode of the node at t
	// reads every anchor through an alias.
	const depth = 24

	var src strings.Builder

	src.WriteString("a0: &a0 x\n")

	for i := 1; i <= depth; i++ {
		fmt.Fprintf(&src, "a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1)
	}

	fmt.Fprintf(&src, "t: {v: *a%d}\n", depth)

	body := parseBody(t, src.String())
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	node := mapping.Values[depth+1].Value

	targets := map[string]func() any{
		"any":    func() any { return new(any) },
		"struct": func() any { return new(struct{ V []any }) },
	}

	for name, target := range targets {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The decoder keeps the value of each anchor that an alias
			// reads, so it binds each alias of the document once. A decode
			// that reads the anchor at every alias binds 2^depth aliases.
			b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
			ast.Walk(b, body)

			binds := 0
			resolve := yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
				binds++
				n, ok := b.bound[alias]

				return n, ok
			})

			v := target()

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(node, v))
			assert.LessOrEqual(t, binds, 4*(2*depth+1))

			got := reflect.ValueOf(v).Elem()

			var leaf reflect.Value

			if got.Kind() == reflect.Struct {
				leaf = got.Field(0)
			} else {
				leaf = got.Elem().MapIndex(reflect.ValueOf("v"))
			}

			for range depth {
				if leaf.Kind() == reflect.Interface {
					leaf = leaf.Elem()
				}

				require.Equal(t, 2, leaf.Len())

				leaf = leaf.Index(1)
			}

			assert.Equal(t, "x", fmt.Sprint(leaf.Interface()))
		})
	}
}

func TestResolveAliasInlineAliasBelowDocument(t *testing.T) {
	t.Parallel()

	// The resolver binds the merge alias to an anchor outside the node,
	// which the decoder has not read. The inline field reads that anchor
	// as the decode of the whole document reads it.
	body := parseBody(t, "defs: &d {a: 1}\nv: {<<: *d, b: 2}\n")
	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	type aliased struct {
		Base map[string]any `yaml:",inline,alias"`
		B    int
	}

	var scoped aliased

	require.NoError(
		t,
		yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(mapping.Values[1].Value, &scoped),
	)

	var whole struct{ V aliased }

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &whole))
	assert.Equal(t, aliased{Base: map[string]any{"a": uint64(1)}, B: 2}, scoped)
	assert.Equal(t, whole.V, scoped)
}

func TestUnmarshalUnexportedInlineAliasField(t *testing.T) {
	t.Parallel()

	// Go cannot set an embedded field of an unexported type, so the decoder
	// refuses the struct, whether the mapping merges an anchor or not.
	// Go-yaml panics where a "<<" key names an anchor.
	type base struct {
		X int `yaml:"x"`
	}

	type held struct {
		A base `yaml:"A"`
		C struct {
			base `yaml:",omitempty,inline,alias"`

			N int `yaml:"n"`
		} `yaml:"C"`
	}

	type pointed struct {
		A base `yaml:"A"`
		C struct {
			*base `yaml:",omitempty,inline,alias"`

			N int `yaml:"n"`
		} `yaml:"C"`
	}

	inputs := map[string]string{
		"merge of an anchor": "A: &k {x: 1}\nC: {<<: *k, n: 2}\n",
		"no merge key":       "C: {n: 2}\n",
	}

	targets := map[string]func() any{
		"struct":  func() any { return new(held) },
		"pointer": func() any { return new(pointed) },
	}

	for inputName, input := range inputs {
		for targetName, target := range targets {
			t.Run(inputName+" into "+targetName, func(t *testing.T) {
				t.Parallel()

				err := yaml.Unmarshal([]byte(input), target())
				require.ErrorContains(t, err, "cannot set embedded type as unexported field")
			})
		}
	}
}

func TestUnmarshalOmitEmptyInlineAliasField(t *testing.T) {
	t.Parallel()

	// The inline field reads only a "<<" key that names a single alias, so
	// the other fields read a sequence or a written mapping. Go-yaml loses
	// the content of both.
	type merging struct {
		Base map[string]any `yaml:",omitempty,inline,alias"`
		Y    int            `yaml:"y"`
	}

	tcs := map[string]struct {
		input string
		want  merging
	}{
		"single alias": {
			input: "a: &k {y: 2}\nc: {<<: *k}\n",
			want:  merging{Base: map[string]any{"y": uint64(2)}},
		},
		"sequence of aliases": {
			input: "a: &k {y: 2}\nc: {<<: [*k]}\n",
			want:  merging{Y: 2},
		},
		"written mapping": {
			input: "c: {<<: {y: 2}}\n",
			want:  merging{Y: 2},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				A map[string]any `yaml:"a"`
				C merging        `yaml:"c"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got.C)
		})
	}
}

func TestUnmarshalNestedInlineAliasField(t *testing.T) {
	t.Parallel()

	// An inline alias field of an inline struct reads the "<<" key of the
	// mapping, as it does in the struct that holds the mapping. Go-yaml
	// leaves the field nil.
	type base struct {
		Text string `yaml:"text"`
	}

	type mid struct {
		B *base `yaml:",inline,alias"`
	}

	type omitMid struct {
		B    *base  `yaml:",omitempty,inline,alias"`
		Text string `yaml:"text"`
	}

	type direct struct {
		B *base `yaml:",inline,alias"`
		N int   `yaml:"n"`
	}

	type nested struct {
		Mid mid `yaml:",inline"`
		N   int `yaml:"n"`
	}

	type pointed struct {
		Mid *mid `yaml:",inline"`
		N   int  `yaml:"n"`
	}

	type deep struct {
		Outer struct {
			Mid mid `yaml:",inline"`
		} `yaml:",inline"`
		N int `yaml:"n"`
	}

	type omitted struct {
		Mid omitMid `yaml:",inline"`
		N   int     `yaml:"n"`
	}

	type mixed struct {
		B   *base `yaml:",omitempty,inline,alias"`
		Mid struct {
			B    *base  `yaml:",inline,alias"`
			Text string `yaml:"text"`
		} `yaml:",inline"`
	}

	const (
		single  = "a: &a {text: x}\nd: {<<: *a, n: 1}\n"
		without = "a: &a {text: x}\nd: {n: 1}\n"
		list    = "a: &a {text: x}\nd: {<<: [*a], n: 1}\n"
		beside  = "a: &a {text: x}\nd: {<<: *a, text: y, n: 1}\n"
		filled  = "a: &a {text: x, n: 1}\nd: {<<: *a}\n"
	)

	x := &base{Text: "x"}

	deepWant := deep{N: 1}
	deepWant.Outer.Mid.B = x

	// The omitempty option of the outer struct leaves the merged entries out
	// of the fields of the inline struct too.
	mixedWant := mixed{B: x}
	mixedWant.Mid.B = x

	tcs := map[string]struct {
		want  any
		input string
	}{
		"direct":                               {input: single, want: direct{B: x, N: 1}},
		"inline struct":                        {input: single, want: nested{Mid: mid{B: x}, N: 1}},
		"pointer to an inline struct":          {input: single, want: pointed{Mid: &mid{B: x}, N: 1}},
		"two inline structs":                   {input: single, want: deepWant},
		"no merge key":                         {input: without, want: nested{N: 1}},
		"sequence of aliases":                  {input: list, want: nested{N: 1}},
		"outer field from the anchor":          {input: filled, want: nested{Mid: mid{B: x}, N: 1}},
		"omitempty":                            {input: single, want: omitted{Mid: omitMid{B: x}, N: 1}},
		"omitempty and a key of the mapping":   {input: beside, want: omitted{Mid: omitMid{B: x, Text: "y"}, N: 1}},
		"omitempty and a sequence of aliases":  {input: list, want: omitted{Mid: omitMid{Text: "x"}, N: 1}},
		"omitempty and an outer field, merged": {input: filled, want: omitted{Mid: omitMid{B: x}, N: 1}},
		"omitempty of the outer struct only":   {input: single, want: mixedWant},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			target := reflect.New(reflect.StructOf([]reflect.StructField{
				{Name: "A", Type: reflect.TypeFor[any](), Tag: `yaml:"a"`},
				{Name: "D", Type: reflect.TypeOf(tc.want), Tag: `yaml:"d"`},
			}))

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), target.Interface()))
			assert.Equal(t, tc.want, target.Elem().Field(1).Interface())
		})
	}
}

func TestUnmarshalNestedInlineAliasField_Contexts(t *testing.T) {
	t.Parallel()

	// The mapping d merges the anchor a, so the entry sub of a carries the
	// context of that merge. The alias field reads the anchor c, which also
	// merges a, and finds the same entry. In the context of the merge in d,
	// the read below that entry reports a loop.
	const input = "b: &c {k: &a {sub: *c}, <<: *a}\nd: {<<: *c, <<: *a}\n"

	type base struct {
		Sub *base `yaml:"sub"`
	}

	type direct struct {
		B *base `yaml:",inline,alias"`
	}

	type nested struct {
		Mid direct `yaml:",inline"`
	}

	t.Run("direct", func(t *testing.T) {
		t.Parallel()

		var got struct {
			D direct `yaml:"d"`
		}

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &got, yaml.AllowDuplicateMapKey()))
		assert.Equal(t, direct{B: &base{}}, got.D)
	})

	t.Run("inline struct", func(t *testing.T) {
		t.Parallel()

		var got struct {
			D nested `yaml:"d"`
		}

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &got, yaml.AllowDuplicateMapKey()))
		assert.Equal(t, nested{Mid: direct{B: &base{}}}, got.D)
	})
}

// errorAt returns the line and column where err lies: at the node of an
// UnmarshalerError, or at the token of an error of the decoder.
func errorAt(t *testing.T, err error) string {
	t.Helper()

	own, ok := errors.AsType[*yaml.UnmarshalerError](err)
	if ok {
		pos := own.Node.GetToken().Position

		return fmt.Sprintf("%d:%d", pos.Line, pos.Column)
	}

	located, ok := errors.AsType[up.Error](err)
	require.True(t, ok, "no place in %v", err)

	pos := located.GetToken().Position

	return fmt.Sprintf("%d:%d", pos.Line, pos.Column)
}

// errorMessage returns the message of err without the excerpt that an
// error of the decoder prints.
func errorMessage(err error) string {
	located, ok := errors.AsType[up.Error](err)
	if ok {
		return located.GetMessage()
	}

	return err.Error()
}

// collectServer and collectApp declare their fields in another order than
// the document of TestCollectErrors writes them.
type (
	collectServer struct {
		Port    int           `yaml:"port"`
		Timeout time.Duration `yaml:"timeout"`
	}

	collectApp struct {
		Servers  []collectServer `yaml:"servers"`
		Limits   map[string]int  `yaml:"limits"`
		Pair     [2]int          `yaml:"pair"`
		Timeout  int             `yaml:"timeout"`
		Replicas int             `yaml:"replicas"`
	}
)

func TestCollectErrors(t *testing.T) {
	t.Parallel()

	const src = `replcas: 3
timeout: soon
servers:
  - port: x
    timeout: later
    prot: 1
  - port: 70000000000000000000
limits: {cpu: lots, mem: 2}
pair: [a, 1]
zzz: 1
`

	var v collectApp

	err := yaml.UnmarshalWithOptions([]byte(src), &v, yaml.DisallowUnknownField(), yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+errorMessage(e))
	}

	assert.Equal(t, []string{
		`1:1 unknown field "replcas"`,
		`2:10 cannot unmarshal string into Go struct field collectApp.Timeout of type int`,
		`4:11 cannot unmarshal string into Go struct field collectApp.Servers of type int`,
		`5:14 time: invalid duration "later"`,
		`6:5 unknown field "prot"`,
		`7:11 cannot unmarshal 70000000000000000000 into Go value of type int ( overflow )`,
		`8:15 cannot unmarshal string into Go struct field collectApp.Limits of type int`,
		`9:8 cannot unmarshal string into Go struct field collectApp.Pair of type int`,
		`10:1 unknown field "zzz"`,
	}, got)

	// The message holds the message of each error, one per line.
	msgs := make([]string, 0, len(all))
	for _, e := range all {
		msgs = append(msgs, e.Error())
	}

	assert.Equal(t, strings.Join(msgs, "\n"), all.Error())

	// Without the option, the decode returns the first error that it finds.
	err = yaml.UnmarshalWithOptions([]byte(src), &v, yaml.DisallowUnknownField())
	require.Error(t, err)
	require.NotErrorAs(t, err, &all)
}

func TestCollectErrorsOne(t *testing.T) {
	t.Parallel()

	var v struct{ A, B int }

	err := yaml.UnmarshalWithOptions([]byte("a: x\nb: 2\n"), &v, yaml.CollectErrors())

	//nolint:errorlint // The test checks the type of the error itself.
	located, ok := err.(*yaml.PathError)
	require.True(t, ok, "%T", err)
	assert.Equal(t, "$.a", pathOf(located))

	//nolint:errorlint // The test checks the type of the error itself.
	_, typed := located.Err.(*up.TypeError)
	assert.True(t, typed, "%T", located.Err)
	assert.Equal(t, 2, v.B)
	assert.Equal(t, "1:4", errorAt(t, err))
}

func TestCollectErrorsMapStops(t *testing.T) {
	t.Parallel()

	// A map stops at the error of a key, after the errors of the entries
	// before it.
	var v map[int]int

	err := yaml.UnmarshalWithOptions([]byte("1: x\nk: 2\n3: y\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)
	require.Len(t, all, 2)
	assert.Equal(t, "1:4", errorAt(t, all[0]))
	assert.Equal(t, "2:1", errorAt(t, all[1]))
}

func TestCollectErrorsMapMergeStops(t *testing.T) {
	t.Parallel()

	// A map stops at the merge key of a merged mapping with an error. The
	// decode does not set the map, and it drops the entries that the merge
	// read before the error.
	var v map[string]int

	err := yaml.UnmarshalWithOptions([]byte("<<: {j: 1, k: x}\nn: 2\n"), &v, yaml.CollectErrors())
	require.Error(t, err)
	assert.Equal(t, "1:15", errorAt(t, err))
	assert.Nil(t, v)
}

func TestDisallowUnknownFieldOrder(t *testing.T) {
	t.Parallel()

	// The decode names the first unknown field of the document at every
	// decode. Go-yaml names any of them, as the order of a map gives it.
	for range 300 {
		var v struct{ A int }

		err := yaml.UnmarshalWithOptions([]byte("a: 1\nb: 2\nc: 3\nd: 4\n"), &v, yaml.DisallowUnknownField())

		var unknown *up.UnknownFieldError

		require.ErrorAs(t, err, &unknown)
		require.Equal(t, `unknown field "b"`, unknown.Message)
	}
}

func TestReportUnknownField(t *testing.T) {
	t.Parallel()

	var v struct {
		H    callbackHolder[struct{ A int }] `yaml:"h"`
		Port int                             `yaml:"port"`
	}

	var fields []error

	report := yaml.ReportUnknownField(func(err error) { fields = append(fields, err) })

	// The callback of the holder reads a mapping with an unknown field and
	// does not fail. The decode returns the error of the port alone.
	err := yaml.UnmarshalWithOptions([]byte("h: {x: {a: 1, b: 2}}\nzzz: 1\nport: x\nyyy: 2\n"), &v,
		report, yaml.CollectErrors())
	require.Error(t, err)
	assert.Equal(t, "$.port", pathOf(err))
	require.NoError(t, v.H.err)

	got := make([]string, 0, len(fields))
	for _, e := range fields {
		require.ErrorAs(t, e, new(*up.UnknownFieldError))

		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	// The decode reports the fields of each struct in the order of the
	// document, after the fields of the values inside it.
	assert.Equal(t, []string{"1:15 $.h.x.b~", "2:1 $.zzz~", "4:1 $.yyy~"}, got)

	// Without CollectErrors, the errors do not carry a path.
	fields = nil

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("port: 1\nzzz: 1\n"), &v, report))
	require.Len(t, fields, 1)
	assert.Equal(t, "(no path)", pathOf(fields[0]))
}

func TestReportUnknownFieldAliases(t *testing.T) {
	t.Parallel()

	type named struct{ Name string }

	type holder struct{ In named }

	tcs := map[string]struct {
		src  string
		v    any
		want []string
	}{
		"plain alias and merge key": {
			src: "a: &x {name: n, extra: 1}\nb: *x\nc:\n  <<: *x\n",
			v:   &struct{ A, B, C named }{},
			want: []string{
				"1:17 $.a.extra~",
				"1:17 $.b.extra~",
				"1:17 $.c.extra~",
			},
		},
		"anchor that reads another anchor": {
			src: "b: &b {name: n, extra: 1}\no: &o {in: *b, more: 2}\nu: *o\n",
			v: &struct {
				B    named
				O, U holder
			}{},
			want: []string{
				"1:17 $.b.extra~",
				"1:17 $.o.in.extra~",
				"2:16 $.o.more~",
				"1:17 $.u.in.extra~",
				"2:16 $.u.more~",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var reported []string

			report := yaml.ReportUnknownField(func(err error) {
				reported = append(reported, errorAt(t, err)+" "+pathOf(err))
			})

			// Each alias that takes the value of a read anchor reports the
			// unknown fields of that anchor at its own path. A decode that
			// fails for them returns them for each alias too.
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), tc.v, report, yaml.CollectErrors()))
			assert.Equal(t, tc.want, reported)

			err := yaml.UnmarshalWithOptions([]byte(tc.src), tc.v, yaml.DisallowUnknownField(), yaml.CollectErrors())

			var all yaml.Errors

			require.ErrorAs(t, err, &all)

			rejected := make([]string, 0, len(all))
			for _, e := range all {
				rejected = append(rejected, errorAt(t, e)+" "+pathOf(e))
			}

			assert.ElementsMatch(t, tc.want, rejected)
		})
	}
}

func TestReportUnknownFieldAnyAtAlias(t *testing.T) {
	t.Parallel()

	type named struct{ Name string }

	var got struct {
		A named
		B any
		C named
	}

	var reported []string

	report := yaml.ReportUnknownField(func(err error) {
		reported = append(reported, errorAt(t, err)+" "+pathOf(err))
	})

	// Without ResolveAlias, the any field takes the struct that the first
	// field read. The struct lacks the undeclared key, so the any field
	// reports that key too.
	src := "a: &x {name: n, extra: 1}\nb: *x\nc: *x\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, report, yaml.CollectErrors()))
	assert.Equal(t, named{Name: "n"}, got.B)
	assert.Equal(t, []string{
		"1:17 $.a.extra~",
		"1:17 $.b.extra~",
		"1:17 $.c.extra~",
	}, reported)
}

// fallbackHolder decodes a mapping into a struct with an int field a
// through the callback. When that call fails, it decodes the mapping into
// a map instead, and keeps its error as passing tells it to.
type fallbackHolder struct {
	M       map[string]string
	passing string
}

func (h *fallbackHolder) UnmarshalYAML(unmarshal func(any) error) error {
	var strict struct {
		A int `yaml:"a"`
	}

	err := unmarshal(&strict)
	if err == nil {
		return nil
	}

	switch h.passing {
	case "unchanged":
		return err
	case "wrapped":
		return fmt.Errorf("strict: %w", err)
	}

	return unmarshal(&h.M)
}

func TestReportUnknownFieldCallbackFails(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		passing string
		err     bool
		want    []string
	}{
		"unmarshaler that reads the value another way": {
			want: []string{},
		},
		"unmarshaler that returns the error of the call": {
			passing: "unchanged",
			err:     true,
			want:    []string{"1:11 $.v.b~"},
		},
		"unmarshaler that wraps the error of the call": {
			passing: "wrapped",
			err:     true,
			want:    []string{},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reported := []string{}

			report := yaml.ReportUnknownField(func(err error) {
				reported = append(reported, errorAt(t, err)+" "+pathOf(err))
			})

			v := struct{ V fallbackHolder }{V: fallbackHolder{passing: tc.passing}}

			// The call of the callback fails for its value of a. The decode
			// reports the unknown field b of that call only when the
			// unmarshaler returns the error of the call unchanged.
			err := yaml.UnmarshalWithOptions([]byte("v: {a: q, b: r}\n"), &v, report, yaml.CollectErrors())
			if tc.err {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"a": "q", "b": "r"}, v.V.M)
			}

			assert.Equal(t, tc.want, reported)
		})
	}
}

func TestAllowUnknownField(t *testing.T) {
	t.Parallel()

	type item struct {
		Name string `yaml:"name"`
	}

	type target struct {
		Kind  string `yaml:"kind"`
		Items []item `yaml:"items"`
		Again item   `yaml:"again"`
	}

	// The note of the first item sits in an anchor that the alias of again
	// reads. The note of the second item has the name of an allowed key at
	// another place.
	src := []byte(strings.Join([]string{
		"kind: x",
		"x-note: allowed at the root",
		"items:",
		"  - &i {name: a, note: allowed in the anchor}",
		"  - {name: b, note: not allowed}",
		"again: *i",
		"",
	}, "\n"))

	var asked []string

	allow := yaml.AllowUnknownField(func(key ast.Node, name string) bool {
		pos := key.GetToken().Position
		asked = append(asked, fmt.Sprintf("%d:%d %s", pos.Line, pos.Column, name))

		return pos.Line == 2 || pos.Line == 4
	})

	var v target

	err := yaml.UnmarshalWithOptions(src, &v, yaml.DisallowUnknownField(), allow, yaml.CollectErrors())

	// The decode fails for the one key that the function does not allow.
	require.ErrorAs(t, err, new(*up.UnknownFieldError))
	require.NotErrorAs(t, err, new(yaml.Errors))
	assert.Equal(t, "5:15", errorAt(t, err))
	assert.Equal(t, "$.items[1].note~", pathOf(err))

	// The decode asks about the fields of a struct after those of the
	// structs inside it. The alias takes the value of its anchor and does
	// not ask again.
	assert.Equal(t, []string{"4:18 note", "5:15 note", "2:1 x-note"}, asked)

	// A decode that reports unknown fields does not report an allowed one.
	var reported []string

	report := yaml.ReportUnknownField(func(err error) {
		reported = append(reported, errorAt(t, err)+" "+pathOf(err))
	})

	require.NoError(t, yaml.UnmarshalWithOptions(src, &v, report, allow, yaml.CollectErrors()))
	assert.Equal(t, []string{"5:15 $.items[1].note~"}, reported)

	// A prefix of AllowFieldPrefixes accepts a key before the function.
	asked = nil

	err = yaml.UnmarshalWithOptions(src, &v, yaml.DisallowUnknownField(), allow,
		yaml.AllowFieldPrefixes("x-"), yaml.CollectErrors())
	require.ErrorAs(t, err, new(*up.UnknownFieldError))
	assert.Equal(t, []string{"4:18 note", "5:15 note"}, asked)
}

func TestCollectErrorsInlineMapOrder(t *testing.T) {
	t.Parallel()

	// The mapping of an inline map holds its entries in the order of the
	// document, so the errors at one position come in that order at every
	// decode.
	const src = "x: &x abc\nb: *x\nc: *x\na: *x\n"

	for range 50 {
		var v struct {
			Rest map[string]int `yaml:",inline"`
			X    string         `yaml:"x"`
		}

		err := yaml.UnmarshalWithOptions([]byte(src), &v, yaml.CollectErrors())

		var all yaml.Errors

		require.ErrorAs(t, err, &all)

		got := make([]string, 0, len(all))
		for _, e := range all {
			got = append(got, errorAt(t, e)+" "+pathOf(e))
		}

		require.Equal(t, []string{"1:7 $.x", "1:7 $.b", "1:7 $.c", "1:7 $.a"}, got)
	}
}

// pathOf returns the path of a PathError in err, with "~" after the name
// of a key, or "(no path)". A key without a name reads "(unnamed)". The
// step of an inline alias field reads "(merge)".
func pathOf(err error) string {
	located, ok := errors.AsType[*yaml.PathError](err)
	if !ok {
		return "(no path)"
	}

	var b strings.Builder

	b.WriteString("$")

	for _, step := range located.Path {
		switch {
		case step.Merge:
			b.WriteString(".(merge)")
		case step.IsIndex:
			fmt.Fprintf(&b, "[%d]", step.Index)
		case step.Unnamed && step.IsKey:
			b.WriteString(".(unnamed)~")
		case step.Unnamed:
			b.WriteString(".(unnamed)")
		case step.IsKey:
			fmt.Fprintf(&b, ".%s~", step.Key)
		default:
			fmt.Fprintf(&b, ".%s", step.Key)
		}
	}

	return b.String()
}

func TestCollectErrorsPathOfEachUse(t *testing.T) {
	t.Parallel()

	type srv struct {
		Env  map[string]int `yaml:"env"`
		Tags []string       `yaml:"tags"`
		Port int            `yaml:"port"`
	}

	var v struct {
		ByKey map[string]srv `yaml:"byKey"`
		Base  srv            `yaml:"base"`
		A     srv            `yaml:"a"`
		C     srv            `yaml:"c"`
		List  []srv          `yaml:"list"`
	}

	const src = `base: &b {port: x, env: {LOG: info}}
a: *b
c: {<<: *b, tags: {}}
list: [*b, {port: 1}, {port: y}]
byKey: {k: *b}
`

	err := yaml.UnmarshalWithOptions([]byte(src), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	// Each use of the anchor gives an error at the position of the anchor,
	// in the order of the fields at one position.
	assert.Equal(t, []string{
		"1:17 $.byKey.k.port",
		"1:17 $.base.port",
		"1:17 $.a.port",
		"1:17 $.c.port",
		"1:17 $.list[0].port",
		"1:31 $.byKey.k.env.LOG",
		"1:31 $.base.env.LOG",
		"1:31 $.a.env.LOG",
		"1:31 $.c.env.LOG",
		"1:31 $.list[0].env.LOG",
		"3:19 $.c.tags",
		"4:30 $.list[2].port",
	}, got)
}

func TestCollectErrorsPathBelowInterface(t *testing.T) {
	t.Parallel()

	// The decoder reads a value of an interface type without a Go value for
	// each value inside it, and the error still has the steps to the tag.
	var v any

	err := yaml.UnmarshalWithOptions([]byte("i: [{k: !!int foo}]\n"), &v, yaml.CollectErrors())
	require.Error(t, err)
	assert.Equal(t, "$.i[0].k", pathOf(err))
}

func TestCollectErrorsPathOfInlineAlias(t *testing.T) {
	t.Parallel()

	// An inline alias field adds the step of the merge that it reads, also
	// for an unknown field that a later alias of the anchor reports again.
	// Another inline field does not add a step.
	type Base struct {
		Port int `yaml:"port"`
	}

	type mid struct {
		B *Base `yaml:",omitempty,inline,alias"`
	}

	var v struct {
		X any `yaml:"x"`
		E mid `yaml:"e"`
		I struct {
			M *mid `yaml:",omitempty,inline,alias"`
		} `yaml:"i"`
		J mid `yaml:"j"`
		K struct {
			Base `yaml:",inline"`
		} `yaml:"k"`
	}

	const src = `x: &x {port: 1, no: 2}
e: &e {<<: *x}
i: {<<: *e}
j: *e
k: {<<: {port: b}}
`

	err := yaml.UnmarshalWithOptions([]byte(src), &v, yaml.CollectErrors(), yaml.DisallowUnknownField())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	assert.Equal(t, []string{
		"1:17 $.e.(merge).no~",
		"1:17 $.i.(merge).(merge).no~",
		"1:17 $.j.(merge).no~",
		"5:16 $.k.port",
	}, got)
}

func TestCollectErrorsPathOfKeys(t *testing.T) {
	t.Parallel()

	var v struct {
		Items []struct {
			Name string  `yaml:"name"`
			When failing `yaml:"when"`
		} `yaml:"items"`
		Keys map[int]int `yaml:"keys"`
	}

	err := yaml.UnmarshalWithOptions([]byte("items:\n  - {name: a, nme: b, when: 1}\nkeys: {x: 1}\n"), &v,
		yaml.DisallowUnknownField(), yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, pathOf(e))
	}

	assert.Equal(t, []string{"$.items[0].nme~", "$.items[0].when", "$.keys.x~"}, got)

	// Without CollectErrors, the error does not carry a path.
	err = yaml.Unmarshal([]byte("items:\n  - {name: [1]}\n"), &v)

	//nolint:errorlint // The test checks the type of the error itself.
	_, bare := err.(*up.TypeError)
	assert.True(t, bare, "%T", err)
}

// withoutNodes returns a copy of steps without the node of each step.
func withoutNodes(steps []yaml.Step) []yaml.Step {
	steps = slices.Clone(steps)
	for i := range steps {
		steps[i].Node = nil
	}

	return steps
}

func TestCollectErrorsPathOfAnchoredOrTaggedKey(t *testing.T) {
	t.Parallel()

	// The path names a key with an anchor or a tag by its text.
	tcs := map[string]struct {
		input string
	}{
		"anchored key":      {input: "&a 3: 1\n"},
		"tagged key":        {input: "!!int 3: 1\n"},
		"anchored flow key": {input: "{&a 3: 1}\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v map[bool]int

			err := yaml.UnmarshalWithOptions([]byte(tc.input), &v, yaml.CollectErrors())

			located, ok := errors.AsType[*yaml.PathError](err)
			require.True(t, ok, "%T: %v", err, err)
			assert.Equal(t, []yaml.Step{{Key: "3", IsKey: true}}, withoutNodes(located.Path))
		})
	}
}

func TestCollectErrorsPathOfAliasKey(t *testing.T) {
	t.Parallel()

	// The path names an alias key by the text of the node of its anchor.
	t.Run("alias key", func(t *testing.T) {
		t.Parallel()

		var v map[string]map[int]int

		err := yaml.UnmarshalWithOptions([]byte("a: &k 3\nb:\n  *k : [1]\n"), &v, yaml.CollectErrors())

		all, ok := errors.AsType[yaml.Errors](err)
		require.True(t, ok, "%T: %v", err, err)
		require.Len(t, all, 2)

		located, ok := errors.AsType[*yaml.PathError](all[1])
		require.True(t, ok, "%T: %v", all[1], all[1])
		assert.Equal(t, []yaml.Step{{Key: "b"}, {Key: "3"}}, withoutNodes(located.Path))
	})

	// An alias key inside its own anchor does not have a name, because the
	// anchor holds a collection.
	t.Run("alias key inside its anchor", func(t *testing.T) {
		t.Parallel()

		var v map[string]map[string]int

		err := yaml.UnmarshalWithOptions([]byte("a: &k {*k : [1]}\n"), &v, yaml.CollectErrors())

		located, ok := errors.AsType[*yaml.PathError](err)
		require.True(t, ok, "%T: %v", err, err)
		assert.Equal(t, []yaml.Step{{Key: "a"}, {Unnamed: true}}, withoutNodes(located.Path))
	})
}

func TestCollectErrorsPathInsideCallback(t *testing.T) {
	t.Parallel()

	// A value that decodes itself through the callback reports the errors
	// below it, each with its own path from the node of the decode.
	var v struct {
		L []callbackHolder[struct{ A, B int }] `yaml:"l"`
	}

	err := yaml.UnmarshalWithOptions([]byte("l:\n  - x: {a: p, b: q}\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	assert.Equal(t, []string{"2:12 $.l[0].x.a", "2:18 $.l[0].x.b"}, got)
}

func TestCollectErrorsPathOfArray(t *testing.T) {
	t.Parallel()

	// Each element of an array has the index of its place in the sequence,
	// after an element that does not decode too.
	var v struct {
		X [3]time.Duration `yaml:"x"`
	}

	err := yaml.UnmarshalWithOptions([]byte("x: [a, soon, later]\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	assert.Equal(t, []string{"1:5 $.x[0]", "1:8 $.x[1]", "1:14 $.x[2]"}, got)
}

func TestCollectErrorsLongArray(t *testing.T) {
	t.Parallel()

	// A sequence with more elements than its array gives one error, at the
	// first element that does not fit, and the decode reads the fields
	// after it.
	var v struct {
		X [2]int `yaml:"x"`
		N int    `yaml:"n"`
	}

	err := yaml.UnmarshalWithOptions([]byte("x: [1, 2, 3, 4]\nn: a\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e))
	}

	assert.Equal(t, []string{"1:11 $.x[2]", "2:4 $.n"}, got)
}

func TestCollectErrorsInterfaceWithMethods(t *testing.T) {
	t.Parallel()

	// An interface with methods rejects a value whose Go type lacks them,
	// and the decode reads the fields after it. Go-yaml panics there.
	var v struct {
		V fmt.Stringer `yaml:"v"`
		N int          `yaml:"n"`
	}

	err := yaml.UnmarshalWithOptions([]byte("v: 5\nn: x\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+errorMessage(e))
	}

	assert.Equal(t, []string{
		"1:4 cannot unmarshal uint64 into Go struct field .V of type fmt.Stringer",
		"2:4 cannot unmarshal string into Go struct field .N of type int",
	}, got)
	assert.Nil(t, v.V)
}

func TestCollectErrorsInlineFieldWithoutMapping(t *testing.T) {
	t.Parallel()

	type outer[T any] struct {
		V T `yaml:",inline"`
	}

	// The rejection of an inline field that cannot hold a mapping names the
	// mapping of the struct. Go-yaml does not give it a token.
	tcs := map[string]struct {
		target any
		input  string
		want   string
	}{
		"integer": {
			target: &struct {
				S outer[int] `yaml:"s"`
			}{},
			input: "s: {n: 1}\n",
			want:  "1:4 cannot unmarshal map[string]interface {} into Go struct field .S of type int",
		},
		"sequence": {
			target: &struct {
				S outer[[]int] `yaml:"s"`
			}{},
			input: "s: {n: 1}\n",
			want:  "1:4 mapping was used where sequence is expected",
		},
		"explicit key": {
			target: &struct {
				S outer[int] `yaml:"s"`
			}{},
			input: "s:\n  ? n\n  : 1\n",
			want:  "2:3 cannot unmarshal map[string]interface {} into Go struct field .S of type int",
		},
		"inline field of an inline struct": {
			target: &struct {
				S outer[outer[int]] `yaml:"s"`
			}{},
			input: "s: {n: 1}\n",
			want:  "1:4 cannot unmarshal map[string]interface {} into Go struct field .S of type int",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := yaml.UnmarshalWithOptions([]byte(tc.input), tc.target, yaml.CollectErrors())
			require.Error(t, err)
			assert.Equal(t, tc.want, errorAt(t, err)+" "+errorMessage(err))
		})
	}
}

func TestCollectErrorsInlineMapKey(t *testing.T) {
	t.Parallel()

	type outer struct {
		M map[int]int `yaml:",inline"`
	}

	type nested struct {
		In outer `yaml:",inline"`
	}

	// The map reads the key nodes of the document, so the rejection of a
	// key names its place. Go-yaml does not give it a token.
	tcs := map[string]struct {
		target any
		input  string
		want   string
	}{
		"plain": {
			target: &outer{},
			input:  "n: 1\n",
			want:   "1:1 $.n~",
		},
		"later key of a block mapping": {
			target: &struct{ S outer }{},
			input:  "a: 1\ns:\n  ? 'n'\n  : 1\n",
			want:   "3:5 $.s.n~",
		},
		"literal": {
			target: &outer{},
			input:  "? |-\n  n\n: 1\n",
			want:   "1:3 $.n~",
		},
		"inline map of an inline struct": {
			target: &nested{},
			input:  "{n: 1}\n",
			want:   "1:2 $.n~",
		},
		"merged entry": {
			target: &struct{ S outer }{},
			input:  "a: &a {n: 1}\ns: {<<: *a}\n",
			want:   "1:8 $.s.n~",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := yaml.UnmarshalWithOptions([]byte(tc.input), tc.target, yaml.CollectErrors())
			require.Error(t, err)
			assert.Equal(t, tc.want, errorAt(t, err)+" "+pathOf(err))
		})
	}
}

// decodeInlineMap decodes input into a struct that holds a map with keys of
// type K inline, into one that holds that struct inline, and into the map
// itself. It checks that the maps are equal, and returns the map.
func decodeInlineMap[K comparable](t *testing.T, input string, opts ...yaml.DecodeOption) map[K]int {
	t.Helper()

	type outer struct {
		V map[K]int `yaml:",inline"`
	}

	var (
		inline outer
		nested struct {
			In outer `yaml:",inline"`
		}
		alone map[K]int
	)

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &alone, opts...))
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &inline, opts...))
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &nested, opts...))
	assert.Equal(t, alone, inline.V)
	assert.Equal(t, alone, nested.In.V)

	return inline.V
}

func TestUnmarshalInlineMapKeys(t *testing.T) {
	t.Parallel()

	// An inline map reads its keys as the same map does in a field that is
	// not inline. Go-yaml hands an unmarshaler of a key empty text, and a
	// node whose String method panics.
	tcs := map[string]struct {
		input string
		// The keys as an UnmarshalText method and as an UnmarshalYAML
		// method get them, with their values.
		text map[textValue]int
		yaml map[bytesValue]int
	}{
		"block mapping": {
			input: "text: 1\nn: 2\n",
			text:  map[textValue]int{{"text"}: 1, {"n"}: 2},
			yaml:  map[bytesValue]int{{"text"}: 1, {"n"}: 2},
		},
		"one key": {
			input: "{n: 1}\n",
			text:  map[textValue]int{{"n"}: 1},
			yaml:  map[bytesValue]int{{"n"}: 1},
		},
		"quoted keys": {
			input: "'a b': 1\n\"5\": 2\n",
			text:  map[textValue]int{{"a b"}: 1, {"5"}: 2},
			yaml:  map[bytesValue]int{{"'a b'"}: 1, {`"5"`}: 2},
		},
		"explicit key": {
			input: "? n\n: 1\n",
			text:  map[textValue]int{{"n"}: 1},
			yaml:  map[bytesValue]int{{"n\n"}: 1},
		},
		"tagged key": {
			input: "!!str 5: 1\n",
			text:  map[textValue]int{{"5"}: 1},
			yaml:  map[bytesValue]int{{"!!str 5"}: 1},
		},
		"anchored key": {
			input: "&a n: 1\nm: 2\n",
			text:  map[textValue]int{{"n"}: 1, {"m"}: 2},
			yaml:  map[bytesValue]int{{"n"}: 1, {"m"}: 2},
		},
		"alias key": {
			input: "&a n: 1\n<<: {&b m: 2}\n? *b\n: 3\n",
			text:  map[textValue]int{{"n"}: 1, {"m"}: 3},
			yaml:  map[bytesValue]int{{"n"}: 1, {"m"}: 3},
		},
		"merge": {
			input: "<<: [{a: 1, b: 1}, {b: 2, c: 2}]\na: 3\n",
			text:  map[textValue]int{{"a"}: 3, {"b"}: 1, {"c"}: 2},
			yaml:  map[bytesValue]int{{"a"}: 3, {"b"}: 1, {"c"}: 2},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.DisallowUnknownField()}} {
				assert.Equal(t, tc.text, decodeInlineMap[textValue](t, tc.input, opts...))
				assert.Equal(t, tc.yaml, decodeInlineMap[bytesValue](t, tc.input, opts...))

				// The helper compares each of these with the map alone.
				assert.Len(t, decodeInlineMap[nodeValue](t, tc.input, opts...), len(tc.text))
				assert.Len(t, decodeInlineMap[anyValue](t, tc.input, opts...), len(tc.text))
				assert.Len(t, decodeInlineMap[bytesByCallback](t, tc.input, opts...), len(tc.text))
				assert.Len(t, decodeInlineMap[string](t, tc.input, opts...), len(tc.text))
				assert.Len(t, decodeInlineMap[any](t, tc.input, opts...), len(tc.text))
			}
		})
	}

	t.Run("node of the key", func(t *testing.T) {
		t.Parallel()

		body := parseBody(t, "n: 1\n")
		mapping, ok := body.(*ast.MappingNode)
		require.True(t, ok)

		var v struct {
			V map[heldNode]int `yaml:",inline"`
		}

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, &v))
		assert.Equal(t, map[heldNode]int{{node: mapping.Values[0].Key}: 1}, v.V)
	})
}

// bytesByCallback decodes itself through the callback of an
// InterfaceUnmarshaler into a [bytesValue], and holds its text.
type bytesByCallback struct{ s string }

func (c *bytesByCallback) UnmarshalYAML(unmarshal func(any) error) error {
	var b bytesValue

	err := unmarshal(&b)
	c.s = b.s

	return err
}

func TestUnmarshalInlineFieldText(t *testing.T) {
	t.Parallel()

	type outer[T any] struct {
		V T `yaml:",inline"`
		N int
	}

	bytesText := func(input string) (string, error) {
		var v struct {
			X any
			S outer[bytesValue]
		}

		err := yaml.Unmarshal([]byte(input), &v)

		return v.S.V.s, err
	}

	// An inline field reads the mapping of the struct. Its unmarshaler gets
	// the text of that mapping, as the unmarshaler of a field that is not
	// inline gets the text of its node. Go-yaml hands it empty text.
	tcs := map[string]struct {
		decode func(input string) (string, error)
		input  string
		want   string
	}{
		"block mapping": {
			decode: bytesText,
			input:  "s:\n  n: 1\n  m: b\n",
			want:   "n: 1\nm: b",
		},
		"flow mapping": {
			decode: bytesText,
			input:  "s: {n: 1}\n",
			want:   "{n: 1}",
		},
		"empty mapping": {
			decode: bytesText,
			input:  "s: {}\n",
			want:   "{}",
		},
		"explicit key": {
			decode: bytesText,
			input:  "s:\n  ? n\n  : 1\n",
			want:   "? n\n: 1",
		},
		"tagged mapping": {
			decode: bytesText,
			input:  "s: !t {n: 1}\n",
			want:   "!t {n: 1}",
		},
		"alias of a mapping": {
			decode: bytesText,
			input:  "x: &a {n: 1}\ns: *a\n",
			want:   "{n: 1}",
		},
		"alias in the mapping": {
			decode: bytesText,
			input:  "x: &a 2\ns: {n: 1, m: *a}\n",
			want:   "{n: 1, m: 2}",
		},
		"merge key": {
			decode: bytesText,
			input:  "x: &a {n: 1}\ns:\n  <<: *a\n  m: 2\n",
			want:   "<<: {n: 1}\nm: 2",
		},
		"root": {
			decode: func(input string) (string, error) {
				var v outer[bytesValue]

				err := yaml.Unmarshal([]byte(input), &v)

				return v.V.s, err
			},
			input: "n: 1\n",
			want:  "n: 1",
		},
		"pointer": {
			decode: func(input string) (string, error) {
				var v outer[*bytesValue]

				err := yaml.Unmarshal([]byte(input), &v)

				return v.V.s, err
			},
			input: "n: 1\n",
			want:  "n: 1",
		},
		"inline field of an inline struct": {
			decode: func(input string) (string, error) {
				var v outer[outer[bytesValue]]

				err := yaml.Unmarshal([]byte(input), &v)

				return v.V.V.s, err
			},
			input: "n: 1\n",
			want:  "n: 1",
		},
		"callback of an inline field": {
			decode: func(input string) (string, error) {
				var v outer[bytesByCallback]

				err := yaml.Unmarshal([]byte(input), &v)

				return v.V.s, err
			},
			input: "n: 1\n",
			want:  "n: 1",
		},
		"function from CustomUnmarshaler": {
			decode: func(input string) (string, error) {
				var v outer[customReparsed]

				var got string

				err := yaml.UnmarshalWithOptions([]byte(input), &v,
					yaml.CustomUnmarshaler(func(_ *customReparsed, b []byte) error {
						got = string(b)

						return nil
					}))

				return got, err
			},
			input: "n: 1\n",
			want:  "n: 1",
		},
		"UnmarshalJSON method": {
			decode: func(input string) (string, error) {
				var v outer[mergedJSONValue]

				err := yaml.UnmarshalWithOptions([]byte(input), &v, yaml.UseJSONUnmarshaler())

				return v.V.s, err
			},
			input: "n: 1\n",
			want:  `{"n": 1}`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.decode(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("UnmarshalText method", func(t *testing.T) {
		t.Parallel()

		var v struct {
			V textValue `yaml:",inline"`
		}

		err := yaml.UnmarshalWithOptions([]byte("n: 1\n"), &v, yaml.CollectErrors())
		require.Error(t, err)
		assert.Equal(t,
			"1:2 cannot unmarshal map[string]interface {} into Go struct field .V of type string",
			errorAt(t, err)+" "+errorMessage(err))
		assert.Empty(t, v.V.s)
	})
}

// heldNode decodes itself from a node, and holds that node.
type heldNode struct{ node ast.Node }

func (h *heldNode) UnmarshalYAML(node ast.Node) error {
	h.node = node

	return nil
}

// heldNodeContext is a [heldNode] whose UnmarshalYAML method also takes a
// context.
type heldNodeContext struct{ node ast.Node }

func (h *heldNodeContext) UnmarshalYAML(_ context.Context, node ast.Node) error {
	h.node = node

	return nil
}

// nodeByCallback decodes itself through the callback of an
// InterfaceUnmarshaler into an [ast.Node], and holds that node.
type nodeByCallback struct{ node ast.Node }

func (n *nodeByCallback) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal(&n.node)
}

func TestUnmarshalInlineFieldNode(t *testing.T) {
	t.Parallel()

	type outer[T any] struct {
		V T `yaml:",inline"`
		N int
	}

	decode := func(t *testing.T, body ast.Node, v any) {
		t.Helper()

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, v))
	}

	// An inline field reads the mapping of the struct. So it gets the node
	// that the struct decodes from, as a field that is not inline gets the
	// node of its value. Go-yaml gives it a mapping of its own, whose
	// String method panics.
	targets := map[string]func(t *testing.T, body ast.Node) ast.Node{
		"node unmarshaler": func(t *testing.T, body ast.Node) ast.Node {
			t.Helper()

			var v struct{ S outer[heldNode] }

			decode(t, body, &v)

			return v.S.V.node
		},
		"node unmarshaler with a context": func(t *testing.T, body ast.Node) ast.Node {
			t.Helper()

			var v struct{ S outer[*heldNodeContext] }

			decode(t, body, &v)

			return v.S.V.node
		},
		"callback into a node": func(t *testing.T, body ast.Node) ast.Node {
			t.Helper()

			var v struct{ S outer[nodeByCallback] }

			decode(t, body, &v)

			return v.S.V.node
		},
		"node interface": func(t *testing.T, body ast.Node) ast.Node {
			t.Helper()

			var v struct{ S outer[ast.Node] }

			decode(t, body, &v)

			return v.S.V
		},
		"inline field of an inline struct": func(t *testing.T, body ast.Node) ast.Node {
			t.Helper()

			var v struct{ S outer[outer[heldNode]] }

			decode(t, body, &v)

			return v.S.V.V.node
		},
	}

	tcs := map[string]struct {
		input string
		want  string
		// Whether the struct decodes from the node under an anchor.
		anchored bool
	}{
		"block mapping": {
			input: "s:\n  n: 1 # c\n  m: b\n",
			want:  "  n: 1 # c\n  m: b",
		},
		"flow mapping": {
			input: "s: {n: 1, m: b}\n",
			want:  "{n: 1, m: b}",
		},
		"tagged mapping": {
			input: "s: !t {n: 1}\n",
			want:  "!t {n: 1}",
		},
		"merge key": {
			input: "s: {<<: {n: 1}, m: 2}\n",
			want:  "{<<: {n: 1}, m: 2}",
		},
		"anchored mapping": {
			input:    "s: &a {n: 1}\n",
			want:     "{n: 1}",
			anchored: true,
		},
	}

	for name, tc := range tcs {
		for targetName, target := range targets {
			t.Run(name+"/"+targetName, func(t *testing.T) {
				t.Parallel()

				body := parseBody(t, tc.input)
				mapping, ok := body.(*ast.MappingNode)
				require.True(t, ok)

				want := mapping.Values[0].Value

				if tc.anchored {
					anchor, ok := want.(*ast.AnchorNode)
					require.True(t, ok)

					want = anchor.Value
				}

				got := target(t, body)
				require.NotNil(t, got)
				assert.Equal(t, tc.want, got.String())
				assert.Same(t, want, got)
			})
		}
	}

	t.Run("mapping node", func(t *testing.T) {
		t.Parallel()

		body := parseBody(t, "!t {n: 1}\n")
		tag, ok := body.(*ast.TagNode)
		require.True(t, ok)

		var pointed outer[*ast.MappingNode]

		decode(t, body, &pointed)
		assert.Same(t, tag.Value, pointed.V)

		var copied outer[ast.MappingNode]

		decode(t, body, &copied)
		assert.Equal(t, tag.Value, &copied.V)
		assert.Equal(t, "{n: 1}", copied.V.String())

		var tagged outer[*ast.TagNode]

		decode(t, body, &tagged)
		assert.Same(t, tag, tagged.V)
	})

	// The struct names keys that are also the names of Go fields of an
	// [ast.MappingNode]. A read of those keys does not change the node.
	t.Run("mapping node beside its field names", func(t *testing.T) {
		t.Parallel()

		type named[T any] struct {
			V      T `yaml:",inline"`
			Values int
			Start  int
		}

		const input = "{values: 1, start: 2}"

		body := parseBody(t, input)

		var pointed named[*ast.MappingNode]

		decode(t, body, &pointed)
		assert.Equal(t, input, pointed.V.String())
		assert.Equal(t, input, body.String())
		assert.Equal(t, 1, pointed.Values)
		assert.Equal(t, 2, pointed.Start)

		var copied named[ast.MappingNode]

		decode(t, body, &copied)
		assert.Equal(t, input, copied.V.String())
	})
}

// exportedText decodes itself from text, and holds that text in an exported
// field.
type exportedText struct{ Text string }

func (e *exportedText) UnmarshalYAML(p []byte) error {
	e.Text = string(p)

	return nil
}

// plainText has the field of [exportedText] but not its method.
type plainText struct{ Text string }

func TestUnmarshalInlineFieldNamedTwice(t *testing.T) {
	t.Parallel()

	type outer[T any] struct {
		V    T `yaml:",inline"`
		Text int
	}

	const (
		input = "text: 1\nn: 2\n"
		held  = "text: 1\nn: 2"
	)

	custom := yaml.CustomUnmarshaler(func(p *plainText, text []byte) error {
		p.Text = string(text)

		return nil
	})

	start := yaml.StartValue(func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} })

	// The outer struct names a key that is also the name of the Go field of
	// the inline struct. When the inline struct decodes itself, the field
	// keeps what the unmarshaler stored. Go-yaml sets it to zero.
	tcs := map[string]struct {
		got  any
		want any
		opts []yaml.DecodeOption
	}{
		"struct that decodes itself": {
			got:  &outer[exportedText]{},
			want: &outer[exportedText]{V: exportedText{Text: held}, Text: 1},
		},
		"pointer to a struct that decodes itself": {
			got:  &outer[*exportedText]{},
			want: &outer[*exportedText]{V: &exportedText{Text: held}, Text: 1},
		},
		"struct that decodes itself over a start value": {
			got:  &outer[exportedText]{V: exportedText{Text: "start"}},
			want: &outer[exportedText]{V: exportedText{Text: held}, Text: 1},
			opts: []yaml.DecodeOption{start},
		},
		"struct with a custom unmarshaler": {
			got:  &outer[plainText]{},
			want: &outer[plainText]{V: plainText{Text: held}, Text: 1},
			opts: []yaml.DecodeOption{custom},
		},
		"struct that the decoder reads by key": {
			got:  &outer[plainText]{},
			want: &outer[plainText]{Text: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), tc.got, tc.opts...))
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

func TestUnmarshalInlineFieldNamedLikeKey(t *testing.T) {
	t.Parallel()

	type valueFirst struct {
		V map[string]int `yaml:",inline"`
		X int            `yaml:"v"`
	}

	type keyFirst struct {
		X int            `yaml:"v"`
		V map[string]int `yaml:",inline"`
	}

	type twoInline struct {
		A map[string]int `yaml:"n,inline"`
		B plainText      `yaml:"n,inline"`
	}

	type inner struct {
		V *plainText `yaml:",inline"`
		X int        `yaml:"v"`
	}

	type outer struct {
		Inner inner `yaml:",inline"`
	}

	type anchor struct {
		V *plainText `yaml:",inline,alias"`
		X int        `yaml:"v"`
	}

	type repeated struct {
		V map[string]int `yaml:",inline"`
		X int            `yaml:"v"`
		Y int            `yaml:"v"`
	}

	// The name of an inline field is also the key of another field. The
	// inline field does not read a key of its own name, so both fields
	// decode. Go-yaml refuses such a struct.
	tcs := map[string]struct {
		got   any
		want  any
		input string
		err   string
	}{
		"inline field before the key": {
			input: "v: 1\nw: 2\n",
			got:   &valueFirst{},
			want:  &valueFirst{V: map[string]int{"v": 1, "w": 2}, X: 1},
		},
		"inline field after the key": {
			input: "v: 1\nw: 2\n",
			got:   &keyFirst{},
			want:  &keyFirst{X: 1, V: map[string]int{"v": 1, "w": 2}},
		},
		"two inline fields": {
			input: "{}\n",
			got:   &twoInline{},
			want:  &twoInline{A: map[string]int{}},
		},
		"inside an inline struct": {
			input: "v: 1\ntext: a\n",
			got:   &outer{},
			want:  &outer{Inner: inner{V: &plainText{Text: "a"}, X: 1}},
		},
		"inline alias field": {
			input: "<<: *base\nv: 1\n",
			got:   &anchor{},
			want:  &anchor{V: &plainText{Text: "a"}, X: 1},
		},
		"two fields that read one key": {
			input: "v: 1\n",
			got:   &repeated{},
			err:   "duplicated struct field name v",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, up.Unmarshal([]byte("{}"), tc.got), "duplicated struct field name")

			err := yaml.UnmarshalWithOptions(
				[]byte(tc.input),
				tc.got,
				yaml.ReferenceReaders(strings.NewReader("base: &base {text: a}\n")),
			)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

func TestUnmarshalNestedInlineFieldNamedTwice(t *testing.T) {
	t.Parallel()

	type middle[T any] struct {
		V T `yaml:",inline"`
	}

	type outer[T any] struct {
		Middle middle[T] `yaml:",inline"`
		V      int
	}

	type outerPointer[T any] struct {
		Middle *middle[T] `yaml:",inline"`
		V      int
	}

	const (
		input = "v: 1\ntext: a\n"
		held  = "v: 1\ntext: a"
	)

	start := yaml.StartValue(func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} })

	// The outer struct names a key that is also the name of the inline field
	// of the inline struct. That field does not read a key of its own name,
	// so it keeps what it decoded. Go-yaml sets it to zero.
	tcs := map[string]struct {
		got  any
		want any
		opts []yaml.DecodeOption
	}{
		"struct that decodes itself": {
			got:  &outer[exportedText]{},
			want: &outer[exportedText]{Middle: middle[exportedText]{V: exportedText{Text: held}}, V: 1},
		},
		"struct that decodes itself over a start value": {
			got:  &outer[exportedText]{Middle: middle[exportedText]{V: exportedText{Text: "start"}}},
			want: &outer[exportedText]{Middle: middle[exportedText]{V: exportedText{Text: held}}, V: 1},
			opts: []yaml.DecodeOption{start},
		},
		"struct that the decoder reads by key": {
			got:  &outer[plainText]{},
			want: &outer[plainText]{Middle: middle[plainText]{V: plainText{Text: "a"}}, V: 1},
		},
		"map": {
			got: &outer[map[string]any]{},
			want: &outer[map[string]any]{
				Middle: middle[map[string]any]{V: map[string]any{"v": uint64(1), "text": "a"}},
				V:      1,
			},
		},
		"field of a pointer to a struct": {
			got:  &outerPointer[plainText]{},
			want: &outerPointer[plainText]{Middle: &middle[plainText]{V: plainText{Text: "a"}}, V: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), tc.got, tc.opts...))
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

// callsByCallback decodes itself through one call of the callback for each
// target that targets returns. It returns the error of the last call.
type callsByCallback struct {
	targets func() []any
}

func (c *callsByCallback) UnmarshalYAML(unmarshal func(any) error) error {
	var err error

	for _, target := range c.targets() {
		err = unmarshal(target)
	}

	return err
}

func TestUnmarshalInlineFieldUnknownFields(t *testing.T) {
	t.Parallel()

	type named struct{ N int }

	type outer[T any] struct {
		V T `yaml:",inline"`
		M int
	}

	calls := func(targets func() []any) any {
		return &outer[*callsByCallback]{V: &callsByCallback{targets: targets}}
	}

	// The keys that an inline field reads are not unknown fields of the
	// struct that holds it. A type that decodes itself reads every key,
	// except where it decodes a struct through the callback. It then reads
	// the keys of the struct, even when it decodes a map too. Go-yaml
	// compares the keys with the Go fields of the type instead.
	tcs := map[string]struct {
		v    any
		opts []yaml.DecodeOption
		src  string
		want []string
		err  bool
	}{
		"bytes": {
			v: &outer[bytesValue]{},
		},
		"pointer": {
			v: &outer[*bytesValue]{},
		},
		"inline field of an inline struct": {
			v: &outer[outer[bytesValue]]{},
		},
		"function from CustomUnmarshaler": {
			v: &outer[customReparsed]{},
			opts: []yaml.DecodeOption{
				yaml.CustomUnmarshaler(func(*customReparsed, []byte) error { return nil }),
			},
		},
		"UnmarshalJSON method": {
			v:    &outer[mergedJSONValue]{},
			opts: []yaml.DecodeOption{yaml.UseJSONUnmarshaler()},
		},
		"callback into bytes": {
			v: &outer[bytesByCallback]{},
		},
		"no call of the callback": {
			v: calls(func() []any { return nil }),
		},
		"callback into a map": {
			v: calls(func() []any { return []any{&map[string]int{}} }),
		},
		"callback into a struct": {
			v:    calls(func() []any { return []any{&named{}} }),
			want: []string{"$.x~", "$.y~"},
		},
		"callback into a struct below an inline struct": {
			v: &outer[outer[*callsByCallback]]{V: outer[*callsByCallback]{V: &callsByCallback{
				targets: func() []any { return []any{&named{}} },
			}}},
			want: []string{"$.x~", "$.y~"},
		},
		"callback into a struct and a map": {
			v:    calls(func() []any { return []any{&named{}, &map[string]int{}} }),
			want: []string{"$.x~", "$.y~"},
		},
		"callback into a map and a struct": {
			v:    calls(func() []any { return []any{&map[string]int{}, &named{}} }),
			want: []string{"$.x~", "$.y~"},
		},
		"callback into a struct of every key and a second struct": {
			v: calls(func() []any { return []any{&struct{ N, M, X, Y int }{}, &named{}} }),
		},
		"callback into two structs": {
			v:    calls(func() []any { return []any{&struct{ N, X int }{}, &struct{ N int }{}} }),
			want: []string{"$.y~"},
		},
		"map after a struct that does not decode": {
			v:   calls(func() []any { return []any{&named{}, &map[string]any{}} }),
			src: "n: a\nx: 1\n",
		},
		"struct after a map that does not decode": {
			v:    calls(func() []any { return []any{&map[string]int{}, &struct{ N string }{}} }),
			src:  "n: a\nx: 1\n",
			want: []string{"$.x~"},
		},
		"struct that does not decode": {
			v:    calls(func() []any { return []any{&named{}} }),
			src:  "n: a\nx: 1\n",
			want: []string{"$.x~"},
			err:  true,
		},
		"map and key of another kind": {
			v:   calls(func() []any { return []any{&map[string]int{}} }),
			src: "n: 1\n3: 1\n",
		},
		"two structs and keys of other kinds": {
			v:    calls(func() []any { return []any{&named{}, &struct{ X int }{}} }),
			src:  "n: 1\n3: 1\nx: 1\n[a]: 1\n.nan: 1\n",
			want: []string{"$.3~", "$.(unnamed)~", "$..nan~"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := tc.src
			if src == "" {
				src = "n: 1\nm: 2\nx: 3\ny: 4\n"
			}

			var reported []string

			report := yaml.ReportUnknownField(func(err error) {
				reported = append(reported, pathOf(err))
			})

			err := yaml.UnmarshalWithOptions([]byte(src), tc.v,
				append(tc.opts, report, yaml.CollectErrors())...)
			if tc.err {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tc.want, reported)
		})
	}
}

// panicText panics when it decodes.
type panicText struct{}

func (*panicText) UnmarshalText([]byte) error { panic("panicText") }

// guard decodes a panicText through the callback, and it returns an error
// in place of the panic.
type guard struct{}

func (*guard) UnmarshalYAML(unmarshal func(any) error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("guarded")
		}
	}()

	var v struct {
		Deep struct {
			P panicText `yaml:"p"`
		} `yaml:"deep"`
	}

	return unmarshal(&v)
}

func TestCollectErrorsPathAfterRecoveredPanic(t *testing.T) {
	t.Parallel()

	// A panic below the callback does not leave a step of its values on
	// the path when the unmarshaler recovers it.
	var v struct {
		G guard         `yaml:"g"`
		N int           `yaml:"n"`
		T time.Duration `yaml:"t"`
	}

	err := yaml.UnmarshalWithOptions([]byte("g: {deep: {p: x}}\nn: y\nt: soon\n"), &v, yaml.CollectErrors())

	var all yaml.Errors

	require.ErrorAs(t, err, &all)

	got := make([]string, 0, len(all))
	for _, e := range all {
		got = append(got, errorAt(t, e)+" "+pathOf(e)+" "+errorMessage(e))
	}

	assert.Equal(t, []string{
		"1:4 $.g guarded",
		"2:4 $.n cannot unmarshal string into Go struct field .N of type int",
		`3:4 $.t time: invalid duration "soon"`,
	}, got)
}

// startPrinter is a printer whose start under [startValues] sets its port.
type startPrinter struct {
	Name string `yaml:"name"`
	Port int    `yaml:"port"`
}

// startCafe holds each kind of place that the decoder creates a value for.
type startCafe struct {
	ByName   map[string]startPrinter `yaml:"byName"`
	Spare    *startPrinter           `yaml:"spare"`
	Printers []startPrinter          `yaml:"printers"`
	Cafes    []startCafe             `yaml:"cafes"`
	Kitchen  startPrinter            `yaml:"kitchen"`
	Pair     [2]startPrinter         `yaml:"pair"`
	Seats    int                     `yaml:"seats"`
}

// startKey is a map key that decodes itself from text.
type startKey struct{ Label, Unit string }

func (k *startKey) UnmarshalText(b []byte) error {
	k.Label = string(b)

	return nil
}

// startSelf decodes itself, and it records in Start the value of Got that
// it started from.
type startSelf struct{ Start, Got int }

func (s *startSelf) UnmarshalYAML(unmarshal func(any) error) error {
	s.Start = s.Got

	return unmarshal(&s.Got)
}

// startValues gives the start of each type of the start tests. A printer,
// a café, a key, and a value that decodes itself each have one, and the
// kitchen printer of the café has a port of its own. The function counts
// each call for a printer in calls when calls is not nil.
func startValues(calls *int) func(reflect.Type, ast.Node) reflect.Value {
	return func(t reflect.Type, _ ast.Node) reflect.Value {
		switch t {
		case reflect.TypeFor[startPrinter]():
			if calls != nil {
				*calls++
			}

			return reflect.ValueOf(startPrinter{Port: 9100})

		case reflect.TypeFor[startCafe]():
			return reflect.ValueOf(startCafe{Seats: 20, Kitchen: startPrinter{Port: 9101}})
		case reflect.TypeFor[startKey]():
			return reflect.ValueOf(startKey{Unit: "ml"})
		case reflect.TypeFor[startSelf]():
			return reflect.ValueOf(startSelf{Got: 7})
		}

		return reflect.Value{}
	}
}

func TestStartValue(t *testing.T) {
	t.Parallel()

	const src = `
kitchen: {name: k}
printers: [{name: a}, {name: b, port: 1}, ~]
byName: {x: {name: x}}
spare: {name: s}
pair: [{name: p}]
cafes: [{kitchen: {name: inner}}]
`

	got := startCafe{Seats: 20, Kitchen: startPrinter{Port: 9101}}
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.StartValue(startValues(nil))))

	// Each struct field starts from the value that it holds, and each value
	// that the decoder creates starts from the start of its type. A null
	// element holds that start. The array keeps zero in the slot that the
	// sequence does not write.
	assert.Equal(t, startCafe{
		Seats:    20,
		Kitchen:  startPrinter{Name: "k", Port: 9101},
		Printers: []startPrinter{{Name: "a", Port: 9100}, {Name: "b", Port: 1}, {Port: 9100}},
		ByName:   map[string]startPrinter{"x": {Name: "x", Port: 9100}},
		Spare:    &startPrinter{Name: "s", Port: 9100},
		Pair:     [2]startPrinter{{Name: "p", Port: 9100}, {}},
		Cafes:    []startCafe{{Seats: 20, Kitchen: startPrinter{Name: "inner", Port: 9101}}},
	}, got)

	// Without the option, each value that the decoder creates starts from
	// zero.
	var plain startCafe

	require.NoError(t, yaml.Unmarshal([]byte(src), &plain))
	assert.Equal(t, startPrinter{Name: "a"}, plain.Printers[0])
	assert.Equal(t, &startPrinter{Name: "s"}, plain.Spare)
}

func TestStartValueKeysUnmarshalersPointers(t *testing.T) {
	t.Parallel()

	var got struct {
		Sizes map[startKey]int `yaml:"sizes"`
		Self  []startSelf      `yaml:"self"`
		Ptrs  []*startPrinter  `yaml:"ptrs"`
	}

	src := "sizes: {small: 1}\nself: [3]\nptrs: [~, {name: p}]\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.StartValue(startValues(nil))))

	assert.Equal(t, map[startKey]int{{Label: "small", Unit: "ml"}: 1}, got.Sizes)
	assert.Equal(t, []startSelf{{Start: 7, Got: 3}}, got.Self)

	// A null sets a pointer to nil.
	assert.Equal(t, []*startPrinter{nil, {Name: "p", Port: 9100}}, got.Ptrs)
}

// startPointerHolder decodes itself into the nil pointer P through the
// callback of an InterfaceUnmarshaler.
type startPointerHolder struct{ P *startPrinter }

func (h *startPointerHolder) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal(&h.P)
}

func TestStartValueNilPointer(t *testing.T) {
	t.Parallel()

	start := yaml.StartValue(startValues(nil))

	// The target of a nil pointer that the decode reaches directly, such
	// as the root or the value of a callback, starts from the start of the
	// type that the pointer reaches.
	var p *startPrinter

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: s\n"), &p, start))
	assert.Equal(t, &startPrinter{Name: "s", Port: 9100}, p)

	var pp **startPrinter

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: s\n"), &pp, start))
	require.NotNil(t, pp)
	assert.Equal(t, &startPrinter{Name: "s", Port: 9100}, *pp)

	var h startPointerHolder

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: s\n"), &h, start))
	assert.Equal(t, &startPrinter{Name: "s", Port: 9100}, h.P)

	// A pointer that reaches a value starts from that value.
	held := &startPrinter{Port: 1}

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: s\n"), &held, start))
	assert.Equal(t, &startPrinter{Name: "s", Port: 1}, held)
}

func TestStartValueNode(t *testing.T) {
	t.Parallel()

	var got struct {
		Sizes map[startKey]int `yaml:"sizes"`
		List  []startPrinter   `yaml:"list"`
		Ptr   *startPrinter    `yaml:"ptr"`
	}

	// Each start gets the node that the decoder reads into the value.
	starts := map[reflect.Type][]string{}
	start := func(t reflect.Type, node ast.Node) reflect.Value {
		pos := node.GetToken().Position
		starts[t] = append(starts[t], fmt.Sprintf("%d:%d", pos.Line, pos.Column))

		return reflect.Value{}
	}

	src := "sizes: {small: 1}\nlist: [{name: a}, {name: b}]\nptr: {name: p}\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.StartValue(start)))

	assert.Equal(t, []string{"1:9"}, starts[reflect.TypeFor[startKey]()])
	assert.Equal(t, []string{"2:8", "2:19", "3:6"}, starts[reflect.TypeFor[startPrinter]()])
}

func TestStartValueAliases(t *testing.T) {
	t.Parallel()

	// The decoder reads the fields in this order, and an alias takes the
	// value of an anchor that the decoder read before it.
	type places struct {
		Head     startPrinter    `yaml:"head"`
		Printers []startPrinter  `yaml:"printers"`
		Ptrs     []*startPrinter `yaml:"ptrs"`
		Any      any             `yaml:"any"`
		Spare    *startPrinter   `yaml:"spare"`
		Kitchen  startPrinter    `yaml:"kitchen"`
	}

	tcs := map[string]struct {
		want  func(t *testing.T, got places)
		input string
		calls int
	}{
		// Each element starts from the start of its type, so the alias
		// takes the value of the anchor. The decoder does not ask for a
		// start to compare.
		"element at an alias to an element": {
			input: "ptrs: [&b {name: b}, *b]\n",
			calls: 1,
			want: func(t *testing.T, got places) {
				t.Helper()

				require.Len(t, got.Ptrs, 2)
				assert.Equal(t, &startPrinter{Name: "b", Port: 9100}, got.Ptrs[0])
				assert.Same(t, got.Ptrs[0], got.Ptrs[1])
			},
		},
		// The kitchen starts from another value than an element, so the
		// decoder decodes the anchor again for it. The target of the nil
		// pointer starts from the start of its type, as the element does.
		"field at an alias to an element": {
			input: "printers: [&b {name: b}]\nkitchen: *b\nspare: *b\n",
			calls: 1,
			want: func(t *testing.T, got places) {
				t.Helper()

				assert.Equal(t, []startPrinter{{Name: "b", Port: 9100}}, got.Printers)
				assert.Equal(t, startPrinter{Name: "b", Port: 9101}, got.Kitchen)
				assert.Equal(t, &startPrinter{Name: "b", Port: 9100}, got.Spare)
			},
		},
		// The element starts from another value than the head, so the
		// decoder decodes the anchor again for it, from the start that it
		// asked for to compare.
		"element at an alias to a field": {
			input: "head: &k {name: k}\nprinters: [*k]\n",
			calls: 1,
			want: func(t *testing.T, got places) {
				t.Helper()

				assert.Equal(t, startPrinter{Name: "k", Port: 9101}, got.Head)
				assert.Equal(t, []startPrinter{{Name: "k", Port: 9100}}, got.Printers)
			},
		},
		// An interface value takes the value of the anchor as go-yaml
		// gives it.
		"interface value at an alias to a field": {
			input: "head: &k {name: k}\nany: *k\n",
			want: func(t *testing.T, got places) {
				t.Helper()

				assert.Equal(t, startPrinter{Name: "k", Port: 9101}, got.Any)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			got := places{Head: startPrinter{Port: 9101}, Kitchen: startPrinter{Port: 9101}}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.input), &got, yaml.StartValue(startValues(&calls))))
			tc.want(t, got)
			assert.Equal(t, tc.calls, calls)
		})
	}
}

func TestStartValueInlineFieldNamedTwice(t *testing.T) {
	t.Parallel()

	type inner struct {
		Name string `yaml:"name"`
		Port int    `yaml:"port"`
	}

	type outer struct {
		In   inner  `yaml:",inline"`
		Name string `yaml:"name"`
	}

	none := func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} }

	tcs := map[string]struct {
		opts []yaml.DecodeOption
		want outer
	}{
		// Go-yaml sets the field of the inline struct that the outer
		// struct names too to zero.
		"without the option": {
			want: outer{In: inner{Port: 2}, Name: "n"},
		},
		"with the option": {
			opts: []yaml.DecodeOption{yaml.StartValue(none)},
			want: outer{In: inner{Name: "keep", Port: 2}, Name: "n"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := outer{In: inner{Name: "keep"}}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: n\nport: 2\n"), &got, tc.opts...))
			assert.Equal(t, tc.want, got)
		})
	}
}

// startBag is a map of the start tests that decodes itself. It copies the
// entries of the mapping into the map that it starts from.
type startBag map[string]int

func (b *startBag) UnmarshalYAML(unmarshal func(any) error) error {
	var entries map[string]int

	err := unmarshal(&entries)
	if err != nil {
		return err
	}

	if *b == nil {
		*b = startBag{}
	}

	maps.Copy(*b, entries)

	return nil
}

func TestStartValueInlineFieldWritesIntoStart(t *testing.T) {
	t.Parallel()

	type inner struct {
		Tags startBag `yaml:"tags"`
		Name string   `yaml:"name"`
	}

	type outer struct {
		In   inner    `yaml:",inline"`
		Tags startBag `yaml:"tags"`
	}

	// The unmarshaler of the tags of the inline struct writes the entries
	// of the document into the map of its start. The field still keeps the
	// start.
	tcs := map[string]struct {
		start func(reflect.Type, ast.Node) reflect.Value
		got   *outer
		want  outer
	}{
		"start of the type": {
			start: func(t reflect.Type, _ ast.Node) reflect.Value {
				if t != reflect.TypeFor[outer]() {
					return reflect.Value{}
				}

				return reflect.ValueOf(outer{In: inner{Tags: startBag{"d": 1}}})
			},
			want: outer{In: inner{Tags: startBag{"d": 1}, Name: "a"}, Tags: startBag{"k": 2}},
		},
		"value that the target holds": {
			start: func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} },
			got:   &outer{In: inner{Tags: startBag{"pre": 1}}},
			want:  outer{In: inner{Tags: startBag{"pre": 1}, Name: "a"}, Tags: startBag{"k": 2}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.got

			require.NoError(t, yaml.UnmarshalWithOptions(
				[]byte("name: a\ntags: {k: 2}\n"), &got, yaml.StartValue(tc.start),
			))
			require.NotNil(t, got)
			assert.Equal(t, tc.want, *got)
		})
	}
}

// startKinds holds fields of several kinds that the decoder compares when
// it compares the start of the place of an alias with the start of the
// place of its anchor.
type startKinds struct {
	M     map[string]int `yaml:"-"`
	Any   any            `yaml:"-"`
	S     []int          `yaml:"-"`
	Codes []int          `yaml:"codes"`
	C     complex128     `yaml:"-"`
	Arr   [2]int         `yaml:"-"`
	U     uint           `yaml:"-"`
	B     bool           `yaml:"-"`
}

// startKindsValue returns a [startKinds] whose fields hold values that
// differ from zero.
func startKindsValue() startKinds {
	return startKinds{
		M:   map[string]int{"k": 1},
		Any: 1,
		S:   []int{1},
		C:   complex(1, 2),
		Arr: [2]int{1, 2},
		U:   1,
		B:   true,
	}
}

func TestStartValueAliasStarts(t *testing.T) {
	t.Parallel()

	// The place of the alias starts from the value that edit makes of the
	// start of the place of the anchor. It shares the value of the anchor
	// only when the two starts are equal.
	tcs := map[string]struct {
		edit   func(k *startKinds)
		shared bool
	}{
		"equal starts": {
			edit:   func(*startKinds) {},
			shared: true,
		},
		"map value": {
			edit: func(k *startKinds) { k.M = map[string]int{"k": 2} },
		},
		"map key": {
			edit: func(k *startKinds) { k.M = map[string]int{"j": 1} },
		},
		"slice length": {
			edit: func(k *startKinds) { k.S = []int{1, 1} },
		},
		"array element": {
			edit: func(k *startKinds) { k.Arr[1] = 3 },
		},
		"interface value": {
			edit: func(k *startKinds) { k.Any = 2 },
		},
		"interface type": {
			edit: func(k *startKinds) { k.Any = "1" },
		},
		"nil interface": {
			edit: func(k *startKinds) { k.Any = nil },
		},
		"uint": {
			edit: func(k *startKinds) { k.U = 2 },
		},
		"complex": {
			edit: func(k *startKinds) { k.C = complex(1, 3) },
		},
		"bool": {
			edit: func(k *startKinds) { k.B = false },
		},
	}

	none := func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} }

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := struct {
				A startKinds `yaml:"a"`
				B startKinds `yaml:"b"`
			}{A: startKindsValue(), B: startKindsValue()}

			tc.edit(&got.B)

			require.NoError(t, yaml.UnmarshalWithOptions(
				[]byte("a: &a {codes: [1]}\nb: *a\n"), &got, yaml.StartValue(none),
			))
			require.Equal(t, []int{1}, got.A.Codes)
			require.Equal(t, []int{1}, got.B.Codes)
			assert.Equal(t, tc.shared, &got.A.Codes[0] == &got.B.Codes[0])
		})
	}
}

// startMap is a map type of the start tests that differs from the type of
// the anchor.
type startMap map[string]int

func TestStartValueAliasOfOtherType(t *testing.T) {
	t.Parallel()

	type places struct {
		A map[string]int `yaml:"a"`
		B startMap       `yaml:"b"`
	}

	// A map[string]int can hold a startMap, so the alias can take the map of
	// the anchor. Places of two types share a value only when both start
	// from zero.
	tcs := map[string]struct {
		got    places
		want   places
		shared bool
	}{
		"both start from zero": {
			want:   places{A: map[string]int{"k": 1}, B: startMap{"k": 1}},
			shared: true,
		},
		"both start from equal entries": {
			got:  places{A: map[string]int{"d": 2}, B: startMap{"d": 2}},
			want: places{A: map[string]int{"k": 1}, B: startMap{"k": 1}},
		},
		"anchor starts from an entry": {
			got:  places{A: map[string]int{"d": 2}},
			want: places{A: map[string]int{"k": 1}, B: startMap{"k": 1}},
		},
	}

	none := func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} }

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.got

			require.NoError(t, yaml.UnmarshalWithOptions(
				[]byte("a: &a {k: 1}\nb: *a\n"), &got, yaml.StartValue(none),
			))
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.shared, reflect.ValueOf(got.A).Pointer() == reflect.ValueOf(got.B).Pointer())
		})
	}
}

// startNotes decodes itself. It counts its calls in an unexported map of its
// start when writes is set.
type startNotes struct {
	calls  map[string]int
	P      *int
	writes bool
}

func (n *startNotes) UnmarshalYAML(unmarshal func(any) error) error {
	if n.writes {
		n.calls["n"]++
	}

	return unmarshal(&n.P)
}

func TestStartValueUnmarshalerWritesUnexportedMap(t *testing.T) {
	t.Parallel()

	// The decoder compares the start of an alias with a copy of the start of
	// the anchor. The copy shares the unexported map, so it holds what the
	// unmarshaler wrote at the anchor, and the two starts then differ.
	tcs := map[string]struct {
		writes bool
		shared bool
	}{
		"unmarshaler that writes into the map":  {writes: true},
		"unmarshaler that does not write to it": {shared: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each place holds a start of its own, so the decoder compares
			// the two.
			got := struct {
				A startNotes `yaml:"a"`
				B startNotes `yaml:"b"`
			}{
				A: startNotes{calls: map[string]int{}, writes: tc.writes},
				B: startNotes{calls: map[string]int{}, writes: tc.writes},
			}

			none := func(reflect.Type, ast.Node) reflect.Value { return reflect.Value{} }

			require.NoError(t, yaml.UnmarshalWithOptions(
				[]byte("a: &a 1\nb: *a\n"), &got, yaml.StartValue(none),
			))
			require.NotNil(t, got.A.P)
			require.NotNil(t, got.B.P)
			assert.Equal(t, 1, *got.B.P)
			assert.Equal(t, tc.shared, got.A.P == got.B.P)
		})
	}
}

// startRing is a ring of the start tests. Its start points to itself.
type startRing struct {
	Next *startRing `yaml:"-"`
	Name string     `yaml:"name"`
}

// startRingValue returns a ring whose Next points to itself.
func startRingValue() startRing {
	r := &startRing{}
	r.Next = r

	return *r
}

func TestStartValueCyclicStart(t *testing.T) {
	t.Parallel()

	start := func(t reflect.Type, _ ast.Node) reflect.Value {
		if t != reflect.TypeFor[startRing]() {
			return reflect.Value{}
		}

		return reflect.ValueOf(startRingValue())
	}

	got := struct {
		A     startRing   `yaml:"a"`
		B     startRing   `yaml:"b"`
		Rings []startRing `yaml:"rings"`
	}{A: startRingValue(), B: startRingValue()}

	src := "a: &a {name: a}\nb: *a\nrings: [&r {name: r}, *r]\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.StartValue(start)))

	// The decoder copies the start of each anchor, and the two rings at a
	// and b start from equal values, so b takes the value of a.
	assert.Equal(t, "a", got.B.Name)
	assert.Same(t, got.A.Next, got.B.Next)

	require.Len(t, got.Rings, 2)
	assert.Equal(t, "r", got.Rings[1].Name)
	assert.Same(t, got.Rings[0].Next, got.Rings[1].Next)
}

func TestUnmarshalMergeOrder(t *testing.T) {
	t.Parallel()

	type ab struct {
		A int `yaml:"a"`
		B int `yaml:"b"`
	}

	anchors := "x: &x {a: 1}\ny: &y {a: 2, b: 2}\nz: &z {<<: *y, a: 3}\nw: &w {a: 5, a: 7, b: 6}\n" +
		"v: &v {<<: *z, b: 9}\nu: &u {<<: *w, a: 4}\ns: &s [*x, *y]\n"

	tcs := map[string]struct {
		m    string
		want ab
		// The items of an ordered map, in order.
		slice yaml.MapSlice
	}{
		"own key before the merge key": {
			m:     "{a: 4, <<: *y}",
			want:  ab{A: 4, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(2)}},
		},
		"own key after the merge key": {
			m:     "{<<: *y, a: 4}",
			want:  ab{A: 4, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(2)}},
		},
		"earlier source of a sequence": {
			m:     "{<<: [*x, *y]}",
			want:  ab{A: 1, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "b", Value: uint64(2)}},
		},
		"alias to a sequence": {
			m:     "{<<: *s}",
			want:  ab{A: 1, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "b", Value: uint64(2)}},
		},
		"own key of a source": {
			m:     "{<<: [*z, *x]}",
			want:  ab{A: 3, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(3)}, {Key: "b", Value: uint64(2)}},
		},
		"earlier merge key": {
			m:     "{<<: *x, <<: *y}",
			want:  ab{A: 1, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "b", Value: uint64(2)}},
		},
		"source of a source": {
			// The own key a of z wins over the key a of y at the place of
			// the item of y. The own key b of v wins over the key b of y
			// at the place of the item of y.
			m:     "{<<: *v}",
			want:  ab{A: 3, B: 9},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(3)}, {Key: "b", Value: uint64(9)}},
		},
		"own key before a source of a source": {
			m:     "{a: 4, <<: *v}",
			want:  ab{A: 4, B: 9},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(9)}},
		},
		"later source after a source of a source": {
			// The keys that z brings in through y win over the keys of w.
			m:     "{<<: [*z, *w]}",
			want:  ab{A: 3, B: 2},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(3)}, {Key: "b", Value: uint64(2)}},
		},
		"own key of a source over a source that repeats a key": {
			// The own key a of u takes the place of the first item a of w,
			// and the later item a of w leaves the ordered map.
			m:     "{<<: *u}",
			want:  ab{A: 4, B: 6},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(6)}},
		},
		"source that repeats a key": {
			// An ordered map keeps each item of the source, and the later
			// one wins in the other targets.
			m:    "{<<: *w}",
			want: ab{A: 7, B: 6},
			slice: yaml.MapSlice{
				{Key: "a", Value: uint64(5)}, {Key: "a", Value: uint64(7)}, {Key: "b", Value: uint64(6)},
			},
		},
		"own keys over a source that repeats a key": {
			// The own key a takes the place of the first item a. The later
			// item a leaves the ordered map before the own key b takes the
			// place of the item b.
			m:     "{<<: *w, a: 4, b: 8}",
			want:  ab{A: 4, B: 8},
			slice: yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(8)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := []byte(anchors + "m: " + tc.m + "\n")
			dup := yaml.AllowDuplicateMapKey()

			var typed struct {
				M ab `yaml:"m"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions(src, &typed, dup))
			assert.Equal(t, tc.want, typed.M, "struct")

			var plain struct {
				M map[string]int `yaml:"m"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions(src, &plain, dup))
			assert.Equal(t, map[string]int{"a": tc.want.A, "b": tc.want.B}, plain.M, "map")

			var loose map[string]any

			require.NoError(t, yaml.UnmarshalWithOptions(src, &loose, dup))
			assert.Equal(t, map[string]any{"a": uint64(tc.want.A), "b": uint64(tc.want.B)}, loose["m"], "any")

			var ordered map[string]any

			require.NoError(t, yaml.UnmarshalWithOptions(src, &ordered, dup, yaml.UseOrderedMap()))
			assert.Equal(t, tc.slice, ordered["m"], "any ordered")

			var slice struct {
				M yaml.MapSlice `yaml:"m"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions(src, &slice, dup))
			assert.Equal(t, tc.slice, slice.M, "map slice")
		})
	}
}

func TestUnmarshalMergeSequenceSharedKey(t *testing.T) {
	t.Parallel()

	type ab struct {
		A int `yaml:"a"`
		B int `yaml:"b"`
	}

	// The mappings of a merge sequence make one merged mapping. So a key
	// that two of them set is not a duplicate key, even when the decoder
	// refuses duplicate keys.
	anchors := "x: &x {a: 1}\ny: &y {a: 2, b: 2}\ns: &s [*x, *y]\n"

	tcs := map[string]struct {
		m    string
		want ab
	}{
		"sequence": {
			m:    "{<<: [*x, *y]}",
			want: ab{A: 1, B: 2},
		},
		"alias to a sequence": {
			m:    "{<<: *s}",
			want: ab{A: 1, B: 2},
		},
		"tagged sequence": {
			m:    "{<<: !!seq [*x, *y]}",
			want: ab{A: 1, B: 2},
		},
		"same mapping twice": {
			m:    "{<<: [*x, *x]}",
			want: ab{A: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := []byte(anchors + "m: " + tc.m + "\n")

			var typed struct {
				M ab `yaml:"m"`
			}

			require.NoError(t, yaml.Unmarshal(src, &typed))
			assert.Equal(t, tc.want, typed.M, "struct")

			var plain struct {
				M map[string]int `yaml:"m"`
			}

			require.NoError(t, yaml.Unmarshal(src, &plain))
			assert.Equal(t, tc.want, ab{A: plain.M["a"], B: plain.M["b"]}, "map")

			var slice struct {
				M yaml.MapSlice `yaml:"m"`
			}

			require.NoError(t, yaml.Unmarshal(src, &slice))

			want := map[any]any{"a": uint64(tc.want.A)}
			if tc.want.B != 0 {
				want["b"] = uint64(tc.want.B)
			}

			assert.Equal(t, want, slice.M.ToMap(), "map slice")
		})
	}
}

func TestUnmarshalMergeDuplicateKey(t *testing.T) {
	t.Parallel()

	type kj struct {
		K int `yaml:"k"`
		J int `yaml:"j"`
	}

	// Only a key that two entries of one mapping set is a duplicate key. A
	// key that a merge key brings in loses to a key of the mapping that
	// holds the merge key. It also loses to a key of an earlier mapping of
	// the merge, as the merge spec says. Each target agrees. The parser
	// refuses a key that a mapping writes twice, and the decoder refuses a
	// key that an alias and an entry of one mapping both give.
	tcs := map[string]struct {
		err   string
		src   string
		want  kj
		slice yaml.MapSlice
	}{
		"own key before the merge key": {
			src:   "{k: 1, <<: {k: 2, j: 2}}",
			want:  kj{K: 1, J: 2},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(1)}, {Key: "j", Value: uint64(2)}},
		},
		"own key through an alias": {
			src:   "{*n : 1, <<: {k: 2, j: 2}}",
			want:  kj{K: 1, J: 2},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(1)}, {Key: "j", Value: uint64(2)}},
		},
		"own key after the merge key": {
			src:   "{<<: {k: 2, j: 2}, k: 1}",
			want:  kj{K: 1, J: 2},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(1)}, {Key: "j", Value: uint64(2)}},
		},
		"own key of a merged mapping": {
			src:   "{<<: {k: 2, <<: {k: 3, j: 3}}}",
			want:  kj{K: 2, J: 3},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(2)}, {Key: "j", Value: uint64(3)}},
		},
		"own key through a merged mapping": {
			src:   "{k: 1, <<: {j: 2, <<: {k: 3}}}",
			want:  kj{K: 1, J: 2},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(1)}, {Key: "j", Value: uint64(2)}},
		},
		"mappings of one merge key": {
			src:   "{<<: [{k: 2}, {k: 3, j: 3}]}",
			want:  kj{K: 2, J: 3},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(2)}, {Key: "j", Value: uint64(3)}},
		},
		"own key before the mappings of one merge key": {
			src:   "{k: 1, <<: [{k: 2}, {k: 3, j: 3}]}",
			want:  kj{K: 1, J: 3},
			slice: yaml.MapSlice{{Key: "k", Value: uint64(1)}, {Key: "j", Value: uint64(3)}},
		},
		"key twice in the mapping through an alias": {
			src: "{*n : 1, <<: {k: 2}, k: 3}",
			err: "2:25",
		},
		"key twice in a merged mapping through an alias": {
			src: "{<<: {*n : 2, k: 3}}",
			err: "2:18",
		},
		"key twice in the mapping": {
			src: "{k: 1, k: 2}",
			err: "2:11",
		},
		"key twice in the mapping around a merge key": {
			src: "{k: 1, <<: {k: 2}, k: 3}",
			err: "2:23",
		},
		"key twice in a merged mapping": {
			src: "{<<: {k: 2, k: 3}}",
			err: "2:16",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := []byte("n: &n k\nm: " + tc.src + "\n")

			var typed struct {
				M kj `yaml:"m"`
			}

			var plain struct {
				M map[string]int `yaml:"m"`
			}

			var slice struct {
				M yaml.MapSlice `yaml:"m"`
			}

			typedErr := yaml.Unmarshal(src, &typed)
			plainErr := yaml.Unmarshal(src, &plain)
			sliceErr := yaml.Unmarshal(src, &slice)

			if tc.err != "" {
				for target, err := range map[string]error{"struct": typedErr, "map": plainErr, "map slice": sliceErr} {
					require.Error(t, err, target)
					assert.Equal(t, tc.err, errorAt(t, err), target)
				}

				return
			}

			require.NoError(t, typedErr, "struct")
			assert.Equal(t, tc.want, typed.M, "struct")

			require.NoError(t, plainErr, "map")
			assert.Equal(t, map[string]int{"k": tc.want.K, "j": tc.want.J}, plain.M, "map")

			require.NoError(t, sliceErr, "map slice")
			assert.Equal(t, tc.slice, slice.M, "map slice")
		})
	}
}

func TestUnmarshalMergeStructKeyNotString(t *testing.T) {
	t.Parallel()

	type kj struct {
		K int `yaml:"k"`
		J int `yaml:"j"`
	}

	// A key that does not read as a string does not set any field of a
	// struct. The other keys of its mapping set their fields, also when a
	// merge key brings the mapping in. Go-yaml drops every key of such a
	// mapping.
	tcs := map[string]struct {
		src  string
		want kj
	}{
		"merged mapping": {
			src:  "{k: 1, <<: {k: 2, 0: 3}}",
			want: kj{K: 1},
		},
		"mapping below a merge key": {
			src:  "{k: 1, <<: {<<: {k: 2, 0: 3}, j: 4}}",
			want: kj{K: 1, J: 4},
		},
		"later mapping of a merge key": {
			src:  "{<<: [{j: 2}, {k: 3, 0: 3}]}",
			want: kj{K: 3, J: 2},
		},
		"earlier mapping of a merge key": {
			src:  "{<<: [{0: 3, k: 3}, {k: 4, j: 2}]}",
			want: kj{K: 3, J: 2},
		},
		"mapping": {
			src:  "{k: 1, 0: 3}",
			want: kj{K: 1},
		},
		"key before the fields": {
			src:  "{0: 3, k: 1, j: 2}",
			want: kj{K: 1, J: 2},
		},
		"null key": {
			src:  "{~: 3, k: 1}",
			want: kj{K: 1},
		},
		"collection key": {
			src:  "{[a]: 3, k: 1}",
			want: kj{K: 1},
		},
		"merged collection key": {
			src:  "{[a]: 3, <<: {[a]: 4, k: 1}}",
			want: kj{K: 1},
		},
		"infinite and NaN keys": {
			src:  "{.nan: 3, .inf: 4, k: 1, <<: {.nan: 5}}",
			want: kj{K: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				M kj `yaml:"m"`
			}

			require.NoError(t, yaml.Unmarshal([]byte("m: "+tc.src+"\n"), &got))
			assert.Equal(t, tc.want, got.M)
		})
	}
}

func TestUnmarshalStructKeyNotStringFieldName(t *testing.T) {
	t.Parallel()

	// A field reads the string key of its name, and not a key of another
	// kind with the same text.
	var got struct {
		One  string `yaml:"1"`
		Null string `yaml:"null"`
		Yes  string `yaml:"true"`
	}

	src := "1: a\nnull: b\n<<: {\"1\": c, \"null\": d}\ntrue: e\n"

	require.NoError(t, yaml.Unmarshal([]byte(src), &got))
	assert.Equal(t, "c", got.One)
	assert.Equal(t, "d", got.Null)
	assert.Empty(t, got.Yes)
}

func TestUnmarshalStructDuplicateKeyNotString(t *testing.T) {
	t.Parallel()

	// Two keys of one value are a duplicate key, as in a map. The parser
	// compares the texts of the keys and does not refuse these.
	doc := &ast.MappingNode{}

	for _, src := range []string{"1: a\n", "x: 2\n", "0x1: b\n"} {
		mapping, ok := parseBody(t, src).(*ast.MappingNode)
		require.True(t, ok)

		doc.Values = append(doc.Values, mapping.Values...)
	}

	doc.Start = doc.Values[0].Start

	var got struct{ X int }

	err := yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(doc, &got)

	var duplicate *up.DuplicateKeyError

	require.ErrorAs(t, err, &duplicate)
	assert.Equal(t, `duplicate key "1"`, duplicate.Message)
}

func TestUnmarshalInlineKeyNotString(t *testing.T) {
	t.Parallel()

	// An inline map reads each entry of the mapping as the same map does in
	// a field that is not inline. So two keys that the map reads as one
	// follow the merge rules, and not the order of the document.
	tcs := map[string]struct {
		src     string
		strings map[string]any
		anys    map[any]any
	}{
		"integer key": {
			src:     "x: 2\n1: a\n",
			strings: map[string]any{"x": uint64(2), "1": "a"},
			anys:    map[any]any{"x": uint64(2), uint64(1): "a"},
		},
		"float and boolean keys": {
			src:     "x: 2\n1.5: a\ntrue: b\n",
			strings: map[string]any{"x": uint64(2), "1.5": "a", "true": "b"},
			anys:    map[any]any{"x": uint64(2), 1.5: "a", true: "b"},
		},
		"string key before a merged integer key": {
			src:     "\"1\": b\nx: 2\n<<: {1: a}\n",
			strings: map[string]any{"x": uint64(2), "1": "b"},
			anys:    map[any]any{"x": uint64(2), "1": "b", uint64(1): "a"},
		},
		"string key after a merged integer key": {
			src:     "<<: {1: a}\nx: 2\n\"1\": b\n",
			strings: map[string]any{"x": uint64(2), "1": "b"},
			anys:    map[any]any{"x": uint64(2), "1": "b", uint64(1): "a"},
		},
		"keys of two merged mappings": {
			src:     "x: 2\n<<: [{1: a}, {\"1\": b}]\n",
			strings: map[string]any{"x": uint64(2), "1": "a"},
			anys:    map[any]any{"x": uint64(2), uint64(1): "a", "1": "b"},
		},
		"key of a merge inside a merge": {
			src:     "x: 2\n<<: {<<: {\"1\": b}, 1: a}\n",
			strings: map[string]any{"x": uint64(2), "1": "a"},
			anys:    map[any]any{"x": uint64(2), uint64(1): "a", "1": "b"},
		},
		"merged mappings in the reverse order of the document": {
			src: "x: {<<: &b {1: b, k: 1}}\ny: &a {\"1\": a}\n<<: [*a, *b]\n",
			strings: map[string]any{
				"x": map[string]any{"1": "b", "k": uint64(1)},
				"y": map[string]any{"1": "a"},
				"1": "a",
				"k": uint64(1),
			},
			anys: map[any]any{
				"x":       map[string]any{"1": "b", "k": uint64(1)},
				"y":       map[string]any{"1": "a"},
				"1":       "a",
				uint64(1): "b",
				"k":       uint64(1),
			},
		},
	}

	type inline[T any] struct {
		V T `yaml:",inline"`
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			strict := yaml.DisallowUnknownField()

			var alone map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &alone))
			require.Equal(t, tc.strings, alone)

			var typed inline[map[string]any]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &typed, strict))
			assert.Equal(t, tc.strings, typed.V)

			var nested inline[inline[map[string]any]]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &nested, strict))
			assert.Equal(t, tc.strings, nested.V.V)

			var value inline[any]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &value, strict))
			assert.Equal(t, tc.strings, value.V)

			var ordered inline[any]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &ordered, strict, yaml.UseOrderedMap()))

			items, ok := ordered.V.(yaml.MapSlice)
			require.True(t, ok)
			assert.Len(t, items, len(tc.strings))

			for _, item := range items {
				assert.Contains(t, tc.strings, item.Key)
			}

			assert.Equal(t, tc.strings["1"], items.ToMap()["1"])

			var anys inline[map[any]any]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &anys, strict))
			assert.Equal(t, tc.anys, anys.V)

			var slice inline[yaml.MapSlice]

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &slice, strict))
			assert.Equal(t, tc.anys, slice.V.ToMap())
		})
	}

	t.Run("collection keys", func(t *testing.T) {
		t.Parallel()

		// A MapSlice takes each key that a Go map cannot hold.
		var got inline[yaml.MapSlice]

		src := "[a]: 1\nx: 2\n<<: {[a]: 3}\n"

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.DisallowUnknownField()))
		assert.Equal(t, yaml.MapSlice{
			{Key: []any{"a"}, Value: uint64(1)},
			{Key: "x", Value: uint64(2)},
			{Key: []any{"a"}, Value: uint64(3)},
		}, got.V)

		var refused inline[map[any]any]

		err := yaml.Unmarshal([]byte(src), &refused)
		require.ErrorContains(t, err, "cannot use a key of type []interface {}")
	})

	t.Run("equal timestamp keys of a zone", func(t *testing.T) {
		t.Parallel()

		// The key of the mapping wins over the merged one, as in a MapSlice
		// that is not inline.
		var (
			got   inline[yaml.MapSlice]
			alone yaml.MapSlice
		)

		src := "<<: {!!timestamp \"2020-01-01T00:00:00+02:00\": 1}\n" +
			"!!timestamp \"2020-01-01T00:00:00+02:00\": 2\nx: 3\n"

		require.NoError(t, yaml.Unmarshal([]byte(src), &alone))
		require.Len(t, alone, 2)
		require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.DisallowUnknownField()))
		assert.Equal(t, alone, got.V)
		assert.Equal(t, uint64(2), got.V[0].Value)
	})
}

func TestDisallowUnknownFieldKeyNotString(t *testing.T) {
	t.Parallel()

	type inlineStruct struct {
		In struct{ X int } `yaml:",inline"`
	}

	type inlineAnchor struct {
		In struct{ X int } `yaml:",inline,alias"`
	}

	type nestedAnchor struct {
		P any
		R struct {
			In inlineAnchor `yaml:",inline"`
		}
	}

	// Each case gives the place, the path, and the message of each error.
	tcs := map[string]struct {
		v    any
		src  string
		want []string
	}{
		"integer key": {
			v:    &struct{ X int }{},
			src:  "x: 2\n1: a\n",
			want: []string{`2:1 $.1~ unknown field "1"`},
		},
		"scalar keys of other kinds": {
			v:   &struct{ X int }{},
			src: "0x1F: a\n~: b\nx: 2\n.nan: c\n!!binary aGk=: d\n",
			want: []string{
				`1:1 $.0x1F~ unknown field "0x1F"`,
				`2:1 $.~~ unknown field "~"`,
				`4:1 $..nan~ unknown field ".nan"`,
				`5:1 $.aGk=~ unknown field "aGk="`,
			},
		},
		"collection keys": {
			v:   &struct{ X int }{},
			src: "x: 2\n? [1, 2]\n: a\n? {b: c}\n: d\n",
			want: []string{
				`2:3 $.(unnamed)~ unknown field "[1 2]"`,
				`4:3 $.(unnamed)~ unknown field "map[b:c]"`,
			},
		},
		"merged mapping": {
			v:   &struct{ X int }{},
			src: "x: 2\n<<: {1: a, y: b}\n",
			want: []string{
				`2:6 $.1~ unknown field "1"`,
				`2:12 $.y~ unknown field "y"`,
			},
		},
		"beside an inline struct": {
			v:    &inlineStruct{},
			src:  "x: 2\n1: a\n[b]: c\n",
			want: []string{`2:1 $.1~ unknown field "1"`, `3:1 $.(unnamed)~ unknown field "[b]"`},
		},
		"timestamp keys beside an inline struct": {
			v: &inlineStruct{},
			src: "x: 1\n!!timestamp 2020-01-01T00:00:00+05:30: a\n" +
				"!!timestamp 2020-01-01T00:00:00+02:00: b\n!!timestamp 2020-01-01T00:00:00Z: c\n",
			want: []string{
				`2:1 $.2020-01-01T00:00:00+05:30~ unknown field "2020-01-01T00:00:00+05:30"`,
				`3:1 $.2020-01-01T00:00:00+02:00~ unknown field "2020-01-01T00:00:00+02:00"`,
				`4:1 $.2020-01-01T00:00:00Z~ unknown field "2020-01-01T00:00:00Z"`,
			},
		},
		"merged timestamp key beside an inline struct": {
			v:   &inlineStruct{},
			src: "x: 1\n<<: {!!timestamp \"2020-01-01T00:00:00+05:30\": a}\n",
			want: []string{
				`2:6 $.2020-01-01T00:00:00+05:30~ unknown field "2020-01-01T00:00:00+05:30"`,
			},
		},
		"beside an inline struct that reads an anchor": {
			v: &struct {
				B any
				A inlineAnchor
			}{},
			src: "b: &b {x: 2, [c]: d, 3: e}\na: {<<: *b, 1: a, [c]: f}\n",
			want: []string{
				`1:14 $.a.(merge).(unnamed)~ unknown field "[c]"`,
				`1:22 $.a.(merge).3~ unknown field "3"`,
				`2:13 $.a.1~ unknown field "1"`,
				`2:19 $.a.(unnamed)~ unknown field "[c]"`,
			},
		},
		"nested inline struct that reads an anchor with an equal collection key": {
			v:   &nestedAnchor{},
			src: "p: &a\n  [a]: 1\nr:\n  [a]: 2\n  <<: *a\n",
			want: []string{
				`2:3 $.r.(merge).(unnamed)~ unknown field "[a]"`,
				`4:3 $.r.(unnamed)~ unknown field "[a]"`,
			},
		},
		"nested inline struct that reads an anchor with an equal NaN key": {
			v:   &nestedAnchor{},
			src: "p: &a\n  .nan: 1\nr:\n  .nan: 2\n  <<: *a\n",
			want: []string{
				`2:3 $.r.(merge)..nan~ unknown field ".nan"`,
				`4:3 $.r..nan~ unknown field ".nan"`,
			},
		},
		"collection key that two merged mappings bring in": {
			v: &struct {
				P any
				R struct{ X int }
			}{},
			src:  "p: &a {[a]: 1, x: 2}\nr: {<<: [*a, {<<: *a}]}\n",
			want: []string{`1:8 $.r.(unnamed)~ unknown field "[a]"`},
		},
		"alias inside its own anchor": {
			v:    &struct{ X int }{},
			src:  "&a {*a : b, x: 1}\n",
			want: []string{`1:5 $.(unnamed)~ unknown field "null"`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []string

			err := yaml.UnmarshalWithOptions([]byte(tc.src), tc.v, yaml.ReportUnknownField(func(err error) {
				var unknown *up.UnknownFieldError

				if assert.ErrorAs(t, err, &unknown) {
					got = append(got, fmt.Sprintf("%s %s %s", errorAt(t, err), pathOf(err), unknown.Message))
				}
			}), yaml.CollectErrors())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			err = yaml.UnmarshalWithOptions([]byte(tc.src), tc.v, yaml.DisallowUnknownField())
			require.ErrorAs(t, err, new(*up.UnknownFieldError))

			// An empty prefix accepts every key.
			err = yaml.UnmarshalWithOptions(
				[]byte(tc.src),
				tc.v,
				yaml.DisallowUnknownField(),
				yaml.AllowFieldPrefixes(""),
			)
			require.NoError(t, err)
		})
	}
}

func TestUnmarshalMergeNullPointer(t *testing.T) {
	t.Parallel()

	// A merged null sets a key of a map of pointers as a merged value of
	// any other kind does. So a key of the mapping and a key of an earlier
	// mapping of the merge win over it.
	anchors := "a: &a {k: ~}\nc: &c {k: 3}\n"
	three := 3

	tcs := map[string]struct {
		want *int
		m    string
	}{
		"own key before the merge key": {
			m:    "{k: 3, <<: *a}",
			want: &three,
		},
		"own key after the merge key": {
			m:    "{<<: *a, k: 3}",
			want: &three,
		},
		"earlier source over the null": {
			m:    "{<<: [*c, *a]}",
			want: &three,
		},
		"null of an earlier source": {
			m: "{<<: [*a, *c]}",
		},
		"null of the only source": {
			m: "{<<: *a}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]map[string]*int

			require.NoError(t, yaml.Unmarshal([]byte(anchors+"m: "+tc.m+"\n"), &got))
			require.Contains(t, got["m"], "k")
			assert.Equal(t, tc.want, got["m"]["k"])
		})
	}
}

func TestUnmarshalUncomparableKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		target any
		input  string
		msg    string
	}{
		"sequence in a map of interface keys": {
			input:  "{? [1]: x}\n",
			target: &map[any]any{},
			msg:    "cannot use a key of type []interface {} in a map of type map[interface {}]interface {}",
		},
		"mapping in a map of interface keys": {
			input:  "{? {a: b}: x}\n",
			target: &map[any]string{},
			msg:    "cannot use a key of type map[string]interface {} in a map of type map[interface {}]string",
		},
		"sequence in a map of a sequence": {
			input:  "[? [1]]\n",
			target: &[]map[any]any{},
			msg:    "cannot use a key of type []interface {} in a map of type map[interface {}]interface {}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var err error

			require.NotPanics(t, func() {
				err = yaml.Unmarshal([]byte(tc.input), tc.target)
			})

			var syntaxErr *up.SyntaxError

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, tc.msg, syntaxErr.Message)
			assert.Equal(t, 4, syntaxErr.Token.Position.Column)
		})
	}
}

func TestUnmarshalComparableInterfaceKey(t *testing.T) {
	t.Parallel()

	var got map[any]string

	require.NoError(t, yaml.Unmarshal([]byte("{? 1: a, ? b: c}\n"), &got))
	assert.Equal(t, map[any]string{uint64(1): "a", "b": "c"}, got)
}

func TestUnmarshalExplicitKeyNode(t *testing.T) {
	t.Parallel()

	type key = struct{ A int }

	// The copy decodes the node of an explicit key. So the error of a
	// scalar key in a struct key names the type of that node and sits at
	// it. Go-yaml decodes the key with its "?" and names the type "key".
	errs := map[string]struct {
		target any
		input  string
		line   int
		column int
	}{
		"block key into a struct key":             {input: "? 3\n: 1\n", target: &map[key]int{}, line: 1, column: 3},
		"block key into a pointer to a struct":    {input: "? 3\n: 1\n", target: &map[*key]int{}, line: 1, column: 3},
		"flow key into a struct key":              {input: "{? 3 : 1}\n", target: &map[key]int{}, line: 1, column: 4},
		"flow key into a pointer to a struct key": {input: "{? 3 : 1}\n", target: &map[*key]int{}, line: 1, column: 4},
	}

	for name, tc := range errs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var typeErr *up.UnexpectedNodeTypeError

			err := yaml.Unmarshal([]byte(tc.input), tc.target)
			require.ErrorAs(t, err, &typeErr)
			assert.Equal(t, "int was used where mapping is expected", typeErr.GetMessage())
			assert.Equal(t, tc.line, typeErr.Token.Position.Line)
			assert.Equal(t, tc.column, typeErr.Token.Position.Column)

			err = up.Unmarshal([]byte(tc.input), tc.target)
			require.ErrorAs(t, err, &typeErr)
			assert.Equal(t, "key was used where mapping is expected", typeErr.GetMessage())
		})
	}

	// The node of the key also reads an alias inside its own anchor as
	// null, as an implicit key does.
	values := map[string]struct {
		target func() any
		want   any
		input  string
	}{
		"implicit mapping key of a flow mapping": {
			input:  "{{a: 1}: 1}\n",
			target: func() any { return &map[key]int{} },
			want:   &map[key]int{{A: 1}: 1},
		},
		"block alias key inside its own anchor": {
			input:  "a: &a\n  ? *a\n  : 1\n",
			target: func() any { return &map[string]map[int]int{} },
			want:   &map[string]map[int]int{"a": {0: 1}},
		},
		"flow alias key inside its own anchor": {
			input:  "a: &a\n  {? *a : 1}\n",
			target: func() any { return &map[string]map[int]int{} },
			want:   &map[string]map[int]int{"a": {0: 1}},
		},
	}

	for name, tc := range values {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.target()
			require.NoError(t, yaml.Unmarshal([]byte(tc.input), got))
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestUnmarshalMergeChain decodes a chain of merge keys into interfaces,
// typed maps, structs, and MapSlice values. Each mapping of the chain
// merges the mapping before it and adds a key of its own, so every chain
// of m mappings holds m*(m+1)/2 keys.
//
// The decoder enters the anchor of the alias at each merge key. A decoder
// that copies the set of entered anchors at each entry, as go-yaml's
// decoder does, makes the bytes that a key allocates grow with the chain
// before it. So does a decoder that copies the map or the MapSlice of each
// merged mapping into the one that merges it, as go-yaml's decoder does
// for typed maps and MapSlice values.
//
// Each case decodes a chain of n mappings once, and a chain of n/12
// mappings enough times to cover about as many keys. It then compares the
// bytes allocated per key of the two chains. With either copy, a key of
// the long chain allocates about 3.5 to 10 times what a key of the short
// chain allocates. With a decoder that does not copy, it allocates about
// 0.65 to 0.8 times. The bound of 2 sits between the two.
//
// Unlike a measure of time, the bytes do not depend on the load of the
// machine. The test reads the allocations of the whole process, so it does
// not run in parallel.
//
//nolint:paralleltest // See above.
func TestUnmarshalMergeChain(t *testing.T) {
	const n = 360

	type chain struct {
		lastKey string
		src     []byte
		keys    int
	}

	newChain := func(m int) chain {
		var sb strings.Builder

		sb.WriteString("a0: &a0 {k0: 0}\n")

		for i := 1; i < m; i++ {
			fmt.Fprintf(&sb, "a%[1]d: &a%[1]d {<<: *a%[2]d, k%[1]d: %[1]d}\n", i, i-1)
		}

		return chain{
			lastKey: fmt.Sprintf("a%d", m-1),
			src:     []byte(sb.String()),
			keys:    m * (m + 1) / 2,
		}
	}

	long, short := newChain(n), newChain(n/12)

	type inline struct {
		M map[string]int `yaml:",inline"`
	}

	tcs := map[string]struct {
		decode func(t *testing.T, c chain) map[string]int
	}{
		"interface": {
			decode: func(t *testing.T, c chain) map[string]int {
				t.Helper()

				var got map[string]any

				require.NoError(t, yaml.Unmarshal(c.src, &got))

				m, ok := got[c.lastKey].(map[string]any)
				require.True(t, ok)

				last := make(map[string]int, len(m))
				for k, v := range m {
					i, ok := v.(uint64)
					require.True(t, ok)

					last[k] = int(i)
				}

				return last
			},
		},
		"map": {
			decode: func(t *testing.T, c chain) map[string]int {
				t.Helper()

				var got map[string]map[string]int

				require.NoError(t, yaml.Unmarshal(c.src, &got))

				return got[c.lastKey]
			},
		},
		"map of interface keys": {
			decode: func(t *testing.T, c chain) map[string]int {
				t.Helper()

				var got map[string]map[any]int

				require.NoError(t, yaml.Unmarshal(c.src, &got))

				last := make(map[string]int, len(got[c.lastKey]))
				for k, v := range got[c.lastKey] {
					s, ok := k.(string)
					require.True(t, ok)

					last[s] = v
				}

				return last
			},
		},
		"struct with an inline map": {
			decode: func(t *testing.T, c chain) map[string]int {
				t.Helper()

				var got map[string]inline

				require.NoError(t, yaml.Unmarshal(c.src, &got))

				return got[c.lastKey].M
			},
		},
		"map slice": {
			decode: func(t *testing.T, c chain) map[string]int {
				t.Helper()

				var got map[string]yaml.MapSlice

				require.NoError(t, yaml.Unmarshal(c.src, &got))

				last := make(map[string]int, len(got[c.lastKey]))
				for _, item := range got[c.lastKey] {
					k, ok := item.Key.(string)
					require.True(t, ok)

					v, ok := item.Value.(uint64)
					require.True(t, ok)

					last[k] = int(v)
				}

				return last
			},
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			var last map[string]int

			longBytes := yamltest.AllocatedBytes(func() { last = tc.decode(t, long) })

			reps := long.keys / short.keys
			shortBytes := yamltest.AllocatedBytes(func() {
				for range reps {
					tc.decode(t, short)
				}
			})

			assert.Len(t, last, n)
			assert.Equal(t, 0, last["k0"])
			assert.Equal(t, n-1, last[fmt.Sprintf("k%d", n-1)])

			got := float64(longBytes) / float64(long.keys)
			want := float64(shortBytes) / float64(reps*short.keys)
			assert.Less(t, got, 2*want,
				"a key of the chain of %d mappings allocated %.0f bytes, a key of the chain of %d mappings %.0f",
				n, got, n/12, want)
		})
	}
}

// lookupContext is a [context.Context] that counts the lookups that reach
// it. A lookup of a key walks each context derived from it that does not
// hold the key.
type lookupContext struct {
	context.Context //nolint:containedctx // The type is a context itself.

	lookups int
}

func (c *lookupContext) Value(key any) any {
	c.lookups++

	return c.Context.Value(key)
}

// A merge follows a chain of aliases one anchor at a time, and it enters a
// context for each anchor. A step can look up a key that none of these
// contexts holds. The lookup then walks all of them, so the time of the
// merge grows with the square of the chain. Such a lookup also reaches the
// context that the caller passes. So the count of the lookups there must
// not depend on the length of the chain.
func TestDecodeFromNodeContextMergeChainLookups(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		link string
	}{
		"nested merges":  {link: "a%[1]d: &a%[1]d {<<: *a%[2]d}\n"},
		"tagged aliases": {link: "a%[1]d: &a%[1]d !t *a%[2]d\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lookups := func(n int) int {
				var sb strings.Builder

				sb.WriteString("a0: &a0 {x: 1}\n")

				for i := 1; i <= n; i++ {
					fmt.Fprintf(&sb, tc.link, i, i-1)
				}

				fmt.Fprintf(&sb, "b: &b {<<: *a%d}\nm: [*b]\n", n)

				body := parseBody(t, sb.String())

				m, ok := body.(*ast.MappingNode)
				require.True(t, ok)

				node := m.Values[len(m.Values)-1].Value
				dec := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body))
				ctx := &lookupContext{Context: t.Context()}

				var v any

				require.NoError(t, dec.DecodeFromNodeContext(ctx, node, &v))
				assert.Equal(t, []any{map[string]any{"x": uint64(1)}}, v)

				return ctx.lookups
			}

			assert.Equal(t, lookups(50), lookups(100))
		})
	}
}

func TestUnmarshalNullUnderAnchorOrTag(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	// A null under an anchor, a tag, or an alias of an anchor that leads
	// to a null decodes as "e: null" decodes. Go-yaml refuses such a null
	// in a struct, a map, or an integer, and in a pointer to one of those.
	// It points a pointer to any other type at a zero value.
	inputs := map[string]string{
		"anchored":                     "e: &e null\n",
		"tagged":                       "e: !!null null\n",
		"anchored, tagged":             "e: &e !!null ~\n",
		"anchor of an alias of a null": "n: &n null\ne: &e !t\n  *n\n",
	}

	targets := map[string]struct {
		decode  func(src []byte, unmarshal func([]byte, any) error) (any, error)
		upFails bool
	}{
		"struct":            {decode: entryOf[inner], upFails: true},
		"map":               {decode: entryOf[map[string]int], upFails: true},
		"int":               {decode: entryOf[int], upFails: true},
		"pointer to struct": {decode: entryOf[*inner], upFails: true},
		"pointer to int":    {decode: entryOf[*int], upFails: true},
		"pointer to slice":  {decode: entryOf[*[]int]},
		"pointer to string": {decode: entryOf[*string]},
		// The decoder reads a time and a duration itself.
		"time":                {decode: entryOf[time.Time], upFails: true},
		"pointer to time":     {decode: entryOf[*time.Time], upFails: true},
		"duration":            {decode: entryOf[time.Duration], upFails: true},
		"pointer to duration": {decode: entryOf[*time.Duration], upFails: true},
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for target, tc := range targets {
				want, err := tc.decode([]byte("e: null\n"), yaml.Unmarshal)
				require.NoError(t, err, target)

				got, err := tc.decode([]byte(input), yaml.Unmarshal)
				require.NoError(t, err, target)
				assert.Equal(t, want, got, target)

				upGot, err := tc.decode([]byte(input), up.Unmarshal)
				if tc.upFails {
					require.Error(t, err, target)
				} else {
					require.NoError(t, err, target)
					assert.NotNil(t, upGot, target)
				}
			}
		})
	}

	// A custom unmarshaler of a time or a duration reads such a null, so
	// the value holds what the custom unmarshaler sets.
	customTime := time.Unix(42, 0).UTC()
	customDuration := 42 * time.Second

	customs := map[string]struct {
		decode func(src []byte, calls *int) (any, error)
		want   any
	}{
		"time":                {decode: customEntryOf[time.Time](customTime), want: customTime},
		"pointer to time":     {decode: customEntryOf[*time.Time](customTime), want: &customTime},
		"duration":            {decode: customEntryOf[time.Duration](customDuration), want: customDuration},
		"pointer to duration": {decode: customEntryOf[*time.Duration](customDuration), want: &customDuration},
	}

	for target, tc := range customs {
		t.Run("custom unmarshaler of "+target, func(t *testing.T) {
			t.Parallel()

			for name, input := range inputs {
				var calls int

				got, err := tc.decode([]byte(input), &calls)
				require.NoError(t, err, name)
				assert.Positive(t, calls, name)
				assert.Equal(t, tc.want, got, name)
			}
		})
	}

	// A later alias of the name of an anchor of a null reads that null. It
	// reads neither the value of an earlier anchor of the same name nor a
	// later anchor of that name.
	reuses := map[string]struct {
		input string
		want  map[string]*inner
	}{
		"earlier anchor": {
			input: "a: &x {a: 1}\nb: &x null\ne: *x\n",
			want:  map[string]*inner{"a": {A: 1}, "b": nil, "e": nil},
		},
		"later anchor": {
			input: "b: &x null\ne: *x\nf: &x {a: 5}\n",
			want:  map[string]*inner{"b": nil, "e": nil, "f": {A: 5}},
		},
		"earlier and later anchors": {
			input: "a: &x {a: 1}\nb: &x null\ne: *x\nf: &x {a: 5}\n",
			want:  map[string]*inner{"a": {A: 1}, "b": nil, "e": nil, "f": {A: 5}},
		},
		"anchor of a tagged alias of an earlier anchor": {
			input: "a: &x {a: 1}\ne: &e !t *x\nb: &x null\nf: *e\n",
			want:  map[string]*inner{"a": {A: 1}, "e": {A: 1}, "b": nil, "f": {A: 1}},
		},
	}

	for name, tc := range reuses {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]*inner

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	// Go-yaml decodes a null into an interface, and an alias of its anchor
	// reads the null there.
	for _, input := range []string{
		"b: &x null\ne: *x\nf: &x {a: 5}\n",
		"b: &x null\ne: [*x]\nf: &x {a: 5}\n",
		"a: &x {a: 1}\ne: &e !t *x\nb: &x null\nf: *e\n",
	} {
		var got, want map[string]any

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NoError(t, up.Unmarshal([]byte(input), &want), input)
		assert.Equal(t, want, got, input)
	}

	// A tag such as "!!str" reads a null as a string. A struct, a map, or
	// a slice, and a pointer to one, still reads a null that the document
	// leaves out under such a tag as a null. Go-yaml refuses such a null
	// in a struct or a map, and in a pointer to one of those. A written
	// null under "!!str" is a string for every target, as
	// TestUnmarshalWrittenNullUnderStringTag shows.
	converted := map[string]string{
		"string tag":                     "e: !!str\n",
		"anchored string tag":            "e: &e !!str\n",
		"string tag on an alias of null": "n: &n null\ne: !!str *n\n",
	}

	collections := map[string]struct {
		decode  func(src []byte, unmarshal func([]byte, any) error) (any, error)
		upFails bool
	}{
		"struct":            {decode: entryOf[inner], upFails: true},
		"map":               {decode: entryOf[map[string]int], upFails: true},
		"slice":             {decode: entryOf[[]int]},
		"pointer to struct": {decode: entryOf[*inner], upFails: true},
		"pointer to map":    {decode: entryOf[*map[string]int], upFails: true},
	}

	for name, input := range converted {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for target, tc := range collections {
				want, err := tc.decode([]byte("e: null\n"), yaml.Unmarshal)
				require.NoError(t, err, target)

				got, err := tc.decode([]byte(input), yaml.Unmarshal)
				require.NoError(t, err, target)
				assert.Equal(t, want, got, target)

				_, err = tc.decode([]byte(input), up.Unmarshal)
				if tc.upFails {
					require.Error(t, err, target)
				} else {
					require.NoError(t, err, target)
				}
			}
		})
	}

	// A tag that reads a null as a string gives a string to a scalar. A
	// written null under "!!str" reads as its text, where go-yaml reads
	// "". The value under a tag of a %TAG directive is the text of the
	// null, the same as in go-yaml.
	strs := map[string]struct {
		input string
		want  string
		upGot string
	}{
		"string tag":    {input: "e: &e !!str null\n", want: "null", upGot: ""},
		"directive tag": {input: "%TAG !! tag:example.com,2000:\n---\ne: !!null null\n", want: "null", upGot: "null"},
	}

	for name, tc := range strs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, upGot map[string]*string

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			require.NoError(t, up.Unmarshal([]byte(tc.input), &upGot))
			assert.Equal(t, map[string]*string{"e": new(tc.want)}, got)
			assert.Equal(t, map[string]*string{"e": new(tc.upGot)}, upGot)
		})
	}
}

func TestUnmarshalWrittenNullUnderStringTag(t *testing.T) {
	t.Parallel()

	// A "!!str" tag reads a written null by its text, as YAML reads it,
	// also under an anchor and in a key. A null that the document leaves
	// out under the tag still reads as "". Go-yaml reads "" for each of
	// these inputs.
	tcs := map[string]struct {
		input   string
		want    any
		wantStr string
	}{
		"null":             {input: "!!str null\n", want: "null", wantStr: "null"},
		"tilde":            {input: "!!str ~\n", want: "~", wantStr: "~"},
		"capitalized null": {input: "!!str Null\n", want: "Null", wantStr: "Null"},
		"anchor after the tag": {
			input:   "!!str &a null\n",
			want:    "null",
			wantStr: "null",
		},
		"anchor before the tag": {
			input:   "&a !!str null\n",
			want:    "null",
			wantStr: "null",
		},
		"value": {input: "k: !!str null\n", want: map[string]any{"k": "null"}},
		"key":   {input: "!!str null: 1\n", want: map[string]any{"null": uint64(1)}},
		"alias of the anchor": {
			input: "k: !!str &a ~\nb: *a\n",
			want:  map[string]any{"k": "~", "b": "~"},
		},
		"no value": {input: "!!str\n", want: "", wantStr: ""},
		"no value in a mapping": {
			input: "k: !!str\n",
			want:  map[string]any{"k": ""},
		},
		"no value in a flow mapping": {
			input: "{k: !!str }\n",
			want:  map[string]any{"k": ""},
		},
		"no value before a comment": {
			input: "k: !!str # c\n",
			want:  map[string]any{"k": ""},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)

			if _, ok := tc.want.(string); !ok {
				return
			}

			var str *string

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &str))
			require.NotNil(t, str)
			assert.Equal(t, tc.wantStr, *str)
		})
	}

	// A written null under "!!str" is a string for every target. So a
	// struct, a map, a slice, or an array refuses it, as it refuses
	// "!!str ''". A null that the document leaves out under the tag still
	// leaves such a target at its start.
	targets := map[string]struct {
		decode func(src []byte, unmarshal func([]byte, any) error) (any, error)
		want   string
	}{
		"struct":            {decode: entryOf[struct{ A int }], want: "string was used where mapping is expected"},
		"map":               {decode: entryOf[map[string]int], want: "string was used where mapping is expected"},
		"slice":             {decode: entryOf[[]int], want: "string was used where sequence is expected"},
		"array":             {decode: entryOf[[1]int], want: "string was used where sequence is expected"},
		"pointer to struct": {decode: entryOf[*struct{ A int }], want: "string was used where mapping is expected"},
		"pointer to map":    {decode: entryOf[*map[string]int], want: "string was used where mapping is expected"},
	}

	for name, tc := range targets {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, input := range []string{"e: !!str null\n", "e: !!str &a ~\n", "e: !!str ''\n"} {
				_, err := tc.decode([]byte(input), yaml.Unmarshal)
				require.ErrorContains(t, err, tc.want, input)
			}

			want, err := tc.decode([]byte("e: null\n"), yaml.Unmarshal)
			require.NoError(t, err)

			got, err := tc.decode([]byte("e: !!str\n"), yaml.Unmarshal)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	// A merge key refuses such a null as a string too, as it refuses it in
	// a sequence of mappings, also under an anchor and through an alias.
	merges := map[string]string{
		"merge":                     "a: 1\n<<: !!str ~\n",
		"merge under an anchor":     "a: 1\n<<: &m !!str ~\nb: *m\n",
		"merge of a sequence":       "a: 1\n<<: [!!str ~]\n",
		"merge of an alias":         "m: &m !!str ~\nn:\n  <<: *m\n",
		"merge of the empty string": "a: 1\n<<: !!str ''\n",
	}

	for name, input := range merges {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.ErrorContains(t, yaml.Unmarshal([]byte(input), &got), "string was used where mapping is expected")
		})
	}
}

func TestUnmarshalTagUnderSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// After a %TAG directive that gives "!!" a custom prefix, a mapping or
	// a sequence under a "!!" tag decodes as it does without the tag, also
	// under an anchor. A "!!" tag without content decodes as "" into every
	// target, also into a pointer. Go-yaml panics on or refuses these
	// inputs, so the test does not compare with it.
	const prefix = "%TAG !! tag:example.com,2000:\n---\n"

	tcs := map[string]struct {
		input  string
		decode func(src []byte, unmarshal func([]byte, any) error) (any, error)
		want   any
	}{
		"flow sequence": {
			input:  prefix + "e: !!x [a]\n",
			decode: entryOf[any],
			want:   []any{"a"},
		},
		"anchored mapping": {
			input:  prefix + "e: !!x &a {a: b}\n",
			decode: entryOf[any],
			want:   map[string]any{"a": "b"},
		},
		"no content": {
			input:  prefix + "e: !!x\n",
			decode: entryOf[*string],
			want:   new(""),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.decode([]byte(tc.input), yaml.Unmarshal)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// entryOf decodes src into a map of T values with unmarshal and returns
// the value at the key "e".
func entryOf[T any](src []byte, unmarshal func([]byte, any) error) (any, error) {
	var m map[string]T

	err := unmarshal(src, &m)
	if err != nil {
		return nil, err
	}

	return m["e"], nil
}

// customEntryOf returns a decode that returns the value at the key "e" of
// a map of T values, as [entryOf] does. The decode passes a custom
// unmarshaler of M, which adds one to calls and sets each M to marker.
func customEntryOf[T, M any](marker M) func(src []byte, calls *int) (any, error) {
	return func(src []byte, calls *int) (any, error) {
		return entryOf[T](src, func(b []byte, v any) error {
			return yaml.UnmarshalWithOptions(b, v, yaml.CustomUnmarshaler(func(m *M, _ []byte) error {
				*calls++
				*m = marker

				return nil
			}))
		})
	}
}

func TestUnmarshalExplicitNullKey(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	// An explicit key that reads as a null decodes as "~: 1" does. Go-yaml
	// refuses such a key in a struct, an integer, or a pointer to one. It
	// points a pointer to a string at "" and does not leave it nil.
	inputs := map[string]struct {
		input string
		// UpRefuses reports that go-yaml's parser refuses the input.
		upRefuses bool
	}{
		"null":                 {input: "? ~\n: 1\n"},
		"null word":            {input: "? null\n: 1\n"},
		"anchored null":        {input: "? &a ~\n: 1\n"},
		"tagged null":          {input: "? !!null ~\n: 1\n"},
		"empty key":            {input: "? \n: 1\n", upRefuses: true},
		"null of a flow entry": {input: "{? ~ : 1}\n"},
	}

	targets := map[string]struct {
		decode func(src []byte, unmarshal func([]byte, any) error) (any, error)
		// UpDecodes reports that go-yaml decodes the key without an error.
		upDecodes bool
	}{
		"int":               {decode: keyedBy[int]},
		"uint8":             {decode: keyedBy[uint8]},
		"pointer to int":    {decode: keyedBy[*int]},
		"struct":            {decode: keyedBy[inner]},
		"pointer to struct": {decode: keyedBy[*inner]},
		"pointer to string": {decode: keyedBy[*string], upDecodes: true},
	}

	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for target, tc := range targets {
				want, err := tc.decode([]byte("~: 1\n"), yaml.Unmarshal)
				require.NoError(t, err, target)

				got, err := tc.decode([]byte(in.input), yaml.Unmarshal)
				require.NoError(t, err, target)
				assert.Equal(t, want, got, target)

				_, err = tc.decode([]byte(in.input), up.Unmarshal)
				if in.upRefuses || !tc.upDecodes {
					require.Error(t, err, target)
				} else {
					require.NoError(t, err, target)
				}
			}
		})
	}
}

// keyedBy decodes src into a map of int values keyed by K with unmarshal,
// and returns the map.
func keyedBy[K comparable](src []byte, unmarshal func([]byte, any) error) (any, error) {
	var m map[K]int

	err := unmarshal(src, &m)
	if err != nil {
		return nil, err
	}

	return m, nil
}

func TestDecoderReadsNull(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	// An alias inside the anchor that it names reads as null in a pointer,
	// unless the pointer points to a type that decodes itself or to the
	// [ast.Node] interface. It reads as null in a value that is not a
	// pointer too, unless the value is an [ast.Node] or a type that
	// decodes itself. A tag over the alias still applies to a pointer to a
	// scalar. A value of the type of the node takes a copy of it, and an
	// [ast.Node] holds the node, so neither one reads a null.
	tcs := map[string]struct {
		typ  reflect.Type
		node string
		want bool
	}{
		"tagged, pointer to struct": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[*inner](),
			want: true,
		},
		"local tag, pointer to int": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[*int](),
			want: true,
		},
		"tagged, pointer to int": {
			node: "&e !!int *e\n",
			typ:  reflect.TypeFor[*int](),
		},
		"tagged, struct": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[inner](),
			want: true,
		},
		"tagged, interface": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[any](),
			want: true,
		},
		"tagged, int": {
			node: "&e !!int *e\n",
			typ:  reflect.TypeFor[int](),
		},
		"tagged, node": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[ast.Node](),
		},
		"tagged, a type that decodes itself": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[bytesValue](),
		},
		"tagged, pointer to node": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[*ast.Node](),
		},
		"tagged, pointer to a type that decodes itself": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[*bytesValue](),
		},
		"null, node": {
			node: "null\n",
			typ:  reflect.TypeFor[ast.Node](),
		},
		"anchored null, node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[ast.Node](),
		},
		"null, pointer to node": {
			node: "null\n",
			typ:  reflect.TypeFor[*ast.Node](),
			want: true,
		},
		"null, null node": {
			node: "null\n",
			typ:  reflect.TypeFor[ast.NullNode](),
		},
		"anchored null, null node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[ast.NullNode](),
		},
		"null, pointer to null node": {
			node: "null\n",
			typ:  reflect.TypeFor[*ast.NullNode](),
		},
		"anchored null, pointer to null node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[*ast.NullNode](),
		},
		"null, pointer to a pointer to null node": {
			node: "null\n",
			typ:  reflect.TypeFor[**ast.NullNode](),
			want: true,
		},
		"null, pointer to string node": {
			node: "null\n",
			typ:  reflect.TypeFor[*ast.StringNode](),
			want: true,
		},
		"null tag over text, int": {
			node: "&e !!null x\n",
			typ:  reflect.TypeFor[int](),
			want: true,
		},
		"null tag over text, pointer to struct": {
			node: "!!null 5\n",
			typ:  reflect.TypeFor[*inner](),
			want: true,
		},
		"null tag over text, string node": {
			node: "!!null x\n",
			typ:  reflect.TypeFor[ast.StringNode](),
		},
		"null tag over text, pointer to null node": {
			node: "!!null x\n",
			typ:  reflect.TypeFor[*ast.NullNode](),
		},
		"null tag over text, node": {
			node: "!!null x\n",
			typ:  reflect.TypeFor[ast.Node](),
		},
		"null tag over text, a type that decodes itself": {
			node: "!!null x\n",
			typ:  reflect.TypeFor[bytesValue](),
		},
		"null tag over a sequence, int": {
			node: "!!null [1]\n",
			typ:  reflect.TypeFor[int](),
		},
		"local tag over text, int": {
			node: "!t x\n",
			typ:  reflect.TypeFor[int](),
		},
		"tagged null, null node": {
			node: "!!null null\n",
			typ:  reflect.TypeFor[ast.NullNode](),
			want: true,
		},
		"tagged null, tag node": {
			node: "&e !!null null\n",
			typ:  reflect.TypeFor[ast.TagNode](),
		},
		"tagged null, pointer to tag node": {
			node: "!!null null\n",
			typ:  reflect.TypeFor[*ast.TagNode](),
		},
		"tagged null, pointer to null node": {
			node: "&e !!null null\n",
			typ:  reflect.TypeFor[*ast.NullNode](),
		},
		"tagged null, pointer to string node": {
			node: "!!null null\n",
			typ:  reflect.TypeFor[*ast.StringNode](),
			want: true,
		},
		"tagged null, node": {
			node: "!!null null\n",
			typ:  reflect.TypeFor[ast.Node](),
		},
		"tagged null, pointer to node": {
			node: "!!null null\n",
			typ:  reflect.TypeFor[*ast.Node](),
		},
		"anchored null, pointer to node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[*ast.Node](),
			want: true,
		},
		"anchored null, anchor node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[ast.AnchorNode](),
			want: true,
		},
		"anchored null, pointer to anchor node": {
			node: "&e null\n",
			typ:  reflect.TypeFor[*ast.AnchorNode](),
		},
		"tagged, tag node": {
			node: "&e !t *e\n",
			typ:  reflect.TypeFor[ast.TagNode](),
		},
		"null, tag node": {
			node: "null\n",
			typ:  reflect.TypeFor[ast.TagNode](),
			want: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.node), 0)
			require.NoError(t, err)

			dec := yaml.NewDecoder(bytes.NewReader(nil))
			got := dec.ReadsNull(t.Context(), tc.typ, f.Docs[0].Body)
			assert.Equal(t, tc.want, got)
		})
	}

	// A custom unmarshaler of the decoder makes the node type decode
	// itself, so a value of the type does not take a copy of the null.
	dec := yaml.NewDecoder(
		bytes.NewReader(nil),
		yaml.CustomUnmarshaler(func(*ast.NullNode, []byte) error { return nil }),
	)
	assert.True(t, dec.ReadsNull(t.Context(), reflect.TypeFor[ast.NullNode](), ast.Null(nil)))
	assert.True(t, dec.ReadsNull(t.Context(), reflect.TypeFor[*ast.NullNode](), ast.Null(nil)))

	dec = yaml.NewDecoder(
		bytes.NewReader(nil),
		yaml.CustomUnmarshaler(func(*ast.Node, []byte) error { return nil }),
	)
	assert.True(t, dec.ReadsNull(t.Context(), reflect.TypeFor[ast.Node](), ast.Null(nil)))

	// A pointer to a node type looks behind the "?" of an explicit key and
	// behind an alias for the node that it points to.
	f, err := yamlparse.ParseBytes([]byte("? *n\n: *n\n"), 0)
	require.NoError(t, err)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	entry := m.Values[0]
	require.IsType(t, &ast.MappingKeyNode{}, entry.Key)
	require.IsType(t, &ast.AliasNode{}, entry.Value)

	dec = yaml.NewDecoder(
		bytes.NewReader(nil),
		yaml.ReferenceReaders(strings.NewReader("n: &n !!null null\n")),
	)

	for _, node := range []ast.Node{entry.Value, entry.Key} {
		assert.False(t, dec.ReadsNull(t.Context(), reflect.TypeFor[*ast.TagNode](), node), "%T", node)
		assert.False(t, dec.ReadsNull(t.Context(), reflect.TypeFor[*ast.NullNode](), node), "%T", node)
		assert.True(t, dec.ReadsNull(t.Context(), reflect.TypeFor[*ast.StringNode](), node), "%T", node)
	}
}

func TestDecodeNullTagOverText(t *testing.T) {
	t.Parallel()

	// A "!!null" tag reads each scalar as null, so no tag on the scalar
	// applies. A tag before the "!!null" tag still converts the null.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"string":                      {input: "v: !!null x\n"},
		"integer":                     {input: "v: !!null 5\n"},
		"quoted":                      {input: "v: !!null 'x'\n"},
		"block":                       {input: "v: !!null |-\n  x\n"},
		"anchored":                    {input: "v: !!null &a x\n"},
		"alias":                       {input: "x: &x 5\nv: !!null *x\n"},
		"alias of a tagged integer":   {input: "x: &x !!int 5\nv: !!null *x\n"},
		"alias of the text of a null": {input: "x: &x !!str ~\nv: !!null *x\n"},
		"alias of a tag alone":        {input: "x: &x !!str\nv: !!null *x\n"},
		"alias of the null":           {input: "x: &x !!null 5\nv: *x\n"},
		"local tag on the alias":      {input: "x: &x !!null 5\nv: !t *x\n"},
		"alias inside its own anchor": {input: "v: &v !!null *v\n"},
		"tag of a core directive":     {input: "%TAG !y! tag:yaml.org,2002:\n---\nv: !y!null x\n"},
		"string tag on the alias": {
			input: "x: &x !!null 5\nv: !!str *x\n",
			err:   "cannot unmarshal string into Go struct field .V of type int",
		},
		"mapping": {
			input: "v: !!null {a: 1}\n",
			err:   "cannot unmarshal map[string]interface {}",
		},
		"alias of a sequence": {
			input: "x: &x [1]\nv: !!null *x\n",
			err:   "cannot unmarshal []interface {}",
		},
		"alias without an anchor": {
			input: "v: !!null *x\n",
			err:   `could not find alias "x"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var number struct{ V int }

			number.V = 1

			err := yaml.Unmarshal([]byte(tc.input), &number)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, 1, number.V)

			start := "start"
			pointer := struct{ V *string }{V: &start}
			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &pointer))
			assert.Nil(t, pointer.V)

			var list struct{ V []int }

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &list))
			assert.Nil(t, list.V)
		})
	}
}

func TestDecodeNullTagOverOpenAlias(t *testing.T) {
	t.Parallel()

	// The anchor x leads back to the anchor a, which holds it. The "!!null"
	// tag reads the alias of x as null, so the tag on x does not apply.
	inputs := map[string]string{
		"string tag":          "a: &a {x: &x !!str *a, v: !!null *x}\n",
		"anchor over the tag": "a: &a {x: &x !!str *a, v: &v !!null *x}\n",
		"alias of the tag":    "a: &a {x: &x !!str *a, n: &n !!null *x, v: *n}\n",
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var number struct {
				A struct {
					X []int
					V int
				}
			}

			number.A.V = 1

			require.NoError(t, yaml.Unmarshal([]byte(input), &number))
			assert.Equal(t, 1, number.A.V)

			var pointer struct {
				A struct {
					X []int
					V *string
				}
			}

			start := "start"
			pointer.A.V = &start

			require.NoError(t, yaml.Unmarshal([]byte(input), &pointer))
			assert.Nil(t, pointer.A.V)
		})
	}
}

func TestDecodePointerAtNullChain(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	const (
		taggedChain = "a: &a null\nb: &b\n  !t *a\nc: &c\n  !t *b\n"
		taggedNull  = "n: &n !!null null\n"
	)

	// A node that reads as a null through its aliases and tags sets a
	// pointer to nil, as the same node does below the root.
	tcs := map[string]struct {
		input string
		refs  string
		typ   reflect.Type
	}{
		"alias of a tagged hop, pointer to struct": {
			input: "*b\n",
			refs:  "a: &a null\nb: &b !t\n  *a\n",
			typ:   reflect.TypeFor[*inner](),
		},
		"alias of a tagged hop, pointer to int": {
			input: "*b\n",
			refs:  "a: &a null\nb: &b !t\n  *a\n",
			typ:   reflect.TypeFor[*int](),
		},
		"alias of two tagged hops, pointer to struct": {
			input: "*c\n",
			refs:  taggedChain,
			typ:   reflect.TypeFor[*inner](),
		},
		"alias of two tagged hops, pointer to int": {
			input: "*c\n",
			refs:  taggedChain,
			typ:   reflect.TypeFor[*int](),
		},
		"alias of a tagged null, pointer to struct": {
			input: "*n\n",
			refs:  taggedNull,
			typ:   reflect.TypeFor[*inner](),
		},
		"alias of a tagged null, pointer to int": {
			input: "*n\n",
			refs:  taggedNull,
			typ:   reflect.TypeFor[*int](),
		},
		"alias of a tagged hop to a tagged null": {
			input: "*m\n",
			refs:  taggedNull + "m: &m !t *n\n",
			typ:   reflect.TypeFor[*inner](),
		},
		"null, pointer to a type that decodes itself": {
			input: "null\n",
			typ:   reflect.TypeFor[*bytesValue](),
		},
		"null, pointer to node": {
			input: "null\n",
			typ:   reflect.TypeFor[*ast.Node](),
		},
		"alias of a null, pointer to a type that decodes itself": {
			input: "*a\n",
			refs:  "a: &a null\n",
			typ:   reflect.TypeFor[*bytesValue](),
		},
		"alias of a null, pointer to node": {
			input: "*a\n",
			refs:  "a: &a null\n",
			typ:   reflect.TypeFor[*ast.Node](),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			dec := yaml.NewDecoder(bytes.NewReader(nil),
				yaml.ReferenceReaders(strings.NewReader(tc.refs)))
			got := reflect.New(tc.typ)
			got.Elem().Set(reflect.New(tc.typ.Elem()))
			require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, got.Interface()))
			assert.True(t, got.Elem().IsNil())
		})
	}
}

func TestDecodePointerAtNullChainNodeTypes(t *testing.T) {
	t.Parallel()

	// A pointer to the type of a node points to the node, even at a tagged
	// null.
	f, err := yamlparse.ParseBytes([]byte("!!null null\n"), 0)
	require.NoError(t, err)

	tag, ok := f.Docs[0].Body.(*ast.TagNode)
	require.True(t, ok)

	dec := yaml.NewDecoder(bytes.NewReader(nil))

	var gotTag *ast.TagNode

	require.NoError(t, dec.DecodeFromNode(tag, &gotTag))
	assert.Same(t, tag, gotTag)

	var gotNull *ast.NullNode

	require.NoError(t, dec.DecodeFromNode(tag, &gotNull))
	assert.Same(t, tag.Value, gotNull)

	// A null without a tag gives its node at the root and below it.
	f, err = yamlparse.ParseBytes([]byte("[null, &a null, *a]\n"), 0)
	require.NoError(t, err)

	seq, ok := f.Docs[0].Body.(*ast.SequenceNode)
	require.True(t, ok)

	require.NoError(t, dec.DecodeFromNode(seq.Values[0], &gotNull))
	assert.Same(t, seq.Values[0], gotNull)

	anchor, ok := seq.Values[1].(*ast.AnchorNode)
	require.True(t, ok)

	want := []any{seq.Values[0], anchor.Value, anchor.Value}

	var gotSlice []*ast.NullNode

	require.NoError(t, dec.DecodeFromNode(seq, &gotSlice))
	require.Len(t, gotSlice, len(want))

	var gotArray [3]*ast.NullNode

	require.NoError(t, dec.DecodeFromNode(seq, &gotArray))

	var gotNodes []ast.Node

	require.NoError(t, dec.DecodeFromNode(seq, &gotNodes))
	require.Len(t, gotNodes, len(want))

	for i := range want {
		assert.Same(t, want[i], gotSlice[i])
		assert.Same(t, want[i], gotArray[i])
		assert.Same(t, want[i], gotNodes[i])
	}

	// The document does not hold a null at a tagged alias inside its own
	// anchor, so the pointer is nil at the root and below it.
	f, err = yamlparse.ParseBytes([]byte("&a !t *a\n"), 0)
	require.NoError(t, err)

	gotNull = &ast.NullNode{}

	require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, &gotNull))
	assert.Nil(t, gotNull)

	entries := map[string]*ast.NullNode{}

	require.NoError(t, yaml.Unmarshal([]byte("a: &a !t *a\n"), &entries))
	assert.Contains(t, entries, "a")
	assert.Nil(t, entries["a"])

	// An unmarshaler of the pointer type itself reads the null.
	var (
		text   string
		number *int
	)

	dec = yaml.NewDecoder(bytes.NewReader(nil), yaml.CustomUnmarshaler(func(v **int, b []byte) error {
		text = string(b)
		*v = new(1)

		return nil
	}))

	require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, &number))
	assert.Equal(t, "null", text)
	assert.Equal(t, new(1), number)
}

// pointerCallback decodes a pointer through the callback of an
// InterfaceUnmarshaler.
type pointerCallback struct{ P *struct{ A int } }

func (p *pointerCallback) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal(&p.P)
}

func TestDecodePointerAtNullChainAnchors(t *testing.T) {
	t.Parallel()

	// A pointer that the callback of an InterfaceUnmarshaler sets to nil
	// at an anchor of a null registers the anchor. So a later alias of the
	// same name reads the null and not an earlier anchor.
	tcs := map[string]struct {
		input string
	}{
		"anchor under a null tag": {
			input: "a: &x {a: 1}\nc: !!null &x null\nb: *x\n",
		},
		"anchor under a local tag": {
			input: "a: &x {a: 1}\nc: !t &x\nb: *x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				A *struct{ A int } `yaml:"a"`
				C pointerCallback  `yaml:"c"`
				B *struct{ A int } `yaml:"b"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, &struct{ A int }{A: 1}, got.A)
			assert.Nil(t, got.C.P)
			assert.Nil(t, got.B)
		})
	}
}

// valueCallback decodes a value of type T through the callback of an
// InterfaceUnmarshaler.
type valueCallback[T any] struct{ V T }

func (v *valueCallback[T]) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal(&v.V)
}

// markedValue has an unmarshaler that extends S, so S tells whether the
// decoder called it and what the value started from.
type markedValue struct{ S string }

func (v *markedValue) UnmarshalYAML([]byte) error {
	v.S += "called"

	return nil
}

func TestUnmarshalerAtAliasOfNull(t *testing.T) {
	t.Parallel()

	// An alias of an anchored null calls the unmarshaler, whether or not the
	// decoder keeps a value of the anchor that the place of the alias takes.
	const input = "n: &n null\nb: *n\n"

	called := markedValue{S: "called"}

	var first struct{ N, B markedValue }

	require.NoError(t, yaml.Unmarshal([]byte(input), &first))
	assert.Equal(t, called, first.N)
	assert.Equal(t, called, first.B)

	var last struct{ B, N markedValue }

	require.NoError(t, yaml.Unmarshal([]byte(input), &last))
	assert.Equal(t, called, last.B)
	assert.Equal(t, called, last.N)

	var other struct {
		N string
		B markedValue
	}

	require.NoError(t, yaml.Unmarshal([]byte(input), &other))
	assert.Equal(t, called, other.B)

	// The value starts from what the place holds.
	held := struct{ B markedValue }{B: markedValue{S: "held, "}}

	require.NoError(t, yaml.Unmarshal([]byte(input), &held))
	assert.Equal(t, markedValue{S: "held, called"}, held.B)

	var pointer struct{ B *markedValue }

	require.NoError(t, yaml.Unmarshal([]byte(input), &pointer))
	assert.Equal(t, &called, pointer.B)

	var list struct{ B []markedValue }

	require.NoError(t, yaml.Unmarshal([]byte("n: &n\nb: [*n, null, *n]\n"), &list))
	assert.Equal(t, []markedValue{called, {}, called}, list.B)

	// An alias inside its own anchor reads as a null, which does not reach
	// the unmarshaler.
	var open struct {
		A struct{ K markedValue }
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: &a\n  k: *a\n"), &open))
	assert.Equal(t, markedValue{}, open.A.K)

	// The decoder reads a time.Time without its UnmarshalText method.
	start := time.Unix(42, 0).UTC()
	stamp := struct{ B time.Time }{B: start}

	require.NoError(t, yaml.Unmarshal([]byte(input), &stamp))
	assert.Equal(t, start, stamp.B)
}

func TestUnmarshalCallbackAtNull(t *testing.T) {
	t.Parallel()

	// The callback of an InterfaceUnmarshaler reads a null under an anchor
	// or a tag as a place of the type of its target does, and the target
	// keeps its value.
	type inner struct{ A int }

	inputs := map[string]string{
		"anchored":                    "e: &e null\n",
		"anchored, empty":             "e: &e\n",
		"tagged":                      "e: !!null null\n",
		"anchor under a tag":          "e: !!null &e null\n",
		"alias of a null":             "n: &n null\ne: *n\n",
		"tagged alias of a null":      "n: &n null\ne: !t *n\n",
		"anchored alias of a null":    "n: &n null\ne: &e !t\n  *n\n",
		"string tag on an empty node": "e: !!str\n",
	}

	targets := map[string]func(t *testing.T, input string){
		"map":      callbackKeepsStart(map[string]int{"k": 1}),
		"struct":   callbackKeepsStart(inner{A: 1}),
		"slice":    callbackKeepsStart([]int{1}),
		"array":    callbackKeepsStart([1]int{1}),
		"MapSlice": callbackKeepsStart(yaml.MapSlice{{Key: "k", Value: 1}}),
		"MapItem":  callbackKeepsStart(yaml.MapItem{Key: "k", Value: 1}),
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for target, check := range targets {
				t.Run(target, func(t *testing.T) {
					t.Parallel()

					check(t, input)
				})
			}
		})
	}

	scalars := map[string]func(t *testing.T, input string){
		"int":      callbackKeepsStart(1),
		"time":     callbackKeepsStart(time.Unix(42, 0).UTC()),
		"duration": callbackKeepsStart(time.Second),
	}

	for target, check := range scalars {
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			for name, input := range inputs {
				if name != "string tag on an empty node" {
					check(t, input)
				}
			}
		})
	}

	// A string tag gives a number the text of the null, and an integer tag
	// refuses the null.
	t.Run("converting tag into a number", func(t *testing.T) {
		t.Parallel()

		for _, input := range []string{"e: !!str\n", "e: !!int\n"} {
			var got map[string]valueCallback[int]

			require.Error(t, yaml.Unmarshal([]byte(input), &got), input)
		}
	})

	// A written null under "!!str" is a string for every target.
	t.Run("written null under a string tag", func(t *testing.T) {
		t.Parallel()

		var got map[string]valueCallback[inner]

		require.ErrorContains(
			t,
			yaml.Unmarshal([]byte("e: &e !!str null\n"), &got),
			"string was used where mapping is expected",
		)
	})

	// An alias after the null reads the null, and not the value of an
	// earlier anchor of the same name.
	t.Run("anchor name of an earlier anchor", func(t *testing.T) {
		t.Parallel()

		var got struct {
			A *inner               `yaml:"a"`
			C valueCallback[inner] `yaml:"c"`
			B *inner               `yaml:"b"`
		}

		require.NoError(t, yaml.Unmarshal([]byte("a: &x {a: 1}\nc: !!null &x null\nb: *x\n"), &got))
		assert.Equal(t, &inner{A: 1}, got.A)
		assert.Equal(t, valueCallback[inner]{}, got.C)
		assert.Nil(t, got.B)
	})

	// A pointer and an interface become nil at the null. A string tag gives
	// both a string.
	for name, input := range inputs {
		if name == "string tag on an empty node" {
			continue
		}

		t.Run("pointer and interface, "+name, func(t *testing.T) {
			t.Parallel()

			start := 1

			var pointer struct {
				E valueCallback[*int] `yaml:"e"`
			}

			pointer.E.V = &start

			require.NoError(t, yaml.Unmarshal([]byte(input), &pointer))
			assert.Nil(t, pointer.E.V)

			var iface struct {
				E valueCallback[any] `yaml:"e"`
			}

			iface.E.V = start

			require.NoError(t, yaml.Unmarshal([]byte(input), &iface))
			assert.Nil(t, iface.E.V)
		})
	}

	// A callback into a nil pointer reads nothing.
	t.Run("nil pointer", func(t *testing.T) {
		t.Parallel()

		for name, input := range inputs {
			var got map[string]nilPointerCallback

			require.NoError(t, yaml.Unmarshal([]byte(input), &got), name)
			assert.Contains(t, got, "e", name)
		}
	})

	// A value of the node type of the null, or of its tag, takes a copy of
	// the node.
	t.Run("node type", func(t *testing.T) {
		t.Parallel()

		var null map[string]valueCallback[ast.NullNode]

		require.NoError(t, yaml.Unmarshal([]byte("e: &e null\n"), &null))
		require.NotNil(t, null["e"].V.Token)
		assert.Equal(t, "null", null["e"].V.Token.Value)

		// A pointer to the type points to the node.
		var pointed map[string]valueCallback[*ast.NullNode]

		require.NoError(t, yaml.Unmarshal([]byte("e: &e null\n"), &pointed))
		require.NotNil(t, pointed["e"].V)
		assert.Equal(t, "null", pointed["e"].V.Token.Value)

		for input, want := range map[string]string{
			"e: !!null null\n":             "!!null",
			"e: !!str\n":                   "!!str",
			"n: &n null\ne: !t *n\n":       "!t",
			"e: !!null &e null\n":          "!!null",
			"n: &n null\ne: &e !t\n  *n\n": "!t",
			"e: &e !t *e\n":                "!t",
		} {
			var tag map[string]valueCallback[ast.TagNode]

			require.NoError(t, yaml.Unmarshal([]byte(input), &tag), input)
			require.NotNil(t, tag["e"].V.Start, input)
			assert.Equal(t, want, tag["e"].V.Start.Value, input)
		}
	})
}

func TestDecodeNodeCopyAtNull(t *testing.T) {
	t.Parallel()

	// A value of the type of the node that holds a null takes a copy of the
	// node.
	type nulls struct {
		E ast.NullNode   `yaml:"e"`
		L []ast.NullNode `yaml:"l"`
	}

	for input, want := range map[string]string{
		"e: null\n":           "null",
		"e:\n":                "",
		"e: &e null\n":        "null",
		"n: &n null\ne: *n\n": "null",
	} {
		var got nulls

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NotNil(t, got.E.Token, input)
		assert.Equal(t, want, got.E.String(), input)
	}

	for input, want := range map[string]string{
		"e: !!null null\n":              "!!null null",
		"e: &e !!null null\n":           "!!null null",
		"e: !!null &e null\n":           "!!null &e null",
		"e: !!str\n":                    "!!str ",
		"n: &n null\ne: !t *n\n":        "!t *n",
		"n: &n !!null null\ne: *n\n":    "!!null null",
		"e: &e !t\n  *e\n":              "!t *e",
		"n: &n !t\n  *n\ne: &e !u *n\n": "!u *n",
	} {
		var got struct {
			E ast.TagNode `yaml:"e"`
		}

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NotNil(t, got.E.Start, input)
		assert.Equal(t, want, got.E.String(), input)
	}

	// The alias inside its anchor reads as a null at the alias.
	var loop nulls

	require.NoError(t, yaml.Unmarshal([]byte("l: &l\n  - *l\n"), &loop))
	require.Len(t, loop.L, 1)
	require.NotNil(t, loop.L[0].Token)
	assert.Equal(t, 2, loop.L[0].Token.Position.Line)

	// An alias in a place of another type still reads the null.
	var alias struct {
		A ast.NullNode `yaml:"a"`
		B any          `yaml:"b"`
		C *int         `yaml:"c"`
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: &a null\nb: *a\nc: *a\n"), &alias))
	require.NotNil(t, alias.A.Token)
	assert.Nil(t, alias.B)
	assert.Nil(t, alias.C)

	// So does an alias of a tag over an alias of its own anchor.
	for input, want := range map[string]any{
		"a: &e !t *e\nb: *e\n":       nil,
		"a: &e !!str *e\nb: *e\n":    "",
		"a: &e !!null null\nb: *e\n": nil,
	} {
		var tag struct {
			A ast.TagNode `yaml:"a"`
			B any         `yaml:"b"`
		}

		require.NoError(t, yaml.Unmarshal([]byte(input), &tag), input)
		assert.NotNil(t, tag.A.Start, input)
		assert.Equal(t, want, tag.B, input)
	}
}

func TestDecodeNodeCopyUnderTag(t *testing.T) {
	t.Parallel()

	// A value of a node type takes a copy of the node under a tag.
	for _, input := range []string{
		"e: {k: 1}\n",
		"e: !!map {k: 1}\n",
		"e: !t {k: 1}\n",
		"e: !t &e {k: 1}\n",
		"e: &e !t {k: 1}\n",
		"n: &n !t {k: 1}\ne: *n\n",
		"n: &n {k: 1}\ne: !t *n\n",
	} {
		var got struct {
			E ast.MappingNode `yaml:"e"`
		}

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NotNil(t, got.E.Start, input)
		assert.Equal(t, "{k: 1}", got.E.String(), input)

		// A value of another node type refuses the mapping.
		var other struct {
			E ast.SequenceNode `yaml:"e"`
		}

		var refused *up.UnexpectedNodeTypeError

		require.ErrorAs(t, yaml.Unmarshal([]byte(input), &other), &refused, input)
		assert.Equal(t, ast.MappingType, refused.Actual, input)
		assert.Equal(t, ast.SequenceType, refused.Expected, input)
	}

	// A value of another node type refuses a scalar and a sequence too, and
	// so does a pointer to one.
	for input, actual := range map[string]ast.NodeType{
		"e: x\n":              ast.StringType,
		"e: !t x\n":           ast.StringType,
		"e: !!str ~\n":        ast.StringType,
		"n: &n 5\ne: *n\n":    ast.IntegerType,
		"n: &n 5\ne: !t *n\n": ast.IntegerType,
		"e: [1]\n":            ast.SequenceType,
		"e: &e !t [1]\n":      ast.SequenceType,
	} {
		var other struct {
			E ast.BoolNode `yaml:"e"`
		}

		var pointed struct {
			E *ast.BoolNode `yaml:"e"`
		}

		for _, target := range []any{&other, &pointed} {
			var refused *up.UnexpectedNodeTypeError

			require.ErrorAs(t, yaml.Unmarshal([]byte(input), target), &refused, input)
			assert.Equal(t, actual, refused.Actual, input)
			assert.Equal(t, ast.BoolType, refused.Expected, input)
		}
	}

	// A struct that embeds a node type reads the mapping into its fields.
	var embedded struct {
		E struct {
			ast.SequenceNode `yaml:"-"`

			K int `yaml:"k"`
		} `yaml:"e"`
	}

	require.NoError(t, yaml.Unmarshal([]byte("e: {k: 1}\n"), &embedded))
	assert.Equal(t, 1, embedded.E.K)
}

func TestDecodeNodePointerAtTaggedAlias(t *testing.T) {
	t.Parallel()

	// Without a resolver, a later anchor of the name x does not change the
	// node that the anchor b read.
	for _, later := range []string{"z", "!t *b"} {
		var got map[string]*ast.StringNode

		input := "a: &x y\nb: &b !t *x\nc: &x " + later + "\nd: *b\n"
		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NotNil(t, got["d"], input)
		assert.Equal(t, "y", got["d"].Value, input)
	}
}

func TestDecodeNodePointerWithUnmarshaler(t *testing.T) {
	t.Parallel()

	// A pointer to a node type that decodes itself points to the value that
	// the unmarshaler made, at the root and below it.
	custom := yaml.CustomUnmarshaler(func(v *ast.MappingNode, text []byte) error {
		v.Start = token.New(string(text), "", nil)

		return nil
	})
	want := &ast.MappingNode{Start: token.New("{k: 1}", "", nil)}

	var root *ast.MappingNode

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("{k: 1}\n"), &root, custom))
	assert.Equal(t, want, root)

	var entries map[string]*ast.MappingNode

	input := "a: &a {k: 1}\nb: *a\nc: !t *a\n"
	require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &entries, custom))
	assert.Equal(t, map[string]*ast.MappingNode{"a": want, "b": want, "c": want}, entries)
}

func TestDecodeAnchorNodeCopy(t *testing.T) {
	t.Parallel()

	// A value of the type of the anchor takes a copy of the anchor, and an
	// alias reads the content of that anchor.
	for input, want := range map[string]string{
		"a: &e {k: 1}\nb: *e\n":    "&e {k: 1}",
		"a: &e !t {k: 1}\nb: *e\n": "&e !t {k: 1}",
		"a: !t &e {k: 1}\nb: *e\n": "&e {k: 1}",
	} {
		var got struct {
			A ast.AnchorNode `yaml:"a"`
			B map[string]int `yaml:"b"`
		}

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		require.NotNil(t, got.A.Start, input)
		assert.Equal(t, want, got.A.String(), input)
		assert.Equal(t, map[string]int{"k": 1}, got.B, input)
	}

	// The alias does not take the value of an earlier anchor of the name.
	var redefined struct {
		X map[string]int `yaml:"x"`
		A ast.AnchorNode `yaml:"a"`
		B map[string]int `yaml:"b"`
	}

	require.NoError(t, yaml.Unmarshal([]byte("x: &e {j: 2}\na: &e {k: 1}\nb: *e\n"), &redefined))
	assert.Equal(t, map[string]int{"j": 2}, redefined.X)
	assert.Equal(t, map[string]int{"k": 1}, redefined.B)

	// A pointer at the root points to the anchor at each depth.
	for _, input := range []string{"&e {k: 1}\n", "&e !t [1]\n", "&e x\n"} {
		var root *ast.AnchorNode

		require.NoError(t, yaml.Unmarshal([]byte(input), &root), input)
		require.NotNil(t, root, input)
		assert.Equal(t, input, root.String()+"\n")

		var deep **ast.AnchorNode

		require.NoError(t, yaml.Unmarshal([]byte(input), &deep), input)
		require.NotNil(t, deep, input)
		require.NotNil(t, *deep, input)
		assert.Equal(t, input, (*deep).String()+"\n")
	}
}

func TestDecodeNodePointerAtAnchoredNull(t *testing.T) {
	t.Parallel()

	// A pointer to an anchor points to the anchor of a null, at the root and
	// below it, and an alias reads the null.
	for _, input := range []string{"&e null", "&e !!null null", "!t &e"} {
		f, err := yamlparse.ParseBytes([]byte(input+"\n"), 0)
		require.NoError(t, err, input)

		var root *ast.AnchorNode

		dec := yaml.NewDecoder(bytes.NewReader(nil))
		require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, &root), input)
		require.NotNil(t, root, input)

		var below struct {
			A *ast.AnchorNode `yaml:"a"`
			B *int            `yaml:"b"`
		}

		require.NoError(t, yaml.Unmarshal([]byte("a: "+input+"\nb: *e\n"), &below), input)
		require.NotNil(t, below.A, input)
		assert.Equal(t, root.String(), below.A.String(), input)
		assert.Nil(t, below.B, input)
	}

	// A pointer to the [ast.Node] interface is nil at a null without a tag,
	// and the interface holds the null.
	var got struct {
		A ast.Node  `yaml:"a"`
		B *ast.Node `yaml:"b"`
		C *ast.Node `yaml:"c"`
		D *ast.Node `yaml:"d"`
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: &a null\nb: *a\nc: &c null\nd: !!null null\n"), &got))
	assert.IsType(t, &ast.NullNode{}, got.A)
	assert.Nil(t, got.B)
	assert.Nil(t, got.C)
	require.NotNil(t, got.D)
	assert.IsType(t, &ast.TagNode{}, *got.D)
}

// nilPointerCallback calls the callback of its unmarshaler with a nil
// pointer.
type nilPointerCallback struct{}

func (*nilPointerCallback) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal((*int)(nil))
}

// callbackKeepsStart returns a check that a [valueCallback] that starts
// from start keeps start at the entry "e" of an input.
func callbackKeepsStart[T any](start T) func(t *testing.T, input string) {
	return func(t *testing.T, input string) {
		t.Helper()

		var got struct {
			E valueCallback[T] `yaml:"e"`
		}

		got.E.V = start

		require.NoError(t, yaml.Unmarshal([]byte(input), &got), input)
		assert.Equal(t, start, got.E.V, input)
	}
}

func TestNodeToValueAliasKeyOfInterfaceType(t *testing.T) {
	t.Parallel()

	// An alias key of a scalar anchor decodes into a map of interface keys
	// as a plain key of the anchor's text does. NodeToValue reads each
	// anchor before it decodes, so the alias takes the value that the
	// decoder kept for its anchor.
	tcs := map[string]struct {
		input string
		want  any
	}{
		"string": {
			input: "k: &k abc\ns:\n  *k : 1\n",
			want:  "abc",
		},
		"tagged string": {
			input: "k: &k !!str abc\ns:\n  *k : 1\n",
			want:  "abc",
		},
		"hexadecimal integer": {
			input: "k: &k 0x10\ns:\n  *k : 1\n",
			want:  uint64(16),
		},
		"integer": {
			input: "k: &k 5\ns:\n  *k : 1\n",
			want:  uint64(5),
		},
		"bool": {
			input: "k: &k true\ns:\n  *k : 1\n",
			want:  true,
		},
		"float": {
			input: "k: &k 1.5\ns:\n  *k : 1\n",
			want:  1.5,
		},
		"null": {
			input: "k: &k ~\ns:\n  *k : 1\n",
			want:  nil,
		},
		"explicit key": {
			input: "k: &k abc\ns:\n  ? *k\n  : 1\n",
			want:  "abc",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			var ints struct {
				S map[any]int `yaml:"s"`
			}

			require.NoError(t, yaml.NodeToValue(f.Docs[0].Body, &ints))
			assert.Equal(t, map[any]int{tc.want: 1}, ints.S)

			var values struct {
				S map[any]any `yaml:"s"`
			}

			require.NoError(t, yaml.NodeToValue(f.Docs[0].Body, &values))
			assert.Equal(t, map[any]any{tc.want: uint64(1)}, values.S)
		})
	}
}

func TestDecodeFromNodeAliasKeyOfReference(t *testing.T) {
	t.Parallel()

	// An alias key of an anchor in a reference document decodes into a map
	// of interface keys too.
	f, err := yamlparse.ParseBytes([]byte("s:\n  *k : 1\n"), 0)
	require.NoError(t, err)

	dec := yaml.NewDecoder(bytes.NewReader(nil),
		yaml.ReferenceReaders(strings.NewReader("k: &k 0x10\n")))

	var got struct {
		S map[any]int `yaml:"s"`
	}

	require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, &got))
	assert.Equal(t, map[any]int{uint64(16): 1}, got.S)
}

func TestUnmarshalAliasKeyOfTypedAnchor(t *testing.T) {
	t.Parallel()

	// A struct that decodes the anchor into a typed field before the map
	// keeps the value of that field for the anchor. The alias key then
	// takes the type of that field.
	tcs := map[string]struct {
		target any
		input  string
		want   any
	}{
		"string field": {
			input: "k: &k abc\ns:\n  *k : 1\n",
			target: &struct {
				K string      `yaml:"k"`
				S map[any]int `yaml:"s"`
			}{},
			want: "abc",
		},
		"int field": {
			input: "k: &k 0x10\ns:\n  *k : 1\n",
			target: &struct {
				K int         `yaml:"k"`
				S map[any]int `yaml:"s"`
			}{},
			want: 16,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), tc.target))

			got := reflect.ValueOf(tc.target).Elem().FieldByName("S").Interface()
			assert.Equal(t, map[any]int{tc.want: 1}, got)
		})
	}
}

func TestUnmarshalTextUnderTagDirective(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets does not hold the %TAG lines of its
	// document. It writes each tag of a handle that they declare in its
	// verbatim form, so the tag reads as the document reads it. The
	// decoder ends the text of the last value without a line break.
	tcs := map[string]struct {
		src  string
		want string
		text string
	}{
		"secondary handle": {
			src:  "%TAG !! tag:a,2000:\n---\na: !!int 3\n",
			want: "!<tag:a,2000:int> 3",
			text: "3",
		},
		"secondary handle with the core prefix": {
			src:  "%TAG !! tag:yaml.org,2002:\n---\na: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"secondary handle with the core prefix and a named handle": {
			src:  "%TAG !! tag:yaml.org,2002:\n%TAG !e! tag:a,2000:\n---\na: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"named handle": {
			src:  "%TAG !e! tag:yaml.org,2002:\n---\na: !e!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"binary": {
			src:  "%TAG !! tag:a,2000:\n---\na: !!binary aGk=\n",
			want: "!<tag:a,2000:binary> aGk=",
			text: "aGk=",
		},
		"null": {
			src:  "%TAG !! tag:a,2000:\n---\na: !!null null\n",
			want: "!<tag:a,2000:null> null",
			text: "null",
		},
		"comments around the directive": {
			src:  "# c\n%TAG !! tag:a,2000:\n# d\n---\na: !!int 3\n",
			want: "!<tag:a,2000:int> 3",
			text: "3",
		},
		"after a document that the decoder leaves out": {
			src:  "%TAG !! tag:a,2000:\n---\n&a ~\n---\na: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"version directive": {
			src:  "%YAML 1.2\n---\na: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"reserved directive": {
			src:  "%FOO x y\n---\na: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
		"no directive": {
			src:  "a: !!int 3\n",
			want: "!!int 3",
			text: "3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]*bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			require.Contains(t, got, "a")
			assert.Equal(t, tc.want, strings.TrimSuffix(got["a"].s, "\n"))

			var text map[string]*textValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &text))
			require.Contains(t, text, "a")
			assert.Equal(t, tc.text, text["a"].s)
		})
	}
}

func TestDecoderTextUnderTagDirective(t *testing.T) {
	t.Parallel()

	// A %TAG directive governs only the document right after it, also when
	// the decoder leaves that document out.
	tcs := map[string]struct {
		src  string
		want []string
	}{
		"two documents": {
			src: "%TAG !! tag:a,2000:\n---\na: !!int 3\n---\na: !!int 3\n",
			want: []string{
				"!<tag:a,2000:int> 3",
				"!!int 3",
			},
		},
		"anchored null document": {
			src:  "%TAG !! tag:a,2000:\n---\n&a ~\n---\na: !!int 3\n",
			want: []string{"!!int 3"},
		},
		"directive of a later document": {
			src: "a: !!int 3\n...\n%TAG !! tag:a,2000:\n---\na: !!int 3\n",
			want: []string{
				"!!int 3",
				"!<tag:a,2000:int> 3",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dec := yaml.NewDecoder(strings.NewReader(tc.src))

			var got []string

			for {
				var doc map[string]*bytesValue

				err := dec.Decode(&doc)
				if errors.Is(err, io.EOF) {
					break
				}

				require.NoError(t, err)
				require.Contains(t, doc, "a")

				got = append(got, strings.TrimSuffix(doc["a"].s, "\n"))
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDecodeFromNodeAfterStreamDirectives(t *testing.T) {
	t.Parallel()

	// A decode of a node does not use the handles of the stream, also after
	// a decode of a document of the stream. The node can come from another
	// document.
	f, err := yamlparse.ParseBytes([]byte("a: !!int 3\nb: !t 3\n"), 0)
	require.NoError(t, err)

	dec := yaml.NewDecoder(strings.NewReader("%TAG !! tag:b,2000:\n%TAG ! tag:c:\n---\na: !!int 3\nb: !t 3\n"))

	var doc map[string]*bytesValue

	require.NoError(t, dec.Decode(&doc))
	require.Contains(t, doc, "a")
	require.Contains(t, doc, "b")
	require.Equal(t, "!<tag:b,2000:int> 3", strings.TrimSpace(doc["a"].s))
	require.Equal(t, "!<tag:c:t> 3", strings.TrimSpace(doc["b"].s))

	var got map[string]*bytesValue

	require.NoError(t, dec.DecodeFromNode(f.Docs[0].Body, &got))
	require.Contains(t, got, "a")
	require.Contains(t, got, "b")
	assert.Equal(t, "!!int 3", strings.TrimSpace(got["a"].s))
	assert.Equal(t, "!t 3", strings.TrimSpace(got["b"].s))
}

func TestDecodeFromNodeUnknownCoreHandle(t *testing.T) {
	t.Parallel()

	// A decode of a node does not read the directives of its document. So
	// the text keeps the tag of a named handle that the parser resolved to a
	// core tag, and go-yaml reads that tag as a local tag. A str tag moves
	// right before a plain scalar, so go-yaml reads a string. The text
	// writes "" in place of a str tag of a null.
	const directive = "%TAG !e! tag:yaml.org,2002:\n---\n"

	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag above a number": {
			src:  "a: !e!str # c\n  1\n",
			want: "# c\n  !e!str 1",
		},
		"str tag above a quoted scalar": {
			src:  "a: !e!str # c\n  '1'\n",
			want: "!e!str # c\n  '1'",
		},
		"int tag above a number": {
			src:  "a: !e!int # c\n  1\n",
			want: "!e!int # c\n  1",
		},
		"str tag of a null key": {
			src:  "a:\n  ? !e!str\n  : 1\n",
			want: "? \"\"\n: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(directive+tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			dec := yaml.NewDecoder(strings.NewReader(""), yaml.CommentToMap(yaml.CommentMap{}))

			var got map[string]*bytesValue

			require.NoError(t, dec.DecodeFromNode(f.Docs[len(f.Docs)-1].Body, &got))
			require.Contains(t, got, "a")
			assert.Equal(t, tc.want, strings.TrimSpace(got["a"].s))
		})
	}
}

func TestTagText(t *testing.T) {
	t.Parallel()

	// The text that the decoder hands an unmarshaler writes each tag token
	// in the form that the function of the TagText option returns for it.
	// Every other tag reads under the directives of its document, so its
	// verbatim form takes its place.
	verbatim := yaml.TagText(func(tk *token.Token) (string, bool) {
		suffix, ok := strings.CutPrefix(tk.Value, "!e!")
		if !ok {
			return "", false
		}

		return "!<tag:x,2000:" + suffix + ">", true
	})

	const directives = "%TAG !e! tag:e,2000:\n%TAG !f! tag:f,2000:\n"

	tcs := map[string]struct {
		input string
		want  string
	}{
		"scalar": {
			input: "a: !e!x 1\n",
			want:  "!<tag:x,2000:x> 1",
		},
		"tag before an anchor": {
			input: "a: !e!x &r 1\n",
			want:  "&r !<tag:x,2000:x> 1",
		},
		"tag above a block mapping": {
			input: "a: !e!m\n  b: 1\n",
			want:  "!<tag:x,2000:m>\n  b: 1",
		},
		"tag on the line above its scalar": {
			input: "a: !e!x # c\n  1\n",
			want:  "!<tag:x,2000:x> \n  1",
		},
		"tag of a key": {
			input: "a:\n  !e!k b: 1\n",
			want:  "!<tag:x,2000:k> b: 1",
		},
		"tag of a null key": {
			input: "a:\n  ? !e!k\n  : 1\n",
			want:  "? !<tag:x,2000:k>\n: 1",
		},
		"tags in a flow mapping": {
			input: "a: {b: !e!x 1, c: [!e!y 2, !f!z 3]}\n",
			want:  "{b: !<tag:x%2C2000:x> 1, c: [!<tag:x%2C2000:y> 2, !<tag:f%2C2000:z> 3]}",
		},
		"tag of an alias": {
			input: "x: &r !e!x 1\na: [*r]\n",
			want:  "[!<tag:x%2C2000:x> 1]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]*bytesValue

			err := yaml.UnmarshalWithOptions([]byte(directives+"---\n"+tc.input), &got, verbatim)
			require.NoError(t, err)
			require.Contains(t, got, "a")
			assert.Equal(t, tc.want, strings.TrimSuffix(got["a"].s, "\n"))
		})
	}
}

func TestSharedOrigins(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, input string) *ast.MappingNode {
		t.Helper()

		f, err := yamlparse.ParseBytes([]byte(input), yamlparse.ParseComments)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		body, ok := f.Docs[0].Body.(*ast.MappingNode)
		require.True(t, ok)

		return body
	}

	shared := parse(t, "a: {k}\nb: [1, {c: , d: 2}]\nc:\n  # c\n  d: 1 # e\n")
	origins := []*format.Origins{format.ReadOrigins(nil, false), format.ReadOrigins(shared.GetToken(), false)}

	tcs := map[string]struct {
		node ast.Node
		want string
	}{
		"null that the document leaves out": {
			node: shared.Values[0].Value,
			want: "{k: null}",
		},
		"null inside nested flow collections": {
			node: shared.Values[1].Value,
			want: "[1, {c: null , d: 2}]",
		},
		"comments": {
			node: shared.Values[2].Value,
			want: "# c\nd: 1 # e",
		},
		"parse outside the list": {
			node: parse(t, "a: [1, 2]\n").Values[0].Value,
			want: "[1, 2]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			dec := yaml.NewDecoder(strings.NewReader(""), yaml.SharedOrigins(func() []*format.Origins {
				calls++

				return origins
			}))

			var untyped any

			require.NoError(t, dec.DecodeFromNode(tc.node, &untyped))
			assert.Zero(t, calls, "a decode without a text asked for the list")

			for range 2 {
				var got bytesValue

				require.NoError(t, dec.DecodeFromNode(tc.node, &got))
				assert.Equal(t, tc.want, strings.TrimSpace(got.s))
			}

			assert.Equal(t, 1, calls)
		})
	}
}

func TestUnmarshalStringTagKeepsText(t *testing.T) {
	t.Parallel()

	// A number or a boolean under "!!str" reads as the text that the
	// document writes. Go-yaml reads it as the value that the parser
	// resolved, such as "1" for "0x1".
	values := map[string]struct {
		text string
	}{
		"hexadecimal":       {text: "0x1"},
		"octal":             {text: "0o10"},
		"legacy octal":      {text: "010"},
		"binary":            {text: "0b11"},
		"underscores":       {text: "1_000"},
		"plus sign":         {text: "+1"},
		"float":             {text: "1.0"},
		"boolean":           {text: "True"},
		"infinity":          {text: ".inf"},
		"negative infinity": {text: "-.Inf"},
		"not a number":      {text: ".NaN"},
	}

	for name, tc := range values {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := []byte("v: !!str " + tc.text + "\n")

			var got any

			require.NoError(t, yaml.Unmarshal(src, &got))
			assert.Equal(t, map[string]any{"v": tc.text}, got)

			var ptr struct{ V *string }

			require.NoError(t, yaml.Unmarshal(src, &ptr))
			require.NotNil(t, ptr.V)
			assert.Equal(t, tc.text, *ptr.V)

			var str struct{ V string }

			require.NoError(t, yaml.Unmarshal(src, &str))
			assert.Equal(t, tc.text, str.V)

			var m map[string]string

			require.NoError(t, yaml.Unmarshal(src, &m))
			assert.Equal(t, map[string]string{"v": tc.text}, m)
		})
	}

	tcs := map[string]struct {
		want  any
		input string
	}{
		"key": {
			input: "!!str 0x1: a\n",
			want:  map[string]any{"0x1": "a"},
		},
		"root": {
			input: "!!str 0x1\n",
			want:  "0x1",
		},
		"sequence item": {
			input: "v: [!!str 0x1]\n",
			want:  map[string]any{"v": []any{"0x1"}},
		},
		"anchor over the tag": {
			input: "v: &a !!str 0x1\nw: *a\n",
			want:  map[string]any{"v": "0x1", "w": "0x1"},
		},
		"anchor under the tag": {
			input: "v: !!str &a 0x1\n",
			want:  map[string]any{"v": "0x1"},
		},
		"key next to its resolved value": {
			input: "{!!str 0x1: a, 1: b}\n",
			want:  map[string]any{"0x1": "a", "1": "b"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	// An integer target reads the text as it reads a quoted string.
	var hex struct{ V int }

	require.Error(t, yaml.Unmarshal([]byte("v: !!str 0x1\n"), &hex))

	var float struct{ V int }

	require.NoError(t, yaml.Unmarshal([]byte("v: !!str 1.0\n"), &float))
	assert.Equal(t, 1, float.V)

	// A collection target names the node under the tag in its error.
	var collection struct{ K map[string]int }

	err := yaml.Unmarshal([]byte("k: !!str 1\n"), &collection)
	require.ErrorContains(t, err, "int was used where mapping is expected")
}

func TestUnmarshalDuplicateDecodedKey(t *testing.T) {
	t.Parallel()

	type mapped struct {
		M map[any]any `yaml:"m"`
	}

	type target struct {
		// Value returns a new pointer to decode into.
		value func() any
		opts  []yaml.DecodeOption
	}

	targets := map[string]target{
		"any": {value: func() any { return new(any) }},
		"ordered any": {
			value: func() any { return new(any) },
			opts:  []yaml.DecodeOption{yaml.UseOrderedMap()},
		},
		"map[string]any":               {value: func() any { return new(map[string]any) }},
		"map[any]any":                  {value: func() any { return new(map[any]any) }},
		"map[int]string":               {value: func() any { return new(map[int]string) }},
		"map[string]map[string]string": {value: func() any { return new(map[string]map[string]string) }},
		"struct":                       {value: func() any { return new(mapped) }},
	}

	// Two entries of one mapping whose keys decode to one name are a
	// duplicate key, whether or not one of the keys is an alias. The
	// decoder checks the keys that it reads into an any value, so the
	// check reaches every target. A typed map also refuses two keys of
	// different names that give one key of the map. With
	// AllowDuplicateMapKey, a map keeps the later entry and a MapSlice
	// keeps both.
	tcs := map[string]struct {
		input string
		// Err is the error of each decode without AllowDuplicateMapKey.
		err string
		// Want holds, by the name of each target that the case decodes
		// into, the value of the decode with AllowDuplicateMapKey.
		want map[string]any
	}{
		"an alias key in a flow mapping": {
			input: "x: &x 1\nm: {1: a, ? *x : b}\n",
			err:   `[2:13] duplicate key "1"`,
			want: map[string]any{
				"any": map[string]any{"x": uint64(1), "m": map[string]any{"1": "b"}},
				"ordered any": yaml.MapSlice{
					{Key: "x", Value: uint64(1)},
					{Key: "m", Value: yaml.MapSlice{{Key: "1", Value: "a"}, {Key: "1", Value: "b"}}},
				},
				"struct": mapped{M: map[any]any{uint64(1): "b"}},
			},
		},
		"an alias of an explicit key": {
			input: "{? &x a: 1, ? *x : 2}\n",
			err:   `[1:15] duplicate key "a"`,
			want: map[string]any{
				"any":            map[string]any{"a": uint64(2)},
				"ordered any":    yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "a", Value: uint64(2)}},
				"map[string]any": map[string]any{"a": uint64(2)},
			},
		},
		"an alias of an integer key": {
			input: "&a 1 : x\n*a : y\n",
			err:   `[2:1] duplicate key "1"`,
			want: map[string]any{
				"any":            map[string]any{"1": "y"},
				"map[any]any":    map[any]any{uint64(1): "y"},
				"map[int]string": map[int]string{1: "y"},
			},
		},
		"an alias key in a merged mapping": {
			input: "server: {<<: {&k name: a, *k : b}}\n",
			err:   `[1:27] duplicate key "name"`,
			want: map[string]any{
				"any": map[string]any{"server": map[string]any{"name": "b"}},
				"ordered any": yaml.MapSlice{
					{Key: "server", Value: yaml.MapSlice{{Key: "name", Value: "a"}, {Key: "name", Value: "b"}}},
				},
				"map[string]map[string]string": map[string]map[string]string{"server": {"name": "b"}},
			},
		},
		"an alias key in a mapping of a merge sequence": {
			input: "server:\n  <<: [{&k name: a, *k : b}]\n",
			err:   `[2:21] duplicate key "name"`,
			want: map[string]any{
				"ordered any": yaml.MapSlice{
					{Key: "server", Value: yaml.MapSlice{{Key: "name", Value: "a"}, {Key: "name", Value: "b"}}},
				},
				"map[string]map[string]string": map[string]map[string]string{"server": {"name": "b"}},
			},
		},
		"an alias of a float beside an integer of one name": {
			input: "x: &x 1.0\nm: {? *x : a, 1: b}\n",
			err:   `[2:15] duplicate key "1"`,
			want: map[string]any{
				"struct": mapped{M: map[any]any{float64(1): "a", uint64(1): "b"}},
			},
		},
		"two names that give one key of a typed map": {
			input: "\"01\": a\n1: b\n",
			err:   `[2:1] duplicate key "1"`,
			want: map[string]any{
				"map[int]string": map[int]string{1: "b"},
			},
		},
	}

	for name, tc := range tcs {
		for targetName, want := range tc.want {
			t.Run(name+" into "+targetName, func(t *testing.T) {
				t.Parallel()

				tg, ok := targets[targetName]
				require.True(t, ok, "unknown target %q", targetName)

				err := yaml.UnmarshalWithOptions([]byte(tc.input), tg.value(), tg.opts...)
				require.ErrorAs(t, err, new(*up.DuplicateKeyError))
				assert.Contains(t, err.Error(), tc.err)

				got := tg.value()
				allowed := slices.Concat(tg.opts, []yaml.DecodeOption{yaml.AllowDuplicateMapKey()})
				require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.input), got, allowed...))
				assert.Equal(t, want, reflect.ValueOf(got).Elem().Interface())
			})
		}
	}
}

func TestDecodeScalarAfterDocumentEnd(t *testing.T) {
	t.Parallel()

	// A scalar on a line after a "..." marker opens the next document.
	// Go-yaml refuses the scalar with "unexpected end content".
	src := "a\n...\nb\n"

	var v any

	require.NoError(t, yaml.Unmarshal([]byte(src), &v))
	assert.Equal(t, "a", v)

	dec := yaml.NewDecoder(strings.NewReader(src))

	var first, second any

	require.NoError(t, dec.Decode(&first))
	require.NoError(t, dec.Decode(&second))
	assert.Equal(t, "a", first)
	assert.Equal(t, "b", second)
	require.ErrorIs(t, dec.Decode(new(any)), io.EOF)
}

// pointedBytesKey holds the YAML text that UnmarshalYAML gets.
type pointedBytesKey string

func (k *pointedBytesKey) UnmarshalYAML(b []byte) error {
	*k = pointedBytesKey(b)

	return nil
}

// pointedTextKey holds the text that UnmarshalText gets, after "t:".
type pointedTextKey string

func (k *pointedTextKey) UnmarshalText(b []byte) error {
	*k = pointedTextKey("t:" + string(b))

	return nil
}

// pointedJSONKey holds the JSON that UnmarshalJSON gets, after "j:".
type pointedJSONKey string

func (k *pointedJSONKey) UnmarshalJSON(b []byte) error {
	*k = pointedJSONKey("j:" + string(b))

	return nil
}

// pointedPlainKey is a type that a function from CustomUnmarshaler
// decodes.
type pointedPlainKey string

func TestUnmarshalPointerKeyUnmarshaler(t *testing.T) {
	t.Parallel()

	custom := yaml.CustomUnmarshaler(func(k *pointedPlainKey, b []byte) error {
		*k = pointedPlainKey("c:" + string(b))

		return nil
	})

	// A key whose type is a pointer to a type that decodes itself decodes
	// as a key of type *string does. A key that holds a value decodes
	// through the unmarshaler into a new value. A null key gives a nil
	// pointer, and an alias key takes the pointer of its anchor's key.
	// Go-yaml fails at the first key.
	tcs := map[string]struct {
		input  string
		decode func([]byte, ...yaml.DecodeOption) (any, error)
		opts   []yaml.DecodeOption
		// Want holds each entry of the map as its key, followed by "=" and
		// its value. Each key follows its pointers to the value, and a nil
		// pointer reads as "<nil>".
		want []string
	}{
		"YAML bytes": {
			input:  "a: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"a=1"},
		},
		"null under YAML bytes": {
			input:  "~: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"<nil>=1"},
		},
		// An alias key repeats the key of its anchor, as it does in a map
		// of *string keys.
		"alias under YAML bytes": {
			input:  "&x a: 1\n*x : 2\n",
			decode: pointerKeyed[*pointedBytesKey],
			opts:   []yaml.DecodeOption{yaml.AllowDuplicateMapKey()},
			want:   []string{"a=2"},
		},
		// A null under an anchor or a tag gives the unmarshaler its text.
		"anchored null under YAML bytes": {
			input:  "&x ~: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"~=1"},
		},
		"tagged null under YAML bytes": {
			input:  "!!null ~: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"!!null ~=1"},
		},
		"explicit null under YAML bytes": {
			input:  "? ~\n: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"<nil>=1"},
		},
		"explicit key under YAML bytes": {
			input:  "? x\n: 1\n",
			decode: pointerKeyed[*pointedBytesKey],
			want:   []string{"x\n=1"},
		},
		"text": {
			input:  "a: 1\n",
			decode: pointerKeyed[*pointedTextKey],
			want:   []string{"t:a=1"},
		},
		"duration": {
			input:  "1s: 1\n",
			decode: pointerKeyed[*time.Duration],
			want:   []string{"1s=1"},
		},
		"pointer to a pointer": {
			input:  "a: 1\n~: 2\n",
			decode: pointerKeyed[**pointedBytesKey],
			want:   []string{"<nil>=2", "a=1"},
		},
		"custom unmarshaler": {
			input:  "a: 1\n~: 2\n",
			decode: pointerKeyed[*pointedPlainKey],
			opts:   []yaml.DecodeOption{custom},
			want:   []string{"<nil>=2", "c:a=1"},
		},
		"JSON": {
			input:  "a: 1\n",
			decode: pointerKeyed[*pointedJSONKey],
			opts:   []yaml.DecodeOption{yaml.UseJSONUnmarshaler()},
			want:   []string{`j:"a"=1`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.decode([]byte(tc.input), tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("alias of a key", func(t *testing.T) {
		t.Parallel()

		src := []byte("&x a: 1\n*x : 2\n")

		var plain map[*string]int

		want := yaml.Unmarshal(src, &plain)
		require.ErrorAs(t, want, new(*up.DuplicateKeyError))

		var keyed map[*pointedBytesKey]int

		err := yaml.Unmarshal(src, &keyed)
		require.ErrorAs(t, err, new(*up.DuplicateKeyError))
		assert.Equal(t, want.Error(), err.Error())
	})

	t.Run("unmarshaler error", func(t *testing.T) {
		t.Parallel()

		var keyed map[*failing]int

		err := yaml.Unmarshal([]byte("a: 1\n"), &keyed)
		require.ErrorIs(t, err, errSentinel)
	})

	t.Run("key of the base type", func(t *testing.T) {
		t.Parallel()

		var keyed map[pointedBytesKey]int

		require.NoError(t, yaml.Unmarshal([]byte("a: 1\n~: 2\n"), &keyed))
		assert.Equal(t, map[pointedBytesKey]int{"a": 1, "~": 2}, keyed)
	})

	t.Run("go-yaml", func(t *testing.T) {
		t.Parallel()

		var keyed map[*pointedBytesKey]int

		err := up.Unmarshal([]byte("a: 1\n"), &keyed)
		require.ErrorContains(t, err, `cannot convert "string" type to "ptr" type`)
	})
}

// pointerKeyed decodes src into a map of int values keyed by the pointer
// type K. It returns each entry of the map as its key, followed by "=" and
// its value, in sorted order. Each key follows its pointers to the value,
// and a nil pointer reads as "<nil>".
func pointerKeyed[K comparable](src []byte, opts ...yaml.DecodeOption) (any, error) {
	var m map[K]int

	err := yaml.UnmarshalWithOptions(src, &m, opts...)
	if err != nil {
		return nil, err
	}

	entries := make([]string, 0, len(m))
	for k, v := range m {
		key := reflect.ValueOf(k)
		for key.Kind() == reflect.Pointer && !key.IsNil() {
			key = key.Elem()
		}

		name := "<nil>"
		if key.Kind() != reflect.Pointer {
			name = fmt.Sprint(key.Interface())
		}

		entries = append(entries, fmt.Sprintf("%s=%d", name, v))
	}

	slices.Sort(entries)

	return entries, nil
}

func TestUnmarshalTagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// An alias of an anchor that comes after a tag reads the tag too, as
	// an alias of an anchor before the tag does.
	tcs := map[string]struct {
		want  any
		input string
	}{
		"str tag": {
			input: "p: !!str &k 5\nq: *k\n",
			want:  map[string]any{"p": "5", "q": "5"},
		},
		"str tag after the anchor": {
			input: "p: &k !!str 5\nq: *k\n",
			want:  map[string]any{"p": "5", "q": "5"},
		},
		"int tag": {
			input: "p: !!int &k \"5\"\nq: *k\n",
			want:  map[string]any{"p": 5, "q": 5},
		},
		"str tag in a flow sequence": {
			input: "[!!str &k 5, *k]\n",
			want:  []any{"5", "5"},
		},
		"str tag on a null": {
			input: "p: !!str &k ~\nq: *k\n",
			want:  map[string]any{"p": "~", "q": "~"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNodeToValueTagBeforeAnchorResolver(t *testing.T) {
	t.Parallel()

	// A resolver binds each alias to the tag above its anchor, the alias
	// inside the anchor too. The decoder keys the anchor by that tag, so
	// the alias inside reads as null and not as one more read of the
	// anchor.
	f, err := yamlparse.ParseBytes([]byte("p: !t &k [*k]\n# c\nq: *k\n"), yamlparse.ParseComments)
	require.NoError(t, err)

	holders := map[string]ast.Node{}

	mapping, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	for _, entry := range mapping.Values {
		if tag, ok := entry.Value.(*ast.TagNode); ok {
			if anchor, ok := tag.Value.(*ast.AnchorNode); ok {
				holders[anchor.Name.GetToken().Value] = tag
			}
		}
	}

	resolve := func(alias *ast.AliasNode) (ast.Node, bool) {
		node, ok := holders[alias.Value.GetToken().Value]

		return node, ok
	}

	var got any

	require.NoError(t, yaml.NodeToValue(f.Docs[0].Body, &got, yaml.ResolveAlias(resolve)))
	assert.Equal(t, map[string]any{"p": []any{nil}, "q": []any{nil}}, got)
}

func TestUnmarshalTagBeforeAnchorMergeBudget(t *testing.T) {
	t.Parallel()

	// A merge of an anchor after a tag counts the entries of the anchor
	// against the budget, as a merge of an anchor without a tag does.
	var b strings.Builder

	for i := range 20 {
		fmt.Fprintf(&b, "\n  k%d: %d", i, i)
	}

	entries := b.String()

	var merges strings.Builder

	for i := range 20 {
		fmt.Fprintf(&merges, "m%d:\n  <<: *k\n", i)
	}

	tcs := map[string]struct {
		input string
	}{
		"tag before the anchor": {input: "base: !t &k" + entries + "\n" + merges.String()},
		"no tag":                {input: "base: &k" + entries + "\n" + merges.String()},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]map[string]int

			err := yaml.UnmarshalWithOptions([]byte(tc.input), &got, yaml.AliasBudget(50, 1<<20, math.MaxInt))
			require.ErrorIs(t, err, yaml.ErrAliasBudget)
		})
	}
}

func TestUnmarshalTextOfAliasToTagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// The text of an alias of an anchor after a tag starts at the tag. The
	// anchor takes the place of the tag, and the tag takes the place of
	// the anchor. An alias below the value leaves out the anchor. The text
	// reads as the document reads the alias.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"literal scalar": {
			input: "a: !t &a |\n  lit\nv: *a\n",
			want:  "&a !t |\n  lit\n",
		},
		"literal scalar with a comment": {
			input: "a: !t &a | # d\n  lit\nv: *a\n",
			want:  "&a !t | \n  lit\n",
		},
		"literal scalar with a more indented line": {
			input: "a: !!str &a |\n  lit\n   more\nv: *a\n",
			want:  "&a !!str |\n  lit\n   more\n",
		},
		"folded scalar": {
			input: "a: !t &a >\n  lit\nv: *a\n",
			want:  "&a !t >\n  lit\n",
		},
		"in a block sequence": {
			input: "a:\n- !t &a |\n  lit\nv: *a\n",
			want:  "&a !t |\n  lit\n",
		},
		"in a nested mapping": {
			input: "x:\n  a: !t &a |\n    lit\nv: *a\n",
			want:  "&a !t |\n  lit\n",
		},
		"anchor on the next line": {
			input: "a: !t\n  &a |\n  lit\nv: *a\n",
			want:  "&a\n  !t |\n  lit\n",
		},
		"multi-line flow sequence": {
			input: "a: !t &a [x,\n  [y,\n    z]]\nv: *a\n",
			want:  "&a !t [x,\n  [y,\n    z]]",
		},
		"multi-line plain scalar": {
			input: "a: !t &a foo\n  bar\nv: *a\n",
			want:  "&a !t foo\n  bar\n",
		},
		"comment after the anchor": {
			input: "a: !t &a # c\n  |\n  lit\nv: *a\n",
			want:  "&a !t\n  |\n  lit\n",
		},
		"comment after the tag": {
			input: "a: !t # c\n  &a |\n  lit\nv: *a\n",
			want:  "&a \n  !t |\n  lit\n",
		},
		"explicit key": {
			input: "? !t &a |\n  lit\n: x\nv: *a\n",
			want:  "&a !t |\n  lit\n",
		},
		"in a flow sequence": {
			input: "m: [!!int &x 5]\nv:\n  k: *x\n",
			want:  "k: !!int 5",
		},
		"in a block mapping": {
			input: "m: !!int &x 5\nv:\n  k: *x\n",
			want:  "k: !!int 5\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct {
				V any `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &want))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalTextOfNodeAfterAnchor(t *testing.T) {
	t.Parallel()

	// The text of a node after an anchor keeps the indent of each line past
	// the key or the dash before the anchor, also after a line comment. So
	// does the text of an alias of that anchor. At the root, it keeps the
	// indent past the anchor or past the first token of the node, whichever
	// sits further left. So the text keeps a nested node in its parent, and
	// go-yaml reads each text as the document reads the value. The place
	// names where the text sits: the value of "v", its first item, or the
	// root.
	tcs := map[string]struct {
		input string
		place string
		want  string
	}{
		"tagged block sequence": {
			input: "v: &x !!seq\n  - k: 1\n    j: 2\n  - b\n",
			want:  "!!seq\n  - k: 1\n    j: 2\n  - b",
		},
		"tagged block sequence with a value below its dash": {
			input: "v: &x !!seq\n  -\n    a\n  - b\n",
			want:  "!!seq\n  -\n    a\n  - b",
		},
		"custom tag on a block sequence with a comment": {
			input: "v: &x !t\n  - k: 1\n    j: 2 # c\n  - b\n",
			want:  "!t\n  - k: 1\n    j: 2 \n  - b",
		},
		"anchor and tag on their own line": {
			input: "v:\n  &x !!seq\n  - k: 1\n    j: 2\n  - b\n",
			want:  "!!seq\n  - k: 1\n    j: 2\n  - b",
		},
		"custom tag on a nested block mapping": {
			input: "v: &x !t\n  k:\n    j: 1\n",
			want:  "!t\n  k:\n    j: 1",
		},
		"tagged literal scalar with a more indented line": {
			input: "v: &x !!str |\n  a\n   b\n",
			want:  "!!str |\n  a\n   b\n",
		},
		"custom tag on a block mapping with a literal scalar": {
			input: "v: &x !t\n  k: |\n    a\n     b\n",
			want:  "!t\n  k: |\n    a\n     b\n",
		},
		"custom tag on a block mapping with a value below its key": {
			input: "v: &x !t\n  k: 1\n  j:\n    2\n",
			want:  "!t\n  k: 1\n  j:\n    2",
		},
		"anchor above a custom tag": {
			input: "v: &x\n  !t\n  k:\n    j: 1\n",
			want:  "!t\n  k:\n    j: 1",
		},
		"literal scalar": {
			input: "v: &x |\n  a\n   b\n",
			want:  "|\n  a\n   b\n",
		},
		"folded scalar": {
			input: "v: &x >\n  a\n   b\n",
			want:  ">\n  a\n   b\n",
		},
		"multi-line flow sequence": {
			input: "v: &x [a,\n  [b,\n    c]]\n",
			want:  "[a,\n  [b,\n    c]]",
		},
		"multi-line plain scalar": {
			input: "v: &x foo\n  bar\n",
			want:  "foo\n  bar",
		},
		"alias of a literal scalar": {
			input: "a: &a |\n  lit\nv: *a\n",
			want:  "|\n  lit\n",
		},
		"alias of a literal scalar with a comment": {
			input: "a: &a | # d\n  lit\nv: *a\n",
			want:  "| \n  lit\n",
		},
		"literal scalar in a sequence": {
			input: "v:\n- &x |\n  a\n   b\n",
			place: "item",
			want:  "|\n  a\n   b\n",
		},
		"custom tag on a block sequence in a sequence": {
			input: "v:\n- &x !t\n  - k: 1\n    j: 2\n  - b\n",
			place: "item",
			want:  "!t\n  - k: 1\n    j: 2\n  - b",
		},
		"literal scalar at the root": {
			input: "&x |\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"literal scalar on the line after a root anchor": {
			input: "&x\n|\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"multi-line plain scalar at the root": {
			input: "&x foo\n  bar\n",
			place: "root",
			want:  "foo\n  bar",
		},
		"literal scalar below a key and a more indented anchor": {
			input: "v: # c\n    &x\n  |\n   a\n    b\n",
			want:  "|\n   a\n    b\n",
		},
		"literal scalar below a key with a line comment": {
			input: "v: # c\n  &x |\n   a\n    b\n",
			want:  "|\n   a\n    b\n",
		},
		"literal scalar on the line after a more indented root anchor": {
			input: "  &x\n|\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"literal scalar more indented than the root anchor above it": {
			input: "&x\n  |\n    a\n     b\n",
			place: "root",
			want:  "|\n    a\n     b\n",
		},
		"custom tag on the line after a more indented root anchor": {
			input: "  &x\n!t\nk:\n  j: 1\n",
			place: "root",
			want:  "!t\nk:\n  j: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var all any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &all))

			var (
				got   string
				value any
			)

			switch tc.place {
			case "root":
				var text bytesValue

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &text))

				got, value = text.s, all

			case "item":
				var texts struct {
					V []bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &texts))
				require.NotEmpty(t, texts.V)

				fields, ok := all.(map[string]any)
				require.True(t, ok)

				items, ok := fields["v"].([]any)
				require.True(t, ok)

				got, value = texts.V[0].s, items[0]

			default:
				var text struct {
					V bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &text))

				fields, ok := all.(map[string]any)
				require.True(t, ok)

				got, value = text.V.s, fields["v"]
			}

			assert.Equal(t, tc.want, got)

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got), &reread))
			assert.Equal(t, value, reread)
		})
	}
}

func TestUnmarshalTextOfValueAfterLineCommentOrMarker(t *testing.T) {
	t.Parallel()

	// The text of a block scalar keeps the indent of each line past the
	// key, the dash, or the "---" before it. It keeps that indent after a
	// line comment that ends the line of the key or the dash, and under
	// the "?" or the ":" of an explicit key. So go-yaml reads each text as
	// the document reads the value. The place names where the text sits:
	// the value of "v", its first item, or the root.
	tcs := map[string]struct {
		input string
		place string
		want  string
	}{
		"literal scalar below a key with a line comment": {
			input: "v: # c\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"literal scalar below a key with an anchor and a line comment": {
			input: "v: &x # c\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"alias of a literal scalar below an anchor and a line comment": {
			input: "a: &a # c\n  |\n  lit\nv: *a\n",
			want:  "|\n  lit\n",
		},
		"flow sequence below a key with a line comment": {
			input: "v: # c\n  [a,\n   b]\n",
			want:  "[a,\n   b]",
		},
		"literal scalar below a dash with a line comment": {
			input: "v:\n- # c\n  |\n  lit\n",
			place: "item",
			want:  "|\n  lit\n",
		},
		"literal scalar below a dash with an anchor and a line comment": {
			input: "v:\n- &a # c\n  |\n  lit\n",
			place: "item",
			want:  "|\n  lit\n",
		},
		"literal scalar after a document start marker": {
			input: "--- |\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"anchored literal scalar after a document start marker": {
			input: "--- &x |\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"folded scalar after a document start marker": {
			input: "--- >\n  a\n   b\n",
			place: "root",
			want:  ">\n  a\n   b\n",
		},
		"literal scalar below a document start marker with a line comment": {
			input: "--- # c\n  |\n  a\n   b\n",
			place: "root",
			want:  "|\n  a\n   b\n",
		},
		"literal scalar after the colon of an explicit key": {
			input: "? v\n: |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"literal scalar below the colon of an explicit key": {
			input: "? v\n:\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"literal scalar below the colon of an explicit key with a line comment": {
			input: "? v\n: # c\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"anchored literal scalar after the colon of an explicit key": {
			input: "? v\n: &a |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"alias of a literal scalar after the colon of an explicit key": {
			input: "? k\n: &a |\n  lit\nv: *a\n",
			want:  "|\n  lit\n",
		},
		"alias of an explicit literal scalar key": {
			input: "? &a |\n  lit\n: x\nv: *a\n",
			want:  "|\n  lit\n",
		},
		"alias of an explicit literal scalar key with a tag": {
			input: "? !t &a |\n  lit\n: x\nv: *a\n",
			want:  "&a !t |\n  lit\n",
		},
		"tagged literal scalar after the colon of an explicit key": {
			input: "? v\n: !t &a |\n  lit\n",
			want:  "&a !t |\n  lit\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var all any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &all))

			var (
				got   string
				value any
			)

			switch tc.place {
			case "root":
				var text bytesValue

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &text))

				got, value = text.s, all

			case "item":
				var texts struct {
					V []bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &texts))
				require.NotEmpty(t, texts.V)

				fields, ok := all.(map[string]any)
				require.True(t, ok)

				items, ok := fields["v"].([]any)
				require.True(t, ok)

				got, value = texts.V[0].s, items[0]

			default:
				var text struct {
					V bytesValue `yaml:"v"`
				}

				require.NoError(t, yaml.Unmarshal([]byte(tc.input), &text))

				fields, ok := all.(map[string]any)
				require.True(t, ok)

				got, value = text.V.s, fields["v"]
			}

			assert.Equal(t, tc.want, got)

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got), &reread))
			assert.Equal(t, value, reread)
		})
	}
}

func TestUnmarshalTextOfBlockScalarBelowCommentLine(t *testing.T) {
	t.Parallel()

	// The text of a block scalar below a comment line takes the indent of
	// its key off the start of each line, so the content remains below the
	// header. A decode without comments leaves out the comment, and go-yaml
	// reads each text as the document reads the value.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"comment line": {
			input: "v:\n  # c\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
		"line comment and comment line": {
			input: "v: # a\n  # b\n  |\n  lit\n",
			want:  "|\n  lit\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, "lit\n", reread)
		})
	}
}

func TestUnmarshalAnchoredMergeKey(t *testing.T) {
	t.Parallel()

	// An anchor before a "<<" merge key on its line names the key, and the
	// key still merges. Each alias of the anchor reads the string "<<".
	tcs := map[string]struct {
		want  any
		input string
	}{
		"implicit key before another key": {
			input: "&x <<: {a: 1}\nd: 2\n",
			want:  map[string]any{"a": uint64(1), "d": uint64(2)},
		},
		"implicit key after another key": {
			input: "m:\n  b: 2\n  &x <<: {a: 1}\n",
			want:  map[string]any{"m": map[string]any{"a": uint64(1), "b": uint64(2)}},
		},
		"implicit key in a flow mapping": {
			input: "{&x <<: {a: 1}}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"explicit key in a flow mapping": {
			input: "{? &x << : {a: 1}}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"explicit key in a flow sequence": {
			input: "[? &x << : {a: 1}]\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"explicit key after a merge tag in a flow mapping": {
			input: "{? !!merge &x << : {a: 1}}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"implicit key after a merge tag": {
			input: "!!merge &x <<: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"alias of the key": {
			input: "m:\n  &x <<: {a: 1}\nn: *x\n",
			want:  map[string]any{"m": map[string]any{"a": uint64(1)}, "n": "<<"},
		},
		"alias of the key of an item": {
			input: "- &x <<: {a: 1}\n- *x\n",
			want:  []any{map[string]any{"a": uint64(1)}, "<<"},
		},
		"alias of the key after a merge tag": {
			input: "!!merge &x <<: {a: 1}\nn: *x\n",
			want:  map[string]any{"a": uint64(1), "n": "<<"},
		},
		"alias of the key before a merge tag": {
			input: "&x !!merge <<: {a: 1}\nn: *x\n",
			want:  map[string]any{"a": uint64(1), "n": "<<"},
		},
		"alias of the key in a flow mapping": {
			input: "{&x <<: {a: 1}, n: *x}\n",
			want:  map[string]any{"a": uint64(1), "n": "<<"},
		},
		"alias of the key in its value": {
			input: "&x <<: {a: *x}\n",
			want:  map[string]any{"a": "<<"},
		},
		"alias after an earlier anchor of the same name": {
			input: "a: &x 1\nm:\n  &x <<: {b: 2}\nc: *x\n",
			want: map[string]any{
				"a": uint64(1),
				"m": map[string]any{"b": uint64(2)},
				"c": "<<",
			},
		},
		"alias of an item after an earlier anchor of the same name": {
			input: "- &x a\n- &x <<: {b: 2}\n- *x\n",
			want:  []any{"a", map[string]any{"b": uint64(2)}, "<<"},
		},
		"alias after an earlier anchored key of the same name": {
			input: "&x a: 1\n&x <<: {b: 2}\nc: *x\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2), "c": "<<"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalAliasOfAnchoredMergeKeyTargets(t *testing.T) {
	t.Parallel()

	// An alias of an anchored merge key reads the string "<<" into each
	// kind of target, so each path that merges a key records its anchor.
	// NodeToValue decodes a node outside a parsed file, so it reads the
	// anchors through DecodeFromNode and not through the parse of
	// Unmarshal.
	type target struct {
		A int    `yaml:"a"`
		N string `yaml:"n"`
	}

	type itemTarget struct {
		I yaml.MapItem `yaml:"i"`
		N string       `yaml:"n"`
	}

	tcs := map[string]struct {
		target func() any
		want   any
		input  string
		opts   []yaml.DecodeOption
	}{
		"interface": {
			input:  "&x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(any) },
			want:   map[string]any{"a": uint64(1), "n": "<<"},
		},
		"interface with an ordered map": {
			input:  "&x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(any) },
			opts:   []yaml.DecodeOption{yaml.UseOrderedMap()},
			want:   yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "n", Value: "<<"}},
		},
		"interface of a single pair": {
			input:  "- &x <<: {a: 1}\n- *x\n",
			target: func() any { return new(any) },
			want:   []any{map[string]any{"a": uint64(1)}, "<<"},
		},
		"interface of a single pair with an ordered map": {
			input:  "- &x <<: {a: 1}\n- *x\n",
			target: func() any { return new(any) },
			opts:   []yaml.DecodeOption{yaml.UseOrderedMap()},
			want:   []any{yaml.MapSlice{{Key: "a", Value: uint64(1)}}, "<<"},
		},
		"map of strings": {
			input:  "&x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(map[string]string) },
			want:   map[string]string{"a": "1", "n": "<<"},
		},
		"map slice": {
			input:  "&x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(yaml.MapSlice) },
			want:   yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "n", Value: "<<"}},
		},
		"struct": {
			input:  "&x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(target) },
			want:   target{A: 1, N: "<<"},
		},
		"map item": {
			input:  "i:\n  &x <<: {a: 1}\nn: *x\n",
			target: func() any { return new(itemTarget) },
			want:   itemTarget{I: yaml.MapItem{Key: "a", Value: uint64(1)}, N: "<<"},
		},
	}

	readings := map[string]func(input string, v any, opts ...yaml.DecodeOption) error{
		"unmarshal": func(input string, v any, opts ...yaml.DecodeOption) error {
			return yaml.UnmarshalWithOptions([]byte(input), v, opts...)
		},
		"node": func(input string, v any, opts ...yaml.DecodeOption) error {
			f, err := yamlparse.Parse(yamlscan.Tokenize(input), 0)
			if err != nil {
				return err
			}

			return yaml.NodeToValue(f.Docs[0].Body, v, opts...)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, decode := range readings {
				v := tc.target()

				require.NoError(t, decode(tc.input, v, tc.opts...), reading)
				assert.Equal(t, tc.want, reflect.ValueOf(v).Elem().Interface(), reading)
			}
		})
	}
}

func TestNodeToValueAnchoredMergeKeyPair(t *testing.T) {
	t.Parallel()

	// A pair with an anchored merge key reads the alias of the key in its
	// value as the string "<<", also as the node of a decode.
	f, err := yamlparse.Parse(yamlscan.Tokenize("&x <<: {a: *x}\nb: 2\n"), 0)
	require.NoError(t, err)

	mapping, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	var got any

	require.NoError(t, yaml.NodeToValue(mapping.Values[0], &got))
	assert.Equal(t, map[string]any{"a": "<<"}, got)

	var ordered any

	require.NoError(t, yaml.NodeToValue(mapping.Values[0], &ordered, yaml.UseOrderedMap()))
	assert.Equal(t, yaml.MapSlice{{Key: "a", Value: "<<"}}, ordered)
}

func TestCommentToMapCommentAfterLaterDash(t *testing.T) {
	t.Parallel()

	// The parser gives the comment after a later "-" of a block sequence
	// to the item after it as a head comment, after the comment lines
	// above that "-". So CommentToMap files the comment at the path of the
	// item, as it files the comment after the first "-". Go-yaml drops it.
	tcs := map[string]struct {
		src  string
		want yaml.CommentMap
	}{
		"block sequence": {
			src:  "v:\n- 1\n- # i\n  - 2\n",
			want: yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" i")}},
		},
		"block mapping": {
			src:  "v:\n- 1\n- # i\n  a: 1\n",
			want: yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" i")}},
		},
		"root sequence": {
			src:  "- 1\n- # i\n  2\n",
			want: yaml.CommentMap{"$[1]": {yaml.HeadComment(" i")}},
		},
		"comment lines above the dash": {
			src:  "v:\n- 1\n# h\n- # i\n  - 2\n",
			want: yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " i")}},
		},
		"comment after each dash": {
			src: "v:\n- # a\n  1\n- # b\n  - 2\n- # c\n  - 3\n",
			want: yaml.CommentMap{
				"$.v[0]": {yaml.HeadComment(" a")},
				"$.v[1]": {yaml.HeadComment(" b")},
				"$.v[2]": {yaml.HeadComment(" c")},
			},
		},
		"comment lines below the dash": {
			// The map keeps the first head comment at a path.
			src:  "v:\n- 1\n- # i\n  # j\n  2\n",
			want: yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" i")}},
		},
		"comment lines below the dash above a block sequence": {
			src: "v:\n- 1\n- # i\n  # j\n  - 2\n",
			want: yaml.CommentMap{
				"$.v[1]":    {yaml.HeadComment(" i")},
				"$.v[1][0]": {yaml.HeadComment(" j")},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yaml.CommentMap{}

			var v any

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &v, yaml.CommentToMap(got)))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesCommentAfterLaterDash(t *testing.T) {
	t.Parallel()

	// The entry of a later "-" keeps its comment, so the text that an
	// unmarshaler gets writes the comment once, after the "-".
	src := "x:\n  v:\n    - a\n    - # c\n      b\n    - d\n"

	var got map[string]bytesValue

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
	assert.Equal(t, "v:\n  - a\n  - # c\n    b\n  - d", strings.TrimSpace(got["x"].s))
}

func TestUnmarshalerBytesCommentAfterFirstDash(t *testing.T) {
	t.Parallel()

	// The parser gives the comment after the first "-" of a block sequence
	// to the sequence and to its first entry. With CommentToMap, the text
	// that an unmarshaler gets writes the comment once, after the "-". A
	// copy before the "-" of a nested sequence ends the line of the outer
	// "-", and the text then holds one more entry.
	//
	// Go-yaml does not decode a sequence key into an any value, so the
	// test reads the text of such a key with the copy alone.
	tcs := map[string]struct {
		src    string
		want   string
		seqKey bool
	}{
		"block mapping in a nested sequence": {
			src:  "v:\n  - - # c\n      a: 1\n",
			want: "- - # c\n    a: 1",
		},
		"explicit key in a nested sequence": {
			src:  "v:\n  - - # c\n      ? a\n",
			want: "- - # c\n    ? a\n    : null",
		},
		"block sequence in a nested sequence": {
			src:  "v:\n  - - # c\n      - a\n",
			want: "- - # c\n    - a",
		},
		"scalar in a nested sequence": {
			src:  "v:\n  - - # c\n      a\n",
			want: "- - # c\n    a",
		},
		"nested sequence with two entries": {
			src:  "v:\n  - - # c\n      a: 1\n    - b\n",
			want: "- - # c\n    a: 1\n  - b",
		},
		"two nested sequences": {
			src:  "v:\n  - - # c\n      a: 1\n  - - # d\n      b: 2\n",
			want: "- - # c\n    a: 1\n- - # d\n    b: 2",
		},
		"three dashes": {
			src:  "v:\n  - - - # c\n        a: 1\n",
			want: "- - - # c\n      a: 1",
		},
		"nested sequence at column 0": {
			src:  "v:\n- - # c\n    a: 1\n",
			want: "- - # c\n    a: 1",
		},
		"comment after each dash": {
			src:  "v:\n  - # e\n    - # c\n      a: 1\n",
			want: "- # e\n  - # c\n    a: 1",
		},
		"sequence": {
			src:  "v:\n  - # c\n    a: 1\n",
			want: "- # c\n  a: 1",
		},
		"sequence of a key": {
			src:  "v:\n  a:\n  - # c\n    b\n",
			want: "a:\n- # c\n  b",
		},
		"nested sequence in an explicit key": {
			src:    "v:\n  ? - # c\n      a\n",
			want:   "? - # c\n    a\n: null",
			seqKey: true,
		},
		"comment lines above the dash": {
			src:  "v:\n  a:\n    # h\n    - # c\n      b\n",
			want: "a:\n  # h\n  - # c\n    b",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			if tc.seqKey {
				return
			}

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestCommentToMapCommentLinesAboveScalar(t *testing.T) {
	t.Parallel()

	// The parser copy moves the comments of a scalar, a flow collection,
	// or a block scalar value after the first to the foot comment of its
	// pair. The comment map files them as comments of the value, together
	// with the comment that the value keeps. The comment on the line of a
	// scalar is a line comment.
	tcs := map[string]struct {
		src  string
		want yaml.CommentMap
	}{
		"comment lines in a sequence item": {
			src: "- b:\n    # t\n    # u\n    1\n  # f\n",
			want: yaml.CommentMap{
				"$[0].b": {yaml.HeadComment(" t", " u"), yaml.FootComment(" f")},
			},
		},
		"line comment below a commented colon": {
			src: "a: # k\n  1 # e\n",
			want: yaml.CommentMap{
				"$.a": {yaml.HeadComment(" k"), yaml.LineComment(" e")},
			},
		},
		"line comment below a comment line": {
			src: "a:\n  # d\n  b # e\n",
			want: yaml.CommentMap{
				"$.a": {yaml.HeadComment(" d"), yaml.LineComment(" e")},
			},
		},
		"line comment of a sequence item below a comment line": {
			src: "-\n  # d\n  b # e\n",
			want: yaml.CommentMap{
				"$[0]": {yaml.HeadComment(" d"), yaml.LineComment(" e")},
			},
		},
		"line comment below a comment line in a sequence item": {
			src: "- b:\n    # t\n    1 # e\n",
			want: yaml.CommentMap{
				"$[0].b": {yaml.HeadComment(" t"), yaml.LineComment(" e")},
			},
		},
		"line comment of a flow sequence below a comment line": {
			src: "- b:\n    # t\n    [1] # e\n",
			want: yaml.CommentMap{
				"$[0].b[0]": {yaml.HeadComment(" t", " e")},
			},
		},
		"line comment of a flow mapping below a comment line": {
			src: "- b:\n    # t\n    {x: y} # e\n",
			want: yaml.CommentMap{
				"$[0].b":   {yaml.LineComment(" e")},
				"$[0].b.x": {yaml.HeadComment(" t")},
			},
		},
		"line comment of the value of an explicit key below a comment line": {
			src: "- ? b\n  # t\n  : 1 # e\n",
			want: yaml.CommentMap{
				"$[0].b": {yaml.HeadComment(" t"), yaml.LineComment(" e")},
			},
		},
		"comment lines below an anchor in a sequence item": {
			src: "- b: &x\n    # t\n    # u\n    1\n  c: *x\n",
			want: yaml.CommentMap{
				"$[0].b": {yaml.HeadComment(" t", " u")},
			},
		},
		"line comment of an anchor below a commented colon": {
			src: "a: # k\n  &x # v\n  1\n",
			want: yaml.CommentMap{
				"$.a": {yaml.HeadComment(" k"), yaml.LineComment(" v")},
			},
		},
		"comment lines above a literal scalar in a sequence item": {
			src: "- b:\n    # t\n    # u\n    |\n      lit\n  # f\n",
			want: yaml.CommentMap{
				"$[0].b": {yaml.HeadComment(" t", " u"), yaml.FootComment(" f")},
			},
		},
		"comments after the brackets of a flow sequence in a sequence item": {
			src: "- a: [ # c\n    b] # e\n  # f\n",
			want: yaml.CommentMap{
				"$[0].a":    {yaml.FootComment(" f")},
				"$[0].a[0]": {yaml.HeadComment(" c", " e")},
			},
		},
		"comment lines above a flow sequence in a sequence item": {
			src: "- a:\n    # t\n    # u\n    [b]\n",
			want: yaml.CommentMap{
				"$[0].a[0]": {yaml.HeadComment(" t", " u")},
			},
		},
		"comment lines above the colon of an explicit key in a sequence item": {
			src: "- ? a\n  # t\n  # u\n  : b\n  # f\n",
			want: yaml.CommentMap{
				"$[0].a": {yaml.HeadComment(" t", " u"), yaml.FootComment(" f")},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yaml.CommentMap{}

			var v any

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &v, yaml.CommentToMap(got)))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesMovedComments(t *testing.T) {
	t.Parallel()

	// The parser copy moves the comments of the value of a pair after the
	// first to the foot comment of the pair. With CommentToMap, the text
	// that an unmarshaler gets writes them where the document has them, up
	// to the line break at its end. The whole document reads as src,
	// unless doc gives its text.
	tcs := map[string]struct {
		src  string
		doc  string
		want string
	}{
		"comments after the brackets of a flow sequence": {
			src:  "- a: [ # c\n    b] # e\n  # f\n",
			want: "[ # c\n  b] # e",
		},
		"comments after the brackets of a flow mapping": {
			src:  "- a: { # c\n    b: 1} # e\n",
			want: "{ # c\n  b: 1} # e",
		},
		"comment lines above a flow sequence": {
			src:  "- a:\n    # t\n    # u\n    [b]\n",
			want: "# t\n  # u\n  [b]",
		},
		"comment lines above the colon of an explicit key": {
			src:  "- ? a\n  # t\n  # u\n  : b\n",
			want: "# t\n# u\nb",
		},
		"comment lines above the colon of an explicit key with a literal scalar": {
			src:  "- ? a\n  # t\n  # u\n  : |\n    x\n",
			want: "# t\n# u\n|\n  x",
		},
		"comment lines above the colon of an explicit key with a flow sequence": {
			src:  "- ? a\n  # t\n  # u\n  : [b]\n",
			want: "# t\n# u\n[b]",
		},
		"comments around an anchored flow sequence": {
			src:  "- a: # k\n    &x\n    # t\n    [b] # e\n",
			want: "# t\n  [b] # e",
		},
		"comments around an anchored flow mapping": {
			src:  "- a: # k\n    &x\n    # t\n    {b: 1} # e\n",
			want: "# t\n  {b: 1} # e",
		},
		"comment line above an anchored flow sequence and its alias": {
			src:  "- a: # k\n    &x\n    # t\n    [b]\n  c: *x\n",
			doc:  "- a: # k\n    &x\n    # t\n    [b]\n  c:\n      # t\n      [b]",
			want: "# t\n  [b]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var doc bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &doc, yaml.CommentToMap(yaml.CommentMap{})))

			wantDoc := tc.doc
			if wantDoc == "" {
				wantDoc = strings.TrimRight(tc.src, "\n")
			}

			assert.Equal(t, wantDoc, strings.TrimRight(doc.s, "\n"))

			var got []map[string]bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			require.Len(t, got, 1)
			assert.Equal(t, tc.want, strings.TrimRight(got[0]["a"].s, "\n"))
		})
	}
}

func TestUnmarshalerBytesFootCommentOfFlowCollection(t *testing.T) {
	t.Parallel()

	// The parser gives the line comment after the last "," of a flow
	// collection to the collection as its foot comment. With CommentToMap,
	// the text that an unmarshaler gets writes that comment before the
	// closing bracket, and the text reads back to the value of the input.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow mapping": {
			src:  "v: {a: 1, # d\n  }\n",
			want: "{a: 1 # d\n  }",
		},
		"flow sequence": {
			src:  "v: [a, # d\n  ]\n",
			want: "[a # d\n  ]",
		},
		"nested flow sequence": {
			src:  "v: [[a, # d\n  ]]\n",
			want: "[[a # d\n  ]]",
		},
		"flow sequence in a flow mapping": {
			src:  "v: {k: [a, # d\n  ]}\n",
			want: "{k: [a # d\n  ]}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var back any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &back))
			assert.Equal(t, want.V, back)
		})
	}
}

func TestUnmarshalerBytesClosingCommentsOfRootFlowCollection(t *testing.T) {
	t.Parallel()

	// The parser gives the comment lines below a flow collection at the
	// root to the collection as its foot comment. With CommentToMap, the
	// text that an unmarshaler gets writes those lines after the closing
	// bracket, and the text reads back to the value of the input.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"flow mapping": {
			src:  "{a: 1}\n# c\n",
			want: "{a: 1}\n# c\n",
		},
		"flow mapping after a trailing comma": {
			src:  "{a: 1, # d\n}\n# c\n",
			want: "{a: 1 # d\n}\n# c\n",
		},
		"flow sequence": {
			src:  "[a]\n# c\n",
			want: "[a]\n# c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.s)

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var back any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &back))
			assert.Equal(t, want, back)
		})
	}
}

func TestUnmarshalerBytesFlowImplicitKeyColonLine(t *testing.T) {
	t.Parallel()

	// An implicit key of a flow mapping that holds only a tag can stand on
	// a line above its colon. The text that an unmarshaler gets keeps the
	// column of that colon. Go-yaml writes the colon at the start of its
	// line. The text keeps the comment lines between the key and its colon
	// when the decode keeps comments.
	tcs := map[string]struct {
		opts  []yaml.DecodeOption
		input string
		want  string
	}{
		"string tag": {
			input: "v: {!!str\n  : 1}\n",
			want:  "{!!str \"\"\n  : 1}",
		},
		"custom tag": {
			input: "v: {!t\n  : 1}\n",
			want:  "{null\n  : 1}",
		},
		"comment line before the colon": {
			opts:  []yaml.DecodeOption{yaml.CommentToMap(yaml.CommentMap{})},
			input: "v: {!!str\n  # c\n  : 1}\n",
			want:  "{!!str \"\"\n  # c\n  : 1}",
		},
		"comment line before the colon in a nested mapping": {
			opts:  []yaml.DecodeOption{yaml.CommentToMap(yaml.CommentMap{})},
			input: "v:\n  k: {!!null\n    # c\n    : 1}\n",
			want:  "k: {!!null null\n  # c\n  : 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.input), &got, tc.opts...))
			assert.Equal(t, tc.want, got.V.s)

			var again any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &again))
		})
	}
}

func TestUnmarshalerBytesFlowKeyWithoutColonLineBreak(t *testing.T) {
	t.Parallel()

	// An implicit key of a flow mapping can end its line in a pair without
	// a colon. The text that an unmarshaler gets writes the colon on the
	// line of the key, after a blank. Go-yaml writes the colon at the
	// start of the next line. The tokens of yamlscan put the line break
	// after the tag in the tag token. Go-yaml's lexer leaves it out of the
	// tag, so the test parses the tokens of yamlscan.
	src := "v: {!!str\n  ,}\n"

	var want struct{ V any }

	require.NoError(t, yaml.Unmarshal([]byte(src), &want))

	file, err := yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
	require.NoError(t, err)

	var got struct{ V bytesValue }

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
	assert.Equal(t, "{!!str \"\" : null}", strings.TrimSpace(got.V.s))

	var reread any

	require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
	assert.Equal(t, want.V, reread)
}

func TestUnmarshalerBytesFlowMergeKeyBlankLineBreak(t *testing.T) {
	t.Parallel()

	// A plain "<<" key of a flow mapping can end its line in a pair
	// without a colon. The text that an unmarshaler gets keeps the colon
	// on the next line, where it does not make the key a merge key. It
	// indents the colon to the column of the token after the key. The
	// tokens of yamlscan keep the blank before the line break in the text
	// of the "<<", and give the indent to the "}". Go-yaml's lexer gives
	// the indent to the "<<", so the test parses the tokens of yamlscan.
	src := "v: {&x << \n  }\n"

	var want any

	require.NoError(t, yaml.Unmarshal([]byte(src), &want))

	file, err := yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
	require.NoError(t, err)

	var got bytesValue

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
	assert.Equal(t, "v: {&x << \n  : null  }", strings.TrimSpace(got.s))

	var reread any

	require.NoError(t, up.Unmarshal([]byte(got.s), &reread))
	assert.Equal(t, want, reread)
}

func TestUnmarshalerBytesFlowMergeKeyLineComment(t *testing.T) {
	t.Parallel()

	// A plain "<<" key of a flow mapping can end its line with a line
	// comment in a pair without a colon. The text that an unmarshaler gets
	// keeps the comment on the line of the key and writes the colon on the
	// next line. The colon on that line does not make the key a merge key.
	// Go-yaml writes "<< :# c\n null# c", and there the "<<" reads as a
	// merge key of a null. Go-yaml refuses the text of a "<<" key without
	// an anchor, so the test reads the text with yamlscan and the parser
	// copy.
	src := "v: {<< # c\n  }\n"

	decode := func(text string) any {
		t.Helper()

		file, err := yamlparse.Parse(yamlscan.Tokenize(text), yamlparse.ParseComments)
		require.NoError(t, err)

		var v any

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &v))

		return v
	}

	file, err := yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
	require.NoError(t, err)

	var got bytesValue

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
	assert.Equal(t, "v: {<< # c\n  : null  }", strings.TrimSpace(got.s))
	assert.Equal(t, map[string]any{"v": map[string]any{"<<": nil}}, decode(src))
	assert.Equal(t, decode(src), decode(got.s))
}

func TestUnmarshalerBytesFlowKeyLineCommentOfProps(t *testing.T) {
	t.Parallel()

	// An implicit key of a flow mapping under an anchor or a tag can end
	// its line with a line comment in a pair without a colon. It can do so
	// also when the key spans lines. The anchor or the tag writes that
	// comment in the text of the key. The text that an unmarshaler gets
	// starts the next line with the colon at the column of the token after
	// the key. Go-yaml writes the colon at column 0, left of the block
	// node that holds the flow mapping.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchored key": {
			src:  "v: {&x a # c\n  }\n",
			want: "v: {&x a # c\n  : null  }",
		},
		"tagged key": {
			src:  "v: {!t a # c\n  }\n",
			want: "v: {!t a # c\n  : null  }",
		},
		"anchored key in a block sequence": {
			src:  "v:\n  - {&x a # c\n    }\n",
			want: "v:\n  - {&x a # c\n    : null    }",
		},
		"anchored key on two lines": {
			src:  "v: {&x a\n  b # c\n  }\n",
			want: "v: {&x \"a b\" # c\n  : null  }",
		},
		"tagged key on two lines": {
			src:  "v: {!t a\n  b # c\n  }\n",
			want: "v: {!t \"a b\" # c\n  : null  }",
		},
		"anchored quoted key on two lines": {
			src:  "v: {&x 'a\n  b' # c\n  }\n",
			want: "v: {&x 'a\n  b' # c\n  : null  }",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got bytesValue

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var want, reread any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))
			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)
		})
	}
}

func TestUnmarshalerBytesAnchoredFlowKeyLineComment(t *testing.T) {
	t.Parallel()

	// An anchored key of a flow mapping that holds only a tag can end its
	// line with a line comment in a pair without a colon. The text that an
	// unmarshaler gets writes a blank between the null value of the pair
	// and the comment. Go-yaml writes "null# c", which reads as a string.
	src := "v: {&x !!str # c\n  }\n"

	var want struct{ V any }

	require.NoError(t, yaml.Unmarshal([]byte(src), &want))

	file, err := yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
	require.NoError(t, err)

	var got struct{ V bytesValue }

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
	assert.Equal(t, "{&x !!str \"\" : null # c\n  }", strings.TrimSpace(got.V.s))

	var reread any

	require.NoError(t, up.Unmarshal([]byte(got.V.s), &reread))
	assert.Equal(t, want.V, reread)
}

func TestUnmarshalerBytesTagBeforeAnchorFlowKeyLineComment(t *testing.T) {
	t.Parallel()

	// A key of a flow mapping can hold a tag and then an anchor without
	// content, or only such an anchor. Such a key can end its line with a
	// line comment in a pair without a colon. The parser gives that
	// comment to the name of the anchor. The text that an unmarshaler gets
	// writes the colon and the null of the pair before the comment.
	// Go-yaml writes them after the comment, where they read as a part of
	// it, or at the start of the next line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag before the anchor": {
			src:  "v: {!!str &x # c\n  }\n",
			want: "v: {&x !!str \"\" : null # c\n  }",
		},
		"anchor alone": {
			src:  "v: {&x # c\n  }\n",
			want: "v: {&x null : null # c\n  }",
		},
		"sequence tag before the anchor": {
			src:  "v: {!!seq &x # c\n  }\n",
			want: "v: {&x !!seq [] : null # c\n  }",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got bytesValue

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var want, reread any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))
			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)
		})
	}
}

func TestUnmarshalerBytesCommentLineBeforeFlowMappingKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps a comment line before a key
	// of a flow mapping. The parser does not read such a line, and go-yaml
	// writes an empty line in its place.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"after the opening brace": {
			src:  "v: {\n  # d\n  k: 1}\n",
			want: "{\n  # d\n  k: 1}",
		},
		"after a comma": {
			src:  "v: {j: 2,\n  # d\n  k: 1}\n",
			want: "{j: 2,\n  # d\n  k: 1}",
		},
		"alias key": {
			src:  "b: &b z\nv: {j: 2,\n  # d\n  *b : 1}\n",
			want: "{j: 2,\n  # d\n  z: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesCommentLineBeforeFlowMappingEnd(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps a comment line before the
	// "}" of a flow mapping, and before a "," right before the "}". The
	// parser does not read such a line, and go-yaml writes an empty line
	// in its place.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"after a trailing comma": {
			src:  "v: {\n  k: 1,\n  # e\n  }\n",
			want: "{\n  k: 1\n  # e\n  }",
		},
		"after the last pair": {
			src:  "v: {\n  k: 1\n  # e\n  }\n",
			want: "{\n  k: 1\n  # e\n  }",
		},
		"before a trailing comma": {
			src:  "v: {k: 1\n  # e\n  ,}\n",
			want: "{k: 1\n  # e\n  }",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesCommentLineBeforeFlowMappingComma(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps a comment line before a ","
	// between two pairs of a flow mapping. The parser does not read such a
	// line, and go-yaml writes an empty line in its place.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"between two pairs": {
			src:  "v: {k: 1\n  # e\n  , j: 2}\n",
			want: "{k: 1\n  # e\n  , j: 2}",
		},
		"before each comma": {
			src:  "v: {k: 1\n  # e\n  , j: 2\n  # f\n  , i: 3}\n",
			want: "{k: 1\n  # e\n  , j: 2\n  # f\n  , i: 3}",
		},
		"alias value": {
			src:  "b: &b z\nv: {k: *b\n  # e\n  , j: 2}\n",
			want: "{k: z\n  # e\n  , j: 2}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalUndeclaredTagHandleInValueText(t *testing.T) {
	t.Parallel()

	const input = "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n"

	t.Run("a directive of the document", func(t *testing.T) {
		t.Parallel()

		var text map[string]textValue

		require.NoError(t, yaml.Unmarshal([]byte(input), &text))
		assert.Equal(t, map[string]textValue{"a": {s: "1"}}, text)

		var raw map[string]pointedJSONKey

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(input), &raw, yaml.UseJSONUnmarshaler()))
		assert.Equal(t, map[string]pointedJSONKey{"a": `j:"1"`}, raw)
	})

	// The decode of a node without the Directives option writes the text
	// of each value without the %TAG directive of the document. The parse
	// of that text takes the named handle.
	t.Run("a node without the directives", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte(input), 0)
		require.NoError(t, err)

		body := f.Docs[len(f.Docs)-1].Body

		var text map[string]textValue

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, &text))
		assert.Equal(t, map[string]textValue{"a": {s: "1"}}, text)

		var raw map[string]pointedJSONKey

		dec := yaml.NewDecoder(bytes.NewReader(nil), yaml.UseJSONUnmarshaler())
		require.NoError(t, dec.DecodeFromNode(body, &raw))
		assert.Equal(t, map[string]pointedJSONKey{"a": `j:"1"`}, raw)
	})

	t.Run("a handle that no directive declares", func(t *testing.T) {
		t.Parallel()

		var v any

		err := yaml.Unmarshal([]byte("a: !e!x 1\n"), &v)
		require.Error(t, err)
		assert.True(
			t,
			strings.HasPrefix(err.Error(), "[1:4] no %TAG directive declares the tag handle !e!"),
			err.Error(),
		)
	})
}

func TestUnmarshalerBytesAnchorNameCommentInOuterFlowAlias(t *testing.T) {
	t.Parallel()

	// The flow text of an alias inside the flow text of an outer alias
	// starts the line after the comment of the name of its anchor. It
	// starts that line at the column of the outer alias when that column
	// lies further right. The line then starts right of the block node that
	// holds the outer alias.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block sequence anchor": {
			src:  "x: &x # c\n  - 1\ny: &y\n- *x\nv:\n  - - - a: [*y]\n",
			want: "- - - a: [[ # c\n          [1]]]",
		},
		"flow mapping in a block sequence anchor": {
			src:  "x: &x # c\n  - 1\ny: &y\n- {k: *x}\nv:\n  - - - a: [*y]\n",
			want: "- - - a: [[{k: # c\n          [1]}]]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesEmptyKeyInFlowSequence(t *testing.T) {
	t.Parallel()

	// The copy of the parser reads an empty implicit key in a flow
	// sequence as null, which go-yaml refuses. The text of the value
	// writes "null" for that key and keeps the indent of a value on a
	// later line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"value on the line of the key": {
			src:  "v: [: 1]\n",
			want: "[{null: 1}]",
		},
		"value on a later line": {
			src:  "v: [:\n  1]\n",
			want: "[{null:\n  1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, []any{map[string]any{"null": uint64(1)}}, stock)
		})
	}
}

func TestUnmarshalerBytesTaggedMergeKey(t *testing.T) {
	t.Parallel()

	// The copy of the scanner reads a "<<" after a tag other than "!" or
	// "!!merge" as a string, and so does an alias key whose anchor holds a
	// plain "<<". Go-yaml reads "<<:" as a merge key there, and its lexer
	// reads the source that way too, so the test parses the tokens of
	// yamlscan. The text of the value writes that key in double quotes.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag": {
			src:  "v:\n  !!str <<: x\n",
			want: "!!str \"<<\": x",
		},
		"local tag": {
			src:  "v:\n  !t <<: x\n",
			want: "!t \"<<\": x",
		},
		"flow mapping": {
			src:  "v: {!!str <<: x}\n",
			want: "{!!str \"<<\": x}",
		},
		"alias key": {
			src:  "a: &a <<\nv:\n  *a : x\n",
			want: "\"<<\": x",
		},
		"alias key under a local tag": {
			src:  "a: &a <<\nv:\n  !t *a : x\n",
			want: "\"<<\" : x",
		},
		"alias key of a tagged alias": {
			src:  "a: &a <<\nb: &b !t *a\nv:\n  *b : x\n",
			want: "\"<<\": x",
		},
		"explicit alias key of a tagged alias": {
			src:  "a: &a <<\nb: &b !t *a\nv:\n  ? *b\n  : x\n",
			want: "? \"<<\"\n: x",
		},
		"alias key of a tagged alias in a flow mapping": {
			src:  "a: &a <<\nb: &b !t *a\nv: {*b : x}\n",
			want: "{\"<<\": x}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, map[string]any{"<<": "x"}, stock)
		})
	}
}

func TestUnmarshalerBytesQuotedExplicitKeyBeforeContinuedValue(t *testing.T) {
	t.Parallel()

	// Go-yaml counts the indent of a value from the column of a quoted key
	// right before its colon. So it refuses a quoted explicit key before a
	// block scalar and before a plain scalar on several lines. The text of
	// the value writes that key as an implicit key, without a str tag, and
	// with the comments after the `?` above it. Go-yaml's lexer refuses the
	// source too, so the test parses the tokens of yamlscan.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"double-quoted key": {
			src:  "v:\n  ? \"a\"\n  : |\n    x\n",
			want: "\"a\": |\n  x",
		},
		"single-quoted key": {
			src:  "v:\n  ? 'a'\n  : >\n    x\n",
			want: "'a': >\n  x",
		},
		"anchored key": {
			src:  "v:\n  ? &k \"a\"\n  : |\n    x\n",
			want: "\"a\": |\n  x",
		},
		"key on two lines": {
			src:  "v:\n  ? \"a\n    b\"\n  : |\n    x\n",
			want: "\"a b\": |\n  x",
		},
		"alias key": {
			src:  "m: &m \"a\"\nv:\n  ? *m\n  : |\n    x\n",
			want: "\"a\": |\n  x",
		},
		"str-tagged key": {
			src:  "v:\n  ? !!str \"a\"\n  : |\n    x\n",
			want: "\"a\": |\n  x",
		},
		"comment after the indicator": {
			src:  "v:\n  ? # c\n    \"a\"\n  : |\n    x\n",
			want: "# c\n\"a\": |\n  x",
		},
		"comment after the anchor": {
			src:  "v:\n  ? &k # c\n    \"a\"\n  : |\n    x\n",
			want: "# c\n\"a\": |\n  x",
		},
		"plain value on two lines": {
			src:  "v:\n  ? \"k\"\n  : x\n    y\n",
			want: "\"k\": x\n  y",
		},
		"double-quoted value on two lines": {
			src:  "v:\n  ? \"k\"\n  : \"x\n    y\"\n",
			want: "? \"k\"\n: \"x\n  y\"",
		},
		"binary tag without content before a plain value on two lines": {
			src:  "v:\n  ? !!binary\n  : x\n    y\n",
			want: "? !!binary \"\" #\n: x\n  y",
		},
		"str tag on an alias before a plain value on two lines": {
			src:  "x: &x 12\nv:\n  ? !!str *x\n  : x\n    y\n",
			want: "? !!str \"12\" #\n: x\n  y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var all map[string]any

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &all))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, all["v"], stock)
		})
	}
}

func TestUnmarshalerBytesPropsAboveFlowKey(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses a tag or an anchor of an implicit flow key on a line
	// above the node of the key. The text of the value writes those props
	// on the line of the node.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag": {
			src:  "v:\n  {!!str\n   a: x}\n",
			want: "{\n   !!str a: x}",
		},
		"anchor": {
			src:  "v:\n  {&a\n   a: x}\n",
			want: "{\n   &a a: x}",
		},
		"anchor above a tagged key": {
			src:  "v:\n  {&a\n   !!str a: x}\n",
			want: "{\n   &a !!str a: x}",
		},
		"second key": {
			src:  "v:\n  {b: x, !!str\n   a: x}\n",
			want: "{b: x,\n   !!str a: x}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock map[string]any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, "x", stock["a"])
		})
	}
}

func TestUnmarshalerBytesPropsKeyBeforeContinuedValue(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses an implicit key with props and content before a block
	// scalar and before a plain scalar on several lines. The text of the value
	// writes the key before such a value in one of these forms:
	//
	//   - An anchored key does not keep its anchor. It takes double quotes when
	//     it starts with a document marker, "...", or a byte order mark.
	//     Go-yaml ends the document at a "..." at the start of a line also
	//     without a blank after it.
	//   - The first key of a mapping below its tag, as in "!t\n  010: x\n   y",
	//     moves under a `?` when it is not a string. Go-yaml reads it as the
	//     string "010" right after the tag.
	//   - A tagged plain key moves under a `?`, with the verbatim form of a
	//     "!!" tag outside the secondary scalar tags. It takes double quotes
	//     when it opens a collection under a `?`, as "k:" does.
	//   - A quoted key under a str tag does not keep its props. A quoted key
	//     under another tag moves under a `?` with an empty comment after it.
	//   - A quoted explicit key with a comment before its colon keeps that
	//     comment and does not take an empty one. Its "!!" tag outside the
	//     secondary scalar tags still takes its verbatim form.
	//   - A key after the collection tag of its mapping starts the next line.
	//
	// A block scalar without text takes double quotes. Before it, the first key
	// below a tag still moves under a `?`, and a key that starts with a
	// document marker still takes double quotes.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag": {
			src:  "v:\n  !!str a: |\n    x\n",
			want: "? !!str a\n: |\n  x",
		},
		"str tag before an alias of a tagged alias of a block scalar": {
			src:  "s: &s |\n  z\nw: &w !t *s\nv:\n  !!str a: *w\n",
			want: "? !!str a\n: |\n   z",
		},
		"anchor and str tag": {
			src:  "v:\n  &b !!str a: |\n    x\n",
			want: "? &b !!str a\n: |\n  x",
		},
		"core tag outside the scalar tags": {
			src:  "v:\n  !!foo a: |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> a\n: |\n  x",
		},
		"anchor and core tag outside the scalar tags": {
			src:  "v:\n  &b !!foo a: |\n    x\n",
			want: "? &b !<tag:yaml.org,2002:foo> a\n: |\n  x",
		},
		"local tag before a key": {
			src:  "v:\n  !foo a: >\n    x\n  b: x\n",
			want: "? !foo a\n: >\n  x\nb: x",
		},
		"sequence entry": {
			src:  "v:\n  - !!str a: |\n      x\n",
			want: "- ? !!str a\n  : |\n    x",
		},
		"quoted key": {
			src:  "v:\n  &b !!str 'a': |\n    x\n",
			want: "'a': |\n  x",
		},
		"quoted key under a local tag": {
			src:  "v:\n  !foo 'a': |\n    x\n",
			want: "? !foo 'a' #\n: |\n  x",
		},
		"quoted key under an int tag": {
			src:  "v:\n  !!int '1': |\n    x\n",
			want: "? !!int '1' #\n: |\n  x",
		},
		"quoted explicit key under a local tag": {
			src:  "v:\n  ? !foo 'a'\n  : |\n    x\n",
			want: "? !foo 'a' #\n: |\n  x",
		},
		"quoted explicit key under a core tag outside the scalar tags": {
			src:  "v:\n  ? !!foo 'a'\n  : |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> 'a' #\n: |\n  x",
		},
		"commented quoted explicit key under a core tag outside the scalar tags": {
			src:  "v:\n  ? !!foo 'a' # c\n  : |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> 'a' # c\n: |\n  x",
		},
		"quoted explicit key under a core tag outside the scalar tags above a comment line": {
			src:  "v:\n  ? !!foo 'a'\n  # c\n  : |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> 'a'\n# c\n: |\n  x",
		},
		"commented alias key of a scalar under a core tag outside the scalar tags": {
			src:  "m: &m !!foo 'a'\nv:\n  ? *m # c\n  : |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> 'a' # c\n: |\n  x",
		},
		"map tag": {
			src:  "v:\n  !!map a: |\n    x\n",
			want: "!!map\n  a: |\n    x",
		},
		"anchored key after a map tag": {
			src:  "v:\n  - !!map &b a: |\n      x\n",
			want: "- !!map\n  a: |\n    x",
		},
		"merge key after a map tag": {
			src:  "v:\n  !!map <<: |\n    x\n",
			want: "!!map\n  \"<<\": |\n    x",
		},
		"local tag before a plain value on two lines": {
			src:  "v:\n  !t k: x\n    y\n",
			want: "? !t k\n: x\n  y",
		},
		"str tag before a plain value on two lines": {
			src:  "v:\n  !!str k: x\n    y\n",
			want: "? !!str k\n: x\n  y",
		},
		"str tag without content before a plain value on two lines": {
			src:  "v:\n  !!str : x\n    y\n  b: 1\n",
			want: "\"\": x\n  y\nb: 1",
		},
		"anchor before a plain value on two lines": {
			src:  "v:\n  &a k: x\n    y\n  b: 1\n",
			want: "k: x\n  y\nb: 1",
		},
		"anchor before a plain value below the key": {
			src:  "v:\n  &a k:\n    x\n    y\n",
			want: "k:\n  x\n  y",
		},
		"anchor and quoted key before a plain value on two lines": {
			src:  "v:\n  &a \"k\": x\n    y\n",
			want: "\"k\": x\n  y",
		},
		"anchor before an alias of a plain value on two lines": {
			src:  "w: &s x\n  y\nv:\n  &a k: *s\n",
			want: "k: x\n  y",
		},
		"anchor before a block scalar": {
			src:  "v:\n  &a k: |\n    x\n",
			want: "k: |\n  x",
		},
		"alias key of an anchored null before a plain value on two lines": {
			src:  "q: &q ~\nv:\n  *q : x\n    y\n",
			want: "~: x\n  y",
		},
		"anchored key that ends in a colon": {
			src:  "v:\n  &a k:: x\n    y\n",
			want: "k:: x\n  y",
		},
		"tagged key that ends in a colon before a plain value on two lines": {
			src:  "v:\n  !t k:: x\n    y\n",
			want: "? !t \"k:\" #\n: x\n  y",
		},
		"tagged key that ends in a colon before a block scalar": {
			src:  "v:\n  !t k:: |\n    x\n",
			want: "? !t \"k:\" #\n: |\n  x",
		},
		"str-tagged key that ends in a colon": {
			src:  "v:\n  !!str k:: x\n    y\n",
			want: "\"k:\": x\n  y",
		},
		"tagged dash key": {
			src:  "v:\n  !t -: x\n    y\n",
			want: "? !t \"-\" #\n: x\n  y",
		},
		"tagged question mark key": {
			src:  "v:\n  !t ?: x\n    y\n",
			want: "? !t \"?\" #\n: x\n  y",
		},
		"key without props before a plain value on two lines": {
			src:  "v:\n  k: x\n    y\n",
			want: "k: x\n  y",
		},
		"local tag before a double-quoted value on two lines": {
			src:  "v:\n  !t k: \"x\n    y\"\n",
			want: "!t k: \"x\n  y\"",
		},
		"local tag before a flow sequence on two lines": {
			src:  "v:\n  !t k: [x,\n    y]\n",
			want: "!t k: [x,\n  y]",
		},
		"anchored first key below a tag line before a value right of the key": {
			src:  "v: !t\n  &a 010: x\n       y\n",
			want: "!t\n  ? 010\n  : x\n       y",
		},
		"anchored first key below a tag line before a value left of the key": {
			src:  "v: !t\n  &a 010: x\n     y\n",
			want: "!t\n  ? 010\n  : x\n     y",
		},
		"anchored first key below a tag line before a block scalar": {
			src:  "v: !t\n  &a 010: |\n     y\n",
			want: "!t\n  ? 010\n  : |\n     y",
		},
		"block scalar without text after the tag of the mapping": {
			src:  "v: !t\n  010: |\n  b: 1\n",
			want: "!t\n  ? 010\n  : \"\"\n  b: 1",
		},
		"block scalar without text after an anchored key": {
			src:  "v: !t\n  &a 010: |+\n\n  b: 1\n",
			want: "!t\n  &a 010: \"\\n\"\n  b: 1",
		},
		"alias of a block scalar without text after the tag of the mapping": {
			src:  "r: &r |\nv: !t\n  010: *r\n  b: 1\n",
			want: "!t\n  ? 010\n  : \"\"\n  b: 1",
		},
		"block scalar without text after an alias of a start marker": {
			src:  "k: &k --- a\nv:\n  *k : |\n",
			want: "\"--- a\": \"\"",
		},
		"block scalar without text after a tagged key": {
			src:  "v:\n  !t a: |\n  b: 1\n",
			want: "!t a: \"\"\nb: 1",
		},
		"block scalar without text after a later key": {
			src:  "v: !t\n  b: 1\n  010: |\n",
			want: "!t\n  b: 1\n  010: \"\"",
		},
		"anchored first key below a map tag line": {
			src:  "v: !!map\n  &a 010: x\n     y\n",
			want: "!!map\n  010: x\n     y",
		},
		"first key below a tag line": {
			src:  "v: !t\n  010: x\n   y\n  b: 1\n",
			want: "!t\n  ? 010\n  : x\n   y\n  b: 1",
		},
		"first key below a tag line before a block scalar": {
			src:  "v: !t\n  ~: |\n    x\n",
			want: "!t\n  ? ~\n  : |\n    x",
		},
		"first key below a tag line before a plain value on one line": {
			src:  "v: !t\n  010: x\n  b: 1\n",
			want: "!t\n  ? 010\n  : x\n  b: 1",
		},
		"null first key below a tag line before a plain value on one line": {
			src:  "v: !t\n  ~: x\n",
			want: "!t\n  ? ~\n  : x",
		},
		"float first key below a tag line": {
			src:  "v: !t\n  1.50: x\n",
			want: "!t\n  ? 1.50\n  : x",
		},
		"boolean first key below a tag line": {
			src:  "v: !t\n  TRUE: x\n",
			want: "!t\n  ? TRUE\n  : x",
		},
		"first key below a secondary tag line outside the core schema": {
			src:  "v: !!foo\n  010: x\n",
			want: "!!foo\n  ? 010\n  : x",
		},
		"first key below a tag line before a quoted value on two lines": {
			src:  "v: !t\n  010: \"x\n   y\"\n",
			want: "!t\n  ? 010\n  : \"x\n   y\"",
		},
		"first key below a tag line before a flow sequence on two lines": {
			src:  "v: !t\n  010: [x,\n    y]\n",
			want: "!t\n  ? 010\n  : [x,\n    y]",
		},
		"first key below a tag line before a comment and a mapping": {
			src:  "v: !t\n  010: # c\n    a: 1\n    b: 2\n",
			want: "!t\n  ? 010\n  : # c\n    a: 1\n    b: 2",
		},
		"first key below a tag line before a sequence at the column of the key": {
			src:  "v: !t\n  010:\n  - 1\n  - 2\n  b: 1\n",
			want: "!t\n  ? 010\n  :\n  - 1\n  - 2\n  b: 1",
		},
		"first key below a tag line without a value": {
			src:  "v: !t\n  010:\n  b: 1\n",
			want: "!t\n  ? 010\n  : null\n  b: 1",
		},
		"first key below a tag line before another first key below a tag line": {
			src:  "v: !t\n  010: !u\n    020: x\n",
			want: "!t\n  ? 010\n  : !u\n    ? 020\n    : x",
		},
		"first key below a tag line before a value whose map tag moves": {
			src:  "v: !t\n  !!map 010:\n          !!map a: 1\n                b: 2\n        c: 3\n",
			want: "!t\n        ? 010\n        :\n          !!map\n                a: 1\n                b: 2\n        c: 3",
		},
		"first key after a map tag below a tag line before a plain value on one line": {
			src:  "v: !t\n  !!map 010: x\n",
			want: "!t\n  !!map 010: x",
		},
		"first key after a map tag below a tag line before a block scalar without text": {
			src:  "v: !t\n  !!map 010: |\n",
			want: "!t\n  !!map 010: \"\"",
		},
		"anchored first key below a tag line before a plain value on one line": {
			src:  "v: !t\n  &a 010: x\n",
			want: "!t\n  &a 010: x",
		},
		"alias of a number as the first key below a tag line": {
			src:  "n: &n 010\nv: !t\n  *n : x\n",
			want: "!t\n  ? 010\n  : x",
		},
		"string first key below a tag line before a plain value on one line": {
			src:  "v: !t\n  k: x\n",
			want: "!t\n  k: x",
		},
		"first key below a map tag line before a plain value on one line": {
			src:  "v: !!map\n  010: x\n",
			want: "!!map\n  010: x",
		},
		"later key below a tag line before a plain value on one line": {
			src:  "v: !t\n  b: 1\n  010: x\n",
			want: "!t\n  b: 1\n  010: x",
		},
		"later key below a pair with a bare tag before a mapping": {
			src:  "v:\n  a: !!str\n  010:\n    b: 1\n    c: 2\n",
			want: "a: \"\"\n010:\n  b: 1\n  c: 2",
		},
		"anchored first key without content below a tag line": {
			src:  "v: !t\n  &a : |\n    x\n",
			want: "!t\n  ? null\n  : |\n    x",
		},
		"string first key below a tag line": {
			src:  "v: !t\n  &a k: x\n   y\n",
			want: "!t\n  k: x\n   y",
		},
		"first key after a map tag below a tag line": {
			src:  "v: !t\n  !!map 010: x\n            y\n",
			want: "!t\n  ? 010\n  : x\n            y",
		},
		"alias of a mapping below a tag line": {
			src:  "r: &r !t\n  010: x\n   y\nv:\n  a: *r\n",
			want: "a: !t\n  ? 010\n  : x\n   y",
		},
		"anchored first key below a verbatim map tag line": {
			src:  "v: !<tag:yaml.org,2002:map>\n  &a 010: x\n     y\n",
			want: "!!map\n  010: x\n     y",
		},
		"anchored first key below a set tag line": {
			src:  "v: !!set\n  &a 010: x\n     y\n",
			want: "!!set\n  010: x\n     y",
		},
		"anchored first key below a merge tag line": {
			src:  "v: !!merge\n  &a 010: x\n     y\n",
			want: "!!merge\n  010: x\n     y",
		},
		"anchored second key below a tag line": {
			src:  "v: !t\n  b: 1\n  &a 010: x\n     y\n",
			want: "!t\n  b: 1\n  010: x\n     y",
		},
		"anchored first key below a tag, an anchor, and a comment": {
			src:  "v: !t &m # c\n  &a 010: x\n     y\n",
			want: "&m !t # c\n  ? 010\n  : x\n     y",
		},
		"alias key of an anchored null below a tag line": {
			src:  "q: &q ~\nv: !t\n  *q : x\n     y\n",
			want: "!t\n  ? ~\n  : x\n     y",
		},
		"anchored first key after a map tag below a tag line": {
			src:  "v: !t\n  !!map &a 010: x\n   y\n",
			want: "!t\n  ? 010\n  : x\n   y",
		},
		"alias key of an anchored null after a map tag below a tag line": {
			src:  "q: &q ~\nv: !t\n  !!map *q : x\n   y\n",
			want: "!t\n  ? ~\n  : x\n   y",
		},
		"anchored key below a pair with a bare tag before a block scalar": {
			src:  "v:\n  a: !!str\n  &a k: |\n    x\n",
			want: "a: \"\"\nk: |\n  x",
		},
		"anchored key below a pair with a bare tag before a plain value on two lines": {
			src:  "v:\n  a: !!str\n  &a k: x\n    y\n",
			want: "a: \"\"\nk: x\n  y",
		},
		"alias key of an anchored null below a pair with a bare tag": {
			src:  "q: &q ~\nv:\n  a: !!str\n  *q : |\n    x\n",
			want: "a: \"\"\n~: |\n  x",
		},
		"alias key of a tagged alias of an anchored null below a tag line before a plain value on two lines": {
			src:  "q: &q ~\nqq: &qq !t *q\nv: !t\n  *qq : x\n   y\n",
			want: "!t\n  ? ~\n  : x\n   y",
		},
		"alias key of a tagged alias of an anchored null below a tag line before a block scalar": {
			src:  "q: &q ~\nqq: &qq !t *q\nv: !t\n  *qq : |\n   x\n",
			want: "!t\n  ? ~\n  : |\n   x",
		},
		"alias key of an alias of an anchored null below a tag line of its anchor": {
			src:  "q: &q ~\nqq: &qq !t\n  *q\nv:\n  *qq : |\n   x\n",
			want: "~: |\n x",
		},
		"anchored key before a block scalar below the line of its str tag": {
			src:  "v:\n  &a k: !!str\n    |\n    x\n",
			want: "k:\n  !!str |\n  x",
		},
		"tagged key before a block scalar below the line of its str tag": {
			src:  "v:\n  !t k: !!str\n    |\n    x\n",
			want: "? !t k\n:\n  !!str |\n  x",
		},
		"anchored key that starts with a document end marker": {
			src:  "v:\n  k: 1\n  &a ... a: x\n    y\n",
			want: "k: 1\n\"... a\": x\n  y",
		},
		"anchored key that starts with a document start marker": {
			src:  "v:\n  &a --- a: x\n    y\n",
			want: "\"--- a\": x\n  y",
		},
		"anchored key that is a document start marker": {
			src:  "v:\n  &a --- : x\n    y\n",
			want: "\"---\" : x\n  y",
		},
		"anchored key that starts with three periods before a plain value right of the key": {
			src:  "v:\n  k: 1\n  &a ...b: x\n          y\n",
			want: "k: 1\n\"...b\": x\n        y",
		},
		"anchored key that starts with three periods before a block scalar": {
			src:  "v:\n  &a ...b: |\n    x\n",
			want: "\"...b\": |\n  x",
		},
		"anchored key that starts with a byte order mark": {
			src:  "v:\n  &a \ufeffk: x\n    y\n",
			want: "\"\\ufeffk\": x\n  y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var (
				stock any
				want  struct{ V any }
			)

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &want))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesDocumentMarkerKeyAfterMapTag(t *testing.T) {
	t.Parallel()

	// In the text of a whole document, the key after a "!!map" tag starts
	// the next line at column 0. A plain key that starts with "---" is a
	// document marker there, so the key takes double quotes.
	src := "!!map --- a: x\n   y\n"
	want := map[string]any{"--- a": "x y"}

	var got bytesValue

	require.NoError(t, yaml.Unmarshal([]byte(src), &got))
	assert.Equal(t, "!!map\n\"--- a\": x\n   y", strings.TrimSpace(got.s))

	var stock, reread any

	require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
	assert.Equal(t, want, stock)

	require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
	assert.Equal(t, want, reread)
}

func TestUnmarshalerBytesCoreTagOfExplicitKey(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses a "!!" tag outside the secondary scalar tags on a
	// scalar under a `?`, as in "? !!foo a\n: x". The text of the value
	// writes such a tag in its verbatim form, which go-yaml reads. A
	// "!!merge" tag keeps its "!!" form, because go-yaml reads its
	// verbatim form as a "<<" string key. Its "<<" key becomes an implicit
	// key, which go-yaml reads as a merge.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain key": {
			src:  "v:\n  ? !!foo a\n  : x\n",
			want: "? !<tag:yaml.org,2002:foo> a\n: x",
		},
		"quoted key": {
			src:  "v:\n  ? !!foo 'a'\n  : x\n",
			want: "? !<tag:yaml.org,2002:foo> 'a'\n: x",
		},
		"plain key before a block scalar": {
			src:  "v:\n  ? !!foo a\n  : |\n    x\n",
			want: "? !<tag:yaml.org,2002:foo> a\n: |\n  x",
		},
		"line comment of the key": {
			src:  "v:\n  ? !!foo a # c\n  : x\n",
			want: "? !<tag:yaml.org,2002:foo> a # c\n: x",
		},
		"anchored key": {
			src:  "v:\n  ? &k !!foo a\n  : x\n",
			want: "? &k !<tag:yaml.org,2002:foo> a\n: x",
		},
		"key without a colon": {
			src:  "v:\n  ? !!foo a\n",
			want: "? !<tag:yaml.org,2002:foo> a\n: null",
		},
		"merge tag": {
			src:  "v:\n  ? !!merge <<\n  : {a: 1}\n",
			want: "!!merge <<: {a: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.Parse(yamlscan.Tokenize(tc.src), yamlparse.ParseComments)
			require.NoError(t, err)

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var (
				stock any
				want  struct{ V any }
			)

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, &want))

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalTextOfCollectionTagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// The text of a node with a collection tag before an anchor writes the
	// anchor in the place of the tag and the tag in the place of the
	// anchor. In a block collection, the text leaves out a collection tag
	// over an anchor without a node, and "null" follows the anchor. The
	// anchor takes the column of a tag on its line. In a flow collection,
	// the text also leaves out a mapping tag over an anchor without a node.
	// An empty sequence writes "[]" after the tag, so a key without a colon
	// reads as that sequence and not as a null. The text reads as the
	// document reads the node. Upstream marks the rows whose text go-yaml
	// reads as the same value.
	tcs := map[string]struct {
		input    string
		want     string
		upstream bool
	}{
		"block mapping": {
			input:    "v:\n  k: !!map &x\n    a: b\n",
			want:     "k: &x !!map\n  a: b",
			upstream: true,
		},
		"block sequence in an item": {
			input:    "v:\n  - !!seq &x\n    - a\n",
			want:     "- &x !!seq\n  - a",
			upstream: true,
		},
		"flow mapping in a flow sequence": {
			input:    "v:\n  [!!map &x {a: b}]\n",
			want:     "[&x !!map {a: b}]",
			upstream: true,
		},
		"no node in a flow sequence": {
			input:    "v:\n  [!!map &x ]\n",
			want:     "[&x null ]",
			upstream: true,
		},
		"empty sequence in a flow mapping": {
			input:    "v:\n  {a: !!seq &x , b: c}\n",
			want:     "{a: &x !!seq [] , b: c}",
			upstream: true,
		},
		"empty sequence on a flow key without a colon": {
			// Go-yaml refuses a sequence key.
			input: "v:\n  {!!seq &x}\n",
			want:  "{&x !!seq []: null}",
		},
		"empty sequence on an explicit flow key": {
			// Go-yaml refuses a sequence key.
			input: "v:\n  {? !!seq &x : c}\n",
			want:  "{? &x !!seq [] : c}",
		},
		"no node before the next key": {
			input:    "v:\n  a: !!map &x\n  b: c\n",
			want:     "a: &x null\nb: c",
			upstream: true,
		},
		"no node below the tag": {
			input:    "v:\n  a: !!map\n    &x\n  b: c\n",
			want:     "a:\n  &x null\nb: c",
			upstream: true,
		},
		"no node on a key with blanks before the anchor": {
			input:    "v:\n  a:\n  !!map  &x : 1\n",
			want:     "a: null\n&x null : 1",
			upstream: true,
		},
		"no node at the end of the document": {
			input:    "v:\n  a: !!seq &x\n",
			want:     "a: &x null",
			upstream: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct {
				V any `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &want))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			if !tc.upstream {
				return
			}

			var upstream any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &upstream))
			assert.Equal(t, want.V, upstream)
		})
	}
}

func TestUnmarshalerBytesAliasOfEmptySequenceFlowKey(t *testing.T) {
	t.Parallel()

	// The parser reads a "!!seq" or "!!omap" tag without content on a flow
	// key as an empty sequence. An alias of an anchor after that tag writes
	// "[]" after the tag, so niceyaml and go-yaml read the text as the
	// document reads the alias.
	tcs := map[string]struct {
		src      string
		want     string
		comments bool
	}{
		"whole value": {
			src:  "a: {!!seq &x : 1}\nv: *x\n",
			want: "&x !!seq []",
		},
		"mapping value": {
			src:  "a: {!!seq &x : 1}\nv:\n  k: *x\n",
			want: "k: !!seq []",
		},
		"mapping value before an entry": {
			src:  "a: {!!seq &x : 1}\nv:\n  k: *x\n  b: 2\n",
			want: "k: !!seq []\nb: 2",
		},
		"sequence entries of an explicit key": {
			src:  "a: {? !!seq &x : 1}\nv:\n  - *x\n  - *x\n",
			want: "- !!seq []\n- !!seq []",
		},
		"key of a pair in a flow sequence": {
			src:  "a: [!!seq &x : 1]\nv:\n  k: *x\n",
			want: "k: !!seq []",
		},
		"ordered mapping tag": {
			src:  "a: {!!omap &x : 1}\nv:\n  k: *x\n",
			want: "k: !!omap []",
		},
		"verbatim tag": {
			src:  "a: {!<tag:yaml.org,2002:seq> &x : 1}\nv: *x\n",
			want: "&x !!seq []",
		},
		"verbatim tag under a custom prefix": {
			src:  customSecondaryHead + "a: {!<tag:yaml.org,2002:seq> &x : 1}\nv: *x\n",
			want: "&x !!seq []",
		},
		"alias under a local tag": {
			src:  "a: {!!seq &x : 1}\nv:\n  k: !t *x\n",
			want: "k: !!seq []",
		},
		"alias inside another anchor": {
			src:  "a: {!!seq &x : 1}\nb: &b\n  k: *x\nv: *b\n",
			want: "k: !!seq []",
		},
		"alias in a flow sequence": {
			src:  "a: {!!seq &x : 1}\nv: [*x]\n",
			want: "[!!seq []]",
		},
		"comments after the tag and the anchor": {
			comments: true,
			src:      "a: {!!seq # c\n  &x # d\n  : 1}\nv:\n  k: *x\n  b: 2\n",
			want:     "k: # c\n  !!seq [] # d\nb: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			got := unmarshalerTextAt(t, tc.src, "v", opts...)
			assert.Equal(t, tc.want, got)

			var doc struct {
				V any `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &doc))

			var reread, upstream any

			require.NoError(t, yaml.Unmarshal([]byte(got), &reread))
			assert.Equal(t, doc.V, reread)

			require.NoError(t, up.Unmarshal([]byte(got), &upstream))
			assert.Equal(t, doc.V, upstream)
		})
	}
}

func TestUnmarshalerBytesTextOfEmptySequenceFlowKey(t *testing.T) {
	t.Parallel()

	// A flow key of a type that decodes itself gets the text of the key
	// without its colon. The text writes "[]" after a "!!seq" tag without
	// content, so it reads as an empty sequence and not as a null.
	var got map[bytesValue]any

	require.NoError(t, yaml.Unmarshal([]byte("{!!seq &x : 1}\n"), &got))
	assert.Equal(t, map[bytesValue]any{{s: "&x !!seq []"}: uint64(1)}, got)

	var reread any

	require.NoError(t, yaml.Unmarshal([]byte("&x !!seq []"), &reread))
	assert.Equal(t, []any{}, reread)
}

func TestUnmarshalerBytesTagCommentAboveFlowKeyCommentToMap(t *testing.T) {
	t.Parallel()

	// An implicit flow key can have a tag that ends its line with a
	// comment, above an anchor or a node. With CommentToMap, the text of
	// such a key writes the tag and the key on one line. The comment
	// follows the colon with a blank before its "#". It follows the null of
	// a key without a colon, and the token after the key then keeps its
	// column. A "!!seq" or "!!omap" tag without content writes "[]" after
	// the tag. The text reads as the document reads the key. Upstream marks
	// the rows whose text go-yaml reads as the same value.
	tcs := map[string]struct {
		src      string
		want     string
		upstream bool
	}{
		"local tag": {
			src:      "v:\n  {!t # t\n  &x : c}\n",
			want:     "{  &x null: # t\n      c}",
			upstream: true,
		},
		"string tag": {
			src:      "v:\n  {!!str # t\n  &x : c}\n",
			want:     "{&x   !!str \"\": # t\n      c}",
			upstream: true,
		},
		"mapping tag after a pair": {
			src:      "v:\n  {a: b, !!map # t\n  &x : c}\n",
			want:     "{a: b,   &x null: # t\n      c}",
			upstream: true,
		},
		"set tag": {
			src:      "v:\n  {!!set # t\n  &x : c}\n",
			want:     "{  &x null: # t\n      c}",
			upstream: true,
		},
		"sequence tag": {
			src:  "v:\n  {!!seq # t\n  &x : c}\n",
			want: "{&x   !!seq []: # t\n      c}",
		},
		"ordered mapping tag": {
			src:  "v:\n  {!!omap # t\n  &x : c}\n",
			want: "{&x   !!omap []: # t\n      c}",
		},
		"local tag over a scalar": {
			src:      "v:\n  {!t # t\n  &x b: c}\n",
			want:     "{&x   !t b: # t\n       c}",
			upstream: true,
		},
		"string tag above a scalar": {
			src:      "v:\n  {!!str # c\n   a: x}\n",
			want:     "{!!str    a: # c\n     x}",
			upstream: true,
		},
		"sequence tag above an anchor without a colon": {
			src:  "v: {!!seq # t\n  &x}\n",
			want: "{&x   !!seq []: null # t\n    }",
		},
		"string tag above an anchor without a colon": {
			src:      "v: {!!str # t\n  &x, b: c}\n",
			want:     "{&x   !!str \"\": null # t\n    , b: c}",
			upstream: true,
		},
		"string tag above a scalar without a colon": {
			src:      "v: {!!str # t\n  a}\n",
			want:     "{!!str   a: null # t\n   }",
			upstream: true,
		},
		"string tag above a scalar above its colon": {
			src:      "v: {!!str # t\n  a\n  : c}\n",
			want:     "{!!str   a\n  :  # t\n   c}",
			upstream: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct {
				V bytesValue `yaml:"v"`
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var want struct {
				V any `yaml:"v"`
			}

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var reread any

			require.NoError(
				t,
				yaml.UnmarshalWithOptions([]byte(got.V.s), &reread, yaml.CommentToMap(yaml.CommentMap{})),
			)
			assert.Equal(t, want.V, reread)

			if !tc.upstream {
				return
			}

			var upstream any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &upstream))
			assert.Equal(t, want.V, upstream)
		})
	}
}

func TestUnmarshal_CommentLineInFlowCollectionCommentToMap(t *testing.T) {
	t.Parallel()

	// A comment line before a ",", a closing bracket, or a ":" in a flow
	// collection does not change the value that a decode with CommentToMap
	// reads.
	tcs := map[string]struct {
		src string
	}{
		"before a comma after an explicit key": {
			src: "v:\n  - [? a\n    # c\n    , ? b]\n",
		},
		"before a comma of a flow mapping": {
			src: "v: {a: 1\n  # c\n  , b: 2}\n",
		},
		"before the end of a flow sequence": {
			src: "v: [1\n  # c\n  ]\n",
		},
		"between an explicit key and its colon": {
			src: "v: {? a\n  # c\n  : 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want, got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, want, got)
		})
	}
}

func TestUnmarshal_PlainScalarTab(t *testing.T) {
	t.Parallel()

	// Go-yaml's Unmarshal drops each tab inside the text of a plain
	// scalar. The copy keeps those tabs, as YAML does, and the scalar
	// takes the type that its value gives it.
	tcs := map[string]struct {
		src   string
		want  any
		stock any
	}{
		"block mapping value": {
			src:   "k: a\tb\n",
			want:  map[string]any{"k": "a\tb"},
			stock: map[string]any{"k": "ab"},
		},
		"quote inside the scalar": {
			src:   "k: x\"t\tb\"\n",
			want:  map[string]any{"k": "x\"t\tb\""},
			stock: map[string]any{"k": "x\"tb\""},
		},
		"block mapping key": {
			src:   "a\tb: c\n",
			want:  map[string]any{"a\tb": "c"},
			stock: map[string]any{"ab": "c"},
		},
		"flow sequence": {
			src:   "[a\tb, c \td]\n",
			want:  []any{"a\tb", "c \td"},
			stock: []any{"ab", "c d"},
		},
		"folded lines": {
			src:   "k: a\tb\n  c\td\n",
			want:  map[string]any{"k": "a\tb c\td"},
			stock: map[string]any{"k": "ab cd"},
		},
		"directive before the document": {
			src:   "%YAML 1.2\n---\nk: a\tb\n",
			want:  map[string]any{"k": "a\tb"},
			stock: map[string]any{"k": "ab"},
		},
		"number": {
			src:   "k: 1\t2\n",
			want:  map[string]any{"k": "1\t2"},
			stock: map[string]any{"k": uint64(12)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)

			require.NoError(t, up.Unmarshal([]byte(tc.src), &stock))
			assert.Equal(t, tc.stock, stock)
		})
	}
}

func TestUnmarshal_AnchorNameTab(t *testing.T) {
	t.Parallel()

	// YAML ends the name of an anchor at a tab. Go-yaml reads the text
	// after the tab into the name. The copy ends the name at the tab.
	tcs := map[string]struct {
		src  string
		want any
		// The value of go-yaml's Unmarshal.
		stock any
		// The error of go-yaml's Unmarshal, when it refuses the input.
		stockErr string
	}{
		"plain scalar": {
			src:   "k: &a\tb c\n",
			want:  map[string]any{"k": "b c"},
			stock: map[string]any{"k": "c"},
		},
		"alias of a plain scalar": {
			src:      "k: &a\tb c\nj: *a\n",
			want:     map[string]any{"k": "b c", "j": "b c"},
			stockErr: `could not find alias "a"`,
		},
		"alias of a number": {
			src:      "k: &a\t1\nj: *a\n",
			want:     map[string]any{"k": uint64(1), "j": uint64(1)},
			stockErr: `could not find alias "a"`,
		},
		"space and a tab before a block mapping key": {
			src:      "&a \tk: v\nj: *a\n",
			want:     map[string]any{"k": "v", "j": "k"},
			stockErr: "tab character cannot use as a map key directly",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)

			err := up.Unmarshal([]byte(tc.src), &stock)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock)
		})
	}
}

func TestUnmarshalerBytesAnchorNameTab(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a space in place of each
	// tab after the name of an anchor. Go-yaml reads a tab after an anchor
	// name, and the text after the tab, into the name.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping key": {
			src:  "v:\n  &a\tk: c\n",
			want: "&a k: c",
		},
		"space and a tab before a block mapping key": {
			src:  "v:\n  &a \tk: c\n",
			want: "&a  k: c",
		},
		"tabs and a space before a block mapping key": {
			src:  "v:\n  &a\t\t k: c\n",
			want: "&a   k: c",
		},
		"block sequence entry": {
			src:  "v:\n- &a\tk: c\n",
			want: "- &a k: c",
		},
		"flow mapping key": {
			src:  "v: {&a\tk: c}\n",
			want: "{&a k: c}",
		},
		"quoted block mapping key": {
			src:  "v:\n  &a\t\"k\": c\n",
			want: "&a \"k\": c",
		},
		"block mapping value": {
			src:  "v:\n  k: &b\tc\n",
			want: "k: &b c",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesFlowKeyTab(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a space in place of each
	// tab before a key of a flow mapping. Go-yaml refuses a tab before a
	// plain key there.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"implicit key": {
			src:  "v: {\ta: 1}\n",
			want: "{ a: 1}",
		},
		"empty key": {
			src:  "v: {\t\n  : 1}\n",
			want: "{ null: 1}",
		},
		"explicit key": {
			src:  "v: {? \ta : 1}\n",
			want: "{?  a : 1}",
		},
		"explicit key without a colon in a flow sequence": {
			src:  "v: [? \ta]\n",
			want: "[{?  a: null}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesRootBlockScalar(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses a block scalar whose header and content both start in
	// the first column. So the text that an unmarshaler gets indents such
	// content by one space.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"header and content with the same indent": {
			src:  "  |\n  a\n  b\n",
			want: "|\n a\n b\n",
		},
		"tab before the header": {
			src:  "--- \t|\na\n",
			want: "\t|\n a\n",
		},
		"tag above the header": {
			src:  "!t\n|\na\n",
			want: "!t\n|\n a\n",
		},
		"tag on the line of the header": {
			src:  "!t |\na\n",
			want: "!t |\na\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.s)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshal_AliasNameTab(t *testing.T) {
	t.Parallel()

	// YAML ends the name of an alias at a tab. Go-yaml reads the text
	// after the tab into the name. The copy ends the name at the tab.
	tcs := map[string]struct {
		src  string
		want any
		// The error of Unmarshal, when it refuses the input.
		err string
		// The error of go-yaml's Unmarshal.
		stockErr string
	}{
		"plain scalar after the alias": {
			src:      "a: &a x\nk: *a\tb\n",
			err:      "value is not allowed in this context",
			stockErr: `could not find alias "ab"`,
		},
		"block mapping key": {
			src:      "a: &a x\n*a\t: c\n",
			want:     map[string]any{"a": "x", "x": "c"},
			stockErr: "non-map value is specified",
		},
		"two tabs before a colon": {
			src:      "a: &a x\n*a\t\t: c\n",
			want:     map[string]any{"a": "x", "x": "c"},
			stockErr: "non-map value is specified",
		},
		"nested block mapping key": {
			src:      "a: &a x\nv:\n  *a\t: c\n",
			want:     map[string]any{"a": "x", "v": map[string]any{"x": "c"}},
			stockErr: "value is not allowed in this context",
		},
		"flow mapping key": {
			src:      "a: &a x\nv: {*a\t: c}\n",
			want:     map[string]any{"a": "x", "v": map[string]any{"x": "c"}},
			stockErr: "could not find flow map content",
		},
		"flow sequence pair": {
			src:      "a: &a x\nv: [*a\t: c]\n",
			want:     map[string]any{"a": "x", "v": []any{map[string]any{"x": "c"}}},
			stockErr: "',' or ']' must be specified",
		},
		"space and a tab before a colon": {
			src:      "a: &a x\n*a \t: c\n",
			want:     map[string]any{"a": "x", "x": "c"},
			stockErr: "tab character cannot use as a map key directly",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}

			require.ErrorContains(t, up.Unmarshal([]byte(tc.src), &stock), tc.stockErr)
		})
	}
}

func TestUnmarshal_TagTab(t *testing.T) {
	t.Parallel()

	// YAML ends a tag at a tab. Go-yaml reads the tab, and the text after
	// it, into the tag. The copy ends the tag at the tab.
	tcs := map[string]struct {
		src  string
		want any
		// The error of Unmarshal, when it refuses the input.
		err string
		// The value of go-yaml's Unmarshal.
		stock any
		// The error of go-yaml's Unmarshal, when it refuses the input.
		stockErr string
	}{
		"block mapping key under a map tag": {
			src:   "v:\n  !!map\tk: c\n",
			want:  map[string]any{"v": map[string]any{"k": "c"}},
			stock: map[string]any{"v": "c"},
		},
		"block mapping key under a string tag": {
			src:   "v:\n  !!str\tk: c\n",
			want:  map[string]any{"v": map[string]any{"k": "c"}},
			stock: map[string]any{"v": "c"},
		},
		"block mapping key under a custom tag": {
			src:   "!t\tk: c\n",
			want:  map[string]any{"k": "c"},
			stock: "c",
		},
		"two tabs before a block mapping key": {
			src:   "!!str\t\ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
			stock: "1",
		},
		"space and a tab before a block mapping key": {
			src:      "!t \tk: c\n",
			want:     map[string]any{"k": "c"},
			stockErr: "tab character cannot use as a map key directly",
		},
		"block mapping value": {
			src:   "k: !!str\tc\n",
			want:  map[string]any{"k": "c"},
			stock: map[string]any{"k": nil},
		},
		"comment": {
			src:   "k: !!str\t# c\n",
			want:  map[string]any{"k": ""},
			stock: map[string]any{"k": "c"},
		},
		"end of the line": {
			src:   "k: !!str\t\nj: 1\n",
			want:  map[string]any{"k": "", "j": uint64(1)},
			stock: map[string]any{"k": map[string]any{"j": uint64(1)}},
		},
		"flow sequence entry": {
			src:      "[!!str\tc]\n",
			want:     []any{"c"},
			stockErr: "sequence end token ']' not found",
		},
		"block scalar": {
			src:   "!t\t|\n  x\n",
			want:  "x\n",
			stock: "x",
		},
		// YAML puts a line break between a tag and the first "-" of its
		// sequence.
		"space and a tab before a sequence entry": {
			src:      "!t \t- a\n",
			err:      "sequence entries are not allowed after tag on the same line",
			stockErr: "tab character cannot use as a sequence delimiter",
		},
		"tab before a sequence entry": {
			src: "k: !t\t- a\n",
			err: "sequence entries are not allowed after tag on the same line",
			// Go-yaml reads the tag "!t\t-" on the scalar "a".
			stock: map[string]any{"k": "a"},
		},
		"space and a tab before a sequence entry in a flow sequence": {
			src:      "[!t \t- a]\n",
			err:      "sequence entries are not allowed after tag on the same line",
			stockErr: "tab character cannot use as a sequence delimiter",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}

			err = up.Unmarshal([]byte(tc.src), &stock)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock)
		})
	}
}

func TestUnmarshalerBytesTagTab(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a space in place of each
	// tab after a tag. Go-yaml reads a tab after a tag, and the text after
	// the tab, into the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping key": {
			src:  "v:\n  !!map\tk: c\n",
			want: "!!map k: c",
		},
		"space and a tab before a block mapping key": {
			src:  "v:\n  !t \tk: c\n",
			want: "!t  k: c",
		},
		"tabs and a space before a block mapping key": {
			src:  "v:\n  !!map\t\t k: c\n",
			want: "!!map   k: c",
		},
		"block mapping value": {
			src:  "v:\n  k: !!str\tc\n",
			want: "k: !!str c",
		},
		"flow sequence entry": {
			src:  "v: [!!str\tc]\n",
			want: "[!!str c]",
		},
		"flow mapping key": {
			src:  "v: {!!str\tk: c}\n",
			want: "{!!str k: c}",
		},
		"two tabs before an anchor of a bare block key": {
			src:  "v:\n  ? !t\t\t&x\n  : 1\n",
			want: "? &x null\n: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshal_BlankTabColumn(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer moves through a tab before a token without counting
	// a column for it, and go-yaml reads an explicit key after such a tab.
	// The copy refuses that key, as the scanner of internal/yamlscan does.
	tcs := map[string]struct {
		src string
		// The error of Unmarshal.
		err string
		// The value of go-yaml's Unmarshal.
		stock any
	}{
		"explicit keys after a tab after a colon": {
			src: "v:\n  ? x\n  :\t? a\n    ? b\n",
			err: "[3:5] tab character cannot use as a map key directly",
			stock: map[string]any{"v": map[string]any{
				"x": map[string]any{"a ? b": nil},
			}},
		},
		"explicit key left of a key after a tab": {
			src: "v:\n  ? x\n  :\t? a\n   ? b\n",
			err: "[3:5] tab character cannot use as a map key directly",
			stock: map[string]any{"v": map[string]any{
				"x": map[string]any{"a": nil, "b": nil},
			}},
		},
		"explicit key after a tab after a dash": {
			src:   "v:\n  -\t? a\n    : b\n",
			err:   "[2:5] tab character cannot use as a map key directly",
			stock: map[string]any{"v": []any{map[string]any{"a": "b"}}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			require.NoError(t, up.Unmarshal([]byte(tc.src), &stock))
			assert.Equal(t, tc.stock, stock)

			require.ErrorContains(t, yaml.Unmarshal([]byte(tc.src), &got), tc.err)
		})
	}
}

func TestUnmarshal_BlankInput(t *testing.T) {
	t.Parallel()

	// The scanner of internal/yamlscan gives a text of blanks and line
	// breaks alone one placeholder token, and the parser copy drops it. So
	// the copy reads such a text as null, as go-yaml does.
	tcs := map[string]string{
		"empty":                   "",
		"line break":              "\n",
		"spaces and a line break": "  \n",
		"tab and a line break":    "\t\n",
		"CRLF":                    "\r\n",
		"blank lines":             "\n \n\t\n",
	}

	for name, src := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var stock any

			require.NoError(t, up.Unmarshal([]byte(src), &stock))
			assert.Nil(t, stock)

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(src), &got))
			assert.Nil(t, got)

			var m map[string]int

			require.NoError(t, yaml.Unmarshal([]byte(src), &m))
			assert.Nil(t, m)

			var s struct{ A int }

			require.NoError(t, yaml.Unmarshal([]byte(src), &s))
			assert.Zero(t, s)
		})
	}
}

func TestUnmarshal_TabBlankLineAboveFirstNode(t *testing.T) {
	t.Parallel()

	// The scanner of internal/yamlscan gives the blank lines above the
	// first text of the input to the first token, and such a line can hold
	// a tab. The parser copy reads the tokens that tokens.ForParser
	// prepares, where each such line keeps only its line break. So the
	// snippet of an error after the line numbers each line as go-yaml
	// does, and the text that an unmarshaler gets starts at the first
	// node.
	tcs := map[string]struct {
		src string
		// The error of a decode into a map, or "" when the decode reads
		// the text.
		err string
		// The text that an unmarshaler of the whole document gets.
		text string
	}{
		"sequence": {
			src:  "\t\n- 1\n",
			err:  "[2:1] sequence was used where mapping is expected\n>  2 | - 1\n       ^\n",
			text: "- 1",
		},
		"flow sequence": {
			src:  "\t\n[1]\n",
			err:  "[2:1] sequence was used where mapping is expected\n>  2 | [1]\n       ^\n",
			text: "[1]",
		},
		"mapping": {
			src:  "\t\na: 1\n",
			text: "a: 1",
		},
		"spaces around a tab": {
			src:  " \t \nb: 2\n",
			text: "b: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var m map[string]any

			err := yaml.Unmarshal([]byte(tc.src), &m)
			stockErr := up.Unmarshal([]byte(tc.src), &m)

			if tc.err == "" {
				require.NoError(t, err)
				require.NoError(t, stockErr)
			} else {
				require.EqualError(t, err, tc.err)
				require.EqualError(t, stockErr, tc.err)
			}

			var got bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.text, got.s)
		})
	}
}

func TestUnmarshal_ImplicitNullAtInputEnd(t *testing.T) {
	t.Parallel()

	// The parser copy appends an implicit null after the last token of an
	// input that ends with an empty value. The token before the null keeps
	// the blanks and the line breaks that end the input, and the decoder
	// drops them from it. So the text that an unmarshaler gets ends with
	// the null, as in go-yaml.
	tcs := map[string]struct {
		src string
		// The text that an unmarshaler of the whole document gets.
		text string
		// The text that go-yaml hands that unmarshaler, when it differs
		// from text.
		stock string
		// The text that an unmarshaler of the field v gets, or "" when the
		// input has no such field.
		field string
	}{
		"mapping value": {
			src:  "a:\n",
			text: "a: null",
		},
		"mapping value and a blank line": {
			src:  "a:\n  \n",
			text: "a: null",
		},
		"sequence entry after a blank": {
			src:  "- \n",
			text: "- null",
		},
		"sequence entry": {
			src:  "-\n",
			text: "- null",
		},
		"nested mapping value": {
			src:   "v:\n  a:\n",
			text:  "v:\n  a: null",
			field: "a: null",
		},
		"explicit key": {
			src:   "v:\n  ? a\n",
			text:  "v:\n  ? a\n  : null",
			stock: "v:?: null",
			field: "? a\n: null",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock bytesValue

			wantStock := tc.stock
			if wantStock == "" {
				wantStock = tc.text
			}

			require.NoError(t, up.Unmarshal([]byte(tc.src), &stock))
			assert.Equal(t, wantStock, stock.s)

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.text, got.s)

			if tc.field == "" {
				return
			}

			var v struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &v))
			assert.Equal(t, tc.field, v.V.s)
		})
	}
}

func TestUnmarshal_ImplicitNullAtInputEndInErrorSnippet(t *testing.T) {
	t.Parallel()

	// The snippet of an error at a node that ends the input shows the
	// implicit null on the line of the node, as go-yaml shows it.
	src := "- \n"
	want := "[1:1] sequence was used where mapping is expected\n>  1 | - null\n       ^\n"

	var got, stock struct{ V int }

	require.EqualError(t, up.Unmarshal([]byte(src), &stock), want)
	require.EqualError(t, yaml.Unmarshal([]byte(src), &got), want)
}

func TestCommentToMapLineCommentOfAnchorAboveNode(t *testing.T) {
	t.Parallel()

	// The parser copy gives the comment after an anchor whose node starts
	// on a later line to the anchor, when the node prints on the line of
	// the anchor. The comment map files it as a line comment at the path
	// of the node, joined with the line comments of the node. It files the
	// comment lines above the anchor as a head comment. A tag before the
	// anchor does not change that. Go-yaml's decoder does not read the
	// comment of the name of an anchor, so it leaves the comment out.
	tcs := map[string]struct {
		src  string
		want yaml.CommentMap
	}{
		"scalar value": {
			src:  "a: &x # l\n  1\n",
			want: yaml.CommentMap{"$.a": {yaml.LineComment(" l")}},
		},
		"scalar of a sequence item": {
			src:  "- &x # l\n  1\n",
			want: yaml.CommentMap{"$[0]": {yaml.LineComment(" l")}},
		},
		"comment line above the anchor": {
			src: "a:\n  # h\n  &x # l\n  1\n",
			want: yaml.CommentMap{
				"$.a": {yaml.HeadComment(" h"), yaml.LineComment(" l")},
			},
		},
		"line comment of the scalar": {
			src:  "a: &x # l\n  1 # m\n",
			want: yaml.CommentMap{"$.a": {{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition}}},
		},
		"line comment of a tag below the anchor": {
			src:  "a: &x # l\n  !!str # m\n  1\n",
			want: yaml.CommentMap{"$.a": {{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition}}},
		},
		"comment lines above the anchor and a line comment of the scalar": {
			src: "a:\n  # h\n  # i\n  &x # l\n  1 # m\n",
			want: yaml.CommentMap{
				"$.a": {
					yaml.HeadComment(" h", " i"),
					{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition},
				},
			},
		},
		"line comment of a flow mapping": {
			src:  "a: &x # l\n  {b: 1} # m\n",
			want: yaml.CommentMap{"$.a": {{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition}}},
		},
		"line comment of a flow sequence": {
			src: "a: &x # l\n  [1] # m\n",
			want: yaml.CommentMap{
				"$.a":    {yaml.LineComment(" l")},
				"$.a[0]": {yaml.HeadComment(" m")},
			},
		},
		"anchor after a tag": {
			src:  "a: !t &x # l\n  1\n",
			want: yaml.CommentMap{"$.a": {yaml.LineComment(" l")}},
		},
		"anchor after a core tag": {
			src:  "a: !!str &x # l\n  1\n",
			want: yaml.CommentMap{"$.a": {yaml.LineComment(" l")}},
		},
		"anchor after a collection tag": {
			src:  "a: !!map &x # l\n  {b: 1} # m\n",
			want: yaml.CommentMap{"$.a": {{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition}}},
		},
		"anchor below a tag": {
			src:  "a: !t\n  &x # l\n  1 # m\n",
			want: yaml.CommentMap{"$.a": {{Texts: []string{" l", " m"}, Position: yaml.CommentLinePosition}}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yaml.CommentMap{}

			var v any

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &v, yaml.CommentToMap(got)))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesLineCommentOfAnchorAboveNode(t *testing.T) {
	t.Parallel()

	// The text that the decoder hands an unmarshaler keeps the comment
	// after an anchor whose node starts on a later line. It keeps the
	// comment after the name of the anchor, where it stands in the
	// document. The parser copy gives that comment to the anchor in place
	// of its name when the node prints on the line of the anchor. The text
	// of an alias of the anchor keeps the comment too.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"scalar value": {
			src:  "v:\n  a: &x # l\n    1\n",
			want: "a: &x # l\n  1",
		},
		"comment line above the anchor": {
			src:  "v:\n  a:\n    # h\n    &x # l\n    1\n",
			want: "a:\n  # h\n  &x # l\n  1",
		},
		"literal scalar": {
			src:  "v:\n  a: &x # l\n    |\n    x\n",
			want: "a: &x # l\n  |\n  x",
		},
		"alias of the anchor": {
			src:  "x: &x # l\n  1\nv:\n  a: *x\n",
			want: "a: # l\n  1",
		},
		"alias of the anchor in a flow sequence": {
			src:  "x: &x # l\n  1\nv: [*x]\n",
			want: "[ # l\n    1]",
		},
		"alias of the anchor of a literal scalar": {
			src:  "x: &x # l\n  |\n  t\nv:\n  a: *x\n",
			want: "a: # l\n  |\n  t",
		},
		"alias of the anchor of a flow mapping in a flow sequence": {
			src:  "x: &x # l\n  {b: 1}\nv: [*x]\n",
			want: "[ # l\n    {b: 1}]",
		},
		"anchor after a tag": {
			src:  "v:\n  a: !t &x # l\n    1\n",
			want: "a: &x # l\n  !t 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalByteOrderMarkInKey(t *testing.T) {
	t.Parallel()

	// The decoder keeps a byte order mark at the start of the text, as
	// go-yaml does, so the mark starts the first key.
	src := []byte("\ufeffa: 1\n")
	want := map[string]any{"\ufeffa": uint64(1)}

	var stock any

	require.NoError(t, up.Unmarshal(src, &stock))
	assert.Equal(t, want, stock)

	var got any

	require.NoError(t, yaml.Unmarshal(src, &got))
	assert.Equal(t, want, got)
}

func TestUnmarshalReadsAsParserCopy(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		src string
		// The value of Unmarshal into an any.
		want any
		// The value of go-yaml's Unmarshal into an any.
		stock any
	}{
		// Go-yaml reads the explicit key as the string "<<".
		"merge under an explicit key": {
			src:   "? <<\n: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
			stock: map[string]any{"<<": map[string]any{"a": uint64(1)}},
		},
		// Go-yaml refuses the pair, so its value is nil.
		"pair after a quoted key without a blank before its value": {
			src:  "[ \"a\":b ]\n",
			want: []any{map[string]any{"a": "b"}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var stock any

			_ = up.Unmarshal([]byte(tc.src), &stock) //nolint:errcheck // Only the value matters.
			assert.Equal(t, tc.stock, stock)

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	// The copy refuses each of these texts, as YAML does. Go-yaml reads
	// them.
	refused := map[string]struct {
		src string
		err string
	}{
		"plain dash before a flow indicator": {
			src: "[-]\n",
			err: `[1:2] a plain scalar cannot start with a "-" before a flow indicator`,
		},
		"comment right after a double-quoted scalar": {
			src: "a: \"x\"#c\n",
			err: "[1:7] a comment must follow white space",
		},
	}

	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var stock any

			require.NoError(t, up.Unmarshal([]byte(tc.src), &stock))

			var got any

			require.ErrorContains(t, yaml.Unmarshal([]byte(tc.src), &got), tc.err)
		})
	}
}

func TestUnmarshalScannerFaultAtTokenStart(t *testing.T) {
	t.Parallel()

	// The error of a fault inside a quoted scalar or a tag names the start
	// of that token. It does not name the rune of the fault.
	tcs := map[string]struct {
		src string
		err string
	}{
		"escape in a double-quoted scalar": {
			src: "a: 1\nb: \"abc\\.def\"\n",
			err: "[2:4] found unknown escape character '.'",
		},
		"character of a tag": {
			src: "a: 1\nb: !a{b c\n",
			err: "[2:4] found invalid tag character '{'",
		},
		"comma in a tag": {
			src: "a: 1\nb: !a,b c\n",
			err: `[2:4] found invalid tag "!a,b"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			require.ErrorContains(t, err, tc.err)
			assert.Equal(t, "2:4", errorAt(t, err))
		})
	}
}

func TestUnmarshalErrorSnippetEmptyLastLine(t *testing.T) {
	t.Parallel()

	// The snippet of a syntax error shows the empty line after the line
	// break that ends the input. Go-yaml's snippet ends at the last line
	// of text.
	src := []byte("- item1\n&node\n- item2\n")

	var got any

	require.EqualError(t, yaml.Unmarshal(src, &got),
		"[2:1] value is not allowed in this context\n"+
			"   1 | - item1\n"+
			">  2 | &node\n"+
			"       ^\n"+
			"   3 | - item2\n"+
			"   4 | ")

	var stock any

	require.EqualError(t, up.Unmarshal(src, &stock),
		"[2:1] value is not allowed in this context\n"+
			"   1 | - item1\n"+
			">  2 | &node\n"+
			"       ^\n"+
			"   3 | - item2")
}

func TestUnmarshalerBytesEndsAtLastNode(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets ends where the last node ends,
	// without the blanks and the line breaks that end the input. The
	// content of a block scalar and a comment keep them.
	tcs := map[string]struct {
		src string
		// The text that an unmarshaler of the field v gets.
		field string
		// The text that an unmarshaler of the whole document gets.
		root string
		// Decode with CommentToMap, so the text holds comments.
		comments bool
	}{
		"plain scalar before blanks and an empty line": {
			src:   "v: abc  \n\n",
			field: "abc",
			root:  "v: abc",
		},
		"flow sequence before a line of blanks": {
			src:   "v: [1]  \n  \n",
			field: "[1]",
			root:  "v: [1]",
		},
		"block scalar that keeps its line breaks": {
			src:   "v: |+\n  a\n\n",
			field: "|+\n  a\n\n",
			root:  "v: |+\n  a\n\n",
		},
		"line comment before an empty line": {
			src:      "v: 1 # c\n\n",
			field:    "1 # c\n\n",
			root:     "v: 1 # c\n\n",
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			var field struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &field, opts...))
			assert.Equal(t, tc.field, field.V.s)

			var root bytesValue

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &root, opts...))
			assert.Equal(t, tc.root, root.s)
		})
	}
}

func TestUnmarshalIntegerTagIntoEachIntegerType(t *testing.T) {
	t.Parallel()

	var v struct {
		I    int
		I8   int8
		I16  int16
		I32  int32
		I64  int64
		U    uint
		U8   uint8
		U16  uint16
		U32  uint32
		U64  uint64
		Uptr uintptr
	}

	src := "i: !!int 1\ni8: !!int 2\ni16: !!int 3\ni32: !!int 4\ni64: !!int 5\n" +
		"u: !!int 6\nu8: !!int 7\nu16: !!int 8\nu32: !!int 9\nu64: !!int 10\nuptr: !!int 11\n"
	require.NoError(t, yaml.Unmarshal([]byte(src), &v))

	got := reflect.ValueOf(v)
	for i := range got.NumField() {
		f := got.Field(i)

		var n uint64

		if f.CanInt() {
			n = uint64(f.Int()) //nolint:gosec // The values are small and positive.
		} else {
			n = f.Uint()
		}

		assert.Equal(t, uint64(i+1), n, got.Type().Field(i).Name)
	}
}

func TestResolveAliasUnmarshalerBytesOtherParseEnd(t *testing.T) {
	t.Parallel()

	// The resolver binds the alias to an anchor of another parse that ends
	// with spaces and blank lines. The text that an unmarshaler gets holds
	// the value of that anchor without them, so the next entry follows on
	// the next line.
	tcs := map[string]struct {
		ref  string
		doc  string
		want string
	}{
		"plain scalar in a block mapping": {
			ref:  "r: &r x  \n\n",
			doc:  "m:\n  a: *r\n  b: 1\n",
			want: "a: x\nb: 1",
		},
		"block mapping in a block mapping": {
			ref:  "r: &r\n  k: 1\n  j: 2\n\n\n",
			doc:  "m:\n  a: *r\n  b: 1\n",
			want: "a:\n  k: 1\n  j: 2\nb: 1",
		},
		"flow mapping in a block mapping": {
			ref:  "r: &r {k: 1, j: 2}  \n\n",
			doc:  "m:\n  a: *r\n  b: 1\n",
			want: "a: {k: 1, j: 2}\nb: 1",
		},
		"plain scalar in a flow mapping": {
			ref:  "r: &r x  \n\n",
			doc:  "m: {a: *r}\n",
			want: "{a: x}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ref := parseBody(t, tc.ref)
			refMapping, ok := ref.(*ast.MappingNode)
			require.True(t, ok)

			anchor, ok := refMapping.Values[0].Value.(*ast.AnchorNode)
			require.True(t, ok)

			resolve := yaml.ResolveAlias(func(*ast.AliasNode) (ast.Node, bool) { return anchor.Value, true })

			var v struct{ M bytesValue }

			require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), resolve).DecodeFromNode(parseBody(t, tc.doc), &v))
			assert.Equal(t, tc.want, v.M.s)
		})
	}
}

func TestUnmarshalerBytesAliasInFlowEmptyTag(t *testing.T) {
	t.Parallel()

	// An alias inside a flow collection or in a key writes its anchor in
	// flow style. There, an empty node under a tag that reads it as null
	// becomes "null" without the tag, also below an anchor. A flow
	// collection refuses "!!map null" and reads "!t null" as a string.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"mapping tag": {
			src:  "m: &m\n  k: !!map\n  j: 1\nv: [*m]\n",
			want: "[{k: null, j: 1}]",
		},
		"set tag": {
			src:  "m: &m\n  k: !!set\nv: [*m]\n",
			want: "[{k: null}]",
		},
		"local tag": {
			src:  "m: &m\n  k: !t\nv: [*m]\n",
			want: "[{k: null}]",
		},
		"mapping tag below an anchor": {
			src:  "m: &m\n  k: &a !!map\nv: [*m]\n",
			want: "[{k: &a null}]",
		},
		"mapping tag in an alias key": {
			src:  "m: &m\n  k: !!map\nv:\n  *m : 1\n",
			want: "{k: null}: 1",
		},
		"local tag below an anchor in an alias key": {
			src:  "m: &m\n  k: &a !t\nv:\n  *m : 1\n",
			want: "{k: &a null}: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAliasInFlowComments(t *testing.T) {
	t.Parallel()

	// An alias inside a flow collection writes its anchor in flow style
	// without the comments that the nodes of the anchor hold. The text
	// keeps the line comments of a tag and of the name of an anchor. Below
	// an empty node under a local tag, it keeps the anchor and the line
	// comment of the tag, with the comments in the order of the document.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"line comment of a tag": {
			src:  "m: &m !!map # t\n  k: 1 # c\nv: [*m]\n",
			want: "[!!map # t\n    {k: 1}]",
		},
		"line comment of the name of an anchor": {
			src:  "m: &m # a\n  k: 1 # c\nv: [*m]\n",
			want: "[ # a\n    {k: 1}]",
		},
		"line comments of a local tag and an anchor below it": {
			src:  "m: &m\n  k: !t # t\n    &a # a\n  j: 1\nv: [*m]\n",
			want: "[{k: &a # t # a\n    null, j: 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalFlowCollectionTaggedNull(t *testing.T) {
	t.Parallel()

	// A flow collection refuses a written null under a mapping or a set
	// tag. It reads a written null under a local tag as a string.
	for _, src := range []string{"[!!map null]\n", "[!!set null]\n", "{a: !!map null}\n"} {
		var got any

		require.Error(t, yaml.Unmarshal([]byte(src), &got), src)
	}

	var got any

	require.NoError(t, yaml.Unmarshal([]byte("[!t null]\n"), &got))
	assert.Equal(t, []any{"null"}, got)
}

func TestUnmarshalAnchorOnItsOwnAliasPointerToCollection(t *testing.T) {
	t.Parallel()

	// Under a "!!str" tag, a pointer to a map, a slice, or an array reads
	// the alias inside its own anchor as null, as a pointer to a struct
	// does.
	const src = "a: &x !!str *x\nb: *x\n"

	tcs := map[string]struct {
		target func() any
		want   any
	}{
		"pointer to map": {
			target: func() any { return new(map[string]*map[string]int) },
			want:   map[string]*map[string]int{"a": nil, "b": nil},
		},
		"pointer to slice": {
			target: func() any { return new(map[string]*[]int) },
			want:   map[string]*[]int{"a": nil, "b": nil},
		},
		"pointer to array": {
			target: func() any { return new(map[string]*[2]int) },
			want:   map[string]*[2]int{"a": nil, "b": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.target()

			require.NoError(t, yaml.Unmarshal([]byte(src), got))
			assert.Equal(t, tc.want, reflect.ValueOf(got).Elem().Interface())
		})
	}
}

func TestUnmarshalAnchorOnItsOwnAliasStart(t *testing.T) {
	t.Parallel()

	// The alias inside its own anchor reads as null. The null leaves the
	// value of the anchor at its start, as a written null does.
	type pair struct{ K, J int }

	type start struct {
		S string
		P pair
		I int
	}

	srcs := map[string]string{
		"local tag": "a: &x !t *x\n",
		"null tag":  "a: &x !!null *x\n",
	}

	for name, src := range srcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, field := range []string{"s", "p", "i"} {
				doc := field + ": " + src[len("a: "):]

				want := start{S: "s", P: pair{K: 1, J: 2}, I: 3}

				require.NoError(t, yaml.Unmarshal([]byte(field+": null\n"), &want), field)

				got := start{S: "s", P: pair{K: 1, J: 2}, I: 3}

				require.NoError(t, yaml.Unmarshal([]byte(doc), &got), field)
				assert.Equal(t, start{S: "s", P: pair{K: 1, J: 2}, I: 3}, got, field)
				assert.Equal(t, want, got, field)
			}
		})
	}
}

func TestUnmarshalAliasOfAnchorOnItsOwnAlias(t *testing.T) {
	t.Parallel()

	// The anchor x holds an alias of itself, so it reads as null. A later
	// alias of x reads the null too. It leaves a value that is not a
	// pointer or an interface at its start, and it sets a pointer to nil.
	// It takes neither the start of the field that holds the anchor nor
	// the value of an earlier anchor of the same name.
	const (
		local   = "a: &x !t *x\nb: *x\n"
		null    = "a: &x !!null *x\nb: *x\n"
		str     = "a: &x !!str *x\nb: *x\n"
		chain   = "a: &x !t *x\nb: &y !t *x\nc: *y\n"
		earlier = "a: &x 1\nb: &x !t *x\nc: *x\n"
	)

	type (
		pair    struct{ K, J int }
		ints    struct{ A, B int }
		strs    struct{ A, B string }
		structs struct{ A, B pair }
		slices  struct{ A, B []int }
		ptrs    struct{ A, B *int }
		ints3   struct{ A, B, C int }
		ptrs3   struct{ A, B, C *int }
		slices3 struct{ A, B, C *[]int }
		intAny  struct {
			A int
			B any
		}
		structAny struct {
			A pair
			B any
		}
		outerPtrs struct{ A []*int }
		outer     struct {
			A []int
			B int
		}
	)

	tcs := map[string]struct {
		target any
		want   any
		src    string
	}{
		"local tag int": {
			src:    local,
			target: &ints{A: 7, B: 8},
			want:   &ints{A: 7, B: 8},
		},
		"local tag string": {
			src:    local,
			target: &strs{A: "a", B: "b"},
			want:   &strs{A: "a", B: "b"},
		},
		"local tag struct": {
			src:    local,
			target: &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
			want:   &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
		},
		"local tag slice": {
			src:    local,
			target: &slices{A: []int{1}, B: []int{2}},
			want:   &slices{A: []int{1}, B: []int{2}},
		},
		"local tag pointer": {
			src:    local,
			target: &ptrs{A: new(7), B: new(8)},
			want:   &ptrs{},
		},
		"local tag any after int": {
			src:    local,
			target: &intAny{A: 7, B: 8},
			want:   &intAny{A: 7},
		},
		"null tag int": {
			src:    null,
			target: &ints{A: 7, B: 8},
			want:   &ints{A: 7, B: 8},
		},
		"null tag string": {
			src:    null,
			target: &strs{A: "a", B: "b"},
			want:   &strs{A: "a", B: "b"},
		},
		"null tag struct": {
			src:    null,
			target: &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
			want:   &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
		},
		"null tag slice": {
			src:    null,
			target: &slices{A: []int{1}, B: []int{2}},
			want:   &slices{A: []int{1}, B: []int{2}},
		},
		"string tag struct": {
			src:    str,
			target: &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
			want:   &structs{A: pair{K: 1, J: 2}, B: pair{K: 3, J: 4}},
		},
		"string tag string": {
			src:    str,
			target: &strs{A: "a", B: "b"},
			want:   &strs{},
		},
		"string tag any after struct": {
			src:    str,
			target: &structAny{A: pair{K: 1, J: 2}, B: 8},
			want:   &structAny{A: pair{K: 1, J: 2}, B: ""},
		},
		"alias of an anchor on an alias": {
			src:    chain,
			target: &ints3{A: 7, B: 8, C: 9},
			want:   &ints3{A: 7, B: 8, C: 9},
		},
		"earlier anchor of the same name int": {
			src:    earlier,
			target: &ints3{A: 7, B: 8, C: 9},
			want:   &ints3{A: 1, B: 8, C: 9},
		},
		"earlier anchor of the same name pointer": {
			src:    earlier,
			target: &ptrs3{A: new(7), B: new(8), C: new(9)},
			want:   &ptrs3{A: new(1)},
		},
		"earlier anchor of the same name pointer to slice": {
			src:    "a: &x [1]\nb: &x !t *x\nc: *x\n",
			target: &slices3{A: &[]int{1}, B: &[]int{2}, C: &[]int{3}},
			want:   &slices3{A: &[]int{1}},
		},
		// The anchor y holds an alias of the open anchor x, not of itself.
		// A later alias of y takes the value that the decoder kept, and
		// does not read the whole sequence of x.
		"alias of an outer open anchor": {
			src:    "a: &x [&y !t *x, 1]\nb: *y\n",
			target: &outer{B: 8},
			want:   &outer{A: []int{0, 1}},
		},
		"pointer at an alias of an outer open anchor": {
			src:    "a: &x [&y !t *x, 1]\n",
			target: &outerPtrs{},
			want:   &outerPtrs{A: []*int{nil, new(1)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), tc.target))
			assert.Equal(t, tc.want, tc.target)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyWithoutColonText(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the colon line of each
	// explicit key without a colon. It also writes the indent of each next
	// "?", which go-yaml's lexer leaves out after an anchor and after a
	// comment. The test compares the whole text.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchor before an explicit key": {
			src:  "v:\n  ? &x\n  ? b\n",
			want: "? &x null\n: null\n? b\n: null",
		},
		"line comment between explicit keys in a sequence entry": {
			src:  "v:\n  - ? a # c\n    ? b\n",
			want: "- ? a \n  : null\n  ? b\n  : null",
		},
		"line comment after a colon in a sequence entry": {
			src:  "v:\n  - ? a\n    : 1 # c\n    ? b\n",
			want: "- ? a\n  : 1 \n  ? b\n  : null",
		},
		"line comment of a key with a colon in a sequence entry": {
			src:  "v:\n  - ? a # c\n    : 1\n    ? b\n",
			want: "- ? a\n  : 1\n  ? b\n  : null",
		},
		"line comment of a compact mapping key in a sequence entry": {
			src:  "v:\n  - ? a: 1 # c\n    ? b\n",
			want: "- ? a: 1 \n  : null\n  ? b\n  : null",
		},
		"no node": {
			src:  "v:\n  ? \n",
			want: "? null\n: null",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesPropsOfNullExplicitKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the anchor of an explicit
	// key without a node on the line of its last property, with "null"
	// after it. It leaves out a tag of the key, because go-yaml reads
	// "&x !t null" as the string "null". It keeps the lines of the
	// properties and each comment between them. Go-yaml reads the text as
	// the document reads the key.
	tcs := map[string]struct {
		src  string
		want string
		// Comments parses src with its comments.
		comments bool
	}{
		"tag and anchor on the line of the indicator": {
			src:  "v:\n  ? !t &x\n  : b\n",
			want: "? &x null\n: b",
		},
		"anchor below the tag": {
			src:  "v:\n  ? !t\n    &x\n  : b\n",
			want: "? \n  &x null\n: b",
		},
		"comment after the tag": {
			src:      "v:\n  ? !t # c\n    &x\n  : b\n",
			want:     "? # c\n  &x null\n: b",
			comments: true,
		},
		"comment line between the tag and the anchor": {
			src:      "v:\n  ? !t\n    # c\n    &x\n  : b\n",
			want:     "? \n  # c\n  &x null\n: b",
			comments: true,
		},
		"comment after the colon": {
			src:      "v:\n  ? &x\n  : # c\n    b\n",
			want:     "? &x null\n: # c\n  b",
			comments: true,
		},
		"anchor in a flow sequence": {
			src:  "v: [? &x : b]\n",
			want: "[{? &x null\n    : b}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalExplicitKeyOfCompactMapping(t *testing.T) {
	t.Parallel()

	// A colon right after a flow collection or a quoted scalar on the line
	// of a "?" makes the key a mapping. Go-yaml writes such a text for an
	// explicit key whose colon stands on a later line.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"flow sequence": {
			src:  "? [a]: 1\n",
			want: map[string]any{"map[[a]:1]": nil},
		},
		"single-quoted scalar": {
			src:  "? 'a': 1\n",
			want: map[string]any{"map[a:1]": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNodeToValueBytesStockTagKeyValue(t *testing.T) {
	t.Parallel()

	// Go-yaml's parser reads a node below a tag on the line of a "?" as
	// the value of a pair without a colon. The text that an unmarshaler
	// gets for such a node keeps a block mapping or a block sequence on
	// its lines below the colon. It writes any other value after the
	// colon on its line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block sequence": {
			src:  "v:\n  ? !t\n    - a\n",
			want: "? !t\n:\n  - a",
		},
		"block mapping": {
			src:  "v:\n  ? !t\n    a: 1\n",
			want: "? !t\n:\n  a: 1",
		},
		"block sequence before a key": {
			src:  "v:\n  ? !t\n    - a\n  b: 1\n",
			want: "? !t\n:\n  - a\nb: 1",
		},
		"scalar before a key": {
			src:  "v:\n  ? !t\n    a\n  b: 1\n",
			want: "? !t\n: a\nb: 1",
		},
		"anchored scalar": {
			src:  "v:\n  ? !t\n    &x a\n",
			want: "? !t\n: &x a\n",
		},
		"flow sequence": {
			src:  "v:\n  ? !t\n    [a]\n",
			want: "? !t\n: [a]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := parser.ParseBytes([]byte(tc.src), 0)
			require.NoError(t, err)

			var want struct{ V any }

			require.NoError(t, yaml.NodeToValue(f.Docs[0].Body, &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.NodeToValue(f.Docs[0].Body, &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

// TestUnmarshalerBytesCollectionTextGrowth decodes a block sequence and a
// block mapping of n entries into a type that decodes itself. The text
// that the unmarshaler gets takes bytes that grow in step with the count
// of entries. A decoder that copies the text before each entry when it
// adds the entry, as go-yaml's decoder does, makes the bytes per entry
// grow with n. With such a decoder, an entry of the long collection
// allocates about 4 to 8 times what an entry of the short one allocates.
// With the copy, it allocates about 1.1 times. The bound of 2 sits
// between the two.
//
// The test reads the allocations of the whole process, so it does not run
// in parallel.
//
//nolint:paralleltest // See above.
func TestUnmarshalerBytesCollectionTextGrowth(t *testing.T) {
	const (
		long  = 8000
		short = long / 8
	)

	entries := map[string]string{
		"sequence": "  - x%d\n",
		"mapping":  "  k%d: x\n",
	}

	for name, entry := range entries {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			collection := func(n int) []byte {
				var sb strings.Builder

				sb.WriteString("v:\n")

				for i := range n {
					fmt.Fprintf(&sb, entry, i)
				}

				return []byte(sb.String())
			}

			longSrc, shortSrc := collection(long), collection(short)

			var got struct{ V bytesValue }

			longBytes := yamltest.AllocatedBytes(func() {
				require.NoError(t, yaml.Unmarshal(longSrc, &got))
			})

			assert.Equal(t, long, strings.Count(got.V.s, "\n")+1)

			shortBytes := yamltest.AllocatedBytes(func() {
				for range long / short {
					var v struct{ V bytesValue }

					require.NoError(t, yaml.Unmarshal(shortSrc, &v))
				}
			})

			perLong := float64(longBytes) / long
			perShort := float64(shortBytes) / long
			assert.Less(t, perLong, 2*perShort,
				"an entry of %d allocated %.0f bytes, an entry of %d %.0f", long, perLong, short, perShort)
		})
	}
}

func TestUnmarshalNullUnderAnchorOrTagKeepsStart(t *testing.T) {
	t.Parallel()

	// A null under an anchor, a tag, or an alias of an anchor of a null
	// sets a pointer to nil and leaves any other value at its start.
	type start struct {
		M map[string]int
		P *int
		Q *int
		S []int
		A int
	}

	x := 7
	got := start{A: 5, S: []int{1}, M: map[string]int{"k": 1}, P: &x, Q: &x}

	require.NoError(t, yaml.Unmarshal([]byte("a: &x null\ns: !!null ~\nm: &m !t\np: &y null\nq: *x\n"), &got))
	assert.Equal(t, start{A: 5, S: []int{1}, M: map[string]int{"k": 1}}, got)

	// A type that decodes itself reads the text of such a null.
	texts := map[string]struct {
		src  string
		want string
	}{
		"anchored": {
			src:  "e: &e null\n",
			want: "null",
		},
		"tagged": {
			src:  "e: !!null null\n",
			want: "!!null null",
		},
		"anchor without a node": {
			src:  "e: &e\n",
			want: "null",
		},
	}

	for name, tc := range texts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var m map[string]bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &m))
			assert.Equal(t, tc.want, m["e"].s)
		})
	}
}

func TestUnmarshalerBytesDefaultOfEmptyTagInFlow(t *testing.T) {
	t.Parallel()

	// The text of a flow collection writes the default value of a
	// secondary scalar tag without content. It writes "[]" after a "!!seq"
	// or "!!omap" tag without content, and it writes "null" in place of a custom
	// tag, "!!map", or "!!set" without content. It leaves out a tag other
	// than a secondary scalar tag before an anchor without content, and
	// writes "null" after the anchor. The text reads as the document reads
	// the collection.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"null tag": {
			src:  "v: [!!null ]\n",
			want: "[!!null null ]",
		},
		"str tag before a comma": {
			src:  "v: [!!str, 1]\n",
			want: `[!!str "", 1]`,
		},
		"str tag after an anchor": {
			src:  "v: [&y !!str, 1]\n",
			want: `[&y !!str "", 1]`,
		},
		"null tag in a flow mapping": {
			src:  "v: {a: !!null , b: c}\n",
			want: "{a: !!null null , b: c}",
		},
		"map tag": {
			src:  "v: [!!map ]\n",
			want: "[null ]",
		},
		"map tag before a comma": {
			src:  "v: [!!map, 1]\n",
			want: "[null, 1]",
		},
		"set tag": {
			src:  "v: [!!set ]\n",
			want: "[null ]",
		},
		"seq tag": {
			src:  "v: [!!seq ]\n",
			want: "[!!seq [] ]",
		},
		"omap tag in a flow mapping": {
			src:  "v: {a: !!omap , b: c}\n",
			want: "{a: !!omap [] , b: c}",
		},
		"seq tag before a tab and the colon of a flow key": {
			src:  "v: {!!seq\t: 1}\n",
			want: "{!!seq [] : 1}",
		},
		"seq tag before a tab and the colon of a pair": {
			src:  "v: [!!seq\t: 1]\n",
			want: "[{!!seq [] : 1}]",
		},
		"custom tag before an anchor": {
			src:  "v: [!t &x ]\n",
			want: "[&x null ]",
		},
		"custom tag before an anchor and its alias": {
			src:  "v: [!t &x , *x]\n",
			want: "[&x null , null]",
		},
		"str tag before an anchor": {
			src:  "v: [!!str &x ]\n",
			want: `[&x !!str "" ]`,
		},
		"null tag before an anchor": {
			src:  "v: [!!null &x ]\n",
			want: "[&x !!null null ]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesEntryOfEmptyTagInFlow(t *testing.T) {
	t.Parallel()

	// The text of one entry of a flow sequence writes the default value of a
	// secondary scalar tag without content. It does so after an anchor before
	// the tag too, and in an explicit key. It leaves out a tag other than a
	// secondary scalar tag before or after an anchor without content, and
	// writes "null" after the anchor.
	tcs := map[string]struct {
		src  string
		want []string
	}{
		"str tag after an anchor": {
			src:  "v: [&y !!str, 1]\n",
			want: []string{`!!str ""`, "1"},
		},
		"str tag of an explicit key": {
			src:  "v: [? !!str : 1]\n",
			want: []string{"? !!str \"\"\n: 1"},
		},
		"str tag before an anchor": {
			src:  "v: [!!str &x ]\n",
			want: []string{`&x !!str ""`},
		},
		"null tag before an anchor": {
			src:  "v: [!!null &x ]\n",
			want: []string{"&x !!null null"},
		},
		"seq tag": {
			src:  "v: [!!seq ]\n",
			want: []string{"!!seq [] "},
		},
		"custom tag before an anchor": {
			src:  "v: [!t &x ]\n",
			want: []string{"&x null"},
		},
		"custom tag before an anchor and its alias": {
			src:  "v: [!t &x , *x]\n",
			want: []string{"&x null", "&x null"},
		},
		"custom tag before the anchor of an explicit key": {
			src:  "v: [? !t &x : b]\n",
			want: []string{"? &x null\n: b"},
		},
		"map tag before the anchor of an explicit key": {
			src:  "v: [? !!map &x : b]\n",
			want: []string{"? &x null\n: b"},
		},
		"custom tag after the anchor of an explicit key": {
			src:  "v: [? &x !t : b]\n",
			want: []string{"? &x null\n: b"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V []bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))

			texts := make([]string, len(got.V))
			for i, entry := range got.V {
				texts[i] = entry.s
			}

			assert.Equal(t, tc.want, texts)

			var want struct{ V []any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))
			require.Len(t, want.V, len(texts))

			for i, text := range texts {
				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(text), &reread))
				assert.Equal(t, want.V[i], reread)
			}
		})
	}
}

func TestUnmarshal_EmptyConvertingTagInFlow(t *testing.T) {
	t.Parallel()

	// A decode refuses a converting tag without content, so an unmarshaler
	// never gets the text of such a tag.
	tcs := map[string]struct {
		src string
	}{
		"before a space": {src: "v: [!!int ]\n"},
		"before a comma": {src: "v: [!!int, 1]\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			err := yaml.Unmarshal([]byte(tc.src), &got)
			require.ErrorContains(t, err, "into Go value of type int")
			assert.Empty(t, got.V.s)

			var value any

			require.ErrorContains(t, yaml.Unmarshal([]byte(tc.src), &value), "into Go value of type int")
		})
	}
}

func TestUnmarshal_EmptyAnchorAfterTagInFlow(t *testing.T) {
	t.Parallel()

	// The parser gives an anchor without content after a secondary scalar
	// tag the default value of the tag. It gives such an anchor after any
	// other tag a null. The scanner of internal/yamlscan types a
	// scalar after a tag and an anchor by the tag, so a custom tag reads
	// "null" as a string.
	tcs := map[string]struct {
		src  string
		want any
	}{
		"str tag and its alias": {
			src:  "[!!str &x , *x]\n",
			want: []any{"", ""},
		},
		"null tag and its alias": {
			src:  "[!!null &x , *x]\n",
			want: []any{nil, nil},
		},
		"custom tag": {
			src:  "[!t &x ]\n",
			want: []any{nil},
		},
		"custom tag and its alias": {
			src:  "[!t &x , *x]\n",
			want: []any{nil, nil},
		},
		"custom tag before an anchor on a null": {
			src:  "v: !t &x null\n",
			want: map[string]any{"v": "null"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshal_EmptyTagInFlowAgainstUpstream(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses every tag without content right before "]" or "}".
	// Before a comma, and before "]" after a space or a line break, it
	// refuses such a tag other than "!!seq" or "!!omap". Before a comma,
	// it also accepts a secondary scalar tag. The copy reads each of these
	// collections.
	tcs := map[string]struct {
		src  string
		want any
		// The error of Unmarshal, when it refuses the input.
		err string
		// The value of go-yaml's Unmarshal.
		stock any
		// The error of go-yaml's Unmarshal, when it refuses the input.
		stockErr string
	}{
		"str tag before a bracket": {
			src:      "[!!str]\n",
			want:     []any{""},
			stockErr: "sequence end token ']' not found",
		},
		"seq tag before a bracket": {
			src:      "[!!seq]\n",
			want:     []any{[]any{}},
			stockErr: "sequence end token ']' not found",
		},
		"str tag before a brace": {
			src:      "{a: !!str}\n",
			want:     map[string]any{"a": ""},
			stockErr: "found invalid tag character '}'",
		},
		"str tag before a space": {
			src:      "[!!str ]\n",
			want:     []any{""},
			stockErr: "unexpected scalar value type",
		},
		"str tag before a line break": {
			src:      "[!!str\n]\n",
			want:     []any{""},
			stockErr: "unexpected scalar value type",
		},
		"custom tag before a space": {
			src:      "[!t ]\n",
			want:     []any{nil},
			stockErr: "could not find '[' character corresponding to ']'",
		},
		"seq tag before a space": {
			src:   "[!!seq ]\n",
			want:  []any{[]any{}},
			stock: []any{[]any{}},
		},
		"omap tag before a space": {
			src:   "[!!omap ]\n",
			want:  []any{[]any{}},
			stock: []any{[]any{}},
		},
		"seq tag before a line break": {
			src:   "[!!seq\n]\n",
			want:  []any{[]any{}},
			stock: []any{[]any{}},
		},
		"custom tag before a comma": {
			src:      "[!t, 1]\n",
			want:     []any{nil, uint64(1)},
			stockErr: "unexpected scalar value type",
		},
		"map tag before a comma": {
			src:      "[!!map, 1]\n",
			want:     []any{nil, uint64(1)},
			stockErr: "could not find map",
		},
		"seq tag before a comma": {
			src:   "[!!seq, 1]\n",
			want:  []any{[]any{}, uint64(1)},
			stock: []any{[]any{}, uint64(1)},
		},
		"str tag before a comma": {
			src:   "[!!str, 1]\n",
			want:  []any{"", uint64(1)},
			stock: []any{"", uint64(1)},
		},
		"null tag before a comma": {
			src:   "[!!null, 1]\n",
			want:  []any{nil, uint64(1)},
			stock: []any{nil, uint64(1)},
		},
		"int tag before a comma": {
			src:   "[!!int, 1]\n",
			err:   "into Go value of type int",
			stock: []any{0, uint64(1)},
		},
		"scalar under a custom tag": {
			src:   "[!t 1]\n",
			want:  []any{"1"},
			stock: []any{"1"},
		},
		"str tag before an anchor without content": {
			src:      "[!!str &x ]\n",
			want:     []any{""},
			stockErr: "could not find '[' character corresponding to ']'",
		},
		"seq tag alone at the end of the document": {
			src:   "a: !!seq\n",
			want:  map[string]any{"a": nil},
			stock: map[string]any{"a": nil},
		},
		"seq tag before an empty sequence": {
			src:   "a: !!seq []\nb: c\n",
			want:  map[string]any{"a": []any{}, "b": "c"},
			stock: map[string]any{"a": []any{}, "b": "c"},
		},
		"null after a colon without a blank": {
			src:   "k:null\n",
			want:  "k:null",
			stock: "k:null",
		},
		"custom tag before an anchor of a bare block key": {
			src:      "? !t &x\n: 1\n",
			want:     map[string]any{"null": uint64(1)},
			stockErr: "mapping value is not allowed in this context",
		},
		"custom tag before a tab and an anchor of a bare block key": {
			src:   "? !t\t&x\n: 1\n",
			want:  map[string]any{"null": uint64(1)},
			stock: map[string]any{"null": uint64(1)},
		},
		// Go-yaml skips one rune after the scalar for each tab, so it
		// skips the "]".
		"tab in a double-quoted scalar before a bracket": {
			src:      "[\"x\ty\"]\n",
			want:     []any{"x\ty"},
			stockErr: "sequence end token ']' not found",
		},
		"tab in a double-quoted scalar before a space": {
			src:   "[\"x\ty\" ]\n",
			want:  []any{"x\ty"},
			stock: []any{"x\ty"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got, stock any

			err := yaml.Unmarshal([]byte(tc.src), &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}

			err = up.Unmarshal([]byte(tc.src), &stock)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock)
		})
	}
}

func TestUnmarshalerBytesAliasOfEmptyAnchorInBlock(t *testing.T) {
	t.Parallel()

	// An anchor without content can follow a secondary scalar tag in a
	// flow collection. The text of an alias of such an anchor writes the
	// default value of the tag, and keeps the blank before the alias.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"null tag under a key": {
			src:  "m: [!!null &x ]\nv:\n  k: *x\n",
			want: "k: !!null null",
		},
		"null tag in a sequence entry": {
			src:  "m: [!!null &x ]\nv:\n  - *x\n",
			want: "- !!null null",
		},
		"str tag under a key": {
			src:  "m: [!!str &x ]\nv:\n  k: *x\n",
			want: `k: !!str ""`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesDoubleQuotedTab(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a double-quoted scalar that
	// holds a tab with Go's quoting of its value. So the text writes the
	// tab as the escape "\t". Go-yaml reads that text as the document reads the
	// value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"block mapping value": {
			src:  "v:\n  k: \"x\ty\"\n",
			want: `k: "x\ty"`,
		},
		"flow sequence before a bracket": {
			src:  "v: [\"x\ty\"]\n",
			want: `["x\ty"]`,
		},
		"flow sequence of two scalars": {
			src:  "v: [\"x\ty\", \"a\tb\" ]\n",
			want: `["x\ty", "a\tb" ]`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesEscapedQuoteAtLineStart(t *testing.T) {
	t.Parallel()

	// Go-yaml drops the spaces after an escaped quote that opens a line of a
	// single-quoted scalar, and it reads a line break after that quote as an
	// empty line. So the text that an unmarshaler gets writes such a scalar
	// with Go's quoting of its value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"space after the quote": {
			src:  "v:\n  k: 'a\n    '' b'\n",
			want: `k: "a ' b"`,
		},
		"line break after the quote": {
			src:  "v:\n  k: 'a\n    ''\n    b'\n",
			want: `k: "a ' b"`,
		},
		"crlf after the quote": {
			src:  "v:\r\n  k: 'a\r\n    ''\r\n    b'\r\n",
			want: `k: "a ' b"`,
		},
		"space between the quote and the closing quote": {
			src:  "v: ['a\n  '' ', 1]\n",
			want: `["a ' ", 1]`,
		},
		"alias": {
			src:  "a: &x 'a\n  '' b'\nv:\n  k: *x\n",
			want: `k: "a ' b"`,
		},
		"text after the quote": {
			src:  "v:\n  k: 'a\n    ''b c'\n",
			want: "k: 'a\n  ''b c'",
		},
		"closing quote after the quote": {
			src:  "v:\n  k: 'a\n    '''\n",
			want: "k: 'a\n  '''",
		},
		"space after a single quote in a double-quoted scalar": {
			src:  "v:\n  k: \"a\n    ' b\"\n",
			want: "k: \"a\n  ' b\"",
		},
		"space after a quote on the first line": {
			src:  "v:\n  k: ''' a\n    b'\n",
			want: "k: ''' a\n  b'",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.EqualValues(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesContentSpaceBeforeLineBreak(t *testing.T) {
	t.Parallel()

	// Go-yaml drops a space that an escape writes at the end of a line of a
	// double-quoted scalar. It also drops the spaces before an escaped line
	// break that an empty line follows. So the text that an unmarshaler gets
	// writes such a scalar with Go's quoting of its value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"escaped space": {
			src:  "v:\n  k: \"a\\ \n    b\"\n",
			want: `k: "a  b"`,
		},
		"hex escape": {
			src:  "v:\n  k: \"a\\x20\n    b\"\n",
			want: `k: "a  b"`,
		},
		"utf-16 escape": {
			src:  "v:\n  k: \"a\\u0020\n    b\"\n",
			want: `k: "a  b"`,
		},
		"utf-32 escape": {
			src:  "v:\n  k: \"a\\U00000020\n    b\"\n",
			want: `k: "a  b"`,
		},
		"crlf after the escape": {
			src:  "v:\r\n  k: \"a\\x20\r\n    b\"\r\n",
			want: `k: "a  b"`,
		},
		"spaces after the escape": {
			src:  "v:\n  k: \"a\\x20  \n    b\"\n",
			want: `k: "a  b"`,
		},
		"empty line after the escape": {
			src:  "v:\n  k: \"a\\x20\n\n    b\"\n",
			want: `k: "a \nb"`,
		},
		"escaped line break and empty line after the escape": {
			src:  "v:\n  k: \"a\\x20\\\n\n    b\"\n",
			want: `k: "a \nb"`,
		},
		"escaped line break and empty line": {
			src:  "v:\n  k: \"a \\\n\n    b\"\n",
			want: `k: "a \nb"`,
		},
		"escaped crlf and empty line": {
			src:  "v:\r\n  k: \"a \\\r\n\r\n    b\"\r\n",
			want: `k: "a \nb"`,
		},
		"folded crlf, escaped crlf, and empty line": {
			src:  "v:\r\n  k: \"a\r\n    \\\r\n\r\n    b\"\r\n",
			want: `k: "a \nb"`,
		},
		"two escaped line breaks and empty line": {
			src:  "v:\n  k: \"a \\\n    \\\n\n    b\"\n",
			want: `k: "a \nb"`,
		},
		"folded line break, escaped line break, and empty line": {
			src:  "v:\n  k: \"a\n    \\\n\n    b\"\n",
			want: `k: "a \nb"`,
		},
		"text below the first line, escaped line break, and empty line": {
			src:  "v:\n  k: \"a\n    b \\\n\n    c\"\n",
			want: `k: "a b \nc"`,
		},
		"escape below the first line, escaped line break, and empty line": {
			src:  "v:\n  k: \"a\n    \\\" \\\n\n    c\"\n",
			want: `k: "a \" \nc"`,
		},
		"indent between two escaped line breaks and empty line": {
			src:  "v:\n  k: \"a\\\n    \\\n\n    b\"\n",
			want: "k: \"a\\\n  \\\n\n  b\"",
		},
		"escaped line break and empty line in a flow sequence": {
			src:  "v: [\"a \\\n\n  b\", 1]\n",
			want: `["a \nb", 1]`,
		},
		"space before an escaped line break": {
			src:  "v:\n  k: \"a \\\n    b\n    c\"\n",
			want: "k: \"a \\\n  b\n  c\"",
		},
		"escaped line break without a space before it": {
			src:  "v:\n  k: \"a\\\n\n    b\"\n",
			want: "k: \"a\\\n\n  b\"",
		},
		"escaped crlf without an empty line": {
			src:  "v:\r\n  k: \"a \\\r\n    b\"\r\n",
			want: "k: \"a \\\n  b\"",
		},
		"empty line before an escaped line break": {
			src:  "v:\n  k: \"a\n\n    \\\n\n    b\"\n",
			want: "k: \"a\n\n  \\\n\n  b\"",
		},
		"flow sequence": {
			src:  "v: [\"a\\x20\n  b\", 1]\n",
			want: `["a  b", 1]`,
		},
		"alias": {
			src:  "a: &x \"a\\x20\n  b\"\nv:\n  k: *x\n",
			want: `k: "a  b"`,
		},
		"escaped line break after the escape": {
			src:  "v:\n  k: \"a\\x20\\\n    b\"\n",
			want: "k: \"a\\x20\\\n  b\"",
		},
		"text after the escape": {
			src:  "v:\n  k: \"a\\x20b\n    c\"\n",
			want: "k: \"a\\x20b\n  c\"",
		},
		"other escape after the escape": {
			src:  "v:\n  k: \"a\\x20\\x41\n    c\"\n",
			want: "k: \"a\\x20\\x41\n  c\"",
		},
		"escape before the closing quote": {
			src:  "v:\n  k: \"a\n    b\\x20\"\n",
			want: "k: \"a\n  b\\x20\"",
		},
		"space after an escaped backslash": {
			src:  "v:\n  k: \"a\\\\ \n    b\"\n",
			want: "k: \"a\\\\ \n  b\"",
		},
		"backslash in a single-quoted scalar": {
			src:  "v:\n  k: 'a\\x20\n    b'\n",
			want: "k: 'a\\x20\n  b'",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.EqualValues(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesPlainScalarTab(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a plain scalar that holds a
	// tab with Go's quoting of its value, in any context. Go-yaml's lexer
	// leaves the tab out of the value of a plain scalar.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"number with a tab": {
			src:  "v:\n  k: 1\t2\n",
			want: "k: \"1\\t2\"",
		},
		"text with a tab": {
			src:  "v:\n  k: a\tb\n",
			want: "k: \"a\\tb\"",
		},
		"block mapping key": {
			src:  "v:\n  a\tb: c\n",
			want: "\"a\\tb\": c",
		},
		"flow sequence entry": {
			src:  "v: [a\tb]\n",
			want: "[\"a\\tb\"]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesTabAfterClosingQuote(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a space for each tab of the
	// blanks right after the closing quote of a quoted scalar. It does so
	// also when the document writes the scalar without quotes. Go-yaml
	// refuses a tab between a quoted key and its colon.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"double-quoted key": {
			src:  "v: {\"ab\"\t: 1}\n",
			want: "{\"ab\" : 1}",
		},
		"single-quoted key": {
			src:  "v: {'a'\t: 1}\n",
			want: "{'a' : 1}",
		},
		"double-quoted key that holds a tab": {
			src:  "v: {\"a\tb\"\t: 1}\n",
			want: "{\"a\\tb\" : 1}",
		},
		"double-quoted entry before a comma": {
			src:  "v: [\"ab\"\t, 1]\n",
			want: "[\"ab\" , 1]",
		},
		"plain key that the text quotes": {
			src:  "v:\n  !!str 0x10\t: 1\n",
			want: "!!str \"0x10\" : 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesAnchorAtEndOfExplicitKeyLine(t *testing.T) {
	t.Parallel()

	// An explicit key can hold an anchor that ends the line of its "?". The
	// text that an unmarshaler gets writes that anchor, and a tag after it,
	// on the line of the node of the key. Go-yaml groups an anchor only
	// with a scalar on its line. A key without a node writes the anchor on
	// the line of the tag, which stands in for the node. The text keeps the
	// lines that held the anchor and the tag, with their comments. The want
	// field holds the text without CommentToMap, and the wantComments field
	// holds the text with it.
	tcs := map[string]struct {
		src          string
		want         string
		wantComments string
	}{
		"anchor above a scalar": {
			src:          "v:\n  ? &x\n    a\n  : 1\n",
			want:         "? \n  &x a\n: 1",
			wantComments: "? \n  &x a\n: 1",
		},
		"anchor and tag with comments above a scalar": {
			src:          "v:\n  ? &x # c\n    !!str # d\n    a\n  : 1\n",
			want:         "? \n\n  &x !!str a\n: 1",
			wantComments: "? # c\n  # d\n  &x !!str a\n: 1",
		},
		"anchor above a string tag without a node": {
			src:          "v:\n  ? &x\n    !!str\n  : 1\n",
			want:         "? \n  &x \"\"\n: 1",
			wantComments: "? \n  &x \"\"\n: 1",
		},
		"anchor above a tag without a node in a flow sequence": {
			src:          "v: [? &x\n    !t : b]\n",
			want:         "[{? \n    &x null\n    : b}]",
			wantComments: "[{? \n    &x null\n    : b}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got, gotComments struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			require.NoError(
				t,
				yaml.UnmarshalWithOptions([]byte(tc.src), &gotComments, yaml.CommentToMap(yaml.CommentMap{})),
			)
			assert.Equal(t, tc.wantComments, gotComments.V.s)

			for _, text := range []string{got.V.s, gotComments.V.s} {
				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(text), &reread))
				assert.Equal(t, want.V, reread)
			}
		})
	}

	// A block collection starts its own line, so the text keeps the props
	// above it. The parser refuses the collection on the line of the props.
	t.Run("collection on the line of the props", func(t *testing.T) {
		t.Parallel()

		var got any

		require.ErrorContains(t, yaml.Unmarshal([]byte("? \n  &x !!map ? a\n"), &got), "could not find anchor value")
	})
}

func TestUnmarshalerBytesFlowNullKeyLineComment(t *testing.T) {
	t.Parallel()

	// A key without content in a flow collection can end its line with a
	// line comment in a pair without a colon. The text that an
	// unmarshaler gets writes the colon and a null before that comment,
	// once. After a "!!seq" or "!!omap" tag, the key writes "[]". A key
	// that ends with a tag keeps the comment on its line above the colon.
	// A comment on the line of the "?" keeps its line above a tag or an
	// anchor.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"ordered mapping tag before an anchor": {
			src:  "v: {!!omap &x # c\n  }\n",
			want: "{&x !!omap [] : null # c\n  }",
		},
		"string tag before an anchor of an explicit key": {
			src:  "v: [? !!str &x # c\n ]\n",
			want: "[{? &x !!str \"\": null # c\n }]",
		},
		"anchor of an explicit key": {
			src:  "v: [? &x # c\n  ]\n",
			want: "[{? &x null: null # c\n  }]",
		},
		"explicit key without a node": {
			src:  "v: [? # c\n  ]\n",
			want: "[{? null: null # c\n  }]",
		},
		"tag below the anchor of an explicit key": {
			src:  "v: [? &x\n    !t # c\n  ]\n",
			want: "[{? \n    &x null: null # c\n  }]",
		},
		"tag below the anchor of an explicit key in a flow mapping": {
			src:  "v: {? &x\n    !t # c\n  }\n",
			want: "{? \n    &x null: null # c\n  }",
		},
		"secondary tag with a custom prefix below the anchor of an explicit key": {
			src:  customSecondaryHead + "v: [? &x\n    !!int # c\n  ]\n",
			want: "[{? \n    &x !<tag:a%2C2000:int> \"\": null # c\n  }]",
		},
		"tag below the indicator": {
			src:  "v: [?\n    !t # c\n  ]\n",
			want: "[{? \n    !t # c\n    : null  }]",
		},
		"comments after the anchor and the tag of an explicit key": {
			src:  "v: [? &x # c\n    !t # d\n  ]\n",
			want: "[{?  # c\n    &x null: null # d\n  }]",
		},
		"comment line above the tag of an explicit key": {
			src:  "v: [? &x\n    # c\n    !t # d\n  ]\n",
			want: "[{? \n    # c\n    &x null: null # d\n  }]",
		},
		"comments after the indicator and the tag of an explicit key": {
			src:  "v: [? # c\n    !t # d\n  ]\n",
			want: "[{? # c\n    !t # d\n    : null  }]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesCommentBelowAliasOfBlockScalar(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets lowers each comment line after an
	// alias whose text ends its line. Below an alias of a block scalar, the
	// comment line starts at the column of the collection that holds the
	// alias, so it does not read as content of the scalar. Below any other
	// alias, such as one of a scalar that the text writes in quotes, it
	// starts at the indent of the alias. Go-yaml keeps the indent of the
	// comment line.
	tcs := map[string]struct {
		ref  string
		src  string
		want string
	}{
		"comment line past the content of the scalar": {
			src:  "m: &m |\n  text\nv:\n  a: *m\n      # c\n  b: 1\n",
			want: "a: |\n  text\n# c\nb: 1",
		},
		"comment line at the indent of the content": {
			src:  "m: &m |\n  text\nv:\n  a: *m\n    # c\n  b: 1\n",
			want: "a: |\n  text\n# c\nb: 1",
		},
		"alias on its own line": {
			src:  "m: &m |\n  t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  |\n    t\n# c\n- 3",
		},
		"indentation indicator": {
			src:  "m: &m |2\n  t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  \"t\\n\"\n  # c\n- 3",
		},
		"indentation indicator before spaces of the value": {
			src:  "m: &m |2\n    t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  \"  t\\n\"\n  # c\n- 3",
		},
		"indentation indicator past the alias": {
			src:  "m: &m |4\n    t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  \"t\\n\"\n  # c\n- 3",
		},
		"indentation indicator in a nested mapping": {
			src:  "m: &m |2\n  t\nv:\n  - a:\n      *m\n      # c\n    b: 3\n",
			want: "- a:\n    \"t\\n\"\n    # c\n  b: 3",
		},
		"line comment of the alias": {
			src:  "m: &m |2\n  t\nv:\n  -\n    *m # d\n    # c\n    # e\n  - 3\n",
			want: "- # d\n  \"t\\n\"\n  # c\n  # e\n- 3",
		},
		"comment line at the end of the text": {
			src:  "m: &m |2\n  t\nv:\n  -\n    *m\n    # c\n",
			want: "-\n  \"t\\n\"\n  # c\n",
		},
		"tagged alias behind the alias": {
			src:  "m: &m |2\n  t\nn: &n !t *m\nv:\n  -\n    *n\n    # c\n  - 3\n",
			want: "-\n  \"t\\n\"\n  # c\n- 3",
		},
		"comment line in the text of an outer alias": {
			src:  "m: &m |2\n  t\nn: &n\n  -\n    *m\n    # c\n  - 3\nv:\n  - *n\n",
			want: "-\n  -\n    \"t\\n\"\n    # c\n  - 3\n",
		},
		"last value of an aliased mapping": {
			src:  "m: &m\n  k: |2\n    t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n    k: \"t\\n\"\n  # c\n- 3",
		},
		"header below the tag of the anchor": {
			src:  "m: &m !t\n  |2\n  t\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  !t\n    \"t\\n\"\n  # c\n- 3",
		},
		"scalar without content": {
			src:  "m: &m |\nv:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  \"\"\n  # c\n- 3",
		},
		"line of blanks with keep chomping": {
			src:  "m: &m |+\n    \nv:\n  -\n    *m # d\n    # c\n  - 3\n",
			want: "- # d\n  \"\\n\"\n  # c\n- 3",
		},
		"content at the first column of its document": {
			ref:  "--- &m |\nt\n",
			src:  "v:\n  -\n    *m\n    # c\n  - 3\n",
			want: "-\n  |\n  t\n# c\n- 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			refs := func() yaml.DecodeOption {
				return yaml.ReferenceReaders(strings.NewReader(tc.ref))
			}

			var want struct{ V any }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &want, refs()))

			var got struct{ V bytesValue }

			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, refs(), opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalCoreSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// The parser does not read a "%TAG !!" line with the prefix
	// "tag:yaml.org,2002:" as a directive. Go-yaml reads the token after
	// every tag as a string under any "%TAG !!" line, so it reads "1".
	var want, got any

	require.NoError(t, yaml.Unmarshal([]byte("a: !!int 1\n"), &want))
	require.NoError(t, yaml.Unmarshal([]byte("%TAG !! tag:yaml.org,2002:\n---\na: !!int 1\n"), &got))
	assert.Equal(t, want, got)
	assert.NotEqual(t, map[string]any{"a": "1"}, got)
}

func TestTagTextOfReferenceDocument(t *testing.T) {
	t.Parallel()

	// An alias can read a node of a reference document, whose %TAG lines the
	// decoder does not apply to the node. The TagText function then writes each
	// tag of that node in its verbatim form, with the prefix that the reference
	// document gives its handle.
	tcs := map[string]struct {
		refs   string
		src    string
		prefix string
		want   string
	}{
		"named handle": {
			refs:   "%TAG !e! tag:x,2000:\n---\nr: &r !e!x 1\n",
			src:    "a: *r\n",
			prefix: "tag:x,2000:",
			want:   "!<tag:x,2000:x> 1",
		},
		// Go-yaml's scanner ends a tag at a "," inside a flow collection,
		// also inside the "<>" of a verbatim tag.
		"named handle with a comma in a flow sequence": {
			refs:   "%TAG !e! tag:x,2000:\n---\nr: &r [!e!x 1]\n",
			src:    "a: *r\n",
			prefix: "tag:x,2000:",
			want:   "[!<tag:x%2C2000:x> 1]",
		},
		"core tag": {
			refs:   "%TAG !e! tag:yaml.org,2002:\n---\nr: &r !e!int 1\n",
			src:    "a: *r\n",
			prefix: "tag:yaml.org,2002:",
			want:   "!!int 1",
		},
		"core tag in a flow sequence": {
			refs:   "%TAG !e! tag:yaml.org,2002:\n---\nr: &r [!e!int 1]\n",
			src:    "a: *r\n",
			prefix: "tag:yaml.org,2002:",
			want:   "[!!int 1]",
		},
		"core tag under a secondary handle of the text": {
			refs:   "%TAG !e! tag:yaml.org,2002:\n---\nr: &r !e!int 1\n",
			src:    "%TAG !! tag:a,2000:\n---\na: *r\n",
			prefix: "tag:yaml.org,2002:",
			want:   "!!int 1",
		},
		"string tag without content in a flow sequence": {
			refs: "r: &r [!!str]\n",
			src:  "%TAG !! tag:a,2000:\n---\na: *r\n",
			want: "[\"\"]",
		},
		// The decoder reads the alias as the collection, so the text leaves
		// out the tag of the alias.
		"secondary tag on an alias of a tagged collection": {
			refs: "%TAG !! tag:x,2000:\n---\na: &x !!w [1, 2]\nr: &r !!u *x\n",
			src:  "a: *r\n",
			want: "!<tag:x,2000:w> [1, 2]",
		},
		"secondary tags on a chain of aliases of a collection": {
			refs: "%TAG !! tag:x,2000:\n---\na: &x\n  - 1\n  - 2\nb: &y !!u *x\nr: &r !!u *y\n",
			src:  "a: *r\n",
			want: "- 1\n- 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			verbatim := yaml.TagText(func(tk *token.Token) (string, bool) {
				if suffix, ok := strings.CutPrefix(tk.Value, "!e!"); ok {
					return "!<" + tc.prefix + suffix + ">", true
				}

				switch tk.Value {
				case "!!str":
					return "!<tag:yaml.org,2002:str>", true
				case "!!u", "!!w":
					return "!<tag:x,2000:" + strings.TrimPrefix(tk.Value, "!!") + ">", true
				}

				return "", false
			})

			dec := yaml.NewDecoder(
				strings.NewReader(tc.src),
				yaml.ReferenceReaders(strings.NewReader(tc.refs)),
				verbatim,
			)

			var got map[string]*bytesValue

			require.NoError(t, dec.Decode(&got))
			require.Contains(t, got, "a")
			assert.Equal(t, tc.want, got["a"].s)
		})
	}
}

func TestUnmarshalTextOfReferenceUndeclaredTagHandle(t *testing.T) {
	t.Parallel()

	// The text of a node of a reference document that an alias reads
	// lacks the %TAG directive of that document. The parse of the text
	// for an UnmarshalText or an UnmarshalJSON method takes the named
	// handle.
	const refs = "%TAG !e! tag:x,2000:\n---\nr: &r !e!x 1\n"

	var text map[string]textValue

	dec := yaml.NewDecoder(strings.NewReader("a: *r\n"), yaml.ReferenceReaders(strings.NewReader(refs)))
	require.NoError(t, dec.Decode(&text))
	assert.Equal(t, map[string]textValue{"a": {s: "1"}}, text)

	var raw map[string]pointedJSONKey

	dec = yaml.NewDecoder(
		strings.NewReader("a: *r\n"),
		yaml.ReferenceReaders(strings.NewReader(refs)),
		yaml.UseJSONUnmarshaler(),
	)
	require.NoError(t, dec.Decode(&raw))
	assert.Equal(t, map[string]pointedJSONKey{"a": `j:"1"`}, raw)
}

func TestUnmarshalerBytesHeadCommentBeforeFlowCollectionGroup(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines that a
	// flow collection keeps in its own comment group before its opening
	// bracket. A flow mapping keeps them there when it has no values.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"empty flow mapping": {
			src:  "v:\n  # h\n  {}\n",
			want: "# h\n  {}",
		},
		"flow sequence": {
			src:  "v:\n  # h\n  [1]\n",
			want: "# h\n  [1]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesStringTagKeepsText(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a scalar under "!!str"
	// double-quoted when its text differs from the string of the value
	// that the parser resolved. A "!!str" tag on an alias of a written
	// null under "!!str" writes the text of that null double-quoted.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"hexadecimal": {
			src:  "v: !!str 0x1\n",
			want: "!!str \"0x1\"",
		},
		"boolean": {
			src:  "v: !!str True\n",
			want: "!!str \"True\"",
		},
		"anchor under the tag": {
			src:  "v: !!str &a 0x1\n",
			want: "&a !!str \"0x1\"",
		},
		"text of the value": {
			src:  "v: !!str 1\n",
			want: "!!str 1",
		},
		"alias of a written null": {
			src:  "x: &x !!str ~\nv: !!str *x\n",
			want: "!!str \"~\"",
		},
		"alias of a written null in a mapping": {
			src:  "x: &x !!str ~\nv:\n  c: !!str *x\n",
			want: "c: !!str \"~\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalStringTagOnAliasOfNull(t *testing.T) {
	t.Parallel()

	// YAML refuses a tag on an alias. A "!!str" tag on an alias of a null
	// reads as "", as a null that the document leaves out under the tag
	// does. A struct reads it as a null.
	const src = "x: &x ~\nv: !!str *x\n"

	var got any

	require.NoError(t, yaml.Unmarshal([]byte(src), &got))
	assert.Equal(t, map[string]any{"x": nil, "v": ""}, got)

	var target struct{ V struct{ A int } }

	require.NoError(t, yaml.Unmarshal([]byte(src), &target))
	assert.Equal(t, 0, target.V.A)
}

func TestUnmarshalFloatTagQuotedLegacyOctal(t *testing.T) {
	t.Parallel()

	// A quoted number under "!!float" reads as the same number written
	// plain. Go-yaml reads 12.
	var got any

	require.NoError(t, yaml.Unmarshal([]byte("v: !!float \"012\"\n"), &got))
	assert.Equal(t, map[string]any{"v": float64(10)}, got)
}

func TestUnmarshalBinaryTagOnMapping(t *testing.T) {
	t.Parallel()

	var got any

	require.ErrorContains(
		t,
		yaml.Unmarshal([]byte("v: !!binary {b: 1}\n"), &got),
		"cannot unmarshal map[string]interface {} into Go value of type []uint8",
	)
}

func TestUnmarshalCollectionKeyIntoTypedMap(t *testing.T) {
	t.Parallel()

	type key = struct{ A int }

	// A typed map decodes the node of an explicit key. The parser puts a
	// "?" in front of a flow collection that is the implicit key of a flow
	// entry. So such a key decodes into an array key, and into a pointer
	// to a struct or an array.
	var flowArray map[[2]int]int

	require.NoError(t, yaml.Unmarshal([]byte("{[1, 2]: 3}\n"), &flowArray))
	assert.Equal(t, map[[2]int]int{{1, 2}: 3}, flowArray)

	var explicitArray map[[2]int]int

	require.NoError(t, yaml.Unmarshal([]byte("? [1, 2]\n: 3\n"), &explicitArray))
	assert.Equal(t, map[[2]int]int{{1, 2}: 3}, explicitArray)

	var structPointer map[*key]int

	require.NoError(t, yaml.Unmarshal([]byte("{{a: 1}: 1}\n"), &structPointer))
	require.Len(t, structPointer, 1)

	for k, v := range structPointer {
		assert.Equal(t, key{A: 1}, *k)
		assert.Equal(t, 1, v)
	}

	var arrayPointer map[*[2]int]int

	require.NoError(t, yaml.Unmarshal([]byte("? [1, 2]\n: 3\n"), &arrayPointer))
	require.Len(t, arrayPointer, 1)

	for k, v := range arrayPointer {
		assert.Equal(t, [2]int{1, 2}, *k)
		assert.Equal(t, 3, v)
	}
}

func TestCollectErrorsPathOfExplicitKey(t *testing.T) {
	t.Parallel()

	// The path names an explicit key by the text of its node, and not by
	// its "?" or the header of a block scalar. A key that is a collection
	// does not have a name.
	tcs := map[string]struct {
		input  string
		decode func(src []byte) error
		want   string
	}{
		"value of an explicit key": {
			input: "? a\n: [1]\n",
			decode: func(src []byte) error {
				var v map[string]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.a",
		},
		"explicit key": {
			input: "? x\n: 1\n",
			decode: func(src []byte) error {
				var v map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.x~",
		},
		"flow mapping key of a flow entry": {
			input: "{{a: x}: 1}\n",
			decode: func(src []byte) error {
				var v map[struct{ A int }]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.(unnamed)~.a",
		},
		"value of a flow mapping key": {
			input: "{{a: 1}: x}\n",
			decode: func(src []byte) error {
				var v map[struct{ A int }]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.(unnamed)",
		},
		"block mapping key without a value": {
			input: "? a:\n",
			decode: func(src []byte) error {
				var v map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.(unnamed)~",
		},
		"anchored sequence key under a tag": {
			input: "? !!seq &x [1]\n",
			decode: func(src []byte) error {
				var v map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.(unnamed)~",
		},
		"alias key to a mapping": {
			input: "- &x {a: 1}\n- ? *x\n",
			decode: func(src []byte) error {
				var v [2]map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$[1].(unnamed)~",
		},
		"literal key": {
			input: "? |\n  text\n",
			decode: func(src []byte) error {
				var v map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.text\n~",
		},
		"value of a folded key": {
			input: "? >-\n  a\n  b\n: x\n",
			decode: func(src []byte) error {
				var v map[string]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.a b",
		},
		"anchored literal key under a tag": {
			input: "? !!str &x |-\n  text\n",
			decode: func(src []byte) error {
				var v map[int]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.text~",
		},
		"empty literal key": {
			input: "? |\n: x\n",
			decode: func(src []byte) error {
				var v map[string]int

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.",
		},
		"alias key to a literal": {
			input: "a: &x |-\n  text\nb:\n  ? *x\n",
			decode: func(src []byte) error {
				var v struct{ B map[int]int }

				return yaml.UnmarshalWithOptions(src, &v, yaml.CollectErrors())
			},
			want: "$.b.text~",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, pathOf(tc.decode([]byte(tc.input))))
		})
	}
}

func TestCommentToMapLineCommentAfterHeadComment(t *testing.T) {
	t.Parallel()

	// The parser copy keeps the line comment of a value after its head
	// comment, in one group. It drops that comment only on the header line
	// of a block scalar. The text that an unmarshaler gets still writes it
	// there.
	tcs := map[string]struct {
		src  string
		want yaml.CommentMap
	}{
		"plain scalar": {
			src:  "k:\n  # c\n  a # v\nj: 1\n",
			want: yaml.CommentMap{"$.k": {yaml.HeadComment(" c"), yaml.LineComment(" v")}},
		},
		"block scalar": {
			src:  "k:\n  # c\n  | # v\n  lit\nj: 1\n",
			want: yaml.CommentMap{"$.k": {yaml.HeadComment(" c")}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yaml.CommentMap{}

			var v any

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &v, yaml.CommentToMap(got)))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesNullOfTagAtDocumentEnd(t *testing.T) {
	t.Parallel()

	// At the end of the document, the text that an unmarshaler gets leaves
	// out the null of a tag without content, also when the document holds
	// comments. Go-yaml writes "null" on a line of its own, where it reads
	// as a key without a value. The want field holds the text without
	// CommentToMap, and the wantComments field holds the text with it.
	tcs := map[string]struct {
		src          string
		want         string
		wantComments string
	}{
		"local tag": {
			src:          "v:\n  a: 1 # x\n  b: !t\n",
			want:         "a: 1 \nb: !t",
			wantComments: "a: 1 # x\nb: !t",
		},
		"string tag": {
			src:          "v:\n  a: 1 # x\n  b: !!str\n",
			want:         "a: 1 \nb: \"\"",
			wantComments: "a: 1 # x\nb: \"\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got, gotComments struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			require.NoError(
				t,
				yaml.UnmarshalWithOptions([]byte(tc.src), &gotComments, yaml.CommentToMap(yaml.CommentMap{})),
			)
			assert.Equal(t, tc.wantComments, gotComments.V.s)

			for _, text := range []string{got.V.s, gotComments.V.s} {
				var reread any

				require.NoError(t, yaml.Unmarshal([]byte(text), &reread))
				assert.Equal(t, want.V, reread)
			}
		})
	}
}

func TestUnmarshalerBytesTabsAndBlankLinesAfterColon(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the tabs, the line breaks,
	// and the blank lines after the colon of a pair. The value or the next
	// entry then starts on its own line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tab and blank line before the next entry": {
			src:  "v:\n  k: \t\n\n  j: 2\n",
			want: "k: null \t\n\nj: 2",
		},
		"blank line before the value": {
			src:  "v:\n  k:\n\n    1\n",
			want: "k:\n\n  1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalDuplicateKeyOfOneScalarValue(t *testing.T) {
	t.Parallel()

	// Two keys that differ only in their scalar form, such as 1 and 0x1,
	// are a duplicate key. Go-yaml keeps the later entry in an any value.
	const src = "1: a\n0x1: b\n"

	var got any

	require.ErrorContains(t, yaml.Unmarshal([]byte(src), &got), `mapping key "0x1" already defined at [1:1]`)

	var typed map[int]string

	require.ErrorContains(t, yaml.Unmarshal([]byte(src), &typed), `mapping key "0x1" already defined at [1:1]`)

	var allowed any

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &allowed, yaml.AllowDuplicateMapKey()))
	assert.Equal(t, map[string]any{"1": "b"}, allowed)
}

func TestUnmarshalerBytesLineCommentBeforeFlowMappingCommentLine(t *testing.T) {
	t.Parallel()

	// A line comment after the "{" or a "," of a flow mapping comes before
	// the comment lines above the next key in the text that an unmarshaler
	// gets.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"after the opening brace": {
			src:  "v: { # lc\n  # d\n  k: 1}\n",
			want: "{ # lc\n  # d\n  k: 1}",
		},
		"after a comma": {
			src:  "v: {j: 2, # lc\n  # d\n  k: 1}\n",
			want: "{j: 2, # lc\n  # d\n  k: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterFlowValueOnSeveralLines(t *testing.T) {
	t.Parallel()

	// Go-yaml's parser does not give any node the line comment after a
	// value of a flow sequence that spans lines, and go-yaml drops it. The
	// parser copy gives it to the value, and the text that an unmarshaler
	// gets writes it on the last line of the value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain scalar": {
			src:  "v: [\n  b\n  c # d\n  ]\n",
			want: "[\n  \"b c\" # d\n  ]",
		},
		"value of a single pair": {
			src:  "v: [\n  x: b\n  c # d\n  ]\n",
			want: "[\n  {x: \"b c\" # d\n  }]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestAliasBudgetTextOfValueWithoutAlias(t *testing.T) {
	t.Parallel()

	// The text of a value that the decoder does not read through an alias
	// charges only the aliases inside it.
	var plain struct{ A bytesValue }

	require.NoError(
		t,
		yaml.UnmarshalWithOptions(
			[]byte("a: [1, 2, 3, 4, 5, 6, 7, 8, 9]\n"),
			&plain,
			yaml.AliasBudget(math.MaxInt, 1, math.MaxInt),
		),
	)
	assert.Equal(t, "[1, 2, 3, 4, 5, 6, 7, 8, 9]", plain.A.s)

	const src = "x: &x [1,2]\na: [*x, 3]\n"

	// The text of the alias is the six bytes of "[1, 2]", out of the
	// eleven bytes of the whole text.
	var inside struct{ A bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &inside, yaml.AliasBudget(math.MaxInt, 6, math.MaxInt)))
	assert.Equal(t, "[[1, 2], 3]", inside.A.s)

	var past struct{ A bytesValue }

	err := yaml.UnmarshalWithOptions([]byte(src), &past, yaml.AliasBudget(math.MaxInt, 5, math.MaxInt))
	require.ErrorIs(t, err, yaml.ErrAliasBudget)
}

func TestUnmarshalerBytesAliasOfBlockScalarHeaderComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment after the
	// header of a block scalar of an anchor where the anchor puts it.
	// Go-yaml also writes an empty line in its place, so the value gains a
	// line break at its start.
	const src = "x: &x | # c\n  lit\nv:\n  a: *x\n"

	var got struct{ V bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
	assert.Equal(t, "a: | # c\n  lit\n", got.V.s)

	var reread any

	require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
	assert.Equal(t, map[string]any{"a": "lit\n"}, reread)
}

func TestUnmarshalerBytesTagLineCommentInFlow(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets keeps the line comment of a tag in
	// a flow collection. The comment of a tag without content follows the
	// value that the text writes for the tag. In an implicit key, it moves
	// past the colon after that value. In an explicit key, the text keeps
	// it before the colon. Under the "?" of an explicit key, the comment of
	// a tag above a node ends the line of the "?", and the tag moves to the
	// line of its node.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag above a flow sequence": {
			src:  "v:\n  a: [!!seq # c\n    [1]]\n",
			want: "a: [!!seq # c\n  [1]]",
		},
		"string tag without content": {
			src:  "v: [!!str # c\n  ]\n",
			want: "[!!str \"\" # c\n  ]",
		},
		"string tag without content before a colon": {
			src:  "v: {!!str # c\n  : 1}\n",
			want: "{!!str \"\": # c\n   1}",
		},
		"sequence tag of an explicit key": {
			src:  "v: {? !!seq # c\n : 1}\n",
			want: "{? !!seq [] # c\n : 1}",
		},
		"ordered mapping tag of an explicit key": {
			src:  "v: {? !!omap # c\n : 1}\n",
			want: "{? !!omap [] # c\n : 1}",
		},
		"tag above the node of an explicit key": {
			src:  "v: {? !!str # c\n    text : 1}\n",
			want: "{? # c\n    !!str text : 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

// Directive heads of the tests below. The first gives the "!!" handle a
// custom prefix, and the second gives a named handle the core prefix.
const (
	customSecondaryHead = "%TAG !! tag:a,2000:\n---\n"
	coreNamedHead       = "%TAG !e! tag:yaml.org,2002:\n---\n"
)

// unmarshalerTextAt decodes src into a map of [bytesValue]s and returns
// the text that the value at key gets. It checks that the copy reads that
// text as it reads the value at key in src.
func unmarshalerTextAt(t *testing.T, src, key string, opts ...yaml.DecodeOption) string {
	t.Helper()

	var texts map[string]bytesValue

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &texts, opts...))
	require.Contains(t, texts, key)

	var values map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(src), &values))

	var reread any

	require.NoError(t, yaml.Unmarshal([]byte(texts[key].s), &reread))
	assert.Equal(t, values[key], reread)

	return texts[key].s
}

// unmarshalerTextOfFirstM decodes src into a struct whose field M holds a
// slice of [bytesValue]s and returns the text that the first item gets.
// It checks that the copy reads that text as it reads the first item of
// m in src.
func unmarshalerTextOfFirstM(t *testing.T, src string, opts ...yaml.DecodeOption) string {
	t.Helper()

	var texts struct{ M []bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &texts, opts...))
	require.NotEmpty(t, texts.M)

	var values struct{ M []any }

	require.NoError(t, yaml.Unmarshal([]byte(src), &values))
	require.NotEmpty(t, values.M)

	var reread any

	require.NoError(t, yaml.Unmarshal([]byte(texts.M[0].s), &reread))
	assert.Equal(t, values.M[0], reread)

	return texts.M[0].s
}

func TestUnmarshalerBytesAnchorNameCommentAtFlowAlias(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment of the name of
	// the anchor of an alias where the alias starts. It does so inside a
	// flow collection and under the "?" of an explicit key. The flow text
	// of the anchor starts the next line at the column of the alias. An
	// implicit key sits on one line, so its text leaves the comment out.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"alias in a flow sequence": {
			src:  "x: &x # c\n  - 1\nv:\n  a: [*x]\n",
			want: "a: [ # c\n    [1]]",
		},
		"alias at the start of a line": {
			src:  "x: &x # c\n  - 1\nv:\n  a: [1,\n      *x]\n",
			want: "a: [1,\n    # c\n    [1]]",
		},
		"alias on the line after a comment": {
			src:  "x: &x # c\n  - 1\nv:\n  a: [ # d\n    *x]\n",
			want: "a: [ # d\n  # c\n  [1]]",
		},
		"alias under the ? of a block explicit key": {
			src:  "x: &x # c\n  - 1\nv:\n  ? *x\n  : 1\n",
			want: "? # c\n  [1]\n: 1",
		},
		"alias under the ? of a flow explicit key": {
			src:  "x: &x # c\n  - 1\nv: {? *x : 1}\n",
			want: "{? # c\n      [1]: 1}",
		},
		"explicit key in the flow text of an anchor": {
			src:  "x: &x # c\n  - 1\nm: &m\n  ? *x\n  : 1\nv: [*m]\n",
			want: "[{? # c\n    [1]: 1}]",
		},
		"implicit key in the flow text of an anchor": {
			src:  "x: &x # c\n  - 1\nm: &m\n  *x : 1\nv: [*m]\n",
			want: "[{[1]: 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, tc.src, "v", yaml.CommentToMap(yaml.CommentMap{}))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesPropsCommentInFlowAlias(t *testing.T) {
	t.Parallel()

	// The flow text of an anchor keeps the line comment of a tag and of
	// the name of each anchor inside it. The node starts the next line at
	// the column of the alias, or of an outer alias that lies further
	// right. Under the "?" of an explicit key, a scalar moves to the line
	// after the comment with its props. An implicit key leaves the comment
	// out.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag of the anchor": {
			src:  "x: &x !!seq # c\n  - 1\nv:\n  a: [*x]\n",
			want: "a: [!!seq # c\n    [1]]",
		},
		"name of an anchor inside the anchor": {
			src:  "x: &x\n  - &y # c\n    - 1\nv:\n  a: [*x]\n",
			want: "a: [[&y # c\n    [1]]]",
		},
		"alias in the flow text of an outer alias": {
			src:  "x: &x !!seq # c\n  - 1\ny: &y\n- *x\nv:\n  - - - a: [*y]\n",
			want: "- - - a: [[!!seq # c\n          [1]]]",
		},
		"scalar under the ? of an explicit key": {
			src:  "x: &x !!str # c\n  text\nv:\n  ? *x\n  : 1\n",
			want: "? # c\n  !!str text\n: 1",
		},
		"collection under the ? of a flow explicit key": {
			src:  "x: &x !!seq # c\n  - 1\nv: {? *x : 1}\n",
			want: "{? !!seq # c\n      [1]: 1}",
		},
		"explicit key of a mapping inside the anchor": {
			src:  "x: &x\n  ? &y # c\n    text\n  : 1\nv: [*x]\n",
			want: "[{? # c\n    &y text: 1}]",
		},
		"explicit key in the flow text of an anchor": {
			src:  "x: &x !!str # c\n  text\nm: &m\n  ? *x\n  : 1\nv: [*m]\n",
			want: "[{? # c\n    !!str text: 1}]",
		},
		"implicit key in the flow text of an anchor": {
			src:  "x: &x !!str # c\n  text\nm: &m\n  *x : 1\nv: [*m]\n",
			want: "[{!!str text: 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, tc.src, "v", yaml.CommentToMap(yaml.CommentMap{}))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesAnchorAfterTag(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes an anchor that follows a tag in
	// the place of the tag. It writes the tag in the place of the anchor. It
	// keeps the blanks and the line breaks around the two. The copy types the
	// scalar after the two by the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"scalar": {
			src:  "v: !t &x 1\n",
			want: "&x !t 1",
		},
		"blanks around the props": {
			src:  "v: !t  &x  1\n",
			want: "&x  !t  1",
		},
		"anchor on the line below the tag": {
			src:  "v: !t\n  &x 1\n",
			want: "&x\n  !t 1",
		},
		"flow text of an alias": {
			src:  "x: !t &x 1\nv: [*x]\n",
			want: "[!t 1]",
		},
		"explicit key": {
			src:  "v:\n  ? !t &x 1\n  : 2\n",
			want: "? &x !t 1\n: 2",
		},
		"explicit key with its node below the props": {
			src:  "v:\n  ? !t &x\n    1\n  : 2\n",
			want: "? \n  &x !t 1\n: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, tc.src, "v")
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("scalar reads as a string", func(t *testing.T) {
		t.Parallel()

		var got map[string]any

		require.NoError(t, yaml.Unmarshal([]byte("v: !t &x 1\n"), &got))
		assert.Equal(t, map[string]any{"v": "1"}, got)
	})
}

func TestUnmarshalerBytesTagBeforePlainScalarAfterComment(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a tag right before its plain
	// scalar when a comment stands between the two. An anchor after the tag
	// takes the place of the tag. The text does not move a tag that go-yaml
	// reserves, or a core tag that it writes in its "!!" form. A "!!" tag of
	// a %TAG line with a custom prefix moves in its verbatim form, also
	// before a number.
	tcs := map[string]struct {
		src   string
		want  string
		value any
	}{
		"tag and anchor": {
			src:   "v: !t &x # c\n  1\n",
			want:  "&x # c\n  !t 1",
			value: "1",
		},
		"tag": {
			src:   "v: !t # c\n  1\n",
			want:  "# c\n  !t 1",
			value: "1",
		},
		"secondary tag above a number under a custom prefix": {
			src:   customSecondaryHead + "v: !!int # c\n  12\n",
			want:  "# c\n  !<tag:a,2000:int> 12",
			value: "12",
		},
		"secondary tag above a quoted scalar under a custom prefix": {
			src:   customSecondaryHead + "v: !!int # c\n  '12'\n",
			want:  "!<tag:a,2000:int> # c\n  '12'",
			value: "12",
		},
		"reserved tag": {
			src:   "v: !!str # c\n  1\n",
			want:  "!!str # c\n  1",
			value: "1",
		},
		"reserved tag and anchor": {
			src:   "v: !!str &x # c\n  1\n",
			want:  "&x !!str # c\n  1",
			value: "1",
		},
		"flow text of an alias": {
			src:   "x: !t &x # c\n  1\nv: [*x]\n",
			want:  "[ # c\n    !t 1]",
			value: []any{"1"},
		},
		"verbatim core tag": {
			src:   "v: !<tag:yaml.org,2002:str> # c\n  1\n",
			want:  "!!str # c\n  1",
			value: "1",
		},
		"core tag of a named handle": {
			src:   coreNamedHead + "v: !e!str # c\n  1\n",
			want:  "!!str # c\n  1",
			value: "1",
		},
		"verbatim str tag above an integer under a custom prefix": {
			src:   customSecondaryHead + "v: !<tag:yaml.org,2002:str> # c\n  1\n",
			want:  "!!str # c\n  1",
			value: "1",
		},
		"verbatim str tag above a boolean under a custom prefix": {
			src:   customSecondaryHead + "v: !<tag:yaml.org,2002:str> # c\n  true\n",
			want:  "!!str # c\n  true",
			value: "true",
		},
		"verbatim binary tag above a plain string under a custom prefix": {
			src:   customSecondaryHead + "v: !<tag:yaml.org,2002:binary> # c\n  aGk=\n",
			want:  "!!binary # c\n  aGk=",
			value: []byte("hi"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, tc.src, "v", yaml.CommentToMap(yaml.CommentMap{}))
			assert.Equal(t, tc.want, got)

			var values map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &values))
			assert.Equal(t, tc.value, values["v"])
		})
	}
}

func TestUnmarshalerBytesCollectionTagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes an anchor after a
	// collection tag in the place of the tag, also across a comment. After
	// a sequence tag over an anchor without a node in a flow collection, it
	// writes "[]". An anchor without a node after such a tag in a block
	// collection holds a null, so the text leaves out the tag there
	// and writes "null" after the anchor.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"comment between the tag and the anchor": {
			src:  "v:\n  k: !!map # c\n    &k {a: 1}\n",
			want: "k: &k # c\n  !!map {a: 1}",
		},
		"verbatim sequence tag on a flow key without a colon": {
			src:  customSecondaryHead + "v: {!<tag:yaml.org,2002:seq> &x}\n",
			want: "{&x !!seq []: null}",
		},
		"verbatim sequence tag on a flow key before a colon": {
			src:  customSecondaryHead + "v: {!<tag:yaml.org,2002:seq> &x : c}\n",
			want: "{&x !!seq [] : c}",
		},
		"no node before the next key with a comment": {
			src:  "v:\n  k: !!seq &k # c\n  j: 1\n",
			want: "k: &k null # c\nj: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, tc.src, "v", yaml.CommentToMap(yaml.CommentMap{}))
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("anchor without a node holds a null", func(t *testing.T) {
		t.Parallel()

		var got map[string]any

		require.NoError(t, yaml.Unmarshal([]byte("k: !!map &k\nj: 1\n"), &got))
		assert.Equal(t, map[string]any{"k": nil, "j": uint64(1)}, got)
	})
}

func TestUnmarshalNullTagOnBlockMapping(t *testing.T) {
	t.Parallel()

	// A mapping under "!!null" fails with a type error, as a sequence
	// does. Its source type is a map and its target type is nil.
	var v any

	var typeErr *up.TypeError

	require.ErrorAs(t, yaml.Unmarshal([]byte("!!null &x\na: 1\n"), &v), &typeErr)
	assert.Nil(t, typeErr.DstType)
	assert.Equal(t, reflect.TypeFor[map[string]any](), typeErr.SrcType)
}

func TestUnmarshalerBytesFlowPairLineColumns(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets for the single pair of a flow
	// sequence starts each line of the pair past the column of its first
	// token. The lines keep their place relative to each other in each
	// group, so a block collection that an alias writes out keeps its
	// entries. A colon on a line of its own starts at the column of the
	// "?".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"props on the line below the ?": {
			src:  "m: [? &y\n   !t a\n  : b]\n",
			want: "? \n &y !t a\n: b",
		},
		"key on more lines": {
			src:  "m: [? &y\n   !t a\n    c\n  : b]\n",
			want: "? \n &y !t a\n  c\n: b",
		},
		"value on more lines": {
			src:  "m: [? &y\n   !t a\n  : b\n   c]\n",
			want: "? \n &y !t a\n: b\n c",
		},
		"alias of a block sequence in the value": {
			src:  "x: &x\n  - 1\n  - 2\nm: [? &y\n   !t a\n  : *x]\n",
			want: "? \n &y !t a\n:\n - 1\n - 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextOfFirstM(t, tc.src))
		})
	}
}

func TestUnmarshalerBytesAliasOfBlockScalarWithIndicator(t *testing.T) {
	t.Parallel()

	// An alias in a flow pair or a block collection can write out a block
	// scalar with an indentation indicator. The text that an unmarshaler
	// gets holds the value in double quotes. A scalar on a line of its own
	// starts past the column of the pair or the collection. The line comment
	// of the alias follows the quotes.
	tcs := map[string]struct {
		src     string
		want    string
		options []yaml.DecodeOption
	}{
		"value of a flow pair": {
			src:  "a: &a |1\n  x\nm: [? k\n  : *a]\n",
			want: "? k\n: \" x\\n\"\n",
		},
		"header on its own line in a flow pair": {
			src:  "a: &a\n  |1\n  x\nm: [? k\n  : *a]\n",
			want: "? k\n:\n \" x\\n\"\n",
		},
		"line comment of the alias in a flow pair": {
			src:     "a: &a |1\n  x\nm: [k: *a # c\n  ]\n",
			want:    "k: \" x\\n\" # c\n",
			options: []yaml.DecodeOption{yaml.CommentToMap(yaml.CommentMap{})},
		},
		"tagged alias behind the alias in a flow pair": {
			src:  "a: &a |1\n  x\nb: &b !t *a\nm: [? k\n  : *b]\n",
			want: "? k\n: \" x\\n\"\n",
		},
		"value in a block sequence": {
			src:  "a: &a |1\n  x\nm:\n- k: *a\n",
			want: "k: \" x\\n\"\n",
		},
		"header on its own line in a block sequence": {
			src:  "a: &a\n  |1\n  x\nm:\n- k: *a\n",
			want: "k:\n \" x\\n\"\n",
		},
		// The decoder reads the node of the anchor in place of the alias.
		"alias that is the entry": {
			src:  "a:\n  b: &a |1\n    x\nm:\n- *a\n",
			want: "\" x\\n\"\n",
		},
		"content of blanks in a flow pair": {
			src:  "a: &a |2\n    \nm: [k: *a]\n",
			want: "k: \"  \\n\"\n",
		},
		"content of blanks below its key in a flow pair": {
			src:  "a: &a |2\n    \nm: [k:\n  *a]\n",
			want: "k:\n \"  \\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextOfFirstM(t, tc.src, tc.options...))
		})
	}
}

func TestUnmarshalerBytesAliasOfBlanksWithIndicator(t *testing.T) {
	t.Parallel()

	// A block scalar with an indentation indicator can hold only blanks
	// past its indentation. The text of an alias writes the value in double
	// quotes, so the column of the alias does not change the blanks. A
	// no-break space is text, and the quotes escape it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"nested sequence": {
			src:  "a: &x |2\n    \nv:\n  - - *x\n  - 3\n",
			want: "- - \"  \\n\"\n- 3",
		},
		"alias on its own line in a sequence": {
			src:  "a: &x |2+\n    \nv:\n  -\n    *x\n  - 3\n",
			want: "-\n  \"  \\n\"\n- 3",
		},
		"alias on its own line in a nested mapping": {
			src:  "a: &x |2\n    \nv:\n  - a:\n      *x\n    b: 1\n",
			want: "- a:\n    \"  \\n\"\n  b: 1",
		},
		"alias left of its anchor": {
			src:  "z:\n    a: &x |2\n        \nv:\n  - *x\n  - 3\n",
			want: "- \"  \\n\"\n- 3",
		},
		"alias behind a tagged alias": {
			src:  "a: &x |2\n    \nb: &y !t *x\nv:\n  - - *y\n  - 3\n",
			want: "- - \"  \\n\"\n- 3",
		},
		"folded scalar": {
			src:  "a: &x >2\n    \n     \nv:\n  - - *x\n  - 3\n",
			want: "- - \"  \\n   \\n\"\n- 3",
		},
		"tab in the content": {
			src:  "a: &x |2\n   \t\nv:\n  - - *x\n  - 3\n",
			want: "- - \" \\t\\n\"\n- 3",
		},
		"short line before the blanks": {
			src:  "a: &x |2\n \n    \nv:\n  - - *x\n  - 3\n",
			want: "- - \"\\n  \\n\"\n- 3",
		},
		"empty lines alone past the indicator of the alias": {
			src:  "z:\n    a: &x |2+\n      \nv:\n  -\n    *x\n  - 3\n",
			want: "-\n  \"\\n\"\n- 3",
		},
		"empty lines alone left of the indicator of the alias": {
			src:  "a: &x |4+\n \nv:\n  - - *x\n  - 3\n",
			want: "- - \"\\n\"\n- 3",
		},
		"no-break spaces that fold to one line": {
			src:  "a: &x >2\n  \u00a0\n  \u00a0\nv:\n  - - *x\n  - 3\n",
			want: "- - \"\\u00a0 \\u00a0\\n\"\n- 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			got := unmarshalerTextAt(t, tc.src, "v")
			assert.Equal(t, tc.want, got)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesBlockScalarAtEndOfAnchor(t *testing.T) {
	t.Parallel()

	// The text of an anchor that ends with a block scalar leaves out the
	// indent of the line after the anchor. So an alias of it in a block
	// collection reads the content of the anchor and no more.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"indentation indicator": {
			src:  "m:\n  - &a |1\n     x\n  - *a\n",
			want: "- &a \"  x\\n\"\n- \"  x\\n\"\n",
		},
		"keep chomping": {
			src:  "m:\n  - &a |+\n     x\n\n  - *a\n  - 1\n",
			want: "- &a |+\n   x\n\n- |+\n     x\n\n- 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextAt(t, tc.src, "m"))
		})
	}
}

func TestUnmarshalerBytesAliasOfBlockScalarKeepsIndent(t *testing.T) {
	t.Parallel()

	// The text of a node after an anchor takes the indent of the token
	// before the anchor off each line. So a block scalar keeps the spaces
	// of its value. The decoder reads the entry of each sequence below as
	// the node of the anchor. Go-yaml reads each text as the document
	// reads the entry.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"keep chomping with a more indented blank line": {
			src:  "a: &a |+\n  x\n   \nm:\n  - *a\n",
			want: "|+\n  x\n   \n",
		},
		"more indented line": {
			src:  "a: &a |\n  x\n    y\nm:\n  - *a\n",
			want: "|\n  x\n    y\n",
		},
		"line comment after the anchor": {
			src:  "a: &a # c\n    |+\n  x\n   \nm:\n  - *a\n",
			want: "|+\n  x\n   \n",
		},
		"explicit key": {
			src:  "? &a |+\n  x\n   \n: v\nm:\n  - *a\n",
			want: "|+\n  x\n   \n",
		},
		"value of an anchored key": {
			src:  "&k k: &a |+\n  x\n   \nm:\n  - *a\n",
			want: "|+\n  x\n   \n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextOfFirstM(t, tc.src)
			assert.Equal(t, tc.want, got)

			var values struct{ M []any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &values))

			var upstream any

			require.NoError(t, up.Unmarshal([]byte(got), &upstream))
			assert.Equal(t, values.M[0], upstream)
		})
	}
}

func TestUnmarshalerBytesTagAboveExplicitKeyNode(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a tag that ends the line of
	// the "?" of an explicit key on the line of the node. An anchor after
	// the tag moves with it and comes first. The text keeps a comment line
	// between the tag and an anchor above the node.
	t.Run("flow pair", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			src  string
			want string
		}{
			"tag": {
				src:  "m: [? !t\n  a\n  : b]\n",
				want: "? \n !t a\n: b",
			},
			"tag and anchor": {
				src:  "m: [? !t &x\n  a\n  : b]\n",
				want: "? \n &x !t a\n: b",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.Equal(t, tc.want, unmarshalerTextOfFirstM(t, tc.src))
			})
		}
	})

	t.Run("flow mapping", func(t *testing.T) {
		t.Parallel()

		got := unmarshalerTextAt(t, "a: {? !!str\n      text : 1}\n", "a")
		assert.Equal(t, "{? \n      !!str text : 1}", got)
	})

	t.Run("comment line between the tag and the anchor", func(t *testing.T) {
		t.Parallel()

		src := "v:\n  ? !t\n    # c\n    &k\n    a\n  : 1\n"
		got := unmarshalerTextAt(t, src, "v", yaml.CommentToMap(yaml.CommentMap{}))
		assert.Equal(t, "? \n  # c\n\n  &k !t a\n: 1", got)
	})
}

func TestUnmarshalerBytesAnchoredSecondaryTagWithoutContent(t *testing.T) {
	t.Parallel()

	// An anchor before a secondary scalar tag without content writes the
	// default value of the tag after the tag in the text of the single
	// pair of a flow sequence. An anchor of a null key without a colon
	// writes "null" after its name.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"null tag": {
			src:  "m: [? &y !!null\n  : b]\n",
			want: "? &y !!null null\n: b",
		},
		"str tag": {
			src:  "m: [? &y !!str\n  : b]\n",
			want: "? &y !!str \"\"\n: b",
		},
		"explicit key without a colon": {
			src:  "m: [? &y !!null]\n",
			want: "? &y !!null null\n: null",
		},
		"anchor of a null key above a tag": {
			src:  "m: [? &y\n   !t\n  ]\n",
			want: "? \n &y null\n: null\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextOfFirstM(t, tc.src))
		})
	}
}

func TestUnmarshalSecondaryTagUnderCustomPrefix(t *testing.T) {
	t.Parallel()

	// Under a %TAG line that gives "!!" a custom prefix, a collection
	// under a "!!" tag decodes as it does without the tag, also through an
	// alias. A scalar under such a tag reads as a string, and a null reads
	// as "".
	tcs := map[string]struct {
		input  string
		decode func(src []byte, unmarshal func([]byte, any) error) (any, error)
		want   any
	}{
		"alias of an anchored flow sequence": {
			input:  customSecondaryHead + "a: &a !!x [a]\ne: *a\n",
			decode: entryOf[any],
			want:   []any{"a"},
		},
		"block mapping": {
			input:  customSecondaryHead + "e: !!x\n  k: 1\n",
			decode: entryOf[any],
			want:   map[string]any{"k": uint64(1)},
		},
		"integer": {
			input:  customSecondaryHead + "e: !!int 1\n",
			decode: entryOf[any],
			want:   "1",
		},
		"null into an interface": {
			input:  customSecondaryHead + "e: !!x\n",
			decode: entryOf[any],
			want:   "",
		},
		"null into a string": {
			input:  customSecondaryHead + "e: !!x\n",
			decode: entryOf[string],
			want:   "",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.decode([]byte(tc.input), yaml.Unmarshal)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesSecondaryTagWithoutNode(t *testing.T) {
	t.Parallel()

	// Under a %TAG line that gives "!!" a custom prefix, the text that an
	// unmarshaler gets writes "" after the verbatim form of a "!!" tag
	// without a node. It writes an anchor before the tag, at the column of
	// a tag on the same line. The text holds "" alone in place of a "!!"
	// tag other than the name of a core scalar type. An explicit key
	// without a value in a flow sequence gets "null" after its colon.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"explicit key": {
			src:  "v:\n  ? !!int\n  : 1\n",
			want: "? !<tag:a,2000:int> \"\"\n: 1",
		},
		"anchored explicit key": {
			src:  "v:\n  ? &x !!int\n  : 1\n",
			want: "? &x !<tag:a,2000:int> \"\"\n: 1",
		},
		"explicit key with blanks after an anchor": {
			src:  "v:\n  ? !!int &x  \n  c: 1\n",
			want: "? &x !<tag:a,2000:int> \"\"  \n: null\nc: 1",
		},
		"explicit key under a tag that names no scalar type": {
			src:  "v:\n  ? !!seq\n  : 1\n",
			want: "? \"\"\n: 1",
		},
		"explicit key without a value in a flow sequence": {
			src:  "v: [? !!int\n  ]\n",
			want: "[{? !<tag:a%2C2000:int> \"\"\n    : null  }]",
		},
		"alias of an explicit key with the tag before the anchor": {
			src:  "x:\n  ? !!int &x\n  : 1\nv:\n  b: *x\n",
			want: "b: !<tag:a,2000:int> \"\"",
		},
		"value": {
			src:  "v:\n  a: !!int\n  b: 1\n",
			want: "a: !<tag:a,2000:int> \"\"\nb: 1",
		},
		"flow sequence entry": {
			src:  "v: [!!int ]\n",
			want: "[!<tag:a%2C2000:int> \"\" ]",
		},
		"anchored sequence entry": {
			src:  "v:\n  - &x !!int\n",
			want: "- &x !<tag:a,2000:int> \"\"",
		},
		"implicit key": {
			src:  "v:\n  !!int : 1\n",
			want: "!<tag:a,2000:int> \"\" : 1",
		},
		"anchored implicit key": {
			src:  "v:\n  &x !!int : 1\n",
			want: "&x !<tag:a,2000:int> \"\" : 1",
		},
		"implicit key with blanks between the tag and the anchor": {
			src:  "v:\n  a:\n  !!int  &x : 1\n",
			want: "a: null\n&x !<tag:a,2000:int> \"\" : 1",
		},
		"value under a tag that names no scalar type": {
			src:  "v:\n  a: !!seq\n  b: 1\n",
			want: "a: \"\"\nb: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, customSecondaryHead+tc.src, "v")
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("explicit key reads as an empty string", func(t *testing.T) {
		t.Parallel()

		var got map[string]any

		require.NoError(t, yaml.Unmarshal([]byte(customSecondaryHead+"v:\n  ? !!int\n  : 1\n"), &got))
		assert.Equal(t, map[string]any{"v": map[string]any{"": uint64(1)}}, got)
	})
}

func TestUnmarshalerBytesOtherTagWithoutNode(t *testing.T) {
	t.Parallel()

	// A %TAG line that gives "!!" a custom prefix does not change the text
	// of a tag of another handle without a node. An entry of a block
	// collection under a string tag gets "" in place of the tag, and an
	// implicit key keeps the string tag before the "".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"explicit key with an anchor after a tab": {
			src:  "v:\n  ? !t\t&x\n  : 1\n",
			want: "? &x null\n: 1",
		},
		"explicit key": {
			src:  "v:\n  ? !t\n  : 1\n",
			want: "? !t\n: 1",
		},
		"explicit key under a str tag": {
			src:  "v:\n  ? !<tag:yaml.org,2002:str>\n  : 1\n",
			want: "? !!str\n: 1",
		},
		"alias of an explicit key": {
			src:  "x:\n  ? !t &x\n  : 1\nv:\n  b: *x\n",
			want: "b: null",
		},
		"value": {
			src:  "v:\n  a: !t\n",
			want: "a: !t",
		},
		"sequence entry under a str tag": {
			src:  "v:\n  - !<tag:yaml.org,2002:str>\n",
			want: "- \"\"",
		},
		"implicit key": {
			src:  "v:\n  !t : 1\n",
			want: "? !t\n: 1",
		},
		"implicit key under a str tag": {
			src:  "v:\n  !<tag:yaml.org,2002:str> : 1\n",
			want: "!!str \"\" : 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := unmarshalerTextAt(t, customSecondaryHead+tc.src, "v")
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesStringTagWithoutNode(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "" in place of a string tag
	// of a node without content. A block key is the exception, and it
	// keeps the tag in its "!!str" form. An anchor stands before the "".
	// Inside the value, an alias of a null under a string tag writes ""
	// without the anchor and the tag, also in the flow text of its anchor.
	// A value that is itself the alias of an anchor after the tag keeps
	// the anchor before the "".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"explicit key under !!str": {
			src:  "v:\n  ? !!str\n  : 1\n",
			want: "? !!str\n: 1",
		},
		"explicit key under a verbatim str tag": {
			src:  "v:\n  ? !<tag:yaml.org,2002:str>\n  : 1\n",
			want: "? !!str\n: 1",
		},
		"explicit key under a str tag of a named handle": {
			src:  coreNamedHead + "v:\n  ? !e!str\n  : 1\n",
			want: "? !!str\n: 1",
		},
		"anchored explicit key under a verbatim str tag": {
			src:  "v:\n  ? &x !<tag:yaml.org,2002:str>\n  : 1\n",
			want: "? &x \"\"\n: 1",
		},
		"alias of an explicit key with the tag before the anchor": {
			src:  "x:\n  ? !!str &x\n  : 1\nv: *x\n",
			want: "&x \"\"",
		},
		"value under a verbatim str tag": {
			src:  "v:\n  a: !<tag:yaml.org,2002:str>\n",
			want: "a: \"\"",
		},
		"anchored entry under a str tag of a named handle": {
			src:  coreNamedHead + "v:\n  - &x !e!str\n",
			want: "- &x \"\"",
		},
		"value under !!str before a key": {
			src:  "v:\n  a: !!str\n  b: 1\n",
			want: "a: \"\"\nb: 1",
		},
		"entry under !!str before an entry": {
			src:  "v:\n  - !!str\n  - 1\n",
			want: "- \"\"\n- 1",
		},
		"alias of a null under !!str": {
			src:  "x: &x !!str\nv:\n  b: *x\n",
			want: "b: \"\"",
		},
		"alias of a null under !!str in a flow sequence": {
			src:  "x: &x !!str\nv: [*x]\n",
			want: "[\"\"]",
		},
		"alias of a null under a verbatim str tag in a flow sequence": {
			src:  "x: &x !<tag:yaml.org,2002:str>\nv: [*x]\n",
			want: "[\"\"]",
		},
		"flow sequence entry": {
			src:  "v: [!<tag:yaml.org,2002:str>, b]\n",
			want: "[\"\", b]",
		},
		"anchored flow mapping value": {
			src:  coreNamedHead + "v: {k: &x !e!str}\n",
			want: "{k: &x \"\"}",
		},
		"flow sequence entry with an anchor after the tag": {
			src:  "v: [!<tag:yaml.org,2002:str> &x]\n",
			want: "[&x \"\"]",
		},
		"explicit key in a flow sequence": {
			src:  "v: [? !<tag:yaml.org,2002:str>]\n",
			want: "[{? \"\" : null}]",
		},
		"key of a block mapping in the flow text of an alias": {
			src:  "x: &r\n  ? !!str &x\n  : 1\nv:\n  a: [*r]\n",
			want: "a: [{&x \"\": 1}]",
		},
		"key under a custom prefix in the flow text of an alias": {
			src:  customSecondaryHead + "x: &r\n  ? !!int &x\n  : 1\nv:\n  a: [*r]\n",
			want: "a: [{&x \"\": 1}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextAt(t, tc.src, "v"))
		})
	}
}

func TestUnmarshalerBytesBinaryTagWithoutContent(t *testing.T) {
	t.Parallel()

	// The decoder reads a !!binary tag without content as empty bytes. The
	// text that an unmarshaler gets writes "" after the tag, with each
	// anchor of the node before the tag. An alias of the node leaves out
	// its anchors. So the text reads as the document reads the value, and
	// go-yaml reads it too.
	tcs := map[string]struct {
		src      string
		want     string
		comments bool
	}{
		"whole value": {
			src:  "v: !!binary\n",
			want: "!!binary \"\"",
		},
		"mapping value at the end of the text": {
			src:  "v:\n  k: !!binary\n",
			want: "k: !!binary \"\"",
		},
		"mapping value before an entry": {
			src:  "v:\n  k: !!binary\n  b: 2\n",
			want: "k: !!binary \"\"\nb: 2",
		},
		"anchor after the tag": {
			src:  "v:\n  k: !!binary &x\n  b: 2\n",
			want: "k: &x !!binary \"\"\nb: 2",
		},
		"anchor before the tag": {
			src:  "v:\n  k: &x !!binary\n  b: 2\n",
			want: "k: &x !!binary \"\"\nb: 2",
		},
		"anchor below the tag": {
			src:  "v:\n  k: !!binary\n    &x\n  b: 2\n",
			want: "k:     &x !!binary \"\"\nb: 2",
		},
		"line comment after the anchor": {
			comments: true,
			src:      "v:\n  - !!binary &x # c\n  - 2\n",
			want:     "- &x !!binary \"\" # c\n- 2",
		},
		"verbatim tag at the end of a sequence": {
			src:  "v:\n  - !<tag:yaml.org,2002:binary>\n",
			want: "- !!binary \"\"",
		},
		"tag of a named handle": {
			src:  coreNamedHead + "v:\n  k: !e!binary &x\n",
			want: "k: &x !!binary \"\"",
		},
		"explicit key": {
			src:  "v:\n  ? !!binary\n  : 1\n",
			want: "? !!binary \"\"\n: 1",
		},
		"explicit key without a colon": {
			src:  "v:\n  ? !!binary\n  ? b\n",
			want: "? !!binary \"\"\n: null\n? b\n: null",
		},
		"anchored explicit key": {
			src:  "v:\n  ? &x !!binary\n  : 1\n",
			want: "? &x !!binary \"\"\n: 1",
		},
		"alias before an entry": {
			src:  "a: !!binary &x\nv:\n  k: *x\n  b: 2\n",
			want: "k: !!binary \"\"\nb: 2",
		},
		"alias in a flow sequence": {
			src:  "a: &x !!binary\nv: [*x]\n",
			want: "[!!binary \"\"]",
		},
		"alias in a flow mapping": {
			src:  "a: &x !!binary\nv: {k: *x}\n",
			want: "{k: !!binary \"\"}",
		},
		"alias in a flow mapping of an anchor after the tag": {
			src:  "a: !!binary &x\nv: {k: *x}\n",
			want: "{k: !!binary \"\"}",
		},
		"alias under a local tag in a flow sequence": {
			src:  "a: &x !!binary\nv: [!t *x]\n",
			want: "[ !!binary \"\"]",
		},
		"alias of a block mapping in a flow sequence": {
			src:  "a: &x\n  k: !!binary\nv: [*x, 1]\n",
			want: "[{k: !!binary \"\"}, 1]",
		},
		"alias on an explicit key": {
			src:  "a: &x !!binary\nv:\n  ? *x\n  : 1\n  b: 2\n",
			want: "? !!binary \"\"\n: 1\nb: 2",
		},
		"alias under a local tag of a commented anchor on an explicit key": {
			comments: true,
			src:      "a: !!binary &x # c\nv:\n  ? !t *x\n  : 1\n",
			want:     "? !!binary \"\"\n: 1",
		},
		"alias under a local tag on an implicit key": {
			src:  "a: &x !!binary\nv:\n  !t *x : 1\n",
			want: "!!binary \"\" : 1",
		},
		"alias on a key before a block scalar": {
			src:  "a: &x !!binary\nv:\n  *x : |\n    s\n",
			want: "? !!binary \"\" #\n: |\n  s\n",
		},
		"explicit key before a block scalar": {
			src:  "v:\n  ? !!binary\n  : |\n    s\n",
			want: "? !!binary \"\" #\n: |\n  s\n",
		},
		"anchored explicit key before a block scalar": {
			src:  "v:\n  ? &x !!binary\n  : |\n    s\n",
			want: "? &x !!binary \"\" #\n: |\n  s\n",
		},
		"explicit key before an alias of a block scalar": {
			src:  "s: &s |\n  s\nv:\n  ? !!binary\n  : *s\n  b: 1\n",
			want: "? !!binary \"\" #\n: |\n  s\nb: 1",
		},
		"explicit key before an alias of a block scalar in a flow mapping": {
			src:  "s: &s |\n  s\nv: {? !!binary\n    : *s}\n",
			want: "{? !!binary \"\"\n    : \"s\\n\"}",
		},
		"explicit key before a block scalar in a sequence": {
			src:  "v:\n  - ? !!binary\n    : |\n      s\n    b: 1\n  - 1\n",
			want: "- ? !!binary \"\" #\n  : |\n    s\n  b: 1\n- 1",
		},
		"explicit key with a comment before a block scalar": {
			comments: true,
			src:      "v:\n  ? !!binary # c\n  : |\n    s\n",
			want:     "? !!binary \"\" # c\n: |\n  s\n",
		},
		"comment line below an explicit key before a block scalar": {
			comments: true,
			src:      "v:\n  ? !!binary\n  # c\n  : |\n    s\n",
			want:     "? !!binary \"\"\n# c\n: |\n  s\n",
		},
		"alias on an explicit key before a block scalar": {
			src:  "a: &x !!binary\nv:\n  ? *x\n  : |\n    s\n",
			want: "? !!binary \"\" #\n: |\n  s\n",
		},
		"alias of an anchor after the tag on an explicit key before a block scalar": {
			src:  "a: !!binary &x\nv:\n  ? *x\n  : |\n    s\n",
			want: "? !!binary \"\" #\n: |\n  s\n",
		},
		"alias with a comment on an explicit key before a block scalar": {
			comments: true,
			src:      "a: &x !!binary\nv:\n  ? *x # c\n  : |\n    s\n",
			want:     "? !!binary \"\" # c\n: |\n  s\n",
		},
		"alias of a string tag on an explicit key before a block scalar": {
			src:  "a: &x !!str\nv:\n  ? *x\n  : |\n    s\n",
			want: "? \"\" #\n: |\n  s\n",
		},
		"string alias of a number on an explicit key before a block scalar": {
			src:  "a: &x 12\nv:\n  ? !!str *x\n  : |\n    s\n",
			want: "? !!str \"12\" #\n: |\n  s\n",
		},
		"binary alias of a string tag without content": {
			src:  "a: [&x !!str ]\nv:\n  k: !!binary *x\n",
			want: "k: !!binary \"\"",
		},
		"value under a custom prefix": {
			src:  customSecondaryHead + "v:\n  a: &x !<tag:yaml.org,2002:binary>\n  b: 1\n",
			want: "a: &x !!binary \"\"\nb: 1",
		},
		"chain of tagged aliases under a custom prefix": {
			src:  customSecondaryHead + "a: &x !<tag:yaml.org,2002:binary>\nb: &z !!u *x\nv: !!u *z\n",
			want: "!!binary \"\"",
		},
		"alias in a flow sequence under a custom prefix": {
			src:  customSecondaryHead + "a: &x !<tag:yaml.org,2002:binary>\nv: [*x]\n",
			want: "[!!binary \"\"]",
		},
		"anchor below the tag in a flow sequence under a custom prefix": {
			src:  customSecondaryHead + "v: [!<tag:yaml.org,2002:binary>\n  &x ]\n",
			want: "[&x\n  !!binary \"\" ]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var doc map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &doc))

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			got := unmarshalerTextAt(t, tc.src, "v", opts...)
			assert.Equal(t, tc.want, got)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got), &stock))
			assert.Equal(t, doc["v"], stock)
		})
	}
}

func TestUnmarshalerBytesVerbatimCoreTag(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the "!!" shorthand of a
	// verbatim core tag, also in the flow text of an alias. A string tag
	// of an implicit key without content gets "" after the shorthand,
	// unless the value of the key is a block scalar. The shorthand names the
	// core tag also under a document line that gives "!!" a custom prefix,
	// because the text does not hold that line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"value": {
			src:  "v:\n  a: !<tag:yaml.org,2002:int> 3\n",
			want: "a: !!int 3",
		},
		"flow sequence entry": {
			src:  "v: [!<tag:yaml.org,2002:int> 3]\n",
			want: "[!!int 3]",
		},
		"flow text of an alias": {
			src:  "x: &x\n  k: !<tag:yaml.org,2002:str> 3\nv: [*x]\n",
			want: "[{k: !!str 3}]",
		},
		"implicit key under a str tag": {
			src:  "v:\n  !<tag:yaml.org,2002:str> : 1\n",
			want: "!!str \"\" : 1",
		},
		"implicit key before a block scalar": {
			src:  "v:\n  !<tag:yaml.org,2002:str> : |\n    x\n",
			want: "!!str : |\n  x\n",
		},
		"value under a custom prefix": {
			src:  customSecondaryHead + "v:\n  a: !<tag:yaml.org,2002:int> 3\n",
			want: "a: !!int 3",
		},
		"flow sequence entry under a custom prefix": {
			src:  customSecondaryHead + "v: [!<tag:yaml.org,2002:int> 3]\n",
			want: "[!!int 3]",
		},
		"named handle under a custom prefix": {
			src:  "%TAG !! tag:a,2000:\n%TAG !e! tag:yaml.org,2002:\n---\nv:\n  a: !e!int 3\n",
			want: "a: !!int 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshalerTextAt(t, tc.src, "v"))
		})
	}
}

func TestUnmarshalTagAndAnchorUpstream(t *testing.T) {
	t.Parallel()

	// Go-yaml reads a plain scalar after a tag that it does not reserve by
	// its form when an anchor or a comment stands between the two. It
	// refuses a collection tag before an anchor, and an anchor before a
	// secondary tag without content above a colon.
	values := map[string]struct {
		src  string
		want any
	}{
		"tag before an anchor": {
			src:  "v: !t &x 1\n",
			want: map[string]any{"v": uint64(1)},
		},
		"tag before a comment": {
			src:  "v: !t # c\n  1\n",
			want: map[string]any{"v": uint64(1)},
		},
		"anchor before a mapping tag above the next key": {
			src:  "v:\n  k: &k !!map\n  j: 1\n",
			want: map[string]any{"v": map[string]any{"k": map[string]any{"j": uint64(1)}}},
		},
	}

	for name, tc := range values {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, up.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	errs := map[string]struct {
		src string
		err string
	}{
		"sequence tag before an anchor": {
			src: "k: !!seq &k\n  - 1\n",
			err: "value is not allowed in this context",
		},
		"mapping tag before an anchor": {
			src: "k: !!map &k\n  a: 1\n",
			err: "could not find map",
		},
		"mapping tag before an anchor above the next key": {
			src: "k: !!map &k\nj: 1\n",
			err: "could not find map",
		},
		"anchor before a null tag above a colon": {
			src: "? &y !!null\n: b\n",
			err: "could not find anchor value",
		},
	}

	for name, tc := range errs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.ErrorContains(t, up.Unmarshal([]byte(tc.src), &got), tc.err)
		})
	}
}

func TestUnmarshalerBytesVerbatimTagInFlow(t *testing.T) {
	t.Parallel()

	// Inside a flow collection, the text that an unmarshaler gets writes a
	// verbatim tag outside the core schema with "%2C" for each ",".
	// Go-yaml's scanner ends a tag at a "," there, so it refuses the tag
	// with a ",". Go-yaml reads each text as the document reads the value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag of one prefix": {
			src:  "v: [!<tag:example.com,2000:x> foo]\n",
			want: "[!<tag:example.com%2C2000:x> foo]",
		},
		"tags of one prefix": {
			src:  "v: [!<tag:a,b:x> 1, !<tag:a,b:y> 2]\n",
			want: "[!<tag:a%2Cb:x> 1, !<tag:a%2Cb:y> 2]",
		},
		"bang after the comma": {
			src:  "v: [!<tag:a,b!c> foo]\n",
			want: "[!<tag:a%2Cb!c> foo]",
		},
		"tags of two prefixes": {
			src:  "v: [!<tag:a,b:x> 1, !<tag:c,d:y> 2]\n",
			want: "[!<tag:a%2Cb:x> 1, !<tag:c%2Cd:y> 2]",
		},
		"document with a tag directive": {
			src:  "%TAG !e! tag:e.com,2000:\n---\nv: [!<tag:a,b:x> foo]\n",
			want: "[!<tag:a%2Cb:x> foo]",
		},
		"nothing after the last comma": {
			src:  "v: [!<tag:a,> foo]\n",
			want: "[!<tag:a%2C> foo]",
		},
		"bracket in the rest of the tag": {
			src:  "v: [!<tag:a,b]x> foo]\n",
			want: "[!<tag:a%2Cb]x> foo]",
		},
		"bracket in the prefix": {
			src:  "v: [!<tag:a]b,x> foo]\n",
			want: "[!<tag:a]b%2Cx> foo]",
		},
		"outside a flow collection": {
			src:  "v: !<tag:a,b:x> foo\n",
			want: "!<tag:a,b:x> foo",
		},
		"anchor of an alias key outside a flow collection": {
			src:  "x: &k !<tag:a,b:x> foo\nv:\n  *k : 1\n",
			want: "!<tag:a,b:x> foo: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalTimestampFormsIntoTime(t *testing.T) {
	t.Parallel()

	west := time.FixedZone("", -5*60*60)
	east := time.FixedZone("", 5*60*60)

	// Text in a time.Time reads each form of the YAML timestamp type, as a
	// value under !!timestamp does. Go-yaml reads these forms as the zero
	// time.
	tcs := map[string]struct {
		want  time.Time
		input string
	}{
		"space separated": {
			input: "2001-12-14 21:59:43.10 -5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"zone after a space-separated time": {
			input: "2001-12-14 21:59:43.10-05:00",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"zone of hours only": {
			input: "2001-12-14T21:59:43.10+05",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, east),
		},
		"one-digit zone": {
			input: "2001-12-14T21:59:43.10-5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"tab before the zone": {
			input: "2001-12-14T21:59:43.10\t-5",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"time after t without a zone": {
			input: "2001-12-14T21:59:43",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 0, time.UTC),
		},
		"fraction point without digits": {
			input: "2001-12-14T21:59:43.",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 0, time.UTC),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ P time.Time }

			require.NoError(t, yaml.Unmarshal([]byte("p: "+tc.input+"\n"), &got))
			assert.True(t, tc.want.Equal(got.P), "got %v, want %v", got.P, tc.want)

			_, gotOffset := got.P.Zone()
			_, wantOffset := tc.want.Zone()
			assert.Equal(t, wantOffset, gotOffset)
		})
	}
}

func TestUnmarshalerBytesEmptyKeyAfterIndicator(t *testing.T) {
	t.Parallel()

	// The "null" that takes the place of an empty block key follows a "-"
	// or the colon of an explicit key on its line. Go-yaml refuses the
	// colon there.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"after a dash": {
			src:  "- : 1\n",
			want: "- null: 1",
		},
		"after the colon of an explicit key": {
			src:  "? a\n: : 1\n",
			want: "? a\n: null: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesFlowKeyAboveColon(t *testing.T) {
	t.Parallel()

	// A flow mapping can put the colon of a scalar key on a later line. The
	// text that an unmarshaler gets then writes the colon right after the
	// key. A line comment of the key and comment lines before the colon
	// follow the colon. The value starts its line at the indent of the colon
	// line. A "<<" key keeps its colon on the later line, where the colon
	// does not make it a merge key. The text keeps comment lines before the
	// colon of an empty key of a flow sequence above the "null" of the key.
	// Upstream marks the rows whose text go-yaml reads as the document reads
	// the value.
	tcs := map[string]struct {
		comments bool
		src      string
		want     string
		upstream bool
	}{
		"merge key": {
			src:  "v: {<<\n  : 1}\n",
			want: "{<<\n  : 1}",
		},
		"plain key with a line comment": {
			comments: true,
			src:      "v: {a # c\n  : 1}\n",
			want:     "{a: # c\n   1}",
			upstream: true,
		},
		"quoted key with a line comment": {
			comments: true,
			src:      "v: {'a' # c\n  : 1}\n",
			want:     "{'a': # c\n   1}",
			upstream: true,
		},
		"merge key with a line comment": {
			comments: true,
			src:      "v: {<< # c\n  : 1}\n",
			want:     "{<< # c\n  : 1}",
		},
		"plain key above comment lines": {
			comments: true,
			src:      "v: {a\n  # c\n  : 1}\n",
			want:     "{a:\n  # c\n   1}",
			upstream: true,
		},
		"merge key above comment lines": {
			comments: true,
			src:      "v: {<<\n  # c\n  : 1}\n",
			want:     "{<<\n  # c\n  : 1}",
		},
		"empty key of a flow sequence below comment lines": {
			comments: true,
			src:      "v: [\n  # c\n  : a]\n",
			want:     "[\n  # c\n  {null: a}]",
			upstream: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			if !tc.upstream {
				return
			}

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesExplicitKeyBlanksBeforeColonLine(t *testing.T) {
	t.Parallel()

	// Spaces or a tab can end the line of an explicit key. The colon of the
	// key then keeps the column where the document puts it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"spaces": {
			src:  "w:\n  v:\n    a: 0\n    ? k   \n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? k   \n  : 1\nu: 2",
		},
		"tab": {
			src:  "w:\n  v:\n    a: 0\n    ? k\t\n    : 1\n  u: 2\n",
			want: "v:\n  a: 0\n  ? k\t\n  : 1\nu: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got map[string]bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got["w"].s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got["w"].s), &reread))
			assert.Equal(t, want["w"], reread)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterAliasOfNode(t *testing.T) {
	t.Parallel()

	// With comments, the line comment after an alias follows the tag, the
	// dash, or the colon before a block value of the anchor. Under the "?"
	// of an explicit key in a flow mapping, the colon line keeps the indent
	// of the colon. A key in a flow collection without a colon writes the
	// colon and the null before the comment. After a quoted scalar or a
	// flow collection, the comment keeps its line break, so the next entry
	// keeps its own line. The flow text of an anchor and an implicit key of
	// a flow mapping leave the comment out, because each sits on one line.
	// When the anchor holds a tagged alias of a block value, the comment
	// follows the header or the colon, as it does after an alias of the
	// block value itself.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag": {
			src:  "x: &x !!map\n  a: 1\nv:\n  - *x # d\n  - e\n",
			want: "- !!map # d\n  a: 1\n- e",
		},
		"dash": {
			src:  "x: &x\n  - 1\nv:\n  - *x # d\n  - e\n",
			want: "- # d\n  - 1\n- e",
		},
		"colon": {
			src:  "x: &x\n  a: 1\nv:\n  k: *x # d\n  j: e\n",
			want: "k: # d\n  a: 1\nj: e",
		},
		"explicit key of a flow mapping": {
			src:  "x: &x z\nv: {? *x # d\n  : 1}\n",
			want: "{? z # d\n  : 1}",
		},
		"explicit key of a flow sequence without a colon": {
			src:  "x: &x z\nv: [? *x # d\n  ]\n",
			want: "[{? z : null # d\n  }]",
		},
		"flow sequence": {
			src:  "x: &x [a]\nv:\n  k: *x # d\n  j: e\n",
			want: "k: [a] # d\nj: e",
		},
		"quoted scalar": {
			src:  "x: &x \"a\"\nv:\n  k: *x # d\n  j: e\n",
			want: "k: \"a\" # d\nj: e",
		},
		"implicit key of a flow mapping": {
			src:  "x: &x z\nv: {*x # d\n  : 1}\n",
			want: "{z: 1}",
		},
		"flow text of an anchor": {
			src:  "y: &y a\nm: &m\n  k: *y # c\nv: [*m]\n",
			want: "[{k: a}]",
		},
		"tagged alias of a tagged alias of a block scalar": {
			src:  "a: &x |\n  y\nb: &z !t *x\nv: !t *z # c\n",
			want: "| # c\n  y",
		},
		"tagged alias of a tagged alias of a block scalar in a sequence": {
			src:  "a: &x |\n  y\nb: &z !t *x\nv:\n  - !t *z # c\n",
			want: "- | # c\n   y",
		},
		"alias of a tagged alias of a block scalar": {
			src:  "a: &x |\n  lit\nb: &y !t *x\nv:\n  c: *y # e\n",
			want: "c: | # e\n   lit",
		},
		"alias of a tagged alias with a comment": {
			src:  "a: &x |\n  lit\nb: &y !t *x # d\nv:\n  c: *y # e\n",
			want: "c: | # d # e\n   lit",
		},
		"alias of a tagged alias of a mapping": {
			src:  "a: &x\n  k: |\n    lit\nb: &y !t *x\nv:\n  c: *y # e\n  d: 3\n",
			want: "c: # e\n   k: |\n     lit\nd: 3",
		},
		"alias of a tagged alias of a sequence": {
			src:  "a: &x\n  - 1\n  - |\n    lit\nb: &y !t *x\nv:\n  c: *y # e\n  d: 3\n",
			want: "c: # e\n   - 1\n   - |\n     lit\nd: 3",
		},
		"alias at the end of a chain of tagged aliases": {
			src:  "a: &x |\n  lit\nb: &y !t *x\nc: &z !t *y\nv:\n  - *z # e\n  - 2\n",
			want: "- | # e\n   lit\n- 2",
		},
		"alias of a tagged alias of a plain scalar on two lines": {
			src:  "a: &x p\n  q\nb: &y !t *x\nv:\n  - *y # e\n  - 2\n",
			want: "- p\n   q # e\n- 2",
		},
		"alias of a tagged alias inside its own anchor": {
			src:  "a: &x\n  k: !t *x\n  m: 1\nb: &y !t *x\nv:\n  - *y # e\n  - 2\n",
			want: "- # e\n   k: null\n   m: 1\n- 2",
		},
		"alias of a loop of two anchors": {
			src:  "a: &x [1]\nb: &y !t *x\nc: &x !t *y\nv:\n  - *x # e\n  - 2\n",
			want: "- null # e\n- 2",
		},
		"alias of a tagged alias of the anchor around it": {
			src:  "v: &x\n  p: &y !t # m\n    *x\n  k: *y # e\n  z: 1\n",
			want: "p: &y # m\n  null\nk: # m\n    null # e\nz: 1",
		},
		"alias under a secondary tag of a directive inside its own anchor": {
			src:  "%TAG !! tag:x,2000:\n---\nv: &x\n  k: !!u *x # e\n  m: 1\n",
			want: "k: \"\" # e\nm: 1",
		},
		"alias under a secondary tag inside an anchor that an alias writes in flow style": {
			src:  "%TAG !! tag:x,2000:\n---\na: &x\n  k: !!u # m\n    *x\n  z: 1\nv: [*x]\n",
			want: "[{k: # m\n    \"\", z: 1}]",
		},
		"alias of an alias under a secondary tag inside the anchor around both": {
			src:  "%TAG !! tag:x,2000:\n---\nv: &x\n  p: &y !t *x # m\n  k: !!int *y # e\n  z: 1\n",
			want: "p: &y null # m\nk: !<tag:x,2000:int> \"\" # e\nz: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterAliasOfEmptyBlockScalar(t *testing.T) {
	t.Parallel()

	// The text of the alias writes a block scalar without text in double
	// quotes, and the line comment of the alias follows the quotes. Go-yaml
	// reads each text as the document reads the value.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag": {
			src:  "a: &x |+\n\nv: !!str *x # c\n",
			want: "!!str  \"\\n\" # c\n",
		},
		"local tag": {
			src:  "a: &x |+\n\nv: !t *x # c\n",
			want: "\"\\n\" # c\n",
		},
		"two empty lines": {
			src:  "a: &x |+\n\n\nv: !!str *x # c\n",
			want: "!!str  \"\\n\\n\" # c\n",
		},
		"line breaks with carriage returns": {
			src:  "a: &x |+\r\n\r\nv: !!str *x # c\r\n",
			want: "!!str  \"\\n\" # c\r\n",
		},
		"folded scalar": {
			src:  "a: &x >+\n\nv: !!str *x # c\n",
			want: "!!str  \"\\n\" # c\n",
		},
		"comment after the header": {
			src:  "a: &x |+ # h\n\nv: !!str *x # c\n",
			want: "!!str  \"\\n\" # h # c\n",
		},
		"comment at the end of the document": {
			src:  "a: &x |+\n\nv: !!str *x # c",
			want: "!!str  \"\\n\" # c",
		},
		"alias of a tagged alias": {
			src:  "a: &x |+\n\nb: &y !t *x # d\nv:\n  - *y # c\n",
			want: "- \"\\n\" # d # c\n",
		},
		"last item of a sequence": {
			src:  "a: &x |+\n\nv:\n  - 1\n  - *x # c\n",
			want: "- 1\n- \"\\n\" # c\n",
		},
		"item before another": {
			src:  "a: &x |+\n\nv:\n  - *x # c\n  - 2\n",
			want: "- \"\\n\" # c\n- 2",
		},
		"value on the line below its key": {
			src:  "a: &x |+\n\nv:\n  k:\n    *x # c\n  j: 2\n",
			want: "k: # c\n  \"\\n\"\nj: 2",
		},
		"value before a comment line": {
			src:  "a: &x |+\n\nv:\n  k: *x # c\n  # e\n  j: 2\n",
			want: "k: \"\\n\" # c\n# e\nj: 2",
		},
		"clip chomping": {
			src:  "a: &x |\n\nv:\n  k: *x # c\n  j: 2\n",
			want: "k: \"\" # c\nj: 2",
		},
		"strip chomping": {
			src:  "a: &x |-\n\nv:\n  k: *x # c\n  j: 2\n",
			want: "k: \"\" # c\nj: 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesLineCommentAfterAliasInsideAndOutsideAnchor(t *testing.T) {
	t.Parallel()

	// The mapping under &x holds the alias "*z", which leads back to &x. So
	// "*z" has the text "null" there. After the text of "*x", "*z" writes
	// out the mapping, and its comment must not reach the block scalar at
	// the end.
	src := "a: &x\n  p: &y !t *x\n  q: &z !t *y\n  k: *z # d\n  l: |\n    lit\nv:\n  - *x\n  - *z # e\n"

	var got struct{ V bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
	assert.Contains(t, got.V.s, "- # e\n")

	var reread []map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))

	want := map[string]any{"p": nil, "q": nil, "k": nil, "l": "lit\n"}
	assert.Equal(t, []map[string]any{want, want}, reread)
}

func TestUnmarshalCoreTagInLongForm(t *testing.T) {
	t.Parallel()

	// A verbatim tag of the YAML core schema converts the value as its
	// shorthand does. So does a tag that names a core tag through the prefix
	// of its %TAG handle. Go-yaml reads both as local tags, so it decodes the
	// values as strings.
	tcs := map[string]struct {
		input string
		want  map[string]any
	}{
		"verbatim int tag": {
			input: "a: !<tag:yaml.org,2002:int> 3\n",
			want:  map[string]any{"a": 3},
		},
		"verbatim binary tag": {
			input: "a: !<tag:yaml.org,2002:binary> aGk=\n",
			want:  map[string]any{"a": []byte("hi")},
		},
		"int tag of a named handle": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\na: !e!int 3\n",
			want:  map[string]any{"a": 3},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesTagOnlyKey(t *testing.T) {
	t.Parallel()

	// An implicit block key can hold only a secondary scalar tag, with the
	// colon after the tag on its line. The text that an unmarshaler gets
	// writes the default value of the tag after it. It keeps the blanks
	// before the colon, with a space for each tab. Go-yaml reads the bare tag
	// of such a key only in the last pair of its mapping. A key whose value
	// is a block scalar keeps the tag alone, without an anchor. Go-yaml
	// refuses a key with content or an anchor there. An alias of that anchor
	// stands in a value, so its text keeps the default value.
	tcs := map[string]struct {
		comments bool
		src      string
		want     string
	}{
		"string tag": {
			src:  "!!str : 1\n",
			want: "!!str \"\" : 1",
		},
		"verbatim string tag": {
			src:  "!<tag:yaml.org,2002:str> : 1\n",
			want: "!!str \"\" : 1",
		},
		"null tag": {
			src:  "!!null : 1\n",
			want: "!!null null : 1",
		},
		"tab before the colon": {
			src:  "!!str\t : 1\n",
			want: "!!str \"\"  : 1",
		},
		"blanks between a null tag and the colon": {
			src:  "!!null  : 1\n",
			want: "!!null null  : 1",
		},
		"pair after the key": {
			src:  "!!str : 1\nb: 2\n",
			want: "!!str \"\" : 1\nb: 2",
		},
		"block scalar value": {
			src:  "!!str : |\n  x\n",
			want: "!!str : |\n  x",
		},
		"block scalar value below a comment": {
			comments: true,
			src:      "!!null : # c\n  |\n  x\n",
			want:     "!!null : # c\n  |\n  x",
		},
		"anchor before the tag": {
			src:  "&x !!str : |\n  x\n",
			want: "!!str : |\n  x",
		},
		"anchor after a verbatim tag": {
			src:  "!<tag:yaml.org,2002:str> &x : |\n  x\n",
			want: "!!str : |\n  x",
		},
		"anchor before a null tag": {
			src:  "&x !!null : |\n  x\n",
			want: "!!null : |\n  x",
		},
		"anchor after a null tag": {
			src:  "!!null &x : |\n  x\n",
			want: "!!null : |\n  x",
		},
		"anchor before a pair": {
			src:  "&x !!str : |\n  x\nb: 2\n",
			want: "!!str : |\n  x\nb: 2",
		},
		"alias of an anchor after a string tag": {
			src:  "!!str &x : |\n  x\nc: *x\n",
			want: "!!str : |\n  x\nc: !!str \"\"",
		},
		"alias of an anchor before a null tag": {
			src:  "&x !!null : |\n  x\nc: *x\n",
			want: "!!null : |\n  x\nc: !!null null",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)
			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesAnchoredKeyBeforeContinuedValue(t *testing.T) {
	t.Parallel()

	// The value of an implicit block key without a tag can be a block
	// scalar, a plain scalar on several lines, or an alias of one. The text
	// that an unmarshaler gets then leaves out the anchor of the key.
	// Go-yaml refuses such a key with its anchor. The text leaves out a
	// custom tag before the anchor too. Each alias of the anchor writes the
	// node of the anchor. A key with a string tag keeps its anchor and its
	// tag under a "?".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"plain key": {
			src:  "&x a: |\n  x\nb: 2\n",
			want: "a: |\n  x\nb: 2",
		},
		"quoted key": {
			src:  "&x \"\" : >\n  x\n",
			want: "\"\": >\n  x",
		},
		"key without content": {
			src:  "&x : |\n  x\n",
			want: "null: |\n  x",
		},
		"custom tag before the anchor": {
			src:  "!t &x : |\n  x\nc: 3\n",
			want: "null : |\n  x\nc: 3",
		},
		"secondary tag under a tag directive": {
			src:  "%TAG !! tag:x,2000:\n---\n!!t &x : |\n  x\n",
			want: "\"\" : |\n  x",
		},
		"alias of a block scalar": {
			src:  "s: &s |\n  x\n&x a: *s\n",
			want: "s: &s |\n  x\na: |\n  x",
		},
		"alias of the anchor": {
			src:  "&x a: |\n  x\nc: *x\n",
			want: "a: |\n  x\nc: a",
		},
		"string tag before the anchor": {
			src:  "!!str &x a: |\n  x\n",
			want: "? &x !!str a\n: |\n  x",
		},
		"plain value on two lines": {
			src:  "&x a: x\n  y\nb: 2\n",
			want: "a: x\n  y\nb: 2",
		},
		"alias of a plain value on two lines": {
			src:  "s: &s x\n  y\n&x a: *s\n",
			want: "s: &s x\n  y\na: x\n  y",
		},
		"alias of the anchor of a key before a plain value on two lines": {
			src:  "&x a: x\n  y\nc: *x\n",
			want: "a: x\n  y\nc: a",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)
			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesBareTagKeyWithoutContent(t *testing.T) {
	t.Parallel()

	// An implicit block key without content can hold a tag other than a
	// secondary scalar tag, such as "!t" or "!!map", with the colon after
	// it on its line. The text that an unmarshaler gets writes a "?"
	// before such a tag. Go-yaml refuses the key without the "?". The
	// lines of the value keep their columns. The text leaves out an anchor
	// before such a tag and writes each alias of the anchor as "null". A
	// "%TAG !!" line with a custom prefix does not change the text.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"pair after the key": {
			src:  "!t : 1\nc: 3\n",
			want: "? !t\n: 1\nc: 3",
		},
		"only pair": {
			src:  "!t : 1\n",
			want: "? !t\n: 1",
		},
		"sequence entry": {
			src:  "- !t : 1\n",
			want: "- ? !t\n  : 1",
		},
		"block mapping value": {
			src:  "!t :\n  a: 1\n  b:\n   - x\nc: 3\n",
			want: "? !t\n:\n  a: 1\n  b:\n   - x\nc: 3",
		},
		"anchor before the tag": {
			src:  "&x !t : 1\nc: *x\n",
			want: "? !t\n: 1\nc: null",
		},
		"mapping tag": {
			src:  "!!map : 1\nc: 3\n",
			want: "? !!map\n: 1\nc: 3",
		},
		"sequence tag in a sequence entry": {
			src:  "- !!seq : 1\n  c: 3\n",
			want: "- ? !!seq\n  : 1\n  c: 3",
		},
		"unknown secondary tag": {
			src:  "!!foo : 1\n",
			want: "? !!foo\n: 1",
		},
		"anchor before a mapping tag": {
			src:  "&x !!map : 1\nc: *x\n",
			want: "? !!map\n: 1\nc: null",
		},
		"secondary tag directive": {
			src:  "%TAG !! tag:x,2000:\n---\n!t : 1\nc: 3\n",
			want: "? !t\n: 1\nc: 3",
		},
		"anchor under a secondary tag directive": {
			src:  "%TAG !! tag:x,2000:\n---\n&x !t : 1\nc: 3\n",
			want: "? !t\n: 1\nc: 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)
			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesBareTagKeyOfFlowSequenceItem(t *testing.T) {
	t.Parallel()

	// The text of one item of a flow sequence can be a pair whose key holds
	// only a tag. The text writes a "?" before that tag, as it does in a
	// block mapping, because go-yaml refuses "!t : 1".
	tcs := map[string]struct {
		src  string
		want string
	}{
		"first item": {
			src:  "[!t : 1]\n",
			want: "? !t\n: 1",
		},
		"item after a comma": {
			src:  "[b, !t : 1]\n",
			want: "? !t\n: 1",
		},
		"anchor before the tag": {
			src:  "[&x !t : 1]\n",
			want: "? !t\n: 1",
		},
		"mapping tag": {
			src:  "[!!map : 1]\n",
			want: "? !!map\n: 1",
		},
		"value over two lines": {
			src:  "[!t : [1,\n  2]]\n",
			want: "? !t\n: [1,\n 2]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want []any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got []bytesValue

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			require.Len(t, got, len(want))

			text := got[len(got)-1].s
			assert.Equal(t, tc.want, text)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(text), &reread))
			assert.Equal(t, want[len(want)-1], reread)
			require.NoError(t, up.Unmarshal([]byte(text), &stock))
			assert.Equal(t, want[len(want)-1], stock)
		})
	}
}

func TestUnmarshalerBytesTaggedAlias(t *testing.T) {
	t.Parallel()

	const directive = "%TAG !! tag:x,2000:\n---\n"

	// The decoder reads some tags of an alias as if they were not there. The
	// text that an unmarshaler gets leaves out such a tag, and keeps an
	// anchor before it. The text of an alias under a tag that the decoder
	// honors writes that tag in place of the tags of the anchor. Go-yaml
	// resolves a plain scalar after a string tag. So after such a tag, the
	// text writes the string that the decoder reads for the alias
	// double-quoted. When the anchor is an alias under a core tag such as
	// "!!int", that string is the one of the value that the core tag gives.
	// Under a merge key, the text leaves out each tag before an alias of a
	// collection. Upstream marks the rows whose text go-yaml reads as the
	// document reads the value.
	tcs := map[string]struct {
		comments bool
		src      string
		want     string
		upstream bool
	}{
		"local tag": {
			src:      "a: &x 1\nc: !u *x\n",
			want:     "a: &x 1\nc: 1",
			upstream: true,
		},
		"local tag on an alias of an empty anchor": {
			src:      "a: &x\nc: !u *x\n",
			want:     "a: &x null\nc: null",
			upstream: true,
		},
		"line comment of a local tag": {
			comments: true,
			src:      "a: &x 1\nc: !u # k\n  *x\n",
			want:     "a: &x 1\nc: # k\n  1",
			upstream: true,
		},
		"anchor before a local tag": {
			src:      "a: &x 1\nc: &y !u *x\n",
			want:     "a: &x 1\nc: &y  1",
			upstream: true,
		},
		"int tag over a local tag": {
			src:      "a: &x !t 1\nc: !!int *x\n",
			want:     "a: &x !t 1\nc: !!int 1",
			upstream: true,
		},
		"int tag on an implicit key": {
			src:      "a: &x !t 1\n!!int *x : 3\n",
			want:     "a: &x !t 1\n!!int 1 : 3",
			upstream: true,
		},
		"int tag in a flow collection": {
			src:      "a: &x !t 1\nc: [!!int *x]\n",
			want:     "a: &x !t 1\nc: [ !!int 1]",
			upstream: true,
		},
		"int tag through an alias under a local tag": {
			src:      "a: &x 1\nb: &y !t *x\nc: !!int *y\n",
			want:     "a: &x 1\nb: &y  1\nc: !!int 1",
			upstream: true,
		},
		"string tag over a null under a local tag": {
			src:      "a: &x !t null\nc: !!str *x\n",
			want:     "a: &x !t null\nc: !!str \"null\"",
			upstream: true,
		},
		"string tag over an integer": {
			src:      "a: &x !!int 0x10\nc: !!str *x\n",
			want:     "a: &x !!int 0x10\nc: !!str \"16\"",
			upstream: true,
		},
		"string tag over a bool": {
			src:      "a: &x !!bool yes\nc: !!str *x\n",
			want:     "a: &x !!bool yes\nc: !!str \"true\"",
			upstream: true,
		},
		"string tag over a float": {
			src:      "a: &x !!float 1e3\nc: !!str *x\n",
			want:     "a: &x !!float 1e3\nc: !!str \"1000\"",
			upstream: true,
		},
		"string tag over a null under the null tag": {
			src:      "a: &x !!null null\nc: !!str *x\n",
			want:     "a: &x !!null null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over a left-out null under the string tag": {
			src:      "a: &x !!str\nc: !!str *x\n",
			want:     "a: &x \"\"\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over a written null under the string tag": {
			src:      "a: &x !!str null\nc: !!str *x\n",
			want:     "a: &x !!str \"null\"\nc: !!str \"null\"",
			upstream: true,
		},
		"string tag over an empty sequence tag": {
			src:      "a: &x !!seq\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty ordered mapping tag": {
			src:      "a: &x !!omap\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty mapping tag": {
			src:      "a: &x !!map\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty set tag": {
			src:      "a: &x !!set\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty sequence tag before the anchor": {
			src:      "a: !!seq &x\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty verbatim mapping tag": {
			src:      "a: &x !<tag:yaml.org,2002:map>\nc: !!str *x\n",
			want:     "a: &x null\nc: !!str \"\"",
			upstream: true,
		},
		"string tag over an empty sequence tag in a flow sequence": {
			src:      "a: &x !!seq\nc: [!!str *x]\n",
			want:     "a: &x null\nc: [ !!str \"\"]",
			upstream: true,
		},
		"string tag over an empty mapping tag on a flow key": {
			src:      "a: &x !!map\nc: {!!str *x : 1}\n",
			want:     "a: &x null\nc: { !!str \"\" : 1}",
			upstream: true,
		},
		"string tag over an empty mapping tag on an implicit key": {
			src:      "a: &x !!map\n!!str *x : 1\n",
			want:     "a: &x null\n!!str \"\" : 1",
			upstream: true,
		},
		"flow alias of a string tag over an empty sequence tag": {
			src:      "a: &x !!seq\nr: &r !!str *x\nc: {k: *r}\n",
			want:     "a: &x null\nr: &r !!str \"\"\nc: {k: !!str \"\"}",
			upstream: true,
		},
		"string tag and a blank after an alias of an empty sequence tag in a sequence": {
			src:      "a: &x !!seq\nc:\n  - !!str *x \n  - 3\n",
			want:     "a: &x null\nc:\n  - !!str \"\"\n  - 3",
			upstream: true,
		},
		"string tag and a blank after an alias of an empty sequence tag in a mapping": {
			src:      "a: &x !!seq\nc:\n  a: !!str *x \n  b: 3\n",
			want:     "a: &x null\nc:\n  a: !!str \"\"\n  b: 3",
			upstream: true,
		},
		"string tag and a tab after an alias of an empty mapping tag": {
			src:      "a: &x !!map\nc:\n  - !!str *x\t\n  - 3\n",
			want:     "a: &x null\nc:\n  - !!str \"\"\n  - 3",
			upstream: true,
		},
		"string tag and a blank after an alias of an empty sequence tag in an explicit key": {
			src:      "a: &x !!seq\nc:\n  ? !!str *x \n  : 3\n",
			want:     "a: &x null\nc:\n  ? !!str \"\"\n  : 3",
			upstream: true,
		},
		"string tag and a blank after an alias of an empty sequence tag in a flow sequence": {
			src:      "a: &x !!seq\nc: [!!str *x \n  , 3]\n",
			want:     "a: &x null\nc: [ !!str \"\"  , 3]",
			upstream: true,
		},
		"string tag and a blank after an alias of an empty binary tag": {
			src:      "a: &x !!binary\nc:\n  - !!str *x \n  - 3\n",
			want:     "a: &x !!binary \"\"\nc:\n  - !!str \"[]\"\n  - 3",
			upstream: true,
		},
		"blank after an alias of a string tag over an empty sequence tag in a sequence": {
			src:      "a: &x !!seq\nr: &r !!str *x\nc:\n  - *r \n  - 3\n",
			want:     "a: &x null\nr: &r !!str \"\"\nc:\n  - !!str \"\"\n  - 3",
			upstream: true,
		},
		"blank after an alias of a string tag over an empty mapping tag in a mapping": {
			src:      "a: &x !!map\nr: &r !!str *x\nc:\n  k: *r \n  j: 3\n",
			want:     "a: &x null\nr: &r !!str \"\"\nc:\n  k: !!str \"\"\n  j: 3",
			upstream: true,
		},
		"secondary tag of a directive over an empty sequence tag": {
			src:      directive + "a: &x !<tag:yaml.org,2002:seq>\nc: !!u *x\n",
			want:     "a: &x null\nc: \"\"",
			upstream: true,
		},
		"null tag over an empty mapping tag": {
			src:      "a: &x !!map\nc: !!null *x\n",
			want:     "a: &x null\nc: !!null null",
			upstream: true,
		},
		"null tag over an empty local tag": {
			src:      "a: &x !t\nc: !!null *x\n",
			want:     "a: &x null\nc: !!null null",
			upstream: true,
		},
		"null tag over an empty null tag": {
			src:      "a: &x !!null\nc: !!null *x\n",
			want:     "a: &x !!null null\nc: !!null null",
			upstream: true,
		},
		"null tag over an empty string tag": {
			src:      "a: &x !!str\nc: !!null *x\n",
			want:     "a: &x \"\"\nc: !!null null",
			upstream: true,
		},
		"null tag over an empty binary tag": {
			src:      "a: &x !!binary\nc: !!null *x\n",
			want:     "a: &x !!binary \"\"\nc: !!null null",
			upstream: true,
		},
		"null tag over a written null under the string tag": {
			src:      "a: &x !!str null\nc: {k: !!null *x}\n",
			want:     "a: &x !!str \"null\"\nc: {k: !!null null}",
			upstream: true,
		},
		"null tag over an empty sequence tag in a flow sequence": {
			src:      "a: &x !!seq\nc: [!!null *x]\n",
			want:     "a: &x null\nc: [ !!null null]",
			upstream: true,
		},
		"null tag over a written null under the null tag on an implicit key": {
			src:      "a: &x !!null null\n!!null *x : 1\n",
			want:     "a: &x !!null null\n!!null null : 1",
			upstream: true,
		},
		"null tag and a blank after an alias of an empty set tag in a sequence": {
			src:      "a: &x !!set\nc:\n  - !!null *x \n  - 3\n",
			want:     "a: &x null\nc:\n  - !!null null\n  - 3",
			upstream: true,
		},
		"anchored null tag over an empty ordered mapping tag": {
			src:      "a: &x !!omap\nc: &y !!null *x\n",
			want:     "a: &x null\nc: &y !!null null",
			upstream: true,
		},
		"line comment of a null tag over an empty local tag": {
			comments: true,
			src:      "a: &x !t\nc: !!null # k\n  *x\n",
			want:     "a: &x null\nc: # k\n  !!null null",
			upstream: true,
		},
		"null tag over a written null with a line comment": {
			comments: true,
			src:      "a: &x null # c\nc: !!null *x\n",
			want:     "a: &x null # c\nc: !!null null # c",
			upstream: true,
		},
		"null tag over a written null between comments": {
			comments: true,
			src:      "a: &x\n  # h\n  null # c\nc: !!null *x\n",
			want:     "a: &x\n  # h\n  null # c\nc:\n  # h\n  !!null null # c",
			upstream: true,
		},
		"null tag over an alias of an empty local tag with a line comment": {
			comments: true,
			src:      "a: &x !t # c\nb: &y !t *x\nc: !!null *y\n",
			want:     "a: &x null # c\nb: &y  null # c\nc: !!null null # c",
			upstream: true,
		},
		"null tag in a flow sequence over an anchor with a line comment": {
			comments: true,
			src:      "a: &x # c\n  null\nc: [!!null *x]\n",
			want:     "a: &x # c\n  null\nc: [ # c\n           !!null null]",
			upstream: true,
		},
		"null tag in a flow sequence over a commented anchor of an empty tag": {
			comments: true,
			src:      "a: &x # b\n  !!seq\nc: [!!null *x]\n",
			want:     "a: &x # b\n  null\nc: [ # b\n           !!null null]",
			upstream: true,
		},
		"null tag in a flow sequence over a null below a commented tag": {
			comments: true,
			src:      "a: &x !!null # b\n  null # c\nc: [!!null *x]\n",
			want:     "a: &x !!null # b\n  null # c\nc: [ # b\n           !!null null]",
			upstream: true,
		},
		"null tag over an anchor with a line comment above an empty tag": {
			comments: true,
			src:      "a: &x # b\n  !!seq\nc: !!null *x\nd: 1\n",
			want:     "a: &x # b\n  null\nc: # b\n !!null null\nd: 1",
			upstream: true,
		},
		"line comment after a null tag over a commented anchor": {
			src:      "a: &x # b\n  !!seq\nc: !!null *x # d\nd: 1\n",
			want:     "a: &x\n  null\nc: # b\n !!null null\nd: 1",
			upstream: true,
		},
		"binary tag over a written null with a line comment": {
			comments: true,
			src:      "a: &x null # c\nc: !!binary *x\n",
			want:     "a: &x null # c\nc: !!binary \"\" # c",
			upstream: true,
		},
		"binary tag over an anchor with a line comment above an empty tag": {
			comments: true,
			src:      "a: &x # b\n  !!seq # c\nc: !!binary *x\n",
			want:     "a: &x # b\n  null # c\nc: # b\n !!binary \"\" # c",
			upstream: true,
		},
		"string tag over a written null with a line comment": {
			comments: true,
			src:      "a: &x null # c\nc: !!str *x\n",
			want:     "a: &x null # c\nc: !!str \"\" # c",
			upstream: true,
		},
		"verbatim null tag over an empty local tag under a secondary tag directive": {
			src:      directive + "a: &x !t\nc: !<tag:yaml.org,2002:null> *x\n",
			want:     "a: &x null\nc: !!null null",
			upstream: true,
		},
		"binary tag over an empty anchor": {
			src:      "a: &x\nc: !!binary *x\n",
			want:     "a: &x null\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over a written null": {
			src:      "a: &x null\nc: !!binary *x\n",
			want:     "a: &x null\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over an empty sequence tag": {
			src:      "a: &x !!seq\nc: !!binary *x\n",
			want:     "a: &x null\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over an empty local tag": {
			src:      "a: &x !t\nc: !!binary *x\n",
			want:     "a: &x null\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over a written null under the null tag": {
			src:      "a: &x !!null null\nc: !!binary *x\n",
			want:     "a: &x !!null null\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over base64 text under the null tag": {
			src:      "a: &x !!null aGk=\nc: !!binary *x\n",
			want:     "a: &x !!null aGk=\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over an integer under the null tag": {
			src:      "a: &x !!null 1\nc: !!binary *x\n",
			want:     "a: &x !!null 1\nc: !!binary \"\"",
			upstream: true,
		},
		"binary tag over quoted base64 text under the null tag in a flow sequence": {
			src:      "a: &x !!null \"aGk=\"\nc: [!!binary *x]\n",
			want:     "a: &x !!null \"aGk=\"\nc: [ !!binary \"\"]",
			upstream: true,
		},
		"binary tag over a block scalar under the null tag": {
			src:      "a: &x !!null |\n  aGk=\nc: !!binary *x\nd: 1\n",
			want:     "a: &x !!null |\n  aGk=\nc: !!binary \"\"\nd: 1",
			upstream: true,
		},
		"binary tag over base64 text with a line comment under the null tag": {
			comments: true,
			src:      "a: &x !!null aGk= # c\nc: !!binary *x\n",
			want:     "a: &x !!null aGk= # c\nc: !!binary \"\" # c",
			upstream: true,
		},
		"binary tag over a written null under a local tag": {
			src:      "a: &x !t null\nc: !!binary *x\n",
			want:     "a: &x !t null\nc: !!binary \"null\"",
			upstream: true,
		},
		"binary tag over a written null with a line comment under a local tag": {
			comments: true,
			src:      "a: &x !t null # c\nc: !!binary *x\n",
			want:     "a: &x !t null # c\nc: !!binary \"null\" # c",
			upstream: true,
		},
		"binary tag through an alias under a local tag of a written null under a local tag": {
			src:      "a: &x !t null\nb: &y !t *x\nc: !!binary *y\n",
			want:     "a: &x !t null\nb: &y  !t null\nc: !!binary \"null\"",
			upstream: true,
		},
		"binary tag over a written null under a local tag on an implicit key": {
			src:      "a: &x !t null\n!!binary *x : 1\n",
			want:     "a: &x !t null\n!!binary \"null\" : 1",
			upstream: true,
		},
		"binary tag over a written null under the string tag": {
			src:      "a: &x !!str null\nc: !!binary *x\n",
			want:     "a: &x !!str \"null\"\nc: !!binary \"null\"",
			upstream: true,
		},
		"binary tag over a written null under a secondary tag of a directive": {
			src:  directive + "a: &x !!null null\nc: !<tag:yaml.org,2002:binary> *x\n",
			want: "a: &x !<tag:x,2000:null> null\nc: !!binary \"null\"",
		},
		"binary tag over an integer under a local tag": {
			src:      "a: &x !t 1234\nc: !!binary *x\n",
			want:     "a: &x !t 1234\nc: !!binary \"1234\"",
			upstream: true,
		},
		"binary tag over a bool under the string tag": {
			src:  "a: &x !!str true\nc: !!binary *x\n",
			want: "a: &x !!str true\nc: !!binary \"true\"",
		},
		"binary tag over base64 text under a local tag": {
			src:      "a: &x !t aGk=\nc: !!binary *x\n",
			want:     "a: &x !t aGk=\nc: !!binary aGk=",
			upstream: true,
		},
		"binary tag over a quoted null under a local tag": {
			src:      "a: &x !t 'null'\nc: !!binary *x\n",
			want:     "a: &x !t 'null'\nc: !!binary 'null'",
			upstream: true,
		},
		"binary tag over a block scalar under a local tag": {
			src:      "a: &x !t |\n  aGk=\nc: !!binary *x\n",
			want:     "a: &x !t |\n  aGk=\nc: !!binary |\n  aGk=",
			upstream: true,
		},
		"binary tag over an empty sequence tag in a flow sequence": {
			src:      "a: &x !!seq\nc: [!!binary *x]\n",
			want:     "a: &x null\nc: [ !!binary \"\"]",
			upstream: true,
		},
		"binary tag over an empty set tag on a flow key": {
			src:      "a: &x !!set\nc: {!!binary *x : 1}\n",
			want:     "a: &x null\nc: { !!binary \"\" : 1}",
			upstream: true,
		},
		"flow alias of a binary tag over an empty local tag": {
			src:      "a: &x !t\nr: &r !!binary *x\nc: {k: *r}\n",
			want:     "a: &x null\nr: &r !!binary \"\"\nc: {k: !!binary \"\"}",
			upstream: true,
		},
		"binary tag above an alias of an empty mapping tag": {
			src:      "a: &x !!map\nc: !!binary\n  *x\n",
			want:     "a: &x null\nc:\n  !!binary \"\"",
			upstream: true,
		},
		"verbatim binary tag over an empty mapping tag": {
			src:      "a: &x !!map\nc: !<tag:yaml.org,2002:binary> *x\n",
			want:     "a: &x null\nc: !!binary \"\"",
			upstream: true,
		},
		"verbatim binary tag over an empty secondary tag of a directive": {
			src:  directive + "a: &x !!null\nc: !<tag:yaml.org,2002:binary> *x\n",
			want: "a: &x !<tag:x,2000:null> \"\"\nc: !!binary \"\"",
		},
		"string tag over binary data": {
			src:      "a: &x !!binary |\n  aGk=\nc: !!str *x\n",
			want:     "a: &x !!binary |\n  aGk=\nc: !!str \"[104 105]\"",
			upstream: true,
		},
		"string tag through an alias under a string tag": {
			src:      "a: &x y\nb: &z !!str *x\nc: !!str *z\n",
			want:     "a: &x y\nb: &z  !!str \"y\"\nc: !!str \"y\"",
			upstream: true,
		},
		"string tag through an alias under a null tag": {
			src:      "a: &x 1\nb: &z !!null *x\nc: !!str *z\n",
			want:     "a: &x 1\nb: &z !!null  1\nc: !!str \"\"",
			upstream: true,
		},
		"int tag through an alias under a string tag": {
			src:      "a: &x 1\nb: &y !!str *x\nc: !!int *y\n",
			want:     "a: &x 1\nb: &y  !!str \"1\"\nc: !!int \"1\"",
			upstream: true,
		},
		"binary tag through an alias under a secondary tag of a directive": {
			src:  directive + "a: &x !t true\nb: &y !!u *x\nc: !<tag:yaml.org,2002:binary> *y\n",
			want: "a: &x !t true\nb: &y !<tag:x,2000:u> true\nc: !!binary \"true\"",
		},
		"secondary tag of a directive through an alias under that tag": {
			src:      directive + "a: &x hi\nb: &y !!u *x\nc: !!u *y\n",
			want:     "a: &x hi\nb: &y !<tag:x,2000:u>  hi\nc: !<tag:x,2000:u> \"hi\"",
			upstream: true,
		},
		"secondary null tag of a directive through an alias under a secondary tag": {
			src:      directive + "a: &x 5\nb: &y !!str *x\nc: !!null *y\n",
			want:     "a: &x 5\nb: &y  !<tag:x,2000:str> \"5\"\nc: !<tag:x,2000:null> \"5\"",
			upstream: true,
		},
		"secondary null tag of a directive through an alias of a null under a secondary tag": {
			src:      directive + "a: &x null\nb: &y !!u *x\nc: !!null *y\n",
			want:     "a: &x null\nb: &y \"\"\nc: !<tag:x,2000:null> \"\"",
			upstream: true,
		},
		"string tag under a merge key": {
			src:      "a: &x !!map {k: 1}\nc:\n  <<: !!str *x\n",
			want:     "a: &x !!map {k: 1}\nc:\n  <<: !!map {k: 1}",
			upstream: true,
		},
		"null tag in a sequence under a merge key": {
			src:      "a: &x !!map {k: 1}\nc:\n  <<:\n    - !!null *x\n    - j: 2\n",
			want:     "a: &x !!map {k: 1}\nc:\n  <<:\n    - !!map {k: 1}\n    - j: 2",
			upstream: true,
		},
		"int tag under a merge key in a flow mapping": {
			src:      "a: &x !!set {k: null}\nc: {<<: !!int *x, j: 2}\n",
			want:     "a: &x !!set {k: null}\nc: {<<: !!set {k: null}, j: 2}",
			upstream: true,
		},
		"secondary tag of a directive over an integer": {
			src:      directive + "a: &x 0x10\nc: !!u *x\n",
			want:     "a: &x 0x10\nc: !<tag:x,2000:u> \"16\"",
			upstream: true,
		},
		"secondary tag of a directive over binary data": {
			src:  directive + "a: &x !<tag:yaml.org,2002:binary> aGk=\nc: !!u *x\n",
			want: "a: &x !!binary aGk=\nc: !!binary aGk=",
		},
		"secondary tag of a directive over a collection": {
			src:      directive + "a: &x [1]\nc: !!u *x\n",
			want:     "a: &x [1]\nc: [1]",
			upstream: true,
		},
		"string tag through an alias under an integer tag": {
			src:      "a: &x 0x10\nb: &y !!int *x\nc: !!str *y\n",
			want:     "a: &x 0x10\nb: &y !!int  0x10\nc: !!str \"16\"",
			upstream: true,
		},
		"float tag through an alias under an integer tag": {
			src:      "a: &x 0x10\nb: &y !!int *x\nc: !!float *y\n",
			want:     "a: &x 0x10\nb: &y !!int  0x10\nc: !!float 0x10",
			upstream: true,
		},
		"null tag through an alias under a float tag": {
			src:      "a: &x 1.5\nb: &y !!float *x\nc: !!null *y\n",
			want:     "a: &x 1.5\nb: &y !!float  1.5\nc: !!null 1.5",
			upstream: true,
		},
		"string tag through an alias under a bool tag in a flow sequence": {
			src:      "a: &x yes\nb: &y !!bool *x\nc: [!!str *y]\n",
			want:     "a: &x yes\nb: &y !!bool  yes\nc: [ !!str \"true\"]",
			upstream: true,
		},
		"string tag through an alias under an integer tag on an implicit key": {
			src:      "a: &x 1\nb: &y !!int *x\n!!str *y : 2\n",
			want:     "a: &x 1\nb: &y !!int  1\n!!str \"1\" : 2",
			upstream: true,
		},
		"string tag through an alias under a binary tag": {
			src:      "a: &x aGk=\nb: &y !!binary *x\nc: !!str *y\n",
			want:     "a: &x aGk=\nb: &y !!binary  aGk=\nc: !!str \"[104 105]\"",
			upstream: true,
		},
		"string tag through an alias under a binary tag of a null": {
			src:      "a: &x\nb: &y !!binary *x\nc: !!str *y\n",
			want:     "a: &x null\nb: &y !!binary \"\"\nc: !!str \"[]\"",
			upstream: true,
		},
		"string tag through an alias under a binary tag of a number under a string tag": {
			src:      "a: &x !!str 1234\nb: &y !!binary *x\nc: !!str *y\n",
			want:     "a: &x !!str 1234\nb: &y !!binary \"1234\"\nc: !!str \"[215 109 248]\"",
			upstream: true,
		},
		"string tag through an alias under a binary tag of a written null under a string tag": {
			src:      "a: &x !!str null\nb: &y !!binary *x\nc: !!str *y\n",
			want:     "a: &x !!str \"null\"\nb: &y !!binary \"null\"\nc: !!str \"[158 233 101]\"",
			upstream: true,
		},
		"string tag through an alias under a binary tag of an empty string tag": {
			src:      "a: &x !!str\nb: &y !!binary *x\nc: !!str *y\n",
			want:     "a: &x \"\"\nb: &y !!binary \"\"\nc: !!str \"[]\"",
			upstream: true,
		},
		"string tag through aliases under a binary tag and a null tag": {
			src:      "a: &x 1\nb: &y !!null *x\nd: &z !!binary *y\nc: !!str *z\n",
			want:     "a: &x 1\nb: &y !!null  1\nd: &z  !!binary \"\"\nc: !!str \"[]\"",
			upstream: true,
		},
		"string tag through an alias under a timestamp tag": {
			src:      "a: &x 2001-12-14\nb: &y !!timestamp *x\nc: !!str *y\n",
			want:     "a: &x 2001-12-14\nb: &y !!timestamp  2001-12-14\nc: !!str \"2001-12-14 00:00:00 +0000 UTC\"",
			upstream: true,
		},
		"timestamp tag through an alias under a timestamp tag": {
			src:      "a: &x 2001-12-14\nb: &y !!timestamp *x\nc: !!timestamp *y\n",
			want:     "a: &x 2001-12-14\nb: &y !!timestamp  2001-12-14\nc: !!timestamp 2001-12-14",
			upstream: true,
		},
		"string tag over a timestamp": {
			src:      "a: &x !!timestamp 2001-12-14\nc: !!str *x\n",
			want:     "a: &x !!timestamp 2001-12-14\nc: !!str \"2001-12-14 00:00:00 +0000 UTC\"",
			upstream: true,
		},
		"string tag over a time with a fraction": {
			src:      "a: &x !!timestamp 2001-12-14T21:59:43.10Z\nc: !!str *x\n",
			want:     "a: &x !!timestamp 2001-12-14T21:59:43.10Z\nc: !!str \"2001-12-14 21:59:43.1 +0000 UTC\"",
			upstream: true,
		},
		"string tag through aliases under an integer tag and a string tag": {
			src:      "a: &x 0x10\nb: &y !!str *x\nd: &z !!int *y\nc: !!str *z\n",
			want:     "a: &x 0x10\nb: &y  !!str \"16\"\nd: &z  !!int \"16\"\nc: !!str \"16\"",
			upstream: true,
		},
		"string tag through aliases under a string tag and a timestamp tag": {
			src:      "a: &x !!timestamp 2001-12-14\nb: &y !!str *x\nc: !!str *y\n",
			want:     "a: &x !!timestamp 2001-12-14\nb: &y !!str \"2001-12-14 00:00:00 +0000 UTC\"\nc: !!str \"2001-12-14 00:00:00 +0000 UTC\"",
			upstream: true,
		},
		"bool tag through an alias under a float tag of a string": {
			src:      "a: &x \"1.0\"\nb: &y !!float *x\nc: !!bool *y\n",
			want:     "a: &x \"1.0\"\nb: &y !!float  \"1.0\"\nc: !!bool \"1\"",
			upstream: true,
		},
		"bool tag over a quoted float": {
			src:      "a: &x !!float \"1.0\"\nc: !!bool *x\n",
			want:     "a: &x !!float \"1.0\"\nc: !!bool \"1\"",
			upstream: true,
		},
		"local tag through aliases under a string tag and an integer tag": {
			src:      "a: &x 1\nb: &y !!int *x\nd: &z !!str *y\nc: !t *z\n",
			want:     "a: &x 1\nb: &y !!int  1\nd: &z  !!str \"1\"\nc: !!str \"1\"",
			upstream: true,
		},
		"secondary tag of a directive over a timestamp": {
			src:  directive + "a: &x !<tag:yaml.org,2002:timestamp> 2001-12-14\nc: !!u *x\n",
			want: "a: &x !!timestamp 2001-12-14\nc: !<tag:x,2000:u> \"2001-12-14 00:00:00 +0000 UTC\"",
		},
		"secondary tag of a directive through an alias under an integer tag": {
			src:  directive + "a: &x 0x10\nb: &y !<tag:yaml.org,2002:int> *x\nc: !!u *y\n",
			want: "a: &x 0x10\nb: &y !!int  0x10\nc: !<tag:x,2000:u> \"16\"",
		},
		"secondary tag of a directive through an alias under a binary tag": {
			src:  directive + "a: &x aGk=\nb: &y !<tag:yaml.org,2002:binary> *x\nc: !!u *y\n",
			want: "a: &x aGk=\nb: &y !!binary  aGk=\nc: !!binary  aGk=",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got bytesValue

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.s), &reread))
			assert.Equal(t, want, reread)

			if !tc.upstream {
				return
			}

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesTaggedAliasOfCommentedScalar(t *testing.T) {
	t.Parallel()

	// A second alias under a local tag stands between the alias and the
	// scalar. The unmarshaler sits on the field of the alias, so its text
	// starts at the alias and holds each comment of the scalar one time.
	const src = "a: &x\n  # h\n  null # c\nr: &r !t *x\nc: "

	tcs := map[string]struct {
		src  string
		want string
	}{
		"null tag": {
			src:  src + "!!null *r\n",
			want: "# h\n  !!null null # c\n",
		},
		"binary tag": {
			src:  src + "!!binary *r\n",
			want: "# h\n  !!binary \"\" # c\n",
		},
		"string tag": {
			src:  src + "!!str *r\n",
			want: "# h\n  !!str \"\" # c\n",
		},
		"string tag over an alias under an integer tag": {
			src:  "a: &x\n  # h\n  0x10 # c\nr: &r !!int *x # e\nc: !!str *r\n",
			want: "# h\n  !!str \"16\" # c\n",
		},
		"float tag over an alias under an integer tag": {
			src:  "a: &x\n  # h\n  1 # c\nr: &r !!int *x # e\nc: !!float *r\n",
			want: "# h\n  !!float 1 # c\n",
		},
		"integer tag over a commented alias": {
			src:  "a: &x\n  # h\n  1 # c\nr: &r !t *x # e\nc: !!int *r\n",
			want: "# h\n  !!int 1 # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ C any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ C bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.C.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.C.s), &reread))
			assert.Equal(t, want.C, reread)
			require.NoError(t, up.Unmarshal([]byte(got.C.s), &stock))
			assert.Equal(t, want.C, stock)
		})
	}
}

func TestUnmarshalerBytesTaggedAliasOfBlockCollection(t *testing.T) {
	t.Parallel()

	const directive = "%TAG !! tag:x,2000:\n---\n"

	// The text of an alias under a tag that the decoder does not honor
	// starts with the first entry of the collection. Each later entry starts
	// at the same column, as in the text of the alias without the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"sequence": {
			src:  "a: &x\n  - 1\n  - 2\nv: !t *x\n",
			want: "- 1\n- 2\n",
		},
		"mapping": {
			src:  "a: &x\n  k: 1\n  l: 2\nv: !t *x\n",
			want: "k: 1\nl: 2\n",
		},
		"sequence at the column of its key": {
			src:  "a: &x\n- 1\n- 2\nv: !t *x\n",
			want: "- 1\n- 2\n",
		},
		"sequence in a sequence entry": {
			src:  "a:\n  - &x\n    - 1\n    - 2\nv: !t *x\n",
			want: "- 1\n- 2\n",
		},
		"alias on the line below its tag": {
			src:  "a: &x\n  - 1\n  - 2\nv: !t\n  *x\n",
			want: "- 1\n- 2\n",
		},
		"anchor before the tag": {
			src:  "a: &x\n  - 1\n  - 2\nv: &y !t *x\n",
			want: "- 1\n- 2\n",
		},
		"alias of a tagged alias": {
			src:  "a: &x\n  - 1\n  - 2\nb: &y !t *x\nv: *y\n",
			want: "- 1\n- 2\n",
		},
		"tagged alias of a tagged alias": {
			src:  "a: &x\n  - 1\n  - 2\nb: &y !t *x\nv: !t *y\n",
			want: "- 1\n- 2\n",
		},
		"tag on the collection": {
			src:  "a: &x !t\n  - 1\n  - 2\nv: !t *x\n",
			want: "!t\n  - 1\n  - 2\n",
		},
		"nested collections": {
			src:  "a: &x\n  k:\n    l: 1\n  m:\n    - 2\nv: !t *x\n",
			want: "k:\n  l: 1\nm:\n  - 2\n",
		},
		"comment line right of the entries": {
			src:  "a: &x\n      # c\n  k:\n    l: 1\n  m: 2\nv: !t *x\n",
			want: "# c\nk:\n  l: 1\nm: 2\n",
		},
		"comment line left of the entries": {
			src:  "a: &x\n  k:\n    l: 1\n # c\n  m: 2\nv: !t *x\n",
			want: "k:\n  l: 1\n# c\nm: 2\n",
		},
		"line comment of the alias": {
			src:  "a: &x\n  - 1\n  - 2\nv: !t *x # c\n",
			want: "# c\n- 1\n- 2\n",
		},
		"block scalar with an indentation indicator": {
			src:  "a: &x\n  - |2\n     q\n  - 2\nv: !t *x\n",
			want: "- \" q\\n\"\n- 2\n",
		},
		"block scalar with lines that start with a number sign": {
			src:  "a: &x\n  - |\n    # q\n     # r\n  - 2\nv: !t *x\n",
			want: "- |\n  # q\n   # r\n- 2\n",
		},
		"carriage returns": {
			src:  "a: &x\r\n  - 1\r\n  - 2\r\nv: !t *x\r\n",
			want: "- 1\r\n- 2\r\n",
		},
		"secondary tag directive": {
			src:  directive + "a: &x\n  - 1\n  - 2\nv: !!u *x\n",
			want: "- 1\n- 2\n",
		},
		"tag on the collection under a secondary tag directive": {
			src:  directive + "a: &x !!w\n  - 1\n  - 2\nv: !!u *x\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2\n",
		},
		"tagged alias of an alias under a secondary tag directive": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u *x\nv: !t *y\n",
			want: "- 1\n- 2\n",
		},
		"tagged alias of a mapping alias under a secondary tag directive": {
			src:  directive + "a: &x\n  k: 1\n  l: 2\nb: &y !!u *x\nv: !t *y\n",
			want: "k: 1\nl: 2\n",
		},
		"tagged alias of a chain of aliases under a secondary tag directive": {
			src:  directive + "a: &x !!w\n  - 1\n  - 2\nb: &y !!u *x\nc: &z !t *y\nv: !t *z\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2\n",
		},
		"secondary tags on an alias and on the alias of its anchor": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u *x\nv: !!u *y\n",
			want: "- 1\n- 2\n",
		},
		"secondary tags on a chain of mapping aliases": {
			src:  directive + "a: &x\n  k: 1\n  l: 2\nb: &y !!u *x\nc: &z !!u *y\nv: !!u *z\n",
			want: "k: 1\nl: 2\n",
		},
		"secondary tag above a chain with a tagged collection": {
			src:  directive + "a: &x !!w\n  - 1\n  - 2\nb: &y !!int *x\nv: !!str *y\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2\n",
		},
		"secondary tag on an alias of a local-tagged alias": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !t *x\nv: !!u *y\n",
			want: "- 1\n- 2\n",
		},
		"alias of an alias under a chain of secondary tags": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u *x\nc: &z !!u *y\nv: *z\n",
			want: "- 1\n- 2\n",
		},
		"chain of secondary tags in a mapping value": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u *x\nv:\n  k: !!u *y\n  l: 3\n",
			want: "k:\n   - 1\n   - 2\nl: 3",
		},
		"chain of secondary tags in a flow mapping": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u *x\nv: {k: !!u *y}\n",
			want: "{k: [1, 2]}",
		},
		"comment after the anchor of a chain that starts a flow sequence": {
			src:  directive + "a: &x # c\n  - 1\n  - 2\nb: &y !!u *x\nc: &z !!u *y\nv: [*z, 2]\n",
			want: "[ # c\n          [1, 2], 2]",
		},
		"comment after a secondary tag of a chain that starts a flow sequence": {
			src:  directive + "a: &x\n  - 1\n  - 2\nb: &y !!u # q\n  *x\nc: &z !!u *y\nv: [*z, 2]\n",
			want: "[ # q\n          [1, 2], 2]",
		},
		"comment after the anchor of a secondary-tagged alias that starts a flow sequence": {
			src:  directive + "a: &x # c\n  k: 1\nb: &y\n  - !!u *x\n  - 3\nv: [*y]\n",
			want: "[[ # c\n        {k: 1}, 3]]",
		},
		"comment after the anchor of a local-tagged alias that starts a flow sequence": {
			src:  "a: &x # c\n  k: 1\nb: &y\n  - !t *x\n  - 3\nv: [*y]\n",
			want: "[[ # c\n       {k: 1}, 3]]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesTaggedBlockCollection(t *testing.T) {
	t.Parallel()

	const directive = "%TAG !! tag:x,2000:\n---\n"

	// Under a %TAG directive of the "!!" handle, the text keeps the tag of a
	// block collection on a line of its own. A "!!" tag takes its verbatim
	// form. Each entry starts at one column.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"mapping under a core tag": {
			src:  directive + "v: !!map\n  a: 1\n  b: 2\n",
			want: "!<tag:x,2000:map>\n  a: 1\n  b: 2",
		},
		"mapping under a local tag": {
			src:  directive + "v: !t\n  a: 1\n  b: 2\n",
			want: "!t\n  a: 1\n  b: 2",
		},
		"mapping with an empty first value": {
			src:  directive + "v: !t\n  k:\n  b: 1\n",
			want: "!t\n  k: null\n  b: 1",
		},
		"sequence": {
			src:  directive + "v: !!seq\n  - 1\n  - 2\n",
			want: "!<tag:x,2000:seq>\n  - 1\n  - 2",
		},
		"ordered mapping": {
			src:  directive + "v: !!omap\n  - a: 1\n  - b: 2\n",
			want: "!<tag:x,2000:omap>\n  - a: 1\n  - b: 2",
		},
		"tag on its own line": {
			src:  directive + "v:\n  !!seq\n  - 1\n  - 2\n",
			want: "!<tag:x,2000:seq>\n  - 1\n  - 2",
		},
		"anchor before the tag": {
			src:  directive + "v: &x !!w\n  - 1\n  - 2\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2",
		},
		"anchor after the tag": {
			src:  directive + "v: !!w &x\n  - 1\n  - 2\n",
			want: "&x !<tag:x,2000:w>\n  - 1\n  - 2",
		},
		"line comment of the tag": {
			src:  directive + "v: !!w # c\n  - 1\n  - 2\n",
			want: "!<tag:x,2000:w> # c\n  - 1\n  - 2",
		},
		"comment line left of the entries": {
			src:  directive + "v: !!w\n  - 1\n # c\n  - 2\n",
			want: "!<tag:x,2000:w>\n  - 1\n # c\n  - 2",
		},
		"nested collections": {
			src:  directive + "v: !!map\n  k:\n    l: 1\n  m: !!seq\n    - 2\n    - 3\n",
			want: "!<tag:x,2000:map>\n  k:\n    l: 1\n  m: !<tag:x,2000:seq>\n    - 2\n    - 3",
		},
		"block scalar with an indentation indicator": {
			src:  directive + "v: !!seq\n  - |2\n     q\n  - 2\n",
			want: "!<tag:x,2000:seq>\n  - \" q\\n\"\n  - 2",
		},
		"alias of a sequence": {
			src:  directive + "a: &x !!w\n  - 1\n  - 2\nv: *x\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2\n",
		},
		"alias of a sequence under a local tag": {
			src:  directive + "a: &x !t\n  - 1\n  - 2\nv: *x\n",
			want: "!t\n  - 1\n  - 2\n",
		},
		"alias of a mapping": {
			src:  directive + "a: &x !!w\n  k: 1\n  l: 2\nv: *x\n",
			want: "!<tag:x,2000:w>\n  k: 1\n  l: 2\n",
		},
		"alias of a tagged alias": {
			src:  directive + "a: &x !!w\n  - 1\n  - 2\nb: &y !!u *x\nv: *y\n",
			want: "!<tag:x,2000:w>\n  - 1\n  - 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesAnchoredAliasOfAnchorAfterTag(t *testing.T) {
	t.Parallel()

	const directive = "%TAG !! tag:x,2000:\n---\n"

	// An alias can hold an anchor before a tag that the decoder does not
	// honor. The text writes the name of that anchor alone, although the
	// anchor that the alias reads stands after a tag of its own.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tagged flow sequence": {
			src:  "a: !w &x [1, 2]\nv:\n  k: &z !t *x\n",
			want: "k: &z  !w [1, 2]",
		},
		"seq tag": {
			src:  "a: !!seq &x [1, 2]\nv:\n  k: &z !t *x\n",
			want: "k: &z  !!seq [1, 2]",
		},
		"flow mapping in a sequence entry": {
			src:  "a: !w &x {k: 1}\nv:\n  - &z !t *x\n",
			want: "- &z  !w {k: 1}",
		},
		"scalar in a flow sequence": {
			src:  "a: !w &x 1\nv: [&z !t *x]\n",
			want: "[&z !w 1]",
		},
		"scalar in a flow mapping": {
			src:  "a: !w &x 1\nv: {k: &z !t *x}\n",
			want: "{k: &z !w 1}",
		},
		"line comment of the tag of the alias": {
			src:  "a: !w &x [1, 2]\nv:\n  k: &z !t # c\n     *x\n",
			want: "k: &z # c\n   !w [1, 2]",
		},
		"line comment of the tag of the anchor": {
			src:  "a: !w # c\n  &x 1\nv:\n  k: &z !t *x\n",
			want: "k: &z  # c\n  !w 1\n",
		},
		"block mapping": {
			src:  "a: !w &x\n  k: 1\n  l: 2\nv:\n  c: &z !t *x\n  d: 3\n",
			want: "c: &z  !w\n  k: 1\n  l: 2\nd: 3",
		},
		"anchor of the same name on the first key": {
			src:  "a: !w &x\n  &x k: 1\nv:\n  c: &z !t *x\n",
			want: "c: &z  !w\n  &x k: 1\n",
		},
		"block scalar": {
			src:  "a: !w &x |\n  t\nv:\n  k: &z !t *x\n",
			want: "k: &z  !w |\n  t\n",
		},
		"no content": {
			src:  "a: !w &x\nv:\n  k: &z !t *x\n",
			want: "k: &z  null",
		},
		"no content under a str tag": {
			src:  "a: !!str &x\nv:\n  k: &z !t *x\n",
			want: "k: &z \"\"",
		},
		"no content under a secondary tag": {
			src:  directive + "a: !!w &x\nv:\n  k: &z !t *x\n",
			want: "k: &z \"\"",
		},
		"alias of a tagged alias": {
			src:  "a: !w &x 1\nb: &y !u *x\nv:\n  k: &z !t *y\n",
			want: "k: &z  !w 1\n",
		},
		"implicit key": {
			src:  "a: !w &x 0x10\nv:\n  &z !t *x : 1\n",
			want: "&z !w 0x10: 1",
		},
		"explicit key": {
			src:  "a: !w &x 0x10\nv:\n  ? &z !t *x\n  : 1\n",
			want: "? &z !w 0x10\n: 1",
		},
		"inside the anchor of an alias in a flow sequence": {
			src:  "a: !w &x 1\nb: &y\n  - &z !t *x\n  - 2\nv: [*y]\n",
			want: "[[&z !w 1, 2]]",
		},
		"key inside the anchor of an alias in a flow sequence": {
			src:  "a: !w &x 1\nb: &y\n  &z !t *x : 2\nv: [*y]\n",
			want: "[{&z !w 1: 2}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesAnchoredStrAliasOfAnchorAfterTag(t *testing.T) {
	t.Parallel()

	// The decoder reads the str alias of a sequence tag without content as
	// "". In flow text, the str tag and `""` follow the name of the anchor
	// of the alias.
	src := "a: !!seq &x\nb: &y\n  - &z !!str *x\n  - 2\nv: [*y]\n"

	var got struct{ V bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte(src), &got))
	assert.Equal(t, "[[&z !!str \"\", 2]]", got.V.s)

	want := []any{[]any{"", uint64(2)}}

	var reread, stock any

	require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
	assert.Equal(t, want, reread)
	require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
	assert.Equal(t, want, stock)
}

func TestUnmarshalerBytesAliasOfNameWithBlank(t *testing.T) {
	t.Parallel()

	// Each "~" of a source takes the place of the blanks after the name of
	// an anchor. The text is the same as without those blanks, so the
	// collection starts on the line after a colon.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"mapping": {
			src:  "a: &x~\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n  k: 1\n",
		},
		"mapping with more than one entry": {
			src:  "a: &x~\n  k:\n    m: 1\n  l: 2\nv:\n  c: *x\n  d: 3\n",
			want: "c:\n  k:\n    m: 1\n  l: 2\nd: 3",
		},
		"sequence": {
			src:  "a: &x~\n  - 1\n  - 2\nv:\n  c: *x\n",
			want: "c:\n  - 1\n  - 2\n",
		},
		"sequence at the column of its key": {
			src:  "a: &x~\n- 1\n- 2\nv:\n  c: *x\n",
			want: "c:\n - 1\n - 2\n",
		},
		"alias in a sequence entry": {
			src:  "a: &x~\n  k: 1\n  l: 2\nv:\n  - *x\n  - 2\n",
			want: "-\n  k: 1\n  l: 2\n- 2",
		},
		"alias on the line below its key": {
			src:  "a: &x~\n  k: 1\n  l: 2\nv:\n  c:\n    *x\n",
			want: "c:\n    k: 1\n    l: 2\n",
		},
		"alias under a tag": {
			src:  "a: &x~\n  k: 1\n  l: 2\nv: !t *x\n",
			want: "k: 1\nl: 2\n",
		},
		"alias of a tagged alias": {
			src:  "a: &x~\n  k: 1\nb: &y !t *x\nv:\n  c: *y\n",
			want: "c:\n   k: 1\n",
		},
		"alias inside the anchor of an alias": {
			src:  "a: &x~\n  k: 1\nb: &y~\n  s: *x\nv:\n  c: *y\n",
			want: "c:\n  s:\n    k: 1\n",
		},
		"anchor in a sequence entry": {
			src:  "a:\n  - &x~\n    k: 1\nv:\n  c: *x\n",
			want: "c:\n    k: 1\n",
		},
		"anchor on the line below its key": {
			src:  "a:\n  &x~\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n  k: 1\n",
		},
		"tag on the line below the name": {
			src:  "a: &x~\n  !t\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n  !t\n  k: 1\n",
		},
		"properties on the first key": {
			src:  "a: &x~\n  &q !!str k: 1\nv:\n  c: *x\n",
			want: "c:\n  &q !!str k: 1\n",
		},
		"explicit key": {
			src:  "a: &x~\n  ? k\n  : 1\nv:\n  c: *x\n",
			want: "c:\n  ? k\n  : 1\n",
		},
		"empty line below the name": {
			src:  "a: &x~\n\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n\n  k: 1\n",
		},
		"comment line below the name": {
			src:  "a: &x~\n  # d\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n  # d\n  k: 1\n",
		},
		"line comment of the alias": {
			src:  "a: &x~\n  k: 1\nv:\n  c: *x # d\n",
			want: "c: # d\n  k: 1\n",
		},
		"line comment and a flow collection as the last value": {
			src:  "a: &x~\n  k: [1, 2]\nv:\n  - *x # d\n  - 2\n",
			want: "- # d\n  k: [1, 2]\n- 2",
		},
		"line comment and a flow collection as the last item": {
			src:  "a: &x~\n  - 1\n  - {m: 1}\nv:\n  - *x # d\n  - 2\n",
			want: "- # d\n  - 1\n  - {m: 1}\n- 2",
		},
		"line comment and a quoted scalar as the last value": {
			src:  "a: &x~\n  k: \"q\"\nv:\n  c: *x # d\n  d: 3\n",
			want: "c: # d\n  k: \"q\"\nd: 3",
		},
		"line comment and an empty last value": {
			src:  "a: &x~\n  k:\nv:\n  c: *x # d\n  d: 3\n",
			want: "c: # d\n  k: null\nd: 3",
		},
		"line comment and an empty last item": {
			src:  "a: &x~\n  - 1\n  -\nv:\n  - *x # d\n  - 3\n",
			want: "- # d\n  - 1\n  - null\n- 3",
		},
		"tab on a line below the name": {
			src:  "a: &x~\n\t\n  k: 1\nv:\n  c: *x\n",
			want: "c:\n\n  k: 1\n",
		},
		"tab on a line below the name and alias in a sequence entry": {
			src:  "a: &x~\n\t\n  k: 1\nv:\n  - *x\n",
			want: "-\n\n  k: 1\n",
		},
		"carriage returns": {
			src:  "a: &x~\r\n  k: 1\r\nv:\r\n  c: *x\r\n",
			want: "c:\r\n  k: 1\r\n",
		},
	}

	blanks := map[string]string{
		"no blank":   "",
		"space":      " ",
		"two spaces": "  ",
		"tab":        "\t",
		"space, tab": " \t",
	}

	for name, tc := range tcs {
		for blank, text := range blanks {
			t.Run(name+"/"+blank, func(t *testing.T) {
				t.Parallel()

				src := []byte(strings.ReplaceAll(tc.src, "~", text))

				var want struct{ V any }

				require.NoError(t, yaml.Unmarshal(src, &want))

				var got struct{ V bytesValue }

				// With CommentToMap, the text keeps the comments.
				opt := yaml.CommentToMap(yaml.CommentMap{})
				require.NoError(t, yaml.UnmarshalWithOptions(src, &got, opt))
				assert.Equal(t, tc.want, got.V.s)

				var reread, stock any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
				assert.Equal(t, want.V, reread)
				require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
				assert.Equal(t, want.V, stock)
			})
		}
	}
}

func TestUnmarshalerBytesAliasOfNameWithBlankLoneCarriageReturns(t *testing.T) {
	t.Parallel()

	// A lone carriage return ends each line. The name of the anchor holds
	// the one after it, and the text indents the collection below it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"alias in a sequence entry": {
			src:  "a: &x \r  k: 1\rv:\r  - *x\r  - 2\r",
			want: "-\n  k: 1\n- 2",
		},
		"alias on the line below its key": {
			src:  "a: &x \r  k: 1\rv:\r  c:\r    *x\r  d: 3\r",
			want: "c:\n    k: 1\nd: 3",
		},
		"mapping with more than one entry": {
			src:  "a: &x \r  k: 1\r  l: 2\rv:\r  c: *x\r  d: 3\r",
			want: "c:\n  k: 1\n  l: 2\nd: 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesAliasLoneCarriageReturns(t *testing.T) {
	t.Parallel()

	// The text of an alias in a document whose lines end with lone carriage
	// returns is the text of the same document with line feeds. So each
	// source holds line feeds, and the test replaces them.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"mapping before an entry": {
			src:  "a: &x\n  k: 1\n  l: 2\nv:\n  c: *x\n  d: 3\n",
			want: "c:\n  k: 1\n  l: 2\nd: 3",
		},
		"mapping in a sequence entry": {
			src:  "a: &x\n  k: 1\nv:\n  - *x\n  - 2\n",
			want: "-\n  k: 1\n- 2",
		},
		"sequence": {
			src:  "a: &x\n  - 1\n  - 2\nv:\n  c: *x\n",
			want: "c:\n  - 1\n  - 2\n",
		},
		"sequence entries at the first column": {
			src:  "a: &x\n- 1\n- 2\nv:\n- *x\n- 3\n",
			want: "-\n - 1\n - 2\n- 3",
		},
		"alias right of the indent of its line": {
			src:  "a: &x\n  k: 1\n  l: 2\nv:\n  - - c: *x\n      d: 3\n",
			want: "- - c:\n     k: 1\n     l: 2\n    d: 3",
		},
		"alias under a tag": {
			src:  "a: &x\n  k: 1\n  l: 2\nv:\n  c: !t *x\n",
			want: "c:\n  k: 1\n  l: 2\n",
		},
		"alias inside the anchor of an alias": {
			src:  "a: &x\n  k: 1\nb: &y\n  s: *x\n  t: 2\nv:\n  c: *y\n",
			want: "c:\n  s:\n    k: 1\n  t: 2\n",
		},
		"line comment of the alias": {
			src:  "a: &x\n  k: 1\nv:\n  - *x # d\n  - 2\n",
			want: "- # d\n  k: 1\n- 2",
		},
		"block scalar": {
			src:  "a: &x |\n  p\n  q\nv:\n  c: *x\n  d: 3\n",
			want: "c: |\n  p\n  q\nd: 3",
		},
		"block scalar with an indentation indicator at the first column": {
			src:  "a: &x |2\n   p\n  q\nv:\n- *x\n- 3\n",
			want: "- \" p\\nq\\n\"\n- 3",
		},
		"block scalar with an indentation indicator behind a tagged alias": {
			src:  "a: &x |2\n  lit\nb: &y !t *x\nv:\n  c: *y\n",
			want: "c: \"lit\\n\"\n",
		},
		"block scalar with an indentation indicator and more indented lines behind a tagged alias": {
			src:  "a: &x |2\n   lit\n  b\nb: &y !t *x\nv:\n  - *y\n  - 2\n",
			want: "- \" lit\\nb\\n\"\n- 2",
		},
		"block scalar with an indentation indicator behind two tagged aliases": {
			src:  "a: &x |2\n   p\n  q\nb: &y !t *x\nc: &z !t *y\nv:\n  - - c: !t *z # d\n      d: 3\n",
			want: "- - c: \" p\\nq\\n\" # d\n    d: 3",
		},
		"quoted scalar on two lines": {
			src:  "a: &x \"p\n  q\"\nv:\n  c: *x\n",
			want: "c: \"p\n  q\"",
		},
		"flow collection on two lines": {
			src:  "a: &x [1,\n  2]\nv:\n  c: *x\n",
			want: "c: [1,\n  2]",
		},
	}

	breaks := map[string]string{
		"line feeds":            "\n",
		"lone carriage returns": "\r",
	}

	for name, tc := range tcs {
		for lineBreak, text := range breaks {
			t.Run(name+"/"+lineBreak, func(t *testing.T) {
				t.Parallel()

				src := []byte(strings.ReplaceAll(tc.src, "\n", text))

				var want struct{ V any }

				require.NoError(t, yaml.Unmarshal(src, &want))

				var got struct{ V bytesValue }

				// With CommentToMap, the text keeps the comments.
				opt := yaml.CommentToMap(yaml.CommentMap{})
				require.NoError(t, yaml.UnmarshalWithOptions(src, &got, opt))
				assert.Equal(t, tc.want, got.V.s)

				var reread, stock any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
				assert.Equal(t, want.V, reread)
				require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
				assert.Equal(t, want.V, stock)
			})
		}
	}
}

func TestUnmarshalerBytesAliasOfReferenceWithoutFinalNewline(t *testing.T) {
	t.Parallel()

	// The value of the anchor ends its document without a line break. An
	// entry or a comment can follow the text of an alias, so that text ends
	// its last line. A block scalar then takes strip chomping, because its
	// value does not hold the added line break. A blank after an alias gives
	// the line break of the document to the name of the alias. A scalar whose
	// lines all end keeps its header. A scalar without text takes double
	// quotes. So does a scalar with an indentation indicator, and one that is
	// an explicit key. The same holds for a scalar whose value ends in a
	// space or a tab, or whose first content line starts with a tab.
	tcs := map[string]struct {
		ref  string
		src  string
		want string
	}{
		"block scalar": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  c: *x # d\n",
			want: "c: |- # d\n  t\n",
		},
		"keep chomping": {
			ref:  "a: &x |+\n  t",
			src:  "v:\n  c: *x # d\n",
			want: "c: |- # d\n  t\n",
		},
		"value outside the text": {
			ref:  "a: &x >\n  t",
			src:  "v:\n  c: *x # d\nw: 1\n",
			want: "c: >- # d\n  t\n",
		},
		"last value of a mapping": {
			ref:  "a: &x\n  k: |\n    t",
			src:  "v:\n  - *x # d\n",
			want: "- # d\n  k: |-\n    t\n",
		},
		"last item of a sequence": {
			ref:  "a: &x\n  - 1\n  - !!str |\n    t",
			src:  "v:\n  - *x # d\n",
			want: "- # d\n  - 1\n  - !!str |-\n    t\n",
		},
		"alias of a scalar that ends its line": {
			ref:  "z: &z |\n  t\na: &x\n  k: *z",
			src:  "v:\n  - *x # d\n",
			want: "- # d\n  k: |\n    t\n",
		},
		"strip chomping before an entry": {
			ref:  "a: &x |-\n  t",
			src:  "v:\n  c: *x # d\n  d: 3\n",
			want: "c: |- # d\n  t\nd: 3",
		},
		"strip chomping before a comment": {
			ref:  "a: &x |-\n  t",
			src:  "v:\n  - *x # d\n  # f\n",
			want: "- |- # d\n  t\n# f\n",
		},
		"flow collection as the last value": {
			ref:  "a: &x\n  k: [1]",
			src:  "v:\n  - *x # d\n  - 2\n",
			want: "- # d\n  k: [1]\n- 2",
		},
		"blank before an entry of a sequence": {
			ref:  "a: &x 1",
			src:  "v:\n  - *x \n  - 3\n",
			want: "- 1\n- 3",
		},
		"blank before an entry of a mapping": {
			ref:  "a: &x 1",
			src:  "v:\n  a: *x \n  b: 3\n",
			want: "a: 1\nb: 3",
		},
		"blank after an alias of a string tag over an empty sequence tag": {
			ref:  "a: &x !!seq\nr: &r !!str *x",
			src:  "v:\n  - *r \n  - 3\n",
			want: "- !!str \"\"\n- 3",
		},
		"blank after an alias of a block scalar at the end of the text": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  - *x \nw: 1\n",
			want: "- |-\n  t\n",
		},
		"blank after an alias of a sequence that ends with a block scalar": {
			ref:  "a: &x\n  - |\n    t",
			src:  "v:\n  - *x \nw: 1\n",
			want: "-\n  - |-\n    t\n",
		},
		"blank after an alias of a scalar with strip chomping before an entry": {
			ref:  "a: &x |-\n  t",
			src:  "v:\n  - *x \n  - 3\n",
			want: "- |-\n  t\n- 3",
		},
		"entry of a mapping": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  c: *x\n  d: 3\n",
			want: "c: |-\n  t\nd: 3",
		},
		"entry of a sequence after a folded scalar": {
			ref:  "a: &x >\n  t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- >-\n  t\n- 3",
		},
		"entry after keep chomping": {
			ref:  "a: &x |+\n  t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- |-\n  t\n- 3",
		},
		"entry after a line comment": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  c: *x # d\n  d: 3\n",
			want: "c: |- # d\n  t\nd: 3",
		},
		"entry after a header with a comment": {
			ref:  "a: &x | # h\n  t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- |- # h\n  t\n- 3",
		},
		"entry after the last value of a mapping": {
			ref:  "a: &x\n  k: |\n    t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "-\n  k: |-\n    t\n- 3",
		},
		"entry after an alias of an alias": {
			ref:  "a: &x |\n  t",
			src:  "b: &y\n  - *x\nv:\n  - *y\n  - 3\n",
			want: "-\n  - |-\n    t\n- 3",
		},
		"entry after a tagged alias": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  - !!str *x\n  - 3\n",
			want: "- !!str  |-\n  t\n- 3",
		},
		"entry after an indentation indicator": {
			ref:  "a: &x |2+\n   t\n  u",
			src:  "v:\n  - - *x\n  - 3\n",
			want: "- - \" t\\nu\"\n- 3",
		},
		"indentation indicator under a core tag": {
			ref:  "a: &x |2+\n  aGk=",
			src:  "v: !!binary *x\n",
			want: "!!binary  \"aGk=\"\n",
		},
		"entry of an explicit key": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  ? a\n  : *x\n  ? b\n  : 1\n",
			want: "? a\n: |-\n  t\n? b\n: 1",
		},
		"comment line": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  - *x\n  # f\n",
			want: "- |-\n  t\n# f\n",
		},
		"comment line after a line comment": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  - 1\n  - *x # d\n  # f\n",
			want: "- 1\n- |- # d\n  t\n# f\n",
		},
		"comment line past the indent of the scalar": {
			ref:  "a: &x |\n  t",
			src:  "v:\n  - *x\n      # f\n  - 3\n",
			want: "- |-\n  t\n# f\n- 3",
		},
		"scalar without content before empty lines": {
			ref:  "a: &x |+",
			src:  "v:\n  - *x\n\n\n  - 3\n",
			want: "- \"\"\n- 3",
		},
		"scalar without content before a comment line": {
			ref:  "a: &x |",
			src:  "v:\n  - *x\n      # f\n  - 3\n",
			want: "- \"\"\n# f\n- 3",
		},
		"last line of blanks after keep chomping": {
			ref:  "a: &x |+\n  ",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- \"\\n\"\n- 3",
		},
		"last line of blanks past the indent of the scalar": {
			ref:  "a: &x |2\n  t\n    ",
			src:  "v:\n  - - *x\n  - 3\n",
			want: "- - \"t\\n  \"\n- 3",
		},
		"tab at the start of the first line": {
			ref:  "a: &x |\n  \tt\n  u",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- \"\\tt\\nu\"\n- 3",
		},
		"explicit key without a colon": {
			ref:  "a:\n  ? &x |\n    t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- |-\n    t\n- 3",
		},
		"last explicit key of a mapping without a colon": {
			ref:  "a: &x\n  ? |\n    t",
			src:  "v:\n  - *x\n  - 3\n",
			want: "-\n  ? \"t\"\n  : null\n- 3",
		},
		"strip chomping before an entry of its own document": {
			ref:  "a:\n  k: &x |-\n    t\n  j: 1",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- |-\n    t\n- 3",
		},
		"indent of the next line after keep chomping": {
			ref:  "a: &x\n  k: |+\n    t\n  ",
			src:  "v:\n  - *x\n  - 3\n",
			want: "-\n  k: |+\n    t\n- 3",
		},
		"line of blanks after a header without content": {
			ref:  "a: &x |2\n  ",
			src:  "v:\n  -\n    *x\n  - 3\n",
			want: "-\n  \"\"\n- 3",
		},
		"header with a comment that ends its line": {
			ref:  "a: &x | # h\n",
			src:  "v:\n  - *x\n  # f\n",
			want: "- \"\" # h\n# f\n",
		},
		"alias as the whole value": {
			ref:  "a: &x |\n  t",
			src:  "v: *x\n",
			want: "|-\n  t\n",
		},
		"last line of blanks after strip chomping": {
			ref:  "a: &x |-\n  t\n  ",
			src:  "v:\n  - *x\n  - 3\n",
			want: "- |-\n  t\n- 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			refs := func() yaml.DecodeOption {
				return yaml.ReferenceReaders(strings.NewReader(tc.ref))
			}

			var want struct{ V any }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &want, refs()))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, refs(), opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))

			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesFlowPairAliasOfReferenceWithoutFinalNewline(t *testing.T) {
	t.Parallel()

	// The text of a pair of a flow sequence starts the scalar of an alias
	// past the column of the first token of the pair. The scalar ends its
	// document without a line break, and the text ends its line.
	refs := yaml.ReferenceReaders(strings.NewReader("a: &x |2+\n   t\n  u"))

	var got struct{ V []bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte("v: [k:\n  *x]\n"), &got, refs))
	require.Len(t, got.V, 1)
	assert.Equal(t, "k:\n \" t\\nu\"\n", got.V[0].s)

	var reread, stock any

	want := map[string]any{"k": " t\nu"}

	require.NoError(t, yaml.Unmarshal([]byte(got.V[0].s), &reread))
	assert.Equal(t, want, reread)
	require.NoError(t, up.Unmarshal([]byte(got.V[0].s), &stock))
	assert.Equal(t, want, stock)
}

func TestUnmarshalerBytesExplicitKeyWithoutFinalNewline(t *testing.T) {
	t.Parallel()

	// The block scalar of an explicit key without a colon ends the input
	// without a line break. The text writes the scalar in double quotes, and
	// a colon on the line after the key. A scalar that ends a collection in
	// the key keeps its header. The text ends the last line of that scalar,
	// and the header takes strip chomping when the value does not hold that
	// line break.
	tcs := map[string]struct {
		ref  string
		src  string
		want string
		// Go-yaml refuses a text with a collection as a key.
		refused bool
	}{
		"mapping": {
			src:  "v:\n  ? |\n    t",
			want: "? \"t\"\n: null\n",
		},
		"mapping in a sequence": {
			src:  "v:\n  - 1\n  - ? |\n      t",
			want: "- 1\n- ? \"t\"\n  : null\n",
		},
		"mapping under a tag": {
			src:  "v: !!map\n  ? |\n    t",
			want: "!!map\n  ? \"t\"\n  : null\n",
		},
		"later entry": {
			src:  "v:\n  ? a\n  ? |\n    t",
			want: "? a\n: null\n? \"t\"\n: null\n",
		},
		"folded scalar": {
			src:  "v:\n  ? >\n    t\n    u",
			want: "? \"t u\"\n: null\n",
		},
		"keep chomping": {
			src:  "v:\n  ? |+\n    t",
			want: "? \"t\"\n: null\n",
		},
		"anchor": {
			src:  "v:\n  ? &a |\n    t",
			want: "? &a \"t\"\n: null\n",
		},
		"tag": {
			src:  "v:\n  ? !!str |\n    t",
			want: "? !!str \"t\"\n: null\n",
		},
		"comment after the header": {
			src:  "v:\n  ? | # h\n    t",
			want: "? \"t\" # h\n: null\n",
		},
		"scalar without content": {
			src:  "v:\n  ? |",
			want: "? \"\"\n: null\n",
		},
		"last line of blanks after keep chomping": {
			src:  "v:\n  ? |+\n    ",
			want: "? \"\\n\"\n: null\n",
		},
		"last line of blanks past the indent of the scalar": {
			src:  "v:\n  ? |\n    t\n     ",
			want: "? \"t\\n \"\n: null\n",
		},
		"indentation indicator": {
			src:  "v:\n  ? |2+\n     t\n    u",
			want: "? \" t\\nu\"\n: null\n",
		},
		"indentation indicator before a line of blanks": {
			src:  "v:\n  ? |2\n      ",
			want: "? \"  \"\n: null\n",
		},
		"scalar at the end of a mapping key": {
			src:     "v:\n  ? a: 1\n    b: |\n      t",
			want:    "? a: 1\n  b: |-\n    t\n: null\n",
			refused: true,
		},
		"scalar at the end of a sequence key": {
			src:     "v:\n  ? - 1\n    - |\n      t",
			want:    "? - 1\n  - |-\n    t\n: null\n",
			refused: true,
		},
		"explicit key in an explicit key": {
			src:     "v:\n  ? ? |\n      t",
			want:    "? ? \"t\"\n  : null\n: null\n",
			refused: true,
		},
		"alias as the whole value": {
			ref:  "a: &x\n  ? |\n    t",
			src:  "v: *x",
			want: "? \"t\"\n: null\n",
		},
		"alias of an indentation indicator before a line of blanks": {
			ref:  "a: &x\n  ? |2\n      ",
			src:  "v: *x",
			want: "? \"  \"\n: null\n",
		},
		"alias of an explicit key in an explicit key": {
			ref:     "a: &x\n  ? ? |\n      t",
			src:     "v:\n  - *x\n  - 3\n",
			want:    "-\n  ? ? \"t\"\n    : null\n  : null\n- 3",
			refused: true,
		},
		"scalar that ends its line": {
			src:  "v:\n  ? |\n    t\n",
			want: "? \"t\\n\"\n: null\n",
		},
		"value of an explicit key with a colon": {
			src:  "v:\n  ? a\n  : |\n    t",
			want: "? a\n: |-\n  t\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			refs := func() yaml.DecodeOption {
				return yaml.ReferenceReaders(strings.NewReader(tc.ref))
			}

			var want struct{ V any }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &want, refs()))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, refs(), opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			err := up.Unmarshal([]byte(got.V.s), &stock)
			if tc.refused {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)

			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesKeepScalarWithoutFinalNewline(t *testing.T) {
	t.Parallel()

	// A line of blanks that is the only line under a "+" header is an empty
	// line of the scalar, although no line break ends it. The text writes the
	// value of such a scalar in double quotes, so it holds that line at any
	// indent.
	tcs := map[string]struct {
		ref  string
		src  string
		want string
	}{
		"blanks as wide as the indent of the value": {
			src:  "v:\n  k: |+\n  ",
			want: "k: \"\\n\"\n",
		},
		"fewer blanks than the indent of the value": {
			src:  "v:\n  k: |+\n ",
			want: "k: \"\\n\"\n",
		},
		"more blanks than the indent of the value": {
			src:  "v:\n  k: |+\n    ",
			want: "k: \"\\n\"\n",
		},
		"empty line before the blanks": {
			src:  "v:\n  k: |+\n\n  ",
			want: "k: \"\\n\"\n",
		},
		"text before the blanks": {
			src:  "v:\n  k: |+\n    t\n  ",
			want: "k: |+\n  t\n",
		},
		"clip chomping": {
			src:  "v:\n  k: |\n  ",
			want: "k: \"\"\n",
		},
		"strip chomping after text": {
			src:  "v:\n  k: |-\n    t\n  ",
			want: "k: |-\n  t\n",
		},
		"folded scalar": {
			src:  "v:\n  k: >+\n  ",
			want: "k: \"\\n\"\n",
		},
		"comment after the header": {
			src:  "v:\n  k: |+ # c\n  ",
			want: "k: \"\\n\" # c\n",
		},
		"anchor and tag": {
			src:  "v:\n  k: &a !!str |+\n  ",
			want: "k: &a !!str \"\\n\"\n",
		},
		"indentation indicator": {
			src:  "v:\n  k: |2+\n  ",
			want: "k: \"\\n\"\n",
		},
		"sequence": {
			src:  "v:\n  - 1\n  - |+\n  ",
			want: "- 1\n- \"\\n\"\n",
		},
		"mapping under a tag": {
			src:  "v:\n  - !t\n    k: |+\n  ",
			want: "- !t\n  k: \"\\n\"\n",
		},
		"value of an explicit key": {
			src:  "v:\n  ? a\n  : |+\n  ",
			want: "? a\n: \"\\n\"\n",
		},
		"alias as the whole value": {
			ref:  "a: &x\n  k: |+\n  ",
			src:  "v: *x",
			want: "k: \"\\n\"\n",
		},
		"alias in a collection": {
			ref:  "a: &x\n  k: |+\n  ",
			src:  "v:\n  - *x",
			want: "-\n  k: \"\\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			refs := func() yaml.DecodeOption {
				return yaml.ReferenceReaders(strings.NewReader(tc.ref))
			}

			var want struct{ V any }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &want, refs()))

			var got struct{ V bytesValue }

			// With CommentToMap, the text keeps the comments.
			opt := yaml.CommentToMap(yaml.CommentMap{})
			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, refs(), opt))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}

	t.Run("scalar as the whole value", func(t *testing.T) {
		t.Parallel()

		var got struct{ A struct{ V bytesValue } }

		require.NoError(t, yaml.Unmarshal([]byte("a:\n  v: |+\n  "), &got))
		assert.Equal(t, "\"\\n\"\n", got.A.V.s)
	})
}

func TestUnmarshalerBytesSecondaryTaggedAliasLoop(t *testing.T) {
	t.Parallel()

	// An alias inside its own anchor leads back to itself, and so do two
	// anchors that hold an alias of each other. The formatter follows each
	// alias of a loop one time. The decoder reads the loop as a null, which
	// is an empty string under such a tag.
	const directive = "%TAG !! tag:x,2000:\n---\n"

	tcs := map[string]struct {
		src  string
		want string
	}{
		"alias of its own anchor": {
			src:  directive + "v: &x !!u *x\n",
			want: "\"\"",
		},
		"loop of two anchors": {
			src:  directive + "a: &x [1]\nb: &y !!u *x\nc: &x !!u *y\nv: !!u *x\n",
			want: "\"\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)
		})
	}
}

func TestUnmarshalerBytesSecondaryTaggedAliasChainCost(t *testing.T) {
	t.Parallel()

	// The number of calls to the resolver counts the steps that the decoder
	// and the formatter take along the aliases of a chain. The calls grow
	// with the length of the chain, not with its square.
	calls := func(n int) int {
		var sb strings.Builder

		sb.WriteString("%TAG !! tag:x,2000:\n---\na0: &a0\n  - 1\n  - 2\n")

		for i := 1; i <= n; i++ {
			fmt.Fprintf(&sb, "a%[1]d: &a%[1]d !!u *a%[2]d\n", i, i-1)
		}

		fmt.Fprintf(&sb, "v: !!u *a%d\n", n)

		file, err := yamlparse.ParseBytes([]byte(sb.String()), 0)
		require.NoError(t, err)

		body := file.Docs[len(file.Docs)-1].Body
		b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
		ast.Walk(b, body)

		count := 0
		dec := yaml.NewDecoder(
			bytes.NewReader(nil),
			yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
				count++

				node, ok := b.bound[alias]

				return node, ok
			}),
		)

		var got struct{ V bytesValue }

		require.NoError(t, dec.DecodeFromNode(body, &got))
		assert.Equal(t, "- 1\n- 2\n", got.V.s)

		return count
	}

	short, long := calls(100), calls(200)
	assert.Less(t, long, 3*short, "%d calls for 100 aliases", short)
}

func TestUnmarshalLocalTagOnScalar(t *testing.T) {
	t.Parallel()

	// The decoder reads a scalar under a local tag as its string, and it
	// refuses a second tag on the node.
	tcs := map[string]struct {
		src  string
		want map[string]any
	}{
		"integer": {src: "c: !u 1\n", want: map[string]any{"c": "1"}},
		"null":    {src: "c: !u null\n", want: map[string]any{"c": "null"}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got map[string]any

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("second tag", func(t *testing.T) {
		t.Parallel()

		var got any

		require.Error(t, yaml.Unmarshal([]byte("c: !u !!int 1\n"), &got))
	})
}

func TestUnmarshalerBytesEmptyKeyColonLeftOfProps(t *testing.T) {
	t.Parallel()

	// An empty key of a block mapping can have a tag or an anchor on a
	// line above its colon. The text that an unmarshaler gets keeps the
	// indent of the colon. A colon left of the column of the mapping
	// starts its line in the text. When the text starts at the tag, the
	// lines of the mapping keep their own indent. Go-yaml refuses each document.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"tag": {
			src:  "v:\n  a:\n    !t\n   : b\n",
			want: "a:\n  !t\n null: b",
		},
		"anchor": {
			src:  "v:\n  a:\n    &x\n   : b\n",
			want: "a:\n  &x\n null: b",
		},
		"text that starts at the tag": {
			src:  "v: !t\n : 1\n b:\n  c: 1\n",
			want: "!t\nnull: 1\nb:\n c: 1",
		},
		"secondary tag directive": {
			src:  "%TAG !! tag:x,2000:\n---\nv:\n  a:\n    !t\n   : b\n",
			want: "a:\n  !t\n null: b",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesSecondaryHandlePrefix(t *testing.T) {
	t.Parallel()

	const (
		comma   = "%TAG !! tag:x,2000:\n---\n"
		noComma = "%TAG !! tag:x:\n---\n"
	)

	// Some documents have a %TAG line that gives the "!!" handle a custom
	// prefix. The text that an unmarshaler gets does not hold that line. It
	// writes each "!!" tag in its verbatim form, with "%2C" for a "," in a
	// flow collection, and each core tag in its "!!" form. Inside a flow
	// collection and on the key of an alias, it writes a block scalar
	// double-quoted. Go-yaml reads each text as the document reads the
	// value.
	tcs := map[string]struct {
		comments bool
		src      string
		want     string
	}{
		"block mapping": {
			src:  comma + "v: !t\n  a: 1\n",
			want: "!t\n  a: 1",
		},
		"flow sequence": {
			src:  comma + "v: !t [1]\n",
			want: "!t [1]",
		},
		"flow sequence after an anchor": {
			src:  comma + "v: &a !t [1]\n",
			want: "!t [1]",
		},
		"flow sequence in a flow sequence": {
			src:  comma + "v: [!t [1]]\n",
			want: "[!t [1]]",
		},
		"line comment of the tag of a collection": {
			comments: true,
			src:      comma + "v: !t # k\n  a: 1\n",
			want:     "!t # k\n  a: 1",
		},
		"secondary tag outside the scalar tags": {
			src:  comma + "v:\n  c: !!u 1\n",
			want: "c: !<tag:x,2000:u> 1",
		},
		"secondary scalar tag in a flow sequence": {
			src:  noComma + "v: [!!u 1, !!int 2]\n",
			want: "[!<tag:x:u> 1, !<tag:x:int> 2]",
		},
		"verbatim form with a comma in a flow sequence": {
			src:  comma + "v: [!!u 1, !!int 2]\n",
			want: "[!<tag:x%2C2000:u> 1, !<tag:x%2C2000:int> 2]",
		},
		"tag above its scalar": {
			src:  comma + "v:\n  c: !t\n    1\n",
			want: "c: !t\n  1",
		},
		"tag above an alias of an integer": {
			src:  comma + "x: &x 0x10\nv:\n  c: !!u\n    *x\n",
			want: "c:\n  !<tag:x,2000:u> \"16\"",
		},
		"alias of a null": {
			src:  comma + "x: &x\nv:\n  c: !!u *x\n",
			want: "c: \"\"",
		},
		"block scalar under a secondary tag": {
			src:  comma + "v:\n  c: !!u |\n    x\n",
			want: "c: !<tag:x,2000:u> |\n  x",
		},
		"block scalar under a verbatim tag": {
			src:  comma + "v:\n  c: !<tag:x,2000:u> |\n    x\n",
			want: "c: !<tag:x,2000:u> |\n  x",
		},
		"block scalar under a core tag": {
			src:  comma + "v:\n  c: !<tag:yaml.org,2002:binary> |\n    aGVsbG8=\n",
			want: "c: !!binary |\n  aGVsbG8=",
		},
		"alias of a block scalar": {
			src:  noComma + "x: &x !!u |\n  x\nv:\n  d: [*x]\n  *x : 1\n  c: *x\n",
			want: "d: [!<tag:x:u> \"x\\n\"]\n!<tag:x:u> \"x\\n\": 1\nc: !<tag:x:u> |\n  x",
		},
		"tag above an alias of a block scalar": {
			src:  noComma + "x: &x !!u |\n  x\nv:\n  c: !!u\n    *x\n",
			want: "c:\n  !<tag:x:u> |\n    x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesFlowKeyWithoutColonEndsLine(t *testing.T) {
	t.Parallel()

	// The implicit key of a pair without a colon in a flow mapping can end
	// its line. The text that an unmarshaler gets then writes the colon on
	// the line of that key, after a blank. It drops the blanks before the
	// line break of the key. A plain "<<" key keeps its line break, so the
	// colon does not make it a merge key. The tokens of yamlscan put the line
	// break after a tag in the tag token, so the test parses those tokens.
	// Upstream marks the rows whose text go-yaml reads as the document reads
	// the value.
	tcs := map[string]struct {
		src      string
		want     string
		upstream bool
	}{
		"custom tag": {
			src:      "v: {!t\n  }\n",
			want:     "v: {null : null  }",
			upstream: true,
		},
		"tab after a string tag": {
			src:      "v: {!!str\t\n  ,}\n",
			want:     "v: {!!str \"\" : null}",
			upstream: true,
		},
		"merge key": {
			src:  "v: {<< \n  }\n",
			want: "v: {<< \n  : null  }",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			decode := func(text string, v any) {
				t.Helper()

				file, err := yamlparse.Parse(yamlscan.Tokenize(text), yamlparse.ParseComments)
				require.NoError(t, err)
				require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(file.Docs[0].Body, v))
			}

			var got bytesValue

			decode(tc.src, &got)
			assert.Equal(t, tc.want, strings.TrimSpace(got.s))

			var want, reread any

			decode(tc.src, &want)
			decode(got.s, &reread)
			assert.Equal(t, want, reread)

			if !tc.upstream {
				return
			}

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.s), &stock))
			assert.Equal(t, want, stock)
		})
	}
}

func TestUnmarshalerBytesColonCommentAboveValue(t *testing.T) {
	t.Parallel()

	// The parser copy can give the line comment after the ":" of a key to
	// a node of the value below the key. With CommentToMap, the text that
	// an unmarshaler gets still writes that comment right after the ":".
	// The text of the value leaves the comment out, also when an alias
	// writes out that value. A block scalar keeps its own comment after
	// its indicator.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"scalar below a commented colon": {
			src:  "v:\n  a: # d\n    b\n",
			want: "a: # d\n  b",
		},
		"flow sequence below a commented colon": {
			src:  "v:\n  a: # d\n    [a,\n     b]\n",
			want: "a: # d\n  [a,\n   b]",
		},
		"block scalar below a commented colon": {
			src:  "v:\n  a: # d\n    | # e\n      b\n",
			want: "a: # d\n  | # e\n    b",
		},
		"scalar below the commented colon of the key": {
			src:  "v: # d\n  b\n",
			want: "b",
		},
		"block scalar below the commented colon of the key": {
			src:  "v: # d\n  | # e\n    b\n",
			want: "| # e\n    b",
		},
		"alias of a scalar below a commented colon": {
			src:  "x: # d\n  &x b\nv: *x\n",
			want: "b",
		},
		"alias in a mapping of a scalar below a commented colon": {
			src:  "x: # d\n  &x b\nv:\n  k: *x\n",
			want: "k: b",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesMovedCommentsAboveAlias(t *testing.T) {
	t.Parallel()

	// The parser copy moves the comments of the value of a pair after the
	// first to the foot comment of the pair, also for a scalar or the name
	// of an alias. With CommentToMap, the text that an unmarshaler gets
	// writes them where the document has them. The comment map files them
	// as comments of the value.
	tcs := map[string]struct {
		src      string
		want     string
		comments yaml.CommentMap
	}{
		"alias below comment lines": {
			src:      "x: &x 1\nv:\n  - a:\n      # t\n      # u\n      *x\n",
			want:     "- a:\n    # t\n    # u\n    1",
			comments: yaml.CommentMap{"$.v[0].a": {yaml.HeadComment(" t", " u")}},
		},
		"alias below comment lines above the colon of an explicit key": {
			src:      "x: &x 1\nv:\n  - ? a\n    # t\n    # u\n    : *x\n",
			want:     "- ? a\n  # t\n  # u\n  : 1",
			comments: yaml.CommentMap{"$.v[0].a": {yaml.HeadComment(" t", " u")}},
		},
		"scalar below comment lines": {
			src:      "v:\n  - a:\n      # t\n      # u\n      b\n",
			want:     "- a:\n    # t\n    # u\n    b",
			comments: yaml.CommentMap{"$.v[0].a": {yaml.HeadComment(" t", " u")}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			comments := yaml.CommentMap{}

			var v any

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &v, yaml.CommentToMap(comments)))
			assert.Equal(t, tc.comments, comments)
		})
	}
}

func TestUnmarshalerBytesKeptEmptyLinesBeforeCommentLine(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the empty lines at the end
	// of a block scalar with the keep indicator "+" without spaces. It
	// does so also when a comment line or the end of the document follows
	// the scalar.
	tcs := map[string]struct {
		src      string
		want     string
		comments bool
	}{
		"comment line after the scalar": {
			src:  "v:\n  b: |+\n    lit\n    \n    \n  # c\n",
			want: "b: |+\n  lit\n\n\n",
		},
		"comment line after the scalar with comments": {
			src:      "v:\n  b: |+\n    lit\n    \n    \n  # c\n",
			want:     "b: |+\n  lit\n\n\n# c\n",
			comments: true,
		},
		"end of the document": {
			src:  "v:\n  b: |+\n    lit\n    \n    \n",
			want: "b: |+\n  lit\n\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
		})
	}
}

func TestUnmarshalerBytesFlowPairValueLeftOfKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes each pair of a flow
	// sequence in braces and keeps the document column of each line below
	// the colon. So the value can start left of its key, in the document
	// or because an alias widens the text before the key. Go-yaml reads
	// such a value of a pair without braces as no value. It reads a flow
	// mapping without that rule.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"value left of its key in the document": {
			src:  "v: [x, a:\n  b]\n",
			want: "[x, {a:\n  b}]",
		},
		"alias before the key": {
			src:  "x: &x aaaaaaaaaaaa\nv: [*x, a:\n          b]\n",
			want: "[aaaaaaaaaaaa, {a:\n          b}]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestResolveAliasScalarTagOnCollection(t *testing.T) {
	t.Parallel()

	mapping := reflect.TypeFor[map[string]any]()
	sequence := reflect.TypeFor[[]any]()

	// Under ResolveAlias, the decoder keeps whether the node that an alias
	// reads holds a mapping or a sequence under its tags, anchors, and
	// aliases. A "!!str" or "!!null" tag refuses such a node.
	tcs := map[string]struct {
		dst   reflect.Type
		src   reflect.Type
		input string
	}{
		"str on an alias of a sequence": {
			input: "a: &k [1]\np: !!str *k\n",
			dst:   reflect.TypeFor[string](),
			src:   sequence,
		},
		"null on an alias of a mapping": {
			input: "a: &k {x: 1}\np: !!null *k\n",
			src:   mapping,
		},
		"str on an alias of a tagged sequence": {
			input: "a: &k !t [1]\np: !!str *k\n",
			dst:   reflect.TypeFor[string](),
			src:   sequence,
		},
		"null on an alias of a tagged alias": {
			input: "a: &k [1]\nb: &j !t *k\np: !!null *j\n",
			src:   sequence,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := parseBody(t, tc.input)

			var v any

			var typeErr *up.TypeError

			err := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &v)
			require.ErrorAs(t, err, &typeErr)
			assert.Equal(t, tc.dst, typeErr.DstType)
			assert.Equal(t, tc.src, typeErr.SrcType)
		})
	}
}

func TestResolveAliasTaggedAliasChain(t *testing.T) {
	t.Parallel()

	// Each anchor of the chain holds a "!!str" tag over an alias of the
	// anchor before it.
	const n = 50

	var sb strings.Builder

	sb.WriteString("a0: &a0 x\n")

	for i := 1; i < n; i++ {
		fmt.Fprintf(&sb, "a%[1]d: &a%[1]d !!str *a%[2]d\n", i, i-1)
	}

	body := parseBody(t, sb.String())

	var resolved any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &resolved))

	var walked any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil)).DecodeFromNode(body, &walked))

	m, ok := resolved.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "x", m[fmt.Sprintf("a%d", n-1)])
	assert.Equal(t, walked, resolved)
}

func TestResolveAliasTaggedAliasChainCost(t *testing.T) {
	t.Parallel()

	// The number of calls to the resolver counts the steps that the decoder
	// takes along the aliases of a chain. For a chain that leads to a
	// scalar, the calls grow with its length. A chain that ends in a loop
	// or in a mapping takes calls that grow with the square of its length.
	const (
		linear    = 3
		quadratic = 5
	)

	decodeAny := func(d *yaml.Decoder, body ast.Node) error {
		var v any

		return d.DecodeFromNode(body, &v)
	}
	decodeStrings := func(d *yaml.Decoder, body ast.Node) error {
		var v map[string]string

		return d.DecodeFromNode(body, &v)
	}
	decodeAnys := func(d *yaml.Decoder, body ast.Node) error {
		var v map[string]any

		return d.DecodeFromNode(body, &v)
	}
	decodePointers := func(d *yaml.Decoder, body ast.Node) error {
		var v map[string]*string

		return d.DecodeFromNode(body, &v)
	}
	decodeHolders := func(d *yaml.Decoder, body ast.Node) error {
		var v map[string]callbackHolder[map[string]int]

		return d.DecodeFromNode(body, &v)
	}
	decodeUses := func(d *yaml.Decoder, body ast.Node) error {
		var v struct {
			K map[string]map[string]int `yaml:"k"`
		}

		return d.DecodeFromNode(body, &v)
	}

	tcs := map[string]struct {
		decode func(d *yaml.Decoder, body ast.Node) error
		end    string
		tag    string
		growth int
		// Uses puts the chain under the key x-c, and as many aliases of its
		// last anchor under the key k.
		uses bool
	}{
		"string under a local tag into strings": {
			end: "x", tag: "!t", decode: decodeStrings, growth: linear,
		},
		"string under a local tag into any values": {
			end: "x", tag: "!t", decode: decodeAnys, growth: linear,
		},
		"string under a local tag into string pointers": {
			end: "x", tag: "!t", decode: decodePointers, growth: linear,
		},
		"string under a str tag into strings": {
			end: "x", tag: "!!str", decode: decodeStrings, growth: linear,
		},
		"string under a str tag into any values": {
			end: "x", tag: "!!str", decode: decodeAnys, growth: linear,
		},
		"string under a str tag into string pointers": {
			end: "x", tag: "!!str", decode: decodePointers, growth: linear,
		},
		"null under a local tag into strings": {
			end: "~", tag: "!t", decode: decodeStrings, growth: linear,
		},
		"null under a local tag into any values": {
			end: "~", tag: "!t", decode: decodeAnys, growth: linear,
		},
		"null under a local tag into string pointers": {
			end: "~", tag: "!t", decode: decodePointers, growth: linear,
		},
		"null under a str tag into strings": {
			end: "~", tag: "!!str", decode: decodeStrings, growth: linear,
		},
		"null under a str tag into any values": {
			end: "~", tag: "!!str", decode: decodeAnys, growth: linear,
		},
		"null under a str tag into string pointers": {
			end: "~", tag: "!!str", decode: decodePointers, growth: linear,
		},
		"loop under a str tag into an any": {
			end: "!t *a0", tag: "!!str", decode: decodeAny, growth: quadratic,
		},
		"mapping under a local tag into values that decode themselves": {
			end: "{x: {x: 1}}", tag: "!t", decode: decodeHolders, growth: quadratic,
		},
		"aliases of a mapping under a local tag into maps": {
			end: "{x: 1}", tag: "!t", decode: decodeUses, growth: quadratic, uses: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := func(n int) int {
				var sb strings.Builder

				fmt.Fprintf(&sb, "a0: &a0 %s\n", tc.end)

				for i := 1; i <= n; i++ {
					fmt.Fprintf(&sb, "a%[1]d: &a%[1]d %[3]s *a%[2]d\n", i, i-1, tc.tag)
				}

				input := sb.String()
				if tc.uses {
					input = "x-c:\n  " + strings.ReplaceAll(strings.TrimSpace(input), "\n", "\n  ") + "\nk:\n"

					for i := 1; i <= n; i++ {
						input += fmt.Sprintf("  b%d: %s *a%d\n", i, tc.tag, n)
					}
				}

				body := parseBody(t, input)
				b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
				ast.Walk(b, body)

				count := 0
				dec := yaml.NewDecoder(
					bytes.NewReader(nil),
					yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
						count++

						node, ok := b.bound[alias]

						return node, ok
					}),
				)

				require.NoError(t, tc.decode(dec, body))

				return count
			}

			short, long := calls(100), calls(200)
			assert.Less(t, long, tc.growth*short, "%d calls for 100 aliases", short)
		})
	}
}

func TestResolveAliasScalarTagChainInsideOpenAnchorCost(t *testing.T) {
	t.Parallel()

	// Each alias leads through the ones before it to the sequence that the
	// decoder is reading. The calls to the resolver count the steps along
	// the chain. Under "!!null" they grow with its length, because the
	// decoder does not read what the alias leads to. Under "!!str" the
	// decoder reads the rest of the chain again at each alias, so the calls
	// grow with the square of the length.
	tcs := map[string]struct {
		tag    string
		growth int
	}{
		"null": {tag: "!!null", growth: 3},
		"str":  {tag: "!!str", growth: 5},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := func(n int) int {
				var sb strings.Builder

				fmt.Fprintf(&sb, "x: &s [&a0 %s *s", tc.tag)

				for i := 1; i < n; i++ {
					fmt.Fprintf(&sb, ", &a%d %s *a%d", i, tc.tag, i-1)
				}

				sb.WriteString("]\n")

				body := parseBody(t, sb.String())
				b := &binder{last: map[string]ast.Node{}, bound: map[*ast.AliasNode]ast.Node{}, nulls: map[int]bool{}}
				ast.Walk(b, body)

				count := 0
				dec := yaml.NewDecoder(
					bytes.NewReader(nil),
					yaml.ResolveAlias(func(alias *ast.AliasNode) (ast.Node, bool) {
						count++

						node, ok := b.bound[alias]

						return node, ok
					}),
				)

				var got any

				require.NoError(t, dec.DecodeFromNode(body, &got))

				return count
			}

			short, long := calls(100), calls(200)
			assert.Less(t, long, tc.growth*short, "%d calls for 100 aliases", short)
		})
	}
}

func TestResolveAliasStringTagInsideOpenAnchor(t *testing.T) {
	t.Parallel()

	// The first element leads back to the anchor that the decoder is
	// reading, so it reads as null, and the "!!str" tag reads that null as
	// "". The decoder reads the anchor again for z, and the alias under the
	// tag then still ends at the open anchor, not at the sequence.
	body := parseBody(t, "x: &a0 [&a1 !t *a0, !!str *a1]\nz: *a0\n")

	var got any

	require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &got))
	assert.Equal(t, map[string]any{"x": []any{nil, ""}, "z": []any{nil, ""}}, got)
}

func TestResolveAliasScalarTagPastOpenAnchor(t *testing.T) {
	t.Parallel()

	// The alias under the tag leads to the collection of s. Inside s it
	// reads as null, and outside s the tag refuses the collection. So the
	// decoder keeps neither the end of the walk nor the null of a read
	// inside s for a read outside s.
	tcs := map[string]struct {
		inside string
		again  string
		want   any
		err    string
	}{
		"str inside": {
			inside: "x: &s [&t !t *s, !!str *t]\n",
			want:   []any{nil, ""},
		},
		"null inside": {
			inside: "x: &s [&t !t *s, !!null *t]\n",
			want:   []any{nil, nil},
		},
		"str outside": {
			inside: "x: &s [&t !t *s, !!str *t]\n",
			again:  "y: !!str *t\n",
			err:    "[2:9] cannot unmarshal []interface {} into Go value of type string",
		},
		"null outside": {
			inside: "x: &s [&t !t *s, !!null *t]\n",
			again:  "y: !!null *t\n",
			err:    "[2:10] cannot unmarshal []interface {}",
		},
		"alias of an anchor that holds the null": {
			inside: "x: &s [&t [!!null *s]]\n",
			again:  "y: *t\n",
			err:    "[1:18] cannot unmarshal []interface {}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := parseBody(t, tc.inside+tc.again)

			var got any

			err := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &got)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, map[string]any{"x": tc.want}, got)
		})
	}
}

func TestScalarTagInsideOpenAnchor(t *testing.T) {
	t.Parallel()

	// Without a resolver too, an alias inside its own anchor reads as null
	// under a tag in an any field of a struct.
	type target struct {
		A struct {
			V any
			X []int
		}
	}

	tcs := map[string]struct {
		want  any
		input string
	}{
		"null":              {input: "a: &a {v: !!null *a}\n"},
		"str":               {input: "a: &a {v: !!str *a}\n", want: ""},
		"null over a chain": {input: "a: &a {x: &x !!str *a, v: !!null *x}\n"},
		"str over a chain":  {input: "a: &a {x: &x !t *a, v: !!str *x}\n", want: ""},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got target

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got.A.V)
			assert.Nil(t, got.A.X)
		})
	}
}

func TestResolveAliasOpenAnchorOfCollection(t *testing.T) {
	t.Parallel()

	// Each alias leads back to the collection that the decoder is reading,
	// so a place of the type of the collection reads it as null, under a
	// "!!str" tag too.
	t.Run("sequence", func(t *testing.T) {
		t.Parallel()

		body := parseBody(t, "x: &a0 [!t *a0, !!str *a0]\n")

		var got map[string][][]any

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &got))
		assert.Equal(t, map[string][][]any{"x": {nil, nil}}, got)
	})

	t.Run("mapping", func(t *testing.T) {
		t.Parallel()

		body := parseBody(t, "x: &a0 {k: !t *a0, l: !!str *a0}\n")

		var got map[string]map[string]map[string]any

		require.NoError(t, yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body)).DecodeFromNode(body, &got))
		assert.Equal(t, map[string]map[string]map[string]any{"x": {"k": nil, "l": nil}}, got)
	})
}

func TestResolveAliasOfStringTagOverAliasOfNull(t *testing.T) {
	t.Parallel()

	// The alias at c has no tag of its own. The "!!str" tag at its anchor
	// still applies, so the pointer reads the null at a as "" and not as
	// nil.
	body := parseBody(t, "a: &a ~\nb: &b !!str *a\nc: *b\n")

	mapping, ok := body.(*ast.MappingNode)
	require.True(t, ok)

	var got *string

	dec := yaml.NewDecoder(bytes.NewReader(nil), documentOrder(body))
	require.NoError(t, dec.DecodeFromNode(mapping.Values[2].Value, &got))
	require.NotNil(t, got)
	assert.Empty(t, *got)
}

func TestStringTagOverAliasOfReusedAnchorName(t *testing.T) {
	t.Parallel()

	// Without a resolver, the alias inside b reads the last anchor named a.
	// The check of the tag at c follows b to 1, and the check at e follows
	// b to the sequence, so the decoder must not keep the end of the first
	// walk.
	var got any

	err := yaml.Unmarshal([]byte("a: &a 1\nb: &b !t *a\nc: !!str *b\nd: &a [1]\ne: !!str *b\n"), &got)
	require.ErrorContains(t, err, "[5:10] cannot unmarshal []interface {} into Go value of type string")
}

func TestUnmarshalerBytesFlowKeyStartingWithColon(t *testing.T) {
	t.Parallel()

	// In a flow collection, the text that an unmarshaler gets writes a
	// plain key that starts with ":" as a double-quoted scalar. Go-yaml's
	// lexer reads that ":" as the value indicator. The key of a pair of a
	// flow sequence takes the quotes inside the braces of the pair. Each
	// tab of the blanks right after such a key becomes a space. Go-yaml
	// refuses a tab between a quoted key and its colon.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"key without a value": {
			src:  "v: {:b}\n",
			want: "{\":b\": null}",
		},
		"key with a value": {
			src:  "v: {:b: c}\n",
			want: "{\":b\": c}",
		},
		"pair of a flow sequence": {
			src:  "v: [:b: c]\n",
			want: "[{\":b\": c}]",
		},
		"tab before the colon": {
			src:  "v: {:b\t: c}\n",
			want: "{\":b\" : c}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesEmptyKeyInFlowMapping(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes "null" for an empty
	// implicit key of a flow mapping too. Go-yaml refuses a ":" right
	// after the "{".
	var got struct{ V bytesValue }

	require.NoError(t, yaml.Unmarshal([]byte("v: {: 1}\n"), &got))
	assert.Equal(t, "{null: 1}", strings.TrimSpace(got.V.s))

	var stock any

	require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
	assert.Equal(t, map[string]any{"null": uint64(1)}, stock)
}

func TestUnmarshalerBytesTaggedMergeKeyBeforeContinuedValue(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a plain "<<" key under a str
	// tag as a double-quoted key without the tag. It does so before a block
	// scalar or a plain scalar on several lines. Go-yaml refuses a tagged
	// key there. The same holds for a str tag in the anchor of an alias key.
	// A key under any other tag keeps the tag and moves under a `?` with an
	// empty comment after it. An explicit key keeps its plain "<<", which
	// go-yaml reads as a string.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"str tag": {
			src:  "v:\n  !!str <<: |\n    x\n",
			want: "\"<<\": |\n  x",
		},
		"alias key whose anchor holds a str tag": {
			src:  "x: &a !!str <<\nv:\n  *a : |\n    y\n",
			want: "\"<<\": |\n  y",
		},
		"alias key of a tagged alias whose anchor holds a str tag": {
			src:  "x: &a !!str <<\ny: &b !t *a\nv:\n  *b : |\n    y\n",
			want: "\"<<\": |\n  y",
		},
		"str tag before an alias of a tagged alias of a block scalar": {
			src:  "x: &a |\n  y\ny: &b !t *a\nv:\n  !!str <<: *b\n",
			want: "\"<<\": |\n   y",
		},
		"explicit alias key of a tagged alias before an alias of a tagged alias of a block scalar": {
			src:  "a: &x !t <<\ny: &y !t *x\ns: &s |\n  z\nw: &w !t *s\nv:\n  ? *y\n  : *w\n",
			want: "? !t \"<<\" #\n: |\n   z",
		},
		"local tag": {
			src:  "v:\n  !t <<: |\n    x\n",
			want: "? !t \"<<\" #\n: |\n  x",
		},
		"explicit key under a str tag": {
			src:  "v:\n  ? !!str <<\n  : x\n",
			want: "? !!str <<\n: x",
		},
		"str tag before a plain value on two lines": {
			src:  "v:\n  !!str <<: x\n    y\n",
			want: "\"<<\": x\n  y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalTagBeforeMergeKey(t *testing.T) {
	t.Parallel()

	// A "<<" after the tag "!" or "!!merge" is a merge key. After any
	// other tag, it is a string.
	tcs := map[string]struct {
		input string
		want  any
	}{
		"non-specific tag": {
			input: "! <<: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"merge tag": {
			input: "!!merge <<: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"local tag": {
			input: "!t <<: {a: 1}\n",
			want:  map[string]any{"<<": map[string]any{"a": uint64(1)}},
		},
		"str tag": {
			input: "!!str <<: {a: 1}\n",
			want:  map[string]any{"<<": map[string]any{"a": uint64(1)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUnmarshalerBytesQuotedExplicitKeyCommentsBeforeBlockScalar(t *testing.T) {
	t.Parallel()

	// Before a block scalar, the text that an unmarshaler gets writes a
	// quoted explicit key as an implicit key. The comments between the `?`
	// and the key move to their own lines above the key. A comment between
	// the key and the colon keeps the explicit key, which go-yaml reads.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"comment line between the props and the key": {
			src:  "v:\n  ? &k\n    # c\n    \"a\"\n  : |\n    x\n",
			want: "# c\n\"a\": |\n  x",
		},
		"comments after the indicator and after a prop": {
			src:  "v:\n  ? # c\n    !!str # d\n    \"a\"\n  : |\n    x\n",
			want: "# c\n# d\n\"a\": |\n  x",
		},
		"comment between the key and the colon": {
			src:  "v:\n  ? \"a\" # c\n  : |\n    x\n",
			want: "? \"a\" # c\n: |\n  x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesCoreTagFormOfKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes a "!!" tag outside the
	// secondary scalar tags in its verbatim form only on a scalar key. In a
	// flow collection, that form writes the "," as "%2C", because go-yaml
	// ends a tag at a "," there. A "!!merge" tag, a tag of a value, and the
	// tag of a collection key keep the "!!" form. So does the tag of an
	// explicit key without a node and without an anchor. With an anchor,
	// the text leaves the tag of such a key out. Go-yaml refuses a tagged
	// collection key under either form. Upstream marks the rows whose text
	// go-yaml reads as the same value.
	tcs := map[string]struct {
		src      string
		want     string
		upstream bool
	}{
		"key of a flow mapping": {
			src:      "v: {? !!foo a: x}\n",
			want:     "{? !<tag:yaml.org%2C2002:foo> a: x}",
			upstream: true,
		},
		"key of a flow sequence": {
			src:      "v: [? !!foo a: x]\n",
			want:     "[{? !<tag:yaml.org%2C2002:foo> a: x}]",
			upstream: true,
		},
		"collection key": {
			src:  "v:\n  ? !!foo [a]\n  : x\n",
			want: "? !!foo [a]\n: x",
		},
		"key without a node": {
			src:      "v:\n  ? !!foo\n  : x\n",
			want:     "? !!foo\n: x",
			upstream: true,
		},
		"key without a node with an anchor": {
			src:      "v:\n  ? !!foo &k\n  : x\n",
			want:     "? &k null\n: x",
			upstream: true,
		},
		"alias key whose anchor holds the tag": {
			src:      "x: &k !!foo a\nv:\n  ? *k\n  : x\n",
			want:     "? !<tag:yaml.org,2002:foo> a\n: x",
			upstream: true,
		},
		"implicit key": {
			src:      "v:\n  !!foo a: x\n  b: y\n",
			want:     "!<tag:yaml.org,2002:foo> a: x\nb: y",
			upstream: true,
		},
		"implicit alias key whose anchor holds the tag": {
			src:      "x: &k !!foo a\nv:\n  *k : x\n  b: y\n",
			want:     "!<tag:yaml.org,2002:foo> a: x\nb: y",
			upstream: true,
		},
		"implicit key without a node": {
			src:      "v:\n  !!foo : x\n  b: y\n",
			want:     "? !!foo\n: x\nb: y",
			upstream: true,
		},
		"implicit key of a flow mapping": {
			src:      "v: {!!foo a: x, b: y}\n",
			want:     "{!<tag:yaml.org%2C2002:foo> a: x, b: y}",
			upstream: true,
		},
		"explicit key of a flow mapping before another pair": {
			src:      "v: {? !!foo k: 1, b: 2}\n",
			want:     "{? !<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"implicit key of a flow sequence": {
			src:      "v: [!!foo k : 1, b]\n",
			want:     "[{!<tag:yaml.org%2C2002:foo> k : 1}, b]",
			upstream: true,
		},
		"block mapping that an alias puts in a flow sequence": {
			src:      "x: &a\n  a: 0\n  !!foo k: 1\n  b: 2\nv: [*a, 1]\n",
			want:     "[{a: 0, !<tag:yaml.org%2C2002:foo> k: 1, b: 2}, 1]",
			upstream: true,
		},
		"alias key of a flow mapping whose anchor holds the tag": {
			src:      "x: &k !!foo k\nv: {*k : 1, b: 2}\n",
			want:     "{!<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"anchored key of a flow mapping": {
			src:      "v: {!!foo &m k: 1, b: 2}\n",
			want:     "{&m !<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"verbatim tag on a key of a flow mapping": {
			src:      "v: {!<tag:yaml.org,2002:foo> k: 1, b: 2}\n",
			want:     "{!<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"keys of a block mapping and of a flow mapping in it": {
			src:      "v:\n  !!foo k: {!!foo j: 1, i: 2}\n  b: 2\n",
			want:     "!<tag:yaml.org,2002:foo> k: {!<tag:yaml.org%2C2002:foo> j: 1, i: 2}\nb: 2",
			upstream: true,
		},
		"key of a flow mapping under a directive of the secondary handle": {
			src:      "%TAG !! tag:x,2000:\n---\nv: {!<tag:yaml.org,2002:foo> k: 1, b: 2}\n",
			want:     "{!<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"key of a flow mapping under a directive of another handle": {
			src:      "%TAG !e! tag:e.com,2000:\n---\nv: {!!foo k: 1, b: 2}\n",
			want:     "{!<tag:yaml.org%2C2002:foo> k: 1, b: 2}",
			upstream: true,
		},
		"secondary scalar tag on a key of a flow mapping": {
			src:      "v: {!!int 1: x}\n",
			want:     "{!!int 1: x}",
			upstream: true,
		},
		"merge key of a flow mapping": {
			src:      "v: {!!merge <<: {a: 1}, b: 2}\n",
			want:     "{!!merge <<: {a: 1}, b: 2}",
			upstream: true,
		},
		"entry of a flow sequence": {
			src:      "v: [!!foo x]\n",
			want:     "[!!foo x]",
			upstream: true,
		},
		"value of a flow mapping": {
			src:      "v: {k: !!foo x}\n",
			want:     "{k: !!foo x}",
			upstream: true,
		},
		"collection key of a flow mapping": {
			src:  "v: {!!foo [k]: 1}\n",
			want: "{!!foo [k]: 1}",
		},
		"implicit collection key": {
			src:  "v:\n  !!foo [a]: x\n  b: y\n",
			want: "!!foo [a]: x\nb: y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			err := up.Unmarshal([]byte(got.V.s), &stock)
			if !tc.upstream {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesExplicitMergeKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes an explicit "<<" merge key
	// of a block mapping as an implicit key with its props. Go-yaml reads a
	// "<<" as a merge key only when the colon follows it on its line.
	// Comments between the `?` and the colon move above the key. A block
	// collection on the line of the colon moves to the next line, but its
	// props remain after the colon. In a flow collection, the key keeps its
	// `?`. An alias key whose anchor holds the string "<<" and a "<<" under
	// a local tag keep the explicit key. Upstream marks the rows whose text
	// go-yaml reads as the same value. Go-yaml refuses an anchored merge
	// key.
	tcs := map[string]struct {
		src      string
		want     string
		comments bool
		upstream bool
	}{
		"plain key": {
			src:      "v:\n  ? <<\n  : {a: 1}\n",
			want:     "<<: {a: 1}",
			upstream: true,
		},
		"non-specific tag": {
			src:      "v:\n  ? ! <<\n  : {a: 1}\n",
			want:     "! <<: {a: 1}",
			upstream: true,
		},
		"comment after the indicator": {
			src:      "v:\n  ? # c\n    <<\n  : {a: 1}\n",
			want:     "# c\n<<: {a: 1}",
			comments: true,
			upstream: true,
		},
		"block mapping on the line of the colon": {
			src:      "v:\n  ? <<\n  : a: 1\n    b: 2\n",
			want:     "<<:\n  a: 1\n  b: 2",
			upstream: true,
		},
		"tagged block mapping on the line of the colon": {
			src:      "v:\n  ? <<\n  : !!map a: 1\n",
			want:     "<<: !!map\n  a: 1",
			upstream: true,
		},
		"tagged first key of a block mapping on the line of the colon": {
			src:      "v:\n  ? <<\n  : !!str a: 1\n",
			want:     "<<:\n  !!str a: 1",
			upstream: true,
		},
		"mapping tag under a tag directive": {
			src:      "%TAG !! tag:example.com,2000:\n---\nv:\n  ? <<\n  : !<tag:yaml.org,2002:map> a: 1\n",
			want:     "<<: !!map\n  a: 1",
			upstream: true,
		},
		"flow mapping": {
			src:      "v: {? <<\n  : {a: 1}}\n",
			want:     "{? <<: {a: 1}}",
			upstream: true,
		},
		"comment line before the colon in a flow mapping": {
			src:      "v: {? <<\n  # c\n  : {a: 1}}\n",
			want:     "{? # c\n  <<: {a: 1}}",
			comments: true,
			upstream: true,
		},
		"alias key whose anchor holds the string": {
			src:      "x: &a <<\nv:\n  ? *a\n  : y\n",
			want:     "? \"<<\"\n: y",
			upstream: true,
		},
		"alias key under a local tag": {
			src:      "x: &a <<\nv:\n  ? !t *a\n  : y\n",
			want:     "? \"<<\"\n: y",
			upstream: true,
		},
		"local tag": {
			src:      "v:\n  ? !t <<\n  : y\n",
			want:     "? !t <<\n: y",
			upstream: true,
		},
		"anchored key before another entry": {
			src:  "v:\n  ? &m <<\n  : {a: 1}\n  b: 2\n",
			want: "&m <<: {a: 1}\nb: 2",
		},
		"anchored key after another entry": {
			src:  "v:\n  b: 2\n  ? &m <<\n  : {a: 1}\n",
			want: "b: 2\n&m <<: {a: 1}",
		},
		"anchored key in a flow mapping": {
			src:  "v: {? &m <<\n  : {a: 1}}\n",
			want: "{? &m <<: {a: 1}}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []yaml.DecodeOption

			if tc.comments {
				opts = append(opts, yaml.CommentToMap(yaml.CommentMap{}))
			}

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			err := up.Unmarshal([]byte(got.V.s), &stock)
			if !tc.upstream {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalExplicitMergeKey(t *testing.T) {
	t.Parallel()

	// The scanner copy reads the "<<" of an explicit key as a merge key,
	// also under the "!!merge" tag. It reads a "<<" under a local tag, and
	// the "<<" string that an alias key reads, as a string.
	tcs := map[string]struct {
		input string
		want  any
	}{
		"plain key": {
			input: "? <<\n: {a: 1}\nb: 2\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"merge tag": {
			input: "? !!merge <<\n: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"local tag": {
			input: "? !t <<\n: y\n",
			want:  map[string]any{"<<": "y"},
		},
		"alias key whose anchor holds the string": {
			input: "x: &a <<\n? *a\n: y\n",
			want:  map[string]any{"x": "<<", "<<": "y"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

// mergedJSONValue holds the JSON that UnmarshalJSON gets.
type mergedJSONValue struct{ s string }

func (m *mergedJSONValue) UnmarshalJSON(b []byte) error {
	m.s = string(b)

	return nil
}

func TestUnmarshalJSONExplicitMergeKey(t *testing.T) {
	t.Parallel()

	// An UnmarshalJSON method gets the mapping that an explicit "<<" key
	// merges.
	var got struct{ V mergedJSONValue }

	require.NoError(
		t,
		yaml.UnmarshalWithOptions([]byte("v:\n  ? <<\n  : {a: 1}\n"), &got, yaml.UseJSONUnmarshaler()),
	)
	assert.JSONEq(t, `{"a": 1}`, got.V.s)
}

func TestUnmarshalerBytesCommentLineBelowPropsOfFlowKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the tag of an implicit flow
	// key on the line of the node of the key. The text keeps the line that
	// held the tag and the comment line below it, so its line count does
	// not change.
	const src = "v:\n  {!!str\n   # c\n   a: x}\n"

	var got struct{ V bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
	assert.Equal(t, "{\n # c\n   !!str a: x}", strings.TrimSpace(got.V.s))

	var stock any

	require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
	assert.Equal(t, map[string]any{"a": "x"}, stock)
}

func TestUnmarshalerBytesMapTagKeyBeforeContinuedValue(t *testing.T) {
	t.Parallel()

	// The value of the first key of a block mapping can be a block scalar or
	// a plain scalar on several lines. The text that an unmarshaler gets
	// then writes that key on the line after the collection tag of the
	// mapping. The key starts its line at the column of the second key, or
	// at the column of the first prop of a mapping with one pair. The text
	// writes a block scalar with an indentation indicator in double quotes, so
	// the key before it keeps the line of the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"anchor and set tag in a sequence entry": {
			src:  "v:\n  - &m !!set a: |\n      x\n",
			want: "- &m !!set\n  a: |\n    x",
		},
		"indentation indicator": {
			src:  "v:\n  !!map a: |2\n      x\n",
			want: "!!map a: \"  x\\n\"",
		},
		"indentation indicator before a second key": {
			src:  "v:\n  !!map a: |8\n           x\n        b: 2\n",
			want: "!!map\n        a: \" x\\n\"\n        b: 2",
		},
		"plain value on two lines in a sequence entry": {
			src:  "v:\n  - !!map k: x\n     y\n",
			want: "- !!map\n  k: x\n   y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}

	t.Run("tag on the mapping", func(t *testing.T) {
		t.Parallel()

		// Go-yaml refuses this layout before a block scalar.
		var got any

		require.NoError(t, yaml.Unmarshal([]byte("!!map a: |\n  x\n"), &got))
		assert.Equal(t, map[string]any{"a": "x\n"}, got)
	})
}

func TestUnmarshalerBytesKeyAfterMapTag(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes an alias key as the node of
	// its anchor, with the tag of the anchor. The parser refuses that tag
	// on the line of the collection tag of the mapping. The first line of
	// the text also loses its indent, so a key on that line does not line up
	// with the later keys. So such a key starts the next line, at the column
	// of the second key, or at the column of the first prop of a mapping
	// with one pair. A key also starts the next line when an anchor and a
	// collection tag stand below a local tag. The local tag takes the place of
	// the anchor there, and the parser refuses the two tags side by side.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"map tag": {
			src:  "a: &x !!str k\nv:\n  !!map *x : 1\n",
			want: "!!map\n  !!str k: 1",
		},
		"anchor and map tag in a sequence entry": {
			src:  "a: &x !!str k\nv:\n  - &m !!map *x : 1\n",
			want: "- &m !!map\n  !!str k: 1",
		},
		"anchored key": {
			src:  "a: !!str &x k\nv:\n  !!map *x : 1\n",
			want: "!!map\n  !!str k: 1",
		},
		"second key in line with the first key": {
			src:  "a: &x !!str k\nv:\n  - !!map *x :\n          b: 2\n",
			want: "- !!map\n        !!str k: null\n        b: 2",
		},
		"second key after a key without a tag": {
			src:  "v:\n  !!map a :\n        b: 2\n",
			want: "!!map\n        a : null\n        b: 2",
		},
		"second key after a flow sequence left of the first key": {
			src:  "v:\n  !!map a: [1,\n    2]\n        b: 2\n",
			want: "!!map\n        a: [1,\n         2]\n        b: 2",
		},
		"second key below a local tag": {
			src:  "v:\n  - !t\n    !!map a : {z: 1}\n          b: 2\n",
			want: "- !t\n        a : {z: 1}\n        b: 2",
		},
		"anchor below a local tag": {
			src:  "v:\n  !t\n  &m !!map a: 1\n",
			want: "&m\n  !t\n  a: 1",
		},
		"key without a tag": {
			src:  "a: &x k\nv:\n  !!map *x : 1\n",
			want: "!!map k: 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.CommentToMap(yaml.CommentMap{})}} {
				var got struct{ V bytesValue }

				require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
				assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

				var text any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &text))
				assert.Equal(t, want.V, text)

				var stock any

				require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
				assert.Equal(t, want.V, stock)
			}
		})
	}
}

func TestUnmarshalerBytesBlanksBeforeTaggedAliasKey(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets leaves out a custom tag before an
	// alias key. The rest of the key starts at the column of the tag, where
	// the later keys of the mapping line up with it.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"blanks after a dash": {
			src:  "i: &i 1\nv:\n  -  !t *i : 1\n     b: 2\n",
			want: "-  1 : 1\n   b: 2",
		},
		"blanks after a dash before a tag that the text keeps": {
			src:  "i: &i 1\nv:\n  -  !!str *i : 1\n     b: 2\n",
			want: "-  !!str \"1\" : 1\n   b: 2",
		},
		"blanks after the tag of a later key": {
			src:  "i: &i 1\nv:\n  a: 1\n  !t  *i : 2\n",
			want: "a: 1\n1 : 2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.CommentToMap(yaml.CommentMap{})}} {
				var got struct{ V bytesValue }

				require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, opts...))
				assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

				var text any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &text))
				assert.Equal(t, want.V, text)

				var stock any

				require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
				assert.Equal(t, want.V, stock)
			}
		})
	}
}

func TestUnmarshalerBytesBlanksAroundFlowKeyTag(t *testing.T) {
	t.Parallel()

	// Under a %TAG line for the "!!" handle, the text that an unmarshaler gets
	// keeps the tag of a flow collection key at its column. The later keys of
	// the mapping line up with it there. Go-yaml refuses every flow collection
	// key.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"blanks after a dash": {
			src:  "v:\n  -  !t [a] : 1\n     b: 2\n",
			want: "-  !t [a] : 1\n   b: 2",
		},
		"blanks after the tag": {
			src:  "v:\n  - !t  {a: 1} : 1\n    b: 2\n",
			want: "- !t  {a: 1} : 1\n  b: 2",
		},
		"blanks after the tag of a later key": {
			src:  "v:\n  a:\n  !t  [a] : 2\n",
			want: "a: null\n!t  [a] : 2",
		},
	}

	const directive = "%TAG !! tag:x,1:\n---\n"

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(directive+tc.src), &want))

			for _, opts := range [][]yaml.DecodeOption{nil, {yaml.CommentToMap(yaml.CommentMap{})}} {
				var got struct{ V bytesValue }

				require.NoError(t, yaml.UnmarshalWithOptions([]byte(directive+tc.src), &got, opts...))
				assert.Equal(t, tc.want, strings.TrimSpace(got.V.s))

				var text any

				require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &text))
				assert.Equal(t, want.V, text)
			}
		})
	}
}

func TestUnmarshalerBytesTaggedBlockScalarWithIndicator(t *testing.T) {
	t.Parallel()

	// Go-yaml counts an indentation indicator after a tag from one column
	// to the left when no collection holds the block scalar. The text that
	// an unmarshaler gets holds the value in double quotes after the tag.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"local tag": {
			src:  "v: !t |2\n   x\n",
			want: "!t \" x\\n\"\n",
		},
		"str tag": {
			src:  "v: !!str |2\n   x\n",
			want: "!!str \" x\\n\"\n",
		},
		"int tag": {
			src:  "v: !!int |2-\n  12\n",
			want: "!!int \"12\"\n",
		},
		"comment on the header before another entry": {
			src:  "v:\n  k: !t |2 # c\n     x\n  l: 1\n",
			want: "k: !t \" x\\n\" \nl: 1",
		},
		"binary tag over a first line right of the content": {
			src:  "v: !!binary |2\n    aGVs\n  bG8=\n",
			want: "!!binary \"aGVsbG8=\"\n",
		},
		"str tag on an alias of a timestamp": {
			src:  "a: &x !!timestamp |2-\n  2001-12-14\nv: !!str *x\n",
			want: "!!str \"2001-12-14 00:00:00 +0000 UTC\"",
		},
		"merge tag": {
			src:  "v: !!merge\n  |2\n   x\n",
			want: "!!merge\n  \" x\\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.EqualValues(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesBlockScalarWithIndicatorBeforeEmptyLine(t *testing.T) {
	t.Parallel()

	// Go-yaml refuses a block scalar with an indentation indicator when the
	// input ends with an empty line of the scalar. The text that an
	// unmarshaler gets holds the value in double quotes. Under the keep
	// indicator "+", the quotes hold each empty line.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"clip": {
			src:  "v: |2\n   x\n\nw: 1\n",
			want: "\" x\\n\"\n",
		},
		"keep": {
			src:  "v: |2+\n   x\n\n\nw: 1\n",
			want: "\" x\\n\\n\\n\"\n",
		},
		"keep without content": {
			src:  "v: |2+\n\nw: 1\n",
			want: "\"\\n\"\n",
		},
		"keep in a nested sequence": {
			src:  "v:\n  - - |2+\n       x\n\nw: 1\n",
			want: "- - \" x\\n\\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &got))
			assert.Equal(t, tc.want, got.V.s)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesCommentLineAboveBlockScalarAtHeaderColumn(t *testing.T) {
	t.Parallel()

	// The text that an unmarshaler gets writes the comment lines above a
	// block scalar before its header. Go-yaml writes them after the
	// header, where they read as content.
	const src = "v:\n  a:\n    # d\n    |\n    x\n"

	var got struct{ V bytesValue }

	require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, yaml.CommentToMap(yaml.CommentMap{})))
	assert.Equal(t, "a:\n  # d\n  |\n  x\n", got.V.s)

	var stock any

	require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
	assert.Equal(t, map[string]any{"a": "x\n"}, stock)
}

func TestUnmarshalerBytesCommentLineAfterEmptyBlockScalar(t *testing.T) {
	t.Parallel()

	// A comment line at or left of the key ends a block scalar without
	// content. The line belongs to the node after the scalar, so the text of
	// the scalar alone and the text of an alias leave it out. The text holds
	// the scalar in double quotes, so a comment line that the text keeps
	// does not read as content.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"clip": {
			src:  "v: |\n# d\n",
			want: "\"\"\n",
		},
		"strip": {
			src:  "v: |-\n# d\n",
			want: "\"\"\n",
		},
		"folded": {
			src:  "v: >\n# d\n",
			want: "\"\"\n",
		},
		"empty line before the comment line": {
			src:  "v: |\n\n# d\n",
			want: "\"\"\n",
		},
		"line of spaces before the comment line": {
			src:  "v: |\n   \n# d\n",
			want: "\"\"\n",
		},
		"keep with an empty line": {
			src:  "v: |+\n\n# d\n",
			want: "\"\\n\"\n",
		},
		"indentation indicator": {
			src:  "v: |2\n# d\n",
			want: "\"\"\n",
		},
		"comment line before another key": {
			src:  "v: |\n# d\nw: 1\n",
			want: "\"\"\n",
		},
		"comment line at the end of the input": {
			src:  "v: |\n# d",
			want: "\"\"\n",
		},
		"comment on the header line": {
			src:  "v: | # c\n# d\n",
			want: "\"\" # c\n",
		},
		"comment line above the header": {
			src:  "v:\n  # c\n  |\n# d\n",
			want: "# c\n  \"\"\n",
		},
		"anchor and tag": {
			src:  "v: &a !!str |\n# d\n",
			want: "!!str \"\"\n",
		},
		"alias": {
			src:  "a: &x |\n# d\nv: *x\n",
			want: "\"\"\n",
		},
		"pair of a mapping above a comment line left of its key": {
			src:  "v:\n  k: |\n# d\n",
			want: "k: \"\"\n",
		},
		"alias in a mapping": {
			src:  "a: &x |\n# d\nv:\n  k: *x\n  j: 2\n",
			want: "k: \"\"\nj: 2",
		},
		"alias in a sequence": {
			src:  "a: &x |\n# d\nv:\n  - *x\n",
			want: "- \"\"\n",
		},
		"tagged alias with a line comment": {
			src:  "a: &x |\n# d\nv:\n  k: !!str *x # c\n",
			want: "k: !!str  \"\" # c\n",
		},
		"tagged alias of a tagged scalar": {
			src:  "a: &x !!str |\n# d\nv: !!str *x\n",
			want: "!!str \"\"\n",
		},
		"tagged alias of a tagged scalar in a mapping": {
			src:  "a: &x !t |\n# d\nv:\n  k: !!str *x\n",
			want: "k: !!str \"\"\n",
		},
		"pair of a mapping keeps the comment line": {
			src:  "v:\n  k: |\n  # d\n",
			want: "k: \"\"\n# d\n",
		},
		"alias of a mapping keeps the comment line": {
			src:  "a: &x\n  k: |\n  # d\nv:\n  - *x\n",
			want: "-\n  k: \"\"\n  # d\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.EqualValues(t, want.V, stock)
		})
	}
}

func TestUnmarshalerBytesEmptyEntryBeforeBlanks(t *testing.T) {
	t.Parallel()

	// The dash of an empty entry holds the blanks after it and the line
	// breaks that follow them. The text that an unmarshaler gets writes the
	// null of the entry on the line of its dash, and not after those line
	// breaks.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"comment at a later entry": {
			src:  "v:\n  - \n  - a # c\n",
			want: "- null \n- a # c\n",
		},
		"comment at an earlier entry": {
			src:  "v:\n  - 1 # c\n  - \n\n  - a\n",
			want: "- 1 # c\n- null \n\n- a",
		},
		"empty line and comment line below": {
			src:  "v:\n  - \n\n  - 1\n  # c\n  - 2\n",
			want: "- null \n\n- 1\n# c\n- 2",
		},
		"comment line after the entry": {
			src:  "v:\n  - \n    # c\n  - a\n",
			want: "- null \n  # c\n- a",
		},
		"tab after the dash": {
			src:  "v:\n  -\t\n  - a # c\n",
			want: "- null\t\n- a # c\n",
		},
		"CRLF line break": {
			src:  "v:\r\n  - \r\n  - a # c\r\n",
			want: "- null \r\n- a # c\r\n",
		},
		"last entry before another key": {
			src:  "v:\n  - a # c\n  - \nw: 1\n",
			want: "- a # c\n- null \n",
		},
		"nested sequence": {
			src:  "v:\n  - - \n    - a # c\n",
			want: "- - null \n  - a # c\n",
		},
		"sequence in a mapping": {
			src:  "v:\n  k:\n    - \n    - a # c\n",
			want: "k:\n  - null \n  - a # c\n",
		},
		"alias of the sequence": {
			src:  "a: &x\n  - \n  - a\nv:\n  k: *x\n  j: 1 # c\n",
			want: "k:\n  - null \n  - a\nj: 1 # c\n",
		},
		"alias in a sequence without a comment": {
			src:  "s: &s\n  - \n  - a\nv:\n- *s\n",
			want: "-\n  - null \n  - a\n",
		},
		"alias in a mapping without a comment": {
			src:  "s: &s\n  - \nv:\n  k: *s\n  j: 1\n",
			want: "k:\n  - null \nj: 1",
		},
		"later value read first without a comment": {
			src:  "v:\n  - \n  - a\nw: 1\n",
			want: "- null \n- a\n",
		},
		"no blank after the dash": {
			src:  "v:\n  -\n\n  - a # c\n",
			want: "- null\n\n- a # c\n",
		},
		"no comment": {
			src:  "v:\n  - \n  - a\n",
			want: "- null \n- a",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			// The decoder reads W before V.
			var got struct{ W, V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)

			var stock any

			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.EqualValues(t, want.V, stock)
		})
	}
}

func TestUnmarshalReusedAnchorNameInAny(t *testing.T) {
	t.Parallel()

	// Without ResolveAlias, the decoder holds each anchor by its name. An
	// any field that reads a second anchor of the name replaces the value
	// that a typed field read from the first one.
	var got struct {
		A int `yaml:"a"`
		B any `yaml:"b"`
		C int `yaml:"c"`
	}

	require.NoError(t, yaml.Unmarshal([]byte("a: &k 1\nb: &k 2\nc: *k\n"), &got))
	assert.Equal(t, 1, got.A)
	assert.Equal(t, uint64(2), got.B)
	assert.Equal(t, 2, got.C)
}

func TestUnmarshalerBytesPlainScalarEndingInColon(t *testing.T) {
	t.Parallel()

	// Go-yaml reads a colon at the end of a plain scalar in block text as the
	// indicator of a pair. So the text writes such a scalar double-quoted
	// when an alias writes it, or when it is the whole text.
	tcs := map[string]struct {
		src  string
		want string
	}{
		"alias in a block mapping": {
			src:  "a: [&x :]\nv:\n  q: *x\n  r: 1\n",
			want: "q: \":\"\nr: 1",
		},
		"alias in a block sequence": {
			src:  "a: [&x :]\nv:\n  - *x\n  - 1\n",
			want: "- \":\"\n- 1",
		},
		"alias before a comment": {
			src:  "a: [&x :]\nv:\n  q: *x # c\n  r: 1\n",
			want: "q: \":\" # c\nr: 1",
		},
		"alias of a tagged scalar": {
			src:  "a: [&x !t :]\nv:\n  q: *x\n  r: 1\n",
			want: "q: !t \":\"\nr: 1",
		},
		"tagged alias of a tagged scalar": {
			src:  "%TAG !! tag:x,1:\n---\na: [&x !t :]\nv:\n  q: !!u *x\n  r: 1\n",
			want: "q: !<tag:x,1:u> \":\"\nr: 1",
		},
		"alias of a key": {
			src:  "a:\n  &x b:: 1\nv:\n  q: *x\n  r: 1\n",
			want: "q: \"b:\"\nr: 1",
		},
		"alias as the whole text": {
			src:  "a: [&x :]\nv: *x\n",
			want: "\":\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want struct{ V any }

			require.NoError(t, yaml.Unmarshal([]byte(tc.src), &want))

			// With CommentToMap, the text keeps the comments.
			var got struct{ V bytesValue }

			require.NoError(t, yaml.UnmarshalWithOptions([]byte(tc.src), &got, yaml.CommentToMap(yaml.CommentMap{})))
			assert.Equal(t, tc.want, got.V.s)

			var reread, stock any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.s), &reread))
			assert.Equal(t, want.V, reread)
			require.NoError(t, up.Unmarshal([]byte(got.V.s), &stock))
			assert.Equal(t, want.V, stock)
		})
	}
}

// methodLeaf decodes itself through an UnmarshalYAML method.
type methodLeaf struct{ S string }

func (l *methodLeaf) UnmarshalYAML(func(any) error) error {
	l.S = "method"

	return nil
}

func TestCallbackUnmarshaler(t *testing.T) {
	t.Parallel()

	// The function runs ahead of a function that takes bytes and ahead of the
	// method of the type.
	leaf := yaml.CallbackUnmarshaler(func(_ context.Context, v *methodLeaf, _ func(any) error) error {
		v.S = "callback"

		return nil
	})
	text := yaml.CustomUnmarshaler(func(v *methodLeaf, _ []byte) error {
		v.S = "bytes"

		return nil
	})

	type outer struct{ L *methodLeaf }

	pointer := yaml.CallbackUnmarshaler(func(_ context.Context, v *outer, decode func(any) error) error {
		return decode(&v.L)
	})

	for _, src := range []string{"v: 1\n", "v: !t\n", "v: &a ~\n", "a: &a ~\nv: *a\n"} {
		var got struct{ V methodLeaf }

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &got, leaf, text), src)
		assert.Equal(t, methodLeaf{S: "callback"}, got.V, src)

		var below struct{ V outer }

		require.NoError(t, yaml.UnmarshalWithOptions([]byte(src), &below, leaf, pointer), src)
		assert.Equal(t, outer{L: &methodLeaf{S: "callback"}}, below.V, src)
	}
}

// The text that a callback writes for aliases can pass a bound of the
// budget. The decode then returns the error of that bound also when the
// unmarshaler drops the error of the callback and the decoder does not read
// any later node.
func TestCallbackDropsAliasBudgetError(t *testing.T) {
	t.Parallel()

	src := "a: &a xxxxxxxxxx\nv: [*a, *a, *a]\n"
	opts := []yaml.DecodeOption{
		yaml.AliasBudget(math.MaxInt, 20, math.MaxInt),
		yaml.CallbackUnmarshaler(func(_ context.Context, _ *methodLeaf, decode func(any) error) error {
			var raw up.RawMessage

			assert.ErrorIs(t, decode(&raw), yaml.ErrAliasBudget)

			return nil
		}),
	}

	var got struct{ V methodLeaf }

	require.ErrorIs(t, yaml.UnmarshalWithOptions([]byte(src), &got, opts...), yaml.ErrAliasBudget)

	dec := yaml.NewDecoder(bytes.NewReader(nil), opts...)
	require.ErrorIs(t, dec.DecodeFromNode(parseBody(t, src), &got), yaml.ErrAliasBudget)
}

// givenError is the error that a callback returns under
// [yaml.CallbackError].
type givenError struct{ err error }

func (e *givenError) Error() string { return "given" }

func (e *givenError) Unwrap() error { return e.err }

// copiedError is a copy of a [givenError].
type copiedError struct{ of error }

func (e *copiedError) Error() string { return "copy" }

func (e *copiedError) CopyOf(given error) bool { return errors.Is(e.of, given) }

func TestCallbackError(t *testing.T) {
	t.Parallel()

	type fields struct{ N int }

	type value struct{ fields }

	// The unmarshaler returns the result of end for the error that its
	// callback returned.
	decode := func(end func(error) error, opts ...yaml.DecodeOption) error {
		var got struct{ V value }

		return yaml.UnmarshalWithOptions([]byte("v: {n: hi, z: 1}\n"), &got, append(opts,
			yaml.CollectErrors(),
			yaml.CallbackError(func(err error) error { return &givenError{err: err} }),
			yaml.CallbackUnmarshaler(func(_ context.Context, v *value, decode func(any) error) error {
				err := decode(&v.fields)
				require.EqualError(t, err, "given")

				return end(err)
			}),
		)...)
	}

	same := func(err error) error { return err }

	// The decode returns its own error when the unmarshaler returns the error
	// of its callback, and it reports the unknown fields of that call.
	var unknown []error

	report := yaml.ReportUnknownField(func(err error) { unknown = append(unknown, err) })

	err := decode(same, report)
	_, ok := errors.AsType[*givenError](err)
	assert.False(t, ok)
	require.ErrorAs(t, err, new(*up.TypeError))
	assert.Len(t, unknown, 1)

	// A copy of the error of the callback stands for that error.
	unknown = nil
	err = decode(func(err error) error { return &copiedError{of: err} }, report)
	require.ErrorAs(t, err, new(*up.TypeError))
	assert.Len(t, unknown, 1)

	// An unmarshaler that wraps the error keeps it.
	unknown = nil
	err = decode(func(err error) error { return fmt.Errorf("w: %w", err) }, report)
	require.EqualError(t, err, "w: given")
	assert.Empty(t, unknown)
}
