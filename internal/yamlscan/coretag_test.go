package yamlscan_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

func TestCoreTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text string
		want token.ReservedTagKeyword
	}{
		"verbatim int":              {text: "!<tag:yaml.org,2002:int>", want: token.IntegerTag},
		"verbatim binary":           {text: "!<tag:yaml.org,2002:binary>", want: token.BinaryTag},
		"verbatim merge":            {text: "!<tag:yaml.org,2002:merge>", want: token.MergeTag},
		"verbatim unreserved name":  {text: "!<tag:yaml.org,2002:x>", want: "!!x"},
		"shorthand":                 {text: "!!int", want: token.IntegerTag},
		"local tag":                 {text: "!foo", want: "!foo"},
		"verbatim tag of another":   {text: "!<tag:x>", want: "!<tag:x>"},
		"verbatim tag without end":  {text: "!<tag:yaml.org,2002:int", want: "!<tag:yaml.org,2002:int"},
		"core prefix without angle": {text: "tag:yaml.org,2002:int", want: "tag:yaml.org,2002:int"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamlscan.CoreTag(tc.text))
		})
	}
}

func TestTagHandles_Tag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of each tag of the input, with the name of its shorthand.
		want map[string]token.ReservedTagKeyword
	}{
		"named handle of the core prefix": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n- !e!int 3\n- !e!x y\n- !!str z\n- !t w\n",
			want: map[string]token.ReservedTagKeyword{
				"!e!int": token.IntegerTag,
				"!e!x":   "!!x",
				"!!str":  token.StringTag,
				"!t":     "!t",
			},
		},
		"primary handle of the core prefix": {
			input: "%TAG ! tag:yaml.org,2002:\n---\n- !int 3\n- ! y\n- !<tag:yaml.org,2002:str> z\n",
			want: map[string]token.ReservedTagKeyword{
				"!int":                     token.IntegerTag,
				"!":                        "!",
				"!<tag:yaml.org,2002:str>": token.StringTag,
			},
		},
		"handle of another prefix": {
			input: "%TAG !e! tag:a,2000:\n---\n!e!int 3\n",
			want:  map[string]token.ReservedTagKeyword{"!e!int": "!e!int"},
		},
		"secondary handle of another prefix": {
			input: "%TAG !! tag:a,2000:\n---\n!!int 3\n",
			want:  map[string]token.ReservedTagKeyword{"!!int": token.IntegerTag},
		},
		"prefix that holds part of the name": {
			input: "%TAG !e! tag:yaml.org,2002:i\n---\n!e!nt 3\n",
			want:  map[string]token.ReservedTagKeyword{"!e!nt": token.IntegerTag},
		},
		"handle without a directive": {
			input: "!e!int 3\n",
			want:  map[string]token.ReservedTagKeyword{"!e!int": "!e!int"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var h yamlscan.TagHandles

			got := map[string]token.ReservedTagKeyword{}

			for _, tk := range yamlscan.Tokenize(tc.input) {
				h.Track(tk)

				if tk.Type == token.TagType {
					got[tk.Value] = h.Tag(tk.Value)
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTagHandles_Track(t *testing.T) {
	t.Parallel()

	// A directive governs only the document right after it. The "---" of
	// the next document or a "..." ends that document.
	tcs := map[string]struct {
		input string
		// The shorthand of the "!int" tag of each document.
		want []token.ReservedTagKeyword
	}{
		"later document": {
			input: "%TAG ! tag:yaml.org,2002:\n---\n!int 3\n---\n!int 4\n",
			want:  []token.ReservedTagKeyword{token.IntegerTag, "!int"},
		},
		"later document after a marker": {
			input: "%TAG ! tag:yaml.org,2002:\n---\n!int 3\n...\n---\n!int 4\n",
			want:  []token.ReservedTagKeyword{token.IntegerTag, "!int"},
		},
		"later document after a marker without a header": {
			input: "%TAG ! tag:yaml.org,2002:\n---\n!int 3\n...\n!int 4\n",
			want:  []token.ReservedTagKeyword{token.IntegerTag, "!int"},
		},
		"directive of each document": {
			input: "%TAG ! tag:a,2000:\n---\n!int 3\n...\n%TAG ! tag:yaml.org,2002:\n---\n!int 4\n",
			want:  []token.ReservedTagKeyword{"!int", token.IntegerTag},
		},
		"directive before another directive": {
			input: "%TAG ! tag:yaml.org,2002:\n%YAML 1.2\n---\n!int 3\n",
			want:  []token.ReservedTagKeyword{token.IntegerTag},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				h   yamlscan.TagHandles
				got []token.ReservedTagKeyword
			)

			for _, tk := range yamlscan.Tokenize(tc.input) {
				h.Track(tk)

				if tk.Type == token.TagType {
					got = append(got, h.Tag(tk.Value))
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTagHandles_Verbatim(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The verbatim form of the text of each tag of the input, or "" for
		// a tag that does not have one.
		want map[string]string
	}{
		"named handle": {
			input: "%TAG !e! tag:x,2000:\n---\n- !e!y 1\n- !f!y 2\n",
			want:  map[string]string{"!e!y": "!<tag:x,2000:y>", "!f!y": ""},
		},
		"primary handle": {
			input: "%TAG ! tag:x,2000:\n---\n- !y 1\n- ! 2\n- !<tag:z,2000:z> 3\n",
			want:  map[string]string{"!y": "!<tag:x,2000:y>", "!": "", "!<tag:z,2000:z>": ""},
		},
		"secondary handle": {
			input: "%TAG !! tag:a,2000:\n---\n!!int 3\n",
			want:  map[string]string{"!!int": ""},
		},
		"handle of an earlier document": {
			input: "%TAG !e! tag:x,2000:\n---\n!e!y 1\n...\n---\n!e!z 2\n",
			want:  map[string]string{"!e!y": "!<tag:x,2000:y>", "!e!z": ""},
		},
		"suffix that is not a URI": {
			input: "%TAG !e! tag:x,2000:\n---\n- !e!café 1\n- !e!a<b 2\n",
			want:  map[string]string{"!e!café": "!<tag:x,2000:caf%C3%A9>", "!e!a<b": "!<tag:x,2000:a%3Cb>"},
		},
		"prefix that is not a URI": {
			input: "%TAG !e! tag:a>b:\n---\n!e!x 1\n",
			want:  map[string]string{"!e!x": "!<tag:a%3Eb:x>"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var h yamlscan.TagHandles

			got := map[string]string{}

			for _, tk := range yamlscan.Tokenize(tc.input) {
				h.Track(tk)

				if tk.Type == token.TagType {
					verbatim, ok := h.Verbatim(tk.Value)
					assert.Equal(t, ok, verbatim != "")

					got[tk.Value] = verbatim
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestVerbatimTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		uri  string
		want string
	}{
		"URI":                        {uri: "tag:x,2000:y", want: "!<tag:x,2000:y>"},
		"local tag":                  {uri: "!e!", want: "!<!e!>"},
		"every URI character":        {uri: "a:-#;/?:@&=+$,_.!~*'()[]Z9", want: "!<a:-#;/?:@&=+$,_.!~*'()[]Z9>"},
		"escape":                     {uri: "a:%20b%c3", want: "!<a:%20b%c3>"},
		"non-ASCII rune":             {uri: "tag:x:café", want: "!<tag:x:caf%C3%A9>"},
		"closing bracket":            {uri: "tag:a>b:x", want: "!<tag:a%3Eb:x>"},
		"space and brace":            {uri: "a:a b{c}", want: "!<a:a%20b%7Bc%7D>"},
		"percent without hex digits": {uri: "a:a%zz", want: "!<a:a%25zz>"},
		"percent with one hex digit": {uri: "a:a%2", want: "!<a:a%252>"},
		"percent at the end":         {uri: "a:a%", want: "!<a:a%25>"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yamlscan.VerbatimTag(tc.uri)
			assert.Equal(t, tc.want, got)

			// The scanner reads the result as one tag.
			tks := yamlscan.Tokenize(got + " a\n")
			require.NotEmpty(t, tks)
			assert.Equal(t, token.TagType, tks[0].Type)
			assert.Equal(t, got, tks[0].Value)
		})
	}
}

func TestTagHandles_Resolve(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The tag that the text of each tag of the input names, or "" for
		// a tag that Resolve does not resolve.
		want map[string]string
	}{
		"named handle": {
			input: "%TAG !e! tag:x,2000:\n---\n- !e!y 1\n- !f!y 2\n",
			want:  map[string]string{"!e!y": "tag:x,2000:y", "!f!y": ""},
		},
		"primary handle": {
			input: "- !y 1\n- ! 2\n",
			want:  map[string]string{"!y": "!y", "!": ""},
		},
		"primary handle with a directive": {
			input: "%TAG ! tag:x,2000:\n---\n!y 1\n",
			want:  map[string]string{"!y": "tag:x,2000:y"},
		},
		"secondary handle": {
			input: "- !!int 1\n- !! 2\n",
			want:  map[string]string{"!!int": "tag:yaml.org,2002:int", "!!": ""},
		},
		"secondary handle with a directive": {
			input: "%TAG !! tag:a,2000:\n---\n!!int 3\n",
			want:  map[string]string{"!!int": "tag:a,2000:int"},
		},
		"verbatim tag": {
			input: "%TAG !e! tag:x,2000:\n---\n!<!e!y> 1\n",
			want:  map[string]string{"!<!e!y>": "!e!y"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var h yamlscan.TagHandles

			got := map[string]string{}

			for _, tk := range yamlscan.Tokenize(tc.input) {
				h.Track(tk)

				if tk.Type == token.TagType {
					tag, ok := h.Resolve(tk.Value)
					assert.Equal(t, ok, tag != "")

					got[tk.Value] = tag
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTagHandles_Declares(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Whether a directive of the last document of the input declares
		// each handle.
		want map[string]bool
	}{
		"named handle": {
			input: "%TAG !e! tag:x,2000:\n---\n!e! 1\n",
			want:  map[string]bool{"!e!": true, "!f!": false, "!": false, "!!": false},
		},
		"primary and secondary handles": {
			input: "%TAG ! tag:x,2000:\n%TAG !! tag:a,2000:\n---\n1\n",
			want:  map[string]bool{"!": true, "!!": true, "!e!": false},
		},
		"handle of an earlier document": {
			input: "%TAG !e! tag:x,2000:\n---\n1\n...\n---\n2\n",
			want:  map[string]bool{"!e!": false},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var h yamlscan.TagHandles

			for _, tk := range yamlscan.Tokenize(tc.input) {
				h.Track(tk)
			}

			got := map[string]bool{}
			for handle := range tc.want {
				got[handle] = h.Declares(handle)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNodeTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  token.ReservedTagKeyword
		// Whether the directive of the tag makes it a core tag.
		core bool
	}{
		"named handle of the core prefix": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n!e!int 3\n",
			want:  token.IntegerTag,
			core:  true,
		},
		"unreserved name under the core prefix": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n!e!x 3\n",
			want:  "!!x",
			core:  true,
		},
		"handle of another prefix": {
			input: "%TAG !e! tag:a,2000:\n---\n!e!int 3\n",
			want:  "!e!int",
		},
		"secondary handle of another prefix": {
			input: "%TAG !! tag:a,2000:\n---\n!!int 3\n",
			want:  token.IntegerTag,
		},
		"verbatim tag": {
			input: "!<tag:yaml.org,2002:int> 3\n",
			want:  token.IntegerTag,
		},
		"shorthand without a directive": {
			input: "!!int 3\n",
			want:  token.IntegerTag,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			tags := ast.Filter(ast.TagType, f.Docs[len(f.Docs)-1].Body)
			require.Len(t, tags, 1)

			tag, ok := tags[0].(*ast.TagNode)
			require.True(t, ok)

			assert.Equal(t, tc.want, yamlscan.NodeTag(tag))
			assert.Equal(t, tc.core, yamlscan.CoreDirective(tag))
		})
	}
}
