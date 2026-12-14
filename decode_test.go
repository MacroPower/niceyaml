package niceyaml_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	slashpath "path"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/schema"
)

var (
	// Sentinel errors for mock validators.
	errSchemaValidationFailed = errors.New("schema validation failed: name cannot be 'invalid'")
	errNameRequired           = errors.New("name is required")
	errDocumentRejected       = errors.New("document rejected")
	errPlainValidation        = errors.New("plain validation failure")

	// The error rejectingUnmarshaler and wrappingUnmarshaler report from
	// their own decode.
	errUnmarshal = errors.New("unmarshaler rejected the value")

	// The error decodeLevel reports for a name that is no level.
	errUnknownLevel = errors.New("unknown level")

	// OpenOnlyDoc is a document whose hours hold an open and no close.
	openOnlyDoc = stringtest.LinesLF("spec:", "  hours:", "    open: 9")

	// DecodeNameValueDoc is a document that sets both fields of a
	// [plainConfig] and of a [validatorConfig].
	decodeNameValueDoc = stringtest.LinesLF("name: test", "value: 42")

	// The errors the unmarshalers of this file report.
	errBadServer    = errors.New("bad server")
	errRepoRequired = errors.New("repo is required")
	errPortRequired = errors.New("port is required")
	errNegativeA    = errors.New("a must not be negative")
	errGuarded      = errors.New("guarded")
	errLimitsNote   = errors.New("see the limits docs")
	errFromDefault  = errors.New("started from the default")

	// The calls of the UnmarshalText method of [problemLevel], by text.
	levelCalls callCounter

	// The calls of the UnmarshalJSON method of [problemEither].
	eitherCalls callCounter

	// The calls of the UnmarshalText method of [problemOnce], by text.
	onceCalls callCounter

	// The calls of the UnmarshalText method of [problemEndingText], by
	// text.
	endingCalls callCounter

	// The function that the UnmarshalText method of [problemEndingText]
	// calls to end a context, by text.
	textEndings sync.Map

	// The error tier reports for text it does not know.
	errUnknownTier = errors.New("unknown tier")

	// The error a span reports for a to below its from.
	errSpan = errors.New("to is below from")
)

// decodedAs decodes n into a T through [niceyaml.Node.Decode]. A table
// that lists decodes into several types holds it as a func of one type.
func decodedAs[T any](t *testing.T, n *niceyaml.Node) (any, error) {
	t.Helper()

	return n.Decode[T](t.Context())
}

// decodedEntry decodes n into a map of T values through
// [niceyaml.Node.Decode] and returns the value at the key "e". A table that
// lists decodes into several types holds it as a func of one type.
func decodedEntry[T any](t *testing.T, n *niceyaml.Node) (any, error) {
	t.Helper()

	m, err := n.Decode[map[string]T](t.Context())
	if err != nil {
		return nil, err
	}

	v, ok := m["e"]
	require.True(t, ok, "the map has no entry e")

	return v, nil
}

// requireDocumentValues decodes every document of input into an any and
// compares the values with want. When kept is not empty, the tree of the
// file must also hold that comment.
func requireDocumentValues(t *testing.T, input, kept string, want []any) {
	t.Helper()

	source := niceyaml.NewSourceFromString(input)

	file, err := source.File()
	require.NoError(t, err)

	if kept != "" {
		assert.Contains(t, file.String(), kept)
	}

	docs := source.Documents()

	got := make([]any, len(docs))
	for i, d := range docs {
		got[i], err = d.Decode[any](t.Context())
		require.NoError(t, err)
	}

	assert.Equal(t, want, got)
}

func TestDecode_GoYAMLErrorReachable(t *testing.T) {
	t.Parallel()

	// The binding renders the position itself, so the chain carries the
	// go-yaml message alone, but the original error stays reachable. The
	// text of the go-yaml error holds an excerpt of the source, which no
	// message of the chain may hold.
	t.Run("decode error", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "b: notanint\n")

		_, err := dd.Decode[struct{ B int }](t.Context())
		require.Error(t, err)

		yamlErr, ok := errors.AsType[yaml.Error](err)
		require.True(t, ok, "errors.As finds no yaml.Error: %v", err)
		require.Contains(t, yamlErr.Error(), "b: notanint")

		for _, msg := range chainMessages(err) {
			assert.NotContains(t, msg, "notanint", "the go-yaml excerpt leaked into the chain")
		}
	})

	// A hook that wraps a go-yaml error at its own node binds at that
	// node, and the message keeps the text of the wrapper.
	t.Run("hook error that wraps a go-yaml error", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF("password: hunter2", "ttl: forever"),
			niceyaml.WithName("secrets.yaml"), niceyaml.WithExcerpts(false))

		_, err := dd.Decode[struct {
			TTL wrappedTTL `yaml:"ttl"`
		}](t.Context())
		require.EqualError(t, err, "secrets.yaml:2:6: $.ttl: ttl: must be a number")

		var syntaxErr *yaml.SyntaxError

		require.ErrorAs(t, err, &syntaxErr)

		for _, msg := range chainMessages(err) {
			assert.NotContains(t, msg, "hunter2", "the go-yaml excerpt leaked into the chain")
		}
	})

	// A hook that decodes the bytes go-yaml hands it parses them again, so
	// the token of its error is not one of the document. The error binds
	// at the value of the hook, which is the root here, and its message is
	// one line.
	t.Run("hook error at a token of another parse", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF("password: hunter2", "ttl: forever"),
			niceyaml.WithName("secrets.yaml"), niceyaml.WithExcerpts(false))

		_, err := dd.Decode[reparsedTTL](t.Context())
		require.EqualError(t, err,
			"secrets.yaml:1:1: $: cannot unmarshal string into Go struct field plainReparsedTTL.TTL of type int")

		var typeErr *yaml.TypeError

		require.ErrorAs(t, err, &typeErr)

		for _, msg := range chainMessages(err) {
			assert.NotContains(t, msg, "hunter2", "the go-yaml excerpt leaked into the chain")
		}
	})

	// Two anchors share a name, and the message spells the name as the
	// document does. The excerpt that go-yaml draws stays out of the
	// message.
	reused := map[string]struct {
		decode func(*testing.T, *niceyaml.Node) error
		want   string
	}{
		"hook error that wraps a go-yaml error at an alias of a reused name": {
			decode: func(t *testing.T, n *niceyaml.Node) error {
				t.Helper()

				_, err := n.Decode[struct {
					B wrappedAlias `yaml:"b"`
				}](t.Context())

				return err
			},
			want: `s.yaml:5:6: $.b.j: b: could not find alias "x"`,
		},
		"hook error that locates a go-yaml error at an alias of a reused name": {
			decode: func(t *testing.T, n *niceyaml.Node) error {
				t.Helper()

				_, err := n.Decode[struct {
					B invalidAlias `yaml:"b"`
				}](t.Context())

				return err
			},
			want: `s.yaml:5:6: $.b.j: b: could not find alias "x"`,
		},
	}

	for name, tc := range reused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t,
				stringtest.LinesLF("a: &x 1", "c: &x 3", "b:", "  password: hunter2", "  j: *x"),
				niceyaml.WithName("s.yaml"), niceyaml.WithExcerpts(false))

			err := tc.decode(t, dd)
			require.EqualError(t, err, tc.want)

			_, ok := errors.AsType[yaml.Error](err)
			require.True(t, ok, "errors.As finds no yaml.Error: %v", err)

			for _, msg := range chainMessages(err) {
				assert.NotContains(t, msg, "hunter2", "the go-yaml excerpt leaked into the chain")
			}
		})
	}

	t.Run("parse error", func(t *testing.T) {
		t.Parallel()

		_, err := niceyaml.NewSourceFromString("a: [\n").File()
		require.Error(t, err)

		yamlErr, ok := errors.AsType[yaml.Error](err)
		require.True(t, ok, "errors.As finds no yaml.Error: %v", err)
		require.Contains(t, yamlErr.Error(), "a: [")

		for _, msg := range chainMessages(err) {
			assert.NotContains(t, msg, "a: [", "the go-yaml excerpt leaked into the chain")
		}
	})
}

// wrappedTTL rejects the node go-yaml hands it with a go-yaml error at
// the token of that node, which it wraps.
type wrappedTTL struct{}

func (*wrappedTTL) UnmarshalYAML(node ast.Node) error {
	return fmt.Errorf("ttl: %w", &yaml.SyntaxError{Message: "must be a number", Token: node.GetToken()})
}

// wrappedAlias decodes the node go-yaml hands it with [yaml.NodeToValue]
// and wraps the error of that decode.
type wrappedAlias struct {
	M map[string]any
}

func (w *wrappedAlias) UnmarshalYAML(node ast.Node) error {
	err := yaml.NodeToValue(node, &w.M)
	if err != nil {
		return fmt.Errorf("b: %w", err)
	}

	return nil
}

// invalidAlias is [wrappedAlias] with the error of the decode inside an
// [*niceyaml.Error].
type invalidAlias struct {
	M map[string]any
}

func (i *invalidAlias) UnmarshalYAML(node ast.Node) error {
	err := yaml.NodeToValue(node, &i.M)
	if err != nil {
		return niceyaml.Invalid(fmt.Errorf("b: %w", err))
	}

	return nil
}

// reparsedTTL decodes itself from the bytes go-yaml hands it, through a
// type without the method.
type reparsedTTL struct {
	TTL int `yaml:"ttl"`
}

type plainReparsedTTL reparsedTTL

func (r *reparsedTTL) UnmarshalYAML(data []byte) error {
	return yaml.Unmarshal(data, (*plainReparsedTTL)(r)) //nolint:wrapcheck // The test inspects the error as it is.
}

func TestDocument_Decode(t *testing.T) {
	t.Parallel()

	type testStruct struct {
		Name  string `yaml:"name"`
		Value int    `yaml:"value"`
	}

	t.Run("decodes the root into a type", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(t *testing.T, n *niceyaml.Node) (any, error)
			want   any
			input  string
		}{
			"map": {
				input:  "key: value",
				decode: decodedAs[map[string]string],
				want:   map[string]string{"key": "value"},
			},
			"struct": {
				input: stringtest.JoinLF(
					"name: test",
					"value: 42",
				),
				decode: decodedAs[testStruct],
				want:   testStruct{Name: "test", Value: 42},
			},
			"slice": {
				input: stringtest.JoinLF(
					"- one",
					"- two",
					"- three",
				),
				decode: decodedAs[[]string],
				want:   []string{"one", "two", "three"},
			},
			"named tag handle": {
				input:  "%TAG !e! tag:x:\n---\na: !e!x 1\n",
				decode: decodedAs[map[string]any],
				want:   map[string]any{"a": "1"},
			},
			"named tag handle with a digit and a hyphen": {
				input:  "%TAG !E-9! tag:x:\n---\na: !E-9!x 1\n",
				decode: decodedAs[map[string]any],
				want:   map[string]any{"a": "1"},
			},
			"named tag handle with a hyphen": {
				input:  "%TAG !my-h! tag:x:\n---\na: !my-h!x 1\n",
				decode: decodedAs[map[string]any],
				want:   map[string]any{"a": "1"},
			},
			"primary tag handle": {
				input:  "%TAG ! tag:x:\n---\na: !x 1\n",
				decode: decodedAs[map[string]any],
				want:   map[string]any{"a": "1"},
			},
			"secondary tag handle": {
				input:  "%TAG !! tag:example.com,2000:app/\n---\n!!int 1 - 3\n",
				decode: decodedAs[any],
				want:   "1 - 3",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := tc.decode(t, yamltest.FirstDocument(t, tc.input))
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("decode multiple documents", func(t *testing.T) {
		t.Parallel()

		input := stringtest.Input(`
			---
			name: first
			value: 1
			---
			name: second
			value: 2
		`)

		var results []testStruct

		for _, dd := range yamltest.Documents(t, niceyaml.NewSourceFromString(input), 2) {
			result, err := dd.Decode[testStruct](t.Context())
			require.NoError(t, err)

			results = append(results, result)
		}

		assert.Equal(t, []testStruct{{Name: "first", Value: 1}, {Name: "second", Value: 2}}, results)
	})

	t.Run("alias with a trailing comment", func(t *testing.T) {
		t.Parallel()

		// The parser attaches a comment on the line of an alias to its
		// name, which the go-yaml decoder looks the anchor up by.
		tcs := map[string]struct {
			input   string
			path    paths.Path
			want    any
			comment string
		}{
			"mapping value": {
				input:   "base: &x 1\nref: *x # same as base\n",
				want:    map[string]any{"base": uint64(1), "ref": uint64(1)},
				comment: "# same as base",
			},
			"sequence item": {
				input:   "- &x 1\n- *x # c\n",
				want:    []any{uint64(1), uint64(1)},
				comment: "# c",
			},
			"scoped node": {
				input: stringtest.LinesLF(
					"base: &x 1",
					"sub:",
					"  ref: *x # same as base",
				),
				path:    paths.Current().Child("sub"),
				want:    map[string]any{"ref": uint64(1)},
				comment: "# same as base",
			},
			"scoped node through an anchor": {
				input: stringtest.LinesLF(
					"a: &a 1",
					"b: &b",
					"  - *a # c",
					"sub: {k: *b}",
				),
				path:    paths.Current().Child("sub"),
				want:    map[string]any{"k": []any{uint64(1)}},
				comment: "# c",
			},
			"spec example 2.10": {
				input: stringtest.Input(`
					---
					hr:
					  - Mark McGwire
					  # Following node labeled SS
					  - &SS Sammy Sosa
					rbi:
					  - *SS # Subsequent occurrence
					  - Ken Griffey
				`),
				want: map[string]any{
					"hr":  []any{"Mark McGwire", "Sammy Sosa"},
					"rbi": []any{"Sammy Sosa", "Ken Griffey"},
				},
				comment: "# Subsequent occurrence",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := yamltest.AtOrSelf(t, dd, tc.path).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				// The decode leaves the tree the Source shares as it was.
				assert.Contains(t, dd.DocumentAST().String(), tc.comment)
			})
		}
	})

	t.Run("comment on a line of its own after the content", func(t *testing.T) {
		t.Parallel()

		// When it keeps comments, the go-yaml parser rejects such a comment
		// in three places. One is below a root that is not a block mapping
		// or a block sequence. One is left of the first key or "-" of such
		// a root. One is between a directive and its header. Each case
		// lists the value of every document.
		tcs := map[string]struct {
			input string
			want  []any
		}{
			"plain scalar": {
				input: "x\n# c\n",
				want:  []any{"x"},
			},
			"quoted scalar on two lines": {
				input: stringtest.LinesLF(`"a`, ` b"`, "# c"),
				want:  []any{"a b"},
			},
			"anchored scalar": {
				input: "&a x\n# c\n",
				want:  []any{"x"},
			},
			"tagged scalar": {
				input: "!!str 1\n# c\n",
				want:  []any{"1"},
			},
			"indented comment": {
				input: stringtest.LinesLF("x", "  # c"),
				want:  []any{"x"},
			},
			"comment on the line and below it": {
				input: "x # same\n# c\n",
				want:  []any{"x"},
			},
			// The parser attaches a comment only to a token that starts on
			// its line, so it reads a comment on the last line of a scalar
			// on several lines as one on a line of its own.
			"comment on the last line of a plain scalar": {
				input: stringtest.LinesLF("a", " b # c"),
				want:  []any{"a b"},
			},
			"comment on the last line of a single-quoted scalar": {
				input: stringtest.LinesLF("'x", " y' # c"),
				want:  []any{"x y"},
			},
			"comment on the last line of a double-quoted scalar above a header": {
				input: stringtest.LinesLF(
					`"multi`,
					` line" # c`,
					"---",
					"x",
				),
				want: []any{"multi line", "x"},
			},
			"comment on the last line of a tagged scalar": {
				input: stringtest.LinesLF("!!str a", " b # c"),
				want:  []any{"a b"},
			},
			"comment on the last line of an anchored scalar": {
				input: stringtest.LinesLF("&x a", " b # c"),
				want:  []any{"a b"},
			},
			"comment on the last line of a scalar above an end marker": {
				input: stringtest.LinesLF("--- a", " b # c", "..."),
				want:  []any{"a b"},
			},
			"comments on and below the last line of a scalar": {
				input: stringtest.LinesLF("a", " b # c", "# d"),
				want:  []any{"a b"},
			},
			"flow sequence": {
				input: "[1, 2]\n# c\n",
				want:  []any{[]any{uint64(1), uint64(2)}},
			},
			"flow mapping": {
				input: "{a: 1}\n# c\n",
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"block scalar": {
				input: stringtest.LinesLF("--- |", "  lit", "# c"),
				want:  []any{"lit\n"},
			},
			"scalar above an end marker": {
				input: stringtest.LinesLF("x", "# c", "...", "--- y"),
				want:  []any{"x", "y"},
			},
			"flow sequence above a header": {
				input: stringtest.LinesLF("--- [1, 2]", "# c", "# d", "--- [3]"),
				want:  []any{[]any{uint64(1), uint64(2)}, []any{uint64(3)}},
			},
			"scalar after a directive": {
				input: stringtest.LinesLF("%YAML 1.2", "---", "x", "# c"),
				want:  []any{"x"},
			},
			"comment between a directive and its header": {
				input: stringtest.LinesLF("%YAML 1.2", "# c", "---", "a: 1"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment between a tag directive and its header": {
				input: stringtest.LinesLF(
					"%TAG !e! tag:example.com,2000:",
					"# c",
					"",
					"# d",
					"---",
					"!e!x y",
				),
				want: []any{"y"},
			},
			"comment left of an indented mapping below a header": {
				input: stringtest.LinesLF(
					"---",
					"  apiVersion: v1",
					"  kind: Pod",
					"# end",
				),
				want: []any{map[string]any{"apiVersion": "v1", "kind": "Pod"}},
			},
			"comment left of an indented sequence above an end marker": {
				input: stringtest.LinesLF(
					"  - a",
					"  - b",
					"# c",
					"...",
				),
				want: []any{[]any{"a", "b"}},
			},
			"comment left of a tagged indented mapping": {
				input: stringtest.LinesLF("!!map", "  a: 1", "# c"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment left of an indented mapping below a tagged header": {
				input: stringtest.LinesLF("--- !!map", "  a: 1", "# c"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment left of an indented mapping above a header": {
				input: stringtest.LinesLF(
					"  a: 1",
					"# c",
					"---",
					"b: 2",
				),
				want: []any{map[string]any{"a": uint64(1)}, map[string]any{"b": uint64(2)}},
			},
			"comment left of an indented explicit key": {
				input: stringtest.LinesLF("  ? a", "  : 1", "# c"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment left of an indented anchored key": {
				input: stringtest.LinesLF("  &x a: 1", " # c"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment left of an indented nested mapping": {
				input: stringtest.LinesLF(
					"  a:",
					"    b: 1",
					"  # c",
					"# d",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1)}}},
			},
			"comments in and left of the column of an indented mapping": {
				input: stringtest.LinesLF("  a: 1", "  # c", "# d"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment left of an indented mapping above more keys": {
				input: stringtest.LinesLF("  a: 1", "# c", "  b: 2"),
				want:  []any{map[string]any{"a": uint64(1), "b": uint64(2)}},
			},
			"comment in the column of an indented mapping": {
				input: stringtest.LinesLF("  a: 1", "  # c"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comment in the column of a sequence in a mapping": {
				input: stringtest.LinesLF("a:", "- b", "# c"),
				want:  []any{map[string]any{"a": []any{"b"}}},
			},
			// The parser takes the comment below an anchor with no value
			// that ends its document as the value of the anchor, and
			// rejects the anchor without it.
			"anchor with no value": {
				input: "&a\n# c\n",
				want:  []any{nil},
			},
			"anchor with no value above an end marker": {
				input: stringtest.LinesLF("--- &a", "# c", "..."),
				want:  []any{nil},
			},
			"anchor with no value above a header": {
				input: stringtest.LinesLF("&a", "# c", "---", "b"),
				want:  []any{nil, "b"},
			},
			// In an indented root, the parser takes an anchor that directly
			// follows a "-", or a key and its ":", on its line without the
			// comment when a header or an end marker follows the comment.
			// It rejects a comment left of the first key or "-" of the
			// root.
			"anchor with no value in an indented mapping above an end marker": {
				input: stringtest.LinesLF("  a: &x", "# c", "..."),
				want:  []any{map[string]any{"a": nil}},
			},
			"anchor with no value in an indented mapping above a header": {
				input: stringtest.LinesLF(
					"  a: &x",
					"# c",
					"---",
					"b: 1",
				),
				want: []any{map[string]any{"a": nil}, map[string]any{"b": uint64(1)}},
			},
			"anchor with no value in an indented sequence above a header": {
				input: stringtest.LinesLF(
					"  - &x",
					"# c",
					"---",
					"b: 1",
				),
				want: []any{[]any{nil}, map[string]any{"b": uint64(1)}},
			},
			"anchor with no value on a later key of an indented mapping": {
				input: stringtest.LinesLF(
					"  a: 1",
					"  b: &x",
					" # c",
					"---",
					"c: 1",
				),
				want: []any{
					map[string]any{"a": uint64(1), "b": nil},
					map[string]any{"c": uint64(1)},
				},
			},
			"anchor with no value in an anchored indented mapping": {
				input: stringtest.LinesLF(
					"&r",
					"  a: &x",
					"# c",
					"...",
				),
				want: []any{map[string]any{"a": nil}},
			},
			"anchor with no value above comments left of and in the column": {
				input: stringtest.LinesLF(
					"  a: &x",
					"# c",
					"  # d",
					"...",
				),
				want: []any{map[string]any{"a": nil}},
			},
			// The parser rejects any other anchor without the comment, so
			// the comment stays in the parser input as its value even left
			// of the first key or "-" of the root. The tree holds a null in
			// its place.
			"anchor with no value after the colon of an explicit key": {
				input: stringtest.LinesLF(
					"  ? a",
					"  : &x",
					"# c",
					"...",
				),
				want: []any{map[string]any{"a": nil}},
			},
			"anchor with no value after the colon of an explicit key above a header": {
				input: stringtest.LinesLF(
					"  ? a",
					"  : &x",
					"# c",
					"---",
					"b: 2",
				),
				want: []any{map[string]any{"a": nil}, map[string]any{"b": uint64(2)}},
			},
			"anchor with no value on a line below its key": {
				input: stringtest.LinesLF(
					"  a:",
					"    &x",
					"# c",
					"...",
				),
				want: []any{map[string]any{"a": nil}},
			},
			"anchor with no value on a line below its entry": {
				input: stringtest.LinesLF(
					"  -",
					"    &x",
					"# c",
					"---",
					"b: 2",
				),
				want: []any{[]any{nil}, map[string]any{"b": uint64(2)}},
			},
			"anchor with no value after a tag": {
				input: stringtest.LinesLF("  a: !!str &x", "# c", "..."),
				want:  []any{map[string]any{"a": ""}},
			},
			"anchor with no value after the colon of a nested explicit key": {
				input: stringtest.LinesLF(
					"  a:",
					"    ? b",
					"    : &x",
					"# c",
					"...",
				),
				want: []any{map[string]any{"a": map[string]any{"b": nil}}},
			},
			// With the comment, the parser would take the node below it
			// as the value of the anchor.
			"anchor with no value above a mapping key": {
				input: stringtest.LinesLF("a: &x", "# c", "b: 1"),
				want:  []any{map[string]any{"a": nil, "b": uint64(1)}},
			},
			"anchor with no value above a sequence entry": {
				input: stringtest.LinesLF("- &x", "# c", "- 1"),
				want:  []any{[]any{nil, uint64(1)}},
			},
			"anchor with no value in a nested mapping": {
				input: stringtest.LinesLF(
					"a:",
					"  k: &x",
					"  # c",
					"  l: 1",
					"m: 2",
				),
				want: []any{map[string]any{
					"a": map[string]any{"k": nil, "l": uint64(1)},
					"m": uint64(2),
				}},
			},
			"anchor with no value above a dedent": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x",
					"  # c",
					"c: 1",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": nil},
					"c": uint64(1),
				}},
			},
			"anchor with no value above blank lines and comments": {
				input: stringtest.LinesLF(
					"a: &x",
					"",
					"# c",
					"# d",
					"",
					"b: 1",
				),
				want: []any{map[string]any{"a": nil, "b": uint64(1)}},
			},
			"anchor with no value in a mapping in a sequence": {
				input: stringtest.LinesLF("- a: &x", "  # c", "  b: 1"),
				want:  []any{[]any{map[string]any{"a": nil, "b": uint64(1)}}},
			},
			"anchor with no value in a nested sequence": {
				input: stringtest.LinesLF(
					"- - &x",
					"  # c",
					"  - 1",
					"- 2",
				),
				want: []any{[]any{[]any{nil, uint64(1)}, uint64(2)}},
			},
			// Below a comment left of its "-", the parser gives the anchor
			// a null value. Without the comment, it takes the key in the
			// column of that "-" as the value of the anchor.
			"anchor with no value in a sequence in the column of its key": {
				input: stringtest.LinesLF(
					"p:",
					"  q:",
					"  - &x",
					"# c",
					"  n: 1",
				),
				want: []any{map[string]any{
					"p": map[string]any{"q": []any{nil}, "n": uint64(1)},
				}},
			},
			"anchor with no value in a sequence in the column of a key of an entry": {
				input: stringtest.LinesLF(
					"- p:",
					"  - &x",
					"# c",
					"  n: 1",
				),
				want: []any{[]any{map[string]any{"p": []any{nil}, "n": uint64(1)}}},
			},
			// The anchor still takes the indented node below the comment.
			"anchor above a comment and its nested value": {
				input: stringtest.LinesLF(
					"a: &x",
					"# c",
					"  b: 1",
					"c: *x",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": uint64(1)},
					"c": map[string]any{"b": uint64(1)},
				}},
			},
			// Below a comment left of the key or "-" that the anchor
			// directly follows on its line, the parser gives the anchor a
			// null value and rejects the value of the anchor.
			"comment left of the key above a sequence in its column": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x",
					"# c",
					"  - 1",
				),
				want: []any{map[string]any{"a": map[string]any{"b": []any{uint64(1)}}}},
			},
			"comment left of the key above an indented value": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x",
					"# c",
					"    c: 1",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": map[string]any{"c": uint64(1)}},
				}},
			},
			"comment left of the entry above an indented value": {
				input: stringtest.LinesLF("- - &x", "# c", "    - 1"),
				want:  []any{[]any{[]any{[]any{uint64(1)}}}},
			},
			"comment left of the key below a comment on its line": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x # c",
					"# d",
					"    c: 1",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": map[string]any{"c": uint64(1)}},
				}},
			},
			// The first comment on a line of its own decides for the
			// comments below it.
			"comment left of the key below a comment in its column": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x",
					"  # c",
					"# d",
					"    c: 1",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": map[string]any{"c": uint64(1)}},
				}},
			},
			"comment in the column of the key below a comment left of it": {
				input: stringtest.LinesLF(
					"a:",
					"  b: &x",
					"# c",
					"    # d",
					"    c: 1",
				),
				want: []any{map[string]any{
					"a": map[string]any{"b": map[string]any{"c": uint64(1)}},
				}},
			},
			// The parser accepts a comment left of the "?" of an explicit
			// key above the value of the anchor.
			"comment left of an explicit key above an indented value": {
				input: stringtest.LinesLF(
					"  ? a",
					"  : &x",
					"# c",
					"    b: 2",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(2)}}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				requireDocumentValues(t, tc.input, "", tc.want)
			})
		}
	})

	t.Run("anchor with no value above a comment", func(t *testing.T) {
		t.Parallel()

		// The parser takes the comment as the value of the anchor. Each
		// typed decode reads the anchored node as null, as it reads "&x ~".
		type config struct {
			List []int `yaml:"list"`
			A    int   `yaml:"a"`
		}

		listPath := paths.Current().Child("list")

		tcs := map[string]struct {
			input string
			path  paths.Path
			// Whether the anchor is the value of the list field, so that a
			// decode of the document leaves the list empty.
			field bool
		}{
			"anchored null": {
				input: "&x ~\n",
			},
			"root": {
				input: "&x\n# c\n",
			},
			"root above a header": {
				input: stringtest.LinesLF("--- &x", "# c", "---", "b: 1"),
			},
			"anchored null mapping value": {
				input: "list: &d ~\n",
				path:  listPath,
				field: true,
			},
			"mapping value": {
				input: "list: &d\n# end\n",
				path:  listPath,
				field: true,
			},
			"mapping value after a reused anchor name": {
				input: stringtest.LinesLF("x: &d 1", "y: *d", "list: &d", "# end"),
				path:  listPath,
				field: true,
			},
			"mapping value above a header": {
				input: stringtest.LinesLF("list: &d", "# end", "---", "b: 1"),
				path:  listPath,
				field: true,
			},
			"sequence item": {
				input: "- &d\n# end\n",
				path:  paths.Current().Index(0),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input)
				node := yamltest.AtOrSelf(t, doc, tc.path)

				cfg := &config{A: 7}
				require.NoError(t, node.DecodeInto(t.Context(), &cfg))
				assert.Nil(t, cfg)

				list, err := node.Decode[[]int](t.Context())
				require.NoError(t, err)
				assert.Nil(t, list)

				str := new("keep")
				require.NoError(t, node.DecodeInto(t.Context(), &str))
				assert.Nil(t, str)

				if tc.field {
					got, err := doc.Decode[config](t.Context())
					require.NoError(t, err)
					assert.Equal(t, config{}, got)
				}
			})
		}
	})

	t.Run("null under an anchor or a tag", func(t *testing.T) {
		t.Parallel()

		type inner struct {
			A int `yaml:"a"`
		}

		// Each input holds a null at e, through its anchors, tags, and
		// aliases. A decode leaves the value at e as a decode of "e: null"
		// leaves it, so a pointer is nil and any other value is at its
		// start.
		inputs := map[string]struct {
			input string
			refs  string
		}{
			"anchored":         {input: "e: &e null\n"},
			"anchored tilde":   {input: "e: &e ~\n"},
			"tagged":           {input: "e: !!null null\n"},
			"anchored, tagged": {input: "e: &e !!null ~\n"},
			"anchor of a tagged alias of a null": {
				input: stringtest.LinesLF("n: &n null", "e: &e !t *n"),
			},
			"alias of an anchor of a tagged alias of a null": {
				input: stringtest.LinesLF("n: &n null", "f: &f !t *n", "e: *f"),
			},
			"alias of a reference anchor of a tagged alias of a null": {
				input: "e: *f\n",
				refs:  stringtest.LinesLF("n: &n null", "f: &f !t *n"),
			},
		}

		targets := map[string]func(t *testing.T, n *niceyaml.Node) (any, error){
			"struct":             decodedEntry[inner],
			"map":                decodedEntry[map[string]int],
			"slice":              decodedEntry[[]int],
			"int":                decodedEntry[int],
			"string":             decodedEntry[string],
			"pointer to struct":  decodedEntry[*inner],
			"pointer to map":     decodedEntry[*map[string]int],
			"pointer to slice":   decodedEntry[*[]int],
			"pointer to int":     decodedEntry[*int],
			"pointer to pointer": decodedEntry[**inner],
			// The decoder reads a time and a duration itself.
			"time":                decodedEntry[time.Time],
			"pointer to time":     decodedEntry[*time.Time],
			"duration":            decodedEntry[time.Duration],
			"pointer to duration": decodedEntry[*time.Duration],
		}

		for name, in := range inputs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var opts []niceyaml.SourceOption

				if in.refs != "" {
					opts = append(opts, yamltest.References(in.refs))
				}

				doc := yamltest.FirstDocument(t, in.input, opts...)
				plain := yamltest.FirstDocument(t, "e: null\n")

				for target, decode := range targets {
					want, err := decode(t, plain)
					require.NoError(t, err, target)

					got, err := decode(t, doc)
					require.NoError(t, err, target)
					assert.Equal(t, want, got, target)
				}
			})
		}

		// A field of a struct keeps its defaults at such a null, as it
		// does at "x: null".
		type fields struct {
			M map[string]int `yaml:"m"`
			P *inner         `yaml:"p"`
			Q *int           `yaml:"q"`
			S inner          `yaml:"s"`
			X int            `yaml:"x"`
		}

		defaults := niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(f *fields) {
			f.M = map[string]int{"d": 1}
			f.P = &inner{A: 4}
			f.Q = new(5)
			f.S = inner{A: 3}
			f.X = 7
		}))

		got, err := yamltest.FirstDocument(t, stringtest.LinesLF(
			"m: &m null",
			"p: &p null",
			"q: !!null null",
			"s: !!null &s ~",
			"x: &x null",
		)).Decode[fields](t.Context(), defaults)
		require.NoError(t, err)
		assert.Equal(t, fields{M: map[string]int{"d": 1}, S: inner{A: 3}, X: 7}, got)

		// A tag that reads a null as a string gives a string to a scalar.
		str, err := yamltest.FirstDocument(t, "e: &e !!str null\n").Decode[map[string]*string](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*string{"e": new("")}, str)

		// A struct, a map, or a slice, and a pointer to one, still reads a
		// null under such a tag as a null.
		collections := map[string]func(t *testing.T, n *niceyaml.Node) (any, error){
			"struct":            decodedEntry[inner],
			"map":               decodedEntry[map[string]int],
			"slice":             decodedEntry[[]int],
			"pointer to struct": decodedEntry[*inner],
			"pointer to map":    decodedEntry[*map[string]int],
		}

		plain := yamltest.FirstDocument(t, "e: null\n")

		for _, input := range []string{
			"e: &e !!str null\n",
			stringtest.LinesLF("n: &n null", "e: !!str *n"),
		} {
			doc := yamltest.FirstDocument(t, input)

			for target, decode := range collections {
				want, err := decode(t, plain)
				require.NoError(t, err, target)

				got, err := decode(t, doc)
				require.NoError(t, err, "%s: %q", target, input)
				assert.Equal(t, want, got, "%s: %q", target, input)
			}
		}

		// A key reads as a null the same way, so a pointer key is nil.
		keys, err := yamltest.FirstDocument(t, "&k ~: 1\n").Decode[map[*string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[*string]int{nil: 1}, keys)
	})

	t.Run("field of a pointer to a pointer", func(t *testing.T) {
		t.Parallel()

		type config struct {
			V **int `yaml:"v"`
		}

		got, err := yamltest.FirstDocument(t, "v: 5\n").Decode[config](t.Context())
		require.NoError(t, err)
		require.NotNil(t, got.V)
		assert.Equal(t, new(5), *got.V)
	})

	t.Run("int-tagged integer", func(t *testing.T) {
		t.Parallel()

		// An integer under a !!int tag decodes into every integer type. A
		// decode into an interface reads it as a Go int, as go-yaml does.
		type config struct {
			Version int `yaml:"version"`
		}

		tcs := map[string]struct {
			input   string
			want    int64
			wantAny any
		}{
			"integer": {
				input:   "version: !!int 16\n",
				want:    16,
				wantAny: 16,
			},
			"hex integer": {
				input:   "version: !!int 0x10\n",
				want:    16,
				wantAny: 16,
			},
			"negative integer": {
				input:   "version: !!int -5\n",
				want:    -5,
				wantAny: -5,
			},
			"anchor on the tag": {
				input:   "version: &v !!int 0x10\n",
				want:    16,
				wantAny: 16,
			},
			"tag on an anchor": {
				input:   "version: !!int &v 0x10\n",
				want:    16,
				wantAny: 16,
			},
			"alias to a tagged anchor": {
				input:   "base: &k !!int 16\nversion: *k\n",
				want:    16,
				wantAny: 16,
			},
			"after a reused anchor name": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"version: !!int 16",
				),
				want:    16,
				wantAny: 16,
			},
			"alias to a tagged anchor of a reused name": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x !!int 16",
					"version: *x",
				),
				want:    16,
				wantAny: 16,
			},
			"after nested collections": {
				input: stringtest.LinesLF(
					"spec:",
					"  name: x",
					"  ports: [80, {n: !!str 1}]",
					"version: !!int 0x10",
				),
				want:    16,
				wantAny: 16,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := dd.Decode[config](t.Context())
				require.NoError(t, err)
				assert.Equal(t, config{Version: int(tc.want)}, got)

				node := yamltest.At(t, dd, paths.Current().Child("version"))

				gotInt, err := node.Decode[int64](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, gotInt)

				gotAny, err := node.Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.wantAny, gotAny)
			})
		}
	})

	t.Run("int-tagged integer past the range of an int", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "version: !!int 18446744073709551615\n")

		got, err := dd.Decode[struct {
			Version uint64 `yaml:"version"`
		}](t.Context())
		require.NoError(t, err)
		assert.Equal(t, uint64(18446744073709551615), got.Version)

		gotAny, err := yamltest.At(t, dd, paths.Current().Child("version")).Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, uint64(18446744073709551615), gotAny)
	})

	t.Run("int-tagged value that is not an integer", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Version int64 `yaml:"version"`
		}

		tcs := map[string]struct {
			input string
			want  string
		}{
			"word": {
				input: "version: !!int abc\n",
				want:  "1:16: $.version: expected integer, got string",
			},
			"fraction": {
				input: "version: !!int 1.5\n",
				want:  "1:16: $.version: expected integer, got float",
			},
			"integer past the range of a uint64": {
				input: "version: !!int 99999999999999999999\n",
				want:  "1:16: $.version: expected integer, got string",
			},
			"block scalar": {
				input: "version: !!int |\n  5\n",
				want:  "1:16: $.version: expected integer, got string",
			},
			"block scalar below the tag": {
				input: "version: !!int\n  |\n  5\n",
				want:  "2:3: $.version: expected integer, got string",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				_, err := dd.Decode[config](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				require.EqualError(t, err, tc.want)

				_, err = yamltest.At(t, dd, paths.Current().Child("version")).Decode[any](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("int-tagged integer in the text of an UnmarshalYAML method", func(t *testing.T) {
		t.Parallel()

		// The text spells the tag, and the space before it, as the
		// document does, so it parses to the same mapping again.
		type wrapper struct {
			Spec rawText `yaml:"spec"`
		}

		tcs := map[string]struct {
			input string
			want  string
		}{
			"tag": {
				input: stringtest.LinesLF("spec:", "  version: !!int 16"),
				want:  "version: !!int 16\n",
			},
			"tag on an anchor": {
				input: stringtest.LinesLF("spec:", "  version: !!int &x 16"),
				want:  "version: !!int &x 16\n",
			},
			"anchors on both sides of the tag": {
				input: stringtest.LinesLF("spec:", "  version: &x !!int &y 16"),
				want:  "version: &x !!int &y 16\n",
			},
			"after a reused anchor name": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"spec:",
					"  version: !!int 16",
				),
				want: "version: !!int 16\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := dd.Decode[wrapper](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got.Spec.text)

				var spec map[string]any

				require.NoError(t, yaml.Unmarshal([]byte(got.Spec.text), &spec))
				assert.Equal(t, map[string]any{"version": 16}, spec)

				whole, err := dd.Decode[rawText](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.input, whole.text)
			})
		}
	})

	t.Run("comment on a line of its own inside a flow collection", func(t *testing.T) {
		t.Parallel()

		// The go-yaml parser rejects such a comment before a key of a flow
		// mapping, and before a ",", ":", "]", or "}", when it keeps
		// comments. It reads one before any other node as the head comment
		// of that node, so the tree keeps it. Each case lists the value of
		// every document and the comment the tree keeps, if any.
		tcs := map[string]struct {
			input string
			kept  string
			want  []any
		}{
			"comment at the start of a flow mapping": {
				input: stringtest.LinesLF(
					"config: {",
					"  # production",
					"  name: prod",
					" }",
				),
				want: []any{map[string]any{"config": map[string]any{"name": "prod"}}},
			},
			"comment between flow mapping entries": {
				input: stringtest.LinesLF(
					"a: {",
					"  b: 1,",
					"  # c",
					"  c: 2",
					" }",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1), "c": uint64(2)}}},
			},
			"comment before a comma in a flow mapping": {
				input: stringtest.LinesLF(
					"a: {",
					"  b: 1",
					"  # c",
					"  , c: 2",
					" }",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1), "c": uint64(2)}}},
			},
			"comments before a closing brace": {
				input: stringtest.LinesLF(
					"a: {",
					"  b: 1",
					"  # c",
					"  # d",
					" }",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1)}}},
			},
			"comment after a trailing comma in a flow mapping": {
				input: stringtest.LinesLF(
					"a: {",
					"  b: 1,",
					"  # c",
					" }",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1)}}},
			},
			"comment in an empty flow mapping": {
				input: stringtest.LinesLF("a: {", "  # c", " }"),
				want:  []any{map[string]any{"a": map[string]any{}}},
			},
			"comment between an explicit key and its colon": {
				input: stringtest.LinesLF(
					"a: {",
					"  ? b",
					"  # c",
					"  : 1",
					" }",
				),
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1)}}},
			},
			"comment after an explicit key indicator in a flow mapping": {
				input: stringtest.LinesLF("a: {? ", "  # c", "  b : 1, c: d}"),
				want:  []any{map[string]any{"a": map[string]any{"b": uint64(1), "c": "d"}}},
			},
			"comment after an explicit key indicator in a flow sequence": {
				input: stringtest.LinesLF("a: [? ", "  # c", "  b : 1, c]"),
				want:  []any{map[string]any{"a": []any{map[string]any{"b": uint64(1)}, "c"}}},
			},
			"comments after an explicit key indicator in a root flow sequence": {
				input: stringtest.LinesLF(
					"[? ",
					"  # c",
					"  # d",
					"  b : 1, c]",
				),
				want: []any{[]any{map[string]any{"b": uint64(1)}, "c"}},
			},
			"comment before a closing bracket": {
				input: stringtest.LinesLF(
					"a: [",
					"  1",
					"  # c",
					" ]",
				),
				want: []any{map[string]any{"a": []any{uint64(1)}}},
			},
			"comment before a comma in a flow sequence": {
				input: stringtest.LinesLF(
					"a: [",
					"  1",
					"  # c",
					"  , 2",
					" ]",
				),
				want: []any{map[string]any{"a": []any{uint64(1), uint64(2)}}},
			},
			"comment after a trailing comma in a flow sequence": {
				input: stringtest.LinesLF(
					"a: [",
					"  1,",
					"  # c",
					" ]",
				),
				want: []any{map[string]any{"a": []any{uint64(1)}}},
			},
			"comment in an empty flow sequence": {
				input: stringtest.LinesLF("a: [", "  # c", " ]"),
				want:  []any{map[string]any{"a": []any{}}},
			},
			"comment below a comment on the line of an entry": {
				input: stringtest.LinesLF(
					"a: [",
					"  1 # c",
					"  # d",
					" ]",
				),
				kept: "# c",
				want: []any{map[string]any{"a": []any{uint64(1)}}},
			},
			// The parser reads a comment on the last line of a scalar on
			// several lines as one on a line of its own.
			"comment on the last line of an entry before a closing bracket": {
				input: stringtest.LinesLF("[a", " b # c", "]"),
				want:  []any{[]any{"a b"}},
			},
			"comment on the last line of an entry before a comma": {
				input: stringtest.LinesLF("[a", " b # c", ", d]"),
				want:  []any{[]any{"a b", "d"}},
			},
			"comment on the last line of a value before a closing brace": {
				input: stringtest.LinesLF(`{a: "x`, ` y" # c`, "}"),
				want:  []any{map[string]any{"a": "x y"}},
			},
			"flow mapping in a flow sequence": {
				input: stringtest.LinesLF(
					"a: [1, {",
					"  # c",
					"  b: 2",
					" }]",
				),
				want: []any{map[string]any{"a": []any{uint64(1), map[string]any{"b": uint64(2)}}}},
			},
			"flow mapping at the root": {
				input: stringtest.LinesLF(
					"{",
					"  # c",
					"  a: 1",
					"}",
				),
				want: []any{map[string]any{"a": uint64(1)}},
			},
			"crlf line endings": {
				input: stringtest.LinesCRLF(
					"config: {",
					"  # production",
					"  name: prod",
					" }",
				),
				want: []any{map[string]any{"config": map[string]any{"name": "prod"}}},
			},
			"second document": {
				input: stringtest.LinesLF(
					"a: {",
					"  # c",
					"  b: 1",
					" }",
					"---",
					"x: [",
					"  1",
					"  # d",
					" ]",
				),
				want: []any{
					map[string]any{"a": map[string]any{"b": uint64(1)}},
					map[string]any{"x": []any{uint64(1)}},
				},
			},
			"comment after an opening bracket": {
				input: stringtest.LinesLF(
					"a: [",
					"  # c",
					"  1",
					" ]",
				),
				kept: "# c",
				want: []any{map[string]any{"a": []any{uint64(1)}}},
			},
			"comment between flow sequence entries": {
				input: stringtest.LinesLF(
					"a: [",
					"  1,",
					"  # c",
					"  2",
					" ]",
				),
				kept: "# c",
				want: []any{map[string]any{"a": []any{uint64(1), uint64(2)}}},
			},
			"comment between a colon and its value": {
				input: stringtest.LinesLF(
					"a: {",
					"  b:",
					"  # c",
					"  1",
					" }",
				),
				kept: "# c",
				want: []any{map[string]any{"a": map[string]any{"b": uint64(1)}}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				requireDocumentValues(t, tc.input, tc.kept, tc.want)
			})
		}
	})

	t.Run("comment on a line of its own around an explicit key", func(t *testing.T) {
		t.Parallel()

		// When it keeps comments, the go-yaml parser takes such a comment
		// after a "?" or before a ":" as a key, and rejects or misreads the
		// mapping. Each case lists the value of every document and the
		// comment the tree keeps, if any.
		tcs := map[string]struct {
			input string
			kept  string
			want  []any
		}{
			"comment between a key and its colon": {
				input: stringtest.LinesLF("? a", "# c", ": 1"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"indented comment between a key and its colon": {
				input: stringtest.LinesLF("? a", "  # c", ": 1"),
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			"comments with a blank line between them": {
				input: stringtest.LinesLF(
					"? a",
					"# c",
					"",
					"# d",
					": 1",
				),
				want: []any{map[string]any{"a": uint64(1)}},
			},
			"comment before the colon of a later key": {
				input: stringtest.LinesLF(
					"? a",
					": 1",
					"? b",
					"# c",
					": 2",
				),
				want: []any{map[string]any{"a": uint64(1), "b": uint64(2)}},
			},
			"comment in a nested mapping": {
				input: stringtest.LinesLF(
					"x:",
					"  ? a",
					"  # c",
					"  : 1",
				),
				want: []any{map[string]any{"x": map[string]any{"a": uint64(1)}}},
			},
			"comment in a mapping in a sequence": {
				input: stringtest.LinesLF("- ? a", "  # c", "  : 1"),
				want:  []any{[]any{map[string]any{"a": uint64(1)}}},
			},
			"comment below a block scalar key": {
				input: stringtest.LinesLF(
					"? |",
					"  lit",
					"# c",
					": 1",
				),
				want: []any{map[string]any{"lit\n": uint64(1)}},
			},
			"comment above a block sequence value": {
				input: stringtest.LinesLF("? a", "# c", ": - 1"),
				want:  []any{map[string]any{"a": []any{uint64(1)}}},
			},
			"comment between an indicator and its key": {
				input: stringtest.LinesLF(
					"? ",
					"  # c",
					"  a",
					": 1",
				),
				want: []any{map[string]any{"a": uint64(1)}},
			},
			"comment on the line of the key": {
				input: stringtest.LinesLF("? a # k", "# c", ": 1"),
				kept:  "# k",
				want:  []any{map[string]any{"a": uint64(1)}},
			},
			// The parser reads a comment on the last line of a key on
			// several lines as one on a line of its own.
			"comment on the last line of a quoted key": {
				input: stringtest.LinesLF(`? "a`, ` b" # c`, ": 1"),
				want:  []any{map[string]any{"a b": uint64(1)}},
			},
			"comment between entries": {
				input: stringtest.LinesLF(
					"? a",
					": 1",
					"# c",
					"? b",
					": 2",
				),
				kept: "# c",
				want: []any{map[string]any{"a": uint64(1), "b": uint64(2)}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				requireDocumentValues(t, tc.input, tc.kept, tc.want)
			})
		}
	})

	t.Run("tagged scalar of a flow collection on a line left of the key", func(t *testing.T) {
		t.Parallel()

		// Indentation does not close a node inside a flow collection. A
		// scalar under a non-core tag on the next line reads as a string,
		// as it does on the line of the tag.
		tcs := map[string]struct {
			input string
			want  any
		}{
			"flow mapping": {
				input: "{a: !t\n 1}\n",
				want:  map[string]any{"a": "1"},
			},
			"flow mapping in a block mapping": {
				input: "a: {b: !t\n  1}\n",
				want:  map[string]any{"a": map[string]any{"b": "1"}},
			},
			"flow sequence in a flow mapping": {
				input: "{a: [!t\n 1]}\n",
				want:  map[string]any{"a": []any{"1"}},
			},
			"single pair in a flow sequence": {
				input: "[a: !t\n 1]\n",
				want:  []any{map[string]any{"a": "1"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("tagged key above its colon", func(t *testing.T) {
		t.Parallel()

		// A line break between a key and its ":" does not close the tag
		// of the key. A scalar under a non-core tag reads as a string, as
		// it does with the ":" on its line.
		tcs := map[string]struct {
			input string
			want  any
		}{
			"explicit key": {
				input: "{? !t 0x10\n  : b}\n",
				want:  map[string]any{"0x10": "b"},
			},
			"explicit null key": {
				input: "{? !t ~\n  : b}\n",
				want:  map[string]any{"~": "b"},
			},
			"explicit float key": {
				input: "{? !t 1.0\n  : b}\n",
				want:  map[string]any{"1.0": "b"},
			},
			"explicit key in a flow sequence": {
				input: "[? !t 0x10\n  : b]\n",
				want:  []any{map[string]any{"0x10": "b"}},
			},
			"explicit key below its tag": {
				input: "{? !t\n  0x10\n  : b}\n",
				want:  map[string]any{"0x10": "b"},
			},
			"explicit key of a block mapping": {
				input: "? !t 0x10\n  : b\n",
				want:  map[string]any{"0x10": "b"},
			},
			"implicit key below its tag": {
				input: "{!t\n  0x10\n  : b}\n",
				want:  map[string]any{"0x10": "b"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})
}

// checkHours is a value for the tests of a check bound after a decode.
type checkHours struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

// accumulatingConfig is a [niceyaml.SelfValidator] whose Validate builds
// its result in a typed pointer, as an accumulator does, so a valid value
// returns a nil [*niceyaml.Error] rather than a nil error.
type accumulatingConfig struct {
	Name  string `yaml:"name"`
	Value int    `yaml:"value"`
}

// Validate implements [niceyaml.SelfValidator].
func (c accumulatingConfig) Validate() error {
	var err *niceyaml.Error

	if c.Value == 0 {
		err = yamltest.ErrorAt("value is required", "value")
	}

	return err
}

func TestDocument_Decode_SelfValidator(t *testing.T) {
	t.Parallel()

	t.Run("runs Validate unless the last WithSelfValidation turns it off", func(t *testing.T) {
		t.Parallel()

		off := niceyaml.WithSelfValidation(false)

		tcs := map[string]struct {
			err   error
			input string
			opts  []niceyaml.DecodeOption
			// Whether Validate ran on the value a decode returns.
			validated bool
		}{
			"no option": {
				input: stringtest.JoinLF(
					"name: test",
					"value: 42",
				),
				validated: true,
			},
			"no option returns the error of Validate": {
				input: stringtest.JoinLF(
					`name: ""`,
					"value: 42",
				),
				err: errNameRequired,
			},
			"false skips Validate": {
				input: `name: ""`,
				opts:  []niceyaml.DecodeOption{off},
			},
			"false keeps schemas": {
				input: "name: invalid",
				opts:  []niceyaml.DecodeOption{niceyaml.WithValidator(nameSchema(nil)), off},
				err:   errSchemaValidationFailed,
			},
			"a later true turns Validate back on": {
				input: `name: ""`,
				opts:  []niceyaml.DecodeOption{off, niceyaml.WithSelfValidation(true)},
				err:   errNameRequired,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input)

				got, err := doc.Decode[validatorConfig](t.Context(), tc.opts...)

				// A decode into a value the caller holds runs Validate as
				// a decode that returns the value does.
				var into validatorConfig

				intoErr := doc.DecodeInto(t.Context(), &into, tc.opts...)

				if tc.err != nil {
					require.ErrorIs(t, err, tc.err)
					require.ErrorIs(t, intoErr, tc.err)

					return
				}

				require.NoError(t, err)
				require.NoError(t, intoErr)
				assert.Equal(t, tc.validated, got.validated)
				assert.Equal(t, tc.validated, into.validated)
			})
		}
	})

	t.Run("a typed nil from Validate decodes without error", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, decodeNameValueDoc)

		result, err := doc.Decode[accumulatingConfig](t.Context())
		require.NoError(t, err)
		assert.Equal(t, accumulatingConfig{Name: "test", Value: 42}, result)
	})

	t.Run("a typed non-nil from Validate binds to the document", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "name: test\nvalue: 0\n")

		_, err := doc.Decode[accumulatingConfig](t.Context())

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "2:8: $.value: value is required", bound.Error())
	})

	// A decode into a value the caller holds keeps each field the document
	// leaves out.
	t.Run("runs a schema beside Validate", func(t *testing.T) {
		t.Parallel()

		var decodeRan, intoRan bool

		doc := yamltest.FirstDocument(t, stringtest.JoinLF("name: test", "value: 42"))

		got, err := doc.Decode[validatorConfig](t.Context(), niceyaml.WithValidator(nameSchema(&decodeRan)))
		require.NoError(t, err)
		assert.True(t, decodeRan, "the schema did not run in Decode")
		assert.Equal(t, validatorConfig{Name: "test", Value: 42, validated: true}, got)

		into := validatorConfig{Value: 7}

		err = yamltest.FirstDocument(t, "name: test").
			DecodeInto(t.Context(), &into, niceyaml.WithValidator(nameSchema(&intoRan)))
		require.NoError(t, err)
		assert.True(t, intoRan, "the schema did not run in DecodeInto")
		assert.Equal(t, validatorConfig{Name: "test", Value: 7, validated: true}, into)
	})

	t.Run("a wrapper with several %w verbs answers as a join of its branches", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "port: 0\n", niceyaml.WithName("cfg.yaml"))

		tcs := map[string]struct {
			first    error
			second   error
			want     []string
			warnings []string
			invalid  bool
		}{
			"an error beside a warning fails": {
				first:    niceyaml.NewError("port is required"),
				second:   niceyaml.NewWarning("legacy layout"),
				want:     []string{"port is required [error, invalid]"},
				warnings: []string{"legacy layout [warning, invalid]"},
				invalid:  true,
			},
			"a located error beside a warning fails": {
				first:    niceyaml.NewError("port is required", niceyaml.AtPath(paths.Current().Child("port"))),
				second:   niceyaml.NewWarning("legacy layout"),
				want:     []string{"port is required [error, invalid]"},
				warnings: []string{"legacy layout [warning, invalid]"},
				invalid:  true,
			},
			"an unchecked I/O error leaves the problems beside it presumed invalid": {
				first: niceyaml.Unchecked(fs.ErrPermission),
				second: niceyaml.NewSummary("2 problems",
					errors.New("port is required"), errors.New("host is required")),
				want: []string{
					"permission denied [error, no fault]",
					"port is required [error, invalid]",
					"host is required [error, invalid]",
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				returned := map[string]error{
					"wrapper": fmt.Errorf("%w; %w", tc.first, tc.second),
					"join":    errors.Join(tc.first, tc.second),
				}

				for kind, ret := range returned {
					cfg := branchesConfig{err: ret}
					warnings := niceyaml.NewWarnings()

					err := doc.DecodeInto(warnings.Context(t.Context()), &cfg)
					require.Error(t, err, kind)

					// The decode binds each problem, and a binding orders
					// its problems by position. The warnings go to the
					// collector.
					assert.ElementsMatch(t, tc.want, severityRows(err), kind)
					assert.ElementsMatch(t, tc.warnings, severityRows(warnings.Err()), kind)
					assert.Equal(t, tc.invalid, niceyaml.IsInvalid(err), kind)
				}
			})
		}
	})
}

// validatorConfig implements niceyaml.SelfValidator.
type validatorConfig struct {
	Name      string `yaml:"name"`
	Value     int    `yaml:"value"`
	validated bool
}

func (c *validatorConfig) Validate() error {
	c.validated = true

	if c.Name == "" {
		return niceyaml.Invalid(
			errNameRequired,
			niceyaml.AtPath(paths.Current().Child("name").Key()),
		)
	}

	return nil
}

// branchesConfig implements niceyaml.SelfValidator with a Validate that
// returns the error its err field holds.
type branchesConfig struct {
	err  error
	Port int `yaml:"port"`
}

func (c branchesConfig) Validate() error {
	return c.err
}

// plainConfig does not implement niceyaml.SelfValidator.
type plainConfig struct {
	Name  string `yaml:"name"`
	Value int    `yaml:"value"`
}

// nameSchema returns a [niceyaml.Validator] that rejects a document
// whose name is "invalid" with a path error, and records each call in called
// when it is not nil.
func nameSchema(called *bool) niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(ctx context.Context, doc *niceyaml.Node) error {
		if called != nil {
			*called = true
		}

		m, err := doc.Decode[map[string]any](ctx)
		if err != nil {
			return err
		}

		if name, ok := m["name"].(string); ok && name == "invalid" {
			return niceyaml.Invalid(
				errSchemaValidationFailed,
				niceyaml.AtPath(paths.Current().Child("name").Key()),
			)
		}

		return nil
	})
}

// failingValidator always fails self-validation with a path error.
type failingValidator struct {
	Name string `yaml:"name"`
}

func (failingValidator) Validate() error {
	return yamltest.ErrorAt("rejected", "name")
}

// fieldValidator is a [niceyaml.Validator] that returns the error its
// field holds, so a nil pointer to one panics when it runs.
type fieldValidator struct {
	err error
}

func (v *fieldValidator) Check(context.Context, *niceyaml.Node) error {
	return v.err
}

func TestWithUnknownFields(t *testing.T) {
	t.Parallel()

	type strictConfig struct {
		Name string `yaml:"name"`
	}

	t.Run("option applies per call", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			path  paths.Path
		}{
			"root": {
				input: "name: test\nextra: field",
			},
			"scoped node": {
				input: stringtest.JoinLF("inner:", "  name: test", "  extra: field"),
				path:  paths.Current().Child("inner"),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				node := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.path)

				// The same node decodes strictly on one call and loosely on
				// the next, so the option belongs to the call rather than
				// the Source.
				_, err := node.Decode[strictConfig](
					t.Context(),
					niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
				)
				require.ErrorAs(t, err, new(*niceyaml.Error))

				result, err := node.Decode[strictConfig](t.Context())
				require.NoError(t, err)
				assert.Equal(t, "test", result.Name)
			})
		}
	})

	t.Run("a later mode replaces an earlier one", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "name: test\nextra: field\n")

		result, err := dd.Decode[strictConfig](t.Context(),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore),
		)
		require.NoError(t, err)
		assert.Equal(t, "test", result.Name)
	})

	t.Run("a mode outside the constants panics", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t,
			"niceyaml.WithUnknownFields: UnknownFieldsMode(3) is not one of the UnknownFieldsMode constants",
			func() { niceyaml.WithUnknownFields(niceyaml.UnknownFieldsMode(3)) })
	})

	t.Run("warn", func(t *testing.T) {
		t.Parallel()

		type item struct {
			Item  string `yaml:"item"`
			Price int    `yaml:"price"`
		}

		type menu struct {
			Name string `yaml:"name"`
			Fika []item `yaml:"fika"`
		}

		cafe := stringtest.LinesLF(
			"name: Fika",
			"fika:",
			"  - item: Kaffe",
			"    price: 35",
			"  - item: Semla",
			"    prise: 55",
			"    x-note: seasonal",
			"extra: 1",
		)
		decodeMenu := func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
			_, err := n.Decode[menu](ctx, opts...)

			return err
		}
		warn := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)
		custom := niceyaml.CustomUnmarshaler(func(_ context.Context, m *problemMirror, decode func(any) error) error {
			type plain problemMirror

			return decode((*plain)(m))
		})

		tcs := map[string]struct {
			read  func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error
			path  paths.Path
			input string
			// The options of the Source, after its name.
			source []niceyaml.SourceOption
			opts   []niceyaml.DecodeOption
			// The error of the decode, or empty for a decode that passes.
			err string
			// The warnings that the collector holds, or empty for none.
			warnings string
		}{
			"ignore": {
				input: cafe,
				opts:  []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)},
			},
			"each unknown field, in the order of the source": {
				input: cafe,
				opts:  []niceyaml.DecodeOption{warn},
				warnings: stringtest.JoinLF(
					"menu.yaml: 3 warnings",
					`menu.yaml:6:5: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:7:5: warning: $.fika[1].x-note~: unknown field "x-note"`,
					`menu.yaml:8:1: warning: $.extra~: unknown field "extra"`,
				),
			},
			"a prefix that the decode allows": {
				input: cafe,
				opts:  []niceyaml.DecodeOption{warn, niceyaml.WithAllowedFieldPrefixes("x-")},
				warnings: stringtest.JoinLF(
					"menu.yaml: 2 warnings",
					`menu.yaml:6:5: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:8:1: warning: $.extra~: unknown field "extra"`,
				),
			},
			"a value that the decoder rejects": {
				input: strings.Replace(cafe, "price: 35", "price: many", 1),
				opts:  []niceyaml.DecodeOption{warn},
				err:   "menu.yaml:4:12: $.fika[0].price: expected integer, got string",
				warnings: stringtest.JoinLF(
					"menu.yaml: 3 warnings",
					`menu.yaml:6:5: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:7:5: warning: $.fika[1].x-note~: unknown field "x-note"`,
					`menu.yaml:8:1: warning: $.extra~: unknown field "extra"`,
				),
			},
			"a validator that fails": {
				// The validator fails before the decoder runs, so the decode
				// reports no warnings.
				input: cafe,
				opts: []niceyaml.DecodeOption{
					warn,
					niceyaml.WithValidator(rejectingValidator(yamltest.ErrorAt("closed", "name"))),
				},
				err: "menu.yaml:1:7: $.name: closed",
			},
			"a scoped node": {
				input: cafe,
				path:  paths.Current().Child("fika").Index(1),
				read: func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
					_, err := n.Decode[item](ctx, opts...)

					return err
				},
				opts: []niceyaml.DecodeOption{warn},
				warnings: stringtest.JoinLF(
					"menu.yaml: 2 warnings",
					`menu.yaml:6:5: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:7:5: warning: $.fika[1].x-note~: unknown field "x-note"`,
				),
			},
			"a struct that decodes itself through its fields": {
				input: "self: {a: 1, d: 2}\n",
				read: func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
					_, err := n.Decode[struct {
						Self problemMirror `yaml:"self"`
					}](ctx, opts...)

					return err
				},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:1:14: warning: $.self.d~: unknown field "d"`,
			},
			"a struct that a custom unmarshaler decodes": {
				// The decode does not report a field below the value, as the
				// option documents.
				input: "self: {a: 1, d: 2}\n",
				read: func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
					_, err := n.Decode[struct {
						Self problemMirror `yaml:"self"`
					}](ctx, opts...)

					return err
				},
				opts: []niceyaml.DecodeOption{warn, niceyaml.OverrideTypeRules(custom)},
			},
			"a key before a merge key that reads a reference document": {
				input:    stringtest.LinesLF("name: Fika", "extra: 1", "<<: *base"),
				source:   []niceyaml.SourceOption{yamltest.References("base: &base {name: Kafe}\n")},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:2:1: warning: $.extra~: unknown field "extra"`,
			},
			"a key below an entry whose key a merge key of a reference document brings in": {
				// The fika of the mapping wins over the fika of the reference
				// document, so the decoder reads the prise.
				input:    stringtest.LinesLF("name: Fika", "fika:", "  - prise: 35", "<<: *base"),
				source:   []niceyaml.SourceOption{yamltest.References("base: &base {fika: [{item: Te}]}\n")},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:3:5: warning: $.fika[0].prise~: unknown field "prise"`,
			},
			"a key below an entry before a merge key that reads a reference document": {
				// The reference document does not hold a fika, so the decoder
				// reads the fika of the mapping.
				input:    stringtest.LinesLF("name: Fika", "fika:", "  - prise: 35", "<<: *base"),
				source:   []niceyaml.SourceOption{yamltest.References("base: &base {name: Kafe}\n")},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:3:5: warning: $.fika[0].prise~: unknown field "prise"`,
			},
			"a key that a merge key brings in from a reference document": {
				// The warning binds at the alias of the merge key, as the
				// References section of the package documentation describes.
				input:    stringtest.LinesLF("name: Fika", "<<: *base"),
				source:   []niceyaml.SourceOption{yamltest.References("base: &base {extra: 1}\n")},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:2:5: warning: $.extra~: unknown field "extra"`,
			},
			"a key behind an alias that reads a reference document": {
				// The warning binds at the alias that reads the reference
				// document.
				input:    stringtest.LinesLF("name: Fika", "fika: [*kaffe]"),
				source:   []niceyaml.SourceOption{yamltest.References("kaffe: &kaffe {item: Kaffe, prise: 35}\n")},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:2:8: warning: $.fika[0].prise~: unknown field "prise"`,
			},
			"a key inside an anchor that several aliases read": {
				// Each alias is a use of the key, with a warning of its own
				// at the place the anchor defines it.
				input: stringtest.LinesLF(
					"name: Fika",
					"x-kaffe: &k {item: Kaffe, prise: 35}",
					"fika: [*k, *k, *k, *k]",
				),
				opts: []niceyaml.DecodeOption{warn, niceyaml.WithAllowedFieldPrefixes("x-")},
				warnings: stringtest.JoinLF(
					"menu.yaml: 4 warnings",
					`menu.yaml:2:27: warning: $.fika[0].prise~: unknown field "prise"`,
					`menu.yaml:2:27: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:2:27: warning: $.fika[2].prise~: unknown field "prise"`,
					`menu.yaml:2:27: warning: $.fika[3].prise~: unknown field "prise"`,
				),
			},
			"a key inside an anchor that the decode reads before its aliases": {
				// The decoder reads the anchor once and each alias takes its
				// value. Each alias still warns of the key at its own path.
				input: stringtest.LinesLF(
					"name: Fika",
					"fika:",
					"  - &k {item: Kaffe, prise: 35}",
					"  - *k",
					"  - *k",
				),
				opts: []niceyaml.DecodeOption{warn},
				warnings: stringtest.JoinLF(
					"menu.yaml: 3 warnings",
					`menu.yaml:3:22: warning: $.fika[0].prise~: unknown field "prise"`,
					`menu.yaml:3:22: warning: $.fika[1].prise~: unknown field "prise"`,
					`menu.yaml:3:22: warning: $.fika[2].prise~: unknown field "prise"`,
				),
			},
			"a key that a failed call of an unmarshaler reads": {
				// The unmarshaler drops the error of its first call and reads
				// the value into a map, which holds the key.
				input: "v: {a: q, b: r}\n",
				read: func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
					_, err := n.Decode[struct {
						V fallbackValue `yaml:"v"`
					}](ctx, opts...)

					return err
				},
				opts: []niceyaml.DecodeOption{warn},
			},
			"a scoped node at an alias that reads a reference document": {
				input:  stringtest.LinesLF("name: Fika", "fika: [*kaffe]"),
				source: []niceyaml.SourceOption{yamltest.References("kaffe: &kaffe {item: Kaffe, prise: 35}\n")},
				path:   paths.Current().Child("fika").Index(0),
				read: func(ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) error {
					_, err := n.Decode[item](ctx, opts...)

					return err
				},
				opts:     []niceyaml.DecodeOption{warn},
				warnings: `menu.yaml:2:8: warning: $.fika[0].prise~: unknown field "prise"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				read := tc.read
				if read == nil {
					read = decodeMenu
				}

				doc := yamltest.FirstDocument(t, tc.input,
					append([]niceyaml.SourceOption{niceyaml.WithName("menu.yaml")}, tc.source...)...)
				node := yamltest.AtOrSelf(t, doc, tc.path)
				warnings := niceyaml.NewWarnings()

				err := read(warnings.Context(t.Context()), node, tc.opts...)
				if tc.err == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tc.err)
				}

				got := warnings.Err()
				if tc.warnings == "" {
					require.NoError(t, got)

					return
				}

				require.EqualError(t, got, tc.warnings)
				assert.False(t, niceyaml.HasErrors(got))
			})
		}

		t.Run("warnings match the sentinels of a rejection", func(t *testing.T) {
			t.Parallel()

			warnings := niceyaml.NewWarnings()

			require.NoError(t, decodeMenu(warnings.Context(t.Context()), yamltest.FirstDocument(t, cafe), warn))

			count := 0

			for problem := range niceyaml.Problems(warnings.Err()) {
				count++

				assert.True(t, problem.Warning)
				require.ErrorIs(t, problem.Err, niceyaml.ErrUnknownField)
				require.ErrorIs(t, problem.Err, niceyaml.ErrDecode)
				require.ErrorAs(t, problem.Err, new(*yaml.UnknownFieldError))
			}

			assert.Equal(t, 3, count)
		})

		t.Run("a decode without a collector fails before it runs", func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "self: {a: 1, b: 2, c: 3}\n")
			validated := false
			validator := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
				validated = true

				return nil
			})

			type target struct {
				Self problemMirror `yaml:"self"`
			}

			defaulted := false
			defaults := niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(*target) { defaulted = true }))

			calls := &problemCalls{}
			_, err := doc.Decode[target](context.WithValue(t.Context(), callsKey{}, calls),
				warn, defaults, niceyaml.WithValidator(validator))

			require.ErrorIs(t, err, niceyaml.ErrNoWarnings)
			require.EqualError(t, err, `unknown fields mode "warn": no Warnings collector on the context`)
			assert.False(t, niceyaml.IsInvalid(err))
			require.NotErrorIs(t, err, niceyaml.ErrDecode)
			assert.False(t, defaulted)
			assert.False(t, validated)
			assert.Zero(t, calls.count)

			// The decode with a collector calls the method once.
			calls = &problemCalls{}
			ctx := context.WithValue(niceyaml.NewWarnings().Context(t.Context()), callsKey{}, calls)
			_, err = doc.Decode[struct {
				Self problemMirror `yaml:"self"`
			}](ctx, warn)
			require.NoError(t, err)
			assert.Equal(t, 1, calls.count)
		})

		t.Run("a decode into a target without a collector fails before it runs", func(t *testing.T) {
			t.Parallel()

			const input = "self: {a: 1, b: 2, c: 3}\n"

			type inner struct {
				A int `yaml:"a"`
			}

			type target struct {
				Self *inner `yaml:"self"`
			}

			intos := map[string]func(context.Context, any, ...niceyaml.DecodeOption) error{
				"node": func(ctx context.Context, v any, opts ...niceyaml.DecodeOption) error {
					return yamltest.FirstDocument(t, input).DecodeInto(ctx, v, opts...)
				},
				"source": func(ctx context.Context, v any, opts ...niceyaml.DecodeOption) error {
					return niceyaml.NewSourceFromString(input).DecodeInto(ctx, v, opts...)
				},
			}

			for name, into := range intos {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					validated := false
					validator := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
						validated = true

						return nil
					})

					defaulted := false
					defaults := niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(*inner) { defaulted = true }))

					got := target{Self: &inner{A: 7}}
					err := into(t.Context(), &got, warn, defaults, niceyaml.WithValidator(validator))

					require.ErrorIs(t, err, niceyaml.ErrNoWarnings)
					assert.False(t, niceyaml.IsInvalid(err))
					require.NotErrorIs(t, err, niceyaml.ErrDecode)
					assert.Equal(t, target{Self: &inner{A: 7}}, got)
					assert.False(t, defaulted)
					assert.False(t, validated)

					warnings := niceyaml.NewWarnings()
					got = target{}
					err = into(warnings.Context(t.Context()), &got, warn, defaults, niceyaml.WithValidator(validator))
					require.NoError(t, err)
					assert.Equal(t, target{Self: &inner{A: 1}}, got)
					assert.True(t, validated)
					require.Error(t, warnings.Err())
					assert.False(t, niceyaml.HasErrors(warnings.Err()))
				})
			}
		})

		t.Run("a decode inside an unmarshaler keeps its warn mode", func(t *testing.T) {
			t.Parallel()

			// The unmarshaler decodes a document of its own in warn mode with
			// the context of the outer decode, so the collector gets the
			// warnings of both decodes.
			warnings := niceyaml.NewWarnings()
			doc := yamltest.FirstDocument(t, "self: {a: 1, d: 2}\n", niceyaml.WithName("menu.yaml"))

			_, err := doc.Decode[struct {
				Self problemInnerWarn `yaml:"self"`
			}](warnings.Context(t.Context()), warn)
			require.NoError(t, err)

			assert.EqualError(t, warnings.Err(), stringtest.JoinLF(
				"2 warnings",
				`inner.yaml:2:1: warning: $.b~: unknown field "b"`,
				`menu.yaml:1:14: warning: $.self.d~: unknown field "d"`,
			))
		})

		t.Run("the aliases of one anchor call the method once", func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "self: &s {a: 1, b: 2}\nlist:\n"+strings.Repeat("  - *s\n", 50))
			calls := &problemCalls{}
			ctx := context.WithValue(niceyaml.NewWarnings().Context(t.Context()), callsKey{}, calls)

			_, err := doc.Decode[struct {
				Self problemMirror   `yaml:"self"`
				List []problemMirror `yaml:"list"`
			}](ctx, warn)
			require.NoError(t, err)

			// The decoder calls the method once for the anchor.
			assert.Equal(t, 1, calls.count)
		})

		t.Run("a field of a layer binds in its layer", func(t *testing.T) {
			t.Parallel()

			base := niceyaml.NewSourceFromString("name: Fika\n", niceyaml.WithName("base.yaml"))
			user := niceyaml.NewSourceFromString("fika:\n  - item: Te\n    prise: 30\n", niceyaml.WithName("user.yaml"))
			warnings := niceyaml.NewWarnings()

			_, err := yamltest.Layers(t, base, user).Decode[menu](warnings.Context(t.Context()), warn)
			require.NoError(t, err)
			require.EqualError(t, warnings.Err(), `user.yaml:3:5: warning: $.fika[0].prise~: unknown field "prise"`)
		})
	})

	t.Run("a key with control characters", func(t *testing.T) {
		t.Parallel()

		// The decoder writes the name of an unknown field into its message
		// as the document spells it. A key with a line feed or an escape
		// sequence thus reaches the message, where it must not start a line
		// that reads as another error or write to a terminal.
		tcs := map[string]struct {
			input string
			want  string
		}{
			"a key that forges a line": {
				input: stringtest.LinesLF(
					"name: x",
					`"a\nother.yaml:9:9: $.secret: forged": 1`,
				),
				want: `f.yaml:2:1: $.'a\nother.yaml:9:9: $.secret: forged'~: ` +
					"unknown field \"a\u240aother.yaml:9:9: $.secret: forged\"",
			},
			"a key with an escape sequence": {
				input: stringtest.LinesLF("name: x", `"a\e[31mb": 1`),
				want:  `f.yaml:2:1: $.'a\u001b[31mb'~: ` + "unknown field \"a\u241b[31mb\"",
			},
			"two keys": {
				input: stringtest.LinesLF(
					"name: x",
					`"a\nb": 1`,
					`"c\td": 2`,
				),
				want: stringtest.JoinLF(
					"f.yaml: 2 unknown fields",
					`f.yaml:2:1: $.'a\nb'~: `+"unknown field \"a\u240ab\"",
					`f.yaml:3:1: $.'c\td'~: `+"unknown field \"c\u2409d\"",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

				_, err := source.Decode[strictConfig](
					t.Context(),
					niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
				)
				require.EqualError(t, err, tc.want)
				assert.NotContains(t, err.Error(), "\x1b")

				// The path reads back as the key the document holds.
				require.ErrorAs(t, err, new(*niceyaml.SourceError))

				for _, b := range yamltest.BoundIn(err) {
					path, ok := b.Path()
					if !ok {
						continue
					}

					parsed, err := paths.Parse(path.String())
					require.NoError(t, err)
					assert.Equal(t, path, parsed)
				}
			})
		}
	})
}

func TestUnknownFieldsMode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		mode niceyaml.UnknownFieldsMode
		want string
		// Whether the mode is one of the constants, which reads back from
		// its text.
		valid bool
	}{
		"ignore":           {mode: niceyaml.UnknownFieldsIgnore, want: "ignore", valid: true},
		"warn":             {mode: niceyaml.UnknownFieldsWarn, want: "warn", valid: true},
		"reject":           {mode: niceyaml.UnknownFieldsReject, want: "reject", valid: true},
		"past the last":    {mode: niceyaml.UnknownFieldsMode(3), want: "UnknownFieldsMode(3)"},
		"before the first": {mode: niceyaml.UnknownFieldsMode(-1), want: "UnknownFieldsMode(-1)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.mode.String())

			text, err := tc.mode.MarshalText()
			if !tc.valid {
				require.ErrorIs(t, err, niceyaml.ErrUnknownFieldsMode)
				require.EqualError(t, err, "not an unknown fields mode: "+tc.want)
				assert.Nil(t, text)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(text))

			var got niceyaml.UnknownFieldsMode

			require.NoError(t, got.UnmarshalText(text))
			assert.Equal(t, tc.mode, got)
		})
	}

	t.Run("text that does not name a mode", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]string{
			"another word":       "strict",
			"a name in capitals": "Warn",
			"empty text":         "",
		}

		for name, text := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				mode := niceyaml.UnknownFieldsWarn

				err := mode.UnmarshalText([]byte(text))
				require.ErrorIs(t, err, niceyaml.ErrUnknownFieldsMode)
				require.EqualError(
					t,
					err,
					fmt.Sprintf("not an unknown fields mode: %q, want ignore, warn, or reject", text),
				)
				assert.Equal(t, niceyaml.UnknownFieldsWarn, mode)
			})
		}
	})

	t.Run("a document field reads its text", func(t *testing.T) {
		t.Parallel()

		got, err := yamltest.FirstDocument(t, "unknown: warn\n").Decode[struct {
			Unknown niceyaml.UnknownFieldsMode `yaml:"unknown"`
		}](t.Context())
		require.NoError(t, err)
		assert.Equal(t, niceyaml.UnknownFieldsWarn, got.Unknown)
	})
}

func TestWithAllowedFieldPrefixes(t *testing.T) {
	t.Parallel()

	type config struct {
		Name string `yaml:"name"`
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	tcs := map[string]struct {
		input string
		err   string
		opts  []niceyaml.DecodeOption
	}{
		"allows a key under a prefix": {
			input: "name: a\nx-note: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFieldPrefixes("x-")},
		},
		"each option adds to the prefixes before it": {
			input: stringtest.LinesLF(
				"name: a",
				"x-note: b",
				"y-note: c",
				"z-note: d",
			),
			opts: []niceyaml.DecodeOption{
				strict,
				niceyaml.WithAllowedFieldPrefixes("x-"),
				niceyaml.WithAllowedFieldPrefixes("y-"),
			},
			err: `4:1: $.z-note~: unknown field "z-note"`,
		},
		"empty prefix allows every key": {
			input: "name: a\nnote: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFieldPrefixes("")},
		},
		"changes nothing in a decode that accepts unknown fields": {
			input: "name: a\nnote: b\n",
			opts:  []niceyaml.DecodeOption{niceyaml.WithAllowedFieldPrefixes("x-")},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yamltest.FirstDocument(t, tc.input).Decode[config](t.Context(), tc.opts...)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, config{Name: "a"}, got)
		})
	}
}

func TestWithAllowedFields(t *testing.T) {
	t.Parallel()

	type nested struct {
		A int `yaml:"a"`
	}

	type store struct {
		Base   nested   `yaml:"base"`
		Nested nested   `yaml:"nested"`
		Items  []nested `yaml:"items"`
		Bucket string   `yaml:"bucket"`
	}

	type typed struct {
		Type   string `yaml:"type"`
		Bucket string `yaml:"bucket"`
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)
	rootType := paths.Doc().Child("type")

	tcs := map[string]struct {
		input string
		at    paths.Path
		err   string
		opts  []niceyaml.DecodeOption
	}{
		"admits only the exact key": {
			input: stringtest.LinesLF(
				"type: s3",
				"bucket: b",
				"nested:",
				"  a: 1",
				"  type: oops",
				"  typeahead: 2",
			),
			opts: []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType)},
			err: stringtest.JoinLF(
				"2 unknown fields",
				`5:3: $.nested.type~: unknown field "type"`,
				`6:3: $.nested.typeahead~: unknown field "typeahead"`,
			),
		},
		"an @ path reads from the root of a document decode": {
			input: "type: s3\nbucket: b\n",
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Current().Child("type")),
			},
		},
		"a path to the key admits the key": {
			input: "type: s3\nbucket: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType.Key())},
		},
		"an @ path reads from the node of a scoped decode": {
			input: stringtest.LinesLF(
				"type: outer",
				"store:",
				"  type: s3",
				"  bucket: b",
			),
			at: paths.Doc().Child("store"),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Current().Child("type")),
			},
		},
		"a $ path reads from the root in a scoped decode": {
			input: stringtest.LinesLF(
				"store:",
				"  type: s3",
				"  bucket: b",
			),
			at: paths.Doc().Child("store"),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Doc().Child("store", "type")),
			},
		},
		"a path outside the decoded node admits nothing": {
			input: stringtest.LinesLF(
				"type: outer",
				"store:",
				"  type: s3",
				"  bucket: b",
			),
			at:   paths.Doc().Child("store"),
			opts: []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType)},
			err:  `3:3: $.store.type~: unknown field "type"`,
		},
		"a wildcard admits every key it selects": {
			input: stringtest.LinesLF(
				"bucket: b",
				"items:",
				"  - a: 1",
				"    type: x",
				"  - a: 2",
				"    type: y",
				"  - a: 3",
				"    kind: z",
			),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Doc().Child("items").IndexAll().Child("type")),
			},
			err: `8:5: $.items[2].kind~: unknown field "kind"`,
		},
		// The decode admits a key by the key in the document. A key that
		// the path reaches through an alias or a merge key is admitted at
		// its anchor, so the anchor admits it too.
		"admits a key that an alias brings in at its anchor": {
			input: stringtest.LinesLF(
				"bucket: b",
				"base: &b",
				"  a: 0",
				"  type: x",
				"nested: *b",
			),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Doc().Child("nested", "type")),
			},
		},
		"admits a key that a merge key brings in at its anchor": {
			input: stringtest.LinesLF(
				"bucket: b",
				"base: &b",
				"  a: 0",
				"  type: x",
				"nested:",
				"  <<: *b",
				"  a: 1",
			),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Doc().Child("nested", "type")),
			},
		},
		"a key of its own hides the key that a merge key brings in": {
			input: stringtest.LinesLF(
				"bucket: b",
				"base: &b",
				"  a: 0",
				"  type: x",
				"nested:",
				"  <<: *b",
				"  type: y",
			),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(paths.Doc().Child("nested", "type")),
			},
			err: `4:3: $.base.type~: unknown field "type"`,
		},
		// The decode admits the key of its own at the mapping and each
		// other key at the anchor that the merge key reads.
		"a merge key before a key of its own": {
			input: stringtest.LinesLF(
				"bucket: b",
				"base: &b",
				"  a: 0",
				"  type: x",
				"  kind: k",
				"nested:",
				"  <<: *b",
				"  kind: mine",
			),
			opts: []niceyaml.DecodeOption{
				strict, niceyaml.WithAllowedFields(
					paths.Doc().Child("nested", "kind"),
					paths.Doc().Child("nested", "type"),
					paths.Doc().Child("base", "kind"),
				),
			},
		},
		"each option adds to the keys before it": {
			input: "type: s3\nkind: k\nbucket: b\nnote: n\n",
			opts: []niceyaml.DecodeOption{
				strict,
				niceyaml.WithAllowedFields(rootType),
				niceyaml.WithAllowedFields(paths.Doc().Child("kind")),
			},
			err: `4:1: $.note~: unknown field "note"`,
		},
		"changes nothing in a decode that accepts unknown fields": {
			input: "type: s3\nbucket: b\nnote: n\n",
			opts:  []niceyaml.DecodeOption{niceyaml.WithAllowedFields(rootType)},
		},
		"admits a key with a tag": {
			input: "!!str type: s3\nbucket: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType)},
		},
		"admits a key with an anchor": {
			input: "&k type: s3\nbucket: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType)},
		},
		"admits an explicit key": {
			input: "? type\n: s3\nbucket: b\n",
			opts:  []niceyaml.DecodeOption{strict, niceyaml.WithAllowedFields(rootType)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.at)

			got, err := doc.Decode[store](t.Context(), tc.opts...)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, "b", got.Bucket)
		})
	}

	t.Run("a key with a field decodes into it", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "type: s3\nbucket: b\n")

		got, err := doc.Decode[typed](t.Context(), strict, niceyaml.WithAllowedFields(rootType))
		require.NoError(t, err)
		assert.Equal(t, typed{Type: "s3", Bucket: "b"}, got)
	})

	// An anchor whose type declares the key fills the field. The alias or
	// the merge key that reads the anchor for a type without the field
	// accepts the key, because the decode admits it where the document
	// writes it.
	type mix struct {
		Base   typed  `yaml:"base"`
		Nested nested `yaml:"nested"`
	}

	baseType := paths.Doc().Child("base", "type")
	nestedType := paths.Doc().Child("nested", "type")

	anchors := map[string]struct {
		input string
		keys  []paths.Path
	}{
		"an alias reads the key of an anchor with the field": {
			input: "base: &b\n  type: x\nnested: *b\n",
			keys:  []paths.Path{nestedType},
		},
		"a merge key reads the key of an anchor with the field": {
			input: "base: &b\n  type: x\nnested:\n  <<: *b\n",
			keys:  []paths.Path{nestedType},
		},
		"the path of the anchor before the path of the alias": {
			input: "base: &b\n  type: x\nnested: *b\n",
			keys:  []paths.Path{baseType, nestedType},
		},
		"the path of the alias before the path of the anchor": {
			input: "base: &b\n  type: x\nnested: *b\n",
			keys:  []paths.Path{nestedType, baseType},
		},
		"a wildcard selects the anchor and the alias": {
			input: "base: &b\n  type: x\nnested: *b\n",
			keys:  []paths.Path{paths.Doc().ChildAll().Child("type")},
		},
	}

	for name, tc := range anchors {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)
			allowed := niceyaml.WithAllowedFields(tc.keys...)

			got, err := doc.Decode[mix](t.Context(), strict, allowed)
			require.NoError(t, err)
			assert.Equal(t, "x", got.Base.Type)

			w := niceyaml.NewWarnings()
			got, err = doc.Decode[mix](w.Context(t.Context()),
				niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn), allowed)
			require.NoError(t, err)
			assert.Equal(t, "x", got.Base.Type)
			require.NoError(t, w.Err())
		})
	}

	// An interface or a map holds each key that it reads, so it holds the
	// key of the anchor. The alias that nested reads accepts the key.
	keepers := map[string]struct {
		decode func(context.Context, *niceyaml.Node, ...niceyaml.DecodeOption) (any, error)
	}{
		"an interface reads the key of an anchor": {
			decode: decodeBase[any],
		},
		"a map reads the key of an anchor": {
			decode: decodeBase[map[string]any],
		},
	}

	for name, tc := range keepers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "base: &b\n  type: x\nnested: *b\n")
			allowed := niceyaml.WithAllowedFields(nestedType)

			got, err := tc.decode(t.Context(), doc, strict, allowed)
			require.NoError(t, err)
			assert.EqualValues(t, map[string]any{"type": "x"}, got)

			w := niceyaml.NewWarnings()
			got, err = tc.decode(w.Context(t.Context()), doc,
				niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn), allowed)
			require.NoError(t, err)
			assert.EqualValues(t, map[string]any{"type": "x"}, got)
			require.NoError(t, w.Err())
		})
	}

	// A scoped decode reads an anchor outside its node through an alias or
	// a merge key below the node. It admits the key there as a decode of
	// the whole document does.
	type wrap struct {
		Inner  nested `yaml:"inner"`
		Merged nested `yaml:"merged"`
	}

	outside := stringtest.LinesLF(
		"base: &b",
		"  a: 0",
		"  type: x",
		"wrap:",
		"  inner: *b",
		"  merged:",
		"    <<: *b",
		"    a: 2",
	)

	scoped := map[string]struct {
		at   paths.Path
		keys []paths.Path
		want any
	}{
		"an alias below the node reads an anchor outside it": {
			at:   paths.Doc().Child("wrap"),
			keys: []paths.Path{paths.Current().Child("inner", "type")},
			want: wrap{Merged: nested{A: 2}},
		},
		"a merge key below the node reads an anchor outside it": {
			at:   paths.Doc().Child("wrap"),
			keys: []paths.Path{paths.Current().Child("merged", "type")},
			want: wrap{Merged: nested{A: 2}},
		},
		"a merge key of the node reads an anchor outside it": {
			at:   paths.Doc().Child("wrap", "merged"),
			keys: []paths.Path{paths.Current().Child("type")},
			want: nested{A: 2},
		},
	}

	for name, tc := range scoped {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, outside), tc.at)
			allowed := niceyaml.WithAllowedFields(tc.keys...)

			decode := func(ctx context.Context, opts ...niceyaml.DecodeOption) (any, error) {
				if _, ok := tc.want.(nested); ok {
					return doc.Decode[nested](ctx, opts...)
				}

				return doc.Decode[wrap](ctx, opts...)
			}

			got, err := decode(t.Context(), strict, allowed)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			w := niceyaml.NewWarnings()
			got, err = decode(w.Context(t.Context()),
				niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn), allowed)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			require.NoError(t, w.Err())
		})
	}

	// A merge key before a key of its own reads the anchor outside the
	// node, and the decode admits the keys there.
	t.Run("a merge key before a key of its own reads an anchor outside the node", func(t *testing.T) {
		t.Parallel()

		input := stringtest.LinesLF(
			"base: &b",
			"  a: 0",
			"  type: x",
			"  kind: k",
			"wrap:",
			"  merged:",
			"    <<: *b",
			"    kind: mine",
		)

		doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, input), paths.Doc().Child("wrap", "merged"))
		allowed := niceyaml.WithAllowedFields(paths.Current().Child("type"), paths.Current().Child("kind"))

		got, err := doc.Decode[nested](t.Context(), strict, allowed)
		require.NoError(t, err)
		assert.Equal(t, nested{}, got)
	})

	// The decoder reads each alias through its anchor cache, as it does
	// without the option. Each alias thus shares the slices that the
	// decoder made for its anchor.
	type list struct {
		A []int `yaml:"a"`
	}

	type lists struct {
		Base  list   `yaml:"base"`
		Items []list `yaml:"items"`
	}

	shared := map[string]struct {
		key paths.Path
	}{
		"an alias shares the value of an anchor that holds the key": {
			key: paths.Doc().Child("base", "type"),
		},
		"an alias that the path reaches shares the value of its anchor": {
			key: paths.Doc().Child("items").IndexAll().Child("type"),
		},
	}

	for name, tc := range shared {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "base: &b\n  type: x\n  a: [1, 2]\nitems: [*b, *b]\n")

			got, err := doc.Decode[lists](t.Context(), strict, niceyaml.WithAllowedFields(tc.key))
			require.NoError(t, err)
			require.Len(t, got.Items, 2)
			assert.Equal(t, []int{1, 2}, got.Base.A)
			assert.Same(t, &got.Base.A[0], &got.Items[0].A[0])
			assert.Same(t, &got.Base.A[0], &got.Items[1].A[0])
		})
	}

	// The decoder reads each anchor once, so the cost of the decode follows
	// the written size of the document. The value of top expands to 9^8
	// mappings.
	t.Run("nested aliases decode at their written size", func(t *testing.T) {
		t.Parallel()

		type level0 []nested

		type levels struct {
			Base nested               `yaml:"base"`
			L0   level0               `yaml:"l0"`
			L1   []level0             `yaml:"l1"`
			L2   [][]level0           `yaml:"l2"`
			L3   [][][]level0         `yaml:"l3"`
			L4   [][][][]level0       `yaml:"l4"`
			L5   [][][][][]level0     `yaml:"l5"`
			L6   [][][][][][]level0   `yaml:"l6"`
			Top  [][][][][][][]level0 `yaml:"top"`
		}

		var b strings.Builder

		b.WriteString("base: &a {a: 1, type: t}\n")

		prev := "a"
		for _, name := range []string{"l0", "l1", "l2", "l3", "l4", "l5", "l6", "top"} {
			fmt.Fprintf(&b, "%s: &%s [%s]\n", name, name,
				strings.Join(slices.Repeat([]string{"*" + prev}, 9), ", "))

			prev = name
		}

		src := niceyaml.NewSourceFromString(b.String(), niceyaml.WithAliasLimit(false))
		doc := yamltest.Document(t, src)

		got, err := doc.Decode[levels](t.Context(), strict,
			niceyaml.WithAllowedFields(paths.Doc().Child("base", "type")))
		require.NoError(t, err)
		assert.Equal(t, nested{A: 1}, got.Top[8][8][8][8][8][8][8][8])
	})

	// The decode admits a key of an anchor outside the node that the node
	// reads only through another anchor.
	t.Run("a scoped decode reads nested anchors outside its node", func(t *testing.T) {
		t.Parallel()

		type pair struct {
			One []nested `yaml:"one"`
			Two []nested `yaml:"two"`
		}

		doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, stringtest.LinesLF(
			"base: &b {a: 1, type: x}",
			"list: &l [*b, *b]",
			"wrap:",
			"  one: *l",
			"  two: *l",
		)), paths.Doc().Child("wrap"))

		allowed := niceyaml.WithAllowedFields(paths.Current().Child("one").IndexAll().Child("type"))
		want := pair{One: []nested{{A: 1}, {A: 1}}, Two: []nested{{A: 1}, {A: 1}}}

		got, err := doc.Decode[pair](t.Context(), strict, allowed)
		require.NoError(t, err)
		assert.Equal(t, want, got)

		_, err = doc.Decode[pair](t.Context(), strict)
		require.ErrorIs(t, err, niceyaml.ErrUnknownField)
	})

	t.Run("a value that decodes itself reads the key", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Base rawString `yaml:"base"`
		}

		doc := yamltest.FirstDocument(t, "base:\n  a: 1\n  type: x\n")

		got, err := doc.Decode[config](t.Context(), strict,
			niceyaml.WithAllowedFields(paths.Doc().Child("base", "type")))
		require.NoError(t, err)
		assert.Contains(t, string(got.Base), "a: 1")
		assert.Contains(t, string(got.Base), "type: x")
	})

	// The decode function of a CustomUnmarshaler does not admit the key,
	// so it rejects the key for a value without a field for it.
	t.Run("the decode function of a custom unmarshaler rejects the key", func(t *testing.T) {
		t.Parallel()

		type base struct {
			A int `yaml:"a"`
		}

		type config struct {
			Base base `yaml:"base"`
		}

		custom := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(_ context.Context, b *base, decode func(any) error) error {
				var f struct {
					A int `yaml:"a"`
				}

				err := decode(&f)
				b.A = f.A

				return err
			},
		))

		doc := yamltest.FirstDocument(t, "base:\n  a: 1\n  type: x\n")
		allowed := niceyaml.WithAllowedFields(paths.Doc().Child("base", "type"))

		_, err := doc.Decode[config](t.Context(), strict, allowed, custom)
		require.ErrorIs(t, err, niceyaml.ErrUnknownField)

		got, err := doc.Decode[config](t.Context(), strict, allowed)
		require.NoError(t, err)
		assert.Equal(t, 1, got.Base.A)
	})

	// The decode cannot tell which keys a merge key from a reference
	// document hides, so it reads each entry before that merge key.
	t.Run("an entry before a merge key from a reference document", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Nested typed `yaml:"nested"`
		}

		refs := niceyaml.NewSourceFromString("defaults: &d {bucket: b}\n")
		src := niceyaml.NewSourceFromString("nested:\n  type: x\n  <<: *d\n", niceyaml.WithReferences(refs))
		doc := yamltest.Document(t, src)

		got, err := doc.Decode[config](t.Context(), strict, niceyaml.WithAllowedFields(nestedType))
		require.NoError(t, err)
		assert.Equal(t, typed{Type: "x", Bucket: "b"}, got.Nested)
	})

	// The decode admits a key of the document. A key of a reference
	// document at the line and the column of an admitted key stays
	// unknown.
	t.Run("a key of a reference document at the place of an admitted key", func(t *testing.T) {
		t.Parallel()

		type bucket struct {
			Bucket string `yaml:"bucket"`
		}

		type config struct {
			Ref    bucket `yaml:"ref"`
			Nested nested `yaml:"nested"`
		}

		refs := niceyaml.NewSourceFromString("r: &r\n  type: y\n  bucket: b\n")
		src := niceyaml.NewSourceFromString("nested:\n  type: x\n  a: 1\nref: *r\n", niceyaml.WithReferences(refs))
		doc := yamltest.Document(t, src)
		allowed := niceyaml.WithAllowedFields(nestedType)

		_, err := doc.Decode[config](t.Context(), strict, allowed)
		require.EqualError(t, err, `4:6: $.ref.type~: unknown field "type"`)

		w := niceyaml.NewWarnings()
		got, err := doc.Decode[config](w.Context(t.Context()),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn), allowed)
		require.NoError(t, err)
		assert.Equal(t, config{Ref: bucket{Bucket: "b"}, Nested: nested{A: 1}}, got)
		require.EqualError(t, w.Err(), `4:6: warning: $.ref.type~: unknown field "type"`)
	})

	// A map that a struct holds inline takes every key of the mapping, even
	// one that another field reads. It thus holds an admitted key under
	// every mode, as it does when the decode admits nothing. An inline
	// field of another type that is not a struct, such as an interface,
	// takes every key too.
	t.Run("an inline map holds an admitted key", func(t *testing.T) {
		t.Parallel()

		type loose struct {
			Extra  map[string]any `yaml:",inline"`
			Bucket string         `yaml:"bucket"`
		}

		type deep struct {
			Loose *loose `yaml:",inline"`
		}

		type typedExtra struct {
			Extra  map[string]string `yaml:",inline"`
			Bucket string            `yaml:"bucket"`
		}

		type anyExtra struct {
			Extra  any    `yaml:",inline"`
			Bucket string `yaml:"bucket"`
		}

		input := "type: s3\nbucket: b\nnote: n\n"
		want := map[string]any{"type": "s3", "bucket": "b", "note": "n"}

		// Each read returns the inline map and the bucket field.
		type read func(ctx context.Context, doc *niceyaml.Node, opts ...niceyaml.DecodeOption) (any, string, error)

		reads := map[string]read{
			"directly": func(ctx context.Context, doc *niceyaml.Node, opts ...niceyaml.DecodeOption) (any, string, error) {
				got, err := doc.Decode[loose](ctx, opts...)

				return got.Extra, got.Bucket, err
			},
			"through an inline struct": func(
				ctx context.Context, doc *niceyaml.Node, opts ...niceyaml.DecodeOption,
			) (any, string, error) {
				got, err := doc.Decode[deep](ctx, opts...)
				if got.Loose == nil {
					return nil, "", err
				}

				return got.Loose.Extra, got.Loose.Bucket, err
			},
			"with typed values": func(ctx context.Context, doc *niceyaml.Node, opts ...niceyaml.DecodeOption) (any, string, error) {
				got, err := doc.Decode[typedExtra](ctx, opts...)

				extra := map[string]any{}
				for k, v := range got.Extra {
					extra[k] = v
				}

				return extra, got.Bucket, err
			},
			"into an interface": func(ctx context.Context, doc *niceyaml.Node, opts ...niceyaml.DecodeOption) (any, string, error) {
				got, err := doc.Decode[anyExtra](ctx, opts...)

				return got.Extra, got.Bucket, err
			},
		}

		modes := []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsReject,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsIgnore,
		}

		for name, read := range reads {
			for _, mode := range modes {
				t.Run(name+", "+mode.String(), func(t *testing.T) {
					t.Parallel()

					doc := yamltest.FirstDocument(t, input)
					warnings := niceyaml.NewWarnings()

					got, bucket, err := read(warnings.Context(t.Context()), doc,
						niceyaml.WithUnknownFields(mode), niceyaml.WithAllowedFields(rootType))
					require.NoError(t, err)
					require.NoError(t, warnings.Err())
					assert.Equal(t, want, got)
					assert.Equal(t, "b", bucket)
				})
			}
		}
	})

	// A `<<` merge key brings the admitted key of an anchor into the
	// mapping, and the inline map takes it there. The map also holds the
	// anchored mapping under base, with the key in it.
	t.Run("an inline map holds an admitted key that a merge key brings in", func(t *testing.T) {
		t.Parallel()

		type loose struct {
			Extra  map[string]any `yaml:",inline"`
			Bucket string         `yaml:"bucket"`
		}

		modes := []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsReject,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsIgnore,
		}

		want := map[string]any{"base": map[string]any{"type": "s3"}, "type": "s3", "bucket": "x"}

		for _, mode := range modes {
			t.Run(mode.String(), func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, "base: &b\n  type: s3\n<<: *b\nbucket: x\n")
				warnings := niceyaml.NewWarnings()

				got, err := doc.Decode[loose](warnings.Context(t.Context()),
					niceyaml.WithUnknownFields(mode), niceyaml.WithAllowedFields(paths.Doc().Child("base", "type")))
				require.NoError(t, err)
				require.NoError(t, warnings.Err())
				assert.Equal(t, want, got.Extra)
				assert.Equal(t, "x", got.Bucket)
			})
		}
	})

	// A struct that holds a map inline takes the admitted key of an anchor
	// that it reads. A struct without a field for the key that reads the
	// same anchor through an alias accepts the key.
	t.Run("an inline map and a strict struct share an anchor", func(t *testing.T) {
		t.Parallel()

		type loose struct {
			Extra  map[string]any `yaml:",inline"`
			Bucket string         `yaml:"bucket"`
		}

		type shared struct {
			A loose `yaml:"a"`
			B struct {
				Bucket string `yaml:"bucket"`
			} `yaml:"b"`
		}

		doc := yamltest.FirstDocument(t, "a: &x\n  type: s3\n  bucket: b\nb: *x\n")
		allowed := niceyaml.WithAllowedFields(paths.Doc().Child("a", "type"))
		want := map[string]any{"type": "s3", "bucket": "b"}

		got, err := doc.Decode[shared](t.Context(), strict, allowed)
		require.NoError(t, err)
		assert.Equal(t, want, got.A.Extra)
		assert.Equal(t, "b", got.B.Bucket)

		w := niceyaml.NewWarnings()
		got, err = doc.Decode[shared](w.Context(t.Context()),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn), allowed)
		require.NoError(t, err)
		assert.Equal(t, want, got.A.Extra)
		assert.Equal(t, "b", got.B.Bucket)
		require.NoError(t, w.Err())

		got, err = doc.Decode[shared](t.Context(),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore), allowed)
		require.NoError(t, err)
		assert.Equal(t, want, got.A.Extra)
		assert.Equal(t, "b", got.B.Bucket)
	})

	// The inline map takes the admitted key under every mode, so a map
	// whose value type cannot hold the value of the key fails the decode.
	t.Run("an inline map whose values cannot hold an admitted key", func(t *testing.T) {
		t.Parallel()

		type counts struct {
			Extra map[string]int `yaml:",inline"`
		}

		modes := []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsReject,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsIgnore,
		}

		for _, mode := range modes {
			t.Run(mode.String(), func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, "a: 1\ntype: s3\n")
				warnings := niceyaml.NewWarnings()

				_, err := doc.Decode[counts](warnings.Context(t.Context()),
					niceyaml.WithUnknownFields(mode), niceyaml.WithAllowedFields(rootType))
				require.EqualError(t, err, "2:7: $.type: expected integer, got string")
			})
		}
	})
}

// anchorReader reads an anchored mapping at base as a B. It reads the
// same mapping at nested through an alias, as a struct without a type
// field.
type anchorReader[B any] struct {
	Base   B `yaml:"base"`
	Nested struct {
		A int `yaml:"a"`
	} `yaml:"nested"`
}

// decodeBase decodes n into an [anchorReader] of B with opts, and returns
// the value at base.
func decodeBase[B any](ctx context.Context, n *niceyaml.Node, opts ...niceyaml.DecodeOption) (any, error) {
	got, err := n.Decode[anchorReader[B]](ctx, opts...)

	return got.Base, err
}

// rawString is a string that decodes itself from the text go-yaml hands
// it.
type rawString string

func (r *rawString) UnmarshalYAML(data []byte) error {
	*r = rawString(data)

	return nil
}

// plainLevel has no method of its own. A function from
// niceyaml.CustomUnmarshaler decodes it from the name of a level.
type plainLevel int

// The levels a document names.
const (
	levelLow plainLevel = iota + 1
	levelHigh
)

// decodeLevel decodes a [plainLevel] from its name.
func decodeLevel(_ context.Context, l *plainLevel, decode func(any) error) error {
	var name string

	err := decode(&name)
	if err != nil {
		return err
	}

	switch name {
	case "low":
		*l = levelLow
	case "high":
		*l = levelHigh
	default:
		return fmt.Errorf("%w %q", errUnknownLevel, name)
	}

	return nil
}

// decodeCIDR decodes a [net.IPNet] from a string in CIDR notation, as
// the example of niceyaml.CustomUnmarshaler does.
func decodeCIDR(_ context.Context, n *net.IPNet, decode func(any) error) error {
	var s string

	err := decode(&s)
	if err != nil {
		return err
	}

	_, parsed, err := net.ParseCIDR(s)
	if err != nil {
		return err //nolint:wrapcheck // The test inspects the error as it is.
	}

	*n = *parsed

	return nil
}

// plainSpan has no method of its own. A function from
// niceyaml.CustomUnmarshaler decodes it, as decodeSpan does.
type plainSpan struct {
	From  int        `yaml:"from"`
	To    int        `yaml:"to"`
	Level plainLevel `yaml:"level"`
}

// decodeSpan decodes a [plainSpan] by its fields and reports a to below
// its from at the path of the to, which reads from the span.
func decodeSpan(_ context.Context, s *plainSpan, decode func(any) error) error {
	type fields plainSpan

	err := decode((*fields)(s))
	if err != nil {
		return err
	}

	if s.To < s.From {
		return yamltest.ErrorAt("to is below from", "to")
	}

	return nil
}

// levelHolder decodes itself through a second type with the same fields
// and puts text of its own in front of the error of its level.
type levelHolder struct {
	Level plainLevel `yaml:"level"`
}

func (h *levelHolder) UnmarshalYAML(unmarshal func(any) error) error {
	type plain levelHolder

	err := unmarshal((*plain)(h))
	if err != nil {
		return fmt.Errorf("holder: %w", err)
	}

	return nil
}

// methodLevel decodes itself from text, and reports an error whenever
// the decoder calls its method.
type methodLevel int

func (*methodLevel) UnmarshalText([]byte) error {
	return errors.New("the decoder called the method")
}

func TestCustomUnmarshaler(t *testing.T) {
	t.Parallel()

	levels := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeLevel))

	t.Run("decodes every value of the type", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Pointer *plainLevel           `yaml:"pointer"`
			ByName  map[string]plainLevel `yaml:"by_name"`
			ByLevel map[plainLevel]string `yaml:"by_level"`
			List    []plainLevel          `yaml:"list"`
			Level   plainLevel            `yaml:"level"`
		}

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			level: high
			pointer: low
			list: [low, high]
			by_name: {a: high}
			by_level: {low: a}
		`))

		got, err := doc.Decode[config](t.Context(), levels)
		require.NoError(t, err)

		low := levelLow

		assert.Equal(t, config{
			Level:   levelHigh,
			Pointer: &low,
			List:    []plainLevel{levelLow, levelHigh},
			ByName:  map[string]plainLevel{"a": levelHigh},
			ByLevel: map[plainLevel]string{levelLow: "a"},
		}, got)
	})

	// The decode reads a type that only yaml.RegisterCustomUnmarshaler
	// gives a function by its fields, and the option decodes it.
	t.Run("leaves out the functions that go-yaml registers", func(t *testing.T) {
		t.Parallel()

		type registered struct {
			Name string `yaml:"name"`
		}

		yaml.RegisterCustomUnmarshaler(func(*registered, []byte) error { return errUnmarshal })

		doc := yamltest.FirstDocument(t, "name: api\n")

		got, err := doc.Decode[registered](t.Context())
		require.NoError(t, err)
		assert.Equal(t, registered{Name: "api"}, got)

		got, err = doc.Decode[registered](t.Context(), niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(_ context.Context, r *registered, _ func(any) error) error {
				r.Name = "option"

				return nil
			},
		)))
		require.NoError(t, err)
		assert.Equal(t, registered{Name: "option"}, got)
	})

	t.Run("hands the function the context and a decode of the value", func(t *testing.T) {
		t.Parallel()

		type ctxKey struct{}

		var got []string

		record := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(ctx context.Context, _ *plainLevel, decode func(any) error) error {
				var name string

				err := decode(&name)
				if err != nil {
					return err
				}

				got = append(got, fmt.Sprintf("%v|%s", ctx.Value(ctxKey{}), name))

				return nil
			},
		))

		// The decode reads an alias as the content of its anchor, and a
		// scalar without its quotes and the comment on its line.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &a low",
			"levels:",
			"  - *a",
			`  - "high" # top`,
		))

		_, err := doc.Decode[struct {
			Levels []plainLevel `yaml:"levels"`
		}](context.WithValue(t.Context(), ctxKey{}, "decode"), record)
		require.NoError(t, err)
		assert.Equal(t, []string{"decode|low", "decode|high"}, got)
	})

	t.Run("the decode reads a scalar however the document writes it", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
		}{
			"plain":          {input: "office: 10.0.0.0/8\n"},
			"double quoted":  {input: stringtest.LinesLF(`office: "10.0.0.0/8"`)},
			"single quoted":  {input: "office: '10.0.0.0/8'\n"},
			"with a comment": {input: "office: 10.0.0.0/8 # the office\n"},
			"block":          {input: stringtest.LinesLF("office: |-", "  10.0.0.0/8")},
			"folded":         {input: stringtest.LinesLF("office: >-", "  10.0.0.0/8")},
			"tagged":         {input: "office: !!str 10.0.0.0/8\n"},
			"anchored":       {input: "office: &net 10.0.0.0/8\n"},
			"alias":          {input: "net: &net 10.0.0.0/8\noffice: *net\n"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := yamltest.FirstDocument(t, tc.input).Decode[map[string]net.IPNet](
					t.Context(), niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeCIDR)),
				)
				require.NoError(t, err)
				assert.Equal(t, "10.0.0.0/8", new(got["office"]).String())
			})
		}
	})

	t.Run("the decode reads the text of the value into a raw message", func(t *testing.T) {
		t.Parallel()

		var got []string

		record := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(_ context.Context, _ *plainLevel, decode func(any) error) error {
				var text yaml.RawMessage

				err := decode(&text)
				if err != nil {
					return err
				}

				got = append(got, string(text))

				return nil
			},
		))

		// The text spells an alias as the content of its anchor, and keeps
		// the quotes and the comment of a scalar.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &a low",
			"levels:",
			"  - *a",
			`  - "high" # top`,
			"  - {a: 1}",
		))

		_, err := doc.Decode[struct {
			Levels []plainLevel `yaml:"levels"`
		}](t.Context(), record)
		require.NoError(t, err)
		assert.Equal(t, []string{"low\n", `"high" # top` + "\n", "{a: 1}\n"}, got)
	})

	// The decode callback returns the rejection of a decode, and the
	// decode that called the function binds it in the document.
	t.Run("the error of the function binds in the document", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Base    any                   `yaml:"base"`
			ByName  map[string]net.IPNet  `yaml:"by_name"`
			ByLevel map[plainLevel]string `yaml:"by_level"`
			Nets    []net.IPNet           `yaml:"nets"`
			Spans   []plainSpan           `yaml:"spans"`
			Count   int                   `yaml:"count"`
			Level   plainLevel            `yaml:"level"`
		}

		decoders := niceyaml.DecodeOptions(
			niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeCIDR)),
			niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeSpan)),
			levels,
		)

		tcs := map[string]struct {
			// An error the result matches beside niceyaml.ErrDecode, for a
			// case that names one.
			is    error
			input string
			want  string
			opts  []niceyaml.DecodeOption
		}{
			// The first line names no field of config. It puts the level on
			// line 2.
			"field the function rejects": {
				input: stringtest.LinesLF("name: api", "level: mid"),
				is:    errUnknownLevel,
				want:  `2:8: $.level: unknown level "mid"`,
			},
			"sequence where the function decodes a string": {
				input: stringtest.LinesLF(
					"nets:",
					"  - 10.0.0.0/8",
					"  - [1, 2]",
				),
				want: "3:3: $.nets[1]: expected string, got sequence",
			},
			"mapping where the function decodes a string": {
				input: stringtest.LinesLF(
					"nets:",
					"  - 10.0.0.0/8",
					"  - {a: 1}",
				),
				want: "3:3: $.nets[1]: expected string, got mapping",
			},
			"string the function rejects": {
				input: stringtest.LinesLF(
					"nets:",
					"  - 10.0.0.0/8",
					"  - 10.0.0.0/33",
				),
				want: "3:5: $.nets[1]: invalid CIDR address: 10.0.0.0/33",
			},
			"map value": {
				input: stringtest.LinesLF(
					"by_name:",
					"  a: 10.0.0.0/8",
					"  b: [1]",
				),
				want: "3:3: $.by_name.b: expected string, got sequence",
			},
			"map key": {
				input: stringtest.LinesLF(
					"by_level:",
					"  low: a",
					"  mid: b",
				),
				is:   errUnknownLevel,
				want: `3:3: $.by_level.mid~: unknown level "mid"`,
			},
			"field of the value": {
				input: stringtest.LinesLF(
					"spans:",
					"  - {from: 1, to: 5}",
					"  - from: nine",
					"    to: 3",
				),
				want: "3:11: $.spans[1].from: expected integer, got string",
			},
			// The decode of a value reports every problem of that value.
			"two fields of the value": {
				input: stringtest.LinesLF(
					"spans:",
					"  - from: nine",
					"    to: [3]",
				),
				want: stringtest.JoinLF(
					"2 problems",
					"2:11: $.spans[0].from: expected integer, got string",
					"3:5: $.spans[0].to: expected integer, got sequence",
				),
			},
			// The path the function writes reads from its value.
			"path the function writes": {
				input: stringtest.LinesLF(
					"spans:",
					"  - {from: 1, to: 5}",
					"  - from: 9",
					"    to: 3",
				),
				want: "4:9: $.spans[1].to: to is below from",
			},
			// A path goes through an alias to the line that holds the
			// value.
			"path in a value an alias holds": {
				input: stringtest.LinesLF(
					"base: &base {from: 9, to: 3}",
					"spans:",
					"  - *base",
				),
				want: "1:27: $.spans[0].to: to is below from",
			},
			"field of a value an alias holds": {
				input: stringtest.LinesLF(
					"base: &base {from: nine}",
					"spans:",
					"  - *base",
				),
				want: "1:20: $.spans[0].from: expected integer, got string",
			},
			// The text of the value writes out what a merge key brings in,
			// so the path names the field through the merge, as it names a
			// field of a value that an alias holds.
			"field a merge key brings in": {
				input: stringtest.LinesLF(
					"base: &base {from: nine}",
					"spans:",
					"  - <<: *base",
					"    to: 3",
				),
				want: "1:20: $.spans[0].from: expected integer, got string",
			},
			"field that holds an alias": {
				input: stringtest.LinesLF(
					"base: &base [1]",
					"spans:",
					"  - from: *base",
					"    to: 3",
				),
				want: "3:11: $.spans[0].from: expected integer, got sequence",
			},
			// The decode of a value takes the options of the decode that
			// called the function, so another function decodes the level.
			"value another function decodes below the value": {
				input: stringtest.LinesLF("spans:", "  - {from: 1, to: 2, level: mid}"),
				is:    errUnknownLevel,
				want:  `2:29: $.spans[0].level: unknown level "mid"`,
			},
			"unknown field of the value": {
				input: stringtest.LinesLF(
					"spans:",
					"  - from: 1",
					"    until: 2",
				),
				opts: []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)},
				want: `3:5: $.spans[0].until~: unknown field "until"`,
			},
			// The decoder goes on past the first value a function rejects,
			// so one decode reports each network.
			"second value a function rejects": {
				input: stringtest.LinesLF(
					"nets:",
					"  - 10.0.0.0/33",
					"  - [1, 2]",
				),
				want: stringtest.JoinLF(
					"2 problems",
					"2:5: $.nets[0]: invalid CIDR address: 10.0.0.0/33",
					"3:3: $.nets[1]: expected string, got sequence",
				),
			},
			"second value a function rejects beside another problem": {
				input: stringtest.LinesLF(
					"count: x",
					"nets:",
					"  - [1, 2]",
					"  - {a: 1}",
				),
				want: stringtest.JoinLF(
					"3 problems",
					"1:8: $.count: expected integer, got string",
					"3:3: $.nets[0]: expected string, got sequence",
					"4:3: $.nets[1]: expected string, got mapping",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[config](
					t.Context(), append([]niceyaml.DecodeOption{decoders}, tc.opts...)...,
				)
				requireRejected(t, err, tc.want)

				if tc.is != nil {
					require.ErrorIs(t, err, tc.is)
				}
			})
		}
	})

	// The function returns the TypeError of its own parse unwrapped. The
	// decode keeps the field that the error names and binds the error at
	// the value of the function.
	t.Run("go-yaml error of the function binds at the value", func(t *testing.T) {
		t.Parallel()

		type inner struct{ N int }

		reparse := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(_ context.Context, _ *inner, _ func(any) error) error {
				var raw struct {
					N int `yaml:"n"`
				}

				err := yaml.Unmarshal([]byte("n: abc\n"), &raw)

				return err //nolint:wrapcheck // The test needs the go-yaml error as it is.
			},
		))

		doc := yamltest.FirstDocument(t, "z:\n  n: abc\n")

		_, err := doc.Decode[struct {
			Z inner `yaml:"z"`
		}](t.Context(), reparse)
		require.EqualError(t, err, "1:1: $.z: cannot unmarshal string into Go struct field .N of type int")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	// An unmarshaler below the value writes its paths from its own value,
	// and the decode of the value puts them under the path that value has
	// below the value of the function.
	t.Run("the error of an unmarshaler below the value binds in the document", func(t *testing.T) {
		t.Parallel()

		type box struct {
			Item   reporting            `yaml:"item"`
			Placed positioned           `yaml:"placed"`
			Broken panickingUnmarshaler `yaml:"broken"`
		}

		boxes := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, b *box, decode func(any) error) error {
				type fields box

				return decode((*fields)(b))
			}),
		)

		// The item of the one box holds a to below its from.
		reversed := stringtest.LinesLF("boxes:", "  - item: {from: 9, to: 3}")

		tcs := map[string]struct {
			report        error
			input         string
			want          string
			detail        string
			problemDetail string
		}{
			"path": {
				input:  reversed,
				report: spanError(),
				want:   "2:25: $.boxes[0].item.to: to is below from",
			},
			"path of a detail": {
				input: reversed,
				report: niceyaml.NewError("span is odd", niceyaml.WithDetails(
					yamltest.ErrorAt("to set here", "to"),
				)),
				want:   "2:5: $.boxes[0].item: span is odd",
				detail: "2:25: $.boxes[0].item.to: to set here",
			},
			"join": {
				input:  reversed,
				report: errors.Join(errors.New("from is odd"), errors.New("to is odd")),
				want: stringtest.JoinLF(
					"2:5: $.boxes[0].item: from is odd",
					"2:5: $.boxes[0].item: to is odd",
				),
			},
			"rebased summary at a position of the text": {
				// The range counts the lines of the text of the value, so the
				// summary and the problem without a location bind at the path
				// that the Rebase moves. The Rebase moves the path of the
				// other problem too.
				input: reversed,
				report: niceyaml.Rebase(niceyaml.Invalid(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					niceyaml.NewError("to is odd", niceyaml.AtPath(paths.Current())),
				), niceyaml.AtPath(paths.Current()), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
					paths.Current().Child("to")),
				want: stringtest.JoinLF(
					"2:25: $.boxes[0].item.to: 2 violations",
					"2:25: $.boxes[0].item.to: from is odd",
					"2:25: $.boxes[0].item.to: to is odd",
				),
			},
			"rebased summary of problems without a location at a position of the text": {
				// The range counts the lines of the text of the value, so the
				// location of the summary binds at its path. No located
				// Error lies below the Rebase, so each problem binds at the
				// base of the Rebase.
				input: reversed,
				report: niceyaml.Locate(niceyaml.Rebase(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					errors.New("to is odd"),
				), paths.Current().Child("to")),
					niceyaml.AtPath(paths.Current().Child("from")), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
				want: stringtest.JoinLF(
					"2:18: $.boxes[0].item.from: 2 violations",
					"2:25: $.boxes[0].item.to: from is odd",
					"2:25: $.boxes[0].item.to: to is odd",
				),
			},
			"wrapped rebased summary of problems without a location at a position of the text": {
				input: reversed,
				report: fmt.Errorf("check: %w", niceyaml.Locate(niceyaml.Rebase(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					errors.New("to is odd"),
				), paths.Current().Child("to")),
					niceyaml.AtPath(paths.Current().Child("from")), niceyaml.AtRange(yamltest.LineRange(0, 0, 1)))),
				want: stringtest.JoinLF(
					"2:18: $.boxes[0].item.from: check: 2 violations",
					"2:25: $.boxes[0].item.to: from is odd",
					"2:25: $.boxes[0].item.to: to is odd",
				),
			},
			"rebased summary of problems without a location below a summary at a position of the text": {
				// The range counts the lines of the text of the value, so the
				// location of the outer summary binds at its path. No located
				// Error lies below the Rebase, so each problem of the inner
				// summary binds at the base of the Rebase.
				input: reversed,
				report: niceyaml.Locate(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					niceyaml.Rebase(niceyaml.NewSummary("2 more",
						errors.New("to is odd"),
						errors.New("to is low"),
					), paths.Current().Child("to")),
				), niceyaml.AtPath(paths.Current().Child("from")), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
				want: stringtest.JoinLF(
					"2:18: $.boxes[0].item.from: 2 violations",
					"2:18: $.boxes[0].item.from: from is odd",
					"2:18: $.boxes[0].item.from: 2 more",
					"2:25: $.boxes[0].item.to: to is odd",
					"2:25: $.boxes[0].item.to: to is low",
				),
			},
			"rebased summary of problems without a location below nested summaries at a position of the text": {
				// The inner summary has no location, so it and its own problem
				// take the location of the outer summary. The problems of the
				// rebased summary below it bind at the base of the Rebase.
				input: reversed,
				report: niceyaml.Locate(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					niceyaml.NewSummary("2 checks",
						errors.New("from is high"),
						niceyaml.Rebase(niceyaml.NewSummary("2 more",
							errors.New("to is odd"),
							errors.New("to is low"),
						), paths.Current().Child("to")),
					),
				), niceyaml.AtPath(paths.Current().Child("from")), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
				want: stringtest.JoinLF(
					"2:18: $.boxes[0].item.from: 2 violations",
					"2:18: $.boxes[0].item.from: from is odd",
					"2:18: $.boxes[0].item.from: 2 checks",
					"2:18: $.boxes[0].item.from: from is high",
					"2:18: $.boxes[0].item.from: 2 more",
					"2:25: $.boxes[0].item.to: to is odd",
					"2:25: $.boxes[0].item.to: to is low",
				),
			},
			"located summary at a position of the text": {
				// The decode of the value puts the summary below a Rebase of
				// its own. The location of the summary replaces the range
				// below that Rebase, on the lines of the problems too.
				input: reversed,
				report: niceyaml.Locate(niceyaml.NewSummary("2 violations",
					errors.New("from is odd"),
					errors.New("to is odd"),
				), niceyaml.AtPath(paths.Current().Child("from")), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
				want: stringtest.JoinLF(
					"2:18: $.boxes[0].item.from: 2 violations",
					"2:18: $.boxes[0].item.from: from is odd",
					"2:18: $.boxes[0].item.from: to is odd",
				),
			},
			"detail of a problem of a rebased summary at a position of the text": {
				// The Rebase moves the path of the detail of the problem that
				// takes the location of the summary.
				input: reversed,
				report: niceyaml.Rebase(niceyaml.Invalid(niceyaml.NewSummary("2 violations",
					niceyaml.NewError("from is odd", niceyaml.WithDetails(
						niceyaml.NewError("to set here", niceyaml.AtPath(paths.Current())),
					)),
					errors.New("to is odd"),
				), niceyaml.AtPath(paths.Current()), niceyaml.AtRange(yamltest.LineRange(0, 0, 1))),
					paths.Current().Child("to")),
				want: stringtest.JoinLF(
					"2:25: $.boxes[0].item.to: 2 violations",
					"2:25: $.boxes[0].item.to: from is odd",
					"2:25: $.boxes[0].item.to: to is odd",
				),
				problemDetail: "2:25: $.boxes[0].item.to: to set here",
			},
			// The position counts the lines of the text of the value, so
			// the error binds at the value in its place.
			"position an unmarshaler built from its node": {
				input: stringtest.LinesLF(
					"boxes:",
					"  - name: a",
					"  - placed: [a, b]",
				),
				want: "3:3: $.boxes[1]: unmarshaler rejected the value",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[struct {
					Boxes []box `yaml:"boxes"`
				}](context.WithValue(t.Context(), reportKey{}, tc.report), boxes)
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				if tc.problemDetail != "" {
					var details []niceyaml.ErrorTree

					for _, problem := range yamltest.ProblemsOf(err) {
						for _, child := range problem.Children {
							if child.Detail {
								details = append(details, child)
							}
						}
					}

					require.Len(t, details, 1)
					require.EqualError(t, details[0].Bound, tc.problemDetail)
				}

				if tc.detail == "" {
					return
				}

				details := yamltest.DetailsOf(yamltest.RequireSourceError(t, err))
				require.Len(t, details, 1)
				assert.EqualError(t, details[0].Bound, tc.detail)
			})
		}

		// The decode of the value recovers the panic at the first token
		// of the text, and the decode of the document binds it at the
		// value in its place.
		t.Run("panic", func(t *testing.T) {
			t.Parallel()

			_, err := yamltest.FirstDocument(t, stringtest.LinesLF(
				"boxes:",
				"  - name: a",
				"  - broken: 1",
			)).Decode[struct {
				Boxes []box `yaml:"boxes"`
			}](t.Context(), boxes)
			require.EqualError(t, err, "3:3: $.boxes[1]: decoder panicked: unmarshaler rejected the value")
			require.NotErrorIs(t, err, niceyaml.ErrDecode)

			value, _ := requirePanic(t, err)
			assert.Equal(t, errUnmarshal, value)
		})
	})

	// The error reaches the unmarshaler above the value inside a wrapper
	// that matches what the error matches, and the error that unmarshaler
	// returns binds at its own value.
	t.Run("an unmarshaler above the value wraps the error of the function", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			is    error
			input string
			want  string
		}{
			"error of the function": {
				input: stringtest.LinesLF("main:", "  level: mid"),
				is:    errUnknownLevel,
				want:  `1:1: $.main: holder: unknown level "mid"`,
			},
			"rejection of the decode": {
				input: stringtest.LinesLF("main:", "  level: [a]"),
				is:    niceyaml.ErrDecode,
				want:  "1:1: $.main: holder: expected string, got sequence",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[map[string]levelHolder](t.Context(), levels)
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, tc.is)
			})
		}
	})

	// No value below the node reports the error, so the rejection of a
	// scalar or a sequence points at the node, as the error of any
	// unmarshaler does there.
	t.Run("the error of the function for the node the decode reads", func(t *testing.T) {
		t.Parallel()

		cidr := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeCIDR))

		_, err := yamltest.FirstDocument(t, "10.0.0.0/33\n").Decode[net.IPNet](t.Context(), cidr)
		require.EqualError(t, err, "1:1: $: invalid CIDR address: 10.0.0.0/33")

		_, err = yamltest.FirstDocument(t, "[1, 2]\n").Decode[net.IPNet](t.Context(), cidr)
		require.EqualError(t, err, "1:1: $: expected string, got sequence")

		_, err = yamltest.FirstDocument(t, "from: nine\nto: 3\n").Decode[plainSpan](
			t.Context(), niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeSpan)),
		)
		require.EqualError(t, err, "1:7: $.from: expected integer, got string")
	})

	t.Run("the decode of a value below a scoped node binds in the document", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"name: api",
			"nets:",
			"  - 10.0.0.0/8",
			"  - {a: 1}",
		))

		_, err := doc.DecodeAt[[]net.IPNet](
			t.Context(),
			paths.Current().Child("nets"),
			niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeCIDR)),
		)
		require.EqualError(t, err, "4:3: $.nets[1]: expected string, got mapping")
	})

	t.Run("the decode of a value allows the duplicate keys its source allows", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "span: {from: 1, from: 2, to: 3}\n", niceyaml.WithAllowDuplicateKeys(true))

		got, err := doc.Decode[map[string]plainSpan](
			t.Context(),
			niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeSpan)),
		)
		require.NoError(t, err)
		assert.Equal(t, map[string]plainSpan{"span": {From: 2, To: 3}}, got)
	})

	t.Run("the decode takes a pointer alone", func(t *testing.T) {
		t.Parallel()

		byValue := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, _ *plainLevel, decode func(any) error) error {
				var name string

				return decode(name)
			}),
		)

		_, err := yamltest.FirstDocument(t, "level: high\n").Decode[map[string]plainLevel](t.Context(), byValue)
		require.EqualError(t, err, "1:8: $.level: decode target is not a non-nil pointer: got string")
		require.ErrorIs(t, err, niceyaml.ErrDecodeTarget)
	})

	// A decode into the type of the function would call the function for
	// the same value again, and so on without end.
	t.Run("the decode refuses the type its function decodes", func(t *testing.T) {
		t.Parallel()

		recursive := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
			func(_ context.Context, l *plainLevel, decode func(any) error) error {
				return decode(l)
			},
		))

		_, err := yamltest.FirstDocument(t, "level: 2\n").Decode[map[string]plainLevel](t.Context(), recursive)
		require.EqualError(
			t, err, "1:8: $.level: decode target is the type the function decodes: got *niceyaml_test.plainLevel",
		)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	// The go-yaml decoder returns the type error it finds in the error of
	// a struct field in place of that error. The token of the type error
	// is one of the bytes the hook parsed, so the error keeps no location
	// of its own, and its message leaves out the excerpt of those bytes.
	t.Run("an error that wraps a go-yaml type error keeps its message", func(t *testing.T) {
		t.Parallel()

		counted := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, _ *plainLevel, decode func(any) error) error {
				var text yaml.RawMessage

				err := decode(&text)
				if err != nil {
					return err
				}

				var count int

				err = yaml.Unmarshal(text, &count)
				if err != nil {
					return fmt.Errorf("%w: %w", errUnknownLevel, err)
				}

				return nil
			}),
		)

		_, err := yamltest.FirstDocument(t, "name: api\nlevel: high\n").Decode[struct {
			Name  string     `yaml:"name"`
			Level plainLevel `yaml:"level"`
		}](t.Context(), counted)
		require.ErrorIs(t, err, errUnknownLevel)

		var typeErr *yaml.TypeError

		require.ErrorAs(t, err, &typeErr)
		require.EqualError(t, err, "2:8: $.level: unknown level: "+typeErr.GetMessage())
	})

	t.Run("a null leaves a pointer nil without a call", func(t *testing.T) {
		t.Parallel()

		calls := 0
		count := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(context.Context, *plainLevel, func(any) error) error {
				calls++

				return nil
			}),
		)

		got, err := yamltest.FirstDocument(t, "level: null\n").Decode[struct {
			Level *plainLevel `yaml:"level"`
		}](t.Context(), count)
		require.NoError(t, err)
		assert.Nil(t, got.Level)
		assert.Zero(t, calls)
	})

	t.Run("the function decodes ahead of a method of the type", func(t *testing.T) {
		t.Parallel()

		byFunction := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, l *methodLevel, _ func(any) error) error {
				*l = 7

				return nil
			}),
		)

		doc := yamltest.FirstDocument(t, "level: high\n")

		got, err := doc.Decode[map[string]methodLevel](t.Context(), byFunction)
		require.NoError(t, err)
		assert.Equal(t, map[string]methodLevel{"level": 7}, got)

		_, err = doc.Decode[map[string]methodLevel](t.Context())
		require.EqualError(t, err, "1:8: $.level: the decoder called the method")
	})

	t.Run("a nil function removes the function of the type", func(t *testing.T) {
		t.Parallel()

		removed := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler[plainLevel](nil))

		tcs := map[string]struct {
			opts []niceyaml.DecodeOption
		}{
			"alone": {
				opts: []niceyaml.DecodeOption{removed},
			},
			"after a function": {
				opts: []niceyaml.DecodeOption{levels, removed},
			},
			"in a bundle after a function": {
				opts: []niceyaml.DecodeOption{niceyaml.DecodeOptions(levels, removed)},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// The function reads a name, so the decode reads the number
				// only once the function is gone.
				got, err := yamltest.FirstDocument(t, "level: 2\n").Decode[map[string]plainLevel](
					t.Context(),
					tc.opts...,
				)
				require.NoError(t, err)
				assert.Equal(t, map[string]plainLevel{"level": levelHigh}, got)
			})
		}
	})

	t.Run("panics for a pointer type", func(t *testing.T) {
		t.Parallel()

		const msg = "niceyaml.CustomUnmarshaler: *niceyaml_test.plainLevel is a pointer type, " +
			"which the decoder reads through the type it points to"

		// The decoder decodes the value a pointer points to, so
		// CustomUnmarshaler refuses a pointer type when it is called.
		tcs := map[string]struct {
			build func()
		}{
			"a function": {
				build: func() {
					niceyaml.CustomUnmarshaler(func(context.Context, **plainLevel, func(any) error) error {
						return nil
					})
				},
			},
			"a nil function": {
				build: func() { niceyaml.CustomUnmarshaler[*plainLevel](nil) },
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, msg, tc.build)
			})
		}
	})

	t.Run("the option reaches the decode that gets it alone", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "level: high\n")

		_, err := doc.Decode[map[string]plainLevel](t.Context(), levels)
		require.NoError(t, err)

		_, err = doc.Decode[map[string]plainLevel](t.Context())
		require.EqualError(t, err, "1:8: $.level: expected integer, got string")
	})

	t.Run("a validator decodes with the options it gives its own decode", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "level: high\n")

		// The validator decodes the node it gets, and that decode takes
		// the options the validator passes and no option of the decode
		// that runs the validator.
		decodes := func(opts ...niceyaml.DecodeOption) niceyaml.DecodeOption {
			return niceyaml.WithValidator(niceyaml.ValidatorFunc(decodeAs[map[string]plainLevel](opts...)))
		}

		_, err := doc.Decode[map[string]plainLevel](t.Context(), levels, decodes(levels))
		require.NoError(t, err)

		_, err = doc.Decode[map[string]plainLevel](t.Context(), levels, decodes())
		require.EqualError(t, err, "1:8: $.level: expected integer, got string")
	})

	t.Run("the function reads a value past the default limits of a Source", func(t *testing.T) {
		t.Parallel()

		type nested struct {
			value any
		}

		// The decoder writes the text of the value from a node that passed
		// the limits of the document, which turn the depth check off here.
		values := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, n *nested, decode func(any) error) error {
				return decode(&n.value)
			}),
		)

		deep := strings.Repeat("[", 150) + strings.Repeat("]", 150)
		doc := yamltest.FirstDocument(t, "deep: "+deep+"\n", niceyaml.WithDepthLimit(niceyaml.NoLimit))

		got, err := doc.Decode[map[string]nested](t.Context(), values)
		require.NoError(t, err)
		assert.IsType(t, []any{}, got["deep"].value)
	})
}

// jsonSize has an UnmarshalJSON method that reads a size such as "4k",
// which its field does not mirror.
type jsonSize struct {
	Bytes int `yaml:"bytes"`
}

func (s *jsonSize) UnmarshalJSON(data []byte) error {
	var text string

	err := json.Unmarshal(data, &text)
	if err != nil {
		return fmt.Errorf("size: %w", err)
	}

	kilobytes, err := strconv.Atoi(strings.TrimSuffix(text, "k"))
	if err != nil {
		return fmt.Errorf("size: %w", err)
	}

	s.Bytes = kilobytes * 1024

	return nil
}

// yamlSize has an UnmarshalYAML method beside an UnmarshalJSON method
// that reports an error whenever the decoder calls it.
type yamlSize struct {
	Bytes int
}

func (s *yamlSize) UnmarshalYAML([]byte) error {
	s.Bytes = 1

	return nil
}

func (*yamlSize) UnmarshalJSON([]byte) error {
	return errors.New("the decoder called UnmarshalJSON")
}

// checkedMirror has no Validate method, so only a function from
// niceyaml.WithValueCheck checks it.
type checkedMirror struct {
	URL string `yaml:"url"`
}

// checkedOwner is a struct that [checkedService] inlines.
type checkedOwner struct {
	Owner string `yaml:"owner"`
}

// checkedService holds values whose types have no Validate method.
type checkedService struct {
	Backup *checkedMirror `yaml:"backup"`
	Owner  checkedOwner   `yaml:",inline"`
	Mirror checkedMirror  `yaml:"mirror"`
	Addr   netip.Addr     `yaml:"addr"`
}

// checkedServices holds services under keys that a document can spell
// as 0x10, and in a list.
type checkedServices struct {
	Services map[int]checkedService `yaml:"services"`
	List     []checkedService       `yaml:"list"`
}

// hostName is a string type, which a check of string does not match.
type hostName string

// rejectLoopback rejects a loopback address.
func rejectLoopback(_ context.Context, a *netip.Addr) error {
	if a.IsLoopback() {
		return niceyaml.NewError("loopback address " + a.String())
	}

	return nil
}

// requireHTTP rejects a mirror whose URL is not http, at the path of the
// URL.
func requireHTTP(_ context.Context, m *checkedMirror) error {
	if !strings.HasPrefix(m.URL, "http://") {
		return niceyaml.NewError(
			fmt.Sprintf("url %q is not http", m.URL),
			niceyaml.AtPath(paths.Current().Child("url")),
		)
	}

	return nil
}

// recordCheck returns a check of T that appends name to order and returns
// err.
func recordCheck[T any](order *[]string, name string, err error) niceyaml.DecodeOption {
	return niceyaml.WithValueCheck(func(context.Context, *T) error {
		*order = append(*order, name)

		return err
	})
}

func ExampleWithValueCheck() {
	ctx := context.Background()

	type network struct {
		Allow []netip.Prefix `yaml:"allow"`
	}

	type config struct {
		Networks map[string]network `yaml:"networks"`
		Admin    netip.Prefix       `yaml:"admin"`
	}

	// The type netip.Prefix comes from another package, so the program
	// cannot give it a Validate method.
	masked := niceyaml.WithValueCheck(func(_ context.Context, p *netip.Prefix) error {
		if *p != p.Masked() {
			return niceyaml.NewError(fmt.Sprintf("%s sets host bits, want %s", p, p.Masked()))
		}

		return nil
	})

	source := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"networks:",
		"  office:",
		"    allow: [10.0.0.0/8, 192.168.1.7/24]",
		"admin: 172.16.0.0/12",
	), niceyaml.WithName("app.yaml"))

	_, err := source.Decode[config](ctx, masked)
	fmt.Println(err)

	// Output:
	// app.yaml:3:25: $.networks.office.allow[1]: 192.168.1.7/24 sets host bits, want 192.168.1.0/24
}

func TestWithValueCheck(t *testing.T) {
	t.Parallel()

	noLoopback := niceyaml.WithValueCheck(rejectLoopback)

	t.Run("checks every value of the type", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			err   string
		}{
			"a value below a key the document spells as 0x10": {
				input: stringtest.Input(`
					services:
					  0x10:
					    addr: 127.0.0.1
					  2:
					    addr: 10.0.0.1
				`),
				err: "3:11: $.services.0x10.addr: loopback address 127.0.0.1",
			},
			"an element of a list": {
				input: stringtest.Input(`
					list:
					  - addr: 10.0.0.1
					  - addr: ::1
				`),
				err: "3:11: $.list[1].addr: loopback address ::1",
			},
			"several values": {
				input: stringtest.Input(`
					services:
					  0x10:
					    addr: 127.0.0.1
					list:
					  - addr: ::1
				`),
				err: stringtest.JoinLF(
					"3:11: $.services.0x10.addr: loopback address 127.0.0.1",
					"5:11: $.list[0].addr: loopback address ::1",
				),
			},
			"values that pass": {
				input: stringtest.Input(`
					services:
					  0x10:
					    addr: 10.0.0.1
				`),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[checkedServices](t.Context(), noLoopback)
				if tc.err == "" {
					require.NoError(t, err)

					return
				}

				require.EqualError(t, err, tc.err)
				assert.True(t, niceyaml.IsInvalid(err))
			})
		}
	})

	t.Run("a map whose values hold the type further down", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Nets map[string][]netip.Addr `yaml:"nets"`
		}

		_, err := yamltest.FirstDocument(t, stringtest.Input(`
			nets:
			  a: [10.0.0.1]
			  b: [10.0.0.2, 127.0.0.1]
		`)).Decode[config](t.Context(), noLoopback)
		require.EqualError(t, err, "3:17: $.nets.b[1]: loopback address 127.0.0.1")
	})

	t.Run("an inline struct checks at the path of its parent", func(t *testing.T) {
		t.Parallel()

		owned := niceyaml.WithValueCheck(func(_ context.Context, o *checkedOwner) error {
			if o.Owner == "" {
				return niceyaml.NewError("owner is required", niceyaml.AtPath(paths.Current().Child("owner")))
			}

			return nil
		})

		// The second service leaves the owner out, so its error binds at
		// the key of the mapping that lacks it.
		_, err := yamltest.FirstDocument(t, stringtest.Input(`
			services:
			  0x10:
			    owner: ""
			  2:
			    addr: 10.0.0.1
		`)).Decode[checkedServices](t.Context(), owned)
		require.EqualError(t, err, stringtest.JoinLF(
			"3:12: $.services.0x10.owner: owner is required",
			"4:3: $.services.2.owner: owner is required",
		))
	})

	t.Run("reaches a pointer field through its value and the zero value of an absent field", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  []string
		}{
			"a pointer field": {
				input: "backup: {url: http://b}\nmirror: {url: http://a}\n",
				want:  []string{"http://b", "http://a"},
			},
			"a nil pointer field": {
				input: "mirror: {url: http://a}\n",
				want:  []string{"http://a"},
			},
			"an absent struct field": {
				input: "backup: {url: http://b}\n",
				want:  []string{"http://b", ""},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var got []string

				record := niceyaml.WithValueCheck(func(_ context.Context, m *checkedMirror) error {
					got = append(got, m.URL)

					return nil
				})

				_, err := yamltest.FirstDocument(t, tc.input).Decode[checkedService](t.Context(), record)
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("DecodeAt and DecodeIfPresent check the value they decode", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			services:
			  0x10:
			    addr: 127.0.0.1
		`))

		at := paths.Doc().Child("services", "0x10")
		want := "3:11: $.services.0x10.addr: loopback address 127.0.0.1"

		_, err := doc.DecodeAt[checkedService](t.Context(), at, noLoopback)
		require.EqualError(t, err, want)

		var svc checkedService

		found, err := doc.DecodeIfPresent(t.Context(), at, &svc, noLoopback)
		require.EqualError(t, err, want)
		assert.False(t, found)

		found, err = doc.DecodeIfPresent(t.Context(), paths.Doc().Child("services", "3"), &svc, noLoopback)
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("the checks of a value run in order and each reports its failure", func(t *testing.T) {
		t.Parallel()

		var order []string

		second := niceyaml.NewError("second check failed")
		third := niceyaml.NewError("third check failed")

		_, err := yamltest.FirstDocument(t, "mirror: {url: http://a}\n").Decode[checkedService](
			t.Context(),
			recordCheck[checkedMirror](&order, "first", nil),
			recordCheck[checkedMirror](&order, "second", second),
			recordCheck[checkedMirror](&order, "third", third),
		)
		require.EqualError(t, err, stringtest.JoinLF(
			"1:1: $.mirror: second check failed",
			"1:1: $.mirror: third check failed",
		))
		require.ErrorIs(t, err, second)
		require.ErrorIs(t, err, third)
		assert.Equal(t, []string{"first", "second", "third"}, order)
	})

	t.Run("a value runs its checks after the values below it, whatever they return", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			mirror error
			err    string
			want   []string
		}{
			"the value below passes": {
				want: []string{"mirror", "service"},
			},
			"the value below fails": {
				mirror: niceyaml.NewError("mirror failed"),
				err:    "1:1: $.mirror: mirror failed",
				want:   []string{"mirror", "service"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var order []string

				_, err := yamltest.FirstDocument(t, "mirror: {url: http://a}\n").Decode[checkedService](
					t.Context(),
					recordCheck[checkedService](&order, "service", nil),
					recordCheck[checkedMirror](&order, "mirror", tc.mirror),
				)
				if tc.err == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tc.err)
				}

				assert.Equal(t, tc.want, order)
			})
		}
	})

	t.Run("a value runs its checks after its Validate, whatever it returns", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			err   string
			want  []bool
		}{
			"Validate passes": {
				input: "name: test\n",
				want:  []bool{true},
			},
			"Validate fails": {
				input: "value: 1\n",
				err:   "1:1: $.name~: name is required",
				want:  []bool{true},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// Validate marks the value, so the check sees whether
				// Validate ran before it.
				var got []bool

				record := niceyaml.WithValueCheck(func(_ context.Context, c *validatorConfig) error {
					got = append(got, c.validated)

					return nil
				})

				_, err := yamltest.FirstDocument(t, tc.input).Decode[validatorConfig](t.Context(), record)
				if tc.err == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tc.err)
				}

				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("the decode presumes a fault as it does for a Validate method", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			err     error
			invalid bool
		}{
			"NewError": {
				err:     niceyaml.NewError(errPlainValidation.Error()),
				invalid: true,
			},
			"Invalid": {
				err:     niceyaml.Invalid(errPlainValidation),
				invalid: true,
			},
			"Unchecked": {
				err: niceyaml.Unchecked(errPlainValidation),
			},
			"Locate": {
				err:     niceyaml.Locate(errPlainValidation, niceyaml.AtPath(paths.Current())),
				invalid: true,
			},
			"Locate of Unchecked": {
				err: niceyaml.Locate(niceyaml.Unchecked(errPlainValidation), niceyaml.AtPath(paths.Current())),
			},
			"a plain error": {
				err:     errPlainValidation,
				invalid: true,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				check := niceyaml.WithValueCheck(func(context.Context, *netip.Addr) error {
					return tc.err
				})

				_, err := yamltest.FirstDocument(t, "addr: 10.0.0.1\n").Decode[checkedService](t.Context(), check)
				require.EqualError(t, err, "1:7: $.addr: plain validation failure")
				assert.Equal(t, tc.invalid, niceyaml.IsInvalid(err))

				// A Validate method that returns the same error gets the
				// same answer, so a check keeps its fault when it moves.
				validated := yamltest.FirstDocument(t, "hours: {}\n").DecodeInto(t.Context(),
					&checkedConfig{Hours: selfChecked{check: func() error { return tc.err }}})
				require.EqualError(t, validated, "1:1: $.hours: plain validation failure")
				assert.Equal(t, tc.invalid, niceyaml.IsInvalid(validated))
			})
		}
	})

	t.Run("a check gets the context of the call", func(t *testing.T) {
		t.Parallel()

		type ctxKey struct{}

		var got []any

		record := niceyaml.WithValueCheck(func(ctx context.Context, _ *netip.Addr) error {
			got = append(got, ctx.Value(ctxKey{}))

			return nil
		})

		ctx := context.WithValue(t.Context(), ctxKey{}, "decode")

		_, err := yamltest.FirstDocument(t, "addr: 10.0.0.1\n").Decode[checkedService](ctx, record)
		require.NoError(t, err)
		assert.Equal(t, []any{"decode"}, got)
	})

	t.Run("the error of another context is a problem at its value", func(t *testing.T) {
		t.Parallel()

		addr := paths.Current().Child("addr")

		// The context of the decode stays live. The check of the second
		// service times out under a deadline of its own.
		probe := niceyaml.WithValueCheck(func(_ context.Context, s *checkedService) error {
			if s.Addr.IsLoopback() {
				return niceyaml.NewError("loopback address "+s.Addr.String(), niceyaml.AtPath(addr))
			}

			if s.Addr.IsPrivate() {
				return niceyaml.Unchecked(
					fmt.Errorf("probe %s: %w", s.Addr, context.DeadlineExceeded), niceyaml.AtPath(addr),
				)
			}

			return nil
		})

		_, err := yamltest.FirstDocument(t, stringtest.Input(`
			list:
			  - addr: 127.0.0.1
			  - addr: 10.0.0.2
			  - addr: 127.0.0.3
		`)).Decode[checkedServices](t.Context(), probe)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.EqualError(t, err, stringtest.JoinLF(
			"2:11: $.list[0].addr: loopback address 127.0.0.1",
			"3:11: $.list[1].addr: probe 10.0.0.2: context deadline exceeded",
			"4:11: $.list[2].addr: loopback address 127.0.0.3",
		))
		assert.False(t, niceyaml.IsInvalid(err))

		var invalid []bool

		for problem := range niceyaml.Problems(err) {
			invalid = append(invalid, problem.IsInvalid())
		}

		assert.Equal(t, []bool{true, false, true}, invalid)
	})

	t.Run("a plain error of another context is not a fault", func(t *testing.T) {
		t.Parallel()

		var calls int

		canceled := niceyaml.WithValueCheck(func(context.Context, *netip.Addr) error {
			calls++

			return context.Canceled
		})

		_, err := yamltest.FirstDocument(t, stringtest.Input(`
			list:
			  - addr: 10.0.0.1
			  - addr: 10.0.0.2
		`)).Decode[checkedServices](t.Context(), canceled)
		require.ErrorIs(t, err, context.Canceled)
		require.EqualError(t, err, stringtest.JoinLF(
			"2:11: $.list[0].addr: context canceled",
			"3:11: $.list[1].addr: context canceled",
		))
		assert.False(t, niceyaml.IsInvalid(err))
		assert.Equal(t, 2, calls)
	})

	t.Run("the context of the decode stops the walk", func(t *testing.T) {
		t.Parallel()

		decodeCtx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)

		var calls int

		// The check of the first address ends the context and fails, so
		// the walk drops that failure and does not check the second.
		ended := niceyaml.WithValueCheck(func(ctx context.Context, a *netip.Addr) error {
			calls++

			cancel()

			return niceyaml.Unchecked(fmt.Errorf("probe %s: %w", a, ctx.Err()))
		})

		_, err := yamltest.FirstDocument(t, stringtest.Input(`
			list:
			  - addr: 10.0.0.1
			  - addr: 10.0.0.2
		`)).Decode[checkedServices](decodeCtx, ended)
		require.ErrorIs(t, err, context.Canceled)
		require.EqualError(t, err, "context canceled")
		assert.False(t, niceyaml.IsInvalid(err))
		assert.Equal(t, 1, calls)
	})

	t.Run("a check that ends the context of the decode stops the checks after it", func(t *testing.T) {
		t.Parallel()

		passes := func(context.CancelFunc) error { return nil }
		endsAndFails := func(cancel context.CancelFunc) error {
			cancel()

			return niceyaml.NewError("probe failed")
		}

		// The child runs its Validate, then each of its value checks in
		// order. The parent above it runs its Validate and a value check.
		// No check after the one that ends the context runs, on the child
		// or on the parent.
		tcs := map[string]struct {
			validate []func(context.CancelFunc) error
			checks   []func(context.CancelFunc) error
			want     []string
		}{
			"the Validate of the child": {
				validate: []func(context.CancelFunc) error{endsAndFails},
				checks:   []func(context.CancelFunc) error{passes, passes},
			},
			"the first value check of the child": {
				checks: []func(context.CancelFunc) error{endsAndFails, passes},
				want:   []string{"child 0"},
			},
			"the last value check of the child": {
				checks: []func(context.CancelFunc) error{passes, endsAndFails},
				want:   []string{"child 0", "child 1"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)

				p := &probe{steps: tc.validate, cancel: cancel}
				ctx = context.WithValue(ctx, probeCtxKey{}, p)

				var order []string

				opts := []niceyaml.DecodeOption{recordCheck[probedParent](&order, "parent", nil)}
				for i, step := range tc.checks {
					opts = append(opts, niceyaml.WithValueCheck(func(context.Context, *probed) error {
						order = append(order, fmt.Sprintf("child %d", i))

						return step(cancel)
					}))
				}

				_, err := yamltest.FirstDocument(t, "child: x\n").Decode[probedParent](ctx, opts...)
				require.ErrorIs(t, err, context.Canceled)
				require.EqualError(t, err, "context canceled")
				assert.False(t, niceyaml.IsInvalid(err))
				assert.Equal(t, tc.want, order)
				assert.Equal(t, int32(1), p.calls.Load())
				assert.Zero(t, p.parents.Load())
			})
		}
	})

	t.Run("WithSelfValidation off runs no check", func(t *testing.T) {
		t.Parallel()

		var calls int

		counted := niceyaml.WithValueCheck(func(ctx context.Context, a *netip.Addr) error {
			calls++

			return rejectLoopback(ctx, a)
		})

		doc := yamltest.FirstDocument(t, "addr: 127.0.0.1\n")

		got, err := doc.Decode[checkedService](t.Context(), counted, niceyaml.WithSelfValidation(false))
		require.NoError(t, err)
		assert.Equal(t, netip.MustParseAddr("127.0.0.1"), got.Addr)
		assert.Zero(t, calls)

		_, err = doc.Decode[checkedService](
			t.Context(), niceyaml.WithSelfValidation(false), counted, niceyaml.WithSelfValidation(true),
		)
		require.EqualError(t, err, "1:7: $.addr: loopback address 127.0.0.1")
		assert.Equal(t, 1, calls)
	})

	t.Run("a DecodeOptions value given twice runs its checks twice", func(t *testing.T) {
		t.Parallel()

		var order []string

		opts := niceyaml.DecodeOptions(recordCheck[netip.Addr](&order, "addr", nil))

		_, err := yamltest.FirstDocument(t, "addr: 10.0.0.1\n").Decode[checkedService](
			t.Context(), opts, opts, //nolint:gocritic // The call gets the value twice.
		)
		require.NoError(t, err)
		assert.Equal(t, []string{"addr", "addr"}, order)
	})

	t.Run("each decode checks the types of its own checks", func(t *testing.T) {
		t.Parallel()

		// No value below checkedServices has a Validate method, so a decode
		// finds the values only through the types of its checks.
		doc := yamltest.FirstDocument(t, stringtest.Input(`
			services:
			  0x10:
			    addr: 127.0.0.1
			    mirror: {url: ftp://m}
		`))

		loopback := "3:11: $.services.0x10.addr: loopback address 127.0.0.1"
		notHTTP := `4:19: $.services.0x10.mirror.url: url "ftp://m" is not http`
		mirrors := niceyaml.WithValueCheck(requireHTTP)

		_, err := doc.Decode[checkedServices](t.Context(), noLoopback)
		require.EqualError(t, err, loopback)

		_, err = doc.Decode[checkedServices](t.Context(), mirrors)
		require.EqualError(t, err, notHTTP)

		_, err = doc.Decode[checkedServices](t.Context())
		require.NoError(t, err)

		_, err = doc.Decode[checkedServices](t.Context(), mirrors, noLoopback)
		require.EqualError(t, err, stringtest.JoinLF(loopback, notHTTP))

		_, err = doc.Decode[checkedServices](t.Context(), noLoopback, mirrors)
		require.EqualError(t, err, stringtest.JoinLF(loopback, notHTTP))
	})

	t.Run("a check of a type matches that type alone", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Hosts map[string]hostName `yaml:"hosts"`
			Name  hostName            `yaml:"name"`
			Plain string              `yaml:"plain"`
		}

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			name: web
			plain: text
			hosts:
			  a: db
		`))

		var strs, hosts []string

		_, err := doc.Decode[config](t.Context(),
			niceyaml.WithValueCheck(func(_ context.Context, s *string) error {
				strs = append(strs, *s)

				return nil
			}),
			niceyaml.WithValueCheck(func(_ context.Context, h *hostName) error {
				hosts = append(hosts, string(*h))

				return nil
			}),
		)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "text"}, strs, "a string check reads map keys and plain strings")
		assert.Equal(t, []string{"db", "web"}, hosts)
	})

	t.Run("a check of a map key binds at the key", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Hosts map[hostName]string `yaml:"hosts"`
		}

		lower := niceyaml.WithValueCheck(func(_ context.Context, h *hostName) error {
			if strings.ToLower(string(*h)) != string(*h) {
				return niceyaml.NewError("host name is not lowercase")
			}

			return nil
		})

		_, err := yamltest.FirstDocument(t, "hosts:\n  web: a\n  DB: b\n").Decode[config](t.Context(), lower)
		require.EqualError(t, err, "3:3: $.hosts.DB~: host name is not lowercase")
	})

	t.Run("panics for a nil function", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t, "niceyaml.WithValueCheck: fn is nil", func() {
			niceyaml.WithValueCheck[netip.Addr](nil)
		})
	})

	t.Run("panics for a pointer or interface type", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			call func()
			want string
		}{
			"a pointer": {
				call: func() {
					niceyaml.WithValueCheck(func(context.Context, **checkedMirror) error { return nil })
				},
				want: "*niceyaml_test.checkedMirror",
			},
			"an interface": {
				call: func() {
					niceyaml.WithValueCheck(func(context.Context, *fmt.Stringer) error { return nil })
				},
				want: "fmt.Stringer",
			},
			"any": {
				call: func() { niceyaml.WithValueCheck[any](nil) },
				want: "interface {}",
			},
			"a pointer with a nil function": {
				call: func() { niceyaml.WithValueCheck[*netip.Addr](nil) },
				want: "*netip.Addr",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t,
					"niceyaml.WithValueCheck: "+tc.want+" is a pointer or interface type, which the walk never checks",
					tc.call,
				)
			})
		}
	})
}

// vendorClient stands for a type of another module whose Validate must
// run after the program provisions the value.
type vendorClient struct {
	Addr        string       `yaml:"addr"`
	Limits      vendorLimits `yaml:"limits"`
	provisioned bool
}

func (c *vendorClient) Validate() error {
	if !c.provisioned {
		return errors.New("vendor: Validate called before Provision")
	}

	return nil
}

// vendorContextClient stands for a type of another module whose
// ValidateContext must run after the program provisions the value.
type vendorContextClient struct {
	Addr string `yaml:"addr"`
}

func (vendorContextClient) ValidateContext(context.Context) error {
	return errors.New("vendor: ValidateContext called before Provision")
}

// vendorLimits is a type the program owns, whose Validate rejects a max
// greater than 10.
type vendorLimits struct {
	Max int `yaml:"max"`
}

func (l vendorLimits) Validate() error {
	if l.Max > 10 {
		return niceyaml.NewError("max over 10", niceyaml.AtPath(paths.Current().Child("max")))
	}

	return nil
}

// vendorConfig holds the vendor types at several places.
type vendorConfig struct {
	Backup  *vendorClient       `yaml:"backup"`
	Context vendorContextClient `yaml:"context"`
	Client  vendorClient        `yaml:"client"`
	Limits  vendorLimits        `yaml:"limits"`
}

func TestWithSelfValidationOf(t *testing.T) {
	t.Parallel()

	offClient := niceyaml.WithSelfValidationOf[vendorClient](false)
	offContext := niceyaml.WithSelfValidationOf[vendorContextClient](false)
	off := niceyaml.DecodeOptions(offClient, offContext)

	input := stringtest.Input(`
		client:
		  addr: a
		backup:
		  addr: b
		context:
		  addr: c
	`)

	t.Run("sets which types run their methods", func(t *testing.T) {
		t.Parallel()

		// A check of vendorClient that stands in for its Validate.
		provisioned := niceyaml.WithValueCheck(func(_ context.Context, c *vendorClient) error {
			c.provisioned = true

			err := c.Validate()
			if err != nil {
				return niceyaml.Unchecked(err)
			}

			return niceyaml.NewError("addr " + c.Addr + " provisioned")
		})

		tcs := map[string]struct {
			input string
			err   string
			opts  []niceyaml.DecodeOption
		}{
			"the default runs every method": {
				input: input,
				err: stringtest.JoinLF(
					"1:1: $.client: vendor: Validate called before Provision",
					"3:1: $.backup: vendor: Validate called before Provision",
					"5:1: $.context: vendor: ValidateContext called before Provision",
				),
			},
			"false skips Validate on a value and through a pointer": {
				input: input,
				opts:  []niceyaml.DecodeOption{offClient},
				err:   "5:1: $.context: vendor: ValidateContext called before Provision",
			},
			"false skips ValidateContext": {
				input: input,
				opts:  []niceyaml.DecodeOption{offContext},
				err: stringtest.JoinLF(
					"1:1: $.client: vendor: Validate called before Provision",
					"3:1: $.backup: vendor: Validate called before Provision",
				),
			},
			"false for every vendor type passes": {
				input: input,
				opts:  []niceyaml.DecodeOption{off},
			},
			"false keeps the methods of other types": {
				input: stringtest.JoinLF(input, "limits:", "  max: 50"),
				opts:  []niceyaml.DecodeOption{off},
				err:   "8:8: $.limits.max: max over 10",
			},
			"false keeps the values below the type": {
				input: stringtest.Input(`
					client:
					  limits:
					    max: 50
				`),
				opts: []niceyaml.DecodeOption{off},
				err:  "3:10: $.client.limits.max: max over 10",
			},
			"false keeps the value checks of the type": {
				input: input,
				opts:  []niceyaml.DecodeOption{off, provisioned},
				err: stringtest.JoinLF(
					"1:1: $.client: addr a provisioned",
					"3:1: $.backup: addr b provisioned",
				),
			},
			"a later true turns the methods back on": {
				input: input,
				opts: []niceyaml.DecodeOption{
					off, niceyaml.WithSelfValidationOf[vendorContextClient](true),
				},
				err: "5:1: $.context: vendor: ValidateContext called before Provision",
			},
			"WithSelfValidation true does not undo it": {
				input: input,
				opts:  []niceyaml.DecodeOption{off, niceyaml.WithSelfValidation(true)},
			},
			"WithSelfValidation false turns the value checks off too": {
				input: input,
				opts:  []niceyaml.DecodeOption{provisioned, niceyaml.WithSelfValidation(false)},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input)

				_, err := doc.Decode[vendorConfig](t.Context(), tc.opts...)
				if tc.err == "" {
					require.NoError(t, err)

					return
				}

				require.EqualError(t, err, tc.err)
			})
		}
	})

	t.Run("an Unchecked error of a replacement check is not a fault", func(t *testing.T) {
		t.Parallel()

		replaced := niceyaml.WithValueCheck(func(_ context.Context, c *vendorClient) error {
			err := c.Validate()
			if err != nil {
				return niceyaml.Unchecked(err)
			}

			return nil
		})

		doc := yamltest.FirstDocument(t, "client:\n  addr: a\n")

		_, err := doc.Decode[vendorConfig](t.Context(), off)
		require.NoError(t, err)

		_, err = doc.Decode[vendorConfig](t.Context(), off, replaced)
		require.EqualError(t, err, "1:1: $.client: vendor: Validate called before Provision")
		assert.False(t, niceyaml.IsInvalid(err))
	})

	t.Run("the walks outside a decode read it", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(input)

		doc, err := source.Document()
		require.NoError(t, err)

		var cfg vendorConfig

		require.NoError(t, doc.DecodeInto(t.Context(), &cfg, niceyaml.WithSelfValidation(false)))

		require.Error(t, doc.SelfValidate(t.Context(), &cfg))
		require.NoError(t, doc.SelfValidate(t.Context(), &cfg, off))
		require.NoError(t, source.SelfValidate(t.Context(), &cfg, off))
		require.NoError(t, niceyaml.SelfValidateValue(t.Context(), &cfg, off))
		require.EqualError(t,
			niceyaml.SelfValidateValue(t.Context(), &cfg, offClient),
			"$.context: vendor: ValidateContext called before Provision",
		)
	})

	t.Run("panics for a pointer or interface type", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			call func()
			want string
		}{
			"a pointer": {
				call: func() { niceyaml.WithSelfValidationOf[*vendorClient](false) },
				want: "*niceyaml_test.vendorClient",
			},
			"an interface": {
				call: func() { niceyaml.WithSelfValidationOf[niceyaml.SelfValidator](true) },
				want: "niceyaml.SelfValidator",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t,
					"niceyaml.WithSelfValidationOf: "+tc.want+
						" is a pointer or interface type, which the walk never validates",
					tc.call,
				)
			})
		}
	})
}

// nodeFile is a path that a function of niceyaml.WithNodeCheck resolves
// beside the file that sets it.
type nodeFile string

// nodeTLS holds the files of a TLS setup.
type nodeTLS struct {
	Cert nodeFile `yaml:"cert"`
	Key  nodeFile `yaml:"key"`
	CA   nodeFile `yaml:"ca"`
}

// nodeBundle decodes itself through a second type with the same fields.
type nodeBundle struct {
	File nodeFile `yaml:"file"`
}

func (b *nodeBundle) UnmarshalYAML(unmarshal func(any) error) error {
	type plain nodeBundle

	return unmarshal((*plain)(b))
}

// nodeConfig holds a [nodeFile] in each place that a function of
// niceyaml.WithNodeCheck gets a Node for, or nil.
type nodeConfig struct {
	Keys   map[nodeFile]string `yaml:"keys"`
	Bundle nodeBundle          `yaml:"bundle"`
	TLS    nodeTLS             `yaml:"tls"`
	Files  []nodeFile          `yaml:"files"`
}

// recordNodes returns a check of T that sets got at the text of each value
// to the path of its Node, or to "nil" for a nil Node.
func recordNodes[T any](got map[string]string) niceyaml.DecodeOption {
	return niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, v *T) error {
		if n == nil {
			got[fmt.Sprint(*v)] = "nil"

			return nil
		}

		got[fmt.Sprint(*v)] = n.Path().String()

		return nil
	})
}

// existsBesideOrigin returns the check that the documentation of
// [niceyaml.WithNodeCheck] gives, with the path package imported as
// slashpath. It fails a file that does not exist beside the layer that sets
// it, and it skips a file that a reference document sets.
func existsBesideOrigin() niceyaml.DecodeOption {
	return niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, f *nodeFile) error {
		if n == nil || *f == "" {
			return nil
		}

		origin, err := n.Origin()
		if errors.Is(err, paths.ErrAlias) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("origin: %w", err)
		}

		if fsys := origin.FS(); fsys != nil {
			_, err = fs.Stat(fsys, slashpath.Join(slashpath.Dir(origin.FilePath()), string(*f)))
		} else {
			_, err = os.Stat(filepath.Join(filepath.Dir(origin.FilePath()), string(*f)))
		}

		if err != nil {
			return niceyaml.Unchecked(err)
		}

		return nil
	})
}

func ExampleWithNodeCheck() {
	ctx := context.Background()

	type file string

	type config struct {
		TLS struct {
			Cert file `yaml:"cert"`
			Key  file `yaml:"key"`
		} `yaml:"tls"`
	}

	base := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"tls:",
		"  cert: cert.pem",
		"  key: key.pem",
	), niceyaml.WithFilePath("/etc/app/base.yaml"))

	override := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"tls:",
		"  key: local.pem",
	), niceyaml.WithFilePath("/home/me/.config/app/override.yaml"))

	merged, err := niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{base, override})
	if err != nil {
		log.Fatal(err)
	}

	// Each file names the layer that sets it.
	resolve := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, f *file) error {
		if n == nil {
			return nil
		}

		origin, err := n.Origin()
		if err != nil {
			return fmt.Errorf("origin: %w", err)
		}

		fmt.Println(origin.FilePath(), *f)

		return nil
	})

	_, err = merged.Decode[config](ctx, resolve)
	if err != nil {
		log.Fatal(err)
	}

	// Output:
	// /etc/app/base.yaml cert.pem
	// /home/me/.config/app/override.yaml local.pem
}

func TestWithNodeCheck(t *testing.T) {
	t.Parallel()

	t.Run("gets the Node of each value", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			keys:
			  k.pem: x
			bundle:
			  file: bundled.pem
			tls:
			  cert: cert.pem
			files: [a.pem, b.pem]
		`))

		// Each Node is the one that Node.At gives for its path.
		scoped := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, _ *nodeFile) error {
			if n != nil {
				at, err := doc.At(n.Path())
				require.NoError(t, err)
				assert.Equal(t, at.AST(), n.AST())
				assert.Equal(t, at.Span(), n.Span())
			}

			return nil
		})

		got := map[string]string{}

		_, err := doc.Decode[nodeConfig](t.Context(), recordNodes[nodeFile](got), recordNodes[nodeBundle](got), scoped)
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			"k.pem":         "$.keys.'k.pem'~",
			"{bundled.pem}": "$.bundle",
			"bundled.pem":   "nil",
			"cert.pem":      "$.tls.cert",
			"b.pem":         "$.files[1]",
			"a.pem":         "$.files[0]",
			"":              "nil",
		}, got)
	})

	t.Run("the value at the start of the walk gets the Node that At gives", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// Whether Node.At finds the root, so the check gets a Node.
			want bool
		}{
			"a document with content": {
				input: "cert: cert.pem\n",
				want:  true,
			},
			"a null below a header": {
				input: "---\n",
				want:  true,
			},
			"a null": {
				input: "null\n",
				want:  true,
			},
			"an empty document": {
				input: "",
			},
			"a document of comments": {
				input: "# nothing\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input)

				at, atErr := doc.At(paths.Current())
				if tc.want {
					require.NoError(t, atErr)
				} else {
					require.Error(t, atErr)
				}

				var (
					got    *niceyaml.Node
					called bool
				)

				root := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, _ *nodeTLS) error {
					got, called = n, true

					return nil
				})

				_, err := doc.Decode[nodeTLS](t.Context(), root)
				require.NoError(t, err)
				require.True(t, called)

				if !tc.want {
					assert.Nil(t, got)

					return
				}

				require.NotNil(t, got)
				assert.Equal(t, at.Path(), got.Path())
				assert.Equal(t, at.AST(), got.AST())
				assert.Equal(t, at.Span(), got.Span())
			})
		}
	})

	t.Run("a Node from a merged Source reads the layer from its origin", func(t *testing.T) {
		t.Parallel()

		base := niceyaml.NewSourceFromString(stringtest.Input(`
			tls:
			  cert: cert.pem
			  key: key.pem
		`), niceyaml.WithFilePath("/etc/app/base.yaml"))

		override := niceyaml.NewSourceFromString(stringtest.Input(`
			tls:
			  key: local.pem
			  ca: ca.pem
		`), niceyaml.WithFilePath("/home/me/app/override.yaml"))

		merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{base, override})
		require.NoError(t, err)

		got := map[string]string{}
		origins := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, f *nodeFile) error {
			require.NotNil(t, n)

			origin, err := n.Origin()
			require.NoError(t, err)

			got[n.Path().String()] = origin.FilePath() + ": " + string(*f)

			return nil
		})

		type config struct {
			TLS nodeTLS `yaml:"tls"`
		}

		_, err = merged.Decode[config](t.Context(), origins)
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			"$.tls.cert": "/etc/app/base.yaml: cert.pem",
			"$.tls.key":  "/home/me/app/override.yaml: local.pem",
			"$.tls.ca":   "/home/me/app/override.yaml: ca.pem",
		}, got)
	})

	t.Run("a file beside its layer resolves on disk and in a file system", func(t *testing.T) {
		t.Parallel()

		// The base layer sets cert.pem, and the top layer sets key.pem.
		// Each file exists only beside the layer that sets it.
		files := map[string]string{
			"base/app.yaml": "tls:\n  cert: cert.pem\n  key: cert.pem\n",
			"base/cert.pem": "",
			"top/app.yaml":  "tls:\n  key: key.pem\n",
			"top/key.pem":   "",
		}

		dir := t.TempDir()
		fsys := fstest.MapFS{}

		for name, text := range files {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))

			fsys[name] = &fstest.MapFile{Data: []byte(text)}
		}

		tcs := map[string]struct {
			open func(name string) (*niceyaml.Source, error)
		}{
			"on disk": {
				open: func(name string) (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromFile(filepath.Join(dir, name))
				},
			},
			"in a file system": {
				open: func(name string) (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromFS(fsys, name)
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				base, err := tc.open("base/app.yaml")
				require.NoError(t, err)

				top, err := tc.open("top/app.yaml")
				require.NoError(t, err)

				merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{base, top})
				require.NoError(t, err)

				type config struct {
					TLS nodeTLS `yaml:"tls"`
				}

				got, err := merged.Decode[config](t.Context(), existsBesideOrigin())
				require.NoError(t, err)
				assert.Equal(t, nodeTLS{Cert: "cert.pem", Key: "key.pem"}, got.TLS)
			})
		}
	})

	t.Run("a merged Source gets a Node without an origin below a reference alias", func(t *testing.T) {
		t.Parallel()

		refs := niceyaml.NewSourceFromString("defaults: &tls {cert: ref.pem}\n")
		base := niceyaml.NewSourceFromString("tls: *tls\n",
			niceyaml.WithReferences(refs), niceyaml.WithFilePath("/etc/app/base.yaml"))
		override := niceyaml.NewSourceFromString("other: 1\n",
			niceyaml.WithFilePath("/home/me/app/override.yaml"))

		merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{base, override})
		require.NoError(t, err)

		type config struct {
			TLS   nodeTLS `yaml:"tls"`
			Other int     `yaml:"other"`
		}

		var (
			got       []string
			originErr error
		)

		record := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, f *nodeFile) error {
			if n == nil {
				return nil
			}

			got = append(got, n.Path().String()+": "+string(*f))

			_, originErr = n.Origin()

			return nil
		})

		_, err = merged.Decode[config](t.Context(), record)
		require.NoError(t, err)
		assert.Equal(t, []string{"$.tls.cert: ref.pem"}, got)
		require.ErrorIs(t, originErr, paths.ErrAlias)

		// The documented check skips the value, so ref.pem need not exist.
		decoded, err := merged.Decode[config](t.Context(), existsBesideOrigin())
		require.NoError(t, err)
		assert.Equal(t, nodeFile("ref.pem"), decoded.TLS.Cert)

		// A check that returns the error of Origin fails the valid document.
		strict := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, _ *nodeFile) error {
			if n == nil {
				return nil
			}

			_, err := n.Origin()
			if err != nil {
				return fmt.Errorf("origin: %w", err)
			}

			return nil
		})

		_, err = merged.Decode[config](t.Context(), strict)
		require.EqualError(t, err,
			"origin: /etc/app/base.yaml:1:6: $.tls: resolve $.tls.cert: alias reads a reference document: *tls")
		require.ErrorIs(t, err, paths.ErrAlias)
	})

	t.Run("gets a nil Node below a path that names several entries", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			same:
			  1: {cert: one.pem}
			  "1": {cert: also-one.pem}
			other:
			  1: {cert: other.pem}
		`), niceyaml.WithAllowDuplicateKeys(true))

		type config struct {
			Same  map[any]nodeTLS `yaml:"same"`
			Other map[any]nodeTLS `yaml:"other"`
		}

		got := map[string]string{}

		_, err := doc.Decode[config](t.Context(), recordNodes[nodeTLS](got))
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			"{one.pem  }":      "nil",
			"{also-one.pem  }": "nil",
			"{other.pem  }":    "$.other.1",
		}, got)
	})

	t.Run("an error binds at the value", func(t *testing.T) {
		t.Parallel()

		missing := niceyaml.WithNodeCheck(func(_ context.Context, n *niceyaml.Node, f *nodeFile) error {
			if n != nil && *f == "missing.pem" {
				return errors.New("file not found")
			}

			return nil
		})

		_, err := yamltest.FirstDocument(t, "cert: cert.pem\nkey: missing.pem\n").Decode[nodeTLS](t.Context(), missing)
		require.EqualError(t, err, "2:6: $.key: file not found")
		assert.True(t, niceyaml.IsInvalid(err))
	})

	t.Run("shares its order with WithValueCheck", func(t *testing.T) {
		t.Parallel()

		var order []string

		value := func(name string) niceyaml.DecodeOption {
			return niceyaml.WithValueCheck(func(context.Context, *nodeFile) error {
				order = append(order, name)

				return nil
			})
		}

		node := func(name string) niceyaml.DecodeOption {
			return niceyaml.WithNodeCheck(func(context.Context, *niceyaml.Node, *nodeFile) error {
				order = append(order, name)

				return nil
			})
		}

		type config struct {
			File nodeFile `yaml:"file"`
		}

		_, err := yamltest.FirstDocument(t, "file: a.pem\n").Decode[config](t.Context(),
			node("first"), value("second"), node("third"))
		require.NoError(t, err)
		assert.Equal(t, []string{"first", "second", "third"}, order)
	})

	t.Run("gets a nil Node below an alias to a reference document", func(t *testing.T) {
		t.Parallel()

		refs := niceyaml.NewSourceFromString("defaults: &tls {cert: ref.pem}\n")
		doc := yamltest.Document(t, niceyaml.NewSourceFromString("tls: *tls\n", niceyaml.WithReferences(refs)))

		type config struct {
			TLS nodeTLS `yaml:"tls"`
		}

		got := map[string]string{}

		_, err := doc.Decode[config](t.Context(), recordNodes[nodeFile](got), recordNodes[nodeTLS](got))
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			"{ref.pem  }": "$.tls",
			"ref.pem":     "nil",
			"":            "nil",
		}, got)
	})

	t.Run("gets a nil Node without a document", func(t *testing.T) {
		t.Parallel()

		got := map[string]string{}

		err := niceyaml.SelfValidateValue(t.Context(), nodeTLS{Cert: "cert.pem"}, recordNodes[nodeFile](got))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"cert.pem": "nil", "": "nil"}, got)
	})

	t.Run("gets a nil Node in a document that did not parse", func(t *testing.T) {
		t.Parallel()

		var doc *niceyaml.Node

		for _, n := range niceyaml.NewSourceFromString("cert: [\n").AllDocuments() {
			doc = n
		}

		require.Error(t, doc.Err())

		got := map[string]string{}

		err := doc.SelfValidate(t.Context(), &nodeTLS{Cert: "cert.pem"}, recordNodes[nodeTLS](got))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"{cert.pem  }": "nil"}, got)
	})

	t.Run("panics for a nil function", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t, "niceyaml.WithNodeCheck: fn is nil", func() {
			niceyaml.WithNodeCheck[nodeFile](nil)
		})
	})

	t.Run("panics for a pointer or interface type", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			call func()
			want string
		}{
			"a pointer": {
				call: func() {
					niceyaml.WithNodeCheck(func(context.Context, *niceyaml.Node, **nodeFile) error { return nil })
				},
				want: "*niceyaml_test.nodeFile",
			},
			"an interface": {
				call: func() { niceyaml.WithNodeCheck[any](nil) },
				want: "interface {}",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t,
					"niceyaml.WithNodeCheck: "+tc.want+" is a pointer or interface type, which the walk never checks",
					tc.call,
				)
			})
		}
	})
}

func TestJSONUnmarshalers(t *testing.T) {
	t.Parallel()

	type config struct {
		Size jsonSize `yaml:"size"`
	}

	tcs := map[string]struct {
		input string
		err   string
		opts  []niceyaml.DecodeOption
		want  int
	}{
		"decodes through the method": {
			input: "size: 4k\n",
			opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))},
			want:  4096,
		},
		"reads the fields by default": {
			input: "size: {bytes: 3}\n",
			want:  3,
		},
		"a later false turns the option off": {
			input: "size: {bytes: 3}\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)),
				niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(false)),
			},
			want: 3,
		},
		"the error of the method binds at the value": {
			input: "size: big\n",
			opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))},
			err:   `1:7: $.size: size: strconv.Atoi: parsing "big": invalid syntax`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yamltest.FirstDocument(t, tc.input).Decode[config](t.Context(), tc.opts...)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Size.Bytes)
		})
	}

	t.Run("a type with an UnmarshalYAML method keeps it", func(t *testing.T) {
		t.Parallel()

		got, err := yamltest.FirstDocument(t, "size: 4k\n").Decode[map[string]yamlSize](
			t.Context(), niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)),
		)
		require.NoError(t, err)
		assert.Equal(t, map[string]yamlSize{"size": {Bytes: 1}}, got)
	})
}

func TestOverrideTypeRules(t *testing.T) {
	t.Parallel()

	levels := niceyaml.CustomUnmarshaler(decodeLevel)

	seven := niceyaml.CustomUnmarshaler(func(_ context.Context, l *plainLevel, _ func(any) error) error {
		*l = 7

		return nil
	})

	tcs := map[string]struct {
		input string
		err   string
		us    []niceyaml.TypeRule
		want  plainLevel
	}{
		"applies an unmarshaler": {
			input: "level: high\n",
			us:    []niceyaml.TypeRule{levels},
			want:  levelHigh,
		},
		"a later function for a type replaces an earlier one": {
			input: "level: high\n",
			us:    []niceyaml.TypeRule{levels, seven},
			want:  7,
		},
		"a later nil function removes an earlier one": {
			input: "level: high\n",
			us:    []niceyaml.TypeRule{levels, niceyaml.CustomUnmarshaler[plainLevel](nil)},
			err:   "1:8: $.level: expected integer, got string",
		},
		"the zero TypeRule changes nothing": {
			input: "level: high\n",
			us:    []niceyaml.TypeRule{levels, {}},
			want:  levelHigh,
		},
		"no unmarshaler changes nothing": {
			input: "level: 2\n",
			want:  levelHigh,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yamltest.FirstDocument(t, tc.input).Decode[map[string]plainLevel](
				t.Context(), niceyaml.OverrideTypeRules(tc.us...),
			)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, map[string]plainLevel{"level": tc.want}, got)
		})
	}

	t.Run("keeps its unmarshalers when the caller changes the slice", func(t *testing.T) {
		t.Parallel()

		us := []niceyaml.TypeRule{levels}
		opt := niceyaml.OverrideTypeRules(us...)
		us[0] = seven

		got, err := yamltest.FirstDocument(t, "level: high\n").Decode[map[string]plainLevel](t.Context(), opt)
		require.NoError(t, err)
		assert.Equal(t, map[string]plainLevel{"level": levelHigh}, got)
	})
}

func TestWithYAMLOrderedMaps(t *testing.T) {
	t.Parallel()

	input := "b: 1\na: {d: 2, c: 3}\n"

	tcs := map[string]struct {
		want any
		opts []niceyaml.DecodeOption
	}{
		"a mapping decodes into a map by default": {
			want: map[string]any{
				"b": uint64(1),
				"a": map[string]any{"d": uint64(2), "c": uint64(3)},
			},
		},
		"a mapping keeps the order of the document": {
			opts: []niceyaml.DecodeOption{niceyaml.WithYAMLOrderedMaps(true)},
			want: yaml.MapSlice{
				{Key: "b", Value: uint64(1)},
				{Key: "a", Value: yaml.MapSlice{
					{Key: "d", Value: uint64(2)},
					{Key: "c", Value: uint64(3)},
				}},
			},
		},
		"a later false turns the option off": {
			opts: []niceyaml.DecodeOption{
				niceyaml.WithYAMLOrderedMaps(true),
				niceyaml.WithYAMLOrderedMaps(false),
			},
			want: map[string]any{
				"b": uint64(1),
				"a": map[string]any{"d": uint64(2), "c": uint64(3)},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yamltest.FirstDocument(t, input).Decode[any](t.Context(), tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("a typed map decodes as it does without the option", func(t *testing.T) {
		t.Parallel()

		got, err := yamltest.FirstDocument(t, "b: 1\na: 2\n").Decode[map[string]int](
			t.Context(), niceyaml.WithYAMLOrderedMaps(true),
		)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"b": 1, "a": 2}, got)
	})

	t.Run("a merged key appears once at the first place that sets it", func(t *testing.T) {
		t.Parallel()

		merges := map[string]struct {
			input string
			want  yaml.MapSlice
		}{
			"entry after the merge key": {
				input: "s: &s {a: 1, b: 9}\nm: {<<: *s, a: 2}\n",
				want:  yaml.MapSlice{{Key: "a", Value: uint64(2)}, {Key: "b", Value: uint64(9)}},
			},
			"entry before the merge key": {
				input: "s: &s {a: 1, b: 9}\nm: {a: 2, <<: *s}\n",
				want:  yaml.MapSlice{{Key: "a", Value: uint64(2)}, {Key: "b", Value: uint64(9)}},
			},
			"merge sequence": {
				input: "s: &s {a: 1}\nr: &r {b: 8, a: 3}\nm: {<<: [*s, *r]}\n",
				want:  yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "b", Value: uint64(8)}},
			},
		}

		for name, tc := range merges {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := yamltest.FirstDocument(t, tc.input).Decode[any](
					t.Context(), niceyaml.WithYAMLOrderedMaps(true),
				)
				require.NoError(t, err)

				doc, ok := got.(yaml.MapSlice)
				require.True(t, ok)
				assert.Equal(t, tc.want, doc.ToMap()["m"])
			})
		}
	})

	t.Run("a merged mapping that repeats a key gives an item per entry", func(t *testing.T) {
		t.Parallel()

		merges := map[string]struct {
			input string
			want  yaml.MapSlice
		}{
			"merge alone": {
				input: "w: &w {a: 5, a: 7}\nm: {<<: *w}\n",
				want:  yaml.MapSlice{{Key: "a", Value: uint64(5)}, {Key: "a", Value: uint64(7)}},
			},
			"own entry takes the place of the first item": {
				input: "w: &w {a: 5, b: 6, a: 7}\nm: {<<: *w, a: 4}\n",
				want:  yaml.MapSlice{{Key: "a", Value: uint64(4)}, {Key: "b", Value: uint64(6)}},
			},
		}

		for name, tc := range merges {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithAllowDuplicateKeys(true))
				got, err := doc.Decode[any](t.Context(), niceyaml.WithYAMLOrderedMaps(true))
				require.NoError(t, err)

				root, ok := got.(yaml.MapSlice)
				require.True(t, ok)
				assert.Equal(t, tc.want, root.ToMap()["m"])
			})
		}
	})
}

func TestNode_MarshalYAML(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		path  paths.Path
		want  string
		opts  []niceyaml.SourceOption
		enc   []encoder.Option
	}{
		"mapping keeps the order of its keys": {
			input: "b: 1\na: {d: 2, c: 3}\n",
			want:  stringtest.LinesLF("b: 1", "a:", "  d: 2", "  c: 3"),
		},
		"node below the root": {
			input: "b: 1\na: {d: 2, c: 3}\n",
			path:  paths.Doc().Child("a"),
			want:  stringtest.LinesLF("d: 2", "c: 3"),
		},
		"scalar": {
			input: "a: [x, 2]\n",
			path:  paths.Doc().Child("a").Index(1),
			want:  "2\n",
		},
		"alias and merge key write their content": {
			input: stringtest.LinesLF("base: &base {x: 1}", "item: {k: *base, <<: *base, z: 2}"),
			path:  paths.Doc().Child("item"),
			want:  stringtest.LinesLF("k:", "  x: 1", "x: 1", "z: 2"),
		},
		"key after the merge key that holds it": {
			input: stringtest.LinesLF("base: &base {x: 1, w: 2}", "item: {<<: *base, x: 9}"),
			path:  paths.Doc().Child("item"),
			want:  stringtest.LinesLF("x: 9", "w: 2"),
		},
		"key before the merge key that holds it": {
			input: stringtest.LinesLF("base: &base {x: 1, w: 2}", "item: {x: 9, <<: *base}"),
			path:  paths.Doc().Child("item"),
			want:  stringtest.LinesLF("x: 9", "w: 2"),
		},
		"merge key of two mappings that share a key": {
			input: stringtest.LinesLF("a: &a {x: 1}", "b: &b {x: 2, w: 3}", "item: {<<: [*a, *b], z: 1}"),
			path:  paths.Doc().Child("item"),
			want:  stringtest.LinesLF("x: 1", "w: 3", "z: 1"),
		},
		"merged key in a mapping of a sequence": {
			input: stringtest.LinesLF("defaults: &d", "  cpu: 1", "  mem: 2", "jobs:", "  - <<: *d", "    cpu: 4"),
			path:  paths.Doc().Child("jobs"),
			want:  stringtest.LinesLF("- cpu: 4", "  mem: 2"),
		},
		"key that a source with duplicate keys repeats": {
			input: stringtest.LinesLF("a: 1", "b: {c: 1, c: 2}", "a: 3"),
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want:  stringtest.LinesLF("a: 3", "b:", "  c: 2"),
		},
		"comment, quotes, tag, and flow style do not reach the encode": {
			input: stringtest.LinesLF("# top", "a: !custom 'x' # note", "b: [1, 2]"),
			want:  stringtest.LinesLF("a: x", "b:", "- 1", "- 2"),
		},
		"string that reads as another value takes quotes": {
			input: "a: '1'\n",
			want:  "a: \"1\"\n",
		},
		"key that is not a string encodes as a string": {
			input: "1: a\ntrue: b\n",
			want:  stringtest.LinesLF(`"1": a`, `"true": b`),
		},
		"binary scalar keeps its tag": {
			input: "!!binary aGk=\n",
			want:  "!!binary \"aGk=\"\n",
		},
		"binary scalars inside collections": {
			input: "a: [!!binary aGk=]\nb: !!binary ''\n",
			want:  stringtest.LinesLF("a:", `- !!binary "aGk="`, `b: !!binary ""`),
		},
		"timestamp scalar keeps its tag": {
			input: "a: !!timestamp 2001-12-14\nb: [!!timestamp 2001-12-14t21:59:43.10Z]\n",
			want: stringtest.LinesLF(
				`a: !!timestamp "2001-12-14T00:00:00Z"`, "b:", `- !!timestamp "2001-12-14T21:59:43.1Z"`,
			),
		},
		"timestamp scalar keeps its zone": {
			input: "a: !!timestamp 2001-12-14t21:59:43.5-05:00\n",
			want:  "a: !!timestamp \"2001-12-14T21:59:43.5-05:00\"\n",
		},
		"timestamp scalar in a flow mapping": {
			input: "a: !!timestamp 2001-12-14\n",
			enc:   []encoder.Option{encoder.WithFlow(true)},
			want:  "{a: !!timestamp \"2001-12-14T00:00:00Z\"}\n",
		},
		"timestamp scalar before another key of a flow mapping": {
			input: "created: !!timestamp 2001-12-14\nname: x\n",
			enc:   []encoder.Option{encoder.WithFlow(true)},
			want:  "{created: !!timestamp \"2001-12-14T00:00:00Z\", name: x}\n",
		},
		"timestamp scalar in a flow sequence of a flow mapping": {
			input: "a: [!!timestamp 2001-12-14]\n",
			enc:   []encoder.Option{encoder.WithFlow(true)},
			want:  "{a: [!!timestamp \"2001-12-14T00:00:00Z\"]}\n",
		},
		"binary scalar in a flow mapping": {
			input: "a: !!binary aGk=\nname: x\n",
			enc:   []encoder.Option{encoder.WithFlow(true)},
			want:  "{a: !!binary \"aGk=\", name: x}\n",
		},
		"empty document": {
			input: "",
			want:  "null\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.opts...), tc.path)

			got, err := encoder.Marshal(t.Context(), n, tc.enc...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			// The encode decodes to the value that the node decodes to.
			want, err := n.Decode[any](t.Context())
			require.NoError(t, err)

			back, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, back)
		})
	}

	t.Run("float that the encoder writes with an exponent", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "a: 1000000.0\nb: 0.00001\nc: 1234567.0\n")

		want, err := doc.Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"a": 1e+06, "b": 1e-05, "c": 1.234567e+06}, want)

		got, err := encoder.Marshal(t.Context(), doc)
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("a: 1.0e+06", "b: 1.0e-05", "c: 1.234567e+06"), string(got))

		back, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, want, back)
	})

	t.Run("mappings and sequences of the value", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "base: &base {x: 1}\nitems: [{<<: *base, x: 2}]\n")

		v, err := doc.MarshalYAML(t.Context())
		require.NoError(t, err)
		assert.Equal(t, yaml.MapSlice{
			{Key: "base", Value: yaml.MapSlice{{Key: "x", Value: uint64(1)}}},
			{Key: "items", Value: []any{yaml.MapSlice{{Key: "x", Value: uint64(2)}}}},
		}, v)
	})

	t.Run("nodes that a path selects", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "items: [{name: a}, {name: b}]\n")

		nodes, err := doc.Nodes(paths.MustParse("$.items[*]"))
		require.NoError(t, err)

		got, err := encoder.Marshal(t.Context(), nodes)
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("- name: a", "- name: b"), string(got))
	})

	t.Run("nil node encodes as null", func(t *testing.T) {
		t.Parallel()

		var n *niceyaml.Node

		v, err := n.MarshalYAML(t.Context())
		require.NoError(t, err)
		assert.Nil(t, v)

		got, err := encoder.Marshal(t.Context(), map[string]any{"a": n})
		require.NoError(t, err)
		assert.Equal(t, "a: null\n", string(got))
	})

	t.Run("document that did not parse", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.UnparsedDocument(t, "a: [\n")

		_, err := doc.MarshalYAML(t.Context())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		assert.Equal(t, doc.Err(), err)

		_, err = encoder.Marshal(t.Context(), doc)
		require.ErrorIs(t, err, encoder.ErrEncode)
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
	})

	t.Run("value that does not decode", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "a: *missing\n")

		_, err := encoder.Marshal(t.Context(), doc)
		require.ErrorIs(t, err, encoder.ErrEncode)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})
}

func TestNode_YAMLComments(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		# The name of the service.
		name: api # short
		items:
		  # The first item.
		  a: {name: x}
	`)

	want := yaml.CommentMap{
		"$.name": {
			yaml.HeadComment(" The name of the service."),
			yaml.LineComment(" short"),
		},
		"$.items.a": {yaml.HeadComment(" The first item.")},
	}

	anchors := stringtest.Input(`
		shared: &shared
		  size: 1 # small
		items:
		  a: *shared
		  b: 2 # two
	`)

	tcs := map[string]struct {
		want   yaml.CommentMap
		input  string
		path   paths.Path
		source []niceyaml.SourceOption
	}{
		"document": {
			input: input,
			want:  want,
		},
		"alias to a reference document leaves out its comments": {
			input: stringtest.LinesLF("server: *base", "name: api # short"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"# The defaults.",
				"base: &base",
				"  port: 80 # http",
			))},
			want: yaml.CommentMap{"$.name": {yaml.LineComment(" short")}},
		},
		"node below the root keys from the node": {
			input: input,
			path:  paths.Doc().Child("items"),
			want:  yaml.CommentMap{"$.a": want["$.items.a"]},
		},
		"node below the root leaves out an anchor outside it": {
			input: anchors,
			path:  paths.Doc().Child("items"),
			want:  yaml.CommentMap{"$.b": {yaml.LineComment(" two")}},
		},
		"node below the root leaves out the comments of its key": {
			input: stringtest.LinesLF("# head", "items: # line", "  a: 1 # one"),
			path:  paths.Doc().Child("items"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" one")}},
		},
		"node that repeats the keys of the root": {
			input: stringtest.LinesLF("a: 1 # root a", "b:", "  a: 2 # inner a", "  b: {a: 3} # deep"),
			path:  paths.Doc().Child("b"),
			want: yaml.CommentMap{
				"$.a": {yaml.LineComment(" inner a")},
				"$.b": {yaml.LineComment(" deep")},
			},
		},
		"node at a name in quotes": {
			input: stringtest.LinesLF("top:", `  "it's":`, "    a: 1 # q"),
			path:  paths.Doc().Child("top").Child("it's"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" q")}},
		},
		"node at a scalar": {
			input: "s: 1 # one\n",
			path:  paths.Doc().Child("s"),
			want:  yaml.CommentMap{"$": {yaml.LineComment(" one")}},
		},
		"node at a sequence": {
			input: stringtest.LinesLF("l:", "  - 1 # one", "  - 2 # two"),
			path:  paths.Doc().Child("l"),
			want: yaml.CommentMap{
				"$[0]": {yaml.LineComment(" one")},
				"$[1]": {yaml.LineComment(" two")},
			},
		},
		"node at an item of a sequence": {
			input: stringtest.LinesLF("l:", "  - x: 1 # one"),
			path:  paths.Doc().Child("l").Index(0),
			want:  yaml.CommentMap{"$.x": {yaml.LineComment(" one")}},
		},
		"node at an alias keys from the content of its anchor": {
			input: stringtest.LinesLF("base: &base", "  x: 1 # x", "m: *base"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.x": {yaml.LineComment(" x")}},
		},
		"node inside an alias keys from the content of its anchor": {
			input: stringtest.LinesLF("base: &base", "  x:", "    y: 1 # y", "m: *base"),
			path:  paths.Doc().Child("m").Child("x"),
			want:  yaml.CommentMap{"$.y": {yaml.LineComment(" y")}},
		},
		"node with an anchor": {
			input: stringtest.LinesLF("a: &a", "  b: 1 # b"),
			path:  paths.Doc().Child("a"),
			want:  yaml.CommentMap{"$.b": {yaml.LineComment(" b")}},
		},
		"node leaves out the comments of a merge key from outside it": {
			input: stringtest.LinesLF("base: &base", "  x: 1 # x", "m:", "  <<: *base", "  y: 2 # y"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.y": {yaml.LineComment(" y")}},
		},
		"node leaves out the comments of an alias to an anchor outside it": {
			input: stringtest.LinesLF("base: &base", "  y: 1 # y", "m:", "  x: *base", "  z: 2 # z"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.z": {yaml.LineComment(" z")}},
		},
		"sequence leaves out the comments of an alias to an anchor outside it": {
			input: stringtest.LinesLF("b: &b", "  k: 1 # k", "l:", "  - *b", "  - 2 # two"),
			path:  paths.Doc().Child("l"),
			want:  yaml.CommentMap{"$[1]": {yaml.LineComment(" two")}},
		},
		"node keeps the comments of an alias to an anchor inside it": {
			input: stringtest.LinesLF("m:", "  a: &a", "    k: 1 # k", "  b: *a"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.a.k": {yaml.LineComment(" k")}},
		},
		"node leaves out a merged comment of a reference document at one of its paths": {
			// The reference comment has the key $.a.b.k, which names a node
			// of the document below $.a that holds no comment.
			input: stringtest.LinesLF("a:", "  <<: *base", "  b:", "    k: 2"),
			path:  paths.Doc().Child("a"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"a:",
				"  b: &base",
				"    k: 1 # refk",
			))},
			want: yaml.CommentMap{},
		},
		"node at an alias to a reference document": {
			input: stringtest.LinesLF("server: *base", "name: api # short"),
			path:  paths.Doc().Child("server"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"base: &base",
				"  port: 80 # http",
			))},
			want: yaml.CommentMap{"$.port": {yaml.LineComment(" http")}},
		},
		"document leaves out the comments of a merge key from a reference document": {
			input: stringtest.LinesLF("m:", "  <<: *base", "  y: 2 # y"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"base: &base",
				"  x: 1 # x",
			))},
			want: yaml.CommentMap{"$.m.y": {yaml.LineComment(" y")}},
		},
		"document of an alias to a reference document": {
			input: "*base\n",
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"base: &base",
				"  port: 80 # http",
			))},
			want: yaml.CommentMap{"$.port": {yaml.LineComment(" http")}},
		},
		"node keeps its own comment of another kind at the path of a merged comment": {
			// The reference line comment has the key $.a.b.k, where the
			// document holds a head comment.
			input: stringtest.LinesLF("a:", "  <<: *base", "  b:", "    # head", "    k: 2"),
			path:  paths.Doc().Child("a"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"a:",
				"  b: &base",
				"    k: 1 # refk",
			))},
			want: yaml.CommentMap{"$.b.k": {yaml.HeadComment(" head")}},
		},
		"node keeps its own comment of the kind of a merged comment at its path": {
			// The reference line comment has the key $.a.b.k, where the
			// document holds a line comment too.
			input: stringtest.LinesLF("a:", "  <<: *base", "  b:", "    k: 2 # mine"),
			path:  paths.Doc().Child("a"),
			source: []niceyaml.SourceOption{yamltest.References(stringtest.LinesLF(
				"a:",
				"  b: &base",
				"    k: 1 # refk",
			))},
			want: yaml.CommentMap{"$.b.k": {yaml.LineComment(" mine")}},
		},
		"node at an item leaves out the head comment of the item": {
			input: stringtest.LinesLF("items:", "  # first", "  - a # la"),
			path:  paths.Doc().Child("items").Index(0),
			want:  yaml.CommentMap{"$": {yaml.LineComment(" la")}},
		},
		"node at the last value leaves out the foot comment after it": {
			input: stringtest.LinesLF("a:", "  b: 1", "  # foot of a", "c: 2"),
			path:  paths.Doc().Child("a").Child("b"),
			want:  yaml.CommentMap{},
		},
		"document with a head and a line comment on a flow mapping": {
			input: stringtest.LinesLF("# h", "{a: 1, b: 2} # l"),
			want:  yaml.CommentMap{"$.a": {yaml.HeadComment(" h")}},
		},
		"document with a head comment on an empty flow mapping": {
			input: stringtest.LinesLF("# h", "{}"),
			want:  yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
		},
		"node with a head comment on an empty flow mapping": {
			input: stringtest.LinesLF("m:", "  # h", "  {}"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
		},
		"document with a comment after an explicit key": {
			input: stringtest.LinesLF("? a", ": # c", "  1"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
		},
		"node with a comment after an explicit key": {
			input: stringtest.LinesLF("m:", "  ? a", "  : # c", "    1"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
		},
		"document with a comment line before the colon of an explicit key": {
			input: stringtest.LinesLF("v:", "  ? j", "  # c", "  : 2"),
			want:  yaml.CommentMap{"$.v.j": {yaml.HeadComment(" c")}},
		},
		"document with a comment line before the colon of a value with a line comment": {
			input: stringtest.LinesLF("v:", "  ? j", "  # c", "  : 2 # v", "  k: 1"),
			want:  yaml.CommentMap{"$.v.j": {yaml.LineComment(" v")}},
		},
		"document with a comment line before the colon of an alias with a line comment": {
			input: stringtest.LinesLF("w: &a x", "v:", "  ? j", "  # c", "  : *a # v", "  k: 1"),
			want:  yaml.CommentMap{"$.v.j": {yaml.HeadComment(" c"), yaml.LineComment(" v")}},
		},
		"document with a head comment on a later item": {
			input: stringtest.LinesLF("- 1", "# second", "- 2"),
			want:  yaml.CommentMap{"$[1]": {yaml.HeadComment(" second")}},
		},
		"node with a head comment on a later item": {
			input: stringtest.LinesLF("l:", "  - 1", "  # second", "  - 2"),
			path:  paths.Doc().Child("l"),
			want:  yaml.CommentMap{"$[1]": {yaml.HeadComment(" second")}},
		},
		"comment lines above a later dash and below it": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash of a root sequence and below it": {
			input: stringtest.LinesLF("- 1", "# h", "-", "  # j", "  2"),
			want:  yaml.CommentMap{"$[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash of an indented sequence and below it": {
			input: stringtest.LinesLF("v:", "  - 1", "  # h", "  -", "    # j", "    2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and below its anchor": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "- &x", "  # j", "  2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and below its tag": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "- !t", "  # j", "  2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and around an anchor below it": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  &x", "  # k", "  2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j", " k")}},
		},
		"comment lines above a later dash and above an anchored flow sequence": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  &x [3]"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and above an empty flow sequence": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  []"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and above an empty flow mapping": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  {}"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and above a block sequence": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  - 2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h")}, "$.v[1][0]": {yaml.HeadComment(" j")}},
		},
		"comment lines above a later dash and above a flow sequence": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  [2]"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h")}, "$.v[1][0]": {yaml.HeadComment(" j")}},
		},
		"comment lines above a later dash and above an anchored block sequence": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "- &x", "  # j", "  - 2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h")}, "$.v[1][0]": {yaml.HeadComment(" j")}},
		},
		"comment lines above a later dash and above a block mapping": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  a: 1"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h")}, "$.v[1].a": {yaml.HeadComment(" j")}},
		},
		"comment lines above a later dash and above the anchor of a block mapping": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  &x", "  a: 1"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h", " j")}},
		},
		"comment lines above a later dash and above a flow mapping": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  {a: 1}"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h")}, "$.v[1].a": {yaml.HeadComment(" j")}},
		},
		"comment lines above a later dash with a line comment": {
			input: stringtest.LinesLF("v:", "- 1", "# h", "- 2 # i"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" h"), yaml.LineComment(" i")}},
		},
		"comment lines only below a later dash": {
			input: stringtest.LinesLF("v:", "- 1", "-", "  # j", "  2"),
			want:  yaml.CommentMap{"$.v[1]": {yaml.HeadComment(" j")}},
		},
		"comment lines above the first dash and below it": {
			input: stringtest.LinesLF("v:", "  # h", "  -", "    # i", "    1"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above the first dash of a root sequence and below it": {
			input: stringtest.LinesLF("# h", "-", "  # i", "  1"),
			want:  yaml.CommentMap{"$[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment on the first dash and comment lines below it": {
			input: stringtest.LinesLF("v:", "- # a", "  # b", "  1"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" a", " b")}},
		},
		"comment lines above the first dash and above a block mapping": {
			input: stringtest.LinesLF("v:", "  # h", "  -", "    # i", "    a: 1"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h")}, "$.v[0].a": {yaml.HeadComment(" i")}},
		},
		"comment lines above the first dash and below its anchor": {
			input: stringtest.LinesLF("v:", "  # h", "  - &z", "    # i", "    1"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a flow sequence and its first item": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  1]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a root flow sequence and its first item": {
			input: stringtest.LinesLF("# h", "[", "# i", "1]"),
			want:  yaml.CommentMap{"$[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a tagged flow sequence and its first item": {
			input: stringtest.LinesLF("v: !t", "  # h", "  [", "  # i", "  1]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a flow sequence and below the tag of its first item": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  !t", "  # i", "  1]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a flow sequence and its first flow sequence": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  [1]]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h")}, "$.v[0][0]": {yaml.HeadComment(" i")}},
		},
		"comment lines above a flow sequence and its first flow mapping": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  {a: 1}]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h")}, "$.v[0].a": {yaml.HeadComment(" i")}},
		},
		"comment lines above a flow sequence and its first empty flow sequence": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  []]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment lines above a flow sequence and its first empty flow mapping": {
			input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  {}]"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" h", " i")}},
		},
		"comment after a flow sequence and comment lines above its first item": {
			input: stringtest.LinesLF("v:", "  [", "  # i", "  1] # l"),
			want:  yaml.CommentMap{"$.v[0]": {yaml.HeadComment(" l", " i")}},
		},
		"comments after both brackets of a flow sequence": {
			input: stringtest.LinesLF("a: [ # c", "  1] # d"),
			want:  yaml.CommentMap{"$.a[0]": {yaml.HeadComment(" c", " d")}},
		},
		"document with a head comment on the first item": {
			input: stringtest.LinesLF("# first", "- 1", "- 2"),
			want:  yaml.CommentMap{"$[0]": {yaml.HeadComment(" first")}},
		},
		"node with a head comment on the first item": {
			input: stringtest.LinesLF("l:", "  # first", "  - 1", "  - 2"),
			path:  paths.Doc().Child("l"),
			want:  yaml.CommentMap{"$[0]": {yaml.HeadComment(" first")}},
		},
		"document with a foot comment of a sequence": {
			input: stringtest.LinesLF("- 1", "- 2", "# foot"),
			want:  yaml.CommentMap{"$[1]": {yaml.FootComment(" foot")}},
		},
		"node with a foot comment of a sequence": {
			input: stringtest.LinesLF("m:", "  l:", "    - 1", "    - 2", "    # foot", "  k: 3"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.l[1]": {yaml.FootComment(" foot")}},
		},
		"document with a foot comment of a mapping": {
			input: stringtest.LinesLF("a:", "  b: 1", "  # foot of a", "c: 2"),
			want:  yaml.CommentMap{"$.a.b": {yaml.FootComment(" foot of a")}},
		},
		"node with a foot comment of a mapping": {
			input: stringtest.LinesLF("m:", "  a:", "    b: 1", "    # foot of a", "  c: 2"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.a.b": {yaml.FootComment(" foot of a")}},
		},
		"document with a foot comment of an entry": {
			input: stringtest.LinesLF("a: 1", "# foot"),
			want:  yaml.CommentMap{"$.a": {yaml.FootComment(" foot")}},
		},
		"node with a foot comment of an entry": {
			input: stringtest.LinesLF("m:", "  a: 1", "  # foot"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.a": {yaml.FootComment(" foot")}},
		},
		"document with a head comment on the first key": {
			input: stringtest.LinesLF("# head", "a: 1", "b: 2"),
			want:  yaml.CommentMap{"$.a": {yaml.HeadComment(" head")}},
		},
		"node with a head comment on the first key": {
			input: stringtest.LinesLF("m:", "  # head", "  a: 1", "  b: 2"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.a": {yaml.HeadComment(" head")}},
		},
		"document with a head comment on a later key": {
			input: stringtest.LinesLF("a: 1", "# head b", "b: 2"),
			want:  yaml.CommentMap{"$.b": {yaml.HeadComment(" head b")}},
		},
		"node with a head comment on a later key": {
			input: stringtest.LinesLF("m:", "  a: 1", "  # head b", "  b: 2"),
			path:  paths.Doc().Child("m"),
			want:  yaml.CommentMap{"$.b": {yaml.HeadComment(" head b")}},
		},
		"document with a head comment on an anchor": {
			input: stringtest.LinesLF("# head", "&a", "b: 1"),
			want:  yaml.CommentMap{"$": {yaml.HeadComment(" head")}},
		},
		"document with an alias without an anchor": {
			input: stringtest.LinesLF("a: 1 # one", "b: *missing"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" one")}},
		},
		"document past the alias limit": {
			input: "# head\n" + yamltest.AliasLevels(7),
			want:  yaml.CommentMap{"$.a": {yaml.HeadComment(" head")}},
		},
		"document with a comment after the anchor of a mapping": {
			input: stringtest.LinesLF("base: &b # bl", "  x: 1"),
			want:  yaml.CommentMap{"$.base": {yaml.LineComment(" bl")}},
		},
		"document with a comment after an alias": {
			input: stringtest.LinesLF("- &x 1 # one", "- *x # two"),
			want: yaml.CommentMap{
				"$[0]": {yaml.LineComment(" one")},
				"$[1]": {yaml.LineComment(" two")},
			},
		},
		"document with a comment on a value under a null tag": {
			input: "a: !!null x # l\n",
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" l")}},
		},
		"document with a comment on the bracket of a flow sequence and comment lines above its first item": {
			input: "a: [ # x\n  # h\n  1]\n",
			want:  yaml.CommentMap{"$.a[0]": {yaml.HeadComment(" x", " h")}},
		},
		"document with two line comments at the path of a key": {
			input: stringtest.LinesLF("a: # x", "  &y # z", "  b: 1"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
		},
		"document with a comment after a flow mapping below a commented key": {
			input: stringtest.LinesLF("a: # k", "  {b: 1} # l"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" k")}},
		},
		"document with a comment after a scalar below a commented key": {
			input: stringtest.LinesLF("a: # k", "  v # l"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" k")}},
		},
		"document with comments after an anchor name and after its value": {
			input: stringtest.LinesLF("a: &x # l", "  b # v"),
			want:  yaml.CommentMap{"$.a": {yaml.LineComment(" l")}},
		},
		"document with a comment on the line of a merged flow mapping": {
			input: stringtest.LinesLF("a: &a", "  x: 1", "m:", "  <<: {z: 1} # c"),
			want:  yaml.CommentMap{},
		},
		"document with a comment above an item of a merged sequence": {
			input: stringtest.LinesLF("a: &a", "  x: 1", "m:", "  <<:", "    # h", "    - *a"),
			want:  yaml.CommentMap{},
		},
		"document with a comment on the line of a merged sequence": {
			input: stringtest.LinesLF("a: &a {x: 1}", "b: &b {y: 1}", "m:", "  <<: [*a, *b] # c"),
			want:  yaml.CommentMap{},
		},
		"document with comments of a merge key and its entries": {
			input: stringtest.LinesLF(
				"m:",
				"  # hm",
				"  <<: &q # anchor",
				"    # hz",
				"    z: 1 # lz",
				"  # foot",
			),
			want: yaml.CommentMap{
				"$.m.<<":   {yaml.HeadComment(" hm"), yaml.FootComment(" foot")},
				"$.m.<<.z": {yaml.HeadComment(" hz"), yaml.LineComment(" lz")},
			},
		},
		"document with comments of the entries of a merged sequence": {
			input: stringtest.LinesLF("m:", "  <<:", "    - z: 1 # lz", "    # hw", "    - w: 2"),
			want:  yaml.CommentMap{"$.m.<<[0].z": {yaml.LineComment(" lz")}},
		},
		"document without comments": {
			input: "name: api\n",
			want:  yaml.CommentMap{},
		},
		"empty document": {
			input: "",
			want:  yaml.CommentMap{},
		},
		"document of comments": {
			input: "# note\n",
			want:  yaml.CommentMap{},
		},
		"null": {
			input: "~ # none\n",
			want:  yaml.CommentMap{"$": {yaml.LineComment(" none")}},
		},
		"key with a bracket in quotes": {
			// The String of the YAMLPath of this key prints $.m.a[0
			// without quotes, so it does not give the map key.
			input: stringtest.LinesLF("m:", `  "a[0": 1 # c`),
			want:  yaml.CommentMap{"$.m.'a[0'": {yaml.LineComment(" c")}},
		},
		"comment inside a flow collection key beside a key that it holds": {
			input: stringtest.LinesLF("{? {a: b # c", "}: d, a: e}"),
			want:  yaml.CommentMap{"$.?.a": {yaml.LineComment(" c")}},
		},
		"comment inside a flow sequence key": {
			input: stringtest.LinesLF("{? [a # c", "]: d, x: e}"),
			want:  yaml.CommentMap{"$.?[0]": {yaml.LineComment(" c")}},
		},
		"comment of a flow mapping entry without a colon": {
			input: stringtest.LinesLF("m: {a # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m.a": {yaml.LineComment(" c")}},
		},
		"comment of a flow mapping entry without a colon below a comment of the mapping": {
			input: stringtest.LinesLF("m: # top", "  {a # c", "  , b: c}"),
			want: yaml.CommentMap{
				"$.m":   {yaml.LineComment(" top")},
				"$.m.a": {yaml.LineComment(" c")},
			},
		},
		"comment of a tagged flow mapping entry without a colon": {
			input: stringtest.LinesLF("m: {!!str a # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m.a": {yaml.LineComment(" c")}},
		},
		"comment of an anchored flow mapping entry without a colon": {
			input: stringtest.LinesLF("m: {&y a # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m.a": {yaml.LineComment(" c")}},
		},
		"comment after the anchor of a flow mapping entry without a colon": {
			input: stringtest.LinesLF("m: {&x # l", "  a, b: c}"),
			want:  yaml.CommentMap{"$.m.a": {yaml.LineComment(" l")}},
		},
		"comment of a flow mapping entry of only a tag without a colon": {
			input: stringtest.LinesLF("m: {!!int # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m.0": {yaml.LineComment(" c")}},
		},
		"comment of a flow mapping entry of an alias without a colon": {
			input: stringtest.LinesLF("x: &x 1", "m: {*x # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m": {yaml.LineComment(" c")}},
		},
		"comment above a flow mapping entry of an alias without a colon": {
			input: stringtest.LinesLF("x: &x 1", "m: {a, # c", "  *x, b: c}"),
			want:  yaml.CommentMap{"$.m.": {yaml.HeadComment(" c")}},
		},
		"comment above a flow mapping entry without a colon": {
			input: stringtest.LinesLF("m: {a, # h", "  b, x: y}"),
			want:  yaml.CommentMap{"$.m.b": {yaml.HeadComment(" h")}},
		},
		"comment of a flow mapping entry with an empty key without a colon": {
			input: stringtest.LinesLF(`m: {"" # c`, "  , b: c}"),
			want:  yaml.CommentMap{"$.m.": {yaml.LineComment(" c")}},
		},
		"comment of a flow mapping entry of only a string tag without a colon": {
			input: stringtest.LinesLF("m: {!!str # c", "  , b: c}"),
			want:  yaml.CommentMap{"$.m.": {yaml.LineComment(" c")}},
		},
		"line comment of an empty flow mapping key": {
			input: stringtest.LinesLF("? {} # l", ": 1"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment of an empty flow mapping implicit key": {
			input: stringtest.LinesLF("{{} # l", ": 1}"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment of an anchored flow mapping key": {
			input: stringtest.LinesLF("? &x {} # l", ": 1"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment of a tagged flow mapping key": {
			input: stringtest.LinesLF("? !!map {} # l", ": 1"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment of a flow mapping key without a colon": {
			input: "? {} # l\n",
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment of a flow mapping key with an entry": {
			input: stringtest.LinesLF("? {a: b} # l", ": 1"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.LineComment(" l")}},
		},
		"line comment of a flow mapping key in a nested block mapping": {
			input: stringtest.LinesLF("m:", "  ? {} # l", "  : 1"),
			want:  yaml.CommentMap{"$.m.{}": {yaml.LineComment(" l")}},
		},
		"line comment of a flow mapping key in a nested flow mapping": {
			input: stringtest.LinesLF("m: {? {} # l", "  : 1}"),
			want:  yaml.CommentMap{"$.m.{}": {yaml.LineComment(" l")}},
		},
		"line comment of a flow mapping key in a sequence": {
			input: stringtest.LinesLF("- ? {} # l", "  : 1"),
			want:  yaml.CommentMap{"$[0].{}": {yaml.LineComment(" l")}},
		},
		"head comment of an anchored empty flow mapping key": {
			input: stringtest.LinesLF("{? &x", " # c", " {}: c}"),
			want:  yaml.CommentMap{"$.{}": {yaml.HeadComment(" c")}},
		},
		"line comments of a flow mapping key and its value": {
			input: stringtest.LinesLF("? {} # l", ": 1 # v"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comments of a flow mapping key and its colon": {
			input: stringtest.LinesLF("? {} # l", ": # c", "  1"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" c")}},
		},
		"head comments above and inside a flow mapping key": {
			input: stringtest.LinesLF("# h", "{? &x", " # c", " {}: c}"),
			want:  yaml.CommentMap{"$.{}": {yaml.HeadComment(" h")}},
		},
		"head comments of a flow mapping key and its value": {
			input: stringtest.LinesLF("{? &x", " # c", " {}:", " # d", " c}"),
			want:  yaml.CommentMap{"$.{}": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored flow mapping key": {
			input: stringtest.LinesLF("{? &x", " # c", " {a: b}: c}"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored implicit flow mapping key": {
			input: stringtest.LinesLF("{&x", "# c", "{a: b}: c}"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.HeadComment(" c")}},
		},
		"head comment of a flow mapping key after a bare question mark": {
			input: stringtest.LinesLF("{? ", "# c", " {a: b}: c}"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored flow mapping key in a flow sequence": {
			input: stringtest.LinesLF("[? &x", " # c", " {a: b}: c]"),
			want:  yaml.CommentMap{"$[0].{a: b}": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored flow sequence key": {
			input: stringtest.LinesLF("{? &x", " # c", " [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored implicit flow sequence key": {
			input: stringtest.LinesLF("{&x", "# c", "[a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored empty flow sequence key": {
			input: stringtest.LinesLF("{? &x", " # c", " []: c}"),
			want:  yaml.CommentMap{"$.'[]'": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored and tagged flow sequence key": {
			input: stringtest.LinesLF("{? &x !t", " # c", " [a, b]: c}"),
			want:  yaml.CommentMap{"$.'[a, b]'": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored flow sequence key below a key": {
			input: stringtest.LinesLF("m:", "  {? &x", "   # c", "   [a]: c}"),
			want:  yaml.CommentMap{"$.m.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment of an anchored flow sequence key of a block explicit key": {
			input: stringtest.LinesLF("? &x", "  # c", "  [a]", ": c"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment of a flow mapping key whose first key merges": {
			input: stringtest.LinesLF("- &y {a: 1}", "- {? &x", "   # c", "   {<<: *y}: c}"),
			want:  yaml.CommentMap{"$[1].'{<<: *y}'": {yaml.HeadComment(" c")}},
		},
		"head comment between the anchor and the tag of a flow sequence key": {
			input: stringtest.LinesLF("{? &x", " # c", " !t [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment between the anchor and the tag of an implicit flow sequence key": {
			input: stringtest.LinesLF("{&x", "# c", "!t [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comment between the tag and the anchor of a flow sequence key": {
			input: stringtest.LinesLF("{? !t", " # c", " &x [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c")}},
		},
		"head comments between the properties and the bracket of a flow sequence key": {
			input: stringtest.LinesLF("{? !t", " # c", " &x", " # d", " [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.HeadComment(" c", " d")}},
		},
		"head comments above an anchored flow mapping key and inside it": {
			input: stringtest.LinesLF("# h", "{? &x", " # c", " {a: b}: c}"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.HeadComment(" h")}},
		},
		"line comment after the anchor of a flow sequence key above a comment line": {
			input: stringtest.LinesLF("{? &x # l", " # c", " [a]: c}"),
			want: yaml.CommentMap{"$.'[a]'": {
				yaml.HeadComment(" c"),
				yaml.LineComment(" l"),
			}},
		},
		"head comment between the anchor and the tag of a scalar key": {
			input: stringtest.LinesLF("{? &x", " # c", " !t a: c}"),
			want:  yaml.CommentMap{"$": {yaml.HeadComment(" c")}},
		},
		"head comment between the anchor and the tag of a block explicit scalar key": {
			input: stringtest.LinesLF("- ? &x", "    # c", "    !t a", "  : c"),
			want:  yaml.CommentMap{"$[0]": {yaml.HeadComment(" c")}},
		},
		"head comment of a block sequence key below a bare question mark": {
			input: stringtest.LinesLF("?", "  # c", "  - a", ": c"),
			want:  yaml.CommentMap{"$.?[0]": {yaml.HeadComment(" c")}},
		},
		"head comment of a block mapping key below a bare question mark": {
			input: stringtest.LinesLF("?", "  # c", "  a: b", ": c"),
			want:  yaml.CommentMap{"$.?.a": {yaml.HeadComment(" c")}},
		},
		"line comment inside a flow mapping key after its entry": {
			input: stringtest.LinesLF("? {a: b # c", "  } ", ": 1"),
			want:  yaml.CommentMap{"$.?.a": {yaml.LineComment(" c")}},
		},
		"comment line after the bracket of a flow sequence key": {
			input: stringtest.LinesLF("{? [", " # c", " a]: c}"),
			want:  yaml.CommentMap{"$.?[0]": {yaml.HeadComment(" c")}},
		},
		"line comment after the tag of a key without content": {
			input: stringtest.LinesLF("{? !t # l", " : b}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a key without content": {
			input: stringtest.LinesLF("{? &x # l", " : b}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a key without content in a flow sequence": {
			input: stringtest.LinesLF("[? &x # l", " : b]"),
			want:  yaml.CommentMap{"$[0].null": {yaml.LineComment(" l")}},
		},
		"line comment after the tag of a key without content or colon": {
			input: stringtest.LinesLF("{? !t # l", "}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comment after the tag of a key without content or colon in a flow sequence": {
			input: stringtest.LinesLF("[? !t # l", " ]"),
			want:  yaml.CommentMap{"$[0].null": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a key without content or colon": {
			input: stringtest.LinesLF("{? &x # l", "}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a key without content or colon in a flow sequence": {
			input: stringtest.LinesLF("[? &x # l", " ]"),
			want:  yaml.CommentMap{"$[0].null": {yaml.LineComment(" l")}},
		},
		"line comments after the anchor of a key without content and on its value": {
			input: stringtest.LinesLF("{? &x # l", " : b # v", "}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comments after the tag of a key without content and on its value": {
			input: stringtest.LinesLF("{? !t # l", " : b # v", "}"),
			want:  yaml.CommentMap{"$.null": {yaml.LineComment(" l")}},
		},
		"line comments after the anchor of a key without content and on its value in a flow sequence": {
			input: stringtest.LinesLF("[? &x # l", " : b # v", "]"),
			want:  yaml.CommentMap{"$[0].null": {yaml.LineComment(" l")}},
		},
		"line comments after the anchor of a flow sequence key and on its value": {
			input: stringtest.LinesLF("{? &x # l", " [a]: c # v", "}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a flow mapping key": {
			input: stringtest.LinesLF("{? &x # l", " {a: b}: c}"),
			want:  yaml.CommentMap{"$.{a: b}": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of an empty flow mapping key": {
			input: stringtest.LinesLF("{? &x # l", " {}: c}"),
			want:  yaml.CommentMap{"$.{}": {yaml.LineComment(" l")}},
		},
		"line comment after the anchor of a flow sequence key": {
			input: stringtest.LinesLF("{? &x # l", " [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.LineComment(" l")}},
		},
		"line comment after the tag of a flow sequence key": {
			input: stringtest.LinesLF("{? !t # l", " [a]: c}"),
			want:  yaml.CommentMap{"$.'[a]'": {yaml.LineComment(" l")}},
		},
		"line comment after the int tag of a key without content": {
			input: stringtest.LinesLF("{? !!int # l", " : b}"),
			want:  yaml.CommentMap{"$.0": {yaml.LineComment(" l")}},
		},
		"line comment after the str tag of a key without content": {
			input: stringtest.LinesLF("{? !!str # l", " : b}"),
			want:  yaml.CommentMap{"$.": {yaml.LineComment(" l")}},
		},
		"line comment after the binary tag of a key without content": {
			input: stringtest.LinesLF("{? !!binary # l", " : b}"),
			want:  yaml.CommentMap{"$.": {yaml.LineComment(" l")}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.source...), tc.path)

			got, err := n.YAMLComments(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	doc := yamltest.FirstDocument(t, input)

	t.Run("the encoder writes the comments back", func(t *testing.T) {
		t.Parallel()

		type service struct {
			Items map[string]map[string]string `yaml:"items"`
			Name  string                       `yaml:"name"`
		}

		got, err := doc.Decode[service](t.Context())
		require.NoError(t, err)

		comments, err := doc.YAMLComments(t.Context())
		require.NoError(t, err)

		got.Name = "web"

		out, err := encoder.Marshal(t.Context(), got, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF(
			"items:",
			"  # The first item.",
			"  a:",
			"    name: x",
			"# The name of the service.",
			"name: web # short",
		), string(out))
	})

	t.Run("the encoder writes the comment of a flow mapping entry without a colon back", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, stringtest.LinesLF("m: {a # c", "  , b: c}"))

		got, err := n.Decode[yaml.MapSlice](t.Context(), niceyaml.WithYAMLOrderedMaps(true))
		require.NoError(t, err)

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		out, err := encoder.Marshal(t.Context(), got, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF(
			"m:",
			"  a: null # c",
			"  b: c",
		), string(out))
	})

	t.Run("the encoder writes the head comment of an empty root mapping back", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, stringtest.LinesLF("# h", "{}"))

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		out, err := encoder.Marshal(t.Context(), map[string]any{}, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("# h", "{}"), string(out))
	})

	t.Run("the encoder writes the head comment of a flow root mapping back", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, stringtest.LinesLF("# c", "{a: 1, b: 2}"))

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		var got any

		require.NoError(t, n.DecodeInto(t.Context(), &got))

		out, err := encoder.Marshal(t.Context(), got, encoder.WithFlow(true), encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("# c", "{a: 1, b: 2}"), string(out))
	})

	t.Run("the encoder writes the line comment of a flow root mapping above a block mapping", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, "{a: 1} # l\n")

		var got map[string]any

		require.NoError(t, n.DecodeInto(t.Context(), &got))

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		out, err := encoder.Marshal(t.Context(), got, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("# l", "a: 1"), string(out))
	})

	t.Run("the encoder writes the head comment of a flow root sequence back", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, stringtest.LinesLF("# h", "[1, 2]"))

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		var got any

		require.NoError(t, n.DecodeInto(t.Context(), &got))

		out, err := encoder.Marshal(t.Context(), got, encoder.WithFlow(true), encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF("# h", "[1, 2]"), string(out))
	})

	t.Run("the encoder writes the head comment of a root scalar back", func(t *testing.T) {
		t.Parallel()

		// The decode drops the quotes and the tag of the scalar.
		roundTrips := map[string]struct {
			input string
			want  string
		}{
			"plain scalar": {
				input: stringtest.LinesLF("# h", "x"),
				want:  stringtest.LinesLF("# h", "x"),
			},
			"null": {
				input: stringtest.LinesLF("# h", "null"),
				want:  stringtest.LinesLF("# h", "null"),
			},
			"quoted scalar": {
				input: stringtest.LinesLF("# h", `"x"`),
				want:  stringtest.LinesLF("# h", "x"),
			},
			"scalar with a tag": {
				input: stringtest.LinesLF("# h", "!t x"),
				want:  stringtest.LinesLF("# h", "x"),
			},
			"scalar with an anchor": {
				input: stringtest.LinesLF("# h", "&a x"),
				want:  stringtest.LinesLF("# h", "x"),
			},
		}

		for name, tc := range roundTrips {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				n := yamltest.FirstDocument(t, tc.input)

				comments, err := n.YAMLComments(t.Context())
				require.NoError(t, err)

				got, err := n.Decode[any](t.Context())
				require.NoError(t, err)

				out, err := encoder.Marshal(t.Context(), got, encoder.WithYAMLComments(comments))
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(out))
			})
		}
	})

	t.Run("the encoder writes the comments of a scoped node back", func(t *testing.T) {
		t.Parallel()

		n := yamltest.At(t, yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: 1 # root a",
			"b:",
			"  a: 2 # inner a",
			"  b: {a: 3} # deep",
		)), paths.Doc().Child("b"))

		got, err := n.Decode[yaml.MapSlice](t.Context(), niceyaml.WithYAMLOrderedMaps(true))
		require.NoError(t, err)

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)

		out, err := encoder.Marshal(t.Context(), got, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF(
			"a: 2 # inner a",
			"b: # deep",
			"  a: 3",
		), string(out))
	})

	t.Run("the encoder drops the comments of removed values", func(t *testing.T) {
		t.Parallel()

		type database struct {
			Host string `yaml:"host"`
		}

		type config struct {
			Opts  map[string]string `yaml:"opts"`
			DB    *database         `yaml:"db"`
			Hosts []string          `yaml:"hosts"`
		}

		cfgDoc := yamltest.FirstDocument(t, stringtest.Input(`
			hosts: # the hosts
			  - a.example # primary
			  - b.example # standby
			opts:
			  tls: on # required
			  old: x # legacy
			db:
			  host: db.example # internal
		`))

		tcs := map[string]struct {
			change func(cfg *config)
			want   string
		}{
			"list item": {
				change: func(cfg *config) { cfg.Hosts = cfg.Hosts[:1] },
				want: stringtest.LinesLF(
					"opts:",
					"  old: x # legacy",
					`  tls: "on" # required`,
					"db:",
					"  host: db.example # internal",
					"hosts: # the hosts",
					"- a.example # primary",
				),
			},
			"list": {
				change: func(cfg *config) { cfg.Hosts = nil },
				want: stringtest.LinesLF(
					"opts:",
					"  old: x # legacy",
					`  tls: "on" # required`,
					"db:",
					"  host: db.example # internal",
					"hosts: [] # the hosts",
				),
			},
			"map entry": {
				change: func(cfg *config) { delete(cfg.Opts, "old") },
				want: stringtest.LinesLF(
					"opts:",
					`  tls: "on" # required`,
					"db:",
					"  host: db.example # internal",
					"hosts: # the hosts",
					"- a.example # primary",
					"- b.example # standby",
				),
			},
			"section": {
				change: func(cfg *config) { cfg.DB = nil },
				want: stringtest.LinesLF(
					"opts:",
					"  old: x # legacy",
					`  tls: "on" # required`,
					"db: null",
					"hosts: # the hosts",
					"- a.example # primary",
					"- b.example # standby",
				),
			},
			"an index path stays at its position": {
				// The comment of the first item goes to the item that
				// takes its place.
				change: func(cfg *config) { cfg.Hosts = cfg.Hosts[1:] },
				want: stringtest.LinesLF(
					"opts:",
					"  old: x # legacy",
					`  tls: "on" # required`,
					"db:",
					"  host: db.example # internal",
					"hosts: # the hosts",
					"- b.example # primary",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				cfg, err := cfgDoc.Decode[config](t.Context())
				require.NoError(t, err)

				comments, err := cfgDoc.YAMLComments(t.Context())
				require.NoError(t, err)

				tc.change(&cfg)

				out, err := encoder.Marshal(t.Context(), cfg, encoder.WithYAMLComments(comments))
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(out))
			})
		}
	})

	t.Run("the encoder writes back the comments of a decode", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  string
		}{
			"comment lines above a later dash and below it": {
				input: stringtest.LinesLF("v:", "- 1", "# h", "-", "  # j", "  2"),
				want:  "v:\n- 1\n# h\n# j\n- 2\n",
			},
			"comment lines above a later dash and below its anchor": {
				input: stringtest.LinesLF("v:", "- 1", "# h", "- &x", "  # j", "  2"),
				want:  "v:\n- 1\n# h\n# j\n- 2\n",
			},
			"comment lines above a flow sequence and its first item": {
				input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  1]"),
				want:  "v:\n# h\n# i\n- 1\n",
			},
			"comment lines above a root flow sequence and its first item": {
				input: stringtest.LinesLF("# h", "[", "# i", "1]"),
				want:  "# h\n# i\n- 1\n",
			},
			"comment lines above a flow sequence and its first empty flow sequence": {
				input: stringtest.LinesLF("v:", "  # h", "  [", "  # i", "  []]"),
				want:  "v:\n# h\n# i\n- []\n",
			},
			"comment lines above the first dash and below it": {
				input: stringtest.LinesLF("v:", "  # h", "  -", "    # i", "    1"),
				want:  "v:\n# h\n# i\n- 1\n",
			},
			"comment on the first dash and comment lines below it": {
				input: stringtest.LinesLF("v:", "- # a", "  # b", "  1"),
				want:  "v:\n# a\n# b\n- 1\n",
			},
			"tag of a key without content": {
				input: stringtest.LinesLF("{? !t # l", " : b}"),
				want:  "\"null\": b # l\n",
			},
			"anchor of a key without content": {
				input: stringtest.LinesLF("{? &x # l", " : b}"),
				want:  "\"null\": b # l\n",
			},
			"anchor of a key without content in a flow sequence": {
				input: stringtest.LinesLF("[? &x # l", " : b]"),
				want:  "- \"null\": b # l\n",
			},
			"tag of a key without content or colon": {
				input: stringtest.LinesLF("{? !t # l", "}"),
				want:  "\"null\": null # l\n",
			},
			"anchor of a key without content or colon": {
				input: stringtest.LinesLF("{? &x # l", "}"),
				want:  "\"null\": null # l\n",
			},
			"tag of a key without content or colon in a flow sequence": {
				input: stringtest.LinesLF("[? !t # l", " ]"),
				want:  "- \"null\": null # l\n",
			},
			"anchor of a key without content or colon in a flow sequence": {
				input: stringtest.LinesLF("[? &x # l", " ]"),
				want:  "- \"null\": null # l\n",
			},
			"anchor of a key without content above a commented value": {
				input: stringtest.LinesLF("{? &x # l", " : b # v", "}"),
				want:  "\"null\": b # l\n",
			},
			"tag of a key without content above a commented value": {
				input: stringtest.LinesLF("{? !t # l", " : b # v", "}"),
				want:  "\"null\": b # l\n",
			},
			"anchor of a flow sequence key": {
				input: stringtest.LinesLF("{? &x # l", " [a]: c}"),
				want:  "\"[a]\": c # l\n",
			},
			"tag of a flow sequence key": {
				input: stringtest.LinesLF("{? !t # l", " [a]: c}"),
				want:  "\"[a]\": c # l\n",
			},
			"int tag of a key without content": {
				input: stringtest.LinesLF("{? !!int # l", " : b}"),
				want:  "\"0\": b # l\n",
			},
			"comment line above an anchored flow sequence key": {
				input: stringtest.LinesLF("{? &x", " # c", " [a]: c}"),
				want:  "# c\n\"[a]\": c\n",
			},
			"comment line above an anchored implicit flow sequence key": {
				input: stringtest.LinesLF("{&x", "# c", "[a]: c}"),
				want:  "# c\n\"[a]\": c\n",
			},
			"comment line above an anchored empty flow sequence key": {
				input: stringtest.LinesLF("{? &x", " # c", " []: c}"),
				want:  "# c\n\"[]\": c\n",
			},
			"comment line above an anchored flow sequence key below a key": {
				input: stringtest.LinesLF("m:", "  {? &x", "   # c", "   [a]: c}"),
				want:  "m:\n  # c\n  \"[a]\": c\n",
			},
			"comment line above an anchored flow sequence key of a block explicit key": {
				input: stringtest.LinesLF("? &x", "  # c", "  [a]", ": c"),
				want:  "# c\n\"[a]\": c\n",
			},
			"comment line between the anchor and the tag of a flow sequence key": {
				input: stringtest.LinesLF("{? &x", " # c", " !t [a]: c}"),
				want:  "# c\n\"[a]\": c\n",
			},
			"comment lines between the properties and the bracket of a flow sequence key": {
				input: stringtest.LinesLF("{? !t", " # c", " &x", " # d", " [a]: c}"),
				want:  "# c\n# d\n\"[a]\": c\n",
			},
			"comment after a flow mapping below a commented key": {
				input: stringtest.LinesLF("a: # k", "  {b: 1} # l"),
				want:  "a: # k\n  b: 1\n",
			},
			"comments after both brackets of a flow sequence": {
				input: stringtest.LinesLF("a: [ # c", "  1] # d"),
				want:  "a:\n# c\n# d\n- 1\n",
			},
			"line comment after the tag of a root block sequence": {
				input: stringtest.LinesLF("!!seq # l", "- 1"),
				want:  stringtest.LinesLF("# l", "- 1"),
			},
			"line comment after the anchor of a root block sequence": {
				input: stringtest.LinesLF("&x # l", "- 1"),
				want:  stringtest.LinesLF("# l", "- 1"),
			},
			"line comment after the tag of a block sequence in a block sequence": {
				input: stringtest.LinesLF("- !!seq # l", "  - 1"),
				want:  "- # l\n  - 1\n",
			},
			"line comment after the anchor of a block sequence in a block sequence": {
				input: stringtest.LinesLF("- &x # l", "  - 1"),
				want:  "- # l\n  - 1\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				n := yamltest.FirstDocument(t, tc.input)

				v, err := n.Decode[any](t.Context())
				require.NoError(t, err)

				comments, err := n.YAMLComments(t.Context())
				require.NoError(t, err)

				out, err := encoder.Marshal(t.Context(), v, encoder.WithYAMLComments(comments))
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(out))
			})
		}
	})

	t.Run("the encoder drops the line comment of an anchored block", func(t *testing.T) {
		t.Parallel()

		type shared struct {
			Name string `yaml:"name"`
		}

		type config struct {
			A *shared `yaml:"a,anchor"`
			B string  `yaml:"b"`
		}

		cfgDoc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: # the a block",
			"  name: x",
			"b: y # bee",
		))

		cfg, err := cfgDoc.Decode[config](t.Context())
		require.NoError(t, err)

		comments, err := cfgDoc.YAMLComments(t.Context())
		require.NoError(t, err)

		out, err := encoder.Marshal(t.Context(), cfg, encoder.WithYAMLComments(comments))
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF(
			"a: &a",
			"  name: x",
			`b: "y" # bee`,
		), string(out))
	})

	t.Run("each call returns a map of its own", func(t *testing.T) {
		t.Parallel()

		first, err := doc.YAMLComments(t.Context())
		require.NoError(t, err)

		clear(first)

		second, err := doc.YAMLComments(t.Context())
		require.NoError(t, err)
		assert.Equal(t, want, second)
	})

	t.Run("one Node serves several calls at once", func(t *testing.T) {
		t.Parallel()

		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				got, err := doc.YAMLComments(t.Context())
				if assert.NoError(t, err) {
					assert.Equal(t, want, got)
				}
			})
		}

		wg.Wait()
	})
}

func TestNode_YAMLComments_Errors(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err    error
		input  string
		source []niceyaml.SourceOption
	}{
		"document that did not parse": {
			input: "a: 1 # one\nb: [\n",
			err:   niceyaml.ErrSyntax,
		},
		"reference document that did not parse": {
			input:  "a: 1 # one\n",
			source: []niceyaml.SourceOption{yamltest.References("b: [\n")},
			err:    niceyaml.ErrSyntax,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(tc.input, tc.source...), 1)[0]

			got, err := doc.YAMLComments(t.Context())
			require.ErrorIs(t, err, tc.err)
			assert.Nil(t, got)
		})
	}

	t.Run("context that has ended", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		got, err := yamltest.FirstDocument(t, "a: 1 # one\n").YAMLComments(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, got)
	})
}

// rawText is a value that decodes itself from the text go-yaml hands it.
type rawText struct {
	text string
}

func (r *rawText) UnmarshalYAML(data []byte) error {
	r.text = string(data)

	return nil
}

// nodeText is a value that decodes itself from the node go-yaml hands it,
// and keeps that node and its text.
type nodeText struct {
	node ast.Node
	text string
}

func (n *nodeText) UnmarshalYAML(node ast.Node) error {
	n.node, n.text = node, node.String()

	return nil
}

// echoingUnmarshaler reports errUnmarshal with the text go-yaml hands it,
// so the message of the decode quotes that text.
type echoingUnmarshaler struct{}

func (*echoingUnmarshaler) UnmarshalYAML(data []byte) error {
	return fmt.Errorf("%w: %q", errUnmarshal, data)
}

func TestDocument_Decode_ReusedAnchorNames(t *testing.T) {
	t.Parallel()

	t.Run("alias reads the anchor it refers to", func(t *testing.T) {
		t.Parallel()

		sibling := stringtest.LinesLF(
			"outer: &o",
			"  one: &y 1",
			"  two: &x {d: *y}",
			"use:",
			"  v: *x",
		)

		// Each alias reads the anchor of its name defined last before it,
		// as a path through the alias resolves, even when the node defines
		// the name again after the alias.
		tcs := map[string]struct {
			input string
			path  paths.Path
			want  any
		}{
			"alias beside text spelled like a name with a count in brackets": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"c: x [1]",
					"d: *x",
				),
				want: map[string]any{"a": uint64(1), "b": uint64(2), "c": "x [1]", "d": uint64(2)},
			},
			"failure in an anchor a later one hides": {
				input: stringtest.LinesLF(
					"a: &x !!bool nope",
					"b: &x 1",
					"c:",
					"  d: *x",
				),
				path: paths.Current().Child("c"),
				want: map[string]any{"d": uint64(1)},
			},
			"sequence redefines the name after the alias": {
				input: stringtest.LinesLF(
					"x0: &x 1",
					"l:",
					"  - *x",
					"  - &x 2",
				),
				path: paths.Current().Child("l"),
				want: []any{uint64(1), uint64(2)},
			},
			"mapping redefines the name after the alias": {
				input: stringtest.LinesLF(
					"b: &x 2",
					"d:",
					"  e: *x",
					"  f: &x 3",
				),
				path: paths.Current().Child("d"),
				want: map[string]any{"e": uint64(2), "f": uint64(3)},
			},
			"aliases before and after the redefinition": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b:",
					"  c: *x",
					"  d: &x 2",
					"  e: *x",
				),
				path: paths.Current().Child("b"),
				want: map[string]any{"c": uint64(1), "d": uint64(2), "e": uint64(2)},
			},
			"sequence aliases before and after the redefinition": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b:",
					"  - *x",
					"  - &x 2",
					"  - *x",
				),
				path: paths.Current().Child("b"),
				want: []any{uint64(1), uint64(2), uint64(2)},
			},
			"each element reads the anchor before it": {
				input: stringtest.LinesLF(
					"items:",
					"  - &x {a: 1}",
					"  - {b: *x}",
					"  - &x {a: 2}",
					"  - {b: *x}",
				),
				path: paths.Current().Child("items").Index(1),
				want: map[string]any{"b": map[string]any{"a": uint64(1)}},
			},
			"merge key that records an anchor again": {
				input: stringtest.LinesLF(
					"m: &m {k: &b 1}",
					"b: &b 2",
					"q: {<<: *m}",
					"node:",
					"  p: *b",
					"  r: *b",
				),
				path: paths.Current().Child("node"),
				want: map[string]any{"p": uint64(1), "r": uint64(1)},
			},
			"whole document with an alias to a sibling in an anchor": {
				input: sibling,
				want: map[string]any{
					"outer": map[string]any{
						"one": uint64(1),
						"two": map[string]any{"d": uint64(1)},
					},
					"use": map[string]any{"v": map[string]any{"d": uint64(1)}},
				},
			},
			"node with an alias to a sibling in an anchor": {
				input: sibling,
				path:  paths.Current().Child("use"),
				want:  map[string]any{"v": map[string]any{"d": uint64(1)}},
			},
			"node with an alias to a redefined sibling in an anchor": {
				input: stringtest.LinesLF(
					"d: &x",
					"  &y b: &x {q: *x}",
					"  a: &x",
					"    d: *y",
					"c:",
					"  <<: *x",
					"  b: *x",
					"a:",
					"  a: [*y, &y 5, *x]",
				),
				path: paths.Current().Child("a"),
				want: map[string]any{
					"a": []any{"b", uint64(5), map[string]any{"d": "b"}},
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := yamltest.AtOrSelf(t, dd, tc.path).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				var scoped any

				err = yamltest.AtOrSelf(t, dd, tc.path).DecodeInto(t.Context(), &scoped)
				require.NoError(t, err)
				assert.Equal(t, tc.want, scoped)
			})
		}
	})

	t.Run("typed decode reads the anchor the alias refers to", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"x0: &x 1",
			"l:",
			"  - *x",
			"  - &x 2",
		))

		list, err := yamltest.At(t, dd, paths.Current().Child("l")).Decode[[]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2}, list)

		type inner struct {
			E int `yaml:"e"`
			F int `yaml:"f"`
		}

		type outer struct {
			D inner `yaml:"d"`
		}

		// The struct has no field for b, so the decode reads the anchor of
		// b only for the alias under d.
		dd = yamltest.FirstDocument(t, stringtest.LinesLF(
			"b: &x 2",
			"d:",
			"  e: *x",
			"  f: &x 3",
		))

		got, err := dd.Decode[outer](t.Context())
		require.NoError(t, err)
		assert.Equal(t, outer{D: inner{E: 2, F: 3}}, got)
	})

	t.Run("typed decode of an anchor reads the anchors of its definition", func(t *testing.T) {
		t.Parallel()

		type base struct {
			Image string `yaml:"image"`
		}

		type svc struct {
			Web     base   `yaml:"web"`
			Sidecar string `yaml:"sidecar"`
		}

		// The alias inside base reads the first img, while the sidecar
		// reads the second.
		dd := yamltest.FirstDocument(t, stringtest.Input(`
			image: &img nginx:1.0
			base: &base
			  image: *img
			image2: &img nginx:2.0
			svc:
			  web: *base
			  sidecar: *img
		`))

		got, err := yamltest.At(t, dd, paths.Current().Child("svc")).Decode[svc](t.Context())
		require.NoError(t, err)
		assert.Equal(t, svc{Web: base{Image: "nginx:1.0"}, Sidecar: "nginx:2.0"}, got)
	})

	t.Run("failure in an anchor the node reads fails the decode", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			err   string
		}{
			"anchor the node reads": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x !!bool nope",
					"c:",
					"  d: *x",
				),
				err: `2:14: $.b: cannot convert "nope" to boolean`,
			},
			"anchor another anchor reads": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"m: &m {k: *x}",
					"b: &x !!bool nope",
					"c:",
					"  d: *x",
					"  e: *m",
				),
				err: `3:14: $.b: cannot convert "nope" to boolean`,
			},
			"anchor read before a later redefinition": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x !!bool nope",
					"m: &m {k: *x}",
					"z: &x 2",
					"c:",
					"  e: *m",
					"  f: *x",
				),
				err: `2:14: $.b: cannot convert "nope" to boolean`,
			},
			"anchor with an alias to nothing": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x [*nope]",
					"c:",
					"  d: *x",
				),
				err: `2:8: $.b[0]: could not find alias "nope"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				_, err := dd.Decode[any](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				_, err = yamltest.At(t, dd, paths.Current().Child("c")).Decode[any](t.Context())
				require.EqualError(t, err, tc.err)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			})
		}
	})

	t.Run("failure in an anchor around the anchor the node reads", func(t *testing.T) {
		t.Parallel()

		// The decode of c reads the anchor i alone, and not the anchor o
		// around it.
		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"q: &i 0",
			"o: &o {bad: !!bool nope, i: &i 1}",
			"c:",
			"  d: *i",
		))

		_, err := dd.Decode[any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		got, err := yamltest.At(t, dd, paths.Current().Child("c")).Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"d": uint64(1)}, got)
	})

	t.Run("quoted name spelled like a name with a count in brackets", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  any
			err   string
		}{
			"alias reads the anchor it refers to": {
				input: stringtest.LinesLF(
					"b: &x {q: 2}",
					`a: &"x [1]" {p: 1}`,
					"e: *x",
					"c: &x {q: 3}",
				),
				want: map[string]any{
					"a": map[string]any{"p": uint64(1)},
					"b": map[string]any{"q": uint64(2)},
					"c": map[string]any{"q": uint64(3)},
					"e": map[string]any{"q": uint64(2)},
				},
			},
			"alias of a quoted name reads its anchor": {
				input: stringtest.LinesLF(
					`a: &"x [1]" 1`,
					"b: &x 2",
					"c: &x 3",
					`d: *"x [1]"`,
				),
				want: map[string]any{
					"a": uint64(1),
					"b": uint64(2),
					"c": uint64(3),
					"d": uint64(1),
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := dd.Decode[any](t.Context())
				if tc.err != "" {
					require.EqualError(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("text spelled like a name with a count in brackets", func(t *testing.T) {
		t.Parallel()

		type config struct {
			C echoingUnmarshaler `yaml:"c"`
			A int                `yaml:"a"`
			B int                `yaml:"b"`
			D time.Duration      `yaml:"d"`
		}

		// Two anchors share the name x, and each message quotes the text
		// as the document spells it. The error of a value that decodes
		// itself keeps that text at the path of the value.
		tcs := map[string]struct {
			input string
			err   string
		}{
			"unknown key": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					`"x [1]": 3`,
				),
				err: `3:1: $.'x [1]'~: unknown field "x [1]"`,
			},
			"invalid duration": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"d: x [2]",
				),
				err: `3:4: $.d: time: invalid duration "x [2]"`,
			},
			"escaped value": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					`d: "x\x20[1]"`,
				),
				err: `3:4: $.d: time: invalid duration "x [1]"`,
			},
			"folded value": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"d: x",
					"  [1]",
				),
				err: `3:4: $.d: time: invalid duration "x [1]"`,
			},
			"unmarshaler text": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"c: x [1]",
				),
				err: `3:4: $.c: unmarshaler rejected the value: "x [1]\n"`,
			},
			"unmarshaler text across tokens": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"c: !x [1]",
				),
				err: `3:1: $.c: unmarshaler rejected the value: "!x [1]\n"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				_, err := dd.Decode[config](t.Context(), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
				require.EqualError(t, err, tc.err)
			})
		}
	})

	t.Run("later document after a folded node", func(t *testing.T) {
		t.Parallel()

		// The comment after the "..." marker parses to a node of its own,
		// so the second document is the third node of the file.
		input := stringtest.LinesLF(
			"a: 1",
			"...",
			"# note",
			"---",
			"a: &x 1",
			"b:",
			"  - *x",
			"  - &x 2",
			"  - *x",
		)

		docs := yamltest.Documents(t, niceyaml.NewSourceFromString(input), 2)

		got, err := yamltest.At(t, docs[1], paths.Current().Child("b")).Decode[[]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2, 2}, got)
	})

	t.Run("unmarshaler text spells the anchors of the document", func(t *testing.T) {
		t.Parallel()

		type wrapper struct {
			T rawText `yaml:"t"`
		}

		input := stringtest.LinesLF(
			"a: &x 1",
			"t:",
			"  p: &x 2",
			"  q: *x",
		)

		var want wrapper

		require.NoError(t, yaml.Unmarshal([]byte(input), &want))

		// Go-yaml ends the text of the alias with the indent of the line
		// after the anchor, and niceyaml leaves that indent out.
		got, err := yamltest.FirstDocument(t, input).Decode[wrapper](t.Context())
		require.NoError(t, err)
		assert.Equal(t, strings.TrimRight(want.T.text, " "), got.T.text)
		assert.Contains(t, got.T.text, "&x 2")
	})

	t.Run("unmarshaler gets the node of the document", func(t *testing.T) {
		t.Parallel()

		type wrapper struct {
			C *nodeText `yaml:"c"`
			D *nodeText `yaml:"d"`
		}

		tcs := map[string]struct {
			input      string
			references []string
			// The text of c, and of d for a case that holds one.
			want  string
			wantD string
		}{
			"reused anchor name": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"c: [*x]",
				),
				want: "[*x]",
			},
			"anchor the node defines again": {
				input: stringtest.LinesLF(
					"a: &x 1",
					"b: &x 2",
					"c: [*x, 3]",
					"d: {p: &x 4, q: *x}",
				),
				want:  "[*x, 3]",
				wantD: "{p: &x 4, q: *x}",
			},
			"source with a reference document": {
				input:      "a: &x 1\nc: [*x]\n",
				references: []string{"r: 1\n"},
				want:       "[*x]",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references...))

				got, err := dd.Decode[wrapper](t.Context())
				require.NoError(t, err)
				require.NotNil(t, got.C)
				assert.Equal(t, tc.want, got.C.text)
				assert.Same(t, yamltest.At(t, dd, paths.Current().Child("c")).AST(), got.C.node)

				if tc.wantD != "" {
					require.NotNil(t, got.D)
					assert.Equal(t, tc.wantD, got.D.text)
					assert.Same(t, yamltest.At(t, dd, paths.Current().Child("d")).AST(), got.D.node)
				}
			})
		}
	})

	t.Run("text of a reference document spelled like a name with a count in brackets", func(t *testing.T) {
		t.Parallel()

		type config struct {
			V struct {
				A int `yaml:"a"`
			} `yaml:"v"`
			X int `yaml:"x"`
		}

		// The message quotes the key as the reference document spells it.
		ref := yamltest.References(stringtest.LinesLF(`r: &r {"x [1]": 2}`))
		dd := yamltest.FirstDocument(t, "x: &x 9\nv: *r\n", ref)

		_, err := dd.Decode[config](t.Context(), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
		require.EqualError(t, err, `2:4: $.v.'x [1]'~: unknown field "x [1]"`)
	})

	t.Run("documents of one source decode at once", func(t *testing.T) {
		t.Parallel()

		type wrapper struct {
			T rawText        `yaml:"t"`
			R int            `yaml:"r"`
			S map[string]any `yaml:"s"`
		}

		// Each document reads the alias inside its own anchor as null. The
		// documents share the tokens of one parse, which the go-yaml
		// formatter reads for rawText.
		docs := yamltest.Documents(t, niceyaml.NewSourceFromString(yamltest.GenerateLines(8, stringtest.JoinLF(
			"---",
			"a: &x %d",
			"t:",
			"  p: &x 2",
			"  q: *x",
			"r: *x",
			"s: &s {s: *s}",
		))), 8)

		var wg sync.WaitGroup

		for range 4 {
			for _, doc := range docs {
				scope := yamltest.At(t, doc, paths.Current().Child("t"))

				wg.Go(func() {
					got, err := doc.Decode[wrapper](t.Context())
					if assert.NoError(t, err) {
						assert.Equal(t, 2, got.R)
						assert.Contains(t, got.T.text, "&x 2")
						assert.Equal(t, map[string]any{"s": nil}, got.S)
					}

					scoped, err := scope.Decode[any](t.Context())
					if assert.NoError(t, err) {
						assert.Equal(t, map[string]any{"p": uint64(2), "q": uint64(2)}, scoped)
					}
				})
			}
		}

		wg.Wait()
	})

	t.Run("error names an anchor as the document does", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "a: &x 1\nb: &x {<<: *x}\n")

		_, err := dd.Decode[any](t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "loops back to anchor x")
		assert.NotContains(t, err.Error(), "[")
	})

	t.Run("error binds at the source", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"c: {k: !!bool nope}",
		))

		_, err := yamltest.At(t, dd, paths.Current().Child("c")).Decode[any](t.Context())
		require.EqualError(t, err, `3:15: $.c.k: cannot convert "nope" to boolean`)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		assert.Equal(t, 2, yamltest.RangeOf(t, yamltest.RequireSourceError(t, err)).Start.Line)
	})
}

func TestDocument_Decode_YAMLReadings(t *testing.T) {
	t.Parallel()

	// Go-yaml reads these texts otherwise, but a decode reads them as YAML
	// does.
	tcs := map[string]struct {
		input string
		want  any
	}{
		"tag that ends the text": {
			// Go-yaml drops the tag and reads null.
			input: "b: !!str",
			want:  map[string]any{"b": ""},
		},
		"tag that ends the text after a line break": {
			input: "b: !!str\n",
			want:  map[string]any{"b": ""},
		},
		"tag alone": {
			input: "!!str",
			want:  "",
		},
		"str tag on a hex integer": {
			// Go-yaml reads the resolved integer, as "1".
			input: "v: !!str 0x1\n",
			want:  map[string]any{"v": "0x1"},
		},
		"str tag on a hex integer key": {
			// Go-yaml reads the key "1".
			input: "!!str 0x1: a\n",
			want:  map[string]any{"0x1": "a"},
		},
		"tag over the first key of a mapping": {
			// Go-yaml reads the key as the string "0x10".
			input: stringtest.LinesLF("!t", "0x10: 1"),
			want:  map[string]any{"16": uint64(1)},
		},
		"anchor after a tab after a tag": {
			// Go-yaml reads the tag "!t\t&x", so it does not find the
			// anchor x.
			input: stringtest.LinesLF("a: !t\t&x 1", "b: *x"),
			want:  map[string]any{"a": "1", "b": "1"},
		},
		"scalar after a comment after a tag": {
			// Go-yaml reads the integer 1, as the comment hides the tag.
			input: "a: !t # m\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment after a tag after an anchor": {
			input: "a: &x !t # m\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after an anchor after a tag": {
			// Go-yaml reads the integer 1, as the anchor hides the tag.
			input: "a: !t &x 1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar below an anchor after a tag": {
			input: "a: !t &x\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment after an anchor after a tag": {
			input: "a: !t &x # m\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment line after a tag": {
			input: "a: !t\n  # c\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment line at column 0 after a tag": {
			input: "a: !t\n# c\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment after a non-specific tag": {
			input: "a: ! # m\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"scalar after a comment after a verbatim tag": {
			input: "a: !<tag:x> # m\n  1\n",
			want:  map[string]any{"a": "1"},
		},
		"boolean after a comment after a tag": {
			input: "a: !t # m\n  true\n",
			want:  map[string]any{"a": "true"},
		},
		"hex integer after an anchor after a tag": {
			input: "a: !t &x 0x10\n",
			want:  map[string]any{"a": "0x10"},
		},
		"null after a comment after a tag": {
			input: "a: !t # m\n  null\n",
			want:  map[string]any{"a": "null"},
		},
		"key after an anchor after a tag": {
			// Go-yaml reads the key 16, as the anchor hides the tag.
			input: "!t &x 0x10: 1\n",
			want:  map[string]any{"0x10": uint64(1)},
		},
		"scalar after a comment after a tag in a flow sequence": {
			input: "[!t # m\n 1]\n",
			want:  []any{"1"},
		},
		"scalar after a comment after a tag in a flow mapping": {
			input: "{a: !t # m\n 1}\n",
			want:  map[string]any{"a": "1"},
		},
		"block scalar header after a tab after a tag": {
			// Go-yaml reads the tag "!!str\t|" on the plain scalar x.
			input: stringtest.LinesLF("a: !!str\t|", "  x", "b: 1"),
			want:  map[string]any{"a": "x\n", "b": uint64(1)},
		},
		"value after a tab after a tag": {
			// Go-yaml reads the tag "!!int\t5" on an empty value, and nests
			// b in it.
			input: stringtest.LinesLF("a: !!int\t5", "b: 1"),
			want:  map[string]any{"a": 5, "b": uint64(1)},
		},
		"comment after a tab after a tag": {
			// Go-yaml reads the tag "!!str\t#" on the plain scalar c.
			input: "a: !!str\t# c\n",
			want:  map[string]any{"a": ""},
		},
		"value after a tab after an anchor": {
			// Go-yaml reads the anchor "x1" on an empty value, so it does
			// not find the anchor x.
			input: stringtest.LinesLF("a: &x\t1", "b: *x"),
			want:  map[string]any{"a": uint64(1), "b": uint64(1)},
		},
		"flow mapping after a tab after an anchor": {
			// Go-yaml reads the anchor "x{y:".
			input: stringtest.LinesLF("a: &x\t{y: 1}", "b: *x"),
			want:  map[string]any{"a": map[string]any{"y": uint64(1)}, "b": map[string]any{"y": uint64(1)}},
		},
		"value after a tab after an anchor in a flow sequence": {
			// Go-yaml reads the anchor "x1" on an empty item.
			input: "[&x\t1, *x]\n",
			want:  []any{uint64(1), uint64(1)},
		},
		"key after a tab after an anchor": {
			// Go-yaml reads the anchor "xa:" on the scalar 1.
			input: "&x\ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after a tab and a space after an anchor": {
			input: "&x\t a: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after a tab after an anchor in a sequence": {
			input: "- &x\ta: 1\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"key after a tab after an anchor in a flow mapping": {
			input: "{&x\ta: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"colon after a tab after an alias": {
			// Go-yaml reads the colon into the alias name "a:", so it refuses
			// the 2 after it as a value outside a mapping.
			input: stringtest.LinesLF("a: &a 1", "*a\t: 2"),
			want:  map[string]any{"a": uint64(1), "1": uint64(2)},
		},
		"colon after a tab and a space after an alias": {
			input: stringtest.LinesLF("a: &a 1", "*a\t : 2"),
			want:  map[string]any{"a": uint64(1), "1": uint64(2)},
		},
		"key after a space and a tab after an anchor": {
			input: "&x \ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after a space and tabs after an anchor": {
			input: "&x \t \ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after a space, a tab, and a space after an anchor": {
			input: "&x \t a: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after a space and a tab after an anchor in a sequence": {
			input: "- &x \ta: 1\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"key after a space and a tab after an anchor in a flow mapping": {
			input: "{&x \ta: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"value after a space and a tab after an anchor": {
			// Control: go-yaml reads the anchor x on 1 too.
			input: stringtest.LinesLF("a: &x \t1", "b: *x"),
			want:  map[string]any{"a": uint64(1), "b": uint64(1)},
		},
		"colon after a space and a tab after an alias": {
			input: stringtest.LinesLF("a: &a 1", "*a \t: 2"),
			want:  map[string]any{"a": uint64(1), "1": uint64(2)},
		},
		"key after a space and a tab after a tag": {
			input: "!!str \ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"key after two tabs after a tag": {
			input: "!!str\t\ta: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of a merge key": {
			// Go-yaml reads the string key "<<".
			input: "<<\t: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"space and a tab before the colon of a merge key": {
			input: "<< \t: {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab after the colon of a merge key": {
			// Go-yaml reads the string key "<<".
			input: "<<:\t{a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tabs before and after the colon of a merge key": {
			input: "<<\t :\t{a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of a double-quoted key": {
			// Go-yaml refuses the text as a tab used as indentation.
			input: "\"a\"\t: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of a single-quoted key": {
			input: "'a'\t: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"space and a tab before the colon of a quoted key": {
			input: "\"a\" \t: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab and a space before the colon of a quoted key": {
			input: "\"a\"\t : 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of a quoted key in a flow mapping": {
			input: "{\"a\"\t: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of an anchored quoted key": {
			input: "&x \"a\"\t: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab before the colon of a quoted key in a sequence entry": {
			input: "- \"a\"\t: 1\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"tab before the colon of a quoted key in a flow sequence": {
			input: "[\"a\"\t: 1]\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"tab before the colon of a flow sequence key": {
			// Go-yaml refuses the tab as indentation.
			input: "{[a]\t: 1}\n",
			want:  map[string]any{"[a]": uint64(1)},
		},
		"space and a tab before the colon of a flow sequence key": {
			input: "{[a] \t: 1}\n",
			want:  map[string]any{"[a]": uint64(1)},
		},
		"tab before the colon of a flow mapping key": {
			input: "{{a: b}\t: 1}\n",
			want:  map[string]any{"map[a:b]": uint64(1)},
		},
		"tab before the colon of a flow sequence key in a flow sequence": {
			input: "[[a]\t: 1]\n",
			want:  []any{map[string]any{"[a]": uint64(1)}},
		},
		"tab before the colon of a flow sequence key in a block mapping": {
			input: "[a]\t: 1\n",
			want:  map[string]any{"[a]": uint64(1)},
		},
		"key after a tab after the start of a flow mapping": {
			// Go-yaml refuses the tab as indentation.
			input: "{\tb: 2}\n",
			want:  map[string]any{"b": uint64(2)},
		},
		"key after a space and a tab after the start of a flow mapping": {
			input: "{ \tb: 2}\n",
			want:  map[string]any{"b": uint64(2)},
		},
		"key after a comma, a space, and a tab in a flow mapping": {
			input: "{a: 1, \tb: 2}\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"key after a comma and a tab in a flow mapping": {
			input: "{a: 1,\tb: 2}\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"key after a tab after the start of a flow sequence": {
			input: "[\tb: 2]\n",
			want:  []any{map[string]any{"b": uint64(2)}},
		},
		"key after a tab after a question mark in a flow sequence": {
			input: "[? \tc: d]\n",
			want:  []any{map[string]any{"c": "d"}},
		},
		"key after a tab below a comment line in a flow sequence": {
			input: "[a, # c\n\tb: 2]\n",
			want:  []any{"a", map[string]any{"b": uint64(2)}},
		},
		"key after a tab in a flow mapping as a value": {
			input: "x: {\tb: 2}\n",
			want:  map[string]any{"x": map[string]any{"b": uint64(2)}},
		},
		"colon of an empty key after a tab in a flow sequence": {
			input: "[a,\t: b]\n",
			want:  []any{"a", map[string]any{"null": "b"}},
		},
		"dash that continues a value of a flow mapping": {
			// Go-yaml cuts the "-" out of the value and refuses it.
			input: stringtest.LinesLF("{a: b", " - c}"),
			want:  map[string]any{"a": "b - c"},
		},
		"dash that continues a value of a flow mapping on a value": {
			input: stringtest.LinesLF("a: {b: c", "  - d}"),
			want:  map[string]any{"a": map[string]any{"b": "c - d"}},
		},
		"dash that continues a value of a single pair in a flow sequence": {
			input: stringtest.LinesLF("[a: b", " - c]"),
			want:  []any{map[string]any{"a": "b - c"}},
		},
		"dash that continues an integer value": {
			input: stringtest.LinesLF("{a: 1", " - 2}"),
			want:  map[string]any{"a": "1 - 2"},
		},
		"dash that continues an item of a nested flow sequence": {
			input: stringtest.LinesLF("{a: [b", " - c]}"),
			want:  map[string]any{"a": []any{"b - c"}},
		},
		"dashes that continue a value on two lines": {
			input: stringtest.LinesLF("{a: b", " - c", " - d}"),
			want:  map[string]any{"a": "b - c - d"},
		},
		"dash before a flow indicator that continues a value": {
			input: stringtest.LinesLF("{a: b", " -, c: d}"),
			want:  map[string]any{"a": "b -", "c": "d"},
		},
		"dash that continues a value after an anchor": {
			input: stringtest.LinesLF("{a: &x b", " - c, d: *x}"),
			want:  map[string]any{"a": "b - c", "d": "b - c"},
		},
		"dash that continues a value right of its key": {
			// Go-yaml reads the rest of the text into the value, with the
			// "}".
			input: stringtest.LinesLF("{a: b", "    - c}"),
			want:  map[string]any{"a": "b - c"},
		},
		"dash that continues an item right of the key of its flow sequence": {
			input: stringtest.LinesLF("x: [a, b", " - c]"),
			want:  map[string]any{"x": []any{"a", "b - c"}},
		},
		"colon before text that continues a tagged value of a flow mapping": {
			// Go-yaml cuts the value at the line and reads the ":" as the
			// indicator of a key.
			input: stringtest.LinesLF("{a: !t b", " c :d}"),
			want:  map[string]any{"a": "b c :d"},
		},
		"colon before text that continues an anchored value of a flow mapping": {
			input: stringtest.LinesLF("{a: &x b", " c :d}"),
			want:  map[string]any{"a": "b c :d"},
		},
		"colon before text that continues a value below a comment line": {
			input: stringtest.LinesLF("{a: # c", " b", " c:d}"),
			want:  map[string]any{"a": "b c:d"},
		},
		"colon before text that continues a tagged value below a comment line": {
			input: stringtest.LinesLF("{a: !t # c", " b", " c:d}"),
			want:  map[string]any{"a": "b c:d"},
		},
		"explicit key on two lines below a comment line of a flow sequence": {
			// Go-yaml reads the second line as a key of its own, so it reads
			// [{a: null, b: c}].
			input: stringtest.LinesLF("[? # c", " a", " b: c]"),
			want:  []any{map[string]any{"a b": "c"}},
		},
		"explicit key on two lines of a flow sequence in a flow mapping": {
			// Go-yaml refuses the text, and it reads the value c left of
			// the "?" as an entry without a ",".
			input: stringtest.LinesLF("{a: [? a", " b: c]}"),
			want:  map[string]any{"a": []any{map[string]any{"a b": "c"}}},
		},
		"explicit key on two lines below a comment line of a flow sequence in a flow mapping": {
			input: stringtest.LinesLF("{a: [? # c", " a", " b: c]}"),
			want:  map[string]any{"a": []any{map[string]any{"a b": "c"}}},
		},
		"explicit key on two lines of a flow sequence after a long key": {
			input: stringtest.LinesLF("ab: [? a", " b: c]"),
			want:  map[string]any{"ab": []any{map[string]any{"a b": "c"}}},
		},
		"value left of the key of a single pair": {
			// Go-yaml refuses the text.
			input: stringtest.LinesLF("[a:", "b]"),
			want:  []any{map[string]any{"a": "b"}},
		},
		"value left of the key of a single pair in a block mapping": {
			input: stringtest.LinesLF("x: [a:", "   b]"),
			want:  map[string]any{"x": []any{map[string]any{"a": "b"}}},
		},
		"tagged value at the column of the key of a single pair": {
			// Go-yaml refuses a tag at or left of the column of the key.
			input: stringtest.LinesLF("[a:", " !!str 1]"),
			want:  []any{map[string]any{"a": "1"}},
		},
		"flow mapping value at the column of the key of a single pair": {
			// Go-yaml gives the key a null, and it refuses the mapping.
			input: stringtest.LinesLF("[a:", " {b: c}]"),
			want:  []any{map[string]any{"a": map[string]any{"b": "c"}}},
		},
		"anchored empty value left of the key of a single pair": {
			// Go-yaml refuses an anchor without a value at or left of the
			// column of the key.
			input: stringtest.LinesLF("[a:", "&x]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"anchored value left of the key of a single pair": {
			input: stringtest.LinesLF("[a:", "&x b, *x]"),
			want:  []any{map[string]any{"a": "b"}, "b"},
		},
		"anchored empty value of a single pair": {
			// Go-yaml refuses the text, and it reads the "]" as the value
			// of the anchor.
			input: "[a: &x]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"anchored empty value of a single pair before a comma": {
			input: "[a: &x, b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"anchored empty value of a single pair above the end of the sequence": {
			input: stringtest.LinesLF("[a: &x", "]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"anchored empty value of a single pair above a comma": {
			input: stringtest.LinesLF("[a: &x", ", b]"),
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"anchored empty value of a single pair in a flow mapping": {
			input: stringtest.LinesLF("{x: [a: &x", "]}"),
			want:  map[string]any{"x": []any{map[string]any{"a": nil}}},
		},
		"anchored empty value of a single pair right of the key": {
			input: stringtest.LinesLF("x: [a: &x", "      , b]"),
			want:  map[string]any{"x": []any{map[string]any{"a": nil}, "b"}},
		},
		"anchored empty value in a flow mapping": {
			// Go-yaml refuses each text with a tag or an anchor without
			// content before a "," or the end of a flow collection. It
			// reads the "," or the closing bracket as the content.
			input: "{b: &x }\n",
			want:  map[string]any{"b": nil},
		},
		"anchored empty value before a comma in a flow mapping": {
			input: "{a: &x, b: *x}\n",
			want:  map[string]any{"a": nil, "b": nil},
		},
		"anchored empty entry of a flow sequence": {
			input: "[&x, b]\n",
			want:  []any{nil, "b"},
		},
		"tagged empty value in a flow mapping": {
			input: "{b: !t }\n",
			want:  map[string]any{"b": nil},
		},
		"tagged empty value of a single pair": {
			input: "[b: !t ]\n",
			want:  []any{map[string]any{"b": nil}},
		},
		"tagged empty entry before a comma of a flow sequence": {
			input: "[!t , b]\n",
			want:  []any{nil, "b"},
		},
		"empty value under a secondary tag in a flow mapping": {
			input: "{a: !!str }\n",
			want:  map[string]any{"a": ""},
		},
		"tagged empty value of an explicit key in a flow sequence": {
			input: "[? b: !t ]\n",
			want:  []any{map[string]any{"b": nil}},
		},
		"anchored empty entry under a secondary tag in a flow sequence": {
			input: "[!!str &x ]\n",
			want:  []any{""},
		},
		"anchored empty entry under an integer tag before a comma": {
			input: "[!!int &x , b]\n",
			want:  []any{0, "b"},
		},
		"anchored empty value under a secondary tag in a flow mapping": {
			input: "{a: !!str &x }\n",
			want:  map[string]any{"a": ""},
		},
		"anchored explicit key under a secondary tag in a flow sequence": {
			input: "[? !!str &x ]\n",
			want:  []any{map[string]any{"": nil}},
		},
		"tagged explicit key without content in a flow sequence": {
			input: "[? !t ]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"anchored explicit key without content in a flow mapping": {
			input: "{? &x }\n",
			want:  map[string]any{"null": nil},
		},
		"empty value under a map tag in a flow mapping": {
			input: "{a: !!map }\n",
			want:  map[string]any{"a": nil},
		},
		"empty entry under a map tag before a comma": {
			input: "[!!map , a]\n",
			want:  []any{nil, "a"},
		},
		"explicit key under a map tag without content": {
			// Control: go-yaml reads the null key too, as it does in a
			// block mapping.
			input: "{? !!map }\n",
			want:  map[string]any{"null": nil},
		},
		"explicit key under a string tag without content": {
			// Control: go-yaml reads the empty string key too.
			input: "{? !!str }\n",
			want:  map[string]any{"": nil},
		},
		"explicit key under an integer tag without content": {
			// Control: go-yaml reads the key 0 too.
			input: "{? !!int }\n",
			want:  map[string]any{"0": nil},
		},
		"explicit key under a boolean tag without content": {
			// Go-yaml reads a null key, which the tag refuses. The key
			// takes the default value of the tag, as a value does.
			input: "{? !!bool }\n",
			want:  map[string]any{"false": nil},
		},
		"explicit key under a sequence tag without content": {
			// Go-yaml refuses the "]". The key takes an empty sequence,
			// as a value does in "{a: !!seq }".
			input: "[? !!seq ]\n",
			want:  []any{map[string]any{"[]": nil}},
		},
		"anchored explicit key under an integer tag before its colon": {
			// Go-yaml refuses each text with an anchor or a tag other
			// than a secondary tag before the ":" of an explicit key.
			input: "{? &x !!int : 1}\n",
			want:  map[string]any{"0": uint64(1)},
		},
		"explicit key under an integer tag and an anchor before its colon": {
			input: "{? !!int &x : 1}\n",
			want:  map[string]any{"0": uint64(1)},
		},
		"anchored explicit key before its colon": {
			input: "{? &x : 1}\n",
			want:  map[string]any{"null": uint64(1)},
		},
		"anchored explicit key before its colon in a flow sequence": {
			input: "[? &x : 1, b]\n",
			want:  []any{map[string]any{"null": uint64(1)}, "b"},
		},
		"tagged explicit key before its colon": {
			input: "{? !t : 1}\n",
			want:  map[string]any{"null": uint64(1)},
		},
		"explicit key under an integer tag before its colon": {
			// Go-yaml gives the tag a null, which the decode refuses. The
			// key takes the default value of the tag, as it does before a
			// "," or the end of the collection.
			input: "{? !!int : 1}\n",
			want:  map[string]any{"0": uint64(1)},
		},
		"explicit key under a boolean tag before its colon": {
			input: "{? !!bool : 1}\n",
			want:  map[string]any{"false": uint64(1)},
		},
		"explicit key under a sequence tag before its colon": {
			// Go-yaml reads a null key.
			input: "{? !!seq : 1}\n",
			want:  map[string]any{"[]": uint64(1)},
		},
		"tagged implicit key before its colon": {
			// Go-yaml refuses each text with an anchor or a tag other than a
			// secondary scalar tag on an empty implicit key before its ":" in a
			// flow collection. Each key reads as its explicit form.
			input: "{!t : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"anchored implicit key before its colon": {
			input: "{&x : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"tagged implicit key after a pair before its colon": {
			input: "{a: b, !t : c}\n",
			want:  map[string]any{"a": "b", "null": "c"},
		},
		"anchored implicit key after a pair before its colon": {
			input: "{a: b, &x : c}\n",
			want:  map[string]any{"a": "b", "null": "c"},
		},
		"tagged and anchored implicit key before its colon": {
			input: "{!t &x : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"anchored and tagged implicit key before its colon": {
			input: "{&x !t : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"implicit key under a string tag and an anchor before its colon": {
			input: "{!!str &x : a}\n",
			want:  map[string]any{"": "a"},
		},
		"anchored implicit key under an integer tag before its colon": {
			input: "{&x !!int : a}\n",
			want:  map[string]any{"0": "a"},
		},
		"implicit key under a verbatim tag before its colon": {
			input: "{!<tag:x> : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"implicit key under a sequence tag before its colon": {
			input: "{!!seq : a}\n",
			want:  map[string]any{"[]": "a"},
		},
		"implicit key under a map tag before its colon": {
			input: "{!!map : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"tagged implicit key before its colon without a value": {
			input: "{!t : }\n",
			want:  map[string]any{"null": nil},
		},
		"tagged implicit key above its colon": {
			input: "{!t\n: a}\n",
			want:  map[string]any{"null": "a"},
		},
		"tagged implicit key with a line comment above its colon": {
			input: "{!t # c\n: a}\n",
			want:  map[string]any{"null": "a"},
		},
		"tagged implicit key above a comment line and its colon": {
			input: "{!t\n# c\n: a}\n",
			want:  map[string]any{"null": "a"},
		},
		"anchored implicit key above a comment line and its colon": {
			input: "{&x\n# c\n: a}\n",
			want:  map[string]any{"null": "a"},
		},
		"tagged and anchored implicit key above its colon": {
			input: "{!t &x\n: a}\n",
			want:  map[string]any{"null": "a"},
		},
		"implicit key with an anchor above its tag before its colon": {
			input: "{&x\n!t : a}\n",
			want:  map[string]any{"null": "a"},
		},
		"alias of an anchored implicit key before its colon": {
			// The anchor holds the null of the key.
			input: "{&x : a, k: *x}\n",
			want:  map[string]any{"null": "a", "k": nil},
		},
		"tagged implicit key before its colon in a flow sequence": {
			input: "[!t : b]\n",
			want:  []any{map[string]any{"null": "b"}},
		},
		"anchored implicit key before its colon in a flow sequence": {
			input: "[&x : b]\n",
			want:  []any{map[string]any{"null": "b"}},
		},
		"tagged implicit key after an item before its colon in a flow sequence": {
			input: "[a, !t : c]\n",
			want:  []any{"a", map[string]any{"null": "c"}},
		},
		"tagged implicit key before its colon and an item in a flow sequence": {
			input: "[!t : b, c]\n",
			want:  []any{map[string]any{"null": "b"}, "c"},
		},
		"alias of an anchored implicit key under a string tag in a flow sequence": {
			// Go-yaml puts the anchor on the single-pair mapping, so its alias
			// reads that mapping. The anchor holds the key, as in
			// "[? &x !!str : a, *x]".
			input: "[&x !!str : a, *x]\n",
			want:  []any{map[string]any{"": "a"}, ""},
		},
		"quoted implicit key below its anchor in a flow mapping": {
			// Go-yaml refuses each text with the properties of an
			// implicit key of a flow mapping on a line above the key.
			input: "{&x\n'a': b}\n",
			want:  map[string]any{"a": "b"},
		},
		"plain implicit key below its anchor in a flow mapping": {
			input: "{&x\na: b, k: *x}\n",
			want:  map[string]any{"a": "b", "k": "a"},
		},
		"double-quoted implicit key below its anchor in a flow mapping": {
			input: "{&x\n\"a\": b}\n",
			want:  map[string]any{"a": "b"},
		},
		"quoted implicit key below its tag in a flow mapping": {
			input: "{!t\n'a': b}\n",
			want:  map[string]any{"a": "b"},
		},
		"plain implicit key below its tag in a flow mapping": {
			// Go-yaml refuses the text, as it cannot find the content of
			// the flow mapping.
			input: "{!t\n0x10: 1}\n",
			want:  map[string]any{"0x10": uint64(1)},
		},
		"plain implicit key below its tag after a pair in a flow mapping": {
			input: "{a: 1, !t\n0x10: 1}\n",
			want:  map[string]any{"a": uint64(1), "0x10": uint64(1)},
		},
		"plain implicit key below its tag in a flow mapping of a value": {
			input: "a: {!t\n  0x10: 1}\n",
			want:  map[string]any{"a": map[string]any{"0x10": uint64(1)}},
		},
		"implicit key below its integer tag in a flow mapping": {
			input: "{!!int\n1: b}\n",
			want:  map[string]any{"1": "b"},
		},
		"implicit key below its tag and anchor after a pair": {
			input: stringtest.LinesLF("{c: d, !t &x # e", "# f", "a: b, k: *x}"),
			want:  map[string]any{"c": "d", "a": "b", "k": "a"},
		},
		"implicit key without a value below its anchor": {
			input: "{&x\na, b: c}\n",
			want:  map[string]any{"a": nil, "b": "c"},
		},
		"implicit key below its anchor in a flow mapping of a flow sequence": {
			input: "[{&x\na: b}]\n",
			want:  []any{map[string]any{"a": "b"}},
		},
		"plain implicit key above its colon in a flow mapping": {
			// Go-yaml refuses each text with a plain implicit key of a flow
			// mapping on a line above its colon.
			input: "{a\n: b}\n",
			want:  map[string]any{"a": "b"},
		},
		"plain implicit key with a comment above its colon in a flow mapping": {
			input: stringtest.LinesLF("{a # c", ": b, d", ": e}"),
			want:  map[string]any{"a": "b", "d": "e"},
		},
		"plain implicit key above its colon in a flow mapping of a flow sequence": {
			input: "[{a\n: b}]\n",
			want:  []any{map[string]any{"a": "b"}},
		},
		"implicit key under an integer tag without content": {
			// Control: go-yaml reads the key 0 too.
			input: "{!!int ,}\n",
			want:  map[string]any{"0": nil},
		},
		"implicit key under a string tag without content after a pair": {
			// Control: go-yaml reads the empty string key too.
			input: "{a: b, !!str ,}\n",
			want:  map[string]any{"a": "b", "": nil},
		},
		"implicit key under a string tag without content before a pair": {
			// Go-yaml reads the "," into the key and refuses the pair.
			input: "{!!str , a: b}\n",
			want:  map[string]any{"": nil, "a": "b"},
		},
		"tagged empty entry right before the end of a flow sequence": {
			// Go-yaml's lexer reads the "]" into the tag, so go-yaml
			// refuses the sequence without its "]".
			input: "[!t]\n",
			want:  []any{nil},
		},
		"tagged empty value of a single pair right before the end": {
			input: "[a: !t]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"tagged empty entry right before the end of a nested flow sequence": {
			input: "[[!t]]\n",
			want:  []any{[]any{nil}},
		},
		"tagged empty value right before the end of a flow mapping": {
			// Go-yaml's lexer refuses the "}" as a tag character.
			input: "{a: !t}\n",
			want:  map[string]any{"a": nil},
		},
		"anchored and tagged empty value right before the end of a flow mapping": {
			input: "{a: &x !t}\n",
			want:  map[string]any{"a": nil},
		},
		"explicit key on two lines below its tag and a comment of a flow sequence": {
			// Go-yaml reads the tag as the tag of a null key, so it reads
			// [{null: a, b: c}].
			input: stringtest.LinesLF("[? !t # c", " a", " b: c]"),
			want:  []any{map[string]any{"a b": "c"}},
		},
		"explicit key on two lines below its tag of a flow sequence": {
			input: stringtest.LinesLF("[? !t", " a", " b: c]"),
			want:  []any{map[string]any{"a b": "c"}},
		},
		"explicit key without a value below its tag of a flow sequence": {
			// Go-yaml reads [{null: a}].
			input: stringtest.LinesLF("[? !t", " a]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key below its tag and a comment of a flow mapping": {
			// Go-yaml refuses the text.
			input: stringtest.LinesLF("{? !t # c", " a", " b: c}"),
			want:  map[string]any{"a b": "c"},
		},
		"explicit key without a value below its tag of a flow mapping": {
			// Go-yaml reads {null: a}.
			input: stringtest.LinesLF("{? !t", " a}"),
			want:  map[string]any{"a": nil},
		},
		"explicit key without a node in a flow sequence": {
			// Go-yaml refuses each text with an explicit key without a node.
			input: "[? ]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"explicit key without a node in a flow mapping": {
			input: "{? }\n",
			want:  map[string]any{"null": nil},
		},
		"explicit key without a node before its colon in a flow sequence": {
			input: "[? :]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"explicit key without a node with a value in a flow mapping": {
			input: "{? : b, c: d}\n",
			want:  map[string]any{"null": "b", "c": "d"},
		},
		"explicit key without a node before a comma in a flow sequence": {
			input: "[? , b]\n",
			want:  []any{map[string]any{"null": nil}, "b"},
		},
		"explicit key before a line break in a flow sequence": {
			// Go-yaml reads ["?"].
			input: stringtest.LinesLF("[?", "]"),
			want:  []any{map[string]any{"null": nil}},
		},
		"explicit key before a crlf in a flow sequence": {
			input: stringtest.LinesCRLF("[?", "]"),
			want:  []any{map[string]any{"null": nil}},
		},
		"explicit key before a line break with a value in a flow mapping": {
			// Go-yaml refuses the key for its line break.
			input: stringtest.LinesLF("{?", ": b}"),
			want:  map[string]any{"null": "b"},
		},
		"explicit key before a line break above its node in a flow sequence": {
			// Go-yaml folds the "?" and a into one item.
			input: stringtest.LinesLF("[?", " a]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key before a line break above its node in a flow mapping": {
			// Go-yaml folds the "?" and a into the key of b.
			input: stringtest.LinesLF("{?", " a: b}"),
			want:  map[string]any{"a": "b"},
		},
		"explicit key before a line break and a comma in a flow sequence": {
			// Go-yaml reads ["?", c].
			input: stringtest.LinesLF("[ ?", ", c]"),
			want:  []any{map[string]any{"null": nil}, "c"},
		},
		"explicit key before a comment line in a flow sequence": {
			// Go-yaml reads ["?"].
			input: stringtest.LinesLF("[?", "# c", "]"),
			want:  []any{map[string]any{"null": nil}},
		},
		"explicit key below its secondary tag of a flow sequence": {
			input: stringtest.LinesLF("[? !!str", " 1: c]"),
			want:  []any{map[string]any{"1": "c"}},
		},
		"explicit key below its anchor of a flow mapping": {
			// Go-yaml refuses each text with an anchor at the end of the
			// line of the "?", except where a tag precedes the anchor.
			input: stringtest.LinesLF("{? &x", " a: 1, b: *x}"),
			want:  map[string]any{"a": uint64(1), "b": "a"},
		},
		"explicit key without a value below its anchor and a comment of a flow mapping": {
			input: stringtest.LinesLF("{? &x # c", " a}"),
			want:  map[string]any{"a": nil},
		},
		"explicit key on two lines below its anchor and a comment of a flow sequence": {
			input: stringtest.LinesLF("[? &x # c", " a", " b: c]"),
			want:  []any{map[string]any{"a b": "c"}},
		},
		"explicit key below its anchor and tag of a flow sequence": {
			input: stringtest.LinesLF("[? &x !t", " a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key below its tag and anchor of a flow sequence": {
			// Go-yaml reads the tag as the tag of a null key, and it reads
			// [{null: null, a: c}].
			input: stringtest.LinesLF("[? !t &x", " a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key below its anchor and a comment of a block mapping": {
			input: stringtest.LinesLF("? &x # c", "  a", ": 1", "b: *x"),
			want:  map[string]any{"a": uint64(1), "b": "a"},
		},
		"explicit key with a tag below its anchor of a flow mapping": {
			input: stringtest.LinesLF("{? &x", " !!str 1: c, d: *x}"),
			want:  map[string]any{"1": "c", "d": "1"},
		},
		"explicit key with a tag below its anchor of a flow sequence": {
			input: stringtest.LinesLF("[? &x", " !t a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key with a tag below its anchor of a block mapping": {
			input: stringtest.LinesLF("? &x", "  !!str a", ": 1", "b: *x"),
			want:  map[string]any{"a": uint64(1), "b": "a"},
		},
		"explicit key below its tag and a comment line of a flow sequence": {
			// Go-yaml reads the tag as the tag of a null key, and it reads
			// [{null: null, a: c}].
			input: stringtest.LinesLF("[? !t", " # c", " a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key without a value below its tag and a comment line of a flow sequence": {
			// Go-yaml reads [{null: a}].
			input: stringtest.LinesLF("[? !t", " # c", " a]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key below its tag and a comment line of a flow mapping": {
			// Go-yaml refuses the text.
			input: stringtest.LinesLF("{? !t", " # c", " a: c}"),
			want:  map[string]any{"a": "c"},
		},
		"explicit key below its anchor and a comment line of a flow mapping": {
			// Go-yaml refuses each text with an anchor above a comment
			// line, except where a tag precedes the anchor.
			input: stringtest.LinesLF("{? &x", " # c", " a: 1, b: *x}"),
			want:  map[string]any{"a": uint64(1), "b": "a"},
		},
		"explicit key below its anchor and a comment line of a block mapping": {
			input: stringtest.LinesLF("? &x", "  # c", "  a", ": 1", "b: *x"),
			want:  map[string]any{"a": uint64(1), "b": "a"},
		},
		"explicit key below its anchor, tag, and a comment line of a flow sequence": {
			input: stringtest.LinesLF("[? &x !t", " # c", " a]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key below its tag, anchor, and a comment line of a flow sequence": {
			// Go-yaml reads the tag as the tag of a null key, and it reads
			// [{null: null, a: c}].
			input: stringtest.LinesLF("[? !t &x", " # c", " a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key with a tag below its anchor and a comment line of a flow sequence": {
			input: stringtest.LinesLF("[? &x", " # c", " !t a: c]"),
			want:  []any{map[string]any{"a": "c"}},
		},
		"explicit key below its tag, a comment line, and its anchor of a flow sequence": {
			input: stringtest.LinesLF("[? !t", " # c", " &x", " a: c, b: *x]"),
			want:  []any{map[string]any{"a": "c"}, map[string]any{"b": "a"}},
		},
		"colon before text that ends an explicit key on two lines of a flow mapping": {
			// Go-yaml reads the text on one line the same way.
			input: stringtest.LinesLF("{? a", " c:d}"),
			want:  map[string]any{"a c": "d"},
		},
		"colon before text that ends a key on two lines of a flow mapping": {
			// Go-yaml reads "{a b:c}" on one line the same way.
			input: stringtest.LinesLF("{a", " b:c}"),
			want:  map[string]any{"a b": "c"},
		},
		"colon before text that ends a key on two lines after an entry of a flow mapping": {
			input: stringtest.LinesLF("{x: y, a", " b:c}"),
			want:  map[string]any{"x": "y", "a b": "c"},
		},
		"colon before the end of a flow sequence after an explicit key on two lines": {
			input: stringtest.LinesLF("key: [? a", " c:]"),
			want:  map[string]any{"key": []any{map[string]any{"a c": nil}}},
		},
		"colon before a comma after an explicit key on two lines of a flow sequence": {
			input: stringtest.LinesLF("key: [? a", " c:, d]"),
			want:  map[string]any{"key": []any{map[string]any{"a c": nil}, "d"}},
		},
		"colon before text in an explicit key on two lines of a flow sequence in a flow mapping": {
			input: stringtest.LinesLF("{x: [? a", " c:d]}"),
			want:  map[string]any{"x": []any{map[string]any{"a c:d": nil}}},
		},
		"dash that continues an explicit key of a flow mapping": {
			// Go-yaml reads the "-" as a sequence entry, so it reads
			// {a: [b]}.
			input: stringtest.LinesLF("{? a", " - b}"),
			want:  map[string]any{"a - b": nil},
		},
		"line that continues a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " c}"),
			want:  map[string]any{"a": "b c"},
		},
		"colon inside a line that continues a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", " c:d}"),
			want:  map[string]any{"a": "b c:d"},
		},
		"colon before text in a tagged value of a flow mapping": {
			// Go-yaml reads the ":" as the indicator of a key and refuses
			// the text.
			input: "{a: !t b c:d}\n",
			want:  map[string]any{"a": "b c:d"},
		},
		"colon before text in an anchored value of a flow mapping": {
			input: "{a: &x b c:d, e: *x}\n",
			want:  map[string]any{"a": "b c:d", "e": "b c:d"},
		},
		"colon before text in a value below a comment line": {
			input: stringtest.LinesLF("{a: # c", " b c:d}"),
			want:  map[string]any{"a": "b c:d"},
		},
		"colon before text in an item of a flow sequence in a flow mapping": {
			// Go-yaml reads the ":" as the indicator of a single pair, so it
			// reads {a: [{b c: d}]}.
			input: "{a: [b c:d]}\n",
			want:  map[string]any{"a": []any{"b c:d"}},
		},
		"colon before text in a later item of a flow sequence in a flow mapping": {
			input: "{a: [b, c d:e]}\n",
			want:  map[string]any{"a": []any{"b", "c d:e"}},
		},
		"colon before text in an explicit key of a flow sequence in a flow mapping": {
			input: "{x: [? a c:d]}\n",
			want:  map[string]any{"x": []any{map[string]any{"a c:d": nil}}},
		},
		"colon that opens an item of a flow sequence in a flow mapping": {
			input: "{x: [:c]}\n",
			want:  map[string]any{"x": []any{":c"}},
		},
		"colon before text after a quoted key of a flow sequence in a flow mapping": {
			input: "{x: [\"b\":c]}\n",
			want:  map[string]any{"x": []any{map[string]any{"b": "c"}}},
		},
		"key on two lines of a flow mapping": {
			input: stringtest.LinesLF("{x: y, a", " b: c}"),
			want:  map[string]any{"x": "y", "a b": "c"},
		},
		"tab that opens a line of a value of a flow mapping": {
			// Go-yaml reads the tab into the value and cuts the value at
			// the line.
			input: stringtest.LinesLF("{a: b", "\tc}"),
			want:  map[string]any{"a": "b c"},
		},
		"tab before a dash that continues a value of a flow mapping": {
			input: stringtest.LinesLF("{a: b", "\t- c}"),
			want:  map[string]any{"a": "b - c"},
		},
		"tab that opens a line of an item of a flow sequence": {
			input: stringtest.LinesLF("{x: [a", "\tb]}"),
			want:  map[string]any{"x": []any{"a b"}},
		},
		"tab inside a plain value": {
			// Go-yaml drops the tab and reads {a: "bc"}.
			input: "a: b\tc\n",
			want:  map[string]any{"a": "b\tc"},
		},
		"tab inside a plain value of a flow mapping": {
			input: "{a: b\tc}\n",
			want:  map[string]any{"a": "b\tc"},
		},
		"tab inside an item of a flow sequence": {
			input: "[b\tc]\n",
			want:  []any{"b\tc"},
		},
		"space and a tab inside a plain value of a flow mapping": {
			// Go-yaml reads {a: "b c"}.
			input: "{a: b \tc}\n",
			want:  map[string]any{"a": "b \tc"},
		},
		"tab between two digits": {
			// Go-yaml reads the integer 12.
			input: "a: 1\t2\n",
			want:  map[string]any{"a": "1\t2"},
		},
		"tab inside a plain key": {
			input: "b\tc: d\n",
			want:  map[string]any{"b\tc": "d"},
		},
		"tab inside each line of a plain value on two lines": {
			input: stringtest.LinesLF("a: b\tc", "  d\te"),
			want:  map[string]any{"a": "b\tc d\te"},
		},
		"tab inside a plain root scalar": {
			input: "b\tc\n",
			want:  "b\tc",
		},
		"tab at the end of a plain value": {
			input: "a: b\t\n",
			want:  map[string]any{"a": "b"},
		},
		"tab before a comment after a plain value": {
			input: "a: b\t# c\n",
			want:  map[string]any{"a": "b"},
		},
		"explicit key on two lines before its value": {
			input: stringtest.LinesLF("{? a", " b: c}"),
			want:  map[string]any{"a b": "c"},
		},
		"key on two lines of a flow mapping in a flow sequence": {
			input: stringtest.LinesLF("[{x: [y], a", " b: c}]"),
			want:  []any{map[string]any{"x": []any{"y"}, "a b": "c"}},
		},
		"dash at the indent of a root flow mapping": {
			input: stringtest.LinesLF("{a: b", "- c}"),
			want:  map[string]any{"a": "b - c"},
		},
		"dash right of the key of a nested flow mapping": {
			// The line must start right of the key, at column 3 or later.
			input: stringtest.LinesLF("x:", "  key: {a: b", "   - c}"),
			want:  map[string]any{"x": map[string]any{"key": map[string]any{"a": "b - c"}}},
		},
		"dash right of the sequence entry of a flow mapping": {
			input: stringtest.LinesLF("- {a: b", " - c}"),
			want:  []any{map[string]any{"a": "b - c"}},
		},
		"dash right of the key of a flow mapping in a sequence entry": {
			input: stringtest.LinesLF("- key: {a: b", "   - c}"),
			want:  []any{map[string]any{"key": map[string]any{"a": "b - c"}}},
		},
		"dash right of the explicit value of a flow mapping": {
			input: stringtest.LinesLF("? a", ": {b: c", " - d}"),
			want:  map[string]any{"a": map[string]any{"b": "c - d"}},
		},
		"explicit key without a value in a flow sequence": {
			// Go-yaml refuses the "]" after the key.
			input: "[? a]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key of two words without a value in a flow sequence": {
			input: "[? a b]\n",
			want:  []any{map[string]any{"a b": nil}},
		},
		"explicit key without a value before an item of a flow sequence": {
			input: "[? a, b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"explicit key without a value after an item of a flow sequence": {
			input: "[x, ? a]\n",
			want:  []any{"x", map[string]any{"a": nil}},
		},
		"explicit keys without values in a flow sequence": {
			input: "[? a, ? b: c, ? d]\n",
			want:  []any{map[string]any{"a": nil}, map[string]any{"b": "c"}, map[string]any{"d": nil}},
		},
		"explicit key without a value after its colon in a flow sequence": {
			input: "[? a : ]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key without a value after its colon before an item": {
			input: "[? a: , b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"explicit key without a value right before its colon and the end": {
			// Go-yaml's lexer reads "a:" as the key.
			input: "[? a:]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key without a value before its colon and an item": {
			input: "[? a :, b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"quoted explicit key without a value right before its colon and the end": {
			// Go-yaml's lexer reads the ":" as a plain scalar.
			input: "[? 'a':]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"quoted explicit key without a value before its colon and an item": {
			input: "[? \"a\" :, b]\n",
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"quoted explicit key without a value above its colon": {
			input: stringtest.LinesLF("[? 'a'", " :]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"alias as an explicit key without a value before its colon and the end": {
			input: "[&x a, ? *x :]\n",
			want:  []any{"a", map[string]any{"a": nil}},
		},
		"explicit key without a value above a comment and its colon": {
			// Go-yaml's lexer reads the ":" as a plain scalar.
			input: stringtest.LinesLF("[? a # c", ":]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"quoted explicit key without a value above a comment and its colon": {
			input: stringtest.LinesLF("[? 'a' # c", ":]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key without a value above a comment and its colon before an item": {
			input: stringtest.LinesLF("[? a # c", " :, b]"),
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"explicit key without a value below a comment line before an item": {
			// Go-yaml's lexer keeps the ":" in the scalar.
			input: stringtest.LinesLF("[? # c", " a:, b]"),
			want:  []any{map[string]any{"a": nil}, "b"},
		},
		"explicit key with an anchor without a value below a comment line": {
			// Go-yaml's lexer keeps the ":" in the scalar.
			input: stringtest.LinesLF("[? # c", " &x a:]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"quoted explicit key without a value below a comment line": {
			// Go-yaml's lexer reads the ":" as a plain scalar.
			input: stringtest.LinesLF("[? # c", " 'a':]"),
			want:  []any{map[string]any{"a": nil}},
		},
		"alias as an explicit key without a value below a comment line": {
			input: stringtest.LinesLF("[&x a, ? # c", " *x :]"),
			want:  []any{"a", map[string]any{"a": nil}},
		},
		"flow mapping as an explicit key right before its colon and the end": {
			// Go-yaml's lexer reads the ":" as a plain scalar.
			input: "[? {a: b}:]\n",
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		"flow mapping as an explicit key before its colon and an item": {
			input: "[? {a: b} :, c]\n",
			want:  []any{map[string]any{"map[a:b]": nil}, "c"},
		},
		"flow sequence with an anchor as an explicit key before its colon": {
			input: "[? &x [a]:]\n",
			want:  []any{map[string]any{"[a]": nil}},
		},
		"flow mapping as an explicit key above a comment and its colon": {
			input: stringtest.LinesLF("[? {a: b} # c", ":]"),
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		"quoted explicit key right before its colon and its value": {
			// Go-yaml's lexer reads ":b" as a plain scalar, so go-yaml
			// reads the value ":b".
			input: "[? 'a':b]\n",
			want:  []any{map[string]any{"a": "b"}},
		},
		"quoted implicit key right before its colon and its value": {
			// Go-yaml's lexer reads ":b" as a plain scalar, and its parser
			// refuses that scalar after the key.
			input: "['a':b]\n",
			want:  []any{map[string]any{"a": "b"}},
		},
		"double-quoted implicit key right before its colon and a quoted value": {
			input: "[x, \"a\":'b']\n",
			want:  []any{"x", map[string]any{"a": "b"}},
		},
		"quoted implicit key with an anchor before its colon and a flow sequence": {
			input: "[&y 'a' :[b], *y]\n",
			want:  []any{map[string]any{"a": []any{"b"}}, "a"},
		},
		"quoted explicit key above a comment and its colon and its value": {
			input: stringtest.LinesLF("[? \"a\" # c", ":b]"),
			want:  []any{map[string]any{"a": "b"}},
		},
		"flow mapping as an explicit key right before its colon and its value": {
			input: "[? {a: b}:c]\n",
			want:  []any{map[string]any{"map[a:b]": "c"}},
		},
		"flow sequence as an explicit key right before its colon and its value": {
			input: "[? [a]:b]\n",
			want:  []any{map[string]any{"[a]": "b"}},
		},
		"quoted implicit key below a comma right before its colon and its value": {
			input: "[x,\n 'a':b]\n",
			want:  []any{"x", map[string]any{"a": "b"}},
		},
		"flow sequence that ends with an alias as an explicit key": {
			// Go-yaml's lexer reads the ":" after the "]" as a plain
			// scalar.
			input: "{k: &x a, ? [*x]: 1}\n",
			want:  map[string]any{"k": "a", "[a]": uint64(1)},
		},
		"flow sequence that ends with an alias after an item as an explicit key": {
			input: "{k: &x a, ? [b, *x]: 1}\n",
			want:  map[string]any{"k": "a", "[b a]": uint64(1)},
		},
		"flow mapping that ends with an alias as an explicit key": {
			input: "{k: &x a, ? {k: *x}: 1}\n",
			want:  map[string]any{"k": "a", "map[k:a]": uint64(1)},
		},
		"key right after a comma after an alias in a flow mapping": {
			// Go-yaml's lexer reads the ":" into the key.
			input: "{k: &x a, l: *x,m: 1}\n",
			want:  map[string]any{"k": "a", "l": "a", "m": uint64(1)},
		},
		"key right after a comma after an alias in a flow sequence": {
			input: "[&x a, *x,b: 1]\n",
			want:  []any{"a", "a", map[string]any{"b": uint64(1)}},
		},
		"explicit key with properties right before its colon and the end": {
			input: "[x: y, ? &x !!str a:]\n",
			want:  []any{map[string]any{"x": "y"}, map[string]any{"a": nil}},
		},
		"explicit key without a value in a nested flow sequence": {
			input: "{k: [[? a]]}\n",
			want:  map[string]any{"k": []any{[]any{map[string]any{"a": nil}}}},
		},
		"explicit key without a value in a flow sequence on a value": {
			input: "k: [? a]\n",
			want:  map[string]any{"k": []any{map[string]any{"a": nil}}},
		},
		"quoted explicit key without a value in a flow sequence": {
			input: "[? \"a\"]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"explicit key with properties without a value in a flow sequence": {
			input: "[? &x !!str a, *x]\n",
			want:  []any{map[string]any{"a": nil}, "a"},
		},
		"explicit key on two lines without a value in a flow sequence": {
			input: stringtest.LinesLF("[? a", " b]"),
			want:  []any{map[string]any{"a b": nil}},
		},
		"explicit key without a value above the end of a flow sequence": {
			input: stringtest.LinesLF("[", "? a # c", "]"),
			want:  []any{map[string]any{"a": nil}},
		},
		// A key that is a collection reads as the text that fmt.Sprint
		// gives its value, as go-yaml reads such a key into an interface
		// value.
		"anchored flow mapping as an explicit key in a flow mapping": {
			// Go-yaml does not find the node of the anchor.
			input: "{? &x {a: b}}\n",
			want:  map[string]any{"map[a:b]": nil},
		},
		"anchored flow mapping as an explicit key in a flow sequence": {
			input: "[? &x {a: b}]\n",
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		"tagged flow mapping as an explicit key in a flow sequence": {
			// Go-yaml reads the tag as the key and drops the mapping.
			input: "[? !!map {a: b}]\n",
			want:  []any{map[string]any{"map[a:b]": nil}},
		},
		"anchored flow sequence as an explicit key with a value": {
			input: "{? &x [a]: c, k: *x}\n",
			want:  map[string]any{"[a]": "c", "k": []any{"a"}},
		},
		"flow mapping as an explicit key beside a key that it holds": {
			input: "{? {a: b}: c, a: d}\n",
			want:  map[string]any{"map[a:b]": "c", "a": "d"},
		},
		"flow mapping as an implicit key in a flow sequence": {
			// Go-yaml refuses the ":" after the "}".
			input: "[{a: b}: c]\n",
			want:  []any{map[string]any{"map[a:b]": "c"}},
		},
		"flow sequence as an implicit key after an item": {
			input: "[x, [a]: c]\n",
			want:  []any{"x", map[string]any{"[a]": "c"}},
		},
		"flow mapping as an implicit key in a flow mapping": {
			input: "{{a: b}: c, a: d}\n",
			want:  map[string]any{"map[a:b]": "c", "a": "d"},
		},
		"anchored flow sequence as an implicit key in a flow mapping": {
			input: "{&x [a]: c, k: *x}\n",
			want:  map[string]any{"[a]": "c", "k": []any{"a"}},
		},
		"anchored flow sequence as an implicit key below a comment line": {
			input: "{&x\n# c\n[a]: c, k: *x}\n",
			want:  map[string]any{"[a]": "c", "k": []any{"a"}},
		},
		"anchored flow sequence as an explicit key below a comment line": {
			input: "[? &x\n# c\n[a]: c]\n",
			want:  []any{map[string]any{"[a]": "c"}},
		},
		"flow sequence as an implicit key below a comment line in a flow sequence": {
			input: "[x,\n# c\n[a]: e]\n",
			want:  []any{"x", map[string]any{"[a]": "e"}},
		},
		"flow sequence as an implicit key without a colon in a flow mapping": {
			input: "{[a], b: c}\n",
			want:  map[string]any{"[a]": nil, "b": "c"},
		},
		"flow sequence as an implicit key right before its colon and the end": {
			// Go-yaml's lexer reads the ":" as a plain scalar.
			input: "[[a]:]\n",
			want:  []any{map[string]any{"[a]": nil}},
		},
		"flow mapping as an implicit key right before its colon and its value": {
			// Go-yaml's lexer reads ":c" as a plain scalar.
			input: "[{a: b}:c]\n",
			want:  []any{map[string]any{"map[a:b]": "c"}},
		},
		"flow sequence as an implicit key before a pair of a block mapping": {
			// Go-yaml refuses the ":" after the "]". Go-yaml's lexer reads
			// the value as "b c".
			input: stringtest.LinesLF("[a]: b", "c: d"),
			want:  map[string]any{"[a]": "b", "c": "d"},
		},
		"flow sequence as an implicit key of a block mapping in a block sequence": {
			input: stringtest.LinesLF("- [a]: b", "  c: d"),
			want:  []any{map[string]any{"[a]": "b", "c": "d"}},
		},
		"flow mapping as an implicit key of a block mapping": {
			input: "{a: b}: c\n",
			want:  map[string]any{"map[a:b]": "c"},
		},
		"flow sequence as an implicit key in the value of an explicit key": {
			input: stringtest.LinesLF("? a", ": [b]: c"),
			want:  map[string]any{"a": map[string]any{"[b]": "c"}},
		},
		"anchored flow sequence as an implicit key below the anchor of its mapping": {
			input: stringtest.LinesLF("---", "&mapping", "&key [ &item a, b, c ]: value"),
			want:  map[string]any{"[a b c]": "value"},
		},
		"flow mapping as an explicit key in a block mapping": {
			// Go-yaml refuses the ":" after the "}".
			input: stringtest.LinesLF("? {a: b}", ": c"),
			want:  map[string]any{"map[a:b]": "c"},
		},
		"anchored flow mapping as an explicit key in a block mapping": {
			input: stringtest.LinesLF("? &x {a: b}", ": c"),
			want:  map[string]any{"map[a:b]": "c"},
		},
		"tagged flow mapping as an explicit key in a block mapping": {
			input: stringtest.LinesLF("? !!map {a: b}", ": c"),
			want:  map[string]any{"map[a:b]": "c"},
		},
		"flow sequence as an explicit key in a block mapping": {
			input: stringtest.LinesLF("? [a]", ": c"),
			want:  map[string]any{"[a]": "c"},
		},
		"block sequence as an explicit key in a block mapping": {
			input: stringtest.LinesLF("? - a", "  - b", ": c"),
			want:  map[string]any{"[a b]": "c"},
		},
		"block sequence of one entry as an explicit key in a block mapping": {
			input: stringtest.LinesLF("? - a", ": c"),
			want:  map[string]any{"[a]": "c"},
		},
		"block sequence as an explicit key without a value in a nested block mapping": {
			input: stringtest.LinesLF("v:", "  ? - a", "  b: 2"),
			want:  map[string]any{"v": map[string]any{"[a]": nil, "b": uint64(2)}},
		},
		"block sequence as an explicit key in a block sequence": {
			input: stringtest.LinesLF("- ? - a", "    - b", "  : c"),
			want:  []any{map[string]any{"[a b]": "c"}},
		},
		"block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? ", "- a", ": b"),
			want:  map[string]any{"[a]": "b"},
		},
		"block sequence below a question mark that ends its line": {
			input: stringtest.LinesLF("?", "  - a", "  - b", ": c"),
			want:  map[string]any{"[a b]": "c"},
		},
		"block sequence at the column of a question mark that ends its line": {
			input: stringtest.LinesLF("?", "- a", "- b", ":", "- c"),
			want:  map[string]any{"[a b]": []any{"c"}},
		},
		"block sequence as an explicit key above a comment line": {
			input: stringtest.LinesLF("? - a", "# c", ": b"),
			want:  map[string]any{"[a]": "b"},
		},
		"block sequence as an explicit key below a comment line": {
			input: stringtest.LinesLF("? ", "# c", "  - a", ": 1"),
			want:  map[string]any{"[a]": uint64(1)},
		},
		"block sequence at the column of the question mark below a comment line": {
			input: stringtest.LinesLF("? ", "# c", "- a", ": 1"),
			want:  map[string]any{"[a]": uint64(1)},
		},
		"block sequence below a question mark with a comment": {
			input: stringtest.LinesLF("? # x", "  - a", ": c"),
			want:  map[string]any{"[a]": "c"},
		},
		"tagged block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? !t", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"tagged and anchored block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? !t &x", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"anchored block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? &x", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"anchored and tagged block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? &x !t", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"sequence tag on a block sequence at the column of the question mark of an explicit key": {
			input: stringtest.LinesLF("? !!seq", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"anchored block sequence at the column of a question mark with a comment": {
			input: stringtest.LinesLF("? &x # c", "- a"),
			want:  map[string]any{"[a]": nil},
		},
		"tagged block sequence at the column of the question mark of an explicit key with a value": {
			input: stringtest.LinesLF("? !t", "- a", ": b"),
			want:  map[string]any{"[a]": "b"},
		},
		"anchored block sequence at the column of the question mark of an explicit key with a value": {
			input: stringtest.LinesLF("? &x", "- a", ": b"),
			want:  map[string]any{"[a]": "b"},
		},
		"tagged block sequence at the column of the question mark above a comment line": {
			input: stringtest.LinesLF("? !t", "- a", "# c", ": b"),
			want:  map[string]any{"[a]": "b"},
		},
		"tagged block sequence at the column of the question mark in a nested block mapping": {
			input: stringtest.LinesLF("x:", "  ? !t", "  - a"),
			want:  map[string]any{"x": map[string]any{"[a]": nil}},
		},
		"tagged block sequence at the column of the question mark before a pair": {
			input: stringtest.LinesLF("? !t", "- a", "b: c"),
			want:  map[string]any{"[a]": nil, "b": "c"},
		},
		"anchored flow sequence as an explicit key with a value in a block mapping": {
			input: stringtest.LinesLF("? &x [a]", ": c", "k: *x"),
			want:  map[string]any{"[a]": "c", "k": []any{"a"}},
		},
		"flow sequence as an explicit key without a value in a block mapping": {
			input: stringtest.LinesLF("? [a]", "b: c"),
			want:  map[string]any{"[a]": nil, "b": "c"},
		},
		"flow sequence below the question mark of an explicit key in a block mapping": {
			// Go-yaml refuses the ":" after the "]".
			input: stringtest.LinesLF("? ", "  [a]", ": 1"),
			want:  map[string]any{"[a]": uint64(1)},
		},
		"flow mapping below the question mark of an explicit key in a block mapping": {
			input: stringtest.LinesLF("? ", "  {a: b}", ": 1"),
			want:  map[string]any{"map[a:b]": uint64(1)},
		},
		"flow sequence below the question mark of an explicit key in a nested block mapping": {
			input: stringtest.LinesLF("v:", "  ? ", "    [a]", "  : 1", "w: 2"),
			want: map[string]any{
				"v": map[string]any{"[a]": uint64(1)},
				"w": uint64(2),
			},
		},
		"flow sequence below the question mark of an explicit key without a colon": {
			// Go-yaml refuses the "[".
			input: stringtest.LinesLF("? ", "  [a]"),
			want:  map[string]any{"[a]": nil},
		},
		"flow sequence below a question mark without a space": {
			// Go-yaml's lexer reads the plain scalar "? [a]".
			input: stringtest.LinesLF("?", "  [a]"),
			want:  map[string]any{"[a]": nil},
		},
		"tagged flow mapping as an explicit key without a colon in a block mapping": {
			// Go-yaml reads the tag as a null key and the collection as its
			// value.
			input: "? !!map {a: b}\n",
			want:  map[string]any{"map[a:b]": nil},
		},
		"explicit key without a node in a block mapping": {
			// Go-yaml refuses the "?" as an undefined key.
			input: "? \n",
			want:  map[string]any{"null": nil},
		},
		"explicit key without a node at the end of the text": {
			input: "? ",
			want:  map[string]any{"null": nil},
		},
		"explicit key without a node with a value in a block mapping": {
			// Go-yaml refuses the ":".
			input: stringtest.LinesLF("? ", ": b"),
			want:  map[string]any{"null": "b"},
		},
		"explicit key without a node with a comment and a value": {
			input: stringtest.LinesLF("? # c", ": b"),
			want:  map[string]any{"null": "b"},
		},
		"explicit key without a node above a key in a block mapping": {
			// Go-yaml reads the key b as the node of the "?".
			input: stringtest.LinesLF("? ", "b: c"),
			want:  map[string]any{"null": nil, "b": "c"},
		},
		"explicit key without a node after a key": {
			input: stringtest.LinesLF("a: 1", "? "),
			want:  map[string]any{"a": uint64(1), "null": nil},
		},
		"explicit key without a node in a nested block mapping": {
			input: stringtest.LinesLF("a:", "  ? ", "  : b"),
			want:  map[string]any{"a": map[string]any{"null": "b"}},
		},
		"explicit key without a node in a block sequence": {
			input: stringtest.LinesLF("- ? ", "- b"),
			want:  []any{map[string]any{"null": nil}, "b"},
		},
		"explicit key without a node before a document marker": {
			input: stringtest.LinesLF("? ", "---", "a"),
			want:  map[string]any{"null": nil},
		},
		"explicit key before a line break in a block mapping": {
			// Go-yaml reads the "?" as a plain scalar, so it reads "?".
			input: "?\n",
			want:  map[string]any{"null": nil},
		},
		"explicit key at the end of the text": {
			input: "?",
			want:  map[string]any{"null": nil},
		},
		"explicit key before a line break with a value in a block mapping": {
			// Go-yaml refuses the "?" as a key with a line break.
			input: stringtest.LinesLF("?", ": b"),
			want:  map[string]any{"null": "b"},
		},
		"explicit key before a crlf with a value in a block mapping": {
			input: stringtest.LinesCRLF("?", ": b"),
			want:  map[string]any{"null": "b"},
		},
		"explicit key before a line break in a nested block mapping": {
			input: stringtest.LinesLF("a:", "  ?", "  : b"),
			want:  map[string]any{"a": map[string]any{"null": "b"}},
		},
		"explicit key before a line break above its node": {
			input: stringtest.LinesLF("?", "  a", ": b"),
			want:  map[string]any{"a": "b"},
		},
		"question mark on a later line of a plain scalar": {
			input: stringtest.LinesLF("a: b", "  ?"),
			want:  map[string]any{"a": "b ?"},
		},
		"collection key after a key without a value": {
			input: stringtest.LinesLF("a:", "? [b]", ": c"),
			want:  map[string]any{"a": nil, "[b]": "c"},
		},
		"collection key after a key with only an anchor": {
			input: stringtest.LinesLF("k: &x", "? [a]", ": c"),
			want:  map[string]any{"k": nil, "[a]": "c"},
		},
		"comma at the column of the key of a single pair": {
			// Go-yaml reads the comma as one more key of the pair.
			input: stringtest.LinesLF("[ a: 1", "  , b]"),
			want:  []any{map[string]any{"a": uint64(1)}, "b"},
		},
		"comma at the column of the question mark of a single pair": {
			input: stringtest.LinesLF("[ ? a: 1", "  , b]"),
			want:  []any{map[string]any{"a": uint64(1)}, "b"},
		},
		"comma at the column of the question mark after a value line": {
			input: stringtest.LinesLF("[ ? a", "  : 1", "  , b]"),
			want:  []any{map[string]any{"a": uint64(1)}, "b"},
		},
		"single pair with a colon before the end of a flow sequence": {
			// Go-yaml reads the scalar "b:".
			input: "[b:]\n",
			want:  []any{map[string]any{"b": nil}},
		},
		"single pair with a colon before a comma": {
			input: "[b:, c]\n",
			want:  []any{map[string]any{"b": nil}, "c"},
		},
		"single pair with a colon in its key before the end of a flow sequence": {
			input: "[b::]\n",
			want:  []any{map[string]any{"b:": nil}},
		},
		"single pair with a quoted key before the end of a flow sequence": {
			// Go-yaml reads the ":" as a scalar, so it refuses the text.
			input: "['b':]\n",
			want:  []any{map[string]any{"b": nil}},
		},
		"single pair with an empty value before the end of a flow sequence": {
			// Go-yaml reads the "]" as the value, so it refuses the text.
			input: "[b: ]\n",
			want:  []any{map[string]any{"b": nil}},
		},
		"single pair with an empty value before a comma": {
			input: "[b: , c]\n",
			want:  []any{map[string]any{"b": nil}, "c"},
		},
		"single pair with an empty value in a block mapping": {
			input: "x: [b:]\n",
			want:  map[string]any{"x": []any{map[string]any{"b": nil}}},
		},
		"single pair with an empty value in a flow mapping": {
			input: "{x: [b:]}\n",
			want:  map[string]any{"x": []any{map[string]any{"b": nil}}},
		},
		"single pair with an empty value before a comma in a flow mapping": {
			input: "{x: [b:, c]}\n",
			want:  map[string]any{"x": []any{map[string]any{"b": nil}, "c"}},
		},
		"single pair with an empty key before the end of a flow sequence": {
			// Go-yaml reads the scalar ":".
			input: "[:]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"single pair with an empty key and a space before the end of a flow sequence": {
			// Go-yaml refuses the ":" as a key without its node.
			input: "[: ]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"single pair with an empty key before a comma": {
			input: "[:, b]\n",
			want:  []any{map[string]any{"null": nil}, "b"},
		},
		"single pair with an empty key and a value": {
			input: "[: b]\n",
			want:  []any{map[string]any{"null": "b"}},
		},
		"single pair with an empty key after a comma": {
			input: "[a, : b]\n",
			want:  []any{"a", map[string]any{"null": "b"}},
		},
		"single pair with an empty key below a comment line": {
			input: stringtest.LinesLF("[", "# c", ":]"),
			want:  []any{map[string]any{"null": nil}},
		},
		"single pair with an empty key in a flow mapping": {
			input: "{x: [:]}\n",
			want:  map[string]any{"x": []any{map[string]any{"null": nil}}},
		},
		"colon and text at the start of a flow sequence": {
			input: "[:b]\n",
			want:  []any{":b"},
		},
		"map tag before an anchor on a flow mapping": {
			// Go-yaml refuses the anchor after the tag.
			input: stringtest.LinesLF("key: !!map &x {a: b}", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": "b"}, "z": map[string]any{"a": "b"}},
		},
		"map tag before an anchor above a flow mapping": {
			input: stringtest.LinesLF("key: !!map &x", "  {a: b}", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": "b"}, "z": map[string]any{"a": "b"}},
		},
		"map tag above an anchor on a flow mapping": {
			input: stringtest.LinesLF("key: !!map # c", "  &x {a: b}", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": "b"}, "z": map[string]any{"a": "b"}},
		},
		"map tag before an anchor above a block mapping": {
			input: stringtest.LinesLF("key: !!map &x", "  a: b", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": "b"}, "z": map[string]any{"a": "b"}},
		},
		"map tag before an anchor above an anchor on a key": {
			input: stringtest.LinesLF("key: !!map &x", "  &y a: b", "z: *x", "w: *y"),
			want: map[string]any{
				"key": map[string]any{"a": "b"},
				"z":   map[string]any{"a": "b"},
				"w":   "a",
			},
		},
		"seq tag before an anchor on a flow sequence": {
			input: stringtest.LinesLF("key: !!seq &x [a]", "z: *x"),
			want:  map[string]any{"key": []any{"a"}, "z": []any{"a"}},
		},
		"seq tag before an anchor above a block sequence": {
			input: stringtest.LinesLF("key: !!seq &x", "- a", "z: *x"),
			want:  map[string]any{"key": []any{"a"}, "z": []any{"a"}},
		},
		"set tag before an anchor on a flow mapping": {
			input: stringtest.LinesLF("key: !!set &x {a}", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": nil}, "z": map[string]any{"a": nil}},
		},
		"omap tag before an anchor on a flow sequence": {
			input: stringtest.LinesLF("key: !!omap &x [a: 1]", "z: *x"),
			want: map[string]any{
				"key": []any{map[string]any{"a": uint64(1)}},
				"z":   []any{map[string]any{"a": uint64(1)}},
			},
		},
		"map tag before an anchor at the root": {
			input: "!!map &x {a: b}\n",
			want:  map[string]any{"a": "b"},
		},
		"map tag before an anchor in a flow sequence": {
			input: "[!!map &x {a: b}, *x]\n",
			want:  []any{map[string]any{"a": "b"}, map[string]any{"a": "b"}},
		},
		"map tag before an anchor in a flow mapping": {
			input: "{k: !!map &x {a: b}, z: *x}\n",
			want:  map[string]any{"k": map[string]any{"a": "b"}, "z": map[string]any{"a": "b"}},
		},
		"map tag before an anchor in a block sequence": {
			input: stringtest.LinesLF("- !!map &x {a: b}", "- *x"),
			want:  []any{map[string]any{"a": "b"}, map[string]any{"a": "b"}},
		},
		"map tag above an anchor on a key": {
			// Control: go-yaml reads the anchor x on the key a too.
			input: stringtest.LinesLF("key: !!map", "  &x a: b", "z: *x"),
			want:  map[string]any{"key": map[string]any{"a": "b"}, "z": "a"},
		},
		"folded block that ends the text": {
			// Go-yaml keeps the line break and reads {a: "x\ny"}.
			input: "a: >\n  x\n  y",
			want:  map[string]any{"a": "x y"},
		},
		"folded block that ends the text after an empty line": {
			// Go-yaml reads {a: "x\n\ny"}.
			input: "a: >\n  x\n\n  y",
			want:  map[string]any{"a": "x\ny"},
		},
		"folded block that ends the text after two empty lines": {
			input: "a: >\n  x\n\n\n  y",
			want:  map[string]any{"a": "x\n\ny"},
		},
		"folded block with strip chomping that ends the text": {
			input: "a: >-\n  x\n  y",
			want:  map[string]any{"a": "x y"},
		},
		"folded block with keep chomping that ends the text": {
			input: "a: >+\n  x\n  y",
			want:  map[string]any{"a": "x y"},
		},
		"folded root block that ends the text": {
			input: ">\n x\n y",
			want:  "x y",
		},
		"folded block that ends the text on a line of two runes": {
			// Control: go-yaml folds the line break above "yz" too.
			input: "a: >\n  x\n  yz",
			want:  map[string]any{"a": "x yz"},
		},
		"folded block that ends the text with a more indented line": {
			// Control: YAML keeps the line break above a more indented line.
			input: "a: >\n  x\n   y",
			want:  map[string]any{"a": "x\n y"},
		},
		"literal block that ends the text": {
			// Control: a literal block keeps its line breaks.
			input: "a: |\n  x\n  y",
			want:  map[string]any{"a": "x\ny"},
		},
		"plain scalar with a dash line that ends the text": {
			// Go-yaml keeps the line break and reads {a: "b -c\nd"}.
			input: "a: b\n  -c\n  d",
			want:  map[string]any{"a": "b -c d"},
		},
		"plain scalar with a dash line that ends the text after an empty line": {
			// Go-yaml reads {a: "b -c\n\nd"}.
			input: "a: b\n  -c\n\n  d",
			want:  map[string]any{"a": "b -c\nd"},
		},
		"plain scalar in a sequence with a dash line that ends the text": {
			input: "- b\n  -c\n  d",
			want:  []any{"b -c d"},
		},
		"literal block with strip chomping and a trailing space": {
			// Go-yaml drops the space and reads {a: "x"}.
			input: "a: |-\n  x \n",
			want:  map[string]any{"a": "x "},
		},
		"literal block with strip chomping and a trailing space before a key": {
			input: "a: |-\n  x \nb: 1\n",
			want:  map[string]any{"a": "x ", "b": uint64(1)},
		},
		"literal block with strip chomping and trailing empty lines": {
			input: "a: |-\n  x  \n\n  \n",
			want:  map[string]any{"a": "x  "},
		},
		"literal block with strip chomping and a last line of spaces": {
			// Go-yaml reads {a: "x\n"}. The space past the indent is content.
			input: "a: |-\n  x\n   \n",
			want:  map[string]any{"a": "x\n "},
		},
		"folded block with strip chomping and trailing spaces": {
			// Go-yaml reads {a: "x  y"}.
			input: "a: >-\n  x \n  y \n",
			want:  map[string]any{"a": "x  y "},
		},
		"root literal block with strip chomping and a trailing space": {
			input: "|-\n x \n",
			want:  "x ",
		},
		"literal block with a trailing tab that ends the text": {
			// Go-yaml drops the tab and reads {a: "x"}.
			input: "a: |\n  x\t",
			want:  map[string]any{"a": "x\t"},
		},
		"literal block with a trailing space that ends the text": {
			input: "a: |\n  x ",
			want:  map[string]any{"a": "x "},
		},
		"literal block with strip chomping and a trailing tab that ends the text": {
			input: "a: |-\n  x\t",
			want:  map[string]any{"a": "x\t"},
		},
		"literal block with keep chomping and a trailing space that ends the text": {
			input: "a: |+\n  x ",
			want:  map[string]any{"a": "x "},
		},
		"folded block with a trailing space that ends the text": {
			input: "a: >\n  x ",
			want:  map[string]any{"a": "x "},
		},
		"literal block with trailing spaces and tabs that end the text": {
			input: "a: |\n  x  \t ",
			want:  map[string]any{"a": "x  \t "},
		},
		"literal block with a last line of a tab past the indent that ends the text": {
			input: "a: |\n  x\n  \t",
			want:  map[string]any{"a": "x\n\t"},
		},
		// A leading blank line can hold as many spaces as the first
		// content line that ends the text, or any spaces under an
		// explicit indent.
		"literal block with a blank line as wide as a content rune that ends the text": {
			input: "a: |\n  \n  x",
			want:  map[string]any{"a": "\nx"},
		},
		"literal block with an explicit indent and a wide blank line before a content rune that ends the text": {
			input: "a: |2\n    \n  x",
			want:  map[string]any{"a": "  \nx"},
		},
		"root literal block with a blank line as wide as a content rune that ends the text": {
			input: "--- |\n  \n x",
			want:  "\nx",
		},
		"literal block with a wide blank line and a space that ends the text": {
			input: "a: |\n    \n ",
			want:  map[string]any{"a": ""},
		},
		"literal block with a blank line and a tab past the indent that ends the text": {
			input: "a: |\n \n  \t",
			want:  map[string]any{"a": "\n\t"},
		},
		"literal block with an explicit indent and only a tab that ends the text": {
			// Go-yaml drops the tab and reads {a: ""}.
			input: "a: |2\n  \t",
			want:  map[string]any{"a": "\t"},
		},
		"literal block with only a tab after a space that ends the text": {
			// The first line of an empty block has not set the indent, so
			// the tab after the space is content.
			input: "a: |\n \t",
			want:  map[string]any{"a": "\t"},
		},
		"literal block with only a tab after a space": {
			input: "a: |\n \t\n",
			want:  map[string]any{"a": "\t\n"},
		},
		"literal block with only a tab right of its parent key above a key": {
			// Control: the tab sits right of the parent key, so it is
			// content, and go-yaml reads it the same way.
			input: "foo: |\n \t\nbar: 1\n",
			want:  map[string]any{"foo": "\t\n", "bar": uint64(1)},
		},
		"nested literal block with a tab right of its parent key": {
			// Control: go-yaml reads the tab as content too.
			input: "a:\n  b: |\n   \tfoo\n",
			want:  map[string]any{"a": map[string]any{"b": "\tfoo\n"}},
		},
		"literal block in a sequence with a tab right of its entry": {
			// Control: go-yaml reads the tab as content too.
			input: "- |\n \tfoo\n",
			want:  []any{"\tfoo\n"},
		},
		"literal block on the line below its key with a tab right of the key": {
			// Control: go-yaml reads the tab as content too.
			input: "a:\n  |\n  \tfoo\n",
			want:  map[string]any{"a": "\tfoo\n"},
		},
		"literal block under an anchored key with only a tab right of the key": {
			// Control: the tab sits right of the anchor, which opens the
			// key, so it is content. Go-yaml reads it the same way.
			input: "&x a: |\n \t\n",
			want:  map[string]any{"a": "\t\n"},
		},
		"nested literal block under an anchored key with only a tab right of the key": {
			// Control: go-yaml reads the tab as content too.
			input: "a:\n  &x b: |\n   \t\n",
			want:  map[string]any{"a": map[string]any{"b": "\t\n"}},
		},
		"literal block of a quoted explicit key with only a tab right of the colon": {
			// Control: go-yaml reads the tab as content too.
			input: "? \"a\"\n: |\n \t\n",
			want:  map[string]any{"a": "\t\n"},
		},
		"literal block under an alias key with only a tab right of the key": {
			// Control: go-yaml reads the tab as content too.
			input: "x: &a k\ny:\n  z: 1\n*a : |\n \t\n",
			want: map[string]any{
				"x": "k",
				"y": map[string]any{"z": uint64(1)},
				"k": "\t\n",
			},
		},
		"literal block with strip chomping and only a tab that ends the text": {
			input: "a: |2-\n  \t",
			want:  map[string]any{"a": "\t"},
		},
		"literal block with keep chomping and only a tab that ends the text": {
			input: "a: |2+\n  \t",
			want:  map[string]any{"a": "\t"},
		},
		"folded block with an explicit indent and only a tab that ends the text": {
			input: "a: >2\n  \t",
			want:  map[string]any{"a": "\t"},
		},
		"literal block with a last line of the indent that ends the text": {
			// Control: the spaces of the indent stay out of the value.
			input: "a: |\n  x\n  ",
			want:  map[string]any{"a": "x\n"},
		},
		"literal block with clip chomping and a trailing space": {
			// Control: go-yaml keeps the space before a line break too.
			input: "a: |\n  x \n",
			want:  map[string]any{"a": "x \n"},
		},
		"plain scalar with a dash line and trailing spaces that end the text": {
			// Control: a plain scalar drops the spaces that end it.
			input: "a: b\n  -c  ",
			want:  map[string]any{"a": "b -c"},
		},
		"plain scalar with a dash line and trailing spaces": {
			input: "a: b\n  -c  \n",
			want:  map[string]any{"a": "b -c"},
		},
		"plain scalar with a dash line and a trailing tab that ends the text": {
			input: "a: b\n  -c\t",
			want:  map[string]any{"a": "b -c"},
		},
		"plain scalar with a dash line and a last line of a tab that ends the text": {
			// Control: the tab check at the end of the text covers only
			// block scalars.
			input: "a: b\n  -c\n\t",
			want:  map[string]any{"a": "b -c"},
		},
		"key after a literal block with keep chomping and an empty line": {
			// Go-yaml refuses the key: "could not find multi-line content".
			input: stringtest.LinesLF("a: |+", "", "b: 1"),
			want:  map[string]any{"a": "\n", "b": uint64(1)},
		},
		"key after a folded block with keep chomping and an empty line": {
			input: stringtest.LinesLF("a: >+", "", "b: 1"),
			want:  map[string]any{"a": "\n", "b": uint64(1)},
		},
		"key after a block with keep chomping, a comment, and an empty line": {
			input: stringtest.LinesLF("a: |+ # c", "", "b: 1"),
			want:  map[string]any{"a": "\n", "b": uint64(1)},
		},
		"comment line after a block with keep chomping and an empty line": {
			input: stringtest.LinesLF("a: |+", "", "# c", "b: 1"),
			want:  map[string]any{"a": "\n", "b": uint64(1)},
		},
		"item after a block with keep chomping and an empty line": {
			input: stringtest.LinesLF("- |+", "", "- b"),
			want:  []any{"\n", "b"},
		},
		"value after an explicit key of a block with keep chomping and an empty line": {
			input: stringtest.LinesLF("? |+", "", ": 1"),
			want:  map[string]any{"\n": uint64(1)},
		},
		"nested key after a block with keep chomping and an empty line": {
			input: stringtest.LinesLF("a:", "  b: |+", "", "  c: 1"),
			want:  map[string]any{"a": map[string]any{"b": "\n", "c": uint64(1)}},
		},
		"key after a block with keep chomping and two empty lines": {
			input: stringtest.LinesLF("a: |+", "", "", "b: 1"),
			want:  map[string]any{"a": "\n\n", "b": uint64(1)},
		},
		"key after a block with keep chomping and a line of spaces": {
			// Control: go-yaml reads a blank line that holds spaces.
			input: stringtest.LinesLF("a: |+", "  ", "b: 1"),
			want:  map[string]any{"a": "\n", "b": uint64(1)},
		},
		"literal block with keep chomping without a line": {
			// Go-yaml reads "\n": keep chomping keeps one line feed per
			// empty line, and the block holds none.
			input: "a: |+\n",
			want:  map[string]any{"a": ""},
		},
		"folded block with keep chomping without a line": {
			input: "a: >+\n",
			want:  map[string]any{"a": ""},
		},
		"block with keep chomping without a line, with CRLF": {
			input: "a: |+\r\n",
			want:  map[string]any{"a": ""},
		},
		"root block with keep chomping without a line": {
			input: "|+\n",
			want:  "",
		},
		"root block with keep chomping without a line after a document start": {
			input: "--- |+\n",
			want:  "",
		},
		"item of a block with keep chomping without a line": {
			input: "- |+\n",
			want:  []any{""},
		},
		"key after a block with keep chomping without a line": {
			// Go-yaml refuses the key: "could not find multi-line content".
			input: stringtest.LinesLF("a: |+", "b: 1"),
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"key after a block with keep chomping without a line, with CRLF": {
			input: stringtest.LinesCRLF("a: |+", "b: 1"),
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"comment line after a block with keep chomping without a line": {
			input: stringtest.LinesLF("a: |+", "# c", "b: 1"),
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"key after a block with keep chomping and a comment without a line": {
			input: stringtest.LinesLF("a: |+ # c", "b: 1"),
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"item after a block with keep chomping without a line": {
			input: stringtest.LinesLF("- |+", "- b"),
			want:  []any{"", "b"},
		},
		"value after an explicit key of a block with keep chomping without a line": {
			input: stringtest.LinesLF("? |+", ": 1"),
			want:  map[string]any{"": uint64(1)},
		},
		"nested key after a block with keep chomping without a line": {
			input: stringtest.LinesLF("a:", "  b: |+", "  c: 1"),
			want:  map[string]any{"a": map[string]any{"b": "", "c": uint64(1)}},
		},
		"alias of an anchored block with keep chomping without a line": {
			input: stringtest.LinesLF("a: &x |+", "b: *x"),
			want:  map[string]any{"a": "", "b": ""},
		},
		"document end after a block with keep chomping without a line": {
			input: stringtest.LinesLF("a: |+", "..."),
			want:  map[string]any{"a": ""},
		},
		"block with keep chomping and an empty line that ends the text": {
			// Control: the empty line reads as a line feed.
			input: "a: |+\n\n",
			want:  map[string]any{"a": "\n"},
		},
		"block with keep chomping and two empty lines that end the text": {
			input: "a: |+\n\n\n",
			want:  map[string]any{"a": "\n\n"},
		},
		"root block with keep chomping and an empty line": {
			input: "|+\n\n",
			want:  "\n",
		},
		"tab line in a mapping": {
			// Go-yaml refuses the tab as a tab used as indentation.
			input: "a: 1\n\t\nb: 2\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"tab before a comment in a mapping": {
			input: "a: 1\n\t# c\nb: 2\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"tab and space line in a mapping": {
			input: "a: 1\n\t \nb: 2\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"tab line that ends a mapping": {
			input: "a: 1\n\t\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab that ends the text": {
			input: "a: 1\n\t",
			want:  map[string]any{"a": uint64(1)},
		},
		"tab line before a nested mapping": {
			input: "a:\n\t\n  b: 1\n",
			want:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"tab line between a tag and a nested mapping": {
			input: "a: !!map\n\t\n  b: 1\n",
			want:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"tab line between an anchor and a nested mapping": {
			input: "a: &x\n\t\n  b: 1\n",
			want:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"tab line after an empty value": {
			// The empty value of a is a node without content and the
			// comment lines after it, and the tab line is a comment line.
			input: "a:\n\t\nb: 1\n",
			want:  map[string]any{"a": nil, "b": uint64(1)},
		},
		"tab line in a sequence": {
			input: "- 1\n\t\n- 2\n",
			want:  []any{uint64(1), uint64(2)},
		},
		"tab line that ends a sequence": {
			input: "- a\n\t\n",
			want:  []any{"a"},
		},
		"tab line in a sequence in column 1 under a key": {
			input: "a:\n- 1\n\t\n- 2\n",
			want:  map[string]any{"a": []any{uint64(1), uint64(2)}},
		},
		"tab line in a nested mapping": {
			input: "a:\n  b: 1\n\t\n  c: 2\n",
			want:  map[string]any{"a": map[string]any{"b": uint64(1), "c": uint64(2)}},
		},
		"space and tab line in a nested mapping": {
			input: "a:\n  b: 1\n \t\n  c: 2\n",
			want:  map[string]any{"a": map[string]any{"b": uint64(1), "c": uint64(2)}},
		},
		"tab line in a nested mapping with a plain value": {
			input: "a:\n  b: x\n\t\n  c: 1\n",
			want:  map[string]any{"a": map[string]any{"b": "x", "c": uint64(1)}},
		},
		"tab line with crlf in a mapping": {
			input: "a: 1\r\n\t\r\nb: 2\r\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"tab line after a plain scalar that a dash line continues": {
			// Go-yaml refuses the tab with "found a tab character where an
			// indentation space is expected".
			input: "a: b\n  -c\n\t\n",
			want:  map[string]any{"a": "b -c"},
		},
		"tab line before a key after a plain scalar that a dash line continues": {
			input: "a: b\n  -c\n\t\nd: 1\n",
			want:  map[string]any{"a": "b -c", "d": uint64(1)},
		},
		"tab line after an entry that a dash line continues": {
			input: "- b\n  -c\n\t\n",
			want:  []any{"b -c"},
		},
		"tab and spaces line before a key after a plain scalar that a dash line continues": {
			// The spaces after the tab do not join the scalar.
			input: "a: b\n  -c\n\t  \nd: 1\n",
			want:  map[string]any{"a": "b -c", "d": uint64(1)},
		},
		"space, tab, and space line before a key after a plain scalar that a dash line continues": {
			input: "a: b\n  -c\n \t \nd: 1\n",
			want:  map[string]any{"a": "b -c", "d": uint64(1)},
		},
		"tab and spaces that end the text after a plain scalar that a dash line continues": {
			input: "a: b\n  -c\n\t \t",
			want:  map[string]any{"a": "b -c"},
		},
		"tab and spaces line before a key after a nested plain scalar that a dash line continues": {
			input: "a:\n  b: c\n    -d\n  \t   \n  e: 1\n",
			want:  map[string]any{"a": map[string]any{"b": "c -d", "e": uint64(1)}},
		},
		"spaces and tab line after a plain scalar that a dash line continues": {
			// Go-yaml reads {a: "b -c\n\t"}, so the tab joins the scalar.
			input: "a: b\n  -c\n  \t\n",
			want:  map[string]any{"a": "b -c"},
		},
		"spaces and tab line before a key after a plain scalar that a dash line continues": {
			input: "a: b\n  -c\n  \t\nd: 1\n",
			want:  map[string]any{"a": "b -c", "d": uint64(1)},
		},
		"folded value below the colon of a block sequence explicit key": {
			// Go-yaml refuses a block sequence as an explicit key. Its
			// lexer takes the indent of the value from the "-", so it
			// gives the folded scalar no content.
			input: "? - a\n: >\n  b\n",
			want:  map[string]any{"[a]": "b\n"},
		},
		"plain value on two lines below the colon of a block sequence explicit key": {
			input: "? - a\n: b\n  c\n",
			want:  map[string]any{"[a]": "b c"},
		},
		"folded value below the colon of a nested block sequence explicit key": {
			input: "complex3:\n  ? - a\n  : >\n    b\n",
			want:  map[string]any{"complex3": map[string]any{"[a]": "b\n"}},
		},
		"literal value below the colon of a double-quoted explicit key": {
			// Go-yaml takes the indent of the value from the quote of the
			// key, so it refuses the second line of the value here and in
			// the next two texts. A ":" that opens its line sets that
			// indent here.
			input: "? \"k\"\n: |\n  v\n",
			want:  map[string]any{"k": "v\n"},
		},
		"plain value on two lines below the colon of a double-quoted explicit key": {
			input: "? \"k\"\n: b\n  c\n",
			want:  map[string]any{"k": "b c"},
		},
		"literal value below the colon of a nested double-quoted explicit key": {
			input: "k:\n  ? \"a\"\n  : |\n    v\n  z: 1\n",
			want:  map[string]any{"k": map[string]any{"a": "v\n", "z": uint64(1)}},
		},
		"compact mapping as an explicit key above a key": {
			// Go-yaml reads c as the key and d as its value, so it reads
			// {v: {c: d, b: 2}}. It refuses the other texts of a compact
			// mapping key with a ":" below the key or on a later line.
			input: "v:\n  ? c: d\n  b: 2\n",
			want:  map[string]any{"v": map[string]any{"map[c:d]": nil, "b": uint64(2)}},
		},
		"compact mapping as an explicit key with a value": {
			input: "? c: d\n: e\n",
			want:  map[string]any{"map[c:d]": "e"},
		},
		"compact mapping as an explicit key in a sequence entry": {
			input: "- ? c: d\n  : e\n",
			want:  []any{map[string]any{"map[c:d]": "e"}},
		},
		"compact mapping of two entries as an explicit key": {
			input: "? c: d\n  e: f\n: g\n",
			want:  map[string]any{"map[c:d e:f]": "g"},
		},
		"compact mapping as an explicit key with a block mapping value": {
			// Spec example 8.19.
			input: "- sun: yellow\n- ? earth: blue\n  : moon: white\n",
			want: []any{
				map[string]any{"sun": "yellow"},
				map[string]any{"map[earth:blue]": map[string]any{"moon": "white"}},
			},
		},
		"compact mapping with an anchored key as an explicit key": {
			input: "? &k a: b\n: c\n",
			want:  map[string]any{"map[a:b]": "c"},
		},
		"compact mapping with a tagged key as an explicit key": {
			input: "? !t a: b\n: c\n",
			want:  map[string]any{"map[a:b]": "c"},
		},
		"compact mapping as an explicit key above a comment line": {
			input: "? a: b\n# c\n: d\n",
			want:  map[string]any{"map[a:b]": "d"},
		},
		"compact mapping with a flow sequence value as an explicit key": {
			input: "? a: [b]\n: c\n",
			want:  map[string]any{"map[a:[b]]": "c"},
		},
		"compact mapping below the indicator of an explicit key": {
			input: "? \n  c: d\n: e\n",
			want:  map[string]any{"map[c:d]": "e"},
		},
		"compact mapping below the indicator of an explicit key before a line break": {
			input: "?\n  c: d\n: e\n",
			want:  map[string]any{"map[c:d]": "e"},
		},
		"explicit key mapping as an explicit key": {
			// Go-yaml groups the outer "?" with the inner one, and it refuses
			// the inner "?" as a scalar.
			input: "? ? a\n",
			want:  map[string]any{"map[a:<nil>]": nil},
		},
		"explicit key mapping as an explicit key with a value": {
			input: "? ? a\n: b\n",
			want:  map[string]any{"map[a:<nil>]": "b"},
		},
		"explicit key mapping with a value as an explicit key": {
			input: "? ? a\n  : b\n: c\n",
			want:  map[string]any{"map[a:b]": "c"},
		},
		"explicit key mapping as an explicit key in a sequence entry": {
			input: "- ? ? a\n",
			want:  []any{map[string]any{"map[a:<nil>]": nil}},
		},
		"explicit key mapping as an explicit key in a nested mapping": {
			input: "a:\n  ? ? b\n",
			want:  map[string]any{"a": map[string]any{"map[b:<nil>]": nil}},
		},
		"explicit key mapping as an explicit key in the value of an explicit key": {
			input: "? a\n: ? ? b\n",
			want:  map[string]any{"a": map[string]any{"map[b:<nil>]": nil}},
		},
		"explicit key mapping below the indicator of an explicit key": {
			input: "? \n  ? a\n",
			want:  map[string]any{"map[a:<nil>]": nil},
		},
		"explicit key mapping below the indicator of an explicit key with a value": {
			input: "? \n  ? a\n: b\n",
			want:  map[string]any{"map[a:<nil>]": "b"},
		},
		"explicit key mapping below the indicator of an explicit key with another value": {
			input: "? \n  ? a\n: c\n",
			want:  map[string]any{"map[a:<nil>]": "c"},
		},
		"explicit flow sequence key mapping as an explicit key": {
			input: "? ? [a]\n",
			want:  map[string]any{"map[[a]:<nil>]": nil},
		},
		"explicit flow sequence key mapping as an explicit key with a value": {
			input: "? ? [a]\n: b\n",
			want:  map[string]any{"map[[a]:<nil>]": "b"},
		},
		"explicit key mapping as an explicit key above a comment line": {
			input: "? ? a\n# c\n: b\n",
			want:  map[string]any{"map[a:<nil>]": "b"},
		},
		"explicit flow sequence key mapping as an explicit key above a comment line": {
			input: "? ? [a]\n# c\n: b\n",
			want:  map[string]any{"map[[a]:<nil>]": "b"},
		},
		"explicit key mapping nested twice as an explicit key": {
			input: "? ? ? a\n",
			want:  map[string]any{"map[map[a:<nil>]:<nil>]": nil},
		},
		"explicit key mapping nested twice as an explicit key with a value": {
			input: "? ? ? a\n: b\n",
			want:  map[string]any{"map[map[a:<nil>]:<nil>]": "b"},
		},
		"explicit key mapping of two keys as an explicit key": {
			input: "? ? a\n  ? b\n: c\n",
			want:  map[string]any{"map[a:<nil> b:<nil>]": "c"},
		},
		"explicit key mapping with a value below the indicator of an explicit key": {
			input: "? \n  ? a\n  : b\n: c\n",
			want:  map[string]any{"map[a:b]": "c"},
		},
		"explicit compact mapping key mapping as an explicit key": {
			input: "? ? a: b\n",
			want:  map[string]any{"map[map[a:b]:<nil>]": nil},
		},
		"explicit block sequence key mapping as an explicit key": {
			input: "? ? - a\n: b\n",
			want:  map[string]any{"map[[a]:<nil>]": "b"},
		},
		"explicit key mapping below the indicator of an explicit key before a line break": {
			input: "?\n  ? a\n: c\n",
			want:  map[string]any{"map[a:<nil>]": "c"},
		},
		"literal value below the colon of a flow mapping explicit key": {
			// Go-yaml takes the indent of the value from the last key
			// inside the flow mapping.
			input: "? {a: b}\n: |\n  x\n",
			want:  map[string]any{"map[a:b]": "x\n"},
		},
		"folded value below the colon of a flow mapping explicit key": {
			input: "? {a: b}\n: >\n  x\n",
			want:  map[string]any{"map[a:b]": "x\n"},
		},
		"plain value on two lines below the colon of a flow mapping explicit key": {
			input: "? {a: b}\n: b\n  c\n",
			want:  map[string]any{"map[a:b]": "b c"},
		},
		"literal value at the column of a long key inside a flow mapping explicit key": {
			input: "? {abc: b}\n: |\n   x\n",
			want:  map[string]any{"map[abc:b]": "x\n"},
		},
		"literal value below the colon of a flow sequence explicit key that holds a pair": {
			// Go-yaml takes the indent of the value from the key of the
			// pair inside the flow sequence.
			input: "? [a: b]\n: |\n  v\n",
			want:  map[string]any{"[map[a:b]]": "v\n"},
		},
		"plain value on two lines below the colon of a flow sequence explicit key that holds a pair": {
			input: "? [a: b]\n: x\n  y\n",
			want:  map[string]any{"[map[a:b]]": "x y"},
		},
		"plain value on two lines below an anchored key": {
			// Go-yaml ends the value at the column of the key's scalar, not
			// at the column of its anchor, so it refuses the second line.
			input: "&k a: b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below a key with a numeric anchor name": {
			input: "&1 a: b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below a tagged key": {
			input: "!!str a: b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below an anchored and tagged key": {
			input: "&k !!str a: b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below a key with a tag before its anchor": {
			input: "!t &k a: b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below an anchored double-quoted key": {
			input: "&k \"a\": b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below an anchored single-quoted key": {
			input: "&k 'a': b\n  c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below an anchored key at the column of its value": {
			input: "&k a: b\n   c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on two lines below an anchored key right of its anchor": {
			input: "&k a: b\n c\n",
			want:  map[string]any{"a": "b c"},
		},
		"plain value on three lines below an anchored key": {
			input: "&k a: b\n  c\n  d\n",
			want:  map[string]any{"a": "b c d"},
		},
		"plain value on two lines below an anchored key before the next key": {
			input: "&k a: b\n  c\nd: e\n",
			want:  map[string]any{"a": "b c", "d": "e"},
		},
		"plain value on two lines below an anchored key in a sequence": {
			input: "- &k a: b\n   c\n",
			want:  []any{map[string]any{"a": "b c"}},
		},
		"plain value on two lines below an anchored key in a nested sequence": {
			input: "- - &k a: b\n     c\n",
			want:  []any{[]any{map[string]any{"a": "b c"}}},
		},
		"plain value on two lines below an anchored key in a nested mapping": {
			input: "x:\n  &k a: b\n   c\n",
			want:  map[string]any{"x": map[string]any{"a": "b c"}},
		},
		"literal value below a key with a tilde anchor name": {
			// YAML takes "~" as an anchor name, because ns-anchor-char
			// excludes only the flow indicators.
			input: "&~ a: |\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal value below an anchored key": {
			// Go-yaml ends the block scalar before its content.
			input: "&k a: |\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"folded value below an anchored key": {
			input: "&k a: >\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal value below a tagged key in a sequence": {
			input: "- !t a: |\n   x\n",
			want:  []any{map[string]any{"a": "x\n"}},
		},
		"literal value with an indentation indicator below an anchored key": {
			// Go-yaml adds the indentation indicator to the column of the
			// key's scalar, not to the column of its anchor.
			input: "&k a: |2\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal value with an indentation indicator and one more space below an anchored key": {
			input: "&k a: |2\n   x\n",
			want:  map[string]any{"a": " x\n"},
		},
		"literal value with an indentation indicator and two more spaces below an anchored key": {
			input: "&k a: |2\n    x\n",
			want:  map[string]any{"a": "  x\n"},
		},
		"root literal scalar with text in column 1": {
			// YAML gives the root node the parent indent -1, so the text of a
			// root block scalar can start in column 1. Go-yaml refuses the
			// text with "could not find multi-line content".
			input: "|\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar after a marker with text in column 1": {
			input: "--- |\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar with a number in column 1": {
			input: "|\n1\n",
			want:  "1\n",
		},
		"root literal scalar with strip chomping and text in column 1": {
			input: "|-\nfoo\n",
			want:  "foo",
		},
		"root literal scalar with empty lines before text in column 1": {
			input: "|\n\n\nfoo\n",
			want:  "\n\nfoo\n",
		},
		"root literal scalar with keep chomping and text in column 1": {
			input: "|+\n\nfoo\n",
			want:  "\nfoo\n",
		},
		"root folded scalar with keep chomping and text in column 1": {
			input: ">+\n\nfoo\n",
			want:  "\nfoo\n",
		},
		"root literal scalar with keep chomping and a comment line in column 1": {
			input: "|+\n\n# c\n",
			want:  "\n# c\n",
		},
		"root literal scalar with keep chomping and a comment line in column 1, with CRLF": {
			input: "|+\r\n\r\n# c\r\n",
			want:  "\n# c\n",
		},
		"root literal scalar with keep chomping and text in column 1, with CRLF": {
			input: "|+\r\n\r\nfoo\r\n",
			want:  "\nfoo\n",
		},
		"root literal scalar with a tab line": {
			// Go-yaml refuses the tab with "found a tab character where an
			// indentation space is expected".
			input: "|\n\t\n",
			want:  "\t\n",
		},
		"root literal scalar after a marker with a tab line": {
			input: "--- |\n\t\n",
			want:  "\t\n",
		},
		"root literal scalar after a marker with a tab in column 1": {
			input: "--- |\n\tx\n",
			want:  "\tx\n",
		},
		"root literal scalar with a tab that ends the text": {
			input: "|\n\t",
			want:  "\t",
		},
		"root literal scalar below an anchor": {
			input: "&a\n|\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar below a tag": {
			input: "!foo\n|\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar below an anchor and a comment line": {
			input: "&a\n# c\n|\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar below an anchor after a marker": {
			input: "--- &a\n|\nfoo\n",
			want:  "foo\n",
		},
		"root literal scalar below an anchor with a tab line": {
			input: "&a\n|\n\t\n",
			want:  "\t\n",
		},
		"root literal scalar that holds a key line": {
			// A root block whose text starts in column 1 takes every later
			// line up to a document marker.
			input: "|\nfoo\nbar: 1\n",
			want:  "foo\nbar: 1\n",
		},
		"root literal scalar that holds a comment line": {
			input: "|\n# c\n",
			want:  "# c\n",
		},
		"root literal scalar header above a document end marker": {
			// A document marker on the line below a root header ends the
			// empty block. Go-yaml refuses the bare header with "could not
			// find multi-line content", and it reads the marker below a
			// header after "---" as text.
			input: "|\n...\n",
			want:  "",
		},
		"root folded scalar header above a document end marker": {
			input: ">\n...\n",
			want:  "",
		},
		"root literal scalar header after a marker above a document end marker": {
			input: "--- |\n...\n",
			want:  "",
		},
		"root literal scalar header with a comment above a document end marker": {
			input: "| # c\n...\n",
			want:  "",
		},
		"root literal scalar with an indentation indicator": {
			// An indentation indicator at the root counts from column 1. Go-yaml
			// counts from column 0 after "---" or a tag, so it reads "  x\n".
			input: "|2\n   x\n",
			want:  " x\n",
		},
		"root literal scalar with an indentation indicator after a marker": {
			input: "--- |2\n   x\n",
			want:  " x\n",
		},
		"root literal scalar with an indentation indicator after a tag": {
			input: "!!str |2\n   x\n",
			want:  " x\n",
		},
		"root literal scalar with an indentation indicator and strip chomping": {
			input: "|2-\n   x\n  y\n",
			want:  " x\ny",
		},
		"literal scalar with an indentation indicator under a tagged empty key": {
			// The ":" of a tagged empty key sets the indent at the column
			// of the tag, so the indentation indicator counts from column
			// 1. Go-yaml counts from column 0 and reads {"": "  x\n"}.
			input: "!!str : |2\n   x\n",
			want:  map[string]any{"": " x\n"},
		},
		"literal scalar with an indentation indicator under a nested tagged empty key": {
			// Go-yaml counts from the column of the key a and reads
			// {a: {"": "   x\n"}}.
			input: "a:\n  !!str : |2\n     x\n",
			want:  map[string]any{"a": map[string]any{"": " x\n"}},
		},
		"literal scalar with an indentation indicator under a nested alias key": {
			// Go-yaml counts from the column of the key b and reads
			// {k: "   x\n"} as the value of b.
			input: "a: &x k\nb:\n  *x : |2\n     x\n",
			want:  map[string]any{"a": "k", "b": map[string]any{"k": " x\n"}},
		},
		"literal scalar with an indentation indicator under an alias key in a sequence entry": {
			// Go-yaml counts from the column of the "-" and reads "  x\n".
			input: "- &x k\n- *x : |2\n    x\n",
			want:  []any{"k", map[string]any{"k": "x\n"}},
		},
		"plain value after a tagged empty key": {
			// Go-yaml folds the next line into the value and refuses the
			// ":" after it.
			input: "!!str : b\nc: d\n",
			want:  map[string]any{"": "b", "c": "d"},
		},
		"anchor on an empty key": {
			// Go-yaml refuses the ":" as an invalid key.
			input: "&x : b\n",
			want:  map[string]any{"null": "b"},
		},
		"tag on an empty key": {
			input: "!t : b\n",
			want:  map[string]any{"null": "b"},
		},
		"tag and anchor on an empty key": {
			input: "!t &x : b\n",
			want:  map[string]any{"null": "b"},
		},
		"string tag and anchor on an empty key": {
			input: "!!str &x : a\n",
			want:  map[string]any{"": "a"},
		},
		"sequence tag on an empty key": {
			input: "!!seq : a\n",
			want:  map[string]any{"null": "a"},
		},
		"anchor on an empty key before a pair": {
			// Go-yaml refuses the ":" as an invalid key. After a fix of
			// the key alone, its lexer folds the next line into the
			// value.
			input: "&a : a\nb: 1\n",
			want:  map[string]any{"null": "a", "b": uint64(1)},
		},
		"anchor on an empty key before a pair in a sequence entry": {
			input: "- &a : a\n  b: 1\n",
			want:  []any{map[string]any{"null": "a", "b": uint64(1)}},
		},
		"anchor on an empty key in a nested mapping": {
			input: "a:\n  &x : b\n  c: d\n",
			want:  map[string]any{"a": map[string]any{"null": "b", "c": "d"}},
		},
		"alias of an anchored empty key with an integer tag": {
			// Go-yaml puts the anchor on the mapping and refuses the
			// second ":".
			input: "&x !!int : a\nb: *x\n",
			want:  map[string]any{"0": "a", "b": 0},
		},
		"unreserved secondary tag on a key of a flow mapping": {
			// Go-yaml refuses a "!!" tag that it does not reserve before a
			// key of a flow mapping.
			input: "{!!x a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag on a key before a pair": {
			input: "{!!x a: 1, b: 2}\n",
			want:  map[string]any{"a": uint64(1), "b": uint64(2)},
		},
		"unreserved secondary tag on a key after a pair": {
			input: "{c: d, !!x a: 1}\n",
			want:  map[string]any{"a": uint64(1), "c": "d"},
		},
		"unreserved secondary tag with a longer name on a quoted key": {
			input: "{!!foo \"a\": 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag on an explicit key": {
			// Go-yaml puts the tag on a null key and refuses the ":".
			input: "{? !!x a : 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag above an explicit key": {
			input: "{? !!x\n a : 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag above an implicit key": {
			input: "{!!x\n a: b}\n",
			want:  map[string]any{"a": "b"},
		},
		"unreserved secondary tag before an anchor of a key": {
			input: "{!!x &k a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag after an anchor of a key": {
			input: "{&k !!x a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved secondary tag on an integer key": {
			input: "{!!x 1: 2}\n",
			want:  map[string]any{"1": uint64(2)},
		},
		"unreserved secondary tag on a key without content": {
			input: "{!!x : 1}\n",
			want:  map[string]any{"null": uint64(1)},
		},
		"unreserved secondary tag above an explicit key of a single pair": {
			// Go-yaml puts the tag on a null key and reads "a" as the value.
			input: "[? !!x\n a]\n",
			want:  []any{map[string]any{"a": nil}},
		},
		"three dots before a rune of a plain scalar": {
			// Go-yaml reads a document end marker, and it refuses the x
			// after it.
			input: "...x\n",
			want:  "...x",
		},
		"three dots before a hash": {
			// Go-yaml reads a document end marker and a comment, so it
			// reads null.
			input: "...#c\n",
			want:  "...#c",
		},
		"three dots before a rune below a plain scalar": {
			input: "a\n...x\n",
			want:  "a ...x",
		},
		"three dots before a rune of a key": {
			// Go-yaml reads a document end marker and the key x.
			input: "...x: 1\n",
			want:  map[string]any{"...x": uint64(1)},
		},
		"three dots before a rune in a flow sequence": {
			input: "[\n...x\n]\n",
			want:  []any{"...x"},
		},
		"tagged implicit key without a colon": {
			// Go-yaml refuses each implicit key of a flow mapping with only
			// properties and no ":", other than a lone secondary scalar tag
			// before a ",". Each key reads as its explicit form, such as
			// "{? !t}".
			input: "{!t}\n",
			want:  map[string]any{"null": nil},
		},
		"anchored implicit key without a colon": {
			input: "{&x}\n",
			want:  map[string]any{"null": nil},
		},
		"anchored implicit key without a colon after a pair": {
			input: "{a: b, &x}\n",
			want:  map[string]any{"a": "b", "null": nil},
		},
		"anchored implicit key without a colon before a pair": {
			input: "{&x , a: b}\n",
			want:  map[string]any{"null": nil, "a": "b"},
		},
		"tagged implicit key without a colon before a pair": {
			input: "{!t , a: b}\n",
			want:  map[string]any{"null": nil, "a": "b"},
		},
		"tagged and anchored implicit key without a colon": {
			input: "{!t &x}\n",
			want:  map[string]any{"null": nil},
		},
		"anchored and tagged implicit key without a colon": {
			input: "{&x !t}\n",
			want:  map[string]any{"null": nil},
		},
		"implicit key under an integer tag and an anchor without a colon": {
			input: "{!!int &x ,}\n",
			want:  map[string]any{"0": nil},
		},
		"implicit key under a string tag and an anchor without a colon": {
			input: "{!!str &x}\n",
			want:  map[string]any{"": nil},
		},
		"anchored implicit key under an integer tag without a colon": {
			input: "{&x !!int}\n",
			want:  map[string]any{"0": nil},
		},
		"implicit key under a sequence tag without a colon": {
			input: "{!!seq}\n",
			want:  map[string]any{"[]": nil},
		},
		"implicit key under a map tag without a colon": {
			input: "{!!map}\n",
			want:  map[string]any{"null": nil},
		},
		"implicit key under a verbatim tag without a colon": {
			input: "{!<tag:x>}\n",
			want:  map[string]any{"null": nil},
		},
		"tagged implicit key above the end of a flow mapping": {
			input: "{!t\n}\n",
			want:  map[string]any{"null": nil},
		},
		"anchored implicit key before a comment": {
			input: "{&x # c\n}\n",
			want:  map[string]any{"null": nil},
		},
		"anchored implicit key without a colon before an alias of it": {
			input: "{&x , k: *x}\n",
			want:  map[string]any{"null": nil, "k": nil},
		},
		"implicit key under a string tag without a colon": {
			// Control: these keys read as they did before keys of any
			// properties without a ":" did.
			input: "{!!str}\n",
			want:  map[string]any{"": nil},
		},
		"implicit key under an integer tag without a colon before a pair": {
			input: "{!!int , a: b}\n",
			want:  map[string]any{"0": nil, "a": "b"},
		},
		"anchored implicit key with content": {
			input: "{&x a}\n",
			want:  map[string]any{"a": nil},
		},
		"tagged and anchored implicit key with content": {
			input: "{!t &x a}\n",
			want:  map[string]any{"a": nil},
		},
		"literal scalar below a str tag": {
			// Go-yaml refuses the header with "value is not allowed in
			// this context".
			input: "!!str\n|\n  foo\n",
			want:  "foo\n",
		},
		"folded scalar below a str tag": {
			input: "!!str\n>\n  foo\n",
			want:  "foo\n",
		},
		"literal scalar below an anchor and a str tag": {
			input: "&a !!str\n|\n  foo\n",
			want:  "foo\n",
		},
		"literal scalar below a str tag on the document header": {
			input: "--- !!str\n|\n  foo\n",
			want:  "foo\n",
		},
		"literal scalar below a str tag and a comment line": {
			input: "!!str\n# c\n|\n foo\n",
			want:  "foo\n",
		},
		"literal scalar below a str tag before a document end": {
			input: "!!str\n|\n  foo\n...\n",
			want:  "foo\n",
		},
		"literal scalar with an indentation indicator below a str tag": {
			input: "!!str\n|2\n   x\n",
			want:  " x\n",
		},
		"literal scalar with text in column 1 below a str tag": {
			input: "!!str\n|\nfoo\n",
			want:  "foo\n",
		},
		"literal value below a str tag": {
			input: "a: !!str\n  |\n   foo\nb: 1\n",
			want:  map[string]any{"a": "foo\n", "b": uint64(1)},
		},
		"literal sequence entry below a str tag": {
			input: "- !!str\n  |\n   foo\n- x\n",
			want:  []any{"foo\n", "x"},
		},
		"version and tag directives before the header": {
			// Go-yaml refuses the first directive with "unexpected
			// directive value. Document not started".
			input: "%YAML 1.2\n%TAG !e! tag:e.com,2000:\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"two tag directives before the header": {
			input: "%TAG !e! tag:e.com,2000:\n%TAG !f! tag:f.com,2000:\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tag directive whose words tabs separate": {
			// Go-yaml reads the directive as one unknown word, drops it,
			// and reads 0.
			input: "%TAG\t!!\ttag:example.com,2000:app/\n---\n!!int 1 - 3\n",
			want:  "1 - 3",
		},
		"tag directive whose words several tabs separate": {
			input: "%TAG\t!!\t\ttag:example.com,2000:app/\t\n---\n!!int 1 - 3\n",
			want:  "1 - 3",
		},
		"tag directive whose parameters a tab separates": {
			// Go-yaml refuses the directive with "unexpected format TAG
			// directive".
			input: "%TAG !e!\ttag:x:\n---\na: !e!x 1\n",
			want:  map[string]any{"a": "1"},
		},
		"unknown directive whose words a tab separates": {
			input: "%FOO\tbar\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a dash after a tab": {
			input: "%FOO a\t-\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a question mark after a tab": {
			input: "%FOO a\t?\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"tag directive with a dash after a tab": {
			input: "%TAG !e!\t-\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a quote after a tab": {
			input: "%FOO a\t'x\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a quote after a space": {
			// Go-yaml opens a quoted scalar at the quote and refuses the
			// "---" inside it.
			input: "%FOO a 'x\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a double quote after a tab": {
			input: "%FOO a\t\"x\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unknown directive with a reserved character after a tab": {
			// Go-yaml refuses the "@" as a reserved character.
			input: "%FOO a\t@\n---\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		// A block scalar header right of the column of the key, "?", or
		// "-" that holds it passes the indent of its node.
		"literal scalar header right of a nested key above a key": {
			input: "a:\n  b:\n   |\n\n  c: 1\n",
			want:  map[string]any{"a": map[string]any{"b": "", "c": uint64(1)}},
		},
		"literal scalar header on the line of its key": {
			input: "a: |\n x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header right of its key": {
			input: "a:\n |\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header right of a quoted key": {
			input: "\"a\":\n |\n x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header on the line of its entry": {
			input: "- |\n x\n",
			want:  []any{"x\n"},
		},
		"literal scalar header on the line of the colon of an explicit key": {
			input: "? a\n: |\n x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header on the line of an entry under a key": {
			input: "a:\n- |\n x\n",
			want:  map[string]any{"a": []any{"x\n"}},
		},
		"literal scalar header right of an entry under a key": {
			input: "a:\n-\n |\n  x\n",
			want:  map[string]any{"a": []any{"x\n"}},
		},
		"literal scalar header right of a key after a flow sequence": {
			input: "a: [x,\n y]\nb:\n |\n x\n",
			want:  map[string]any{"a": []any{"x", "y"}, "b": "x\n"},
		},
		"literal scalar header with a comment on the line of its key": {
			input: "a: | # c\n\nb: 1\n",
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"literal scalar header with a comment on the line of a nested key": {
			input: "a:\n  b: | # c\n\n  c: 1\n",
			want:  map[string]any{"a": map[string]any{"b": "", "c": uint64(1)}},
		},
		"root literal scalar header below an anchor": {
			input: "&a\n|\n  foo\n",
			want:  "foo\n",
		},
		"root literal scalar header with a comment above its text": {
			input: "| # c\nfoo\n",
			want:  "foo\n",
		},
		"literal scalar header right of a tagged key": {
			input: "!t a:\n  |\n   x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header right of an anchored key": {
			input: "&k a:\n   |\n    x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header one column right of an anchored key": {
			input: "&k a:\n |\n  x\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar header right of an anchored key in an entry": {
			input: "- &k a:\n   |\n    x\n",
			want:  []any{map[string]any{"a": "x\n"}},
		},
		"literal scalar header right of the colon of a quoted explicit key": {
			input: "? \"k\"\n:\n |\n  v\n",
			want:  map[string]any{"k": "v\n"},
		},
		"literal scalar header right of the colon of a long quoted explicit key": {
			input: "? \"kk\"\n:\n  |\n   v\n",
			want:  map[string]any{"kk": "v\n"},
		},
		"literal scalar header right of the colon of a flow mapping explicit key": {
			input: "? {a: b}\n:\n   |\n    x\n",
			want:  map[string]any{"map[a:b]": "x\n"},
		},
		"literal scalar header right of a flow mapping key": {
			input: "{a: 1}:\n |\n  x\n",
			want:  map[string]any{"map[a:1]": "x\n"},
		},
		"literal scalar header right of a nested alias key": {
			input: "b: &a k\nx:\n  *a :\n   |\n    y\n",
			want:  map[string]any{"b": "k", "x": map[string]any{"k": "y\n"}},
		},
		"literal scalar with keep chomping and an indentation indicator that ends with an empty line": {
			// Go-yaml refuses an empty line or a line of spaces that ends the
			// text left of the indent that an indentation indicator sets.
			input: "a: |+2\n\n",
			want:  map[string]any{"a": "\n"},
		},
		"literal scalar with an indentation indicator that ends with an empty line": {
			input: "a: |2\n\n",
			want:  map[string]any{"a": ""},
		},
		"literal scalar with an indentation indicator before keep chomping that ends with an empty line": {
			input: "a: |2+\n\n",
			want:  map[string]any{"a": "\n"},
		},
		"literal scalar with an indentation indicator whose text ends with an empty line": {
			input: "a: |2\n  x\n\n",
			want:  map[string]any{"a": "x\n"},
		},
		"literal scalar with an indentation indicator whose last line holds spaces left of its indent": {
			input: "a: |2\n  ",
			want:  map[string]any{"a": ""},
		},
		"literal scalar with an indentation indicator that ends with a line of spaces left of its indent": {
			input: "a: |2\n \n",
			want:  map[string]any{"a": ""},
		},
		"literal scalar in a sequence with an indentation indicator that ends with an empty line": {
			input: "- |1\n\n",
			want:  []any{""},
		},
		"folded scalar with an indentation indicator that ends with an empty line": {
			input: "a: >2\n\n",
			want:  map[string]any{"a": ""},
		},
		"literal scalar with an indentation indicator before keep chomping whose text ends with empty lines": {
			input: "a: |2+\n  x\n\n\n",
			want:  map[string]any{"a": "x\n\n\n"},
		},
		"colon after the blank line of an explicit key without text": {
			// Go-yaml reads the blank line as a second key "\n".
			input: "? |\n\n: 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"colon after the blank line of an explicit key without text before a key": {
			input: "? |\n\n: 1\nb: 2\n",
			want:  map[string]any{"": uint64(1), "b": uint64(2)},
		},
		"colon after blank lines with spaces of an explicit key without text": {
			input: "? |\n\n  \n: 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"colon after the blank line of a folded explicit key without text": {
			input: "? >\n\n: 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"colon after the blank line of a stripped explicit key without text": {
			input: "? |-\n\n: 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"colon after the blank CRLF line of an explicit key without text": {
			input: "? |\r\n\r\n: 1\r\n",
			want:  map[string]any{"": uint64(1)},
		},
		"colon after the blank line of a nested explicit key without text": {
			input: "a:\n  ? |\n\n  : 1\n",
			want:  map[string]any{"a": map[string]any{"": uint64(1)}},
		},
		"explicit key after the blank line of an explicit key without text": {
			// Go-yaml reads the whole line of the second key as one plain scalar.
			input: "? |\n\n? b\n",
			want:  map[string]any{"": nil, "b": nil},
		},
		"explicit key after the blank line of a stripped explicit key without text": {
			input: "? |-\n\n? b\n",
			want:  map[string]any{"": nil, "b": nil},
		},
		"item after the blank line of an item without text": {
			// Go-yaml refuses the second item.
			input: "- |\n\n- b\n",
			want:  []any{"", "b"},
		},
		"explicit key after the blank line of a value without text": {
			input: "a: |\n\n? b\n",
			want:  map[string]any{"a": "", "b": nil},
		},
		"explicit key after the blank line of a folded value without text": {
			input: "a: >\n\n? b\n",
			want:  map[string]any{"a": "", "b": nil},
		},
		"comment line after the blank line of a value without text": {
			// Go-yaml refuses the text with "non-map value is specified".
			input: "a: |\n\n# c\nb: 1\n",
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"tagged key after the blank line of a value without text": {
			// Go-yaml reads the key "!!str s".
			input: "b: |\n\n!!str s: 1\n",
			want:  map[string]any{"b": "", "s": uint64(1)},
		},
		"anchored key after the blank line of a value without text": {
			input: "a: |\n\n&x b: 1\n",
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"double-quoted key after the blank line of a value without text": {
			// Go-yaml reads the key with its quotes.
			input: "a: |\n\n\"q\": 1\n",
			want:  map[string]any{"a": "", "q": uint64(1)},
		},
		"single-quoted key after the blank line of a value without text": {
			input: "a: |\n\n'q': 1\n",
			want:  map[string]any{"a": "", "q": uint64(1)},
		},
		"plain key after the blank line of a value without text": {
			input: "a: |\n\nb: 1\n",
			want:  map[string]any{"a": "", "b": uint64(1)},
		},
		"crlf inside a double-quoted value": {
			// Go-yaml reads the "\r" and the "\n" as two line breaks, so it
			// reads "b\nc".
			input: stringtest.LinesCRLF(`a: "b`, `  c"`),
			want:  map[string]any{"a": "b c"},
		},
		"crlf inside a single-quoted value": {
			input: stringtest.LinesCRLF("a: 'b", "  c'"),
			want:  map[string]any{"a": "b c"},
		},
		"crlf after trailing spaces inside a double-quoted value": {
			input: stringtest.LinesCRLF(`a: "b  `, `  c"`),
			want:  map[string]any{"a": "b c"},
		},
		"empty crlf line inside a double-quoted value": {
			// Go-yaml reads "b\n\n\nc".
			input: stringtest.LinesCRLF(`a: "b`, "", `  c"`),
			want:  map[string]any{"a": "b\nc"},
		},
		"empty crlf line inside a single-quoted value": {
			input: stringtest.LinesCRLF("a: 'b", "", "  c'"),
			want:  map[string]any{"a": "b\nc"},
		},
		"crlf inside a double-quoted item of a flow sequence": {
			input: stringtest.LinesCRLF(`m: ["b`, `  c"]`),
			want:  map[string]any{"m": []any{"b c"}},
		},
		"crlf inside a double-quoted value of a single pair": {
			input: stringtest.LinesCRLF(`m: [a: "b`, `  c"]`),
			want:  map[string]any{"m": []any{map[string]any{"a": "b c"}}},
		},
		"crlf inside a double-quoted value above a key": {
			input: stringtest.LinesCRLF(`a: "b`, `  c"`, "d: 1"),
			want:  map[string]any{"a": "b c", "d": uint64(1)},
		},
		"verbatim tag with a comma in a flow sequence": {
			// Go-yaml ends a verbatim tag at a "," in a flow collection, so
			// it refuses each text with a "," in such a tag.
			input: "[!<tag:yaml.org,2002:str> x]\n",
			want:  []any{"x"},
		},
		"verbatim tag with a comma on each entry of a flow sequence": {
			input: "[!<tag:example.com,2000:x> y, z]\n",
			want:  []any{"y", "z"},
		},
		"verbatim tag with a comma in a flow mapping": {
			input: "{a: !<tag:yaml.org,2002:str> x}\n",
			want:  map[string]any{"a": "x"},
		},
		"verbatim tag with a comma before a comma in a flow mapping": {
			input: "{a: !<tag:example.com,2000:x> , b: c}\n",
			want:  map[string]any{"a": nil, "b": "c"},
		},
		"verbatim tag with a comma of an explicit key": {
			input: "[? !<tag:example.com,2000:x> ]\n",
			want:  []any{map[string]any{"null": nil}},
		},
		"verbatim tag with a comma of an implicit key without a colon": {
			input: "{!<tag:yaml.org,2002:str>}\n",
			want:  map[string]any{"null": nil},
		},
		"verbatim tag with a comma of an implicit key before its colon": {
			input: "{!<tag:yaml.org,2002:str> : a}\n",
			want:  map[string]any{"null": "a"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDocument_Decode_YAMLReadingErrors(t *testing.T) {
	t.Parallel()

	// YAML refuses these texts. Go-yaml refuses them too, or reads them
	// otherwise, and a decode fails as YAML does.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"item after the blank line of a value without text": {
			input: "a: |\n\n- b\n",
			err:   "3:1: non-map value is specified",
		},
		"explicit key after the blank line of an item without text": {
			input: "- |\n\n? b\n",
			err:   "3:1: value is not allowed in this context",
		},
		"flow mapping after the blank line of a value without text": {
			// Go-yaml reads the plain key "{b" with the value "1}".
			input: "a: |\n\n{b: 1}\n",
			err:   "3:1: unexpected map key",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_RootBlockScalarDocuments(t *testing.T) {
	t.Parallel()

	// A document marker ends a root block scalar whose text starts in
	// column 1, and a bare document after "..." holds a root node too.
	tcs := map[string]struct {
		input string
		want  []any
	}{
		"root literal scalar in a bare document after a marker": {
			input: "a: 1\n...\n|\nfoo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"root literal scalar with a tab line in a bare document after a marker": {
			input: "a: 1\n...\n|\n\t\n",
			want:  []any{map[string]any{"a": uint64(1)}, "\t\n"},
		},
		"root literal scalar below an anchor in a bare document after a marker": {
			input: "a: 1\n...\n&a\n|\nfoo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"root literal scalar header above a document start marker": {
			input: "|\n---\nfoo\n",
			want:  []any{"", "foo"},
		},
		"root literal scalar header after a marker above a document start marker": {
			input: "--- |\n---\nfoo\n",
			want:  []any{"", "foo"},
		},
		"root literal scalar indented in a bare document after a marker": {
			input: "a: 1\n...\n|\n  foo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"root literal scalar header with a comment above a document start marker": {
			input: "| # c\n---\nb\n",
			want:  []any{"", "b"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(tc.input), len(tc.want))
			for i, doc := range docs {
				require.NoError(t, doc.Err())

				got, err := doc.Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want[i], got, "document %d", i)
			}
		})
	}
}

func TestDocument_Decode_BareDocumentAfterEndMarker(t *testing.T) {
	t.Parallel()

	// A "..." marker clears the indent state of the document before it,
	// so a bare document after it reads its text as a document after
	// "---" does. A later line of a root scalar can start at or left of
	// the last indicator of the document before.
	tcs := map[string]struct {
		input string
		want  []any
	}{
		"tagged root literal scalar in column 1": {
			input: "a: 1\n...\n!!str |\nfoo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"anchored root literal scalar in column 1": {
			input: "a: 1\n...\n&x |\nfoo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"indented root literal scalar header": {
			input: "a: 1\n...\n  |\nfoo\n",
			want:  []any{map[string]any{"a": uint64(1)}, "foo\n"},
		},
		"tagged root literal scalar in column 2 after a nested mapping": {
			input: "a:\n  b: 1\n...\n!!str |\n foo\n",
			want:  []any{map[string]any{"a": map[string]any{"b": uint64(1)}}, "foo\n"},
		},
		"tagged root literal scalar in column 3 after a nested mapping": {
			input: "a:\n  b: 1\n...\n!!str |\n  foo\n",
			want:  []any{map[string]any{"a": map[string]any{"b": uint64(1)}}, "foo\n"},
		},
		"tagged root literal scalar after a nested sequence": {
			input: "- - a\n...\n!!str |\n  foo\n",
			want:  []any{[]any{[]any{"a"}}, "foo\n"},
		},
		"root plain scalar after a nested mapping": {
			input: "a:\n  b: 1\n...\nfoo\n bar\n",
			want:  []any{map[string]any{"a": map[string]any{"b": uint64(1)}}, "foo bar"},
		},
		"tab line before a key": {
			input: "a: 1\n...\n\t\nb: 2\n",
			want:  []any{map[string]any{"a": uint64(1)}, map[string]any{"b": uint64(2)}},
		},
		"tab line that ends the text": {
			input: "a: 1\n...\n\t\n",
			want:  []any{map[string]any{"a": uint64(1)}},
		},
		"root literal scalar with an indentation indicator": {
			input: "a: 1\n...\n!!str |2\n   x\n",
			want:  []any{map[string]any{"a": uint64(1)}, " x\n"},
		},
		"root literal scalar with an indentation indicator after a nested mapping": {
			input: "a:\n  b: 1\n...\n!!str |2\n    x\n",
			want:  []any{map[string]any{"a": map[string]any{"b": uint64(1)}}, "  x\n"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(tc.input), len(tc.want))
			for i, doc := range docs {
				require.NoError(t, doc.Err())

				got, err := doc.Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want[i], got, "document %d", i)
			}
		})
	}
}

func TestSource_Decode_RootBlockScalarRefusals(t *testing.T) {
	t.Parallel()

	// Only a block scalar that opens its document outside a flow
	// collection holds the root node, whose text can start in column 1.
	// The value of a key or an entry stays nested, even where no indicator
	// left of the header sets its indent.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"tab line in a literal scalar in a sequence": {
			input: "- |\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab line in a literal scalar under a key": {
			input: "a: |\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab in column 1 of a literal scalar under a tagged empty key": {
			input: "!!str : |\n\tx\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab line in a folded scalar under a tagged empty key": {
			input: "!!str : >\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab line in a literal scalar under an anchored empty key": {
			input: "&a : |\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab line in a literal scalar under an alias key": {
			input: "*x : |\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"tab line in a literal scalar under a flow sequence key": {
			input: "[a]: |\n\t\n",
			err:   "2:2: found a tab character where an indentation space is expected",
		},
		"literal scalar header in column 1 under a key": {
			input: "a:\n|\nfoo\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 under a key above another key": {
			input: "a:\n|\nfoo\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 below an anchored entry": {
			input: "- &b\n|\nfoo\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 below an anchor under a key": {
			input: "a:\n&b\n|\nfoo\n",
			err:   "3:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 under a key above a document start marker": {
			input: "a:\n|\n---\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"root literal scalar with keep chomping and a blank line with spaces": {
			// The text in column 1 gives the root block the content indent
			// 0, so its leading blank line may hold no spaces. Go-yaml
			// reads "\n".
			input: "|+\n  \n# c\n",
			err:   "3:1: invalid number of indent is specified after space only",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestSource_Decode_BlockScalarHeaderIndent(t *testing.T) {
	t.Parallel()

	// YAML indents a block scalar past the key, "?", or "-" that holds it,
	// so a header at or left of that column fails at the header. A tag or
	// an anchor before the header on its line starts the node.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"literal scalar header at the column of a nested key above a key": {
			input: "a:\n  b:\n  |\n\n  c: 1\n",
			err:   "3:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a nested key that ends the text": {
			input: "a:\n  b:\n  |\n",
			err:   "3:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a nested key above its text": {
			input: "a:\n  b:\n  |\n   foo\n",
			err:   "3:3: a block scalar header must be indented past the block node that holds it",
		},
		"keep literal scalar header at the column of a nested key": {
			input: "a:\n  b:\n  |+\n\n  c: 1\n",
			err:   "3:3: a block scalar header must be indented past the block node that holds it",
		},
		"keep folded scalar header at the column of a nested key": {
			input: "a:\n  b:\n  >+\n\n\n  c: 1\n",
			err:   "3:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 under a key": {
			input: "a:\n|\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"strip literal scalar header in column 1 under a key": {
			input: "a:\n|-\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"folded scalar header in column 1 under a key": {
			input: "a:\n>\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 above its text": {
			input: "a:\n|\n foo\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 above its text and a key": {
			input: "a:\n|\n foo\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 above a blank line and a key": {
			input: "a:\n|\n\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 with crlf": {
			input: "a:\r\n|\r\n x\r\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 under an explicit key": {
			input: "?\n|\n x\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 under an entry": {
			input: "-\n|\n x\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header after an anchor in column 1 above a key": {
			input: "a:\n&x |\n\nb: 1\n",
			err:   "2:4: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header after an anchor in column 1": {
			input: "a:\n&x |\n",
			err:   "2:4: a block scalar header must be indented past the block node that holds it",
		},
		"keep literal scalar header after an anchor in column 1": {
			input: "a:\n&x |+\n\nb: 1\n",
			err:   "2:4: a block scalar header must be indented past the block node that holds it",
		},
		"keep literal scalar header after a tag in column 1": {
			input: "a:\n!t |+\n\nb: 1\n",
			err:   "2:4: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a key in an entry": {
			input: "- a:\n  |\n- b\n",
			err:   "2:3: a block scalar header must be indented past the block node that holds it",
		},
		"keep literal scalar header at the column of a key in an entry": {
			input: "- a:\n  |+\n\n- b\n",
			err:   "2:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a key in an entry above a blank line": {
			input: "- a:\n  |\n\n- b\n",
			err:   "2:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a key after a pair": {
			input: "a:\n  b: 1\n  c:\n  |\n",
			err:   "4:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header left of a nested key": {
			input: "a:\n  b:\n |\n  x\n",
			err:   "3:2: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header left of a key in an entry": {
			input: "- a:\n |\n x\n",
			err:   "2:2: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 above its indented text and a key": {
			input: "a:\n|\n  x\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 above its indented text": {
			input: "a:\n|\n  x\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above its text and a key": {
			input: "a:\n| # c\n  x\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above a blank line and a key": {
			input: "a:\n| # c\n\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"strip literal scalar header with a comment": {
			input: "a:\n|- # c\n\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"folded scalar header with a comment": {
			input: "a:\n> # c\n\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above a key": {
			input: "a:\n| # c\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above a comment line": {
			input: "a:\n| # c\n# d\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment under an entry": {
			input: "-\n| # c\n\n- b\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above a document start marker": {
			input: "a:\n| # c\n---\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header with a comment above a document end marker": {
			input: "a:\n| # c\n...\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of the colon of an explicit key": {
			input: "? \"k\"\n:\n|\n  v\n",
			err:   "3:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header at the column of a nested alias key": {
			input: "b: &a k\nx:\n  *a :\n  |\n   y\n",
			err:   "4:3: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 below a tag on the line of its key": {
			input: "a: !!str\n|\n  foo\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"literal scalar header in column 1 below an anchor on the line of its key": {
			input: "a: &x\n|\n  b\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		// The option of the header is checked first.
		"literal scalar header in column 1 with an invalid option": {
			input: "a:\n|x\n",
			err:   "2:1: invalid header option: \"x\"",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestSource_Decode_ImplicitKeyPropertiesRefusals(t *testing.T) {
	t.Parallel()

	// YAML refuses these texts. A line below an implicit key with a tag or
	// an anchor continues the key's value only right of the first of them,
	// a comment ends a plain scalar, and an implicit key does not span
	// lines.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"line at the column of an anchored key in a sequence": {
			input: "- &k a: b\n  c\n",
			err:   "2:3: non-map value is specified",
		},
		"line at the column of an anchored key": {
			input: "&k a: b\nc\n",
			err:   "2:1: non-map value is specified",
		},
		"line below a comment after the value of an anchored key": {
			input: "&k a: b # x\n  c\n",
			err:   "2:3: value is not allowed in this context. map key-value is pre-defined",
		},
		"key right of an anchored key": {
			input: "&k a: b\n  c: d\n",
			err:   "1:7: mapping value is not allowed in this context",
		},
		"line below an anchored plain key that spans lines": {
			input: "&k a\n b: c\n d\n",
			err:   "1:1: unexpected key name",
		},
		"line below an anchored double-quoted key that spans lines": {
			input: "&k \"a\n b\": c\n  d\n",
			err:   "1:1: unexpected key name",
		},
		"line below an anchored single-quoted key that spans lines": {
			input: "&k 'a\n b': c\n d\n",
			err:   "1:1: unexpected key name",
		},
		"line below a tagged double-quoted key that spans lines": {
			input: "!t \"a\n b\": c\n d\n",
			err:   "1:1: unexpected key name",
		},
		"block scalar below an anchored double-quoted key that spans lines": {
			input: "&k \"a\n b\": |\n x\n",
			err:   "1:1: unexpected key name",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_FlowCollectionUnderScalarTag(t *testing.T) {
	t.Parallel()

	// A reserved scalar tag right before a flow collection reads the
	// collection, with or without an anchor before the tag. YAML defines
	// "!!str", "!!null", and "!!int" as scalar tags, so the decode refuses
	// the collection under each. The decode returns the value and the text
	// of the error, or "" for no error.
	decode := func(t *testing.T, input string) (any, string) {
		t.Helper()

		doc, err := niceyaml.NewSourceFromString(input).Document()
		require.NoError(t, err)

		var got any

		err = doc.DecodeInto(t.Context(), &got)
		if err != nil {
			return nil, err.Error()
		}

		return got, ""
	}

	tcs := map[string]struct {
		input string
		want  any
		err   string
	}{
		"sequence under a str tag": {
			input: "p: !!str [1]\nq: 1\n",
			err:   "1:1: $.p: expected string, got sequence",
		},
		"mapping under a str tag": {
			input: "p: !!str {a: 1}\nq: 1\n",
			err:   "1:1: $.p: expected string, got mapping",
		},
		"sequence under an anchor and a str tag": {
			input: "p: &k !!str [1]\nq: 1\n",
			err:   "1:1: $.p: expected string, got sequence",
		},
		"mapping under an anchor and a str tag": {
			input: "p: &k !!str {a: 1}\nq: 1\n",
			err:   "1:1: $.p: expected string, got mapping",
		},
		"block sequence item": {
			input: "- !!str [1]\n- 2\n",
			err:   "1:1: $[0]: expected string, got sequence",
		},
		"flow sequence item": {
			input: "[!!str [1], 2]\n",
			err:   "1:8: $[0]: expected string, got sequence",
		},
		"flow mapping value": {
			input: "{a: !!str [1], b: 2}\n",
			err:   "1:2: $.a: expected string, got sequence",
		},
		"comment after the collection": {
			input: "p: !!str [1] # c\nq: 1\n",
			err:   "1:1: $.p: expected string, got sequence",
		},
		"collection on the line below the tag": {
			input: "p: !!str\n  [1]\nq: 1\n",
			err:   "1:1: $.p: expected string, got sequence",
		},
		"tagged collection alone": {
			input: "!!str [1]\n",
			err:   "1:7: $: expected string, got sequence",
		},
		"sequence under a null tag": {
			input: "p: !!null [1]\nq: 1\n",
			err:   "1:1: $.p: expected null, got sequence",
		},
		"sequence under an int tag": {
			input: "p: !!int [1]\nq: 1\n",
			err:   "1:1: $.p: expected integer, got sequence",
		},
		"explicit key": {
			input: "? !!str [1]\n: v\n",
			err:   "1:9: expected string, got sequence",
		},
		"explicit key on the line below the tag": {
			input: "? !!str\n  [1]\n: v\n",
			err:   "2:3: expected string, got sequence",
		},
		"flow mapping key": {
			input: "{!!str [1]: v}\n",
			err:   "1:8: expected string, got sequence",
		},
		"alias of an anchor before the tag": {
			input: "p: &k !!str [1]\nq: *k\n",
			err:   "1:1: $.p: expected string, got sequence",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := decode(t, tc.input)
			assert.Equal(t, tc.err, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// Without an anchor, and with an anchor before the tag, each tag and
	// collection decode to the value or the error of the reference form.
	// The reference form puts the anchor after the tag and a comment line
	// after the value. The test does not fix the value, because some tags
	// do not convert a collection.
	tags := []string{"!!str", "!!null", "!!int", "!!float", "!!bool", "!!binary", "!!timestamp"}
	collections := []string{"[1]", "{a: 1}"}

	for _, tag := range tags {
		for _, coll := range collections {
			t.Run(tag+" "+coll, func(t *testing.T) {
				t.Parallel()

				want, wantErr := decode(t, "p: "+tag+" &k "+coll+"\n# c\nq: 1\n")

				for _, input := range []string{
					"p: " + tag + " " + coll + "\nq: 1\n",
					"p: &k " + tag + " " + coll + "\nq: 1\n",
				} {
					got, err := decode(t, input)
					assert.Equal(t, wantErr, err, input)
					assert.Equal(t, want, got, input)
				}
			})
		}
	}
}

func TestDocument_DecodeInto_ScalarTagOnCollection(t *testing.T) {
	t.Parallel()

	type withP struct{ P string }

	type withoutP struct{ Q int }

	// YAML defines !!str and !!null as scalar tags, so a decode refuses a
	// mapping or a sequence under either, under an anchor or through an
	// alias too. Each target fails with the same error. A Node at the
	// tagged value fails the same way, so path is the place of that value,
	// or "" for the root.
	tcs := map[string]struct {
		input string
		path  string
		refs  string
		err   string
	}{
		"str on an anchored flow mapping": {
			input: "!!str &x {a: 1}\n",
			err:   "1:10: $: expected string, got mapping",
		},
		"str on an anchored block sequence": {
			input: "!!str &x\n- 1\n",
			err:   "2:3: $: expected string, got sequence",
		},
		"str on an anchored block mapping": {
			input: "!!str &x\na: 1\n",
			err:   "2:1: $: expected string, got mapping",
		},
		"str on a nested anchored block mapping": {
			input: "p: !!str &x\n  a: 1\n",
			path:  "$.p",
			err:   "1:1: $.p: expected string, got mapping",
		},
		"null on an anchored flow sequence": {
			input: "!!null &x [1]\n",
			err:   "1:11: $: expected null, got sequence",
		},
		"null on a nested anchored flow sequence": {
			input: "p: !!null &x [1]\n",
			path:  "$.p",
			err:   "1:1: $.p: expected null, got sequence",
		},
		"null on an anchored block mapping": {
			input: "!!null &x\na: 1\n",
			err:   "2:1: $: expected null, got mapping",
		},
		"str on an alias of a sequence": {
			input: "a: &k [1]\np: !!str *k\n",
			path:  "$.p",
			err:   "2:10: $.p: expected string, got sequence",
		},
		"null on an alias of a sequence": {
			input: "a: &k [1]\np: !!null *k\n",
			path:  "$.p",
			err:   "2:11: $.p: expected null, got sequence",
		},
		"str on a mapping under a key that the target skips": {
			input: "q: 1\np: !!str &x\n  a: 1\n",
			path:  "$.p",
			err:   "2:1: $.p: expected string, got mapping",
		},
		"null on an alias of a reference document": {
			input: "p: !!null *k\n",
			refs:  "r: &k [1]\n",
			path:  "$.p",
			err:   "1:11: $.p: expected null, got sequence",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []niceyaml.SourceOption

			if tc.refs != "" {
				opts = append(opts, niceyaml.WithReferences(niceyaml.NewSourceFromString(tc.refs)))
			}

			doc := yamltest.Document(t, niceyaml.NewSourceFromString(tc.input, opts...))

			for _, target := range []any{new(any), new(withP), new(withoutP), new(string)} {
				err := doc.DecodeInto(t.Context(), target)
				require.EqualError(t, err, tc.err, "%T", target)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			}

			if tc.path == "" {
				return
			}

			path := paths.MustParse(tc.path)

			node, err := doc.At(path)
			require.NoError(t, err)

			var got any = 5

			err = node.DecodeInto(t.Context(), &got)
			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			_, err = doc.DecodeAt[any](t.Context(), path)
			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrDecode)
		})
	}

	// The refusal reads the nodes under the tag, so !!str reads the bytes
	// of a !!binary scalar. A merge key reads a mapping through every tag.
	// An alias inside its own anchor reads as null, at a Node too, which
	// leaves the target as it is.
	kept := map[string]struct {
		want  any
		input string
		path  string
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
		"null on an alias inside its own sequence": {
			input: "a: &k [!!null *k]\n",
			path:  "$.a[0]",
			want:  map[string]any{"a": []any{nil}},
		},
		"null on an alias inside its own mapping": {
			input: "a: &k {b: !!null *k}\n",
			path:  "$.a.b",
			want:  map[string]any{"a": map[string]any{"b": nil}},
		},
	}

	for name, tc := range kept {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			var got any

			require.NoError(t, doc.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got)

			if tc.path == "" {
				return
			}

			node, err := doc.At(paths.MustParse(tc.path))
			require.NoError(t, err)

			var at any = 5

			require.NoError(t, node.DecodeInto(t.Context(), &at))
			assert.Equal(t, 5, at)
		})
	}

	t.Run("alias inside the collection that does not resolve", func(t *testing.T) {
		t.Parallel()

		// The decode of the collection under the tag fails first.
		_, err := yamltest.FirstDocument(t, "A: !!str &k2 [*k1, 4]\n").Decode[any](t.Context())
		require.EqualError(t, err, `1:15: $.A[0]: could not find alias "k1"`)
	})
}

func TestDocument_DecodeInto_FloatAndTimestampTag(t *testing.T) {
	t.Parallel()

	type timeField struct{ P time.Time }

	type floatField struct{ P float64 }

	// Each case decodes into its own target, a pointer to a zero value.
	tcs := map[string]struct {
		target any
		want   any
		input  string
		err    string
	}{
		"float tag on text": {
			input:  "p: !!float abc\nq: 1\n",
			target: new(any),
			err:    "1:12: $.p: expected float, got string",
		},
		"timestamp tag on text": {
			input:  "p: !!timestamp abc\nq: 1\n",
			target: new(any),
			err:    "1:16: $.p: expected timestamp, got string",
		},
		"float tag on a sequence": {
			input:  "p: !!float &k [1]\n# c\nq: 1\n",
			target: new(any),
			err:    "1:1: $.p: expected float, got sequence",
		},
		"timestamp tag on a mapping": {
			input:  "p: !!timestamp &k {a: 1}\n# c\nq: 1\n",
			target: new(any),
			err:    "1:1: $.p: expected timestamp, got mapping",
		},
		"float tag on a null": {
			input:  "p: !!float ~\n",
			target: new(any),
			err:    "1:12: $.p: expected float, got null",
		},
		"float tag on an empty node": {
			input:  "p: !!float\n",
			target: new(any),
			err:    "1:4: $.p: expected float, got null",
		},
		"float tag on an empty string": {
			input:  "p: !!float \"\"\n",
			target: new(any),
			err:    "1:12: $.p: expected float, got string",
		},
		"float tag on a boolean": {
			input:  "p: !!float true\n",
			target: new(any),
			err:    "1:12: $.p: expected float, got boolean",
		},
		"timestamp tag on a null": {
			input:  "p: !!timestamp ~\n",
			target: new(any),
			err:    "1:16: $.p: expected timestamp, got null",
		},
		"timestamp tag on an empty node": {
			input:  "p: !!timestamp\n",
			target: new(any),
			err:    "1:4: $.p: expected timestamp, got null",
		},
		"timestamp tag on an empty string": {
			input:  "p: !!timestamp \"\"\n",
			target: new(any),
			err:    "1:16: $.p: expected timestamp, got string",
		},
		"timestamp tag on an integer": {
			input:  "p: !!timestamp 5\n",
			target: new(any),
			err:    "1:16: $.p: expected timestamp, got integer",
		},
		"timestamp tag on a zone without a colon": {
			input:  "p: !!timestamp 2001-12-14T21:59:43+0500\n",
			target: new(any),
			err:    "1:16: $.p: expected timestamp, got string",
		},
		"empty timestamp tag in a flow mapping": {
			input:  "{p: !!timestamp }\n",
			target: new(any),
			err:    "1:5: $.p: expected timestamp, got string",
		},
		"empty timestamp tag in a flow sequence": {
			input:  "[!!timestamp ]\n",
			target: new(any),
			err:    "1:2: $[0]: expected timestamp, got string",
		},
		"empty float tag in a flow mapping": {
			input:  "{p: !!float }\n",
			target: new(any),
			want:   map[string]any{"p": float64(0)},
		},
		"text into a time": {
			input:  "p: abc\n",
			target: new(timeField),
			err:    "1:4: $.p: expected timestamp, got string",
		},
		"empty string into a time": {
			input:  "p: \"\"\n",
			target: new(timeField),
			err:    "1:4: $.p: expected timestamp, got string",
		},
		"zone after a space into a time": {
			input:  "p: 2001-12-14 21:59:43.10Z\n",
			target: new(timeField),
			want:   timeField{P: time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC)},
		},
		"null into a time": {
			input:  "p: ~\n",
			target: new(timeField),
			want:   timeField{},
		},
		"float tag on text into a float": {
			input:  "p: !!float abc\n",
			target: new(floatField),
			err:    "1:12: $.p: expected float, got string",
		},
		"float tag on text into a pointer": {
			input:  "p: !!float abc\n",
			target: new(struct{ P *float64 }),
			err:    "1:12: $.p: expected float, got string",
		},
		"float tag on text without a field": {
			input:  "p: !!float abc\nq: 1\n",
			target: new(struct{ Q int }),
			err:    "1:12: $.p: expected float, got string",
		},
		"float tag on a number": {
			input: "a: !!float 1e400\nb: !!float 0x10\nc: !!float \"1.5\"\nd: !!float 1_000\n" +
				"e: !!float \"0x10\"\nf: !!float \"1_000\"\ng: !!float \"012\"\n" +
				"h: !!float \".inf\"\ni: !!float \"-.inf\"\n",
			target: new(any),
			want: map[string]any{
				"a": math.Inf(1),
				"b": float64(16),
				"c": 1.5,
				"d": float64(1000),
				"e": float64(16),
				"f": float64(1000),
				"g": float64(10),
				"h": math.Inf(1),
				"i": math.Inf(-1),
			},
		},
		"timestamp tag on a date": {
			input:  "p: !!timestamp 2001-12-14\n",
			target: new(any),
			want:   map[string]any{"p": time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc, err := niceyaml.NewSourceFromString(tc.input).Document()
			require.NoError(t, err)

			err = doc.DecodeInto(t.Context(), tc.target)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, reflect.ValueOf(tc.target).Elem().Interface())
		})
	}

	// A NaN is not equal to itself, so a table row cannot compare it.
	t.Run("float tag on a quoted nan", func(t *testing.T) {
		t.Parallel()

		doc, err := niceyaml.NewSourceFromString("p: !!float \".nan\"\n").Document()
		require.NoError(t, err)

		var got map[string]any

		require.NoError(t, doc.DecodeInto(t.Context(), &got))

		nan, ok := got["p"].(float64)
		require.True(t, ok)
		assert.True(t, math.IsNaN(nan))
	})
}

func TestDocument_DecodeInto_TimestampForms(t *testing.T) {
	t.Parallel()

	east := time.FixedZone("", 5*60*60)
	west := time.FixedZone("", -5*60*60)

	// Each case decodes its text under !!timestamp into an any, and without
	// a tag into a time.Time. The cases compare the instant and the offset,
	// because time.Parse returns time.Local when the offset matches the zone
	// of the host.
	tcs := map[string]struct {
		want  time.Time
		input string
		tag   string
		time  string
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
		"date": {
			input: "2001-12-14",
			want:  time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC),
		},
		"short date fields": {
			input: "2001-1-2",
			want:  time.Date(2001, 1, 2, 0, 0, 0, 0, time.UTC),
		},
		"lower-case t": {
			input: "2001-12-14t21:59:43.10-05:00",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, west),
		},
		"one-digit hour": {
			input: "2001-12-15 2:59:43.10",
			want:  time.Date(2001, 12, 15, 2, 59, 43, 100000000, time.UTC),
		},
		"two spaces before the time": {
			input: "2001-12-14  21:59:43.10",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"fraction past nanoseconds": {
			input: "2001-12-14T21:59:43.1234567891234Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 123456789, time.UTC),
		},
		"comma before the fraction": {
			input: "2001-12-14T21:59:43,10Z",
			want:  time.Date(2001, 12, 14, 21, 59, 43, 100000000, time.UTC),
		},
		"date that does not exist": {
			input: "2001-02-30",
			tag:   "1:16: $.p: expected timestamp, got string",
			time:  "1:4: $.p: expected timestamp, got string",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertTime := func(t *testing.T, got time.Time) {
				t.Helper()

				assert.True(t, tc.want.Equal(got), "got %v, want %v", got, tc.want)

				_, gotOffset := got.Zone()
				_, wantOffset := tc.want.Zone()
				assert.Equal(t, wantOffset, gotOffset)
			}

			t.Run("tag", func(t *testing.T) {
				t.Parallel()

				doc, err := niceyaml.NewSourceFromString("p: !!timestamp " + tc.input + "\n").Document()
				require.NoError(t, err)

				var got map[string]any

				err = doc.DecodeInto(t.Context(), &got)
				if tc.tag != "" {
					require.EqualError(t, err, tc.tag)

					return
				}

				require.NoError(t, err)

				p, ok := got["p"].(time.Time)
				require.True(t, ok, "got %T", got["p"])
				assertTime(t, p)
			})

			t.Run("time", func(t *testing.T) {
				t.Parallel()

				doc, err := niceyaml.NewSourceFromString("p: " + tc.input + "\n").Document()
				require.NoError(t, err)

				var got struct{ P time.Time }

				err = doc.DecodeInto(t.Context(), &got)
				if tc.time != "" {
					require.EqualError(t, err, tc.time)

					return
				}

				require.NoError(t, err)
				assertTime(t, got.P)
			})
		})
	}
}

func TestSource_DecodeInto_UncomparableKey(t *testing.T) {
	t.Parallel()

	// A Go map cannot hold a collection key, so the decode refuses the key
	// in place of a panic.
	tcs := map[string]struct {
		target any
		input  string
		err    string
	}{
		"sequence key": {
			input:  "{? [1]: x}\n",
			target: &map[any]any{},
			err:    "1:4: cannot use a key of type []interface {} in a map of type map[interface {}]interface {}",
		},
		"mapping key": {
			input:  "{? {a: b}: x}\n",
			target: &map[any]any{},
			err:    "1:4: cannot use a key of type map[string]interface {} in a map of type map[interface {}]interface {}",
		},
		"key in a flow sequence": {
			input:  "[? [1]]\n",
			target: &[]map[any]any{},
			err:    "1:4: cannot use a key of type []interface {} in a map of type map[interface {}]interface {}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), tc.target)
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_SyntaxNodes(t *testing.T) {
	t.Parallel()

	type job struct {
		With ast.Node            `yaml:"with"`
		Map  *ast.MappingNode    `yaml:"map"`
		List []ast.Node          `yaml:"list"`
		By   map[string]ast.Node `yaml:"by"`
	}

	tcs := map[string]struct {
		input      string
		references []string
		// The text of each node of the result, by its path.
		want map[string]string
	}{
		"alias in the node": {
			input: "env: &env {region: eu}\nwith: {env: *env}\n",
			want:  map[string]string{"with": "{env: *env}"},
		},
		"alias with a reference document": {
			input:      "env: &env {region: eu}\nwith: {env: *env}\n",
			references: []string{"retry: &retry {max: 3}\n"},
			want:       map[string]string{"with": "{env: *env}"},
		},
		"anchor name used twice elsewhere": {
			input: stringtest.LinesLF(
				"a: &x 1",
				"b: &x 2",
				"with: {plain: true}",
				"map: {c: *x}",
			),
			want: map[string]string{"with": "{plain: true}", "map": "{c: *x}"},
		},
		"integer tag": {
			input: "with: {a: !!int 7, b: 1}\n",
			want:  map[string]string{"with": "{a: !!int 7, b: 1}"},
		},
		"alias inside its anchor": {
			input: "w: &w {self: *w}\nwith: {a: *w}\nlist: [{b: *w}]\n",
			want:  map[string]string{"with": "{a: *w}", "list[0]": "{b: *w}"},
		},
		"elements and entries": {
			input: stringtest.LinesLF(
				"a: &x 1",
				"b: &x 2",
				"list: [{p: *x}, 3]",
				"by: {k: {q: *x}}",
			),
			want: map[string]string{"list[0]": "{p: *x}", "list[1]": "3", "by.k": "{q: *x}"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references...))

			got, err := doc.Decode[job](t.Context())
			require.NoError(t, err)

			results := map[string]ast.Node{"with": got.With, "by.k": got.By["k"]}
			if got.Map != nil {
				results["map"] = got.Map
			}

			for i, node := range got.List {
				results["list["+strconv.Itoa(i)+"]"] = node
			}

			for at, want := range tc.want {
				node := results[at]
				require.NotNil(t, node, at)
				assert.Equal(t, want, node.String(), at)

				path := paths.MustParse("$." + at)
				assert.Same(t, yamltest.At(t, doc, path).AST(), node, at)

				// The resolver of the document finds the node's own place.
				resolved, err := doc.DocumentResolver().NodeFrom(node, paths.MustParse("@"))
				require.NoError(t, err, at)
				assert.Same(t, node, resolved, at)
			}
		})
	}

	t.Run("resolver follows an alias in the node", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t,
			"env: &env {region: eu}\nwith: {env: *env}\n",
			yamltest.References("retry: &retry {max: 3}\n"))

		got, err := doc.Decode[job](t.Context())
		require.NoError(t, err)

		region, err := doc.DocumentResolver().NodeFrom(got.With, paths.MustParse("@.env.region"))
		require.NoError(t, err)
		assert.Equal(t, "eu", region.String())
	})

	t.Run("node at an alias is the content of its anchor", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"env: &x {region: eu}",
			"with: *x",
		))

		got, err := doc.Decode[job](t.Context())
		require.NoError(t, err)

		assert.Equal(t, "{region: eu}", got.With.String())
		assert.Same(t, yamltest.At(t, doc, paths.MustParse("$.env")).AST(), got.With)
	})

	// A field that reads the anchor first does not leave a copy of the node
	// for the aliases after it.
	t.Run("nodes at aliases of an anchor that a field read", func(t *testing.T) {
		t.Parallel()

		type fields struct {
			A *ast.MappingNode            `yaml:"a"`
			B *ast.MappingNode            `yaml:"b"`
			L []*ast.MappingNode          `yaml:"l"`
			M map[string]*ast.MappingNode `yaml:"m"`
		}

		for name, opts := range map[string][]niceyaml.DecodeOption{
			"plain": nil,
			"admitted key": {
				niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
				niceyaml.WithAllowedFields(paths.MustParse("$.a.z")),
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, stringtest.LinesLF(
					"a: &x {k: 1, z: 2}",
					"b: *x",
					"l: [&y {k: 3}, *y]",
					"m: {c: *x, d: *y}",
				))

				got, err := doc.Decode[fields](t.Context(), opts...)
				require.NoError(t, err)

				x := yamltest.At(t, doc, paths.MustParse("$.a")).AST()
				y := yamltest.At(t, doc, paths.MustParse("$.l[0]")).AST()

				assert.Same(t, x, got.A)
				assert.Same(t, x, got.B)
				require.Len(t, got.L, 2)
				assert.Same(t, y, got.L[0])
				assert.Same(t, y, got.L[1])
				assert.Same(t, x, got.M["c"])
				assert.Same(t, y, got.M["d"])
			})
		}
	})

	// A pointer to the type of a node under a tag points to that node.
	t.Run("nodes under a tag", func(t *testing.T) {
		t.Parallel()

		type fields struct {
			T *ast.MappingNode `yaml:"t"`
			U *ast.MappingNode `yaml:"u"`
			V *ast.MappingNode `yaml:"v"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"t: !!map {k: 1}",
			"u: &x !!map {k: 2}",
			"v: *x",
		))

		got, err := doc.Decode[fields](t.Context())
		require.NoError(t, err)

		mappingAt := func(path string) ast.Node {
			t.Helper()

			node := yamltest.At(t, doc, paths.MustParse(path)).AST()
			for {
				switch n := node.(type) {
				case *ast.TagNode:
					node = n.Value
				case *ast.AnchorNode:
					node = n.Value
				default:
					require.IsType(t, &ast.MappingNode{}, node, path)

					return node
				}
			}
		}

		assert.Same(t, mappingAt("$.t"), got.T)
		assert.Same(t, mappingAt("$.u"), got.U)
		assert.Same(t, mappingAt("$.u"), got.V)
		assert.Equal(t, "{k: 2}", got.V.String())
	})

	t.Run("node of a scoped decode", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"c: {d: [*x]}",
		))
		path := paths.MustParse("$.c.d")

		got, err := doc.DecodeAt[ast.Node](t.Context(), path)
		require.NoError(t, err)
		assert.Equal(t, "[*x]", got.String())
		assert.Same(t, yamltest.At(t, doc, path).AST(), got)
	})

	t.Run("unmarshaler gets the node of the document", func(t *testing.T) {
		t.Parallel()

		type wrapper struct {
			C nodeText `yaml:"c"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"c: [*x]",
		))

		got, err := doc.Decode[wrapper](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "[*x]", got.C.text)
		assert.Same(t, yamltest.At(t, doc, paths.MustParse("$.c")).AST(), got.C.node)
	})

	// A node type gets the node of the document with each admitted key in
	// it. A struct that reads the same anchor accepts the key that it does
	// not declare.
	t.Run("node with an admitted key", func(t *testing.T) {
		t.Parallel()

		type shared struct {
			S struct {
				A int `yaml:"a"`
			} `yaml:"s"`
			Map *ast.MappingNode `yaml:"map"`
		}

		admit := []niceyaml.DecodeOption{
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
			niceyaml.WithAllowedFields(paths.MustParse("$.map.x"), paths.MustParse("$.s.x")),
		}

		doc := yamltest.FirstDocument(t, "map: {a: 1, x: 2}\n")

		got, err := doc.Decode[job](t.Context(), admit...)
		require.NoError(t, err)
		assert.Equal(t, "{a: 1, x: 2}", got.Map.String())
		assert.Same(t, yamltest.At(t, doc, paths.MustParse("$.map")).AST(), got.Map)

		doc = yamltest.FirstDocument(t, "d: &d {a: 1, x: 2}\nmap: *d\ns: *d\n")

		sharedGot, err := doc.Decode[shared](t.Context(),
			append(admit, niceyaml.WithAllowedFields(paths.MustParse("$.d")))...)
		require.NoError(t, err)
		assert.Equal(t, 1, sharedGot.S.A)
		assert.Equal(t, "{a: 1, x: 2}", sharedGot.Map.String())
	})

	// An unmarshaler gets the node of the document with the admitted key
	// in it.
	t.Run("unmarshaler with an admitted key", func(t *testing.T) {
		t.Parallel()

		type wrapper struct {
			M nodeText `yaml:"m"`
		}

		doc := yamltest.FirstDocument(t, "m: {a: 1, x: 2}\n")

		got, err := doc.Decode[wrapper](t.Context(),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
			niceyaml.WithAllowedFields(paths.MustParse("$.m.x")))
		require.NoError(t, err)
		assert.Equal(t, "{a: 1, x: 2}", got.M.text)
		assert.Same(t, yamltest.At(t, doc, paths.MustParse("$.m")).AST(), got.M.node)
	})

	// The decoder sets a node held by value to a copy that shares its
	// slices with the document. A later decode reads the document as it
	// was.
	t.Run("node held by value", func(t *testing.T) {
		t.Parallel()

		type valued struct {
			M ast.MappingNode `yaml:"m"`
		}

		type counts struct {
			M map[string]int `yaml:"m"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"m: {k: *x}",
		))
		path := paths.MustParse("$.m")

		got, err := doc.Decode[valued](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "{k: *x}", got.M.String())
		assert.Equal(t, yamltest.At(t, doc, path).AST(), &got.M)

		// Each later decode of the document reads the tree as it was.
		for range 2 {
			c, err := doc.Decode[counts](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]int{"k": 2}, c.M)
		}

		m, err := doc.DecodeAt[*ast.MappingNode](t.Context(), path)
		require.NoError(t, err)
		assert.Same(t, yamltest.At(t, doc, path).AST(), m)
	})

	t.Run("map with a NaN key", func(t *testing.T) {
		t.Parallel()

		type nanKeys struct {
			M map[float64]ast.Node `yaml:"m"`
		}

		tcs := map[string]struct {
			input  string
			anchor string
		}{
			"anchor name used twice": {
				input:  "a: &x 1\nb: &x 2\nm: {.nan: {k: *x}, 1.5: 3}\n",
				anchor: "x",
			},
			"one anchor": {
				input:  "e: &e 1\nm: {.nan: {k: *e}, 1.5: 3}\n",
				anchor: "e",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input)

				got, err := doc.Decode[nanKeys](t.Context())
				require.NoError(t, err)
				require.Len(t, got.M, 2)

				for key, node := range got.M {
					if math.IsNaN(key) {
						assert.Equal(t, "{k: *"+tc.anchor+"}", node.String())
					} else {
						assert.Equal(t, "3", node.String())
					}
				}
			})
		}
	})

	t.Run("map key", func(t *testing.T) {
		t.Parallel()

		type nodeKeys struct {
			M map[ast.Node]int `yaml:"m"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"m: {k: *x}",
		))

		got, err := doc.Decode[nodeKeys](t.Context())
		require.NoError(t, err)
		require.Len(t, got.M, 1)

		m, ok := yamltest.At(t, doc, paths.MustParse("$.m")).AST().(*ast.MappingNode)
		require.True(t, ok)

		for key, value := range got.M {
			assert.Same(t, m.Values[0].Key, key)
			assert.Equal(t, 2, value)
		}
	})

	t.Run("array", func(t *testing.T) {
		t.Parallel()

		type pair struct {
			Pair [2]ast.Node `yaml:"pair"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"pair: [{p: *x}, 3]",
		))

		got, err := doc.Decode[pair](t.Context())
		require.NoError(t, err)

		for i, want := range []string{"{p: *x}", "3"} {
			path := paths.MustParse("$.pair[" + strconv.Itoa(i) + "]")
			assert.Equal(t, want, got.Pair[i].String())
			assert.Same(t, yamltest.At(t, doc, path).AST(), got.Pair[i])
		}
	})

	t.Run("value that points to itself", func(t *testing.T) {
		t.Parallel()

		type loop struct {
			With ast.Node `yaml:"with"`
			Self *loop    `yaml:"self"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: &x 1",
			"b: &x 2",
			"with: {p: *x}",
		))

		got := &loop{}
		got.Self = got

		require.NoError(t, doc.DecodeInto(t.Context(), got))
		assert.Same(t, got, got.Self)
		assert.Equal(t, "{p: *x}", got.With.String())
		assert.Same(t, yamltest.At(t, doc, paths.MustParse("$.with")).AST(), got.With)
	})
}

func TestDocument_Decode_ForwardAlias(t *testing.T) {
	t.Parallel()

	// An alias before every anchor of its name in the document reads the
	// anchor of a reference document, however many anchors of the name
	// follow the alias.
	refs := yamltest.References(stringtest.LinesLF("defaults: &defaults {port: 80}", "x: &x 1"))

	tcs := map[string]struct {
		input  string
		path   paths.Path
		want   any
		scoped any
		err    string
	}{
		"merge key before the anchor": {
			input: stringtest.LinesLF(
				"service:",
				"  <<: *defaults",
				"defaults: &defaults",
				"  port: 8080",
			),
			path: paths.Current().Child("service"),
			want: map[string]any{
				"service":  map[string]any{"port": uint64(80)},
				"defaults": map[string]any{"port": uint64(8080)},
			},
			scoped: map[string]any{"port": uint64(80)},
			err:    "2:7: decoder rejected the value: cannot find anchor by alias name defaults",
		},
		"merge key before two anchors": {
			input: stringtest.LinesLF(
				"service:",
				"  <<: *defaults",
				"defaults: &defaults",
				"  port: 8080",
				"other: &defaults",
				"  port: 9090",
			),
			path: paths.Current().Child("service"),
			want: map[string]any{
				"service":  map[string]any{"port": uint64(80)},
				"defaults": map[string]any{"port": uint64(8080)},
				"other":    map[string]any{"port": uint64(9090)},
			},
			scoped: map[string]any{"port": uint64(80)},
			err:    "2:7: decoder rejected the value: cannot find anchor by alias name defaults",
		},
		"sequence alias before the anchor": {
			input:  "p: [*x, &x 2]\n",
			path:   paths.Current().Child("p"),
			want:   map[string]any{"p": []any{uint64(1), uint64(2)}},
			scoped: []any{uint64(1), uint64(2)},
			err:    `1:5: $.p[0]: could not find alias "x"`,
		},
		"mapping alias before the anchor": {
			input: stringtest.LinesLF(
				"p:",
				"  a: *x",
				"  b: &x 2",
			),
			path:   paths.Current().Child("p"),
			want:   map[string]any{"p": map[string]any{"a": uint64(1), "b": uint64(2)}},
			scoped: map[string]any{"a": uint64(1), "b": uint64(2)},
			err:    `2:6: $.p.a: could not find alias "x"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input, refs)

			got, err := dd.Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			scoped, err := yamltest.At(t, dd, tc.path).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.scoped, scoped)

			// Without the reference document, the alias finds no anchor.
			bare := yamltest.FirstDocument(t, tc.input)

			_, err = bare.Decode[any](t.Context())
			require.EqualError(t, err, tc.err)

			_, err = yamltest.At(t, bare, tc.path).Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_AliasErrors(t *testing.T) {
	t.Parallel()

	// Each error of the decoder at an alias binds at a line and a column,
	// below a tag that converts a collection too, where no path selects
	// the alias.
	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
		err   string
	}{
		"alias with no anchor below a tag that converts a collection": {
			// The error binds at the alias whose name go-yaml's decoder names.
			input: "A: !!str &k2 [*k1, 4]\n",
			err:   `1:15: $.A[0]: could not find alias "k1"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

			_, err := dd.Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrDecode)
		})
	}

	t.Run("null tag on a mapping that holds a merged anchor", func(t *testing.T) {
		t.Parallel()

		// YAML defines !!null as a scalar tag, so the decoder refuses the
		// mapping under it at c, before it reads the merge. Go-yaml's
		// parser leaves out the comment line after the flow mapping.
		dd := yamltest.FirstDocument(
			t,
			stringtest.LinesLF("c: !!null &k1 {B: &k0 {x: 1}}", "# l", "<<: *k0", "a: 1"),
		)

		_, err := dd.Decode[any](t.Context())
		require.EqualError(t, err, "1:1: $.c: expected null, got mapping")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})
}

func TestDocument_Decode_AnchoredOrTaggedKeyPath(t *testing.T) {
	t.Parallel()

	// The path of an error at a key with an anchor or a tag, or under such
	// a key, names the key by its text. The decoder's own path survives
	// where it binds at the token of the error. Such places include the
	// first entry of the root mapping and the pair of a flow sequence. The
	// error of a key unmarshaler keeps that path in every place.
	tcs := map[string]struct {
		input  string
		decode func(context.Context, *niceyaml.Node) error
		err    string
	}{
		"anchored key": {
			input:  "&a 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:4: $.3~: expected boolean, got integer",
		},
		"tagged key": {
			input:  "!!int 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:7: $.3~: expected boolean, got integer",
		},
		"tagged and anchored key": {
			input:  "!!int &a 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:10: $.3~: expected boolean, got integer",
		},
		"anchored and tagged key": {
			input:  "&a !!int 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:10: $.3~: expected boolean, got integer",
		},
		"anchored key into a struct key": {
			input:  "&a 3: 1\n",
			decode: decodeAs[map[struct{ A int }]int](),
			err:    "1:4: $.3~: expected mapping, got integer",
		},
		"tagged key into a struct key": {
			input:  "!!int 3: 1\n",
			decode: decodeAs[map[struct{ A int }]int](),
			err:    "1:7: $.3~: expected mapping, got integer",
		},
		"anchored key after a document start": {
			input:  "---\n&a 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "2:4: $.3~: expected boolean, got integer",
		},
		"anchored key after a comment": {
			input:  "# c\n&a 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "2:4: $.3~: expected boolean, got integer",
		},
		"anchored key of a tagged mapping": {
			input:  "!!map\n&a 3: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "2:4: $.3~: expected boolean, got integer",
		},
		"anchored key of a flow sequence pair": {
			input:  "[&a 3: 1]\n",
			decode: decodeAs[[]map[bool]int](),
			err:    "1:5: $[0].3~: expected boolean, got integer",
		},
		"tagged key of a flow sequence pair": {
			input:  "[!!int 3: 1]\n",
			decode: decodeAs[[]map[bool]int](),
			err:    "1:8: $[0].3~: expected boolean, got integer",
		},
		"anchored key of a nested flow sequence pair": {
			input:  "o: [&a 3: 1]\n",
			decode: decodeAs[map[string][]map[bool]int](),
			err:    "1:8: $.o[0].3~: expected boolean, got integer",
		},
		"anchored quoted key": {
			input:  "&a 'x y': [1]\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:4: $.'x y'~: expected boolean, got string",
		},
		"sequence under an anchored key": {
			input:  "&a 3: [1]\n",
			decode: decodeAs[map[int]int](),
			err:    "1:4: $.3: expected integer, got sequence",
		},
		"sequence under a tagged key": {
			input:  "!!int 3: [1]\n",
			decode: decodeAs[map[int]int](),
			err:    "1:7: $.3: expected integer, got sequence",
		},
		"sequence under an anchored double-quoted key": {
			input:  "&a \"q\": [1]\n",
			decode: decodeAs[map[string]map[bool]int](),
			err:    "1:4: $.q: expected mapping, got sequence",
		},
		"sequence under an anchored key of a flow sequence pair": {
			input:  "[&a 3: [1]]\n",
			decode: decodeAs[[]map[int]int](),
			err:    "1:5: $[0].3: expected integer, got sequence",
		},
		"anchored explicit key": {
			input:  "? &a 3\n: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:6: $.3~: expected boolean, got integer",
		},
		"tagged explicit key": {
			input:  "? !!int 3\n: 1\n",
			decode: decodeAs[map[bool]int](),
			err:    "1:9: $.3~: expected boolean, got integer",
		},
		"anchored key of an unmarshaler": {
			input:  "&a x: 1\n",
			decode: decodeAs[map[rejectingUnmarshaler]int](),
			err:    "1:4: $.x~: unmarshaler rejected the value",
		},
		"tagged key of an unmarshaler": {
			input:  "!!str x: 1\n",
			decode: decodeAs[map[rejectingUnmarshaler]int](),
			err:    "1:7: $.x~: unmarshaler rejected the value",
		},
		"anchored key of an unmarshaler in a nested mapping": {
			input:  "o:\n  &a x: 1\n",
			decode: decodeAs[map[string]map[rejectingUnmarshaler]int](),
			err:    "2:6: $.o.x~: unmarshaler rejected the value",
		},
		"anchored key of an unmarshaler in a flow mapping": {
			input:  "{&a x: 1}\n",
			decode: decodeAs[map[rejectingUnmarshaler]int](),
			err:    "1:5: $.x~: unmarshaler rejected the value",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			err := tc.decode(t.Context(), dd)
			require.EqualError(t, err, tc.err)
		})
	}
}

// derefKeys decodes n into a map of pointer keys of K and returns the map
// with the value of each key, so a table can compare it. It fails the
// test at a nil key.
func derefKeys[K comparable](t *testing.T, n *niceyaml.Node) (any, error) {
	t.Helper()

	m, err := n.Decode[map[*K]int](t.Context())
	if err != nil {
		return nil, err
	}

	out := make(map[K]int, len(m))
	for k, v := range m {
		require.NotNil(t, k)

		out[*k] = v
	}

	return out, nil
}

// panickingKey is a map key type whose function of TypeDefaults panics.
type panickingKey struct{ A int }

func TestDocument_Decode_ExplicitKeyNode(t *testing.T) {
	t.Parallel()

	type key = struct{ A int }

	// The decoder decodes the node of an explicit key, as it decodes the
	// same key without its "?". The parser also puts a "?" in front of a
	// flow collection that is the implicit key of an entry of a flow
	// collection. An error names the key by its text and sits at the node
	// of the key.
	tcs := map[string]struct {
		decode func(*testing.T, *niceyaml.Node) (any, error)
		want   any
		input  string
		err    string
	}{
		"scalar key into a boolean key": {
			input:  "? 3\n: 1\n",
			decode: decodedAs[map[bool]int],
			err:    "1:3: $.3~: expected boolean, got integer",
		},
		"scalar key into a struct key": {
			input:  "? 3\n: 1\n",
			decode: decodedAs[map[key]int],
			err:    "1:3: $.3~: expected mapping, got integer",
		},
		"scalar key into a pointer to a struct key": {
			input:  "? 3\n: 1\n",
			decode: decodedAs[map[*key]int],
			err:    "1:3: $.3~: expected mapping, got integer",
		},
		"scalar key of a flow mapping into a struct key": {
			input:  "{? 3 : 1}\n",
			decode: decodedAs[map[key]int],
			err:    "1:4: $.3~: expected mapping, got integer",
		},
		"scalar key of a flow mapping into a pointer to a struct key": {
			input:  "{? 3 : 1}\n",
			decode: decodedAs[map[*key]int],
			err:    "1:4: $.3~: expected mapping, got integer",
		},
		"scalar key of a flow sequence pair into a boolean key": {
			input:  "[? 3 : 1]\n",
			decode: decodedAs[[]map[bool]int],
			err:    "1:4: $[0].3~: expected boolean, got integer",
		},
		"scalar key of a flow sequence pair into a struct key": {
			input:  "[? 3 : 1]\n",
			decode: decodedAs[[]map[key]int],
			err:    "1:4: $[0].3~: expected mapping, got integer",
		},
		"sequence under the key": {
			input:  "? a\n: [1]\n",
			decode: decodedAs[map[string]int],
			err:    "1:3: $.a: expected integer, got sequence",
		},
		"mapping under the key": {
			input:  "? a\n: {x: 1}\n",
			decode: decodedAs[map[string]int],
			err:    "1:3: $.a: expected integer, got mapping",
		},
		"mapping under the key of a flow sequence pair": {
			input:  "[? a : {x: 1}]\n",
			decode: decodedAs[[]map[string]int],
			err:    "1:4: $[0].a: expected integer, got mapping",
		},
		"sequence under a key that decodes itself": {
			input:  "? x\n: [1]\n",
			decode: decodedAs[map[bytesKey]int],
			err:    "1:3: $.x: expected integer, got sequence",
		},
		"mapping key into a struct key": {
			input:  "? {a: 1}\n: 1\n",
			decode: decodedAs[map[key]int],
			want:   map[key]int{{A: 1}: 1},
		},
		"mapping key into a pointer to a struct key": {
			input:  "? {a: 1}\n: 1\n",
			decode: derefKeys[key],
			want:   map[key]int{{A: 1}: 1},
		},
		"mapping key into a boolean key": {
			input:  "? {a: 1}\n: 1\n",
			decode: decodedAs[map[bool]int],
			err:    "1:3: expected boolean, got mapping",
		},
		"sequence key into an integer key": {
			input:  "? [1]\n: 1\n",
			decode: decodedAs[map[int]int],
			err:    "1:3: expected integer, got sequence",
		},
		"sequence key into an interface key": {
			input:  "? [1]\n: 1\n",
			decode: decodedAs[map[any]int],
			err:    "1:3: cannot use a key of type []interface {} in a map of type map[interface {}]int",
		},
		"implicit mapping key of a flow mapping into a struct key": {
			input:  "{{a: 1}: 1}\n",
			decode: decodedAs[map[key]int],
			want:   map[key]int{{A: 1}: 1},
		},
		"implicit sequence key of a flow mapping into a struct key": {
			input:  "{[1]: 1}\n",
			decode: decodedAs[map[key]int],
			err:    "1:2: expected mapping, got sequence",
		},
		"implicit mapping key of a flow sequence pair into a struct key": {
			input:  "[{a: 1}: 1]\n",
			decode: decodedAs[[]map[key]int],
			want:   []map[key]int{{{A: 1}: 1}},
		},
		"sequence key into an array key": {
			input:  "? [1, 2]\n: 1\n",
			decode: decodedAs[map[[2]int]int],
			want:   map[[2]int]int{{1, 2}: 1},
		},
		"implicit sequence key of a flow mapping into an array key": {
			input:  "{[1, 2]: 1}\n",
			decode: decodedAs[map[[2]int]int],
			want:   map[[2]int]int{{1, 2}: 1},
		},
		"sequence key of a flow mapping into an array key": {
			input:  "{? [1, 2] : 1}\n",
			decode: decodedAs[map[[2]int]int],
			want:   map[[2]int]int{{1, 2}: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			got, err := tc.decode(t, dd)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// A panic of the defaults of the key type sits at the node of the key.
	boom := niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(*panickingKey) { panic("boom") }))

	panics := map[string]struct {
		input string
		at    string
	}{
		"block mapping": {input: "? x\n: 1\n", at: "1:3: "},
		"flow mapping":  {input: "{? x : 1}\n", at: "1:4: "},
	}

	for name, tc := range panics {
		t.Run("panic of the defaults of a key of a "+name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			_, err := dd.Decode[map[panickingKey]int](t.Context(), boom)
			require.ErrorAs(t, err, new(*niceyaml.PanicError))
			assert.True(t, strings.HasPrefix(err.Error(), tc.at), err.Error())
		})
	}
}

func TestDocument_Decode_PointerKeyUnmarshaler(t *testing.T) {
	t.Parallel()

	type keyed struct {
		B map[*bytesKey]int `yaml:"b"`
	}

	// A map whose key type is a pointer to a type that decodes itself
	// decodes each key as a map of *string keys does. A null key gives a
	// nil pointer.
	dd := yamltest.FirstDocument(t, "b:\n  ~: 1\n  a: 2\n")

	got, err := dd.Decode[keyed](t.Context())
	require.NoError(t, err)
	require.Len(t, got.B, 2)

	keys := map[string]int{}
	for k, v := range got.B {
		name := "<nil>"
		if k != nil {
			name = string(*k)
		}

		keys[name] = v
	}

	assert.Equal(t, map[string]int{"<nil>": 1, "a": 2}, keys)
}

func TestDocument_Decode_AliasKeyPath(t *testing.T) {
	t.Parallel()

	type intAndMaps struct {
		A int
		B []map[int]int
	}

	type stringAndKeys struct {
		A string
		B map[rejectingUnmarshaler]int
	}

	type stringAndKeyMaps struct {
		A string
		B []map[rejectingUnmarshaler]int
	}

	type stringAndBools struct {
		A string
		B map[bool]int
	}

	type stringAndBoolMaps struct {
		A string
		B []map[bool]int
	}

	// The path of an error at an alias key, or under such a key, names the
	// key by the text of the node of its anchor. An error in the alias key
	// itself binds at the anchor and names the use there, as an error in a
	// value alias does.
	tcs := map[string]struct {
		input  string
		decode func(context.Context, *niceyaml.Node) error
		err    string
	}{
		"sequence under an alias key of a flow sequence pair": {
			input:  stringtest.LinesLF("- &k 3", "- [*k : [1]]"),
			decode: decodeAs[[][]map[int]int](),
			err: stringtest.JoinLF(
				"2 problems",
				"1:6: $[0]: expected sequence, got integer",
				"2:4: $[1][0].3: expected integer, got sequence",
			),
		},
		"sequence under an alias key of a nested flow sequence pair": {
			input:  stringtest.LinesLF("a: &k 3", "b: [*k : [1]]"),
			decode: decodeAs[intAndMaps](),
			err:    "2:5: $.b[0].3: expected integer, got sequence",
		},
		"sequence under an alias key to a null anchor": {
			input:  stringtest.LinesLF("a: &k", "b: [*k : [1]]"),
			decode: decodeAs[intAndMaps](),
			err:    "2:5: $.b[0].null: expected integer, got sequence",
		},
		"sequence under an alias key to a tagged anchor": {
			input:  stringtest.LinesLF("a: &k !!int 3", "b: [*k : [1]]"),
			decode: decodeAs[intAndMaps](),
			err:    "2:5: $.b[0].3: expected integer, got sequence",
		},
		"alias key of an unmarshaler": {
			input:  stringtest.LinesLF("a: &k x", "b:", "  *k : 1"),
			decode: decodeAs[stringAndKeys](),
			err:    "3:3: $.b.x~: unmarshaler rejected the value",
		},
		"alias key of an unmarshaler in a flow mapping": {
			input:  stringtest.LinesLF("a: &k x", "b: {*k : 1}"),
			decode: decodeAs[stringAndKeys](),
			err:    "2:5: $.b.x~: unmarshaler rejected the value",
		},
		"alias key of an unmarshaler in a flow sequence pair": {
			input:  stringtest.LinesLF("a: &k x", "b: [*k : 1]"),
			decode: decodeAs[stringAndKeyMaps](),
			err:    "2:5: $.b[0].x~: unmarshaler rejected the value",
		},
		"alias key": {
			input:  stringtest.LinesLF("a: &k 3", "b:", "  *k : 1"),
			decode: decodeAs[stringAndBools](),
			err:    "1:7: $.b.3~: expected boolean, got integer",
		},
		"alias key in a flow mapping": {
			input:  stringtest.LinesLF("a: &k 3", "b: {*k : 1}"),
			decode: decodeAs[stringAndBools](),
			err:    "1:7: $.b.3~: expected boolean, got integer",
		},
		"alias key of a flow sequence pair": {
			input:  stringtest.LinesLF("a: &k 3", "b: [*k : 1]"),
			decode: decodeAs[stringAndBoolMaps](),
			err:    "1:7: $.b[0].3~: expected boolean, got integer",
		},
		"alias key of a flow sequence pair in a sequence": {
			input:  stringtest.LinesLF("- &k 3", "- [*k : 1]"),
			decode: decodeAs[[][]map[bool]int](),
			err: stringtest.JoinLF(
				"2 problems",
				"1:6: $[0]: expected sequence, got integer",
				"1:6: $[1][0].3~: expected boolean, got integer",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			err := tc.decode(t.Context(), dd)
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_Misnest(t *testing.T) {
	t.Parallel()

	// Go-yaml's parser nests the lines after a tag on an empty value in
	// that value, where YAML reads them outside it. Each decode of the
	// document fails at the tag rather than read the other tree.
	tcs := map[string]struct {
		input string
		want  any
		err   string
	}{
		"tag on an empty value before a key at its column": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			err:   "1:4: $.a: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag on an empty value before a key at a smaller column": {
			input: stringtest.LinesLF("a:", "  b: !t", "c: 1"),
			err:   "2:6: $.a.b: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag on an empty item before an item": {
			input: stringtest.LinesLF("- !t", "- 1"),
			err:   "1:3: $[0]: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag with a comment on an empty value": {
			input: stringtest.LinesLF("a: !t # c", "b: 1"),
			err:   "1:4: $.a: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag after an anchor on an empty value": {
			input: stringtest.LinesLF("a: &x !t", "b: 1"),
			err:   "1:7: $.a: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tab after a tag on an empty value": {
			input: stringtest.LinesLF("a: !t\t", "z: 1"),
			err:   "1:4: $.a: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"anchor on an empty item before a key": {
			input: stringtest.LinesLF("r0:", "- &x0", "r1: 1"),
			err: "2:3: $.r0[0]: go-yaml nests the lines after the anchor &x0 in its value, but YAML reads " +
				"them outside it",
		},
		"anchor on an empty value before a key": {
			input: stringtest.LinesLF("a: &x", "b: 1"),
			want:  map[string]any{"a": nil, "b": uint64(1)},
		},
		"tag on a mapping on the next line": {
			input: stringtest.LinesLF("a: !t", "  b: 1"),
			want:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"tag on a sequence at the column of its key": {
			input: stringtest.LinesLF("a: !t", "- 1"),
			want:  map[string]any{"a": []any{uint64(1)}},
		},
		"tag on an empty value at the end": {
			input: stringtest.LinesLF("z: 1", "a: !t"),
			want:  map[string]any{"a": nil, "z": uint64(1)},
		},
		"tag on a flow mapping before a key": {
			input: stringtest.LinesLF("a: !t {}", "b: 1"),
			want:  map[string]any{"a": map[string]any{}, "b": uint64(1)},
		},
		"null tag on an anchored flow mapping before a key": {
			// Go-yaml's parser leaves the entry d out of the tree.
			input: stringtest.LinesLF("c: !!null &k1 {B: &k0 {x: 1}}", "d: *k0", "a: 1"),
			err:   "1:4: $.c: go-yaml leaves out line 2 after the value of the tag !!null, but YAML reads it",
		},
		"string tag on an anchored flow sequence before a merge key": {
			input: stringtest.LinesLF("s: &s {x: 1}", "c: !!str &k [1]", "<<: *s"),
			err:   "2:4: $.c: go-yaml leaves out line 3 after the value of the tag !!str, but YAML reads it",
		},
		"string tag on an anchored block mapping before a key": {
			input: stringtest.LinesLF("a:", "  c: !!str &k", "    x: 1", "  d: 2"),
			err:   "2:6: $.a.c: go-yaml leaves out line 4 after the value of the tag !!str, but YAML reads it",
		},
		"int tag on an anchored scalar on the next line before a key": {
			input: stringtest.LinesLF("a: !!int &k", "  1", "b: 2"),
			err:   "1:4: $.a: go-yaml leaves out line 3 after the value of the tag !!int, but YAML reads it",
		},
		"null tag and a tab on an anchored flow mapping before a key": {
			// The tab closes the tag, as a space does.
			input: stringtest.LinesLF("c: !!null\t&k {x: 1}", "d: 2"),
			err:   "1:4: $.c: go-yaml leaves out line 2 after the value of the tag !!null, but YAML reads it",
		},
		"line comment after a tagged anchored flow mapping": {
			// The parser takes the comment as the line comment of the mapping
			// and leaves out the entry below it.
			input: stringtest.LinesLF("c: !!null &k {x: 1} # l", "d: 2"),
			err:   "1:4: $.c: go-yaml leaves out line 2 after the value of the tag !!null, but YAML reads it",
		},
		"comment line after a tagged anchored flow mapping": {
			// The parser leaves out only the comment. YAML defines !!null as
			// a scalar tag, so the decoder refuses the mapping under it.
			input: stringtest.LinesLF("c: !!null &k {x: 1}", "# l", "d: 2"),
			err:   "1:1: $.c: expected null, got mapping",
		},
		"string tag on an anchored scalar in a flow mapping": {
			input: "{x: !!str &k a, y: 2}",
			want:  map[string]any{"x": "a", "y": uint64(2)},
		},
		"tagged anchored flow mapping at the end": {
			// The decoder refuses the mapping under the scalar tag !!null.
			input: stringtest.LinesLF("d: 2", "c: !!null &k {x: 1}"),
			err:   "2:1: $.c: expected null, got mapping",
		},
		"tag on an empty value in a compact mapping key before a key": {
			// YAML reads {{a: !t null}: null, b: 1}. A path does not name a
			// node in a key, so the error has none.
			input: stringtest.LinesLF("? a: !t", "b: 1"),
			err:   "1:6: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag on an empty value in a nested compact mapping key before a key": {
			input: stringtest.LinesLF("k:", "  ? a: !t", "  b: 1"),
			err:   "2:8: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag on an empty value in a compact mapping key before an item": {
			input: stringtest.LinesLF("? a: !t", "- b"),
			err:   "1:6: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"anchor on an empty value in a compact mapping key before a key": {
			input: stringtest.LinesLF("? a: &x", "b: 1"),
			want:  map[string]any{"map[a:<nil>]": nil, "b": uint64(1)},
		},
		"tag on a mapping in a compact mapping key": {
			input: stringtest.LinesLF("? a: !t", "    b: 1", ": c"),
			want:  map[string]any{"map[a:map[b:1]]": "c"},
		},
		"block sequence key at the column of the indicator": {
			input: stringtest.LinesLF("? ", "- a", ": c"),
			want:  map[string]any{"[a]": "c"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			got, err := dd.Decode[any](t.Context())
			if tc.err == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				return
			}

			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrDecode)
			assert.True(t, niceyaml.IsInvalid(err))
		})
	}
}

func TestNode_Decode_Misnest(t *testing.T) {
	t.Parallel()

	// The check covers the whole document. So a decode of a value before
	// the tag fails too, and a path after the tag does not read as absent.
	const misnest = "2:4: $.a: go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it"

	dd := yamltest.FirstDocument(t, stringtest.LinesLF("z: 0", "a: !t", "b: 1", "c: 2"))

	t.Run("DecodeAt a value before the tag", func(t *testing.T) {
		t.Parallel()

		_, err := dd.DecodeAt[int](t.Context(), paths.MustParse("$.z"))
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("DecodeAt a path that go-yaml reads", func(t *testing.T) {
		t.Parallel()

		_, err := dd.DecodeAt[any](t.Context(), paths.MustParse("$.a.b"))
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("DecodeAt a path that YAML reads", func(t *testing.T) {
		t.Parallel()

		_, err := dd.DecodeAt[any](t.Context(), paths.MustParse("$.b"))
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("DecodeIfPresent a path that YAML reads", func(t *testing.T) {
		t.Parallel()

		var v any

		found, err := dd.DecodeIfPresent(t.Context(), paths.MustParse("$.b"), &v)
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.False(t, found)
	})

	t.Run("DecodeInto a node inside the tag", func(t *testing.T) {
		t.Parallel()

		n, err := dd.At(paths.MustParse("$.a.c"))
		require.NoError(t, err)

		var v int

		err = n.DecodeInto(t.Context(), &v)
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("Source.Decode", func(t *testing.T) {
		t.Parallel()

		src := niceyaml.NewSourceFromString(stringtest.LinesLF("a: !t", "b: 1"))

		_, err := src.Decode[map[string]any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("YAMLComments", func(t *testing.T) {
		t.Parallel()

		got, err := dd.YAMLComments(t.Context())
		require.EqualError(t, err, misnest)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.Nil(t, got)
	})

	t.Run("a reference document", func(t *testing.T) {
		t.Parallel()

		// YAML reads base as {x: !t null}, and go-yaml reads it as
		// {x: {y: 1}}.
		refs := niceyaml.NewSourceFromString(stringtest.LinesLF("base: &b", "  x: !t", "y: 1"))
		src := niceyaml.NewSourceFromString(stringtest.LinesLF("a: *b", "z: 0"), niceyaml.WithReferences(refs))
		doc := yamltest.Document(t, src)

		const want = "2:6: $.base.x: go-yaml nests the lines after the tag !t in its value, but YAML reads them " +
			"outside it"

		_, err := src.Decode[map[string]any](t.Context())
		require.EqualError(t, err, want)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		_, err = doc.DecodeAt[int](t.Context(), paths.MustParse("$.z"))
		require.EqualError(t, err, want)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		_, err = doc.YAMLComments(t.Context())
		require.EqualError(t, err, want)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("a merge key that reads a reference document", func(t *testing.T) {
		t.Parallel()

		// YAML reads base as {x: !t null, y: 1}, and go-yaml reads it as
		// {x: {y: 1}}. So YAML reads $.a.y, and go-yaml does not.
		refs := niceyaml.NewSourceFromString(stringtest.LinesLF("base: &b", "  x: !t", "  y: 1"))
		src := niceyaml.NewSourceFromString(
			stringtest.LinesLF("a:", "  <<: *b", "  k: 1"),
			niceyaml.WithReferences(refs),
		)
		doc := yamltest.Document(t, src)
		path := paths.MustParse("$.a.y")

		const want = "2:6: $.base.x: go-yaml nests the lines after the tag !t in its value, but YAML reads them " +
			"outside it"

		_, err := doc.DecodeAt[int](t.Context(), path)
		require.EqualError(t, err, want)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		var v int

		found, err := doc.DecodeIfPresent(t.Context(), path, &v)
		require.EqualError(t, err, want)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.False(t, found)
	})
}

func TestNode_Decode_Dropped(t *testing.T) {
	t.Parallel()

	// Go-yaml's parser leaves out the line after the value of an anchor
	// under a scalar tag. So a path to that line does not read as absent.
	const dropped = "1:4: $.c: go-yaml leaves out line 2 after the value of the tag !!null, but YAML " +
		"reads it"

	dd := yamltest.FirstDocument(t, stringtest.LinesLF("c: !!null &k {x: 1}", "d: 2", "a: 1"))

	t.Run("DecodeIfPresent the line that go-yaml leaves out", func(t *testing.T) {
		t.Parallel()

		var v int

		found, err := dd.DecodeIfPresent(t.Context(), paths.MustParse("$.d"), &v)
		require.EqualError(t, err, dropped)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.False(t, found)
	})

	t.Run("DecodeAt a value after the line", func(t *testing.T) {
		t.Parallel()

		_, err := dd.DecodeAt[int](t.Context(), paths.MustParse("$.a"))
		require.EqualError(t, err, dropped)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("a reference document", func(t *testing.T) {
		t.Parallel()

		refs := niceyaml.NewSourceFromString(stringtest.LinesLF("base: &b", "  c: !!str &k [1]", "  d: 2"))
		src := niceyaml.NewSourceFromString(stringtest.LinesLF("a: *b"), niceyaml.WithReferences(refs))

		_, err := src.Decode[map[string]any](t.Context())
		require.EqualError(t, err,
			"2:6: $.base.c: go-yaml leaves out line 3 after the value of the tag !!str, but YAML reads it")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})
}

func TestDocument_DecodeInto(t *testing.T) {
	t.Parallel()

	t.Run("keeps fields absent from the document", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "name: test")

		result := plainConfig{Name: "default", Value: 7}

		err := dd.DecodeInto(t.Context(), &result)
		require.NoError(t, err)
		assert.Equal(t, plainConfig{Name: "test", Value: 7}, result)
	})

	t.Run("leaves the value as it is for a document that holds no value", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input      string
			references []string
		}{
			// The body of each of these documents holds nothing, only
			// comments, or only a directive above an empty document.
			"empty":        {input: ""},
			"comment only": {input: "# just a comment\n"},
			"directive":    {input: "%YAML 1.2\n---\n"},
			// Each of these holds a null.
			"null":           {input: "null\n"},
			"tilde":          {input: "~\n"},
			"anchored null":  {input: "&a null\n"},
			"anchored tilde": {input: "&a ~\n"},
			// Each of these tags a value it leaves out, which the go-yaml
			// decoder reads as null.
			"map tag after a header": {input: "--- !!map\n"},
			"seq tag":                {input: "!!seq\n"},
			"null tag":               {input: "!!null\n"},
			"local tag":              {input: "!custom\n"},
			"anchored seq tag":       {input: "&a !!seq\n"},
			// Each of these reads a null from a reference document.
			"alias to a null of a reference document": {
				input:      "*none\n",
				references: []string{"none: &none ~\n"},
			},
			"alias to a tagged null of a reference document": {
				input:      "*none\n",
				references: []string{"none: &none !!null\n"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references...))

				slice := []string{"default"}

				err := dd.DecodeInto(t.Context(), &slice)
				require.NoError(t, err)
				assert.Equal(t, []string{"default"}, slice)

				array := [2]string{"a", "b"}

				err = dd.DecodeInto(t.Context(), &array)
				require.NoError(t, err)
				assert.Equal(t, [2]string{"a", "b"}, array)

				config := plainConfig{Name: "default", Value: 7}

				err = dd.DecodeInto(t.Context(), &config)
				require.NoError(t, err)
				assert.Equal(t, plainConfig{Name: "default", Value: 7}, config)

				value := 1

				err = dd.DecodeInto(t.Context(), &value)
				require.NoError(t, err)
				assert.Equal(t, 1, value)

				got, err := dd.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Nil(t, got)
			})
		}
	})

	t.Run("leaves the value as it is for a scoped tagged null", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "items: !!seq\n")
		scoped := yamltest.At(t, dd, paths.Current().Child("items"))

		got, err := scoped.Decode[[]string](t.Context())
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("leaves the value as it is for a scoped null, as a field does", func(t *testing.T) {
		t.Parallel()

		type nullFields struct {
			Map    map[string]int `yaml:"map"`
			Config plainConfig    `yaml:"config"`
			Items  []plainConfig  `yaml:"items"`
			Int    int            `yaml:"int"`
			Uint   uint           `yaml:"uint"`
		}

		defaults := func() nullFields {
			return nullFields{
				Map:    map[string]int{"k": 1},
				Config: plainConfig{Name: "default", Value: 7},
				Int:    1,
				Uint:   2,
			}
		}

		// The go-yaml decoder rejects each of these nulls at the top of a
		// decode into an int, a uint, a map, or a struct. Each case names
		// how the document spells the null after a ":" or a "-". A Node at
		// an alias that reads a reference document holds the alias, and
		// the decode reads the null of its anchor there.
		tcs := map[string]struct {
			null       string
			references []string
		}{
			"no value": {null: ""},
			"null":     {null: " null"},
			"tilde":    {null: " ~"},
			"alias to a null of a reference document": {
				null:       " *none",
				references: []string{"none: &none ~\n"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, stringtest.LinesLF(
					"int:"+tc.null,
					"uint:"+tc.null,
					"map:"+tc.null,
					"config:"+tc.null,
					"items:",
					"  -"+tc.null,
				), yamltest.References(tc.references...))

				want := defaults()
				want.Items = []plainConfig{{}}

				whole := defaults()

				err := dd.DecodeInto(t.Context(), &whole)
				require.NoError(t, err)
				assert.Equal(t, want, whole)

				scoped := defaults()

				for key, target := range map[string]any{
					"int":    &scoped.Int,
					"uint":   &scoped.Uint,
					"map":    &scoped.Map,
					"config": &scoped.Config,
				} {
					err = yamltest.At(t, dd, paths.Current().Child(key)).DecodeInto(t.Context(), target)
					require.NoError(t, err, key)
				}

				items, err := dd.Nodes(paths.Current().Child("items").IndexAll())
				require.NoError(t, err)

				for _, item := range items {
					got, err := item.Decode[plainConfig](t.Context())
					require.NoError(t, err)

					scoped.Items = append(scoped.Items, got)
				}

				assert.Equal(t, want, scoped)
			})
		}
	})

	t.Run("leaves the value as it is for a scoped anchored null", func(t *testing.T) {
		t.Parallel()

		type intField struct {
			Int int `yaml:"int"`
		}

		// A path through an anchor reaches the null the anchor names, so a
		// scoped decode reads it as a decode of an anchored null document
		// reads it. A decode of the whole document reads the anchored null
		// in a field the same way.
		tcs := map[string]struct {
			input string
		}{
			"null":  {input: "int: &i null\nconfig: &c null\n"},
			"tilde": {input: "int: &i ~\nconfig: &c ~\n"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				value := 1

				err := yamltest.At(t, dd, paths.Current().Child("int")).DecodeInto(t.Context(), &value)
				require.NoError(t, err)
				assert.Equal(t, 1, value)

				config := plainConfig{Name: "default", Value: 7}

				err = yamltest.At(t, dd, paths.Current().Child("config")).DecodeInto(t.Context(), &config)
				require.NoError(t, err)
				assert.Equal(t, plainConfig{Name: "default", Value: 7}, config)

				whole := intField{Int: 1}

				err = dd.DecodeInto(t.Context(), &whole)
				require.NoError(t, err)
				assert.Equal(t, intField{Int: 1}, whole)
			})
		}
	})

	t.Run("rejects a tagged value the decoder cannot read", func(t *testing.T) {
		t.Parallel()

		type listConfig struct {
			Items []string `yaml:"items"`
		}

		// The go-yaml decoder reads a sequence out of each tagged string
		// and reports the tagged value.
		tcs := map[string]struct {
			input  string
			decode func(ctx context.Context, dd *niceyaml.Node) error
			err    string
		}{
			"str tag in a field": {
				input:  "items: !!str foo\n",
				decode: decodeAs[listConfig](),
				err:    "1:14: $.items: expected sequence, got string",
			},
			"str tag into a slice": {
				input:  "!!str foo\n",
				decode: decodeAs[[]string](),
				err:    "1:7: $: expected sequence, got string",
			},
			// An integer reads the text under the tag as it reads "0x1".
			"str tag on a hex integer into an int": {
				input:  "v: !!str 0x1\n",
				decode: decodeAs[struct{ V int }](),
				err:    "1:10: $.v: expected integer, got string",
			},
			// A map names the node under the tag.
			"str tag on an integer into a map": {
				input:  "k: !!str 1\n",
				decode: decodeAs[struct{ K map[string]int }](),
				err:    "1:10: $.k: expected mapping, got integer",
			},
			"str tag on a boolean into a map": {
				input:  "k: !!str True\n",
				decode: decodeAs[struct{ K map[string]int }](),
				err:    "1:10: $.k: expected mapping, got boolean",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				var err error

				require.NotPanics(t, func() {
					err = tc.decode(t.Context(), dd)
				})
				require.EqualError(t, err, tc.err)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				require.ErrorAs(t, err, new(*niceyaml.SourceError), "the rejection is not bound to the source")
			})
		}
	})

	t.Run("decodes a str tag on a float into an int as its text", func(t *testing.T) {
		t.Parallel()

		// An int reads the text "1.0" under the tag as it reads "1.0".
		dd := yamltest.FirstDocument(t, "v: !!str 1.0\n")

		got, err := dd.Decode[struct{ V int }](t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, got.V)
	})

	t.Run("decodes a seq tag without a value in a field as no value", func(t *testing.T) {
		t.Parallel()

		type listConfig struct {
			Name  string   `yaml:"name"`
			Items []string `yaml:"items"`
		}

		dd := yamltest.FirstDocument(t, "name: x\nitems: !!seq\n")

		got, err := dd.Decode[listConfig](t.Context())
		require.NoError(t, err)
		assert.Equal(t, listConfig{Name: "x"}, got)
	})

	t.Run("locates a panic at the value, not a head comment", func(t *testing.T) {
		t.Parallel()

		type listConfig struct {
			Items panickingUnmarshaler `yaml:"items"`
		}

		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			input  string
			path   paths.Path
			// The message of the error.
			err  string
			want position.Position
		}{
			"whole document": {
				input: stringtest.LinesLF(
					"# about the file",
					"",
					"name: x",
					"items: [a]",
				),
				decode: decodeAs[listConfig](),
				err:    "3:1: decoder panicked: unmarshaler rejected the value",
				want:   position.New(2, 0),
			},
			"scoped node": {
				input: stringtest.LinesLF(
					"a: 1",
					"wrap:",
					"  # the list",
					"  items: [a]",
				),
				path:   paths.Current().Child("wrap"),
				decode: decodeAs[listConfig](),
				err:    "4:3: decoder panicked: unmarshaler rejected the value",
				want:   position.New(3, 2),
			},
			"value the decode reads": {
				input:  stringtest.LinesLF("# note", "value: 1"),
				decode: decodeAs[panickingUnmarshaler](),
				err:    "2:1: decoder panicked: unmarshaler rejected the value",
				want:   position.New(1, 0),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				var err error

				require.NotPanics(t, func() {
					err = tc.decode(t.Context(), yamltest.AtOrSelf(t, dd, tc.path))
				})
				require.NotErrorIs(t, err, niceyaml.ErrDecode)
				require.EqualError(t, err, tc.err)
				requirePanic(t, err)

				_, ok := errors.AsType[yaml.Error](err)
				assert.False(t, ok, "a go-yaml error is in the chain")

				assert.Equal(t, tc.want, yamltest.RangeOf(t, yamltest.RequireSourceError(t, err)).Start)
			})
		}
	})

	// The target fails the call before a validator runs, and before
	// DecodeIfPresent resolves its path, so the mistake shows whether or
	// not the document holds the value.
	t.Run("rejects a target that is not a non-nil pointer", func(t *testing.T) {
		t.Parallel()

		var nilConfig *plainConfig

		tcs := map[string]struct {
			target any
			want   string
		}{
			"nil": {
				target: nil,
				want:   "cfg.yaml: decode target is not a non-nil pointer: got nil",
			},
			"value": {
				target: 5,
				want:   "cfg.yaml: decode target is not a non-nil pointer: got int",
			},
			"nil pointer": {
				target: nilConfig,
				want:   "cfg.yaml: decode target is not a non-nil pointer: got *niceyaml_test.plainConfig",
			},
		}

		// Returns a call of DecodeIfPresent for the value at path. The
		// target fails the call, so it finds nothing.
		ifPresent := func(path paths.Path) func(*testing.T, *niceyaml.Node, any, niceyaml.DecodeOption) error {
			return func(t *testing.T, doc *niceyaml.Node, target any, opt niceyaml.DecodeOption) error {
				t.Helper()

				found, err := doc.DecodeIfPresent(t.Context(), path, target, opt)
				assert.False(t, found)

				return err //nolint:wrapcheck // The test inspects the error of the call.
			}
		}

		calls := map[string]func(t *testing.T, doc *niceyaml.Node, target any, opt niceyaml.DecodeOption) error{
			"DecodeInto": func(t *testing.T, doc *niceyaml.Node, target any, opt niceyaml.DecodeOption) error {
				t.Helper()

				return doc.DecodeInto(t.Context(), target, opt)
			},
			"DecodeIfPresent of a value the document holds":      ifPresent(paths.Current().Child("version")),
			"DecodeIfPresent of a value the document leaves out": ifPresent(paths.Current().Child("name")),
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				for callName, call := range calls {
					t.Run(callName, func(t *testing.T) {
						t.Parallel()

						var called bool

						doc := yamltest.FirstDocumentWithPath(t, "version: 3\n", "cfg.yaml")

						err := call(t, doc, tc.target, niceyaml.WithValidator(nameSchema(&called)))
						require.ErrorIs(t, err, niceyaml.ErrDecodeTarget)
						require.ErrorAs(t, err, new(*niceyaml.SourceError))
						assert.Equal(t, tc.want, err.Error())
						assert.False(t, called, "the validator should not run for a bad target")
					})
				}
			})
		}
	})

	t.Run("decodes through a pointer target", func(t *testing.T) {
		t.Parallel()

		// A selfPointer never reaches a value that is not a pointer.
		type selfPointer *selfPointer

		// Decodes into a pointer to a config and returns the pointer the
		// decode leaves.
		intoConfig := func(t *testing.T, dd *niceyaml.Node) (any, error) {
			t.Helper()

			got := &plainConfig{Value: 7}

			err := dd.DecodeInto(t.Context(), &got)

			return got, err //nolint:wrapcheck // The test inspects the error of the decode.
		}

		// Decodes as intoConfig does, and checks that the decode left the
		// pointer in place.
		intoSameConfig := func(t *testing.T, dd *niceyaml.Node) (any, error) {
			t.Helper()

			got := &plainConfig{Value: 7}
			before := got

			err := dd.DecodeInto(t.Context(), &got)
			assert.Same(t, before, got, "the decode replaced the pointer")

			return got, err //nolint:wrapcheck // The test inspects the error of the decode.
		}

		tcs := map[string]struct {
			decode     func(t *testing.T, dd *niceyaml.Node) (any, error)
			want       any
			err        error
			input      string
			references []string
		}{
			"Decode validates the value": {
				input:  "name: a\nvalue: 1\n",
				decode: decodedAs[*validatorConfig],
				want:   &validatorConfig{Name: "a", Value: 1, validated: true},
			},
			"Decode returns the error of Validate": {
				input:  "value: 1\n",
				decode: decodedAs[*validatorConfig],
				want:   (*validatorConfig)(nil),
				err:    errNameRequired,
			},
			"DecodeInto allocates a nil pointer": {
				input: "name: a\nvalue: 1\n",
				decode: func(t *testing.T, dd *niceyaml.Node) (any, error) {
					t.Helper()

					var got *validatorConfig

					err := dd.DecodeInto(t.Context(), &got)

					return got, err //nolint:wrapcheck // The test inspects the error of the decode.
				},
				want: &validatorConfig{Name: "a", Value: 1, validated: true},
			},
			"DecodeInto keeps the fields of a non-nil pointer": {
				input:  "name: a\n",
				decode: intoSameConfig,
				want:   &plainConfig{Name: "a", Value: 7},
			},
			"null": {
				input:  "null\n",
				decode: decodedAs[*validatorConfig],
				want:   (*validatorConfig)(nil),
			},
			"DecodeInto sets a non-nil pointer to nil for null": {
				input:  "null\n",
				decode: intoConfig,
				want:   (*plainConfig)(nil),
			},
			"DecodeInto keeps a non-nil pointer for a tagged null": {
				input:  "!!null\n",
				decode: intoSameConfig,
				want:   &plainConfig{Value: 7},
			},
			"anchored null": {
				input:  "&a null\n",
				decode: decodedAs[*validatorConfig],
				want:   (*validatorConfig)(nil),
			},
			"alias to a null of a reference document": {
				input:      "*x\n",
				references: []string{"a: &x ~\n"},
				decode:     decodedAs[*validatorConfig],
				want:       (*validatorConfig)(nil),
			},
			"DecodeInto sets a non-nil pointer to nil for an alias to a null": {
				input:      "*x\n",
				references: []string{"a: &x ~\n"},
				decode:     intoConfig,
				want:       (*plainConfig)(nil),
			},
			"anchored tagged alias to a null of a reference document": {
				input:      "&y !t *x\n",
				references: []string{"a: &x ~\n"},
				decode:     decodedAs[*validatorConfig],
				want:       (*validatorConfig)(nil),
			},
			"alias to a tagged null of a reference document": {
				input:      "*x\n",
				references: []string{"a: &x !!null\n"},
				decode:     decodedAs[*string],
				want:       (*string)(nil),
			},
			"DecodeInto keeps a non-nil pointer for an alias to a tagged null": {
				input:      "*x\n",
				references: []string{"a: &x !!null\n"},
				decode:     intoSameConfig,
				want:       &plainConfig{Value: 7},
			},
			"alias to a scalar of a reference document": {
				input:      "*x\n",
				references: []string{"a: &x 7\n"},
				decode:     decodedAs[*int],
				want:       new(7),
			},
			"comment only": {
				input:  "# comment\n",
				decode: decodedAs[*validatorConfig],
				want:   (*validatorConfig)(nil),
			},
			"scalar": {
				input:  "7\n",
				decode: decodedAs[*int],
				want:   new(7),
			},
			"string tag over no value": {
				input:  "!!str\n",
				decode: decodedAs[*string],
				want:   new(""),
			},
			"pointer to a pointer": {
				input:  "7\n",
				decode: decodedAs[**int],
				want:   new(new(7)),
			},
			// The decoder rejects a pointer type that never ends.
			"pointer type that refers to itself": {
				input:  "a: 1\n",
				decode: decodedAs[selfPointer],
				want:   selfPointer(nil),
				err:    niceyaml.ErrDecode,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references...))

				got, err := tc.decode(t, dd)
				if tc.err != nil {
					require.ErrorIs(t, err, tc.err)
				} else {
					require.NoError(t, err)
				}

				assert.Equal(t, tc.want, got)
			})
		}
	})
}

// mergeLeaf is a struct with two fields, so a second decode can set one
// and leave the other.
type mergeLeaf struct {
	A int `yaml:"a"`
	B int `yaml:"b"`
}

// mergeNested holds a [mergeLeaf] one struct down.
type mergeNested struct {
	Name string    `yaml:"name"`
	Leaf mergeLeaf `yaml:"leaf"`
}

// MergeInline holds the fields [mergeTarget] inlines.
type MergeInline struct {
	InA int `yaml:"in_a"`
	InB int `yaml:"in_b"`
}

// MergeShared holds the fields [mergeTarget] inlines through a pointer.
type MergeShared struct {
	SharedA int `yaml:"shared_a"`
	SharedB int `yaml:"shared_b"`
}

// mergeTarget holds a field of each kind that a second decode into one
// value merges or replaces.
type mergeTarget struct {
	*MergeShared `yaml:",inline"`
	MergeInline  `yaml:",inline"`

	Any     any                  `yaml:"any"`
	Map     map[string]mergeLeaf `yaml:"map"`
	Pointer *mergeLeaf           `yaml:"pointer"`
	Number  *int                 `yaml:"number"`
	Slice   []mergeLeaf          `yaml:"slice"`
	Nested  mergeNested          `yaml:"nested"`
	Struct  mergeLeaf            `yaml:"struct"`
	Array   [2]mergeLeaf         `yaml:"array"`
}

func TestNode_DecodeInto_Merge(t *testing.T) {
	t.Parallel()

	base := stringtest.Input(`
		in_a: 1
		in_b: 2
		shared_a: 1
		shared_b: 2
		struct: {a: 1, b: 2}
		nested: {name: n, leaf: {a: 1, b: 2}}
		pointer: {a: 1, b: 2}
		number: 1
		slice: [{a: 1, b: 2}, {a: 3, b: 4}]
		array: [{a: 1, b: 2}, {a: 3, b: 4}]
		map: {k: {a: 1, b: 2}, j: {a: 3, b: 4}}
		any: {k: v, j: w}
	`)

	// The value a decode of base fills, built anew for each case.
	decoded := func() mergeTarget {
		number := 1

		return mergeTarget{
			InA:         1,
			InB:         2,
			MergeShared: &MergeShared{SharedA: 1, SharedB: 2},
			Struct:      mergeLeaf{A: 1, B: 2},
			Nested:      mergeNested{Name: "n", Leaf: mergeLeaf{A: 1, B: 2}},
			Pointer:     &mergeLeaf{A: 1, B: 2},
			Number:      &number,
			Slice:       []mergeLeaf{{A: 1, B: 2}, {A: 3, B: 4}},
			Array:       [2]mergeLeaf{{A: 1, B: 2}, {A: 3, B: 4}},
			Map:         map[string]mergeLeaf{"k": {A: 1, B: 2}, "j": {A: 3, B: 4}},
			Any:         map[string]any{"k": "v", "j": "w"},
		}
	}

	// Each case decodes base into a value and then over into the same
	// value. The want func changes the value base filled into the value
	// both leave, and a nil one says over changed nothing. A program that
	// decodes one file over another relies on these results, and so does
	// a decode of [niceyaml.NewSourceFromLayers] into a value that holds defaults, so
	// a go-yaml release that changes one fails here first.
	tcs := map[string]struct {
		want func(v *mergeTarget)
		over string
	}{
		"a struct merges field by field": {
			over: "struct: {a: 9}\n",
			want: func(v *mergeTarget) { v.Struct.A = 9 },
		},
		"a nested struct merges at every depth": {
			over: "nested: {leaf: {a: 9}}\n",
			want: func(v *mergeTarget) { v.Nested.Leaf.A = 9 },
		},
		"an inline struct merges": {
			over: "in_a: 9\n",
			want: func(v *mergeTarget) { v.InA = 9 },
		},
		"an inline pointer to a struct merges": {
			over: "shared_a: 9\n",
			want: func(v *mergeTarget) { v.SharedA = 9 },
		},
		"a pointer to a struct merges": {
			over: "pointer: {a: 9}\n",
			want: func(v *mergeTarget) { v.Pointer.A = 9 },
		},
		"an empty mapping keeps a struct": {
			over: stringtest.LinesLF(
				"struct: {}",
				"nested: {leaf: {}}",
				"pointer: {}",
			),
		},
		"a slice replaces": {
			over: "slice: [{a: 9}]\n",
			want: func(v *mergeTarget) { v.Slice = []mergeLeaf{{A: 9}} },
		},
		"an empty sequence replaces a slice": {
			over: "slice: []\n",
			want: func(v *mergeTarget) { v.Slice = []mergeLeaf{} },
		},
		"an array replaces": {
			over: "array: [{a: 9}]\n",
			want: func(v *mergeTarget) { v.Array = [2]mergeLeaf{{A: 9}} },
		},
		"a map replaces": {
			over: "map: {k: {a: 9}}\n",
			want: func(v *mergeTarget) { v.Map = map[string]mergeLeaf{"k": {A: 9}} },
		},
		"an empty mapping replaces a map": {
			over: "map: {}\n",
			want: func(v *mergeTarget) { v.Map = map[string]mergeLeaf{} },
		},
		"a value of an interface type replaces": {
			over: "any: {z: y}\n",
			want: func(v *mergeTarget) { v.Any = map[string]any{"z": "y"} },
		},
		"a null keeps every kind but a pointer": {
			over: stringtest.LinesLF(
				"struct: {a: null}",
				"nested: null",
				"slice: null",
				"array: null",
				"map: null",
				"any: null",
			),
		},
		"a null sets a pointer to nil": {
			over: "pointer: null\nnumber: null\n",
			want: func(v *mergeTarget) { v.Pointer, v.Number = nil, nil },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got mergeTarget

			err := yamltest.FirstDocument(t, base).DecodeInto(t.Context(), &got)
			require.NoError(t, err)
			require.Equal(t, decoded(), got)

			err = yamltest.FirstDocument(t, tc.over).DecodeInto(t.Context(), &got)
			require.NoError(t, err)

			want := decoded()
			if tc.want != nil {
				tc.want(&want)
			}

			assert.Equal(t, want, got)
		})
	}
}

func TestWithAllowDuplicateKeys(t *testing.T) {
	t.Parallel()

	type config struct {
		Name string `yaml:"name"`
	}

	input := stringtest.Input(`
		name: first
		name: second
	`)

	t.Run("the parser rejects duplicate keys", func(t *testing.T) {
		t.Parallel()

		tcs := map[string][]niceyaml.SourceOption{
			"without option": nil,
			"a later false turns the option off": {
				niceyaml.WithAllowDuplicateKeys(true),
				niceyaml.WithAllowDuplicateKeys(false),
			},
		}

		for name, opts := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromString(input, opts...).File()
				require.Error(t, err)
				assert.Contains(t, err.Error(), `mapping key "name" already defined`)
			})
		}
	})

	t.Run("with option the last value wins", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, input, niceyaml.WithAllowDuplicateKeys(true))

		result, err := doc.Decode[config](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "second", result.Name)

		// At resolves the value the decode keeps.
		got, err := yamltest.At(t, doc, paths.Current().Child("name")).Decode[string](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "second", got)
	})

	t.Run("without option a decode refuses two keys it reads as one", func(t *testing.T) {
		t.Parallel()

		type mapped struct {
			M map[any]any `yaml:"m"`
		}

		type target struct {
			// Value returns a new pointer to decode into.
			value func() any
			opts  []niceyaml.DecodeOption
		}

		targets := map[string]target{
			"any": {value: func() any { return new(any) }},
			"ordered any": {
				value: func() any { return new(any) },
				opts:  []niceyaml.DecodeOption{niceyaml.WithYAMLOrderedMaps(true)},
			},
			"map[string]any":               {value: func() any { return new(map[string]any) }},
			"map[any]any":                  {value: func() any { return new(map[any]any) }},
			"map[int]string":               {value: func() any { return new(map[int]string) }},
			"map[float64]string":           {value: func() any { return new(map[float64]string) }},
			"map[string]string":            {value: func() any { return new(map[string]string) }},
			"map[string]map[string]string": {value: func() any { return new(map[string]map[string]string) }},
			"struct":                       {value: func() any { return new(mapped) }},
		}

		tcs := map[string]struct {
			input string
			// Err is the error of each decode without the option.
			err string
			// Want holds, by the name of each target that the case decodes
			// into, the value of the decode with the option.
			want map[string]any
		}{
			"an alias key in a flow mapping": {
				input: "x: &x 1\nm: {1: a, ? *x : b}\n",
				err:   `2:13: $.m.1~: duplicate key "1"`,
				want: map[string]any{
					"any": map[string]any{"x": uint64(1), "m": map[string]any{"1": "b"}},
					"ordered any": yaml.MapSlice{
						{Key: "x", Value: uint64(1)},
						{Key: "m", Value: yaml.MapSlice{{Key: "1", Value: "a"}, {Key: "1", Value: "b"}}},
					},
					"map[string]any": map[string]any{"x": uint64(1), "m": map[string]any{"1": "b"}},
					"map[any]any":    map[any]any{"x": uint64(1), "m": map[string]any{"1": "b"}},
					"struct":         mapped{M: map[any]any{uint64(1): "b"}},
				},
			},
			"an alias of an explicit key": {
				input: "{? &x a: 1, ? *x : 2}\n",
				err:   `1:15: $.a~: duplicate key "a"`,
				want: map[string]any{
					"any":            map[string]any{"a": uint64(2)},
					"ordered any":    yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "a", Value: uint64(2)}},
					"map[string]any": map[string]any{"a": uint64(2)},
					"map[any]any":    map[any]any{"a": uint64(2)},
				},
			},
			"an alias of a block key": {
				input: "&a a : 1\n*a : 2\n",
				err:   `2:1: $.a~: duplicate key "a"`,
				want: map[string]any{
					"any":            map[string]any{"a": uint64(2)},
					"ordered any":    yaml.MapSlice{{Key: "a", Value: uint64(1)}, {Key: "a", Value: uint64(2)}},
					"map[string]any": map[string]any{"a": uint64(2)},
					"map[any]any":    map[any]any{"a": uint64(2)},
				},
			},
			"an alias of an integer key": {
				input: "&a 1 : x\n*a : y\n",
				err:   `2:1: $.1~: duplicate key "1"`,
				want: map[string]any{
					"any":            map[string]any{"1": "y"},
					"ordered any":    yaml.MapSlice{{Key: "1", Value: "x"}, {Key: "1", Value: "y"}},
					"map[any]any":    map[any]any{uint64(1): "y"},
					"map[int]string": map[int]string{1: "y"},
				},
			},
			"an alias key in a mapping that a merge key holds": {
				input: "server: {<<: {&k name: a, *k : b}}\n",
				err:   `1:27: $.server.name~: duplicate key "name"`,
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
				err:   `2:21: $.server.name~: duplicate key "name"`,
				want: map[string]any{
					"any": map[string]any{"server": map[string]any{"name": "b"}},
					"ordered any": yaml.MapSlice{
						{Key: "server", Value: yaml.MapSlice{{Key: "name", Value: "a"}, {Key: "name", Value: "b"}}},
					},
					"map[string]map[string]string": map[string]map[string]string{"server": {"name": "b"}},
				},
			},
			"two spellings of one integer": {
				input: "1: first\n0x1: second\n",
				err:   `2:1: $.0x1~: duplicate key "1"`,
				want: map[string]any{
					"map[string]string": map[string]string{"1": "second"},
				},
			},
			"a float and an integer of one name": {
				input: "1.0: a\n1: b\n",
				err:   `2:1: $.1~: duplicate key "1"`,
				want: map[string]any{
					"map[any]any": map[any]any{float64(1): "a", uint64(1): "b"},
				},
			},
			"two names that give one key of a typed map": {
				input: "\"1.0\": a\n1: b\n",
				err:   `2:1: $.1~: duplicate key "1"`,
				want: map[string]any{
					"map[float64]string": map[float64]string{1: "b"},
				},
			},
		}

		for name, tc := range tcs {
			for targetName, want := range tc.want {
				t.Run(name+" into "+targetName, func(t *testing.T) {
					t.Parallel()

					tg := targets[targetName]
					require.NotNil(t, tg.value, "unknown target %q", targetName)

					err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), tg.value(), tg.opts...)
					require.ErrorIs(t, err, niceyaml.ErrDecode)
					require.NotErrorIs(t, err, niceyaml.ErrSyntax)
					require.EqualError(t, err, tc.err)

					got := tg.value()
					err = niceyaml.NewSourceFromString(tc.input, niceyaml.WithAllowDuplicateKeys(true)).
						DecodeInto(t.Context(), got, tg.opts...)
					require.NoError(t, err)
					assert.Equal(t, want, reflect.ValueOf(got).Elem().Interface())
				})
			}
		}
	})

	t.Run("without option a decode keeps keys it reads apart", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  any
		}{
			"an alias key to the value of an earlier entry": {
				input: "{a: &a c, *a : b}\n",
				want:  map[string]any{"a": "c", "c": "b"},
			},
			"a key beside a merge key that brings it in": {
				input: stringtest.LinesLF(
					"defaults: &d {host: h, port: 80}",
					"server:",
					"  <<: *d",
					"  port: 8080",
					"other:",
					"  port: 8080",
					"  <<: *d",
				),
				want: map[string]any{
					"defaults": map[string]any{"host": "h", "port": uint64(80)},
					"server":   map[string]any{"host": "h", "port": uint64(8080)},
					"other":    map[string]any{"host": "h", "port": uint64(8080)},
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("the parser refuses a quoted key beside the plain key it spells", func(t *testing.T) {
		t.Parallel()

		_, err := niceyaml.NewSourceFromString("m: {\"1\": a, 1: b}\n").Decode[any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.EqualError(t, err, `1:13: mapping key "1" already defined at [1:5]`)
	})

	t.Run("a reference document parses with the option of its own source", func(t *testing.T) {
		t.Parallel()

		ref := "defaults: &defaults {name: first, name: second}\n"

		tcs := map[string]struct {
			opts []niceyaml.SourceOption
			want map[string]config
			// A part of the message of the error every decode returns.
			err string
		}{
			"without option the duplicate key fails every decode": {
				err: `mapping key "name" already defined`,
			},
			"with option the last value wins": {
				opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
				want: map[string]config{"server": {Name: "second"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// The option on the source that reads the reference reaches
				// the decode of the reference, and not its parse.
				doc := yamltest.FirstDocument(t, "server: *defaults\n",
					niceyaml.WithAllowDuplicateKeys(true),
					niceyaml.WithReferences(niceyaml.NewSourceFromString(ref, tc.opts...)),
				)

				got, err := doc.Decode[map[string]config](t.Context())
				if tc.err != "" {
					require.ErrorIs(t, err, niceyaml.ErrSyntax)
					assert.ErrorContains(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("a decode checks a reference document with the option of the source that decodes", func(t *testing.T) {
		t.Parallel()

		refs := map[string]string{
			"repeated key": "defaults: &defaults {name: first, name: second}\n",
			"alias key":    "defaults: &defaults {&k name: first, *k : second}\n",
		}

		tcs := map[string]struct {
			input string
			// Err is the error of each decode of a source without the
			// option.
			err string
		}{
			"an alias of the mapping": {
				input: "server: *defaults\n",
				err:   `1:9: $.server.name~: duplicate key "name"`,
			},
			"a merge of the mapping": {
				input: "server: {<<: *defaults}\n",
				err:   `1:14: $.server.name~: duplicate key "name"`,
			},
		}

		for name, tc := range tcs {
			for refName, ref := range refs {
				t.Run(name+" with a "+refName, func(t *testing.T) {
					t.Parallel()

					reference := niceyaml.NewSourceFromString(ref, niceyaml.WithAllowDuplicateKeys(true))

					strict := yamltest.FirstDocument(t, tc.input, niceyaml.WithReferences(reference))

					_, err := strict.Decode[map[string]config](t.Context())
					require.ErrorIs(t, err, niceyaml.ErrDecode)
					require.EqualError(t, err, tc.err)

					_, err = strict.Decode[any](t.Context())
					require.ErrorIs(t, err, niceyaml.ErrDecode)
					require.EqualError(t, err, tc.err)

					allowed := yamltest.FirstDocument(t, tc.input,
						niceyaml.WithAllowDuplicateKeys(true),
						niceyaml.WithReferences(reference),
					)

					typed, err := allowed.Decode[map[string]config](t.Context())
					require.NoError(t, err)
					assert.Equal(t, map[string]config{"server": {Name: "second"}}, typed)

					untyped, err := allowed.Decode[any](t.Context())
					require.NoError(t, err)
					assert.Equal(t, map[string]any{"server": map[string]any{"name": "second"}}, untyped)
				})
			}
		}
	})
}

func TestDocument_Decode_MergeOverride(t *testing.T) {
	t.Parallel()

	type server struct {
		Host string `yaml:"host"`
		Port int    `yaml:"port"`
	}

	// Each case decodes the server of input into a struct and into a map
	// of a type, which are the targets the go-yaml decoder checks for a
	// duplicate key.
	tcs := map[string]struct {
		input string
		want  server
	}{
		"a key after the merge overrides it": {
			input: stringtest.LinesLF(
				"defaults: &defaults {host: h, port: 1}",
				"server:",
				"  <<: *defaults",
				"  port: 2",
			),
			want: server{Host: "h", Port: 2},
		},
		"a key before the merge overrides it": {
			input: stringtest.LinesLF(
				"defaults: &defaults {host: h, port: 1}",
				"server:",
				"  port: 2",
				"  <<: *defaults",
			),
			want: server{Host: "h", Port: 2},
		},
		"a key overrides a mapping the merge key holds": {
			input: stringtest.LinesLF(
				"server:",
				"  <<: {host: h, port: 1}",
				"  port: 2",
			),
			want: server{Host: "h", Port: 2},
		},
		"a key overrides a merge in a flow mapping": {
			input: stringtest.LinesLF(
				"defaults: &defaults {host: h, port: 1}",
				"server: {<<: *defaults, port: 2}",
			),
			want: server{Host: "h", Port: 2},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			at := paths.Current().Child("server")
			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.DecodeAt[server](t.Context(), at)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			whole, err := doc.Decode[map[string]server](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, whole["server"])

			typed, err := doc.DecodeAt[map[string]any](t.Context(), at)
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"host": tc.want.Host, "port": uint64(tc.want.Port)}, typed)

			// A path reads the entry the decode keeps.
			port, err := doc.DecodeAt[int](t.Context(), at.Child("port"))
			require.NoError(t, err)
			assert.Equal(t, tc.want.Port, port)
		})
	}
}

func TestDocument_Decode_MergeSourceHoldsItself(t *testing.T) {
	t.Parallel()

	// An alias inside its own anchor reads that anchor, so a sequence that
	// a merge key brings in can hold itself. The merge fails with the
	// merge-loop error at the alias that closes the loop, as go-yaml's
	// decoder alone fails. The loop wins over the kind error of an alias
	// of a reference document before it, because the decoder enters each
	// element of the sequence before it reads any of them.
	tcs := map[string]struct {
		input string
		refs  string
		err   string
	}{
		"after a scalar of a reference document": {
			input: "m: {q: &x [*r, *x], <<: *x}\n",
			refs:  "r: &r 1\n",
			err:   "1:16: decoder rejected the value: merge key loops back to anchor x",
		},
		"after a mapping of a reference document": {
			input: "m: {q: &x [*r, *x], <<: *x}\n",
			refs:  "r: &r {a: 1}\n",
			err:   "1:16: decoder rejected the value: merge key loops back to anchor x",
		},
		"without a reference document": {
			input: "m: {q: &x [{p: 1}, *x], <<: *x}\n",
			err:   "1:20: decoder rejected the value: merge key loops back to anchor x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []niceyaml.SourceOption

			if tc.refs != "" {
				opts = append(opts, yamltest.References(tc.refs))
			}

			doc := yamltest.FirstDocument(t, tc.input, opts...)

			_, err := doc.Decode[any](t.Context())
			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			var loop *yamldecode.MergeLoopError

			require.ErrorAs(t, err, &loop)
		})
	}
}

func TestDocument_Decode_MergeAnchorHoldsItsAlias(t *testing.T) {
	t.Parallel()

	// The anchor holds an alias of itself, as an element of its sequence or
	// as its whole content. A merge of an alias of the anchor reads the
	// inner alias inside the anchor, so the merge loops back to it. The
	// error names the inner alias, as go-yaml's decoder alone names it,
	// with and without the alias limit.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"element of the sequence": {
			input: "e: &e [*e]\nv: {<<: *e}\n",
			err:   "1:8: decoder rejected the value: merge key loops back to anchor e",
		},
		"element of the sequence under a block merge": {
			input: "e: &e [*e]\nv:\n  <<: *e\n",
			err:   "1:8: decoder rejected the value: merge key loops back to anchor e",
		},
		"tagged sequence": {
			input: "e: &e !t [*e]\nv: {<<: *e}\n",
			err:   "1:11: decoder rejected the value: merge key loops back to anchor e",
		},
		"tagged element": {
			input: "e: &e [!t *e]\nv: {<<: *e}\n",
			err:   "1:11: decoder rejected the value: merge key loops back to anchor e",
		},
		"alias of an anchor that holds the sequence": {
			input: "c: &c [*c]\nb: &b !t *c\nd: {<<: *b}\n",
			err:   "1:8: decoder rejected the value: merge key loops back to anchor c",
		},
		"whole content": {
			input: "e: &e !t *e\nv: {<<: *e}\n",
			err:   "1:10: decoder rejected the value: merge key loops back to anchor e",
		},
		"whole content under a block merge": {
			input: "e: &e !t *e\nv:\n  <<: *e\n",
			err:   "1:10: decoder rejected the value: merge key loops back to anchor e",
		},
		"whole content in a merged sequence": {
			input: "e: &e !t *e\nv: {<<: [*e]}\n",
			err:   "1:10: decoder rejected the value: merge key loops back to anchor e",
		},
		"mapping that merges itself": {
			input: "m: &m {<<: *m}\n",
			err:   "1:12: decoder rejected the value: merge key loops back to anchor m",
		},
	}

	type inline struct {
		Rest map[string]any `yaml:",inline"`
	}

	targets := map[string]func(context.Context, *niceyaml.Node) error{
		"any":        decodeAs[any](),
		"map":        decodeAs[map[string]map[string]any](),
		"struct":     decodeAs[struct{ V, D map[string]any }](),
		"inline map": decodeAs[inline](),
	}

	for name, tc := range tcs {
		for targetName, decode := range targets {
			for _, limit := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/limit=%t", name, targetName, limit), func(t *testing.T) {
					t.Parallel()

					doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithAliasLimit(limit))

					err := decode(t.Context(), doc)
					require.EqualError(t, err, tc.err)
					require.ErrorIs(t, err, niceyaml.ErrDecode)

					var loop *yamldecode.MergeLoopError

					require.ErrorAs(t, err, &loop)
				})
			}
		}
	}

	t.Run("read outside a merge", func(t *testing.T) {
		t.Parallel()

		// An alias of the anchor that no merge key reads still reads the
		// inner alias as null.
		doc := yamltest.FirstDocument(t, "e: &e [*e]\nv: *e\n")

		got, err := doc.Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"e": []any{nil}, "v": []any{nil}}, got)
	})
}

// plainValidated is a [niceyaml.SelfValidator] that returns an error with no
// location.
type plainValidated struct {
	Name string `yaml:"name"`
}

func (plainValidated) Validate() error {
	return errPlainValidation
}

func TestDocument_ErrorsBindToSource(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		name: first
		---
		name: second
	`)

	namePath := paths.Current().Child("name")

	// The helper asserts err is a [*niceyaml.SourceError] bound to the
	// source of doc.
	requireBound := func(t *testing.T, doc *niceyaml.Node, err error) {
		t.Helper()

		bound, ok := err.(*niceyaml.SourceError) //nolint:errorlint // The top-level value is the bound error.
		require.True(t, ok, "want *niceyaml.SourceError, got %T", err)
		assert.Same(t, doc.Source(), bound.Source())
	}

	type config struct {
		Name string `yaml:"name"`
	}

	badName := yamltest.ErrorAt("bad name", "name")
	failing := rejectingValidator(badName)
	// A validator that binds its own error, through the Node it gets.
	binding := niceyaml.ValidatorFunc(func(_ context.Context, doc *niceyaml.Node) error {
		return doc.Bind(badName)
	})

	// Each error resolves in the document of the call, so its position
	// reads from the line of that document.
	tcs := map[string]struct {
		// Returns the error of one document.
		call func(ctx context.Context, doc *niceyaml.Node) error
		// An error the result matches, for a case that names one.
		is error
		// The input, for a case that does not read the two documents of
		// the shared input.
		input string
		// The first line of the error of each document.
		want []string
	}{
		"Decode binds a decoding error": {
			call: decodeAs[struct {
				Name int `yaml:"name"`
			}](),
			is:   niceyaml.ErrDecode,
			want: []string{"1:7: $.name: expected integer, got string", "3:7: $.name: expected integer, got string"},
		},
		// The rejection of a sequence where a string belongs binds at the
		// key of the sequence rather than at its value.
		"Decode binds a decoding error of a sequence": {
			input: "name: [1, 2]\n",
			call:  decodeAs[config](),
			is:    niceyaml.ErrDecode,
			want:  []string{"1:1: $.name: expected string, got sequence"},
		},
		"DecodeAt binds a decoding error of a sequence": {
			input: "name: [1, 2]\n",
			call:  decodeAtAs[string](namePath),
			is:    niceyaml.ErrDecode,
			want:  []string{"1:1: $.name: expected string, got sequence"},
		},
		"Decode binds a validator error": {
			call: decodeAs[config](niceyaml.WithValidator(failing)),
			want: []string{"1:7: $.name: bad name", "3:7: $.name: bad name"},
		},
		"Decode binds an error a validator binds itself": {
			call: decodeAs[config](niceyaml.WithValidator(binding)),
			want: []string{"1:7: $.name: bad name", "3:7: $.name: bad name"},
		},
		"DecodeInto binds a validator error": {
			call: decodeIntoAs[config](niceyaml.WithValidator(failing)),
			want: []string{"1:7: $.name: bad name", "3:7: $.name: bad name"},
		},
		"DecodeAt binds a decoding error": {
			call: decodeAtAs[int](namePath),
			is:   niceyaml.ErrDecode,
			want: []string{"1:7: $.name: expected integer, got string", "3:7: $.name: expected integer, got string"},
		},
		"Validate binds a validator error": {
			call: func(ctx context.Context, doc *niceyaml.Node) error {
				return doc.Validate(ctx, failing)
			},
			want: []string{"1:7: $.name: bad name", "3:7: $.name: bad name"},
		},
		"Decode binds a self validation error": {
			call: decodeAs[failingValidator](),
			want: []string{"1:7: $.name: rejected", "3:7: $.name: rejected"},
		},
		"Decode binds a plain self validation error": {
			call: decodeAs[plainValidated](),
			is:   errPlainValidation,
			want: []string{"1:1: $: plain validation failure", "3:1: $: plain validation failure"},
		},
		"At binds a path resolution error": {
			call: func(_ context.Context, doc *niceyaml.Node) error {
				_, err := doc.At(paths.Current().Child("missing"))

				return err //nolint:wrapcheck // The test inspects the error of the call.
			},
			is:   paths.ErrNotFound,
			want: []string{"1:1: $.missing: not found", "3:1: $.missing: not found"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(input)
			if tc.input != "" {
				source = niceyaml.NewSourceFromString(tc.input)
			}

			var got []string

			for _, doc := range yamltest.Documents(t, source, len(tc.want)) {
				err := tc.call(t.Context(), doc)
				requireBound(t, doc, err)

				if tc.is != nil {
					require.ErrorIs(t, err, tc.is)
				}

				got = append(got, strings.SplitN(err.Error(), "\n", 2)[0])
			}

			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("a validator error bound to the source comes back as it is", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "name: a\n")

		var pre error

		validator := niceyaml.ValidatorFunc(func(_ context.Context, doc *niceyaml.Node) error {
			pre = yamltest.Bind(t, doc.Source(), yamltest.ErrorAt("bad name", "name"))

			return pre
		})

		_, err := doc.Decode[config](t.Context(), niceyaml.WithValidator(validator))
		assert.Same(t, pre, err)
		requireBound(t, doc, err)
	})
}

func TestDocument_Decode_Validator(t *testing.T) {
	t.Parallel()

	t.Run("receives the document and decodes on success", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, decodeNameValueDoc)

		var got *niceyaml.Node

		capture := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			got = n

			return nil
		})

		result, err := dd.Decode[plainConfig](t.Context(), niceyaml.WithValidator(capture))
		require.NoError(t, err)
		assert.Same(t, dd, got)
		assert.Same(t, dd, got.Document())
		assert.Equal(t, "test", result.Name)
		assert.Equal(t, 42, result.Value)
	})

	t.Run("decodes the node with the settings of the source", func(t *testing.T) {
		t.Parallel()

		// The alias names an anchor of the reference document the source
		// holds. The ordered map option reaches the decode that gets it and
		// no decode the validator runs.
		dd := yamltest.FirstDocument(t, stringtest.LinesLF("b:", "  c: *x"), yamltest.References("base: &x 1\n"))
		ordered := niceyaml.WithYAMLOrderedMaps(true)

		var (
			seen  []any
			nodes []*niceyaml.Node
		)

		record := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			nodes = append(nodes, n, n.Document())

			for _, node := range []*niceyaml.Node{n, n.Document()} {
				data, err := node.Decode[any](ctx)
				if err != nil {
					return err
				}

				seen = append(seen, data)
			}

			b, err := n.At(paths.Current().Child("b"))
			if err != nil {
				return fmt.Errorf("scope b: %w", err)
			}

			data, err := b.Decode[any](ctx)
			if err != nil {
				return err
			}

			seen = append(seen, data)

			return nil
		})

		inner := map[string]any{"c": uint64(1)}
		plain := map[string]any{"b": inner}
		want := yaml.MapSlice{{Key: "b", Value: yaml.MapSlice{{Key: "c", Value: uint64(1)}}}}

		got, err := dd.Decode[any](t.Context(), ordered, niceyaml.WithValidator(record))
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, []any{plain, plain, inner}, seen)

		seen = nil

		err = dd.Validate(t.Context(), record)
		require.NoError(t, err)
		assert.Equal(t, []any{plain, plain, inner}, seen)

		require.Len(t, nodes, 4)

		for _, n := range nodes {
			assert.Same(t, dd, n)
		}
	})

	t.Run("a typed nil pointer is no failure and the next validator runs", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "name: test\n")

		result, err := dd.Decode[plainConfig](t.Context(),
			niceyaml.WithValidator(typedNilValidator()),
			niceyaml.WithValidator(rejectingValidator(errDocumentRejected)),
		)
		require.ErrorIs(t, err, errDocumentRejected)
		assert.Equal(t, plainConfig{}, result)
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range nilValidators() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// The option panics where the program builds it, before
				// any decode.
				assert.PanicsWithValue(t, "niceyaml.WithValidator: validator is nil", func() {
					niceyaml.WithValidator(v)
				})
			})
		}
	})

	t.Run("NoValidator() passes every document", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, decodeNameValueDoc)

		result, err := dd.Decode[plainConfig](t.Context(), niceyaml.WithValidator(niceyaml.NoValidator()))
		require.NoError(t, err)
		assert.Equal(t, plainConfig{Name: "test", Value: 42}, result)
	})

	t.Run("a scoped decode passes the scope", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, decodeNameValueDoc)
		valuePath := paths.Doc().Child("value")
		scoped := yamltest.At(t, dd, valuePath)

		var got *niceyaml.Node

		capture := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			got = n

			return nil
		})

		value, err := scoped.Decode[int](t.Context(), niceyaml.WithValidator(capture))
		require.NoError(t, err)
		assert.Same(t, scoped, got)
		assert.Equal(t, valuePath, got.Path())
		assert.Equal(t, 42, value)
	})

	t.Run("a validator that decodes the document runs once", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, decodeNameValueDoc)

		var runs int

		// A validator shaped like schema.Schema.Check decodes the
		// document to inspect it. Its own decode must carry no hooks, or
		// the validator would run itself again on every decode it performs.
		inspect := niceyaml.ValidatorFunc(func(ctx context.Context, doc *niceyaml.Node) error {
			runs++

			_, err := doc.Decode[any](ctx)

			return err
		})

		result, err := dd.Decode[plainConfig](t.Context(), niceyaml.WithValidator(inspect))
		require.NoError(t, err)
		assert.Equal(t, 1, runs)
		assert.Equal(t, "test", result.Name)
		assert.Equal(t, 42, result.Value)
	})

	t.Run("a scoped decode inside a validator runs no validators", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, decodeNameValueDoc)

		// The decode of the name field carries no hooks, so readName does
		// not run again on its own decode, where the path of the field
		// selects nothing.
		readName := niceyaml.ValidatorFunc(func(ctx context.Context, doc *niceyaml.Node) error {
			scoped := yamltest.At(t, doc, paths.Current().Child("name"))

			name, err := scoped.Decode[string](ctx)
			if err != nil {
				return err
			}

			if name != "test" {
				return errNameRequired
			}

			return nil
		})

		_, err := dd.Decode[plainConfig](t.Context(), niceyaml.WithValidator(readName))
		require.NoError(t, err)
	})
}

// passingValidator returns a [niceyaml.Validator] that accepts every
// document.
func passingValidator() niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
		return nil
	})
}

// rejectingValidator returns a [niceyaml.Validator] that rejects every
// document with err.
func rejectingValidator(err error) niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
		return err
	})
}

// recordingValidator returns a [niceyaml.Validator] that accepts every
// document and appends name to order on each run.
func recordingValidator(order *[]string, name string) niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
		*order = append(*order, name)

		return nil
	})
}

// typedNilValidator returns a [niceyaml.Validator] that accepts every
// document by returning a nil [*niceyaml.Error] pointer.
func typedNilValidator() niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
		var e *niceyaml.Error

		return e
	})
}

// decodeSettings holds the source options and the decode options of one
// case of [validatorSettings].
type decodeSettings struct {
	source []niceyaml.SourceOption
	opts   []niceyaml.DecodeOption
}

// validating returns the decode options of s followed by the option
// that runs v.
func (s decodeSettings) validating(v niceyaml.Validator) []niceyaml.DecodeOption {
	return append(slices.Clone(s.opts), niceyaml.WithValidator(v))
}

// validatorSettings returns the settings under which a test repeats a
// decode that runs a validator, to show that the binding of the
// validator's error does not depend on them.
func validatorSettings() map[string]decodeSettings {
	return map[string]decodeSettings{
		"no options": {},
		"references": {
			source: []niceyaml.SourceOption{yamltest.References("base: &x 1\n")},
		},
		"ordered maps": {opts: []niceyaml.DecodeOption{niceyaml.WithYAMLOrderedMaps(true)}},
	}
}

func TestDocument_Decode_ValidatorErrorBoundToReceiver(t *testing.T) {
	t.Parallel()

	fail := rejectingValidator(errDocumentRejected)

	// A validator gets the receiver itself, whatever options the source
	// and the decode hold. A [niceyaml.ValidatorFunc] binds the error of
	// its function through it, and the decode binds the error a
	// validator of another type leaves unbound.
	validators := map[string]niceyaml.Validator{
		"returns an unbound error":             &fieldValidator{err: errDocumentRejected},
		"returns an unbound error from a func": fail,
		"binds its own error": niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			return n.Bind(errDocumentRejected)
		}),
		"binds at the root it reaches": niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			return n.Document().Bind(errDocumentRejected)
		}),
		"fails a decode of its own": niceyaml.ValidatorFunc(decodeAs[any](
			niceyaml.WithYAMLOrderedMaps(true),
			niceyaml.WithValidator(fail),
		)),
	}

	for name, tc := range validatorSettings() {
		for validatorName, validator := range validators {
			t.Run(name+"/"+validatorName, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, "a: 1\n", tc.source...)
				opts := tc.validating(validator)

				_, decodeErr := dd.Decode[any](t.Context(), opts...)
				validateErr := dd.Validate(t.Context(), validator)
				decodeIntoErr := dd.DecodeInto(t.Context(), new(any), niceyaml.DecodeOptions(opts...))

				for _, err := range []error{decodeErr, validateErr, decodeIntoErr} {
					bound := yamltest.RequireSourceError(t, err)
					require.ErrorIs(t, err, errDocumentRejected)
					assert.Same(t, dd, yamltest.BoundNode(t, bound))
					assert.Same(t, dd, yamltest.BoundDocument(t, bound))
				}
			})
		}
	}
}

func TestDocument_Decode_ScopedValidatorErrorDocument(t *testing.T) {
	t.Parallel()

	// The validator scopes the Node it gets to the second item and binds
	// its error there, so the scoped Node holds the error, and the root
	// of its document is the receiver.
	itemPath := paths.Doc().Child("items").Index(1)

	scopes := map[string]func(n *niceyaml.Node) (*niceyaml.Node, error){
		"at": func(n *niceyaml.Node) (*niceyaml.Node, error) {
			return n.At(itemPath)
		},
		"nodes": func(n *niceyaml.Node) (*niceyaml.Node, error) {
			items, err := n.Nodes(paths.Current().Child("items").IndexAll())
			if err != nil {
				return nil, fmt.Errorf("items: %w", err)
			}

			if len(items) != 2 {
				return nil, fmt.Errorf("got %d items", len(items))
			}

			return items[1], nil
		},
	}

	for name, tc := range validatorSettings() {
		for scopeName, scope := range scopes {
			t.Run(name+"/"+scopeName, func(t *testing.T) {
				t.Parallel()

				scoping := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
					scoped, err := scope(n)
					if err != nil {
						return fmt.Errorf("scope: %w", err)
					}

					return scoped.Bind(yamltest.ErrorAt("bad", "x"))
				})

				dd := yamltest.FirstDocument(t, stringtest.LinesLF(
					"x: 0",
					"items:",
					"  - x: 1",
					"  - x: 2",
				), tc.source...)

				_, err := dd.Decode[any](t.Context(), tc.validating(scoping)...)
				require.EqualError(t, err, "4:8: $.items[1].x: bad")

				bound := yamltest.RequireSourceError(t, err)
				assert.Equal(t, itemPath, yamltest.BoundNode(t, bound).Path())
				assert.Same(t, dd, yamltest.BoundDocument(t, bound))
			})
		}
	}
}

func TestDocument_Decode_ValidatorAmbiguousErrorBoundToReceiver(t *testing.T) {
	t.Parallel()

	// The validator decodes the Node it gets into a map whose NaN keys
	// give its errors no position. The errors bind to the Node the
	// decode runs on, whatever options the source and the decode hold.
	// A decode reads both keys as "NaN", so the source allows duplicate
	// keys.
	decoding := niceyaml.ValidatorFunc(decodeAs[map[float64]signed]())

	for name, tc := range validatorSettings() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := append(slices.Clone(tc.source), niceyaml.WithAllowDuplicateKeys(true))
			dd := yamltest.FirstDocument(t, "NaN: {n: -1}\n.nan: {n: -2}\n", source...)

			_, err := dd.Decode[any](t.Context(), tc.validating(decoding)...)
			require.Error(t, err)

			ambiguous := 0

			for _, bound := range yamltest.BoundIn(err) {
				assert.Same(t, dd, yamltest.BoundNode(t, bound))

				if errors.Is(bound.Unresolved(), niceyaml.ErrAmbiguousPath) {
					ambiguous++
				}
			}

			assert.Equal(t, 2, ambiguous)
		})
	}
}

func ExampleDecodeOptions() {
	ctx := context.Background()

	type manifest struct {
		Kind string `yaml:"kind"`
		Name string `yaml:"name"`
	}

	manifests := schema.MustCompile([]byte(`{"type": "object", "required": ["kind", "name"]}`))

	settings := niceyaml.DecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
	strict := niceyaml.DecodeOptions(niceyaml.WithValidator(manifests), settings)

	docs := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"kind: Service",
			"name: web",
			"---",
			"kind: Deployment",
			"name: web",
			"replicas: 3",
		),
		niceyaml.WithName("app.yaml"),
	).Documents()

	// Each whole document validates against the schema and decodes with
	// the settings.
	for _, doc := range docs {
		m, err := doc.Decode[manifest](ctx, strict)
		if err != nil {
			fmt.Println(err)

			continue
		}

		fmt.Println(m.Kind, m.Name)
	}

	kindPath := paths.Current().Child("kind")

	// The validator checks the node the call decodes, and the schema of
	// the document does not describe the value at $.kind.
	_, err := docs[0].DecodeAt[string](ctx, kindPath, strict)
	fmt.Println(err)

	// A decode of one value takes the settings without that schema.
	kind, err := docs[0].DecodeAt[string](ctx, kindPath, settings)
	fmt.Println(kind, err)

	// Output:
	// Service web
	// app.yaml:6:1: $.replicas~: unknown field "replicas"
	// app.yaml:1:7: $.kind: expected "object", got "string"
	// Service <nil>
}

func TestDecodeOptions(t *testing.T) {
	t.Parallel()

	type strictConfig struct {
		Name string `yaml:"name"`
	}

	input := stringtest.Input(`
		name: test
		extra: field
		---
		name: other
		extra: field
	`)

	record := func(order *[]string, name string) niceyaml.DecodeOption {
		return niceyaml.WithValidator(recordingValidator(order, name))
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)
	lax := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsIgnore)

	dd := yamltest.FirstDocument(t, input)

	t.Run("decodes every document with the options stated once", func(t *testing.T) {
		t.Parallel()

		var order []string

		opts := niceyaml.DecodeOptions(record(&order, "schema"), strict)

		for _, dd := range yamltest.Documents(t, niceyaml.NewSourceFromString(input), 2) {
			_, err := dd.Decode[strictConfig](t.Context(), opts)
			require.ErrorContains(t, err, `unknown field "extra"`)

			bound := yamltest.RequireSourceError(t, err)
			assert.Same(t, dd, yamltest.BoundNode(t, bound))
		}

		assert.Equal(t, []string{"schema", "schema"}, order)
	})

	t.Run("without options decodes as a call without options does", func(t *testing.T) {
		t.Parallel()

		got, err := dd.Decode[validatorConfig](t.Context(), niceyaml.DecodeOptions())
		require.NoError(t, err)
		assert.Equal(t, "test", got.Name)
		assert.True(t, got.validated, "the value did not validate itself")
	})

	t.Run("applies its options in order among the options of the call", func(t *testing.T) {
		t.Parallel()

		var order []string

		opts := niceyaml.DecodeOptions(
			record(&order, "first"),
			niceyaml.DecodeOptions(record(&order, "nested")),
			record(&order, "last"),
		)

		_, err := dd.Decode[strictConfig](t.Context(), record(&order, "before"), opts, record(&order, "after"))
		require.NoError(t, err)
		assert.Equal(t, []string{"before", "first", "nested", "last", "after"}, order)
	})

	t.Run("stops at the first validator that fails", func(t *testing.T) {
		t.Parallel()

		var order []string

		opts := niceyaml.DecodeOptions(
			record(&order, "first"),
			niceyaml.WithValidator(rejectingValidator(errNameRequired)),
			record(&order, "unreached"),
		)

		got, err := dd.Decode[strictConfig](t.Context(), opts, record(&order, "after"))
		require.ErrorIs(t, err, errNameRequired)
		assert.Equal(t, strictConfig{}, got)
		assert.Equal(t, []string{"first"}, order)
	})

	t.Run("the last WithUnknownFields of the call sets the mode", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			opts []niceyaml.DecodeOption
			err  string
		}{
			"the option alone": {
				opts: []niceyaml.DecodeOption{niceyaml.DecodeOptions(strict)},
				err:  `2:1: $.extra~: unknown field "extra"`,
			},
			"an option after it": {opts: []niceyaml.DecodeOption{niceyaml.DecodeOptions(strict), lax}},
			"an option before it": {
				opts: []niceyaml.DecodeOption{lax, niceyaml.DecodeOptions(strict)},
				err:  `2:1: $.extra~: unknown field "extra"`,
			},
			"two options inside it": {opts: []niceyaml.DecodeOption{niceyaml.DecodeOptions(strict, lax)}},
			"a nested value after an option": {
				opts: []niceyaml.DecodeOption{niceyaml.DecodeOptions(lax, niceyaml.DecodeOptions(strict))},
				err:  `2:1: $.extra~: unknown field "extra"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := dd.Decode[strictConfig](t.Context(), tc.opts...)
				if tc.err != "" {
					require.EqualError(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, strictConfig{Name: "test"}, got)
			})
		}
	})

	t.Run("the last WithSelfValidation of the call sets the value", func(t *testing.T) {
		t.Parallel()

		off := niceyaml.DecodeOptions(niceyaml.WithSelfValidation(false))

		got, err := dd.Decode[failingValidator](t.Context(), off)
		require.NoError(t, err)
		assert.Equal(t, "test", got.Name)

		_, err = dd.Decode[failingValidator](t.Context(), off, niceyaml.WithSelfValidation(true))
		require.Error(t, err, "the value validates itself")

		_, err = dd.Decode[failingValidator](t.Context(), niceyaml.WithSelfValidation(true), off)
		require.NoError(t, err)
	})

	t.Run("the same value twice runs its validators twice", func(t *testing.T) {
		t.Parallel()

		var order []string

		opts := niceyaml.DecodeOptions(record(&order, "schema"))

		_, err := dd.Decode[strictConfig](t.Context(), opts, opts) //nolint:gocritic // The call gets the value twice.
		require.NoError(t, err)
		assert.Equal(t, []string{"schema", "schema"}, order)
	})

	t.Run("a value built from another leaves it as it was", func(t *testing.T) {
		t.Parallel()

		var order []string

		base := niceyaml.DecodeOptions(record(&order, "base"), strict)
		derived := niceyaml.DecodeOptions(base, record(&order, "derived"), lax)

		got, err := dd.Decode[strictConfig](t.Context(), derived)
		require.NoError(t, err)
		assert.Equal(t, "test", got.Name)
		assert.Equal(t, []string{"base", "derived"}, order)

		order = nil

		_, err = dd.Decode[strictConfig](t.Context(), base)
		require.Error(t, err, "the first value keeps its strictness")
		assert.Equal(t, []string{"base"}, order, "the first value keeps its validators")
	})

	t.Run("a later custom unmarshaler replaces the one before it", func(t *testing.T) {
		t.Parallel()

		type marker string

		type holder struct {
			M   any    `yaml:"m"`
			Tag marker `yaml:"tag"`
		}

		// The last CustomUnmarshaler given for a type decodes it, so
		// the marker a decode yields names the option that came last.
		setMarker := func(value marker) niceyaml.DecodeOption {
			return niceyaml.OverrideTypeRules(
				niceyaml.CustomUnmarshaler(func(_ context.Context, m *marker, _ func(any) error) error {
					*m = value

					return nil
				}),
			)
		}

		base := niceyaml.DecodeOptions(niceyaml.WithYAMLOrderedMaps(true), setMarker("base"))
		derived := niceyaml.DecodeOptions(base, setMarker("derived"))

		dd := yamltest.FirstDocument(t, "m: {b: 1, a: 2}\ntag: x\n")

		got, err := dd.Decode[holder](t.Context(), derived)
		require.NoError(t, err)
		assert.Equal(t, yaml.MapSlice{
			{Key: "b", Value: uint64(1)},
			{Key: "a", Value: uint64(2)},
		}, got.M, "the options of the first value still apply")
		assert.Equal(t, marker("derived"), got.Tag, "the later options apply after the ones of the first value")

		got, err = dd.Decode[holder](t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, marker("base"), got.Tag, "the first value keeps its options")
	})

	t.Run("keeps its options when the caller edits the slice", func(t *testing.T) {
		t.Parallel()

		var order []string

		given := []niceyaml.DecodeOption{record(&order, "given")}
		opts := niceyaml.DecodeOptions(given...)
		given[0] = record(&order, "edited")

		_, err := dd.Decode[strictConfig](t.Context(), opts)
		require.NoError(t, err)
		assert.Equal(t, []string{"given"}, order)
	})

	t.Run("a nil option panics in the call that applies it", func(t *testing.T) {
		t.Parallel()

		var opts niceyaml.DecodeOption

		require.NotPanics(t, func() {
			opts = niceyaml.DecodeOptions(nil)
		})

		assert.Panics(t, func() {
			_, _ = dd.Decode[strictConfig](t.Context(), opts) //nolint:errcheck // The call panics before it returns.
		})
		assert.Panics(t, func() {
			_, _ = dd.Decode[strictConfig](t.Context(), nil) //nolint:errcheck // The call panics before it returns.
		}, "a nil option given to the call panics too")
	})
}

// TestDecodeOptions_EntryPoints gives one [niceyaml.DecodeOptions] value
// to every method that takes a [niceyaml.DecodeOption], and requires what
// the same options written out in the call give.
func TestDecodeOptions_EntryPoints(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		by_grade:
		  high: {url: http://h}
		extra: 1
	`)

	byGrade := paths.Current().Child("by_grade")
	unknown := `app.yaml:3:1: $.extra~: unknown field "extra"`
	notHTTP := `app.yaml:2:15: $.by_grade.high.url: url "ftp://h" is not http`

	// The value a layer changed after the decode, which the walk rejects.
	changed := func() *gradedConfig {
		return &gradedConfig{ByGrade: map[grade]upstream{gradeHigh: {URL: "ftp://h"}}}
	}

	// Each option shows that it reached the call. A grade decodes only
	// under gradeNames, and the walk binds at the key of the document
	// only under it. The unknown key fails only a strict decode. The
	// validator counts its runs, and the walk runs with the option that
	// turns it off for a decode.
	tcs := map[string]struct {
		// Calls the method on src, or on its document, with opts.
		call func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error
		err  string
		// How many times the validator runs.
		runs int
	}{
		"Node.Decode": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				_, err := yamltest.Document(t, src).Decode[gradedConfig](t.Context(), opts...)

				return err
			},
			err:  unknown,
			runs: 1,
		},
		"Node.DecodeInto": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return yamltest.Document(t, src).DecodeInto(t.Context(), new(gradedConfig), opts...)
			},
			err:  unknown,
			runs: 1,
		},
		"Node.DecodeAt": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				got, err := yamltest.Document(t, src).DecodeAt[map[grade]upstream](t.Context(), byGrade, opts...)
				assert.Equal(t, map[grade]upstream{gradeHigh: {URL: "http://h"}}, got)

				return err
			},
			runs: 1,
		},
		"Node.DecodeIfPresent": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				var got map[grade]upstream

				present, err := yamltest.Document(t, src).DecodeIfPresent(t.Context(), byGrade, &got, opts...)
				assert.True(t, present)
				assert.Equal(t, map[grade]upstream{gradeHigh: {URL: "http://h"}}, got)

				return err //nolint:wrapcheck // The test inspects the error of the call.
			},
			runs: 1,
		},
		"Node.SelfValidate": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return yamltest.Document(t, src).SelfValidate(t.Context(), changed(), opts...)
			},
			err: notHTTP,
		},
		"Source.Decode": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				_, err := src.Decode[gradedConfig](t.Context(), opts...)

				return err
			},
			err:  unknown,
			runs: 1,
		},
		"Source.DecodeInto": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return src.DecodeInto(t.Context(), new(gradedConfig), opts...)
			},
			err:  unknown,
			runs: 1,
		},
		"Source.SelfValidate": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return src.SelfValidate(t.Context(), changed(), opts...)
			},
			err: notHTTP,
		},
		"merged Source.Decode": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				_, err := yamltest.Layers(t, yamltest.Document(t, src)).Decode[gradedConfig](t.Context(), opts...)

				return err
			},
			err:  unknown,
			runs: 1,
		},
		"merged Source.DecodeInto": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return yamltest.Layers(t, yamltest.Document(t, src)).
					DecodeInto(t.Context(), new(gradedConfig), opts...)
			},
			err:  unknown,
			runs: 1,
		},
		"merged Source.SelfValidate": {
			call: func(t *testing.T, src *niceyaml.Source, opts ...niceyaml.DecodeOption) error {
				t.Helper()

				return yamltest.Layers(t, yamltest.Document(t, src)).SelfValidate(t.Context(), changed(), opts...)
			},
			err: notHTTP,
		},
	}

	// How the call gets the options.
	forms := map[string]func(opts []niceyaml.DecodeOption) []niceyaml.DecodeOption{
		"written out": func(opts []niceyaml.DecodeOption) []niceyaml.DecodeOption {
			return opts
		},
		"as one value": func(opts []niceyaml.DecodeOption) []niceyaml.DecodeOption {
			return []niceyaml.DecodeOption{niceyaml.DecodeOptions(opts...)}
		},
	}

	for name, tc := range tcs {
		for formName, form := range forms {
			t.Run(name+"/"+formName, func(t *testing.T) {
				t.Parallel()

				runs := 0

				opts := form([]niceyaml.DecodeOption{
					niceyaml.OverrideTypeRules(gradeNames),
					niceyaml.WithValidator(niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
						runs++

						return nil
					})),
					niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
					niceyaml.WithSelfValidation(false),
				})

				err := tc.call(t, niceyaml.NewSourceFromString(input, niceyaml.WithName("app.yaml")), opts...)
				if tc.err == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tc.err)
				}

				assert.Equal(t, tc.runs, runs)
			})
		}
	}
}

// rejectingUnmarshaler decodes itself and reports errUnmarshal, so the
// error the decoder returns is the caller's own rather than go-yaml's.
type rejectingUnmarshaler struct{}

func (*rejectingUnmarshaler) UnmarshalYAML([]byte) error {
	return errUnmarshal
}

// panickingUnmarshaler panics with errUnmarshal when it decodes itself,
// so the decode meets a panic below the node it reads.
type panickingUnmarshaler struct{}

func (*panickingUnmarshaler) UnmarshalYAML([]byte) error {
	panic(errUnmarshal)
}

// wrappingUnmarshaler decodes itself as an int through the decoder and
// wraps the error the decoder returns in errUnmarshal, so the error
// carries go-yaml's error inside the caller's own.
type wrappingUnmarshaler int

func (u *wrappingUnmarshaler) UnmarshalYAML(unmarshal func(any) error) error {
	var n int

	err := unmarshal(&n)
	if err != nil {
		return fmt.Errorf("%w: %w", errUnmarshal, err)
	}

	*u = wrappingUnmarshaler(n)

	return nil
}

// reparsingUnmarshaler decodes itself by parsing the bytes it gets again,
// so the go-yaml error it returns carries a token of that parse rather
// than one of the source.
type reparsingUnmarshaler struct {
	N int
}

func (u *reparsingUnmarshaler) UnmarshalYAML(data []byte) error {
	var raw struct{ N int }

	err := yaml.Unmarshal(data, &raw)
	if err != nil {
		return fmt.Errorf("custom context: %w", err)
	}

	u.N = raw.N

	return nil
}

// bareReparsingUnmarshaler decodes itself by parsing the bytes it gets
// again and returns the go-yaml error of that parse unwrapped. The parse
// starts at line 1, so the token of its error can share its type, value,
// and position with a token near the top of the source.
type bareReparsingUnmarshaler struct {
	Name []int
}

func (u *bareReparsingUnmarshaler) UnmarshalYAML(data []byte) error {
	var raw struct{ Name []int }

	err := yaml.Unmarshal(data, &raw)
	if err != nil {
		return err //nolint:wrapcheck // The test needs the go-yaml error as it is.
	}

	u.Name = raw.Name

	return nil
}

// cancelAwareUnmarshaler decodes itself by wrapping the error of the
// context it gets, so a canceled context fails the decode.
type cancelAwareUnmarshaler struct{}

func (*cancelAwareUnmarshaler) UnmarshalYAML(ctx context.Context, _ []byte) error {
	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("decode stopped: %w", err)
	}

	return nil
}

// deadlineUnmarshaler decodes itself by wrapping the error of a deadline
// of its own, which the context of the decode has not reached.
type deadlineUnmarshaler struct{}

func (*deadlineUnmarshaler) UnmarshalYAML([]byte) error {
	return fmt.Errorf("lookup stopped: %w", context.DeadlineExceeded)
}

// selfRejecting decodes as a struct and reports errUnmarshal when it
// validates itself.
type selfRejecting struct {
	Value int `yaml:"value"`
}

func (selfRejecting) Validate() error {
	return errUnmarshal
}

func TestErrDecode(t *testing.T) {
	t.Parallel()

	rejected := map[string]struct {
		input  string
		decode func(ctx context.Context, dd *niceyaml.Node) error
	}{
		"type mismatch": {
			input:  "value: abc",
			decode: decodeAs[struct{ Value int }](),
		},
		// The validator passes, and the decode after it fails.
		"type mismatch after a validator": {
			input:  "value: abc",
			decode: decodeAs[struct{ Value int }](niceyaml.WithValidator(passingValidator())),
		},
		"overflow": {
			input:  "value: 300",
			decode: decodeAs[struct{ Value int8 }](),
		},
		"unknown field": {
			input:  "other: 1",
			decode: decodeAs[struct{ Value int }](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)),
		},
		"mapping into scalar": {
			input: stringtest.JoinLF(
				"value:",
				"  a: 1",
			),
			decode: decodeAs[struct{ Value string }](),
		},
		"DecodeInto": {
			input:  "value: abc",
			decode: decodeIntoAs[struct{ Value int }](),
		},
		// The parser makes a null token for each value the document leaves
		// out, which the lexer never saw.
		"mapping value with only a tag": {
			input:  "a: null\nc: !!int\n",
			decode: decodeAtAs[struct{ X int }](paths.Current().Child("c")),
		},
		"sequence item with only a tag": {
			input: stringtest.LinesLF("items:", "  - !!int"),
			decode: func(ctx context.Context, dd *niceyaml.Node) error {
				items, err := dd.Nodes(paths.Current().Child("items").IndexAll())
				if err != nil {
					return err //nolint:wrapcheck // The test inspects the error as it is.
				}

				_, err = items[0].Decode[struct{ X int }](ctx)

				return err
			},
		},
		"tag over no value": {
			input:  "a: !!bool\n",
			decode: decodeAs[map[string]any](),
		},
		"decode inside a validator": {
			input: "value: abc\n",
			decode: func(ctx context.Context, dd *niceyaml.Node) error {
				return dd.Validate(ctx, niceyaml.ValidatorFunc(decodeAs[struct{ Value int }]()))
			},
		},
		"decode inside a validator of a decode": {
			input:  "value: abc\n",
			decode: decodeAs[any](niceyaml.WithValidator(niceyaml.ValidatorFunc(decodeAs[struct{ Value int }]()))),
		},
	}

	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			require.ErrorAs(t, err, new(*niceyaml.Error))
			require.ErrorAs(t, err, new(*niceyaml.SourceError), "the rejection is not bound to the source")

			_, ok := errors.AsType[yaml.Error](err)
			assert.True(t, ok, "errors.As no longer finds the go-yaml error")
			assert.NotContains(t, err.Error(), "\n", "the go-yaml excerpt leaked into the message")
		})
	}

	t.Run("rejection the decoder reports without a token", func(t *testing.T) {
		t.Parallel()

		// The decoder reports these with no token of the source, so the
		// decode binds them where the document causes them.
		refs := yamltest.References("base: &base {x: 1}\n")

		noAnchor := stringtest.LinesLF(
			"a:",
			"  <<: *nope",
			"  b: 1",
		)

		tcs := map[string]struct {
			input  string
			path   paths.Path
			source []niceyaml.SourceOption
			line   int
			msg    string
		}{
			"merge alias the references leave unbound": {
				input:  noAnchor,
				source: []niceyaml.SourceOption{refs},
				line:   1,
				msg:    "cannot find anchor by alias name nope",
			},
			"merge alias after one the references bind": {
				input: stringtest.LinesLF(
					"a:",
					"  <<: *base",
					"  b:",
					"    <<: *nope",
				),
				source: []niceyaml.SourceOption{refs},
				line:   3,
				msg:    "cannot find anchor by alias name nope",
			},
			"merge of the mapping that holds it": {
				input: stringtest.LinesLF(
					"a: &x",
					"  <<: *x",
					"  b: 1",
				),
				line: 1,
				msg:  "merge key loops back to anchor x",
			},
			"merge alias with no anchor": {
				input: noAnchor,
				line:  1,
				msg:   "cannot find anchor by alias name nope",
			},
			"merge alias before its anchor": {
				input: stringtest.LinesLF(
					"a:",
					"  <<: *y",
					"  b: 1",
					"c: &y",
					"  d: 1",
				),
				line: 1,
				msg:  "cannot find anchor by alias name y",
			},
			"merge alias in a list of sources": {
				input: "a: {<<: [{b: 1}, *nope]}\n",
				line:  0,
				msg:   "cannot find anchor by alias name nope",
			},
			"merge alias with no anchor in a scoped decode": {
				input: noAnchor,
				path:  paths.Current().Child("a"),
				line:  1,
				msg:   "cannot find anchor by alias name nope",
			},
			"merge alias in an anchor the node merges": {
				input: "b: &b {<<: *nope}\nc: {<<: *b}\n",
				path:  paths.Current().Child("c"),
				line:  0,
				msg:   "cannot find anchor by alias name nope",
			},
			"merge of an anchor that holds the node": {
				input: stringtest.LinesLF(
					"a: &x",
					"  m:",
					"    <<: *x",
				),
				path: paths.Current().Child("a", "m"),
				line: 2,
				msg:  "merge key loops back to anchor x",
			},
			"merge of an anchor that holds the node after one of the same name": {
				input: stringtest.LinesLF(
					"a: &x {k: 1}",
					"b: &x",
					"  j: 2",
					"  <<: *x",
				),
				path: paths.Current().Child("b"),
				line: 3,
				msg:  "merge key loops back to anchor x",
			},
			"depth limit": {
				input:  "a: " + strings.Repeat("[", 10005) + strings.Repeat("]", 10005) + "\n",
				source: []niceyaml.SourceOption{niceyaml.WithDepthLimit(niceyaml.NoLimit)},
				line:   0,
				msg:    "exceeded max depth",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, tc.source...)

				_, err := yamltest.AtOrSelf(t, dd, tc.path).Decode[any](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				assert.Contains(t, err.Error(), tc.msg)
				assert.NotContains(t, err.Error(), "\n", "the go-yaml excerpt leaked into the message")

				srcErr := yamltest.RequireSourceError(t, err)
				assert.Equal(t, tc.line, yamltest.RangeOf(t, srcErr).Start.Line)
				assert.Empty(t, yamltest.ProblemsOf(srcErr), "the rejection binds its own causes as children")
			})
		}
	})

	t.Run("rejection in a reference document", func(t *testing.T) {
		t.Parallel()

		// The decoder reports these at a token of the reference document,
		// so the decode binds them at the alias that reads it.
		type cfg struct {
			Item struct{ X int } `yaml:"item"`
		}

		ref := yamltest.References(stringtest.LinesLF("base: &base {x: notint}", "other: &other 1"))

		// Decodes the node under the key outer.
		scoped := decodeAtAs[cfg](paths.Current().Child("outer"))

		// A line of -1 means the rejection carries no location.
		tcs := map[string]struct {
			input  string
			decode func(ctx context.Context, dd *niceyaml.Node) error
			line   int
		}{
			"merge from a reference": {
				input: stringtest.LinesLF(
					"item:",
					"  <<: *base",
					"y: 1",
				),
				decode: decodeAs[cfg](),
				line:   1,
			},
			"alias to a reference": {
				input:  "a: 1\nitem: *base\n",
				decode: decodeAs[cfg](),
				line:   1,
			},
			"alias to a reference in a scoped decode": {
				input: stringtest.LinesLF(
					"a: 1",
					"outer:",
					"  item: *base",
				),
				decode: scoped,
				line:   2,
			},
			// The decode reads the reference through an anchor outside
			// the node, so it binds at the alias in that anchor.
			"alias to a reference through an anchor in a scoped decode": {
				input: stringtest.LinesLF(
					"m: &m {<<: *base}",
					"outer:",
					"  item: *m",
				),
				decode: scoped,
				line:   0,
			},
			// Only the anchor base holds the token of the rejection, so the
			// rejection binds at its alias.
			"aliases to two references": {
				input:  "a: *other\nitem: *base\n",
				decode: decodeAs[cfg](),
				line:   1,
			},
			// Both aliases read base, and the decoder rejects the value of
			// one of them. The rejection binds at the alias that it read
			// that value through.
			"two aliases to one reference": {
				input: "b: *base\na: *base\n",
				decode: decodeAs[struct {
					A struct{ X int } `yaml:"a"`
					B struct{ X any } `yaml:"b"`
				}](),
				line: 1,
			},
			"first of two aliases to one reference": {
				input: "b: *base\na: *base\n",
				decode: decodeAs[struct {
					A struct{ X any } `yaml:"a"`
					B struct{ X int } `yaml:"b"`
				}](),
				line: 0,
			},
			// The decoder reports a key of an inline map with no token,
			// which the decode cannot tell from a token of a reference
			// document, so it binds the rejection at the alias too.
			"key of an inline map beside an alias to a reference": {
				input: "a: *other\n",
				decode: decodeIntoAs[struct {
					M map[int]int `yaml:",inline"`
				}](),
				line: 0,
			},
			// No anchor holds that key, so the rejection carries no location
			// when the decode reads two aliases.
			"key of an inline map beside two aliases to references": {
				input: "a: *other\nb: *other\n",
				decode: decodeIntoAs[struct {
					M map[int]int `yaml:",inline"`
				}](),
				line: -1,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input, ref))
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				assert.Contains(t, err.Error(), "expected integer, got string")
				assert.NotContains(t, err.Error(), "[1:", "go-yaml's position leaked into the message")
				assert.NotContains(t, err.Error(), "base: &base", "go-yaml's excerpt leaked into the message")

				_, ok := errors.AsType[yaml.Error](err)
				assert.True(t, ok, "errors.As no longer finds the go-yaml error")

				srcErr := yamltest.RequireSourceError(t, err)

				rng, ok := srcErr.Range()
				if tc.line < 0 {
					assert.False(t, ok, "the rejection binds at an alias that may not have read it")

					return
				}

				require.True(t, ok, "the rejection carries no location")
				assert.Equal(t, tc.line, rng.Start.Line)
			})
		}
	})

	t.Run("missing anchor in a reference document", func(t *testing.T) {
		t.Parallel()

		// The merge key of the reference document reads an anchor that no
		// document defines. The decode binds the rejection at the alias of
		// the document that reads the reference.
		ref := yamltest.References("x: &b {<<: *nope}\n")

		tcs := map[string]struct {
			input  string
			decode func(ctx context.Context, dd *niceyaml.Node) error
			want   string
		}{
			"alias decoded into a map": {
				input:  "a: 1\nbase: *b\n",
				decode: decodeAs[map[string]any](),
				want:   "2:7: decoder rejected the value: cannot find anchor by alias name nope",
			},
			"alias decoded into a struct": {
				input: "a: 1\nbase: *b\n",
				decode: decodeAs[struct {
					Base struct{ C int } `yaml:"base"`
					A    int             `yaml:"a"`
				}](),
				want: "2:7: decoder rejected the value: cannot find anchor by alias name nope",
			},
			"alias in a flow mapping": {
				input:  "a: 1\nbase: {k: *b}\n",
				decode: decodeAs[map[string]any](),
				want:   "2:11: decoder rejected the value: cannot find anchor by alias name nope",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input, ref))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			})
		}
	})

	t.Run("merge loop in a reference document", func(t *testing.T) {
		t.Parallel()

		// The anchor of the reference document merges itself, alone or in a
		// sequence. The decode binds the rejection at the alias of the
		// document that reads the reference. The alias limit refuses such a
		// loop first, so the Source turns the limit off.
		refs := map[string]string{
			"alias":    "b: &b {<<: *b, y: 2}\n",
			"sequence": "b: &b {<<: [*b], y: 2}\n",
		}

		for name, ref := range refs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(
					t,
					"m: {<<: *b}\n",
					yamltest.References(ref),
					niceyaml.WithAliasLimit(false),
				)

				_, err := doc.Decode[map[string]any](t.Context())
				require.EqualError(t, err, "1:9: decoder rejected the value: merge key loops back to anchor b")
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			})
		}
	})

	t.Run("merge loop read through an alias", func(t *testing.T) {
		t.Parallel()

		// The anchor m merges itself, and an alias of the document reads m.
		// The rejection names the loop for each target, also with the anchor
		// in a reference document and with the alias limit off. The alias
		// limit refuses the loop of the reference document first, so that
		// case turns the limit off.
		docs := map[string]struct {
			doc  func(t *testing.T) *niceyaml.Node
			want string
		}{
			"reference document": {
				doc: func(t *testing.T) *niceyaml.Node {
					t.Helper()

					return yamltest.FirstDocument(t, "v: *m\n",
						yamltest.References("m: &m {<<: *m, a: 1}\n"), niceyaml.WithAliasLimit(false))
				},
				want: "1:4: decoder rejected the value: merge key loops back to anchor m",
			},
			"one document": {
				doc: func(t *testing.T) *niceyaml.Node {
					t.Helper()

					return yamltest.FirstDocument(t, "m: &m {<<: *m, a: 1}\nv: *m\n")
				},
				want: "1:12: decoder rejected the value: merge key loops back to anchor m",
			},
			"one document without the alias limit": {
				doc: func(t *testing.T) *niceyaml.Node {
					t.Helper()

					return yamltest.FirstDocument(t, "m: &m {<<: *m, a: 1}\nv: *m\n", niceyaml.WithAliasLimit(false))
				},
				want: "1:12: decoder rejected the value: merge key loops back to anchor m",
			},
		}

		targets := map[string]func(context.Context, *niceyaml.Node) error{
			"any":         decodeAs[any](),
			"map":         decodeAs[map[string]any](),
			"unmarshaler": decodeAs[map[string]rawText](),
		}

		for docName, tc := range docs {
			for targetName, decode := range targets {
				t.Run(docName+"/"+targetName, func(t *testing.T) {
					t.Parallel()

					err := decode(t.Context(), tc.doc(t))
					require.EqualError(t, err, tc.want)
					require.ErrorIs(t, err, niceyaml.ErrDecode)
				})
			}
		}
	})

	t.Run("unmarshaler error matches and keeps its chain", func(t *testing.T) {
		t.Parallel()

		type item struct {
			When rejectingUnmarshaler `yaml:"when"`
			X    int                  `yaml:"x"`
		}

		tcs := map[string]struct {
			input  string
			source []niceyaml.SourceOption
			decode func(ctx context.Context, dd *niceyaml.Node) error
			// Whether errors.As finds a go-yaml error in the chain, which
			// it does when the unmarshaler wraps one.
			goYAML bool
		}{
			"top-level value": {
				input:  "value: 1",
				decode: decodeAs[rejectingUnmarshaler](),
			},
			// The document's resolver binds no anchor for the alias, which
			// the reference document defines for the decoder.
			"merge the references resolve": {
				input: stringtest.LinesLF(
					"item:",
					"  <<: *base",
					"  when: x",
				),
				source: []niceyaml.SourceOption{yamltest.References("base: &base {x: 1}\n")},
				decode: decodeAs[map[string]item](),
			},
			"error that wraps the go-yaml error of a top-level value": {
				input:  "abc",
				decode: decodeAs[wrappingUnmarshaler](),
				goYAML: true,
			},
			"error that wraps the go-yaml error of a sequence element": {
				input:  "- 1\n- abc\n",
				decode: decodeAs[[]wrappingUnmarshaler](),
				goYAML: true,
			},
			"error that wraps the go-yaml error of a mapping value": {
				input:  "a: 1\nb: abc\n",
				decode: decodeAs[map[string]wrappingUnmarshaler](),
				goYAML: true,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input, tc.source...))
				require.ErrorIs(t, err, errUnmarshal)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				_, ok := errors.AsType[yaml.Error](err)
				assert.Equal(t, tc.goYAML, ok)
			})
		}
	})

	t.Run("wrapped parse error of an unmarshaler binds at the value", func(t *testing.T) {
		t.Parallel()

		// The unmarshaler wraps the error of its own parse, which the decode
		// keeps whole and binds at the value that decodes itself.
		input := stringtest.LinesLF(
			"a: 1",
			"b: x",
			"c: y",
			"z:",
			"  n: notanumber",
		)

		err := decodeAs[struct{ Z reparsingUnmarshaler }]()(t.Context(), yamltest.FirstDocument(t, input))
		require.EqualError(
			t,
			err,
			"4:1: $.z: custom context: cannot unmarshal string into Go struct field .N of type int",
		)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("bare parse error of an unmarshaler binds at the value", func(t *testing.T) {
		t.Parallel()

		// The item's own parse fails at "abc" on its line 1, where the
		// source holds the same token at the same position. The decode
		// binds the error at the item, not at that token, and keeps the
		// field that the error names.
		input := stringtest.LinesLF(
			"name: [abc]",
			"items:",
			"  - name: [abc]",
		)

		err := decodeAs[struct {
			Name  []string
			Items []bareReparsingUnmarshaler
		}]()(t.Context(), yamltest.FirstDocument(t, input))
		require.EqualError(t, err, "3:3: $.items[0]: cannot unmarshal string into Go struct field .Name of type int")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("error without a token of the source matches with no location", func(t *testing.T) {
		t.Parallel()

		type inner struct {
			A int `yaml:"a"`
		}

		tcs := map[string]struct {
			input  string
			decode func(ctx context.Context, dd *niceyaml.Node) error
			msg    string
		}{
			// The decoder reports each of the other cases with no token to
			// bind it to, and none comes from a value that decodes itself,
			// so the decode finds no value to bind it at. A go-yaml release
			// that gives one a token gives its case a location.
			"duplicated struct field name": {
				input: "a: 1\n",
				decode: decodeIntoAs[struct {
					A int `yaml:"a"`
					B int `yaml:"a"`
				}](),
				msg: "duplicated struct field name a",
			},
			"unexported inline embedded struct": {
				input: "a: 1\nm: 2\n",
				decode: decodeAs[struct {
					*inner `yaml:",inline"`

					M int `yaml:"m"`
				}](),
				msg: "cannot set embedded type as unexported field",
			},
			"inline field that cannot hold a mapping": {
				input: "a: 1\n",
				decode: decodeIntoAs[struct {
					N int `yaml:",inline"`
				}](),
				msg: "cannot unmarshal map[string]interface {} into Go struct field .N of type int",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
				require.ErrorContains(t, err, tc.msg)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				srcErr := yamltest.RequireSourceError(t, err)

				_, ok := srcErr.Range()
				assert.False(t, ok, "the error took a location")
			})
		}
	})

	// The decoder builds the mapping of an inline field itself, so the
	// mapping and its keys carry no token. The rejection of such a key
	// binds at the path on which the decoder read it.
	t.Run("key of an inline map binds at its path", func(t *testing.T) {
		t.Parallel()

		var v struct {
			M map[int]int `yaml:",inline"`
		}

		err := yamltest.FirstDocument(t, "a: 1\n").DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "1:1: $.a~: cannot unmarshal string into Go struct field .M of type int")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
	})

	t.Run("value of an inline map matches at its token", func(t *testing.T) {
		t.Parallel()

		// The mapping the decoder builds for an inline field holds the
		// values of the source, so a value keeps its token though its
		// key has none.
		dd := yamltest.FirstDocument(t, "a: 1\nb: x\n")

		var v struct {
			M map[string]int `yaml:",inline"`
		}

		err := dd.DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "2:4: $.b: expected integer, got string")
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.Equal(t, position.New(1, 3), yamltest.RangeOf(t, yamltest.RequireSourceError(t, err)).Start)
	})

	t.Run("error of another kind does not match", func(t *testing.T) {
		t.Parallel()

		tooLow := yamltest.ErrorAt("too low", "value")

		// Returns decode with a context that has ended.
		canceled := func(decode func(context.Context, *niceyaml.Node) error) func(context.Context, *niceyaml.Node) error {
			return func(ctx context.Context, dd *niceyaml.Node) error {
				ctx, cancel := context.WithCancel(ctx)
				cancel()

				return decode(ctx, dd)
			}
		}

		// The alias under b needs the anchor under a, which the decode
		// would otherwise skip and report as missing.
		anchored := stringtest.LinesLF(
			"a: &x 1",
			"b:",
			"  c: *x",
		)

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			is     error
			input  string
			// The path of the node that decodes, for a case that decodes
			// below the root.
			path paths.Path
			// The message of the error, for a case that checks it.
			want string
		}{
			"validator error": {
				input:  "value: 1\n",
				decode: decodeAs[struct{ Value int }](niceyaml.WithValidator(rejectingValidator(tooLow))),
				is:     tooLow,
				want:   "1:8: $.value: too low",
			},
			"self validator error": {
				input:  "value: 1\n",
				decode: decodeAs[selfRejecting](),
				is:     errUnmarshal,
			},
			"excessive aliasing": {
				input:  yamltest.AliasLevels(10),
				decode: decodeAs[any](),
				is:     niceyaml.ErrExcessiveAliasing,
			},
			"decode target": {
				input: "value: 1",
				decode: func(ctx context.Context, dd *niceyaml.Node) error {
					return dd.DecodeInto(ctx, nil)
				},
				is: niceyaml.ErrDecodeTarget,
			},
			"canceled context": {
				input:  "value: 1",
				decode: canceled(decodeAs[cancelAwareUnmarshaler]()),
				is:     context.Canceled,
			},
			"canceled context of a decode that reads an anchor": {
				input:  anchored,
				decode: canceled(decodeAs[map[string]any]()),
				is:     context.Canceled,
			},
			"canceled context of a scoped decode that reads an anchor": {
				input:  anchored,
				path:   paths.Current().Child("b"),
				decode: canceled(decodeAs[map[string]any]()),
				is:     context.Canceled,
			},
			// The context of the decode has not ended, and the value reports
			// the error of a deadline of its own.
			"context error of a value the decode locates": {
				input:  "value: 1\n",
				decode: decodeAs[struct{ Value deadlineUnmarshaler }](),
				is:     context.DeadlineExceeded,
				want:   "lookup stopped: context deadline exceeded",
			},
			"context error of the node the decode reads": {
				input:  "value: 1\n",
				decode: decodeAs[deadlineUnmarshaler](),
				is:     context.DeadlineExceeded,
				want:   "lookup stopped: context deadline exceeded",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.path))
				require.ErrorIs(t, err, tc.is)
				require.NotErrorIs(t, err, niceyaml.ErrDecode)

				if tc.want != "" {
					require.EqualError(t, err, tc.want)
				}
			})
		}
	})

	t.Run("parse error does not match", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.UnparsedDocument(t, "a: [\n")

		_, err := doc.Source().File()
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.NotErrorIs(t, err, niceyaml.ErrDecode)

		_, err = doc.Decode[any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.NotErrorIs(t, err, niceyaml.ErrDecode)
	})
}

func TestDocument_Decode_ExcessiveAliasing(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		path  paths.Path
		opts  []niceyaml.SourceOption
	}{
		"nested merge keys": {
			input: yamltest.MergeLevels(7),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"node with an alias in a document past the limit": {
			input: yamltest.MergeLevels(7),
			path:  paths.Current().Child("m7"),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"node without an alias in a document past the limit": {
			input: yamltest.MergeLevels(7),
			path:  paths.Current().Child("m0"),
		},
		"alias of an anchor without an alias in a document past the limit": {
			// The decode reads the content of the anchor, which repeats
			// nothing.
			input: yamltest.AliasLevels(7) + "s: &s {p: 1}\nt: *s\n",
			path:  paths.Current().Child("t"),
		},
		"alias of an anchor with an alias in a document past the limit": {
			input: yamltest.AliasLevels(7) + "s: &s {p: *l0}\nt: *s\n",
			path:  paths.Current().Child("t"),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"tagged alias of an anchor without an alias in a document past the limit": {
			// The decode reads the tag, which holds the alias.
			input: yamltest.AliasLevels(7) + "s: &s {p: 1}\nt: !t *s\n",
			path:  paths.Current().Child("t"),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"alias to a reference in a document past the limit": {
			// The decode reads the alias, because its anchor lies in the
			// reference document.
			input: yamltest.AliasLevels(7) + "t: *s\n",
			path:  paths.Current().Child("t"),
			opts:  []niceyaml.SourceOption{yamltest.References("s: &s {p: 1}\n")},
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"alias inside its own anchor in a document past the limit": {
			// The decode reads the alias, which reads null.
			input: yamltest.AliasLevels(7) + "s: &s {p: *s}\n",
			path:  paths.Current().Child("s").Child("p"),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"nested lists": {
			input: yamltest.AliasLevels(7),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"nested lists with the limit off": {
			// The decoder shares each list between its aliases, so it
			// decodes the document quickly.
			input: yamltest.AliasLevels(7),
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
		"node of nested lists with the limit off": {
			input: yamltest.AliasLevels(7),
			path:  paths.Current().Child("a").Index(7),
			opts:  []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
		"nested lists with the limit on again": {
			// The last option wins, as it does for every source option.
			input: yamltest.AliasLevels(7),
			opts: []niceyaml.SourceOption{
				niceyaml.WithAliasLimit(false),
				niceyaml.WithAliasLimit(true),
			},
			err: niceyaml.ErrExcessiveAliasing,
		},
		"a few aliases": {
			input: stringtest.LinesLF(
				"base: &b {a: 1, b: 2}",
				"x:",
				"  <<: *b",
				"y: [*b, *b]",
			),
		},
		"a small mapping aliased in each item of a long list": {
			// Each alias counts as a node of the document, so the 150
			// aliases stay a small enough share of what a decode reads.
			input: stringtest.LinesLF(
				"base: &b {os: linux, arch: amd64, go: stable, cgo: false}",
				"matrix:",
			) + strings.Repeat("  - *b\n", 150),
		},
		"a mapping of 200 keys aliased under 150 keys": {input: yamltest.AliasedMapping(200, 150)},
		"a mapping of 1000 keys aliased under 300 keys": {
			input: yamltest.AliasedMapping(1000, 300),
			err:   niceyaml.ErrExcessiveAliasing,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.opts...), tc.path)

			var got any

			err := doc.DecodeInto(t.Context(), &got)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.NotErrorIs(t, err, niceyaml.ErrDecode)
				assert.True(t, niceyaml.IsInvalid(err))
				assert.Nil(t, got)

				return
			}

			require.NoError(t, err)
			assert.NotEmpty(t, got)
		})
	}

	t.Run("before the validators", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, yamltest.AliasLevels(7))

		var ran atomic.Bool

		v := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			ran.Store(true)

			return errors.New("bad document")
		})

		_, err := doc.Decode[any](t.Context(), niceyaml.WithValidator(v))
		require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
		assert.False(t, ran.Load())
	})

	t.Run("text after the validators", func(t *testing.T) {
		t.Parallel()

		// The aliases repeat a long scalar. They make up too much of the
		// text that a decode writes out but not of the value that it reads.
		// The text stays within the document byte limit.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"s: &s "+strings.Repeat("y", 100),
			"t: &t "+yamltest.FlowSequence("*s", 20),
			"u: "+yamltest.FlowSequence("*t", 20),
		))

		require.NoError(t, doc.CheckAliasLimit())

		_, err := doc.Decode[any](t.Context())
		require.NoError(t, err)

		var ran atomic.Bool

		v := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			ran.Store(true)

			return nil
		})

		type target struct {
			Addr netip.Addr `yaml:"addr"`
		}

		_, err = doc.Decode[target](t.Context(), niceyaml.WithValidator(v))
		require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
		require.NotErrorIs(t, err, niceyaml.ErrLimit)
		assert.True(t, ran.Load())
	})
}

// aliasText is a value that decodes itself from the text of its node.
type aliasText string

func (a *aliasText) UnmarshalText(text []byte) error {
	*a = aliasText(text)

	return nil
}

// forwardText decodes its node into a list of [aliasText] through the
// function go-yaml hands its UnmarshalYAML, and holds the length of the
// list. Its type reaches no text type, so only its method leads the
// decoder to one.
type forwardText int

func (f *forwardText) UnmarshalYAML(unmarshal func(any) error) error {
	var items []aliasText

	err := unmarshal(&items)
	*f = forwardText(len(items))

	return err
}

// forwardTextContext is [forwardText] with an UnmarshalYAML that takes a
// context.
type forwardTextContext int

func (f *forwardTextContext) UnmarshalYAML(_ context.Context, unmarshal func(any) error) error {
	var items []aliasText

	err := unmarshal(&items)
	*f = forwardTextContext(len(items))

	return err
}

// nodeDecoded decodes itself from the node go-yaml hands its
// UnmarshalYAML. Go-yaml calls that method ahead of its UnmarshalText
// and decodes nothing into its text field.
type nodeDecoded struct {
	Addr netip.Addr
}

func (*nodeDecoded) UnmarshalYAML(ast.Node) error { return nil }

func (*nodeDecoded) UnmarshalText([]byte) error {
	return errors.New("unexpected UnmarshalText call")
}

// aliasPlain has no method of its own, so it reads text only when a
// function from niceyaml.CustomUnmarshaler decodes it.
type aliasPlain string

// aliasJSON has an UnmarshalJSON method, so it reads text only under
// niceyaml.JSONUnmarshalers.
type aliasJSON string

func (a *aliasJSON) UnmarshalJSON(data []byte) error {
	*a = aliasJSON(data)

	return nil
}

func TestDocument_Decode_ExcessiveTextAliasing(t *testing.T) {
	t.Parallel()

	// To decode a type that reads text, the decoder writes the node out
	// with a copy of the long scalar at each alias. A plain string shares
	// the scalar between the aliases, so it decodes.
	manyAliases := stringtest.LinesLF(
		"a: &a "+strings.Repeat("x", 2000),
		"kind: "+yamltest.FlowSequence("*a", 500),
	)
	kind := paths.Current().Child("kind")

	plainText := niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler(func(_ context.Context, a *aliasPlain, decode func(any) error) error {
			return decode((*string)(a))
		}),
	)

	tcs := map[string]struct {
		err    error
		target func() any
		// The document, or none for manyAliases.
		input  string
		path   paths.Path
		opts   []niceyaml.SourceOption
		decode []niceyaml.DecodeOption
	}{
		"custom unmarshaler elements": {
			path:   kind,
			target: func() any { return new([]aliasPlain) },
			decode: []niceyaml.DecodeOption{plainText},
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"elements no custom unmarshaler decodes": {
			path:   kind,
			target: func() any { return new([]aliasPlain) },
		},
		"custom unmarshaler of a type the target does not reach": {
			path:   kind,
			target: func() any { return new([]string) },
			decode: []niceyaml.DecodeOption{plainText},
		},
		"json unmarshaler elements under their option": {
			path:   kind,
			target: func() any { return new([]aliasJSON) },
			decode: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))},
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"json unmarshaler elements without their option": {
			path:   kind,
			target: func() any { return new([]aliasJSON) },
		},
		"text unmarshaler elements": {
			path:   kind,
			target: func() any { return new([]aliasText) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"bytes unmarshaler": {
			path:   kind,
			target: func() any { return new(rawText) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"pointer to a bytes unmarshaler": {
			path:   kind,
			target: func() any { return new(*rawText) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"struct field text unmarshaler": {
			target: func() any {
				return new(struct {
					Kind aliasText `yaml:"kind"`
				})
			},
			err: niceyaml.ErrExcessiveAliasing,
		},
		"struct field of a standard library text type": {
			target: func() any {
				return new(struct {
					Kind netip.Prefix `yaml:"kind"`
				})
			},
			err: niceyaml.ErrExcessiveAliasing,
		},
		"map value bytes unmarshaler": {
			target: func() any { return new(map[string]rawText) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"unmarshaler that decodes into text unmarshalers": {
			path:   kind,
			target: func() any { return new(forwardText) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"unmarshaler with a context that decodes into text unmarshalers": {
			path:   kind,
			target: func() any { return new(forwardTextContext) },
			err:    niceyaml.ErrExcessiveAliasing,
		},
		"struct field unmarshaler that decodes into text unmarshalers": {
			target: func() any {
				return new(struct {
					Kind forwardText `yaml:"kind"`
				})
			},
			err: niceyaml.ErrExcessiveAliasing,
		},
		"node unmarshaler": {
			path:   kind,
			target: func() any { return new(nodeDecoded) },
		},
		"struct field node unmarshaler": {
			target: func() any {
				return new(struct {
					Kind nodeDecoded `yaml:"kind"`
				})
			},
		},
		"string elements": {
			path:   kind,
			target: func() any { return new([]string) },
		},
		"struct with a time field": {
			target: func() any {
				return new(struct {
					At   time.Time `yaml:"at"`
					Kind []string  `yaml:"kind"`
				})
			},
		},
		"struct with text fields the decoder skips": {
			target: func() any {
				return new(struct {
					hidden netip.Prefix
					Addr   netip.Prefix `yaml:"-"`
					Prefix netip.Prefix `json:"-"`
					Kind   []string     `yaml:"kind"`
				})
			},
		},
		"text unmarshaler of an alias of an anchor without an alias": {
			// The decode reads the content of the anchor, which repeats
			// nothing.
			input:  manyAliases + "s: &s hello\nt: *s\n",
			path:   paths.Current().Child("t"),
			target: func() any { return new(aliasText) },
		},
		"a few aliases": {
			input:  "a: &a hello\nkind: [*a, *a, *a]\n",
			path:   kind,
			target: func() any { return new([]aliasText) },
		},
		"text unmarshaler elements with the limit off": {
			path:   kind,
			target: func() any { return new([]aliasText) },
			opts:   []niceyaml.SourceOption{niceyaml.WithAliasLimit(false)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, cmp.Or(tc.input, manyAliases), tc.opts...)
			doc = yamltest.AtOrSelf(t, doc, tc.path)

			err := doc.DecodeInto(t.Context(), tc.target(), tc.decode...)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.NotErrorIs(t, err, niceyaml.ErrDecode)
				assert.True(t, niceyaml.IsInvalid(err))

				return
			}

			require.NoError(t, err)
		})
	}
}

// aliasList reads text only through a function from
// niceyaml.CustomUnmarshaler, which the decoder hands the whole list.
type aliasList []string

// aliasValue reads text only through a function from
// niceyaml.CustomUnmarshaler, which decodes its node into an any value.
type aliasValue struct {
	value any
}

func TestDocument_Decode_AliasExpansion(t *testing.T) {
	t.Parallel()

	// To decode a type that reads text, the decoder writes l out with the
	// 100 bytes of the anchor a at each of its 20 aliases.
	repeated := yamltest.AliasedScalar(100, 20)

	// The aliases repeat 300 spaces each as the document spells them,
	// which the decoder copies into the text of l.
	spaced := stringtest.LinesLF("a: &a [x,"+strings.Repeat(" ", 300)+"x]", "l: [*a, *a, *a, *a]")

	// The aliases repeat ten levels of sequences, which block style
	// indents more deeply at each level.
	deep := stringtest.LinesLF(
		"a: &a "+strings.Repeat("[", 9)+yamltest.FlowSequence("x", 10)+strings.Repeat("]", 9),
		"l:",
	) + strings.Repeat("  - *a\n", 20)

	// The aliases repeat a block scalar of 60 backslashes. Inside a flow
	// sequence, the decoder writes each one as a double-quoted string of
	// 124 bytes, twice as long as the text of the document.
	escaped := stringtest.LinesLF(
		"m: &m |",
		"  "+strings.Repeat(`\`, 60),
		"v: "+yamltest.FlowSequence("*m", 8),
	)

	// The aliases are keys of the same block scalar. The decoder writes
	// each one as a double-quoted string, as it does inside a flow
	// sequence.
	escapedKeys := stringtest.LinesLF(
		"m: &m |",
		"  "+strings.Repeat(`\`, 60),
		"v:",
	) + strings.Repeat("  - *m : 1\n", 8)

	customList := niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler(func(_ context.Context, l *aliasList, decode func(any) error) error {
			return decode((*[]string)(l))
		}),
	)
	customValue := niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler(func(_ context.Context, v *aliasValue, decode func(any) error) error {
			return decode(&v.value)
		}),
	)

	type listed struct {
		L aliasList `yaml:"l"`
	}

	tcs := map[string]struct {
		target func() any
		input  string
		err    string
		path   paths.Path
		opts   []niceyaml.SourceOption
		decode []niceyaml.DecodeOption
	}{
		"custom unmarshaler of the aliased list": {
			// The tenth alias brings the text the aliases repeat to 1050
			// bytes.
			input:  repeated,
			target: func() any { return new(listed) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			decode: []niceyaml.DecodeOption{customList},
			err:    "doc.yaml:12:5: aliases repeat more than 1 KiB of text",
		},
		"custom unmarshaler of a list of spaced aliases": {
			// The fourth alias brings the spaces past 1 KiB.
			input:  spaced,
			target: func() any { return new(map[string]aliasValue) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			decode: []niceyaml.DecodeOption{customValue},
			err:    "doc.yaml:2:17: aliases repeat more than 1 KiB of text",
		},
		"custom unmarshaler of a list of deep aliases": {
			// The fourth alias brings the indentation of block style past
			// 1 KiB.
			input:  deep,
			target: func() any { return new(map[string]aliasValue) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			decode: []niceyaml.DecodeOption{customValue},
			err:    "doc.yaml:6:5: aliases repeat more than 1 KiB of text",
		},
		"custom unmarshaler of the aliased list within a raised document byte limit": {
			input:  repeated,
			target: func() any { return new(listed) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(4096)},
			decode: []niceyaml.DecodeOption{customList},
		},
		"custom unmarshaler of the aliased list with the alias limit off": {
			input:  repeated,
			target: func() any { return new(listed) },
			opts: []niceyaml.SourceOption{
				niceyaml.WithDocumentByteLimit(1024),
				niceyaml.WithAliasLimit(false),
			},
			decode: []niceyaml.DecodeOption{customList},
		},
		"aliased list without its custom unmarshaler": {
			// A decode into a value does not write any text, so the byte
			// limit does not bound the aliases.
			input:  repeated,
			target: func() any { return new(listed) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"text unmarshaler of escaped strings in a flow sequence": {
			// The fifth alias brings the quoted strings past 600 bytes.
			input:  escaped,
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(600)},
			err:    "doc.yaml:3:21: aliases repeat more than 600 bytes of text",
		},
		"text unmarshaler of escaped strings in a flow sequence within the document byte limit": {
			input:  escaped,
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"text unmarshaler of escaped strings in a block sequence": {
			// Outside a flow collection, the decoder copies the block
			// scalar, so the eight aliases write 543 bytes.
			input: stringtest.LinesLF(
				"m: &m |",
				"  "+strings.Repeat(`\`, 60),
				"v:",
			) + strings.Repeat("  - *m\n", 8),
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(700)},
		},
		"text unmarshaler of escaped strings in a flow sequence in a block sequence": {
			// Each *n writes the *m inside it as a double-quoted string, so
			// the eighth *n brings the text past 1100 bytes.
			input: stringtest.LinesLF(
				"m: &m |",
				"  "+strings.Repeat(`\`, 60),
				"n: &n [*m]",
				"v:",
			) + strings.Repeat("  - *n\n", 8),
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1100)},
			err:    "doc.yaml:12:5: aliases repeat more than 1100 bytes of text",
		},
		"text unmarshaler of escaped strings in keys": {
			// An alias that is a key writes its anchor in flow style, as
			// inside a flow collection, so the fifth key brings the quoted
			// strings past 600 bytes.
			input:  escapedKeys,
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(600)},
			err:    "doc.yaml:8:5: aliases repeat more than 600 bytes of text",
		},
		"text unmarshaler of escaped strings in keys within the document byte limit": {
			input:  escapedKeys,
			target: func() any { return new(map[string]rawString) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
		},
		"text unmarshaler elements": {
			input: repeated,
			target: func() any {
				return new(struct {
					L []aliasText `yaml:"l"`
				})
			},
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			err:  "doc.yaml:12:5: aliases repeat more than 1 KiB of text",
		},
		"text field that no alias reaches": {
			// The bound covers every alias of the document whenever the
			// target reads text anywhere, so the aliases that a plain
			// string reads count too.
			input: repeated + "t: x\n",
			target: func() any {
				return new(struct {
					T aliasText `yaml:"t"`
					L []string  `yaml:"l"`
				})
			},
			opts: []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			err:  "doc.yaml:12:5: aliases repeat more than 1 KiB of text",
		},
		"node with an alias beside the aliases past the document byte limit": {
			// The count covers the whole document, so the error binds at
			// the alias in l that takes the text past the document byte limit.
			input:  repeated + "m: [*a]\n",
			path:   paths.Current().Child("m"),
			target: func() any { return new([]aliasText) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			err:    "doc.yaml:12:5: aliases repeat more than 1 KiB of text",
		},
		"custom unmarshaler of an alias chain": {
			// The alias *c98 nests c99 more than 100 levels deep.
			input:  yamltest.AliasChain(150),
			target: func() any { return new(map[string]aliasValue) },
			decode: []niceyaml.DecodeOption{customValue},
			err:    "doc.yaml:100:12: aliases nest the document more than 100 levels",
		},
		"custom unmarshaler of an alias chain with the depth limit off": {
			input:  yamltest.AliasChain(150),
			target: func() any { return new(map[string]aliasValue) },
			opts:   []niceyaml.SourceOption{niceyaml.WithDepthLimit(niceyaml.NoLimit)},
			decode: []niceyaml.DecodeOption{customValue},
		},
		"alias chain without a custom unmarshaler": {
			input:  yamltest.AliasChain(150),
			target: func() any { return new(map[string]any) },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]niceyaml.SourceOption{niceyaml.WithName("doc.yaml")}, tc.opts...)
			doc := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, opts...), tc.path)

			err := doc.DecodeInto(t.Context(), tc.target(), tc.decode...)
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrLimit)
			require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
			require.NotErrorIs(t, err, niceyaml.ErrDecode)
			assert.True(t, niceyaml.IsInvalid(err))
		})
	}
}

// strictInner is a struct with two fields, for the decodes that reject
// unknown fields.
type strictInner struct {
	A int `yaml:"a"`
	B int `yaml:"b"`
}

// strictRefHolder holds a field with the alias option that is not
// inline, so the field reads its own key.
type strictRefHolder struct {
	Ref *strictInner `yaml:"ref,alias"`
}

// StrictDeep is an inline field of [StrictNested]. The decoder sets an
// embedded field only when its type is exported.
type StrictDeep struct {
	D int `yaml:"d"`
}

// StrictNested is an inline struct that holds another inline struct.
type StrictNested struct {
	C          int `yaml:"c"`
	StrictDeep `yaml:",inline"`
}

// strictSelf decodes itself through a second type with the same fields,
// so the decoder checks those fields, at the struct and below it.
type strictSelf struct {
	N []strictInner `yaml:"n"`
	X int           `yaml:"x"`
}

func (s *strictSelf) UnmarshalYAML(unmarshal func(any) error) error {
	type plain strictSelf

	return unmarshal((*plain)(s))
}

// strictText decodes itself from the text of its node with a decoder of
// its own, which skips unknown fields, so the decoder of the decode
// checks none of its fields.
type strictText struct {
	N strictInner `yaml:"n"`
	X int         `yaml:"x"`
}

func (s *strictText) UnmarshalYAML(data []byte) error {
	type plain strictText

	return yaml.Unmarshal(data, (*plain)(s)) //nolint:wrapcheck // The decode reports the error as it is.
}

// strictOption has the fields of [strictText] and no method. A function
// from niceyaml.CustomUnmarshaler decodes it and accepts every key.
type strictOption struct {
	N strictInner `yaml:"n"`
	X int         `yaml:"x"`
}

// strictRegistered has the fields of [strictOption]. A function from
// yaml.RegisterCustomUnmarshaler accepts every key of it, and a decode of
// niceyaml does not call that function.
type strictRegistered strictOption

// strictJSON has the fields of [strictOption] and an UnmarshalJSON
// method that accepts every key, which the decoder calls only under
// niceyaml.JSONUnmarshalers.
type strictJSON strictOption

func (*strictJSON) UnmarshalJSON([]byte) error { return nil }

// strictLoose holds every key of the mapping in an inline map.
type strictLoose struct {
	Extra map[string]any `yaml:",inline"`
	In    strictInner    `yaml:"in"`
	Port  int            `yaml:"port"`
}

// StrictLooseNested holds an inline map, which [strictLooseDeep] holds
// inline in turn.
type StrictLooseNested struct {
	Extra map[string]any `yaml:",inline"`
}

// strictLooseDeep holds an inline map through a struct it holds inline.
type strictLooseDeep struct {
	StrictLooseNested `yaml:",inline"`

	Port int `yaml:"port"`
}

// strictLooseSelf decodes itself through a second type with the same
// fields as [strictLoose].
type strictLooseSelf strictLoose

func (s *strictLooseSelf) UnmarshalYAML(unmarshal func(any) error) error {
	type plain strictLooseSelf

	return unmarshal((*plain)(s))
}

// strictLooseOuter decodes itself through a second type with a field of
// [strictLoose].
type strictLooseOuter struct {
	Loose strictLoose `yaml:"loose"`
}

func (s *strictLooseOuter) UnmarshalYAML(unmarshal func(any) error) error {
	type plain strictLooseOuter

	return unmarshal((*plain)(s))
}

// strictLooseWrap decodes itself through a local type that holds a map
// inline.
type strictLooseWrap struct {
	Port int `yaml:"-"`
}

func (s *strictLooseWrap) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Extra map[string]any `yaml:",inline"`
		Port  int            `yaml:"port"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s.Port = raw.Port

	return nil
}

// strictInners decodes itself through a slice of [strictInner].
type strictInners []strictInner

func (s *strictInners) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal((*[]strictInner)(s))
}

// strictInnersBox holds a [strictInners].
type strictInnersBox struct {
	Items strictInners `yaml:"items"`
}

// strictMaybeLoose holds a [strictLoose] that a document can leave out.
type strictMaybeLoose struct {
	Loose *strictLoose `yaml:"loose"`
	Items strictInners `yaml:"items"`
	Base  strictInner  `yaml:"base"`
}

// strictLooseCount counts the calls of its unmarshaler, which changes the
// value before it decodes through a local type that holds a map inline.
type strictLooseCount struct {
	Calls int `yaml:"-"`
	Port  int `yaml:"-"`
}

func (s *strictLooseCount) UnmarshalYAML(unmarshal func(any) error) error {
	s.Calls++

	var raw struct {
		Extra map[string]any `yaml:",inline"`
		Port  int            `yaml:"port"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s.Port = raw.Port

	return nil
}

// strictLooseStrict holds an inline map, but its unmarshaler decodes
// through a local type without one, so it rejects each key that no field
// of the local type reads.
type strictLooseStrict struct {
	Extra map[string]any `yaml:",inline"`
	Port  int            `yaml:"port"`
}

func (s *strictLooseStrict) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Port int `yaml:"port"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s.Port = raw.Port

	return nil
}

// StrictAliasMap holds a map inline that reads the anchor a `<<` key
// names, so the map does not take the keys of the mapping.
type StrictAliasMap struct {
	Base map[string]any `yaml:",inline,alias"`
	X    int            `yaml:"x"`
}

// strictAliasMapOuter holds [StrictAliasMap] inline. The check of the
// decoder for unknown fields reads its map as a struct.
type strictAliasMapOuter struct {
	StrictAliasMap `yaml:",inline"`

	Y int `yaml:"y"`
}

// strictAliasMapSelf decodes itself through a second type with the same
// fields as [strictAliasMapOuter].
type strictAliasMapSelf strictAliasMapOuter

// strictAliasStruct holds inline a struct with an inline map, through a
// field that reads the anchor a `<<` key names. That map does not take the
// keys of the mapping.
type strictAliasStruct struct {
	Base StrictLooseNested `yaml:",inline,alias"`
	X    int               `yaml:"x"`
}

func (s *strictAliasMapSelf) UnmarshalYAML(unmarshal func(any) error) error {
	type plain strictAliasMapSelf

	return unmarshal((*plain)(s))
}

// strictLooseLoose decodes itself through a local type that holds a map
// inline and reads in as a map, so it takes every key below in.
type strictLooseLoose struct {
	In strictInner `yaml:"in"`
}

func (s *strictLooseLoose) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Extra map[string]any `yaml:",inline"`
		In    map[string]int `yaml:"in"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s.In.A = raw.In["a"]

	return nil
}

// strictLooseWarned holds a [problemWarner] beside a struct that holds a
// map inline.
type strictLooseWarned struct {
	Self  problemWarner `yaml:"self"`
	Loose strictLoose   `yaml:"loose"`
}

// strictLooseValid holds a map inline and validates its port.
type strictLooseValid struct {
	Extra map[string]any `yaml:",inline"`
	In    strictInner    `yaml:"in"`
	Port  int            `yaml:"port"`
}

func (s strictLooseValid) Validate() error {
	if s.Port < 0 {
		return errors.New("port is negative")
	}

	return nil
}

// StrictBase is the type of an anchor that [strictAliased] reads through
// its inline field.
type StrictBase struct {
	A int `yaml:"a"`
}

// strictAliased holds an inline field that reads the anchor a `<<` key
// names. With the omitempty option beside it, the decoder leaves out the
// entries the `<<` keys bring in.
type strictAliased struct {
	*StrictBase `yaml:",omitempty,inline,alias"`

	In strictInner `yaml:"in"`
	B  int         `yaml:"b"`
}

// strictNestedWarn decodes itself with a decode of its text as a source of
// its own under [niceyaml.UnknownFieldsWarn], and returns the error of that
// decode.
type strictNestedWarn struct{}

func (*strictNestedWarn) UnmarshalYAML(ctx context.Context, data []byte) error {
	source := niceyaml.NewSourceFromString(string(data), niceyaml.WithName("inner.yaml"))

	_, err := source.Decode[strictInner](ctx, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn))

	return err
}

// decodeAs returns a decode of a node as a T with opts that returns the
// error alone, for a table of decodes as different types.
func decodeAs[T any](opts ...niceyaml.DecodeOption) func(context.Context, *niceyaml.Node) error {
	return func(ctx context.Context, n *niceyaml.Node) error {
		_, err := n.Decode[T](ctx, opts...)

		return err
	}
}

// decodeIntoAs returns a decode of a node into a new T with opts,
// through [niceyaml.Node.DecodeInto]. The decode returns the error
// alone, as one of [decodeAs] does.
func decodeIntoAs[T any](opts ...niceyaml.DecodeOption) func(context.Context, *niceyaml.Node) error {
	return func(ctx context.Context, n *niceyaml.Node) error {
		var v T

		return n.DecodeInto(ctx, &v, opts...)
	}
}

// decodeAtAs returns a decode of the node that path selects as a T with
// opts, through [niceyaml.Node.DecodeAt]. The decode returns the error
// alone, as one of [decodeAs] does.
func decodeAtAs[T any](path paths.Path, opts ...niceyaml.DecodeOption) func(context.Context, *niceyaml.Node) error {
	return func(ctx context.Context, n *niceyaml.Node) error {
		_, err := n.DecodeAt[T](ctx, path, opts...)

		return err
	}
}

// rejectionRows returns the text of each problem [niceyaml.ErrorTree]
// lists for err, one per line, with the position and the path in front
// of each message.
func rejectionRows(err error) string {
	var rows []string

	for node := range niceyaml.NewErrorTree(err).Problems() {
		rows = append(rows, node.Label())
	}

	return strings.Join(rows, "\n")
}

func TestDocument_Decode_UnknownFields(t *testing.T) {
	t.Parallel()

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	yaml.RegisterCustomUnmarshaler(func(*strictRegistered, []byte) error { return nil })

	// The mapping of s holds a key no field reads, and so do the mapping
	// below it and the root.
	nestedUnknown := stringtest.LinesLF(
		"s:",
		"  x: 1",
		"  zzz: 2",
		"  n:",
		"    a: 1",
		"    www: 2",
		"qqq: 1",
	)

	tcs := map[string]struct {
		decode     func(context.Context, *niceyaml.Node) error
		input      string
		scope      paths.Path
		want       string
		sourceOpts []niceyaml.SourceOption
	}{
		// The decoder reports each of the three, in the order of the
		// source.
		"several in one mapping": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				"baz: 3",
				"name: x",
				"foo: 1",
				"bar: 2",
			),
			want: stringtest.JoinLF(
				`1:1: $.baz~: unknown field "baz"`,
				`3:1: $.foo~: unknown field "foo"`,
				`4:1: $.bar~: unknown field "bar"`,
			),
		},
		"several levels": {
			decode: decodeAs[struct {
				Name    string        `yaml:"name"`
				One     strictInner   `yaml:"one"`
				Servers []strictInner `yaml:"servers"`
			}](strict),
			input: stringtest.LinesLF(
				"top: 1",
				"one:",
				"  a: 1",
				"  x: 2",
				"servers:",
				"  - b: 1",
				"    y: 2",
				"  - z: 3",
				"name: n",
			),
			want: stringtest.JoinLF(
				`1:1: $.top~: unknown field "top"`,
				`4:3: $.one.x~: unknown field "x"`,
				`7:5: $.servers[0].y~: unknown field "y"`,
				`8:5: $.servers[1].z~: unknown field "z"`,
			),
		},
		// The fields of an inline struct are fields of the struct that
		// holds it, however deep the inline structs nest.
		"inline fields": {
			decode: decodeAs[struct {
				In           *strictInner `yaml:",inline"`
				Name         string       `yaml:"name"`
				StrictNested `yaml:",inline"`
			}](strict),
			input: stringtest.LinesLF(
				"name: x",
				"c: 1",
				"d: 2",
				"a: 3",
				"zzz: 4",
				"yyy: 5",
			),
			want: stringtest.JoinLF(
				`5:1: $.zzz~: unknown field "zzz"`,
				`6:1: $.yyy~: unknown field "yyy"`,
			),
		},
		// A field with the alias option that is not inline reads its own
		// key, also inside a struct that another struct holds inline.
		"alias field of an inline struct": {
			decode: decodeAs[struct {
				In   strictRefHolder `yaml:",inline"`
				Name string          `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				"ref: {a: 1}",
				"name: x",
				"zzz: 1",
			),
			want: `3:1: $.zzz~: unknown field "zzz"`,
		},
		// A field reads the key of its yaml tag, its json tag, or its
		// lowercased name, and no other spelling. A field the decoder
		// skips reads no key.
		"field names": {
			decode: decodeAs[struct {
				Tagged   string `json:"nm"`
				Upper    string
				Dashed   string `yaml:"-"`
				hidden   string
				Embedded strictInner
			}](strict),
			input: stringtest.LinesLF(
				"nm: a",
				"upper: b",
				"Upper: c",
				"tagged: d",
				"dashed: e",
				"hidden: f",
				"embedded: {a: 1}",
				"Embedded: {a: 1}",
			),
			want: stringtest.JoinLF(
				`3:1: $.Upper~: unknown field "Upper"`,
				`4:1: $.tagged~: unknown field "tagged"`,
				`5:1: $.dashed~: unknown field "dashed"`,
				`6:1: $.hidden~: unknown field "hidden"`,
				`8:1: $.Embedded~: unknown field "Embedded"`,
			),
		},
		"map, pointer, and array": {
			decode: decodeAs[struct {
				M map[string]strictInner `yaml:"m"`
				P *strictInner           `yaml:"p"`
				L [2]strictInner         `yaml:"l"`
			}](strict),
			input: stringtest.LinesLF(
				"m:",
				"  k:",
				"    x: 1",
				"  j:",
				"    y: 1",
				"p:",
				"  z: 1",
				"l:",
				"  - w: 1",
				"  - a: 1",
			),
			want: stringtest.JoinLF(
				`3:5: $.m.k.x~: unknown field "x"`,
				`5:5: $.m.j.y~: unknown field "y"`,
				`7:3: $.p.z~: unknown field "z"`,
				`9:5: $.l[0].w~: unknown field "w"`,
			),
		},
		// Two elements merge one mapping, and its key reports once for
		// each element, at the place the anchor defines it.
		"merge source read twice": {
			decode: decodeAs[struct {
				Defs    any           `yaml:"defs"`
				Servers []strictInner `yaml:"servers"`
			}](strict),
			input: stringtest.LinesLF(
				"defs: &d",
				"  zzz: 1",
				"  a: 1",
				"servers:",
				"  - <<: *d",
				"  - <<: *d",
				"    yyy: 2",
			),
			want: stringtest.JoinLF(
				`2:3: $.servers[0].zzz~: unknown field "zzz"`,
				`2:3: $.servers[1].zzz~: unknown field "zzz"`,
				`7:5: $.servers[1].yyy~: unknown field "yyy"`,
			),
		},
		// The program allows the prefix, so the key reports under each
		// use, never under the anchor.
		"value under an allowed prefix that two uses read": {
			decode: decodeAs[struct {
				Hours strictInner `yaml:"hours"`
				Late  strictInner `yaml:"late"`
			}](strict, niceyaml.WithAllowedFieldPrefixes("x-")),
			input: stringtest.LinesLF(
				"x-defaults: &b {zzz: 1}",
				"hours: *b",
				"late: {<<: *b}",
			),
			want: stringtest.JoinLF(
				`1:17: $.hours.zzz~: unknown field "zzz"`,
				`1:17: $.late.zzz~: unknown field "zzz"`,
			),
		},
		"value an alias reads twice": {
			decode: decodeAs[struct {
				A strictInner `yaml:"a"`
				B strictInner `yaml:"b"`
			}](strict),
			input: stringtest.LinesLF(
				"a: &v",
				"  zzz: 1",
				"  yyy: 2",
				"b: *v",
			),
			want: stringtest.JoinLF(
				`2:3: $.a.zzz~: unknown field "zzz"`,
				`2:3: $.b.zzz~: unknown field "zzz"`,
				`3:3: $.a.yyy~: unknown field "yyy"`,
				`3:3: $.b.yyy~: unknown field "yyy"`,
			),
		},
		// The decoder allows the prefix, so the keys under it stay out
		// of the report though no field has their names.
		"prefix an option allows": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](
				strict,
				niceyaml.WithAllowedFieldPrefixes("x-"),
			),
			input: stringtest.LinesLF(
				"name: x",
				"x-foo: 1",
				"zzz: 2",
				"x-bar: 3",
				"yyy: 4",
			),
			want: stringtest.JoinLF(
				`3:1: $.zzz~: unknown field "zzz"`,
				`5:1: $.yyy~: unknown field "yyy"`,
			),
		},
		// The unmarshaler of the type hands its fields to the decoder,
		// which checks them, at the struct and below it.
		"type that decodes itself": {
			decode: decodeAs[struct {
				S strictSelf `yaml:"s"`
			}](strict),
			input: stringtest.LinesLF(
				"s:",
				"  x: 1",
				"  zzz: 2",
				"  yyy: 3",
				"  n:",
				"    - a: 1",
				"      www: 2",
				"    - vvv: 3",
				"qqq: 1",
			),
			want: stringtest.JoinLF(
				`3:3: $.s.zzz~: unknown field "zzz"`,
				`4:3: $.s.yyy~: unknown field "yyy"`,
				`7:7: $.s.n[0].www~: unknown field "www"`,
				`8:7: $.s.n[1].vvv~: unknown field "vvv"`,
				`9:1: $.qqq~: unknown field "qqq"`,
			),
		},
		// The option names the type its function decodes, so the function
		// decides, at the struct and below it.
		"type a custom unmarshaler decodes": {
			decode: decodeAs[struct {
				S strictOption `yaml:"s"`
			}](
				strict,
				niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
					func(context.Context, *strictOption, func(any) error) error { return nil },
				)),
			),
			input: nestedUnknown,
			want:  `7:1: $.qqq~: unknown field "qqq"`,
		},
		// The decode does not call the function that go-yaml registers for
		// the type, so the decoder checks the fields of the type.
		"type a function of go-yaml's registry decodes": {
			decode: decodeAs[struct {
				S strictRegistered `yaml:"s"`
			}](strict),
			input: nestedUnknown,
			want: stringtest.JoinLF(
				`3:3: $.s.zzz~: unknown field "zzz"`,
				`6:5: $.s.n.www~: unknown field "www"`,
				`7:1: $.qqq~: unknown field "qqq"`,
			),
		},
		"type with an UnmarshalJSON method under its option": {
			decode: decodeAs[struct {
				S strictJSON `yaml:"s"`
			}](strict, niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))),
			input: nestedUnknown,
			want:  `7:1: $.qqq~: unknown field "qqq"`,
		},
		// The decoder reads the fields of the type, and checks them.
		"type with an UnmarshalJSON method without its option": {
			decode: decodeAs[struct {
				S strictJSON `yaml:"s"`
			}](strict),
			input: nestedUnknown,
			want: stringtest.JoinLF(
				`3:3: $.s.zzz~: unknown field "zzz"`,
				`6:5: $.s.n.www~: unknown field "www"`,
				`7:1: $.qqq~: unknown field "qqq"`,
			),
		},
		"decode into a type that decodes itself": {
			decode: decodeAs[strictSelf](strict),
			input: stringtest.LinesLF(
				"zzz: 2",
				"x: 1",
				"n:",
				"  - www: 2",
			),
			want: stringtest.JoinLF(
				`1:1: $.zzz~: unknown field "zzz"`,
				`4:5: $.n[0].www~: unknown field "www"`,
			),
		},
		// The unmarshaler of the type parses the text with a decoder of
		// its own, which skips unknown fields, so none inside it reports.
		"type that parses its own text": {
			decode: decodeAs[struct {
				S strictText `yaml:"s"`
			}](strict),
			input: stringtest.LinesLF(
				"s:",
				"  x: 1",
				"  zzz: 2",
				"  n:",
				"    www: 2",
				"qqq: 1",
				"ppp: 2",
			),
			want: stringtest.JoinLF(
				`6:1: $.qqq~: unknown field "qqq"`,
				`7:1: $.ppp~: unknown field "ppp"`,
			),
		},
		// The decoder leaves out the entries the merge key brings in, so
		// neither www nor the field under in reports.
		"struct that ignores merge keys": {
			decode: decodeAs[struct {
				Defs *StrictBase   `yaml:"defs"`
				V    strictAliased `yaml:"v"`
			}](strict),
			input: stringtest.LinesLF(
				"v:",
				"  <<: {in: {qqq: 1}, www: 1}",
				"  b: 1",
				"  yyy: 2",
				"  zzz: 3",
			),
			want: stringtest.JoinLF(
				`4:3: $.v.yyy~: unknown field "yyy"`,
				`5:3: $.v.zzz~: unknown field "zzz"`,
			),
		},
		"struct that reads merge keys": {
			decode: decodeAs[struct {
				V struct {
					In strictInner `yaml:"in"`
					B  int         `yaml:"b"`
				} `yaml:"v"`
			}](strict),
			input: stringtest.LinesLF(
				"v:",
				"  <<: {in: {qqq: 1}, www: 1}",
				"  b: 1",
				"  yyy: 2",
			),
			want: stringtest.JoinLF(
				`2:13: $.v.in.qqq~: unknown field "qqq"`,
				`2:22: $.v.www~: unknown field "www"`,
				`4:3: $.v.yyy~: unknown field "yyy"`,
			),
		},
		"interface field": {
			decode: decodeAs[struct {
				S any `yaml:"s"`
			}](strict),
			input: stringtest.LinesLF(
				"s:",
				"  zzz: 2",
				"qqq: 1",
				"ppp: 2",
			),
			want: stringtest.JoinLF(
				`3:1: $.qqq~: unknown field "qqq"`,
				`4:1: $.ppp~: unknown field "ppp"`,
			),
		},
		// The decoder decodes no field from a mapping with a key it does
		// not read as a string, and rejects none of its keys.
		"mapping with a key that is no string": {
			decode: decodeAs[struct {
				A strictInner `yaml:"a"`
				B strictInner `yaml:"b"`
			}](strict),
			input: stringtest.LinesLF(
				"a:",
				"  zzz: 1",
				"  yyy: 1",
				"b:",
				"  1: x",
				"  www: 2",
			),
			want: stringtest.JoinLF(
				`2:3: $.a.zzz~: unknown field "zzz"`,
				`3:3: $.a.yyy~: unknown field "yyy"`,
			),
		},
		// The decoder takes no key from such a mapping that a merge key
		// brings in either, so it rejects the keys of the struct itself
		// and neither www nor the key under in.
		"merged mapping with a key that is no string": {
			decode: decodeAs[struct {
				V struct {
					In strictInner `yaml:"in"`
					B  int         `yaml:"b"`
				} `yaml:"v"`
			}](strict),
			input: stringtest.LinesLF(
				"v:",
				"  <<: {1: x, in: {qqq: 1}, www: 1}",
				"  b: 1",
				"  yyy: 2",
				"  zzz: 3",
			),
			want: stringtest.JoinLF(
				`4:3: $.v.yyy~: unknown field "yyy"`,
				`5:3: $.v.zzz~: unknown field "zzz"`,
			),
		},
		// The paths read from the root of the document.
		"scoped decode": {
			decode: decodeAs[strictInner](strict),
			input: stringtest.LinesLF(
				"servers:",
				"  - a: 1",
				"    zzz: 2",
				"    yyy: 3",
			),
			scope: paths.MustParse("$.servers[0]"),
			want: stringtest.JoinLF(
				`3:5: $.servers[0].zzz~: unknown field "zzz"`,
				`4:5: $.servers[0].yyy~: unknown field "yyy"`,
			),
		},
		// The later of two entries with one key is the one the decoder
		// reads.
		"duplicate keys": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				"zzz: 1",
				"zzz: 2",
				"yyy: 3",
			),
			sourceOpts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want: stringtest.JoinLF(
				`2:1: $.zzz~: unknown field "zzz"`,
				`3:1: $.yyy~: unknown field "yyy"`,
			),
		},
		// The decoder reports each key before the merge key that no field
		// takes, in the order of the document.
		"several before a merge key that reads a reference document": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				"baz: 3",
				"name: x",
				"foo: 1",
				"<<: *base",
			),
			sourceOpts: []niceyaml.SourceOption{yamltest.References("base: &base {name: y}\n")},
			want: stringtest.JoinLF(
				`1:1: $.baz~: unknown field "baz"`,
				`3:1: $.foo~: unknown field "foo"`,
			),
		},
		"quoted, tagged, and explicit keys": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				`"q q": 1`,
				"!!str zzz: 2",
				"? yyy",
				": 3",
			),
			want: stringtest.JoinLF(
				`1:1: $.'q q'~: unknown field "q q"`,
				`2:7: $.zzz~: unknown field "zzz"`,
				`3:3: $.yyy~: unknown field "yyy"`,
			),
		},
		// The decoder reports the tokens of the document.
		"document that reuses an anchor name": {
			decode: decodeAs[struct {
				X int         `yaml:"x"`
				Y int         `yaml:"y"`
				A strictInner `yaml:"a"`
			}](strict),
			input: stringtest.LinesLF(
				"x: &n 1",
				"y: &n 2",
				"a:",
				"  zzz: *n",
				"  yyy: 1",
			),
			want: stringtest.JoinLF(
				`4:3: $.a.zzz~: unknown field "zzz"`,
				`5:3: $.a.yyy~: unknown field "yyy"`,
			),
		},
		"unknown fields allowed": {
			decode: decodeAs[struct {
				Name string `yaml:"name"`
			}](),
			input: "foo: 1\nbar: 2\n",
		},
		// An inline map takes every key of the mapping, so its struct has
		// no unknown field.
		"inline map": {
			decode: decodeAs[strictLoose](strict),
			input:  "port: 2\nfoo: bar\n",
		},
		"inline map of an inline struct": {
			decode: decodeAs[strictLooseDeep](strict),
			input:  "port: 2\nfoo: bar\n",
		},
		"inline map of a type that decodes itself": {
			decode: decodeAs[strictLooseSelf](strict),
			input:  "port: 2\nfoo: bar\n",
		},
		"below a struct with an inline map": {
			decode: decodeAs[strictLoose](strict),
			input: stringtest.LinesLF(
				"port: 2",
				"foo: bar",
				"in:",
				"  a: 1",
				"  x: 2",
				"  y: 3",
			),
			want: stringtest.JoinLF(
				`5:3: $.in.x~: unknown field "x"`,
				`6:3: $.in.y~: unknown field "y"`,
			),
		},
		"beside a struct with an inline map": {
			decode: decodeAs[struct {
				Loose strictLoose `yaml:"loose"`
				Name  string      `yaml:"name"`
			}](strict),
			input: stringtest.LinesLF(
				"loose:",
				"  port: 2",
				"  foo: bar",
				"name: n",
				"qqq: 1",
			),
			want: `5:1: $.qqq~: unknown field "qqq"`,
		},
		// The unmarshaler of a struct that decodes itself decides for the
		// fields below it.
		"below a struct with an inline map that decodes itself": {
			decode: decodeAs[strictLooseSelf](strict),
			input:  "port: 2\nin: {a: 1, x: 2}\n",
			want:   `2:12: $.in.x~: unknown field "x"`,
		},
		"below an inline map of a struct that decodes itself": {
			decode: decodeAs[strictLooseOuter](strict),
			input:  "loose: {foo: 1, in: {a: 1, x: 2}}\n",
			want:   `1:28: $.loose.in.x~: unknown field "x"`,
		},
		"below a struct that decodes itself into a looser local type": {
			decode: decodeAs[strictLooseLoose](strict),
			input:  "in: {a: 1, x: 2}\n",
		},
		"beside an inline map that reads an anchor of a struct that decodes itself": {
			decode: decodeAs[strictAliasMapSelf](strict),
			input:  "x: 1\ny: 2\nzzz: 3\n",
			want:   `3:1: $.zzz~: unknown field "zzz"`,
		},
		"inline map of a local type of an unmarshaler": {
			decode: decodeAs[strictLooseWrap](strict),
			input:  "port: 2\nfoo: bar\n",
		},
		// The document does not reach the struct with an inline map, so the
		// decoder rejects each unknown field that it reads.
		"below a slice that decodes itself beside an absent inline map": {
			decode: decodeAs[strictMaybeLoose](strict),
			input:  "items:\n  - a: 1\n    zzz: 2\n",
			want:   `3:5: $.items[0].zzz~: unknown field "zzz"`,
		},
		"behind an alias to a reference document beside an absent inline map": {
			decode:     decodeAs[strictMaybeLoose](strict),
			input:      "base: *b\n",
			sourceOpts: []niceyaml.SourceOption{yamltest.References("x: &b {a: 1, zzz: 2}\n")},
			want:       `1:7: $.base.zzz~: unknown field "zzz"`,
		},
		// The decoder rejects each unknown field that it reads beside a
		// struct with an inline map too.
		"below a slice that decodes itself beside an inline map": {
			decode: decodeAs[strictMaybeLoose](strict),
			input:  "loose: {foo: 1}\nitems:\n  - a: 1\n    zzz: 2\n",
			want:   `4:5: $.items[0].zzz~: unknown field "zzz"`,
		},
		"behind an alias to a reference document beside an inline map": {
			decode:     decodeAs[strictMaybeLoose](strict),
			input:      "loose: {foo: 1}\nbase: *b\n",
			sourceOpts: []niceyaml.SourceOption{yamltest.References("x: &b {a: 1, zzz: 2}\n")},
			want:       `2:7: $.base.zzz~: unknown field "zzz"`,
		},
		"below a value of a custom unmarshaler beside an inline map": {
			decode: decodeAs[strictMaybeLoose](strict, niceyaml.OverrideTypeRules(
				niceyaml.CustomUnmarshaler(func(_ context.Context, s *strictInner, decode func(any) error) error {
					type plain strictInner

					return decode((*plain)(s))
				}),
			)),
			input: "loose: {foo: 1}\nbase: {a: 1, zzz: 2}\n",
			want:  `2:14: $.base.zzz~: unknown field "zzz"`,
		},
		// The custom unmarshaler starts a decode of its own, which rejects
		// an unknown field below a slice that decodes itself.
		"below a slice in a value of a custom unmarshaler beside an inline map": {
			decode: decodeAs[struct {
				Loose strictLoose     `yaml:"loose"`
				Base  strictInnersBox `yaml:"base"`
			}](strict, niceyaml.OverrideTypeRules(
				niceyaml.CustomUnmarshaler(func(_ context.Context, s *strictInnersBox, decode func(any) error) error {
					type plain strictInnersBox

					return decode((*plain)(s))
				}),
			)),
			input: "loose: {foo: 1}\nbase: {items: [{a: 1, zzz: 2}]}\n",
			want:  `2:23: $.base.items[0].zzz~: unknown field "zzz"`,
		},
		// The decoder knows the anchors of the document, so the merge key
		// reads its anchor.
		"below a merge of an anchor of the document beside an inline map": {
			decode: decodeAs[struct {
				A     strictInner `yaml:"a"`
				Loose strictLoose `yaml:"loose"`
				Base  strictInner `yaml:"base"`
			}](strict),
			input: "a: &x {a: 1}\nloose: {foo: 1}\nbase: {<<: *x, qqq: 3}\n",
			want:  `3:16: $.base.qqq~: unknown field "qqq"`,
		},
		// A struct that decodes itself decides for its own fields, even
		// when it holds a map inline.
		"inline map of a type that decodes itself without it": {
			decode: decodeAs[struct {
				R strictLooseStrict `yaml:"r"`
			}](strict),
			input: "r:\n  port: 2\n  aaa: 1\n  bbb: 2\n",
			want: stringtest.JoinLF(
				`3:3: $.r.aaa~: unknown field "aaa"`,
				`4:3: $.r.bbb~: unknown field "bbb"`,
			),
		},
		// A map that reads an anchor does not take the keys of the mapping,
		// even when a struct holds its struct inline.
		"beside an inline map that reads an anchor": {
			decode: decodeAs[strictAliasMapOuter](strict),
			input:  "x: 1\ny: 2\nzzz: 3\nyyy: 4\n",
			want: stringtest.JoinLF(
				`3:1: $.zzz~: unknown field "zzz"`,
				`4:1: $.yyy~: unknown field "yyy"`,
			),
		},
		"beside an inline map that reads an anchor under an allowed prefix": {
			decode: decodeAs[strictAliasMapOuter](strict, niceyaml.WithAllowedFieldPrefixes("x-")),
			input:  "x: 1\nx-note: 2\nzzz: 3\n",
			want:   `3:1: $.zzz~: unknown field "zzz"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rows := strings.Count(tc.want, "\n") + 1

			node := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.sourceOpts...), tc.scope)

			err := tc.decode(t.Context(), node)
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Equal(t, tc.want, rejectionRows(err))

			if rows == 1 {
				require.EqualError(t, err, tc.want)

				return
			}

			// The message lists each field under the summary, as the
			// tree does.
			require.EqualError(t, err, fmt.Sprintf("%d unknown fields\n%s", rows, tc.want))
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)
			assert.Same(t, node, yamltest.BoundNode(t, srcErr))

			// The summary counts the fields and points at none.
			_, ok := srcErr.Path()
			assert.False(t, ok)

			_, ok = srcErr.Range()
			assert.False(t, ok)

			fields := yamltest.ProblemsOf(srcErr)
			require.Len(t, fields, rows)

			for _, field := range fields {
				path, _ := requireDecodeProblem(t, field)
				assert.True(t, strings.HasSuffix(path.String(), "~"), "path %s", path)

				// Each field holds a rejection the decoder returned.
				rejected, ok := errors.AsType[*yaml.UnknownFieldError](field.Err)
				require.True(t, ok)
				assert.Equal(t, rejected.GetMessage(), field.Message())
			}
		})
	}

	t.Run("inline map fills under each mode", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "port: 2\nfoo: bar\n")

		want := strictLoose{Port: 2, Extra: map[string]any{"port": uint64(2), "foo": "bar"}}

		for _, mode := range []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsIgnore,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsReject,
		} {
			warnings := niceyaml.NewWarnings()

			got, err := doc.Decode[strictLoose](warnings.Context(t.Context()), niceyaml.WithUnknownFields(mode))
			require.NoError(t, err, "mode %v", mode)
			require.NoError(t, warnings.Err(), "mode %v", mode)
			assert.Equal(t, want, got, "mode %v", mode)
		}
	})

	t.Run("inline map warns where the struct does not take the key", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			input  string
			want   string
		}{
			"type that decodes itself without the map": {
				decode: decodeAs[struct {
					R strictLooseStrict `yaml:"r"`
				}](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input: "r:\n  port: 2\n  aaa: 1\n  bbb: 2\n",
				want: stringtest.JoinLF(
					"2 warnings",
					`3:3: warning: $.r.aaa~: unknown field "aaa"`,
					`4:3: warning: $.r.bbb~: unknown field "bbb"`,
				),
			},
			"map that reads an anchor": {
				decode: decodeAs[strictAliasMapOuter](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input:  "x: 1\ny: 2\nzzz: 3\n",
				want:   `3:1: warning: $.zzz~: unknown field "zzz"`,
			},
			"struct with an inline map that reads an anchor": {
				decode: decodeAs[strictAliasStruct](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input:  "x: 1\nzzz: 2\n",
				want:   `2:1: warning: $.zzz~: unknown field "zzz"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()

				err := tc.decode(warnings.Context(t.Context()), yamltest.FirstDocument(t, tc.input))
				require.NoError(t, err)
				require.EqualError(t, warnings.Err(), tc.want)
			})
		}
	})

	t.Run("inline map of the type of an unmarshaler", func(t *testing.T) {
		t.Parallel()

		// The unmarshaler decides for the fields below its struct. A local
		// type that mirrors the fields rejects the field that the decode
		// warns of, and a looser local type does not.
		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			input  string
			want   string
		}{
			"mirror": {
				decode: decodeAs[strictLooseSelf](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input:  "port: 2\nin: {a: 1, x: 2}\n",
				want:   `2:12: warning: $.in.x~: unknown field "x"`,
			},
			"looser local type": {
				decode: decodeAs[strictLooseLoose](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input:  "in: {a: 1, x: 2}\n",
			},
			"mirror with a map that reads an anchor": {
				decode: decodeAs[strictAliasMapSelf](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)),
				input:  "x: 1\ny: 2\nzzz: 3\n",
				want:   `3:1: warning: $.zzz~: unknown field "zzz"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()

				err := tc.decode(warnings.Context(t.Context()), yamltest.FirstDocument(t, tc.input))
				require.NoError(t, err)

				if tc.want == "" {
					require.NoError(t, warnings.Err())

					return
				}

				require.EqualError(t, warnings.Err(), tc.want)
			})
		}
	})

	t.Run("inline map hands each warning of an unmarshaler once", func(t *testing.T) {
		t.Parallel()

		// The decode runs the unmarshaler once, so the collector gets its
		// warning once.
		doc := yamltest.FirstDocument(t, "self: {a: 1}\nloose: {port: 2, foo: bar}\n")

		warnings := niceyaml.NewWarnings()

		_, err := doc.Decode[strictLooseWarned](warnings.Context(t.Context()), strict)
		require.NoError(t, err)
		require.EqualError(t, warnings.Err(), "inner.yaml: warning: a is deprecated")
	})

	t.Run("inline map calls an unmarshaler beside it once", func(t *testing.T) {
		t.Parallel()

		// The decoder accepts the document in one pass, so it calls the
		// method once.
		doc := yamltest.FirstDocument(t, "c: {a: 1}\nloose: {foo: 1}\n")

		calls := &problemCalls{}

		_, err := doc.Decode[struct {
			C     problemMirror `yaml:"c"`
			Loose strictLoose   `yaml:"loose"`
		}](context.WithValue(t.Context(), callsKey{}, calls), strict)
		require.NoError(t, err)
		assert.Equal(t, 1, calls.count)
	})

	t.Run("nested decode under UnknownFieldsWarn without a collector", func(t *testing.T) {
		t.Parallel()

		// The context of the decode carries no collector, so the decode that
		// the unmarshaler starts under UnknownFieldsWarn fails.
		doc := yamltest.FirstDocument(t, "n: {a: 1}\n")

		_, err := doc.Decode[struct {
			N strictNestedWarn `yaml:"n"`
		}](t.Context(), strict)
		require.ErrorIs(t, err, niceyaml.ErrNoWarnings)
	})

	t.Run("inline map validates without an unknown field", func(t *testing.T) {
		t.Parallel()

		// The self-validation walk runs when the decode finds no unknown
		// field, and does not run when it finds one.
		tcs := map[string]struct {
			input string
			want  string
		}{
			"no unknown field": {
				input: "port: -1\nfoo: 1\n",
				want:  "1:1: $: port is negative",
			},
			"unknown field below": {
				input: "port: -1\nfoo: 1\nin: {a: 1, z: 2}\n",
				want:  `3:12: $.in.z~: unknown field "z"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[strictLooseValid](t.Context(), strict)
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("inline map keeps the fields the document leaves out", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Loose strictLoose `yaml:"loose"`
			Keep  int         `yaml:"keep"`
		}

		doc := yamltest.FirstDocument(t, "loose: {port: 2, foo: bar}\n")

		got := config{Keep: 5, Loose: strictLoose{In: strictInner{A: 1}}}
		require.NoError(t, doc.DecodeInto(t.Context(), &got, strict))
		assert.Equal(t, config{
			Keep:  5,
			Loose: strictLoose{Port: 2, In: strictInner{A: 1}, Extra: map[string]any{"port": uint64(2), "foo": "bar"}},
		}, got)
	})

	t.Run("inline map of a local type of an unmarshaler fills", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "port: 2\nfoo: bar\n")

		got, err := doc.Decode[strictLooseWrap](t.Context(), strict)
		require.NoError(t, err)
		assert.Equal(t, strictLooseWrap{Port: 2}, got)
	})

	t.Run("inline map beside a value of the wrong kind", func(t *testing.T) {
		t.Parallel()

		// A type with an inline map takes every key of its mapping, so the
		// decoder reports the value. It reports the field below too.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"port: x",
			"foo: bar",
			"in: {a: 1, z: 2}",
		))

		_, err := doc.Decode[strictLoose](t.Context(), strict)
		requireRejected(t, err, stringtest.JoinLF(
			"2 problems",
			"1:7: $.port: expected integer, got string",
			`3:12: $.in.z~: unknown field "z"`,
		))
	})

	t.Run("inline map beside an unmarshaler that changes the value", func(t *testing.T) {
		t.Parallel()

		// The decode runs the unmarshaler once, so the change happens once.
		doc := yamltest.FirstDocument(t, "port: 2\nfoo: bar\n")

		for _, mode := range []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsIgnore,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsReject,
		} {
			warnings := niceyaml.NewWarnings()

			got := strictLooseCount{Calls: 3}
			err := doc.DecodeInto(warnings.Context(t.Context()), &got, niceyaml.WithUnknownFields(mode))
			require.NoError(t, err, "mode %v", mode)
			require.NoError(t, warnings.Err(), "mode %v", mode)
			assert.Equal(t, strictLooseCount{Calls: 4, Port: 2}, got, "mode %v", mode)
		}
	})

	t.Run("inline map beside an unmarshaler that changes the value through a pointer", func(t *testing.T) {
		t.Parallel()

		// The decode runs the unmarshaler once, so the change happens once.
		doc := yamltest.FirstDocument(t, "port: 2\nfoo: bar\n")

		for _, mode := range []niceyaml.UnknownFieldsMode{
			niceyaml.UnknownFieldsIgnore,
			niceyaml.UnknownFieldsWarn,
			niceyaml.UnknownFieldsReject,
		} {
			warnings := niceyaml.NewWarnings()

			p := &strictLooseCount{Calls: 3}
			err := doc.DecodeInto(warnings.Context(t.Context()), &p, niceyaml.WithUnknownFields(mode))
			require.NoError(t, err, "mode %v", mode)
			require.NoError(t, warnings.Err(), "mode %v", mode)
			require.NotNil(t, p, "mode %v", mode)
			assert.Equal(t, strictLooseCount{Calls: 4, Port: 2}, *p, "mode %v", mode)
		}
	})

	t.Run("inline map after a key that does not decode", func(t *testing.T) {
		t.Parallel()

		// The decoder of a map stops at a key that does not decode. It
		// reports the problems of the struct with an inline map before
		// that key.
		tcs := map[string]struct {
			decode func(*niceyaml.Node) error
			input  string
			want   string
		}{
			"root": {
				decode: func(doc *niceyaml.Node) error {
					_, err := doc.Decode[map[int]strictLoose](t.Context(), strict)
					return err
				},
				input: "2: {foo: 1, port: y}\nx: {foo: 1}\n",
				want: stringtest.JoinLF(
					"2 problems",
					"1:19: $.2.port: expected integer, got string",
					"2:1: $.x~: expected integer, got string",
				),
			},
			"field": {
				decode: func(doc *niceyaml.Node) error {
					_, err := doc.Decode[struct {
						M map[int]strictLoose `yaml:"m"`
					}](t.Context(), strict)

					return err
				},
				input: "m:\n  2: {foo: 1, port: y}\n  x: 1\n",
				want: stringtest.JoinLF(
					"2 problems",
					"2:21: $.m.2.port: expected integer, got string",
					"3:3: $.m.x~: expected integer, got string",
				),
			},
			"alias to an anchor outside the value": {
				decode: func(doc *niceyaml.Node) error {
					_, err := doc.Decode[struct {
						A any                 `yaml:"a"`
						M map[int]strictLoose `yaml:"m"`
					}](t.Context(), strict)

					return err
				},
				input: "a: &x y\nm:\n  2: {foo: 1, port: *x}\n  zz: 1\n",
				want: stringtest.JoinLF(
					"2 problems",
					"1:7: $.m.2.port: expected integer, got string",
					"4:3: $.m.zz~: expected integer, got string",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				requireRejected(t, tc.decode(yamltest.FirstDocument(t, tc.input)), tc.want)
			})
		}
	})

	t.Run("beside a value of the wrong kind", func(t *testing.T) {
		t.Parallel()

		// The decoder reports the value of the wrong kind and no unknown
		// field. The decode lists the unknown fields beside that rejection,
		// and counts problems, since not each of them is an unknown field.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"t: abc",
			"qqq: 1",
			"ppp: 2",
		))

		_, err := doc.Decode[struct {
			T int `yaml:"t"`
		}](t.Context(), strict)
		requireRejected(t, err, stringtest.JoinLF(
			"3 problems",
			"1:4: $.t: expected integer, got string",
			`2:1: $.qqq~: unknown field "qqq"`,
			`3:1: $.ppp~: unknown field "ppp"`,
		))

		srcErr := yamltest.RequireSourceError(t, err)

		problems := yamltest.ProblemsOf(srcErr)
		require.Len(t, problems, 3)

		var mismatch *yaml.TypeError

		require.ErrorAs(t, problems[0].Err, &mismatch)

		for _, field := range problems[1:] {
			var unknown *yaml.UnknownFieldError

			require.ErrorAs(t, field.Err, &unknown)
		}

		// Without the option the decoder skips both keys, and the decode
		// reports the value alone.
		_, err = doc.Decode[struct {
			T int `yaml:"t"`
		}](t.Context())
		require.EqualError(t, err, "1:4: $.t: expected integer, got string")
	})

	t.Run("each document of a source", func(t *testing.T) {
		t.Parallel()

		// One value carries the option to the decode of every document.
		opts := niceyaml.DecodeOptions(strict)

		docs := yamltest.Documents(t, niceyaml.NewSourceFromString(stringtest.LinesLF(
			"foo: 1",
			"bar: 2",
			"---",
			"name: x",
			"---",
			"baz: 3",
		)), 3)

		want := []string{
			stringtest.JoinLF(
				`1:1: $.foo~: unknown field "foo"`,
				`2:1: $.bar~: unknown field "bar"`,
			),
			"",
			`6:1: $.baz~: unknown field "baz"`,
		}

		for i, doc := range docs {
			var v struct {
				Name string `yaml:"name"`
			}

			err := doc.DecodeInto(t.Context(), &v, opts)
			assert.Equal(t, want[i], rejectionRows(err), "document %d", i)
		}
	})
}

func TestDocument_Decode_UnknownFields_KeyKinds(t *testing.T) {
	t.Parallel()

	// KeyKinds holds two structs. The mapping of A always holds an
	// unknown field, so the decode fails and the Node looks for others.
	// The mapping of B holds the key under test beside the unknown field
	// www.
	type keyKinds struct {
		S any         `yaml:"s"`
		I any         `yaml:"i"`
		A strictInner `yaml:"a"`
		B strictInner `yaml:"b"`
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	// The decoder reads the keys of a struct as strings. It decodes
	// nothing from a mapping that holds a key of another kind, and
	// rejects none of its keys, so www reports only beside a key that
	// reads as a string.
	tcs := map[string]struct {
		key  string
		want bool
	}{
		"plain string":          {key: "k: x", want: true},
		"double quoted":         {key: `"k": x`, want: true},
		"single quoted":         {key: "'k': x", want: true},
		"anchored string":       {key: "&anc k: x", want: true},
		"explicit string":       {key: "? k\n  : x", want: true},
		"string tag on an int":  {key: "!!str 1: x", want: true},
		"local tag on a string": {key: "!custom k: x", want: true},
		"local tag on a number": {key: "!custom 1: x", want: true},
		"date without a tag":    {key: "2020-01-01: x", want: true},
		"alias to a string":     {key: "*s : x", want: true},
		"merge key":             {key: "<<: {a: 1}", want: true},
		"integer":               {key: "1: x"},
		"hexadecimal integer":   {key: "0x10: x"},
		"float":                 {key: "1.5: x"},
		"infinity":              {key: ".inf: x"},
		"boolean":               {key: "true: x"},
		"null":                  {key: "~: x"},
		"explicit integer":      {key: "? 1\n  : x"},
		"integer tag":           {key: "!!int 1: x"},
		"float tag":             {key: "!!float 1: x"},
		"boolean tag":           {key: "!!bool true: x"},
		"null tag":              {key: "!!null k: x"},
		"binary tag":            {key: "!!binary YQ==: x"},
		"timestamp tag":         {key: "!!timestamp 2020-01-01: x"},
		"alias to an integer":   {key: "*i : x"},
	}

	// The anchors s and i, which the alias keys name.
	anchors := stringtest.LinesLF("s: &s str", "i: &i 5")

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			b := stringtest.LinesLF("b:", "  www: 2", "  "+tc.key)

			// The decoder alone says whether it rejects www beside the
			// key.
			var v keyKinds

			err := yamltest.FirstDocument(t, anchors+b).DecodeInto(t.Context(), &v, strict)
			if tc.want {
				require.ErrorContains(t, err, `unknown field`)
			} else {
				require.NoError(t, err)
			}

			// The report agrees with it.
			var w keyKinds

			a := stringtest.LinesLF("a:", "  zzz: 1")

			err = yamltest.FirstDocument(t, anchors+a+b).DecodeInto(t.Context(), &w, strict)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			rows := rejectionRows(err)
			assert.Contains(t, rows, `$.a.zzz~: unknown field "zzz"`)
			assert.Equal(t, tc.want, strings.Contains(rows, `$.b.www~: unknown field "www"`), rows)
		})
	}
}

func TestDocument_Decode_UnknownFields_IgnoredMerges(t *testing.T) {
	t.Parallel()

	// Aliased holds a struct with an inline field tagged alias and
	// omitempty, for which the decoder leaves out the entries a `<<`
	// merge key brings in. Merged holds the same fields without that
	// field, so the decoder reads those entries.
	type aliased struct {
		Defs *StrictBase   `yaml:"defs"`
		V    strictAliased `yaml:"v"`
	}

	type merged struct {
		V struct {
			In strictInner `yaml:"in"`
			B  int         `yaml:"b"`
		} `yaml:"v"`
		Defs *StrictBase `yaml:"defs"`
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	tcs := map[string]struct {
		merge string
	}{
		"inline mapping": {
			merge: stringtest.LinesLF(
				"v:",
				"  <<: {in: {qqq: 1}, www: 1}",
				"  b: 1",
			),
		},
		"sequence of sources": {
			merge: stringtest.LinesLF(
				"v:",
				"  <<: [{in: {qqq: 1}}, {www: 1}]",
				"  b: 1",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			decode := func(input string, v any) error {
				return yamltest.FirstDocument(t, input).DecodeInto(t.Context(), v, strict)
			}

			// The decoder alone rejects no key the merge brings in for
			// the struct that ignores merges.
			err := decode(tc.merge, &aliased{})
			require.NoError(t, err)

			// With a key of its own that no field reads, the report
			// lists that key and still none the merge brings in.
			err = decode(tc.merge+"  yyy: 2\n", &aliased{})
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			rows := rejectionRows(err)
			assert.Contains(t, rows, `$.v.yyy~: unknown field "yyy"`)
			assert.NotContains(t, rows, "qqq")
			assert.NotContains(t, rows, "www")

			// The decoder reads the same merge for the struct without
			// the field, so the report lists the keys it brings in too.
			err = decode(tc.merge+"  yyy: 2\n", &merged{})
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			rows = rejectionRows(err)
			assert.Contains(t, rows, `$.v.yyy~: unknown field "yyy"`)
			assert.Contains(t, rows, `unknown field "qqq"`)
			assert.Contains(t, rows, `unknown field "www"`)
		})
	}
}

// openHours is the value the tests of this file read at a path. It has
// no Validate method, so each test names the checks that run.
type openHours struct {
	Open  int `yaml:"open"`
	Close int `yaml:"close"`
}

// requiresClose returns a [niceyaml.Validator] that reads the key close
// of the node it gets, as a check for a required key does, and returns
// the error of that read.
func requiresClose() niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
		_, err := n.At(paths.Current().Child("close"))

		return err //nolint:wrapcheck // The validator returns the error of the read as it is.
	})
}

// pathRead reads the value at a path as one Go type, in the two ways
// the tests compare.
type pathRead struct {
	// Reads through [niceyaml.Node.DecodeAt].
	decodeAt func(ctx context.Context, n *niceyaml.Node, path paths.Path) (any, error)
	// Reads through [niceyaml.Node.At] and then [niceyaml.Node.Decode],
	// the two calls DecodeAt stands for.
	scoped func(ctx context.Context, n *niceyaml.Node, path paths.Path) (any, error)
}

// readAs returns a [pathRead] that decodes into a T with opts.
func readAs[T any](opts ...niceyaml.DecodeOption) pathRead {
	return pathRead{
		decodeAt: func(ctx context.Context, n *niceyaml.Node, path paths.Path) (any, error) {
			return n.DecodeAt[T](ctx, path, opts...)
		},
		scoped: func(ctx context.Context, n *niceyaml.Node, path paths.Path) (any, error) {
			node, err := n.At(path)
			if err != nil {
				var zero T

				return zero, err //nolint:wrapcheck // The test compares the error of the call.
			}

			return node.Decode[T](ctx, opts...)
		},
	}
}

func TestNode_DecodeAt(t *testing.T) {
	t.Parallel()

	const input = `
		kind: Deployment
		replicas: 3
		note: ~
		spec:
		  hours:
		    open: 9
		    close: 17
		    days: 5
		items:
		  - a
		  - b
		ref: *nope
	`

	document := func(t *testing.T) *niceyaml.Node {
		t.Helper()

		return yamltest.FirstDocumentWithPath(t, stringtest.Input(input), "cfg.yaml")
	}

	specPath := paths.Doc().Child("spec")
	hoursPath := specPath.Child("hours")

	tcs := map[string]struct {
		want any
		// The sentinel the error matches, or nil for a read that succeeds.
		err error
		// The two reads, which decode into one type.
		read pathRead
		// The message of the error.
		wantErr string
		// The path of the Node that reads, or none for the root.
		scope paths.Path
		path  paths.Path
	}{
		"a string": {
			path: paths.Current().Child("kind"),
			read: readAs[string](),
			want: "Deployment",
		},
		"an integer": {
			path: paths.Current().Child("replicas"),
			read: readAs[int](),
			want: 3,
		},
		"a sequence": {
			path: paths.Current().Child("items"),
			read: readAs[[]string](),
			want: []string{"a", "b"},
		},
		"a struct": {
			path: hoursPath,
			read: readAs[openHours](),
			want: openHours{Open: 9, Close: 17},
		},
		"a null reads as the zero value": {
			path: paths.Current().Child("note"),
			read: readAs[string](),
			want: "",
		},
		"an @ path reads from the receiver": {
			scope: specPath,
			path:  paths.Current().Child("hours", "open"),
			read:  readAs[int](),
			want:  9,
		},
		"a $ path reads from the root of the document": {
			scope: specPath,
			path:  paths.Doc().Child("kind"),
			read:  readAs[string](),
			want:  "Deployment",
		},
		"a key the root leaves out": {
			path:    paths.Current().Child("name"),
			read:    readAs[string](),
			want:    "",
			err:     paths.ErrNotFound,
			wantErr: "cfg.yaml:1:1: $.name: not found",
		},
		"a key the receiver leaves out": {
			scope:   hoursPath,
			path:    paths.Current().Child("lunch"),
			read:    readAs[int](),
			want:    0,
			err:     paths.ErrNotFound,
			wantErr: "cfg.yaml:5:3: $.spec.hours.lunch: not found",
		},
		"a key looked up in a scalar": {
			path:    paths.Current().Child("kind", "group"),
			read:    readAs[string](),
			want:    "",
			err:     paths.ErrNotFound,
			wantErr: "cfg.yaml:1:7: $.kind.group: not found",
		},
		"a value of the wrong type": {
			path:    paths.Current().Child("kind"),
			read:    readAs[int](),
			want:    0,
			err:     niceyaml.ErrDecode,
			wantErr: "cfg.yaml:1:7: $.kind: expected integer, got string",
		},
		"a field the type lacks under UnknownFieldsReject": {
			path:    hoursPath,
			read:    readAs[openHours](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)),
			want:    openHours{},
			err:     niceyaml.ErrDecode,
			wantErr: `cfg.yaml:8:5: $.spec.hours.days~: unknown field "days"`,
		},
		"a wildcard path": {
			path:    paths.Current().Child("items").IndexAll(),
			read:    readAs[string](),
			want:    "",
			err:     paths.ErrWildcard,
			wantErr: "cfg.yaml: resolve $.items[*]: wildcard path matches any number of nodes",
		},
		"an alias that does not resolve": {
			path:    paths.Current().Child("ref"),
			read:    readAs[string](),
			want:    "",
			err:     paths.ErrAlias,
			wantErr: "cfg.yaml:12:6: $.ref: alias does not resolve: *nope has no anchor before it",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := yamltest.AtOrSelf(t, document(t), tc.scope)

			got, err := tc.read.decodeAt(t.Context(), node, tc.path)
			assert.Equal(t, tc.want, got)

			// DecodeAt returns what At and then Decode return.
			scoped, scopedErr := tc.read.scoped(t.Context(), node, tc.path)
			assert.Equal(t, scoped, got)

			if tc.err == nil {
				require.NoError(t, err)
				require.NoError(t, scopedErr)

				return
			}

			require.ErrorIs(t, err, tc.err)
			require.EqualError(t, err, tc.wantErr)
			require.EqualError(t, scopedErr, tc.wantErr)
		})
	}

	t.Run("an alias to a reference document", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "hours: *base\n",
			niceyaml.WithName("cfg.yaml"),
			yamltest.References("base: &base {open: 9, close: 17}\n"),
		)

		// A path that ends at the alias reads the anchor through the
		// reference documents.
		got, err := doc.DecodeAt[openHours](t.Context(), paths.Current().Child("hours"))
		require.NoError(t, err)
		assert.Equal(t, openHours{Open: 9, Close: 17}, got)

		// A path that enters the alias resolves in the document alone.
		_, err = doc.DecodeAt[int](t.Context(), paths.Current().Child("hours", "open"))
		require.EqualError(
			t,
			err,
			"cfg.yaml:1:8: $.hours: resolve $.hours.open: alias reads a reference document: *base",
		)
		require.ErrorIs(t, err, paths.ErrAlias)
		require.ErrorIs(t, err, paths.ErrReferenceAlias)
		assert.False(t, niceyaml.IsInvalid(err))
	})

	t.Run("a validator checks the node the path selects", func(t *testing.T) {
		t.Parallel()

		var seen string

		late := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			seen = n.Path().String()

			return yamltest.ErrorAt("opens too late", "open")
		})

		got, err := document(t).DecodeAt[openHours](t.Context(), hoursPath, niceyaml.WithValidator(late))
		require.EqualError(t, err, "cfg.yaml:6:11: $.spec.hours.open: opens too late")
		assert.Equal(t, "$.spec.hours", seen)
		assert.Equal(t, openHours{}, got)

		// The error is bound through the Node the validator got.
		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "$.spec.hours", yamltest.BoundNode(t, bound).Path().String())
	})

	t.Run("a validator that reads a required key reports not found for a present node", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, openOnlyDoc, "cfg.yaml")
		yamltest.At(t, doc, hoursPath)

		// The error matches paths.ErrNotFound, and the node at the path
		// is present, so the sentinel does not show an absent value.
		_, err := doc.DecodeAt[openHours](t.Context(), hoursPath, niceyaml.WithValidator(requiresClose()))
		require.ErrorIs(t, err, paths.ErrNotFound)
		require.EqualError(t, err, "cfg.yaml:2:3: $.spec.hours.close: not found")
	})

	t.Run("Rebase binds a check of the value where its Node binds it", func(t *testing.T) {
		t.Parallel()

		doc := document(t)

		// A check written for the type, which reads `@` paths from the
		// value.
		check := func(h openHours) error {
			if h.Open < 12 {
				return yamltest.ErrorAt("opens before noon", "open")
			}

			return nil
		}

		h, err := doc.DecodeAt[openHours](t.Context(), hoursPath)
		require.NoError(t, err)

		const want = "cfg.yaml:6:11: $.spec.hours.open: opens before noon"

		require.EqualError(t, doc.Bind(niceyaml.Rebase(check(h), hoursPath)), want)
		require.EqualError(t, yamltest.At(t, doc, hoursPath).Bind(check(h)), want)
	})

	t.Run("a document with no content returns the error of At", func(t *testing.T) {
		t.Parallel()

		versionPath := paths.Current().Child("version")

		tcs := map[string]struct {
			input string
			// The message of the error, or none for a path that selects
			// a node.
			wantErr string
			path    paths.Path
		}{
			"a key of an empty file": {
				input:   "",
				path:    versionPath,
				wantErr: "cfg.yaml: $.version: not found: document has no content",
			},
			"a key of a file of comments": {
				input:   "# nothing\n",
				path:    versionPath,
				wantErr: "cfg.yaml: $.version: not found: document has no content",
			},
			"a key below a header": {
				input:   "---\n",
				path:    versionPath,
				wantErr: "cfg.yaml: $.version: not found: document has no content",
			},
			"the root of an empty file": {
				input:   "",
				path:    paths.Current(),
				wantErr: "cfg.yaml: $: not found: document has no content",
			},
			"the root below a header is a null": {
				input: "---\n",
				path:  paths.Current(),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocumentWithPath(t, tc.input, "cfg.yaml")
				require.True(t, doc.IsEmpty())

				// A decode of the root returns the zero value.
				whole, err := doc.Decode[int](t.Context())
				require.NoError(t, err)
				assert.Zero(t, whole)

				got, err := doc.DecodeAt[int](t.Context(), tc.path)
				assert.Zero(t, got)

				_, atErr := doc.At(tc.path)

				if tc.wantErr == "" {
					require.NoError(t, err)
					require.NoError(t, atErr)

					return
				}

				require.ErrorIs(t, err, paths.ErrNoDocument)
				require.ErrorIs(t, err, paths.ErrNotFound)
				require.EqualError(t, err, tc.wantErr)
				require.EqualError(t, atErr, tc.wantErr)
			})
		}
	})

	t.Run("a document that did not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.UnparsedDocument(t, "kind: [\n", niceyaml.WithFilePath("cfg.yaml"))

		got, err := doc.DecodeAt[string](t.Context(), paths.Current().Child("kind"))
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.ErrorIs(t, err, doc.Err())
		assert.Empty(t, got)
	})
}

func TestNode_DecodeIfPresent(t *testing.T) {
	t.Parallel()

	versionPath := paths.Current().Child("version")
	portPath := paths.Current().Child("server", "port")
	hoursPath := paths.Doc().Child("spec", "hours")

	tcs := map[string]struct {
		// The sentinel the error matches, or nil for a call that succeeds.
		err   error
		input string
		// The message of the error.
		wantErr string
		path    paths.Path
		// The value of a target that held 1 before the call.
		want  int
		found bool
	}{
		"a value": {
			input: "version: 3\n",
			path:  versionPath,
			want:  3,
			found: true,
		},
		"a value behind an alias": {
			input: "base: &b 3\nversion: *b\n",
			path:  versionPath,
			want:  3,
			found: true,
		},
		"a null keeps the default": {
			input: "version: ~\n",
			path:  versionPath,
			want:  1,
			found: true,
		},
		"a key with no value keeps the default": {
			input: "version:\n",
			path:  versionPath,
			want:  1,
			found: true,
		},
		"an anchored null keeps the default": {
			input: "version: &v ~\n",
			path:  versionPath,
			want:  1,
			found: true,
		},
		"a key the mapping leaves out": {
			input: "name: app\n",
			path:  versionPath,
			want:  1,
		},
		"a key below a key the mapping leaves out": {
			input: "name: app\n",
			path:  portPath,
			want:  1,
		},
		"a key looked up in a scalar": {
			input: "server: hello\n",
			path:  portPath,
			want:  1,
		},
		"an index past the end of a sequence": {
			input: "ports: [80, 443]\n",
			path:  paths.Current().Child("ports").Index(7),
			want:  1,
		},
		"a key of an empty file": {
			input: "",
			path:  versionPath,
			want:  1,
		},
		"a key of a file of comments": {
			input: "# nothing\n",
			path:  versionPath,
			want:  1,
		},
		"a key below a header": {
			input: "---\n",
			path:  versionPath,
			want:  1,
		},
		"the root of an empty file": {
			input: "",
			path:  paths.Current(),
			want:  1,
		},
		"a value of the wrong type": {
			input:   "version: three\n",
			path:    versionPath,
			want:    1,
			err:     niceyaml.ErrDecode,
			wantErr: "cfg.yaml:1:10: $.version: expected integer, got string",
		},
		"an alias that does not resolve": {
			input:   "version: *nope\n",
			path:    versionPath,
			want:    1,
			err:     paths.ErrAlias,
			wantErr: "cfg.yaml:1:10: $.version: alias does not resolve: *nope has no anchor before it",
		},
		"a path below an alias inside its own anchor": {
			// A decode reads the alias as null, and the error binds at it.
			input:   "server: &s {self: *s}\n",
			path:    paths.Current().Child("server", "self", "port"),
			want:    1,
			err:     paths.ErrAlias,
			wantErr: "cfg.yaml:1:19: $.server.self: resolve $.server.self.port: alias does not resolve: *s forms a cycle",
		},
		"a path through an alias that does not resolve": {
			input:   "server: *nope\n",
			path:    portPath,
			want:    1,
			err:     paths.ErrAlias,
			wantErr: "cfg.yaml:1:9: $.server: resolve $.server.port: alias does not resolve: *nope has no anchor before it",
		},
		"a wildcard path": {
			input:   "ports: [80, 443]\n",
			path:    paths.Current().Child("ports").IndexAll(),
			want:    1,
			err:     paths.ErrWildcard,
			wantErr: "cfg.yaml: resolve $.ports[*]: wildcard path matches any number of nodes",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocumentWithPath(t, tc.input, "cfg.yaml")

			version := 1

			found, err := doc.DecodeIfPresent(t.Context(), tc.path, &version)
			assert.Equal(t, tc.found, found)
			assert.Equal(t, tc.want, version)

			if tc.err == nil {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, tc.err)
			require.EqualError(t, err, tc.wantErr)

			// The error is the one At and then DecodeInto return.
			scoped, scopedErr := doc.At(tc.path)
			if scopedErr == nil {
				other := 1
				scopedErr = scoped.DecodeInto(t.Context(), &other)
			}

			require.EqualError(t, scopedErr, tc.wantErr)
		})
	}

	t.Run("warn mode without a collector fails an absent path", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, "name: app\n", "cfg.yaml")
		warn := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)
		version := 1

		found, err := doc.DecodeIfPresent(t.Context(), versionPath, &version, warn)
		require.ErrorIs(t, err, niceyaml.ErrNoWarnings)
		require.EqualError(t, err, `cfg.yaml: unknown fields mode "warn": no Warnings collector on the context`)
		assert.False(t, found)
		assert.False(t, niceyaml.IsInvalid(err))

		found, err = doc.DecodeIfPresent(niceyaml.NewWarnings().Context(t.Context()), versionPath, &version, warn)
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("a validator that reads a required key fails a present node", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, openOnlyDoc, "cfg.yaml")
		h := openHours{Open: 8, Close: 17}

		// The error matches paths.ErrNotFound, as the error of an absent
		// path does, and it comes back as an error.
		found, err := doc.DecodeIfPresent(t.Context(), hoursPath, &h, niceyaml.WithValidator(requiresClose()))
		require.ErrorIs(t, err, paths.ErrNotFound)
		require.EqualError(t, err, "cfg.yaml:2:3: $.spec.hours.close: not found")
		assert.False(t, found)
		assert.Equal(t, openHours{Open: 8, Close: 17}, h)
	})

	t.Run("a validator checks the node the path selects", func(t *testing.T) {
		t.Parallel()

		var seen []string

		records := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			seen = append(seen, n.Path().String())

			return nil
		})

		doc := yamltest.FirstDocumentWithPath(t, openOnlyDoc, "cfg.yaml")

		var h openHours

		found, err := doc.DecodeIfPresent(t.Context(), hoursPath, &h, niceyaml.WithValidator(records))
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, []string{"$.spec.hours"}, seen)

		// No validator runs for a path that selects nothing.
		found, err = doc.DecodeIfPresent(t.Context(), hoursPath.Child("lunch"), &h, niceyaml.WithValidator(records))
		require.NoError(t, err)
		assert.False(t, found)
		assert.Equal(t, []string{"$.spec.hours"}, seen)
	})

	t.Run("a struct target keeps the fields the node leaves out", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The value of a target that held 8 and 17 before the call.
			want  openHours
			found bool
		}{
			"a mapping that sets one field": {
				input: openOnlyDoc,
				want:  openHours{Open: 9, Close: 17},
				found: true,
			},
			"a null": {
				input: stringtest.LinesLF(
					"spec:",
					"  hours: ~",
				),
				want:  openHours{Open: 8, Close: 17},
				found: true,
			},
			"a key the mapping leaves out": {
				input: "spec: {}\n",
				want:  openHours{Open: 8, Close: 17},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocumentWithPath(t, tc.input, "cfg.yaml")
				h := openHours{Open: 8, Close: 17}

				found, err := doc.DecodeIfPresent(t.Context(), hoursPath, &h)
				require.NoError(t, err)
				assert.Equal(t, tc.found, found)
				assert.Equal(t, tc.want, h)
			})
		}
	})

	t.Run("a pointer target", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			want  *int
			input string
			// Whether the target points to a 7 before the call. It is
			// nil otherwise.
			preset bool
			found  bool
		}{
			"a value fills a nil pointer": {
				input: "version: 3\n",
				want:  new(3),
				found: true,
			},
			"a value fills the value the pointer points to": {
				input:  "version: 3\n",
				preset: true,
				want:   new(3),
				found:  true,
			},
			"a null sets the pointer to nil": {
				input:  "version: ~\n",
				preset: true,
				found:  true,
			},
			"a key the mapping leaves out leaves the pointer as it is": {
				input:  "name: app\n",
				preset: true,
				want:   new(7),
			},
			"a key the mapping leaves out leaves a nil pointer nil": {
				input: "name: app\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocumentWithPath(t, tc.input, "cfg.yaml")

				var target *int

				if tc.preset {
					target = new(7)
				}

				before := target

				found, err := doc.DecodeIfPresent(t.Context(), versionPath, &target)
				require.NoError(t, err)
				assert.Equal(t, tc.found, found)
				assert.Equal(t, tc.want, target)

				// The decode fills the value the pointer points to.
				if tc.preset && tc.want != nil {
					assert.Same(t, before, target)
				}
			})
		}
	})

	t.Run("a null sets an interface target to nil", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, "version: ~\n", "cfg.yaml")

		var target any = "unset"

		found, err := doc.DecodeIfPresent(t.Context(), paths.Current().Child("name"), &target)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Equal(t, "unset", target)

		found, err = doc.DecodeIfPresent(t.Context(), versionPath, &target)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Nil(t, target)
	})

	t.Run("a document that did not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.UnparsedDocument(t, "version: [\n", niceyaml.WithFilePath("cfg.yaml"))

		version := 1

		found, err := doc.DecodeIfPresent(t.Context(), versionPath, &version)
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.ErrorIs(t, err, doc.Err())
		assert.False(t, found)
		assert.Equal(t, 1, version)
	})
}

// problemServer is an element of [problemConfig].
type problemServer struct {
	Name    string        `yaml:"name"`
	Port    int           `yaml:"port"`
	Timeout time.Duration `yaml:"timeout"`
}

// problemConfig is the target of a document that holds several problems.
// The decoder reads its fields in the order below, so it rejects a label
// before a server and a server before the replicas.
type problemConfig struct {
	Labels   map[string]int  `yaml:"labels"`
	Servers  []problemServer `yaml:"servers"`
	Replicas int             `yaml:"replicas"`
	Timeout  int             `yaml:"timeout"`
}

// problemImaged is the target of a document that holds an image of the
// type I beside its replicas.
type problemImaged[I any] struct {
	Image    I   `yaml:"image"`
	Replicas int `yaml:"replicas"`
}

// problemTiered is a server whose tier decodes itself from text.
type problemTiered struct {
	Name string `yaml:"name"`
	Tier tier   `yaml:"tier"`
	Port int    `yaml:"port"`
}

// problemImage decodes itself through a type whose fields do not mirror
// its own, and requires a repo. Its document writes pull as text, where
// the field holds a boolean.
type problemImage struct {
	Repo string
	Pull bool
}

func (i *problemImage) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Repo string `yaml:"repo"`
		Pull string `yaml:"pull"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	if raw.Repo == "" {
		return errRepoRequired
	}

	i.Repo, i.Pull = raw.Repo, raw.Pull == "always"

	return nil
}

// problemGuard decodes a value that panics through the callback, and it
// returns errGuarded in place of the panic.
type problemGuard struct{}

func (*problemGuard) UnmarshalYAML(unmarshal func(any) error) (err error) {
	defer func() {
		if recover() != nil {
			err = errGuarded
		}
	}()

	var v struct {
		Deep struct {
			P panickingUnmarshaler `yaml:"p"`
		} `yaml:"deep"`
	}

	return unmarshal(&v)
}

// problemPulled has the fields of [problemImage] and no method. A
// function from niceyaml.CustomUnmarshaler decodes it.
type problemPulled struct {
	Repo string `yaml:"repo"`
	Pull bool   `yaml:"pull"`
}

// problemJSON has the fields of [problemPulled] and an UnmarshalJSON
// method that accepts every value, which the decoder calls only under
// niceyaml.JSONUnmarshalers.
type problemJSON problemPulled

func (*problemJSON) UnmarshalJSON([]byte) error { return nil }

// decodePulled decodes a [problemPulled] as [problemImage] decodes
// itself, through decode.
func decodePulled(_ context.Context, p *problemPulled, decode func(any) error) error {
	var raw struct {
		Repo string `yaml:"repo"`
		Pull string `yaml:"pull"`
	}

	err := decode(&raw)
	if err != nil {
		return err
	}

	if raw.Repo == "" {
		return errRepoRequired
	}

	p.Repo, p.Pull = raw.Repo, raw.Pull == "always"

	return nil
}

// problemWrapped decodes itself through a second type with the same
// fields and wraps the error of that decode in errBadServer.
type problemWrapped struct {
	Name    string        `yaml:"name"`
	Timeout time.Duration `yaml:"timeout"`
}

func (w *problemWrapped) UnmarshalYAML(unmarshal func(any) error) error {
	type plain problemWrapped

	err := unmarshal((*plain)(w))
	if err != nil {
		return fmt.Errorf("%w: %w", errBadServer, err)
	}

	return nil
}

// problemLimits decodes itself through a second type with the same
// fields and puts text of its own in front of the error of that decode.
type problemLimits struct {
	CPU    int `yaml:"cpu"`
	Memory int `yaml:"memory"`
}

func (l *problemLimits) UnmarshalYAML(unmarshal func(any) error) error {
	type plain problemLimits

	err := unmarshal((*plain)(l))
	if err != nil {
		return fmt.Errorf("limits: %w", err)
	}

	return nil
}

// problemNotedLimits decodes itself through a second type with the same
// fields and wraps the error of that decode beside a sentinel of its own,
// with two %w verbs.
type problemNotedLimits struct {
	CPU    int `yaml:"cpu"`
	Memory int `yaml:"memory"`
}

func (l *problemNotedLimits) UnmarshalYAML(unmarshal func(any) error) error {
	type plain problemNotedLimits

	err := unmarshal((*plain)(l))
	if err != nil {
		return fmt.Errorf("limits: %w; %w", err, errLimitsNote)
	}

	return nil
}

// problemRepeatedLimits decodes itself through a second type with the
// same fields, and its message holds the error of its callback twice.
type problemRepeatedLimits struct {
	CPU    int `yaml:"cpu"`
	Memory int `yaml:"memory"`
}

func (l *problemRepeatedLimits) UnmarshalYAML(unmarshal func(any) error) error {
	type plain problemRepeatedLimits

	err := unmarshal((*plain)(l))
	if err != nil {
		//nolint:errorlint // The message repeats the error as text.
		return fmt.Errorf("limits %v: %w; %w", err, err, errLimitsNote)
	}

	return nil
}

// problemDefaulted decodes itself and refuses to start from the port that
// its type defaults set, so only a decode under those defaults fails for
// it.
type problemDefaulted struct {
	Port int `yaml:"port"`
}

func (p *problemDefaulted) UnmarshalYAML(unmarshal func(any) error) error {
	if p.Port == 7 {
		return errFromDefault
	}

	type plain problemDefaulted

	return unmarshal((*plain)(p))
}

// problemPorted decodes itself over the value it holds and requires a
// port, which a caller may set before the decode.
type problemPorted struct {
	Name string `yaml:"name"`
	Port int    `yaml:"port"`
}

func (p *problemPorted) UnmarshalYAML(unmarshal func(any) error) error {
	type plain problemPorted

	err := unmarshal((*plain)(p))
	if err != nil {
		return err
	}

	if p.Port == 0 {
		return errPortRequired
	}

	return nil
}

// problemInnerWarn decodes itself through a second type with the same
// fields, as [problemMirror] does. Each call first decodes a document of
// its own under [niceyaml.UnknownFieldsWarn] with its context.
type problemInnerWarn struct {
	A int `yaml:"a"`
}

func (w *problemInnerWarn) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	_, err := niceyaml.NewSourceFromString("a: 1\nb: 2\n", niceyaml.WithName("inner.yaml")).Decode[struct {
		A int `yaml:"a"`
	}](ctx, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn))
	if err != nil {
		return err
	}

	type plain problemInnerWarn

	return unmarshal((*plain)(w))
}

// callsKey is the context key of the [*problemCalls] of a decode.
type callsKey struct{}

// problemCalls is the state the unmarshalers of one decode share: the
// names [problemUnique] has seen, the calls [problemCounted] took, and a
// function that ends the context of the decode.
type problemCalls struct {
	seen   map[string]bool
	cancel context.CancelFunc
	count  int
}

// problemUnique decodes itself from text and rejects a name another
// value of the decode holds.
type problemUnique string

func (u *problemUnique) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	var name string

	err := unmarshal(&name)
	if err != nil {
		return err
	}

	calls, ok := ctx.Value(callsKey{}).(*problemCalls)
	if !ok {
		return nil
	}

	if calls.seen[name] {
		return fmt.Errorf("duplicate name %q", name)
	}

	calls.seen[name] = true
	*u = problemUnique(name)

	return nil
}

// problemUniqueText rejects a name another value of the decode holds, as
// [problemUnique] does, and has an UnmarshalText method too. The decoder
// finds its UnmarshalYAML method first and never calls the other.
type problemUniqueText string

func (u *problemUniqueText) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	return (*problemUnique)(u).UnmarshalYAML(ctx, unmarshal)
}

func (*problemUniqueText) UnmarshalText([]byte) error {
	return errBadServer
}

// uniqueTier decodes a [tier] in place of the UnmarshalText method of the
// type, as a function from niceyaml.CustomUnmarshaler does, and
// rejects a name another value of the decode holds.
func uniqueTier(ctx context.Context, _ *tier, decode func(any) error) error {
	calls, ok := ctx.Value(callsKey{}).(*problemCalls)
	if !ok {
		return nil
	}

	var name string

	err := decode(&name)
	if err != nil {
		return err
	}

	if calls.seen[name] {
		return fmt.Errorf("duplicate name %q", name)
	}

	calls.seen[name] = true

	return nil
}

// callCounter counts the calls of an unmarshaler that takes no context,
// under a name the unmarshaler gives each call. Every decode of the type
// shares the count, so one test alone decodes a type that counts in one.
type callCounter struct {
	calls map[string]int
	mu    sync.Mutex
}

// add counts one call under name and returns the calls counted under
// that name since the last take.
func (c *callCounter) add(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.calls == nil {
		c.calls = map[string]int{}
	}

	c.calls[name]++

	return c.calls[name]
}

// take returns the calls counted since the last take.
func (c *callCounter) take() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()

	calls := c.calls
	c.calls = nil

	return calls
}

// problemLevel decodes itself from text, takes "info" and "warn" alone,
// and counts its calls in levelCalls.
type problemLevel string

func (l *problemLevel) UnmarshalText(text []byte) error {
	level := string(text)

	levelCalls.add(level)

	if level != "info" && level != "warn" {
		return fmt.Errorf("unknown level %q", level)
	}

	*l = problemLevel(level)

	return nil
}

// problemOnce decodes itself from text, takes each text once, and panics
// when it gets a text again. It counts its calls in onceCalls.
type problemOnce string

func (o *problemOnce) UnmarshalText(text []byte) error {
	if onceCalls.add(string(text)) > 1 {
		panic("text decoded twice")
	}

	*o = problemOnce(text)

	return nil
}

// problemEither decodes itself from the text of a scalar. Under
// [niceyaml.JSONUnmarshalers], the decoder hands its UnmarshalJSON
// method a mapping or a sequence, and the method counts its calls in
// eitherCalls.
type problemEither struct{}

func (*problemEither) UnmarshalText([]byte) error {
	return nil
}

func (*problemEither) UnmarshalJSON([]byte) error {
	eitherCalls.add("json")

	return nil
}

// problemTextual has the methods of [problemEither] and counts no call,
// so several tests decode it at once.
type problemTextual struct{}

func (*problemTextual) UnmarshalText([]byte) error {
	return nil
}

func (*problemTextual) UnmarshalJSON([]byte) error {
	return nil
}

// problemPlaced decodes itself from text and reports an error that names
// a position already.
type problemPlaced string

func (*problemPlaced) UnmarshalText([]byte) error {
	return niceyaml.Invalid(errBadServer, niceyaml.AtPosition(position.New(0, 0)))
}

// problemCounted decodes itself from any mapping and counts its calls.
type problemCounted struct {
	Name string
}

func (c *problemCounted) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	if calls, ok := ctx.Value(callsKey{}).(*problemCalls); ok {
		calls.count++
	}

	var raw struct {
		Name string `yaml:"name"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	c.Name = raw.Name

	return nil
}

// fallbackValue decodes a mapping into a struct with an int field a. When
// that call fails, it drops the error and decodes the mapping into a map.
type fallbackValue struct {
	M map[string]string
}

func (f *fallbackValue) UnmarshalYAML(unmarshal func(any) error) error {
	var strict struct {
		A int `yaml:"a"`
	}

	err := unmarshal(&strict)
	if err == nil {
		return nil
	}

	return unmarshal(&f.M)
}

// problemMirror decodes itself through a second type with the same
// fields, so the decoder checks those fields, and counts its calls.
type problemMirror struct {
	A int `yaml:"a"`
	B int `yaml:"b"`
	C int `yaml:"c"`
}

func (m *problemMirror) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	if calls, ok := ctx.Value(callsKey{}).(*problemCalls); ok {
		calls.count++
	}

	type plain problemMirror

	return unmarshal((*plain)(m))
}

// problemWarner decodes itself through a second type with the same
// fields, as [problemMirror] does. Each call hands a warning to its
// context from a Source of its own, so a collector keeps the warning of
// every call. A negative A fails the call with an error that does not
// carry a token.
type problemWarner struct {
	A int `yaml:"a"`
}

func (w *problemWarner) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	doc, err := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("inner.yaml")).Document()
	if err != nil {
		return err
	}

	doc.Warn(ctx, niceyaml.NewWarning("a is deprecated"))

	type plain problemWarner

	err = unmarshal((*plain)(w))
	if err != nil {
		return err
	}

	if w.A < 0 {
		return errNegativeA
	}

	return nil
}

// problemWarned holds a [problemWarner] beside a port that the decoder
// can reject.
type problemWarned struct {
	Self problemWarner `yaml:"self"`
	Port int           `yaml:"port"`
}

// problemWarnerKey decodes itself from a string, and each call hands a
// warning to its context, as [problemWarner] does.
type problemWarnerKey string

func (k *problemWarnerKey) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	doc, err := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("inner.yaml")).Document()
	if err != nil {
		return err
	}

	doc.Warn(ctx, niceyaml.NewWarning("a is deprecated"))

	return unmarshal((*string)(k))
}

// problemWarnerInline holds a map of [problemWarnerKey] keys inline beside
// a port.
type problemWarnerInline struct {
	Extra map[problemWarnerKey]int `yaml:",inline"`
	Port  int                      `yaml:"port"`
}

// problemModeWarner decodes itself as [problemWarner] does, and each call
// warns with the mode that it ends with.
type problemModeWarner struct {
	Mode string `yaml:"mode"`
}

func (w *problemModeWarner) UnmarshalYAML(ctx context.Context, unmarshal func(any) error) error {
	type plain problemModeWarner

	err := unmarshal((*plain)(w))
	if err != nil {
		return err
	}

	doc, err := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("inner.yaml")).Document()
	if err != nil {
		return err
	}

	doc.Warn(ctx, niceyaml.NewWarning(fmt.Sprintf("mode %q", w.Mode)))

	return nil
}

// problemValid validates itself and passes, so the self-validation walk
// names the path of each one.
type problemValid struct {
	Port int `yaml:"port"`
}

func (problemValid) Validate() error {
	return nil
}

// problemEnding decodes itself from any value and ends the context of
// the decode.
type problemEnding struct{}

func (*problemEnding) UnmarshalYAML(ctx context.Context, _ func(any) error) error {
	if calls, ok := ctx.Value(callsKey{}).(*problemCalls); ok {
		calls.cancel()
	}

	return nil
}

// problemEnded ends the context of the decode that [problemCalls] holds
// and returns the error of that context.
type problemEnded struct{}

func (*problemEnded) UnmarshalYAML(ctx context.Context, _ func(any) error) error {
	if calls, ok := ctx.Value(callsKey{}).(*problemCalls); ok {
		calls.cancel()
	}

	return ctx.Err() //nolint:wrapcheck // The test needs the error of the context as it is.
}

// problemEndingText decodes itself from text. It counts its calls by text
// in endingCalls. Each call after the first for a text ends the context
// that textEndings holds for that text.
type problemEndingText string

func (e *problemEndingText) UnmarshalText(text []byte) error {
	if endingCalls.add(string(text)) > 1 {
		if v, ok := textEndings.Load(string(text)); ok {
			if cancel, ok := v.(context.CancelFunc); ok {
				cancel()
			}
		}
	}

	*e = problemEndingText(text)

	return nil
}

// problemNested decodes itself with a decode of its text as a source of
// its own, which rejects unknown fields, and returns the error of that
// decode as that source bound it.
type problemNested struct{}

func (*problemNested) UnmarshalYAML(ctx context.Context, data []byte) error {
	source := niceyaml.NewSourceFromString(string(data), niceyaml.WithName("inner.yaml"))

	_, err := source.Decode[struct {
		Port int `yaml:"port"`
	}](ctx, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))

	return err
}

// problemLocated decodes itself from a word and returns the error the
// word names, located as an unmarshaler locates its own error. The
// decoder hands it the node of its value, and the token of that node
// gives the position of the word. It panics for the word "panic" and
// accepts a word it does not know.
type problemLocated struct{}

func (*problemLocated) UnmarshalYAML(ctx context.Context, node ast.Node) error {
	tk := node.GetToken()
	at := position.NewFromToken(tk)
	port := paths.Doc().Child("port")

	switch tk.Value {
	case "plain":
		return errBadServer

	case "position":
		return niceyaml.Invalid(errBadServer, niceyaml.AtPosition(at))

	case "range":
		end := position.New(at.Line, at.Col+len(tk.Value))

		return niceyaml.Invalid(errBadServer, niceyaml.AtRange(position.NewRange(at, end)))

	case "far":
		far := position.New(at.Line+100, at.Col)

		return niceyaml.Invalid(errBadServer, niceyaml.AtRange(position.NewRange(far, far)))

	case "path":
		return niceyaml.Invalid(errBadServer, niceyaml.AtPath(port))

	case "absent":
		return niceyaml.Invalid(errBadServer, niceyaml.AtPath(paths.Doc().Child("absent")))

	case "wildcard":
		return niceyaml.Invalid(errBadServer, niceyaml.AtPath(port.ChildAll()))

	case "unplaced":
		//nolint:wrapcheck // The test checks where a decode places the result as it is.
		return niceyaml.BindValue(niceyaml.Invalid(errBadServer, niceyaml.AtPath(port)))

	case "ambiguous":
		// The keys 1 and "1" share a path, and the rate under the first
		// has no limit.
		//nolint:wrapcheck // The test checks where a decode places the result as it is.
		return niceyaml.SelfValidateValue(ctx, map[any]layerRate{1: {}, "1": {Limit: 1}})

	case "elsewhere":
		inner := niceyaml.NewSourceFromString("port: 1\n", niceyaml.WithName("inner.yaml"))

		return inner.Bind(niceyaml.Invalid(errBadServer, niceyaml.AtPath(port)))

	case "panic":
		panic(errBadServer)

	default:
		return nil
	}
}

// problemTimed is the target of a document whose first rejection names no
// token. The decoder reads the fields in the order below. It thus rejects
// a value that reports its own error, a timeout, or a tier ahead of the
// port, and it rejects the port at a token.
type problemTimed struct {
	Own     problemLocated `yaml:"own"`
	Timeout time.Duration  `yaml:"timeout"`
	Tier    tier           `yaml:"tier"`
	Port    uint16         `yaml:"port"`
}

// decodeRows returns what a report reads from err, the error of a decode
// of doc, as one row for each node of its [niceyaml.ErrorTree]. A row
// holds the name of the source, the text and the message of the node,
// its path, its position, and its range. It also says whether the node
// has a path and a position, is bound to doc, matches
// [niceyaml.ErrDecode], and blames the document.
func decodeRows(doc *niceyaml.Node, err error) []string {
	var rows []string

	for node := range niceyaml.NewErrorTree(err).All() {
		path, pathed := node.Path()
		pos, located := node.Bound.Position()
		rng, _ := node.Bound.Range()
		bound, _ := node.Bound.Node()

		rows = append(rows, fmt.Sprintf(
			"%s | %s | %s | %s %t | %s %s %t | bound=%t decode=%t invalid=%t",
			node.Bound.Source().Name(), node.Label(), node.Message(), path, pathed, pos, rng, located,
			bound == doc, errors.Is(node.Err, niceyaml.ErrDecode), node.IsInvalid(),
		))
	}

	return rows
}

// problemDeep holds itself, for a document nested many levels deep.
type problemDeep struct {
	C *problemDeep `yaml:"c"`
	V int          `yaml:"v"`
}

// deepDocument returns a flow mapping nested depth levels deep, whose
// innermost mapping holds a value no integer field takes.
func deepDocument(depth int) string {
	return strings.Repeat("{c: ", depth) + "{v: bad}" + strings.Repeat("}", depth) + "\n"
}

// requireInvalid checks that the document is at fault for err, the error
// of a decode, and for each of its problems, of which it holds count.
func requireInvalid(t *testing.T, err error, count int) {
	t.Helper()

	require.True(t, niceyaml.IsInvalid(err))

	found := 0

	for problem := range niceyaml.NewErrorTree(err).Problems() {
		require.True(t, problem.IsInvalid(), problem.Label())

		found++
	}

	require.Equal(t, count, found)
}

// requireRejected checks that err, the error of a decode, reads want and
// matches [niceyaml.ErrDecode], and that the document is at fault for
// each problem want lists.
func requireRejected(t *testing.T, err error, want string) {
	t.Helper()

	require.EqualError(t, err, want)
	require.ErrorIs(t, err, niceyaml.ErrDecode)
	requireInvalid(t, err, max(strings.Count(want, "\n"), 1))
}

// requireDecodeProblem checks that problem, a problem of the error of a
// decode, matches [niceyaml.ErrDecode] and resolves its path. It returns
// the path and the position the problem reports.
func requireDecodeProblem(t *testing.T, problem niceyaml.ErrorTree) (paths.Path, position.Position) {
	t.Helper()

	require.ErrorIs(t, problem.Err, niceyaml.ErrDecode)
	require.NoError(t, problem.Bound.Unresolved())

	return yamltest.PathOf(t, problem), yamltest.PositionOf(t, problem)
}

func TestSource_Decode_Problems(t *testing.T) {
	t.Parallel()

	// A user fixed one report for each run of this document: the timeout,
	// then the port, then the unknown field.
	source := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"replcas: 3",
			"timeout: soon",
			"servers:",
			"  - port: http",
			"  - port: 80",
		),
		niceyaml.WithName("app.yaml"),
	)

	_, err := source.Decode[problemConfig](t.Context(), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
	requireRejected(t, err, stringtest.JoinLF(
		"app.yaml: 3 problems",
		`app.yaml:1:1: $.replcas~: unknown field "replcas"`,
		"app.yaml:2:10: $.timeout: expected integer, got string",
		"app.yaml:4:11: $.servers[0].port: expected integer, got string",
	))

	assert.Equal(t, stringtest.JoinLF(
		"app.yaml: 3 problems",
		`|-- 1:1: $.replcas~: unknown field "replcas"`,
		"|-- 2:10: $.timeout: expected integer, got string",
		"`-- 4:11: $.servers[0].port: expected integer, got string",
		"",
		"   1 | replcas: 3",
		`     | ^^^^^^^ unknown field "replcas"`,
		"   2 | timeout: soon",
		"     |          ^^^^ expected integer, got string",
		"     | ...",
		"   4 |   - port: http",
		"     |           ^^^^ expected integer, got string",
	), niceyaml.FormatError(err, niceyaml.WithContextLines(0)))

	srcErr := yamltest.RequireSourceError(t, err)

	// The summary counts the problems and points at none.
	_, ok := srcErr.Position()
	assert.False(t, ok)

	_, ok = srcErr.Path()
	assert.False(t, ok)

	problems := yamltest.ProblemsOf(srcErr)
	require.Len(t, problems, 3)

	want := []struct {
		path string
		pos  position.Position
	}{
		{path: "$.replcas~", pos: position.New(0, 0)},
		{path: "$.timeout", pos: position.New(1, 9)},
		{path: "$.servers[0].port", pos: position.New(3, 10)},
	}

	for i, problem := range problems {
		path, pos := requireDecodeProblem(t, problem)
		assert.Equal(t, want[i].path, path.String())
		assert.Equal(t, want[i].pos, pos)
	}

	// Each problem holds the rejection the decoder returned for it.
	var unknown *yaml.UnknownFieldError

	require.ErrorAs(t, problems[0].Err, &unknown)
	assert.Equal(t, "replcas", unknown.Token.Value)

	for i, value := range []string{"soon", "http"} {
		var mismatch *yaml.TypeError

		require.ErrorAs(t, problems[i+1].Err, &mismatch)
		assert.Equal(t, value, mismatch.Token.Value)
	}
}

func TestDocument_Decode_Problems(t *testing.T) {
	t.Parallel()

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	tcs := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
		input  string
		want   string
		scope  paths.Path
	}{
		// One problem comes back as the error itself, with no summary.
		"one problem": {
			decode: decodeAs[problemConfig](),
			input:  "timeout: soon\nreplicas: 3\n",
			want:   "1:10: $.timeout: expected integer, got string",
		},
		"one unknown field": {
			decode: decodeAs[problemConfig](strict),
			input:  "tmeout: 1\n",
			want:   `1:1: $.tmeout~: unknown field "tmeout"`,
		},
		// The rows come in the order of the source, whatever order the
		// target declares its fields in.
		"scalars of the wrong kind": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"timeout: soon",
				"replicas: 1.5x",
				"servers:",
				"  - port: http",
				"  - name: [a]",
				"labels: {a: x, b: 2, c: y}",
			),
			want: stringtest.JoinLF(
				"6 problems",
				"1:10: $.timeout: expected integer, got string",
				"2:11: $.replicas: expected integer, got string",
				"4:11: $.servers[0].port: expected integer, got string",
				"5:5: $.servers[1].name: expected string, got sequence",
				"6:13: $.labels.a: expected integer, got string",
				"6:25: $.labels.c: expected integer, got string",
			),
		},
		// A mapping or a sequence where the target takes another kind is
		// one problem, and the walk reads nothing below it.
		"mappings and sequences of the wrong kind": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"timeout: {a: soon}",
				"replicas: [x, y]",
				"servers:",
				"  - a",
				"  - [b]",
				"labels: [c]",
			),
			want: stringtest.JoinLF(
				"5 problems",
				"1:1: $.timeout: expected integer, got mapping",
				"2:1: $.replicas: expected integer, got sequence",
				"4:5: $.servers[0]: expected mapping, got string",
				"5:3: $.servers[1]: expected mapping, got sequence",
				"6:1: $.labels: expected mapping, got sequence",
			),
		},
		"numbers out of range": {
			decode: decodeAs[struct {
				Small int8   `yaml:"small"`
				Wide  uint16 `yaml:"wide"`
				Count uint   `yaml:"count"`
			}](),
			input: stringtest.LinesLF(
				"small: 300",
				"wide: 70000",
				"count: -1",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:8: $.small: expected integer from -128 to 127, got 300",
				"2:7: $.wide: expected integer from 0 to 65535, got 70000",
				"3:8: $.count: expected integer from 0 to 18446744073709551615, got -1",
			),
		},
		// The decoder parses a duration itself and reports the error of
		// the parse with no token.
		"durations": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"servers:",
				"  - {name: a, timeout: soon}",
				`  - {name: b, timeout: "5"}`,
				"  - {name: c, timeout: 5}",
				"  - {name: d, timeout: [1]}",
				"replicas: x",
			),
			want: stringtest.JoinLF(
				"5 problems",
				`2:24: $.servers[0].timeout: time: invalid duration "soon"`,
				`3:24: $.servers[1].timeout: time: missing unit in duration "5"`,
				"4:24: $.servers[2].timeout: expected duration, got integer",
				"5:15: $.servers[3].timeout: expected duration, got sequence",
				"6:11: $.replicas: expected integer, got string",
			),
		},
		// The decoder rejects text that is no timestamp and a value of
		// another kind.
		"timestamps": {
			decode: decodeAs[struct {
				When  time.Time `yaml:"when"`
				Until time.Time `yaml:"until"`
				N     int       `yaml:"n"`
			}](),
			input: stringtest.LinesLF(
				"when: later",
				"until: 5",
				"n: x",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:7: $.when: expected timestamp, got string",
				"2:8: $.until: expected timestamp, got integer",
				"3:4: $.n: expected integer, got string",
			),
		},
		"unknown fields beside values": {
			decode: decodeAs[problemConfig](strict),
			input: stringtest.LinesLF(
				"timeout: soon",
				"servers:",
				"  - {name: a, timeout: soon, prt: 1}",
				"labels: {a: x}",
				"replcas: 2",
			),
			want: stringtest.JoinLF(
				"5 problems",
				"1:10: $.timeout: expected integer, got string",
				`3:24: $.servers[0].timeout: time: invalid duration "soon"`,
				`3:30: $.servers[0].prt~: unknown field "prt"`,
				"4:13: $.labels.a: expected integer, got string",
				`5:1: $.replcas~: unknown field "replcas"`,
			),
		},
		// The decoder reads nothing from a null, so a null is no problem
		// for any type.
		"nulls": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"timeout: soon",
				"replicas: ~",
				"servers:",
				"  - ~",
				"  - {port: ~, timeout: null}",
				"labels: {a: ~}",
			),
			want: "1:10: $.timeout: expected integer, got string",
		},
		"pointers and arrays": {
			decode: decodeAs[struct {
				P   *int           `yaml:"p"`
				PS  *problemServer `yaml:"ps"`
				PP  **int          `yaml:"pp"`
				Arr [2]int         `yaml:"arr"`
			}](),
			input: stringtest.LinesLF(
				"p: x",
				"ps: {port: y}",
				"pp: z",
				"arr: [1, w]",
			),
			want: stringtest.JoinLF(
				"4 problems",
				"1:4: $.p: expected integer, got string",
				"2:12: $.ps.port: expected integer, got string",
				"3:5: $.pp: expected integer, got string",
				"4:10: $.arr[1]: expected integer, got string",
			),
		},
		// The decoder fills an interface with any value, so no value
		// below one is a problem.
		"values below an interface": {
			decode: decodeAs[struct {
				A any            `yaml:"a"`
				M map[string]any `yaml:"m"`
				L []any          `yaml:"l"`
				N int            `yaml:"n"`
			}](),
			input: stringtest.LinesLF(
				"a: {port: [http]}",
				"m: {k: {port: http}}",
				"l: [x, {y: z}]",
				"n: w",
			),
			want: "4:4: $.n: expected integer, got string",
		},
		// The fields of an inline struct read the mapping of the struct
		// that holds it.
		"inline struct": {
			decode: decodeAs[struct {
				Name         string `yaml:"name"`
				StrictNested `yaml:",inline"`
			}](),
			input: stringtest.LinesLF(
				"c: x",
				"d: y",
				"name: [n]",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:4: $.c: expected integer, got string",
				"2:4: $.d: expected integer, got string",
				"3:1: $.name: expected string, got sequence",
			),
		},
		// The decoder hands an inline map every entry of the mapping, so
		// it rejects both x and y beside the fields of the struct.
		"inline map": {
			decode: decodeAs[struct {
				Rest map[string]int `yaml:",inline"`
				A    bool           `yaml:"a"`
				B    bool           `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"x: bad",
				"a: 1",
				"y: worse",
				"b: 2",
			),
			want: stringtest.JoinLF(
				"4 problems",
				"1:4: $.x: expected integer, got string",
				"2:4: $.a: expected boolean, got integer",
				"3:4: $.y: expected integer, got string",
				"4:4: $.b: expected boolean, got integer",
			),
		},
		// The anchor defines a string that a field of its own reads. The
		// alias and the merge key read it as an integer, and each names
		// the path of its use.
		"value inside an anchor that an alias and a merge key read": {
			decode: decodeAs[struct {
				Defaults struct {
					Open string `yaml:"open"`
				} `yaml:"defaults"`
				Hours problemHours `yaml:"hours"`
				Late  problemHours `yaml:"late"`
			}](),
			input: stringtest.LinesLF(
				"defaults: &b {open: nine}",
				"hours: *b",
				"late: {<<: *b}",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:21: $.hours.open: expected integer, got string",
				"1:21: $.late.open: expected integer, got string",
			),
		},
		// The read at the anchor itself is a use too.
		"value inside an anchor that the anchor and two aliases read": {
			decode: decodeAs[struct {
				Defaults problemHours `yaml:"defaults"`
				Hours    problemHours `yaml:"hours"`
				Late     problemHours `yaml:"late"`
			}](),
			input: stringtest.LinesLF(
				"defaults: &b {open: nine}",
				"hours: *b",
				"late: *b",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:21: $.defaults.open: expected integer, got string",
				"1:21: $.hours.open: expected integer, got string",
				"1:21: $.late.open: expected integer, got string",
			),
		},
		// The decode of the Node at the alias reports the path inside its
		// scope.
		"scoped decode of an alias": {
			decode: decodeAs[problemHours](),
			input: stringtest.LinesLF(
				"defaults: &b {open: nine}",
				"hours: *b",
			),
			scope: paths.MustParse("$.hours"),
			want:  "1:21: $.hours.open: expected integer, got string",
		},
		// Each alias that reads a value is a use of its own, so a value
		// that several aliases read is a problem for each, at the place
		// the anchor defines it.
		"value several aliases read": {
			decode: decodeAs[struct {
				A int `yaml:"a"`
				B int `yaml:"b"`
				C int `yaml:"c"`
				D int `yaml:"d"`
			}](),
			input: stringtest.LinesLF(
				"a: &x soon",
				"b: *x",
				"c: *x",
				"d: bad",
			),
			want: stringtest.JoinLF(
				"4 problems",
				"1:7: $.a: expected integer, got string",
				"1:7: $.b: expected integer, got string",
				"1:7: $.c: expected integer, got string",
				"4:4: $.d: expected integer, got string",
			),
		},
		// The error of a parse has no token, so it takes the path of the
		// value that reads it, and each alias reads the duration anew.
		"duration several aliases read": {
			decode: decodeAs[struct {
				A any           `yaml:"a"`
				B time.Duration `yaml:"b"`
				C time.Duration `yaml:"c"`
				D int           `yaml:"d"`
			}](),
			input: stringtest.LinesLF(
				"a: &x soon",
				"b: *x",
				"c: *x",
				"d: bad",
			),
			want: stringtest.JoinLF(
				"3 problems",
				`2:4: $.b: time: invalid duration "soon"`,
				`3:4: $.c: time: invalid duration "soon"`,
				"4:4: $.d: expected integer, got string",
			),
		},
		// The decoder rejects the first use with an error that has no
		// token. The second use fails at the same text, and it reports a
		// problem of its own.
		"duration inside an anchor that two aliases read": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Timeout time.Duration `yaml:"timeout"`
				} `yaml:"a"`
				B struct {
					Timeout time.Duration `yaml:"timeout"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {timeout: soon}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				`1:17: $.a.timeout: time: invalid duration "soon"`,
				`1:17: $.b.timeout: time: invalid duration "soon"`,
			),
		},
		// An UnmarshalText method returns an error with no token, as a
		// duration parse does.
		"text that two aliases hand to an UnmarshalText method": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Open methodLevel `yaml:"open"`
				} `yaml:"a"`
				B struct {
					Open methodLevel `yaml:"open"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: soon}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.a.open: the decoder called the method",
				"1:14: $.b.open: the decoder called the method",
			),
		},
		// The decoder rejects the first use as a duration, with no token.
		// The second use reads the value as an integer, which fails the
		// other way.
		"duration and integer inside an anchor that two aliases read": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				B struct {
					Open time.Duration `yaml:"open"`
				} `yaml:"b"`
				A problemHours `yaml:"a"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: soon}",
				"b: *d",
				"a: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				`1:14: $.b.open: time: invalid duration "soon"`,
				"1:14: $.a.open: expected integer, got string",
			),
		},
		// Two uses reject one value in different ways, and each reports
		// its own rejection.
		"value inside an anchor that two aliases reject differently": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Open int8 `yaml:"open"`
				} `yaml:"a"`
				B struct {
					Open bool `yaml:"open"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: 300}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.a.open: expected integer from -128 to 127, got 300",
				"1:14: $.b.open: expected boolean, got integer",
			),
		},
		// The two uses reject one value with the same error type but read
		// it as different Go types, and each reports its own rejection.
		"value inside an anchor that two aliases read as integer and boolean": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Open int `yaml:"open"`
				} `yaml:"a"`
				B struct {
					Open bool `yaml:"open"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: abc}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.a.open: expected integer, got string",
				"1:14: $.b.open: expected boolean, got string",
			),
		},
		"value inside an anchor that two aliases read as integer and float": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Open int `yaml:"open"`
				} `yaml:"a"`
				B struct {
					Open float64 `yaml:"open"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: abc}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.a.open: expected integer, got string",
				"1:14: $.b.open: expected float, got string",
			),
		},
		"value inside an anchor that two aliases read as int8 and uint8": {
			decode: decodeAs[struct {
				D any `yaml:"d"`
				A struct {
					Open int8 `yaml:"open"`
				} `yaml:"a"`
				B struct {
					Open uint8 `yaml:"open"`
				} `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"d: &d {open: 300}",
				"a: *d",
				"b: *d",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.a.open: expected integer from -128 to 127, got 300",
				"1:14: $.b.open: expected integer from 0 to 255, got 300",
			),
		},
		// Two servers read the port and the timeout of one anchor, one
		// through an alias and one through a merge key. Each server is a
		// use of its own, with a problem for each value.
		"values a merge key brings in": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"base: &b {port: http, timeout: soon}",
				"servers:",
				"  - *b",
				"  - {<<: *b, name: [a]}",
				"labels: {j: y, <<: {k: x}}",
				"replicas: z",
			),
			want: stringtest.JoinLF(
				"8 problems",
				"1:17: $.servers[0].port: expected integer, got string",
				"1:17: $.servers[1].port: expected integer, got string",
				`1:32: $.servers[0].timeout: time: invalid duration "soon"`,
				`1:32: $.servers[1].timeout: time: invalid duration "soon"`,
				"4:14: $.servers[1].name: expected string, got sequence",
				"5:13: $.labels.j: expected integer, got string",
				"5:24: $.labels.k: expected integer, got string",
				"6:11: $.replicas: expected integer, got string",
			),
		},
		// The decoder leaves out what the merge key brings in for a
		// struct that ignores merge keys, so b is no problem.
		"struct that ignores merge keys": {
			decode: decodeAs[struct {
				Defs *StrictBase   `yaml:"defs"`
				V    strictAliased `yaml:"v"`
			}](),
			input: stringtest.LinesLF(
				"v:",
				"  <<: {b: bad, in: {a: worse}}",
				"  in: {b: x}",
			),
			want: "3:11: $.v.in.b: expected integer, got string",
		},
		// A struct reads each mapping of a sequence of sources, so a
		// field that a source sets is a problem beside a field of the
		// mapping itself.
		"struct with a sequence of sources": {
			decode: decodeAs[struct {
				V strictInner `yaml:"v"`
				N int         `yaml:"n"`
			}](),
			input: stringtest.LinesLF(
				"v:",
				"  <<: [{a: x}]",
				"  b: bad",
				"n: z",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"2:12: $.v.a: expected integer, got string",
				"3:6: $.v.b: expected integer, got string",
				"4:4: $.n: expected integer, got string",
			),
		},
		// The decoder decodes no field from a mapping that holds a key it
		// does not read as a string, and takes no entry from one that a
		// merge key brings in.
		"mappings with a key that is no string": {
			decode: decodeAs[struct {
				V strictInner `yaml:"v"`
				W strictInner `yaml:"w"`
				N int         `yaml:"n"`
			}](),
			input: stringtest.LinesLF(
				"v:",
				"  1: q",
				"  a: bad",
				"w:",
				"  <<: {true: q, a: bad}",
				"  b: worse",
				"n: z",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"6:6: $.w.b: expected integer, got string",
				"7:4: $.n: expected integer, got string",
			),
		},
		// The decoder holds the value of an anchor and assigns it to the
		// target of an alias that takes it, so the alias passes where
		// the value alone does not decode.
		"alias to a value the decoder assigns": {
			decode: decodeAs[struct {
				Defs any      `yaml:"defs"`
				L    [][]byte `yaml:"l"`
				X    []byte   `yaml:"x"`
				N    int      `yaml:"n"`
			}](),
			input: stringtest.LinesLF(
				"defs: {a: &a !!binary aGk=}",
				"l: [*a, *a]",
				"x: *a",
				"n: z",
			),
			want: "4:4: $.n: expected integer, got string",
		},
		// The decoder rejects a tag that does not convert its value
		// before it decodes any value, so the other values do not report.
		"tag that does not convert its value": {
			decode: decodeAs[problemConfig](),
			input:  "timeout: !!bool maybe\nreplicas: x\n",
			want:   `1:17: $.timeout: cannot convert "maybe" to boolean`,
		},
		// The paths read from the root of the document, and a value that
		// a merge key brings in from outside the scope reports the path
		// inside it.
		"scoped decode": {
			decode: decodeAs[problemServer](),
			input: stringtest.LinesLF(
				"base: &b {port: http}",
				"servers:",
				"  - {name: a, port: 1}",
				"  - {<<: *b, name: [b], timeout: soon}",
			),
			scope: paths.MustParse("$.servers[1]"),
			want: stringtest.JoinLF(
				"3 problems",
				"1:17: $.servers[1].port: expected integer, got string",
				"4:14: $.servers[1].name: expected string, got sequence",
				`4:34: $.servers[1].timeout: time: invalid duration "soon"`,
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The second decode reads a source with a reference document,
			// and the report stays the same.
			for i := range 2 {
				var srcOpts []niceyaml.SourceOption

				if i%2 == 1 {
					srcOpts = append(srcOpts, yamltest.References(stringtest.LinesLF(
						"a: &a 2",
						"b: &b {port: 1}",
						"x: &x 1",
					)))
				}

				node := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, srcOpts...), tc.scope)

				err := tc.decode(t.Context(), node)
				requireRejected(t, err, tc.want)

				srcErr := yamltest.RequireSourceError(t, err)
				assert.Same(t, node, yamltest.BoundNode(t, srcErr))

				rows := strings.Count(tc.want, "\n")

				// One problem points at its value, and a summary at none.
				_, ok := srcErr.Position()
				assert.Equal(t, rows == 0, ok)

				_, ok = srcErr.Path()
				assert.Equal(t, rows == 0, ok)

				problems := yamltest.ProblemsOf(srcErr)
				require.Len(t, problems, rows)

				for _, problem := range problems {
					requireDecodeProblem(t, problem)
				}
			}
		})
	}

	t.Run("problem of a later document", func(t *testing.T) {
		t.Parallel()

		// A problem of a later document keeps its line in the file.
		docs := yamltest.Documents(t, niceyaml.NewSourceFromString(
			stringtest.LinesLF(
				"replicas: 1",
				"---",
				"replicas: x",
				"timeout: soon",
			),
			niceyaml.WithName("app.yaml"),
		), 2)

		var cfg problemConfig

		err := docs[1].DecodeInto(t.Context(), &cfg)
		require.EqualError(t, err, stringtest.JoinLF(
			"app.yaml:2: document 2: 2 problems",
			"app.yaml:3:11: $.replicas: expected integer, got string",
			"app.yaml:4:10: $.timeout: expected integer, got string",
		))
	})

	t.Run("value the caller filled", func(t *testing.T) {
		t.Parallel()

		// The decode fills the server over the port the caller set, so the
		// check for a port passes. No second decode of the server into a new
		// value runs that check without the port.
		cfg := struct {
			Server  problemPorted `yaml:"server"`
			Timeout int           `yaml:"timeout"`
		}{Server: problemPorted{Port: 8080}}

		err := yamltest.FirstDocument(t, "timeout: soon\nserver: {name: a}\n").DecodeInto(t.Context(), &cfg)
		require.EqualError(t, err, "1:10: $.timeout: expected integer, got string")
		require.NotErrorIs(t, err, errPortRequired)
	})

	t.Run("document nested deep", func(t *testing.T) {
		t.Parallel()

		// The decoder reads each level once, so it decodes a document
		// nested this deep in one pass.
		const depth = 4000

		_, err := yamltest.FirstDocument(t, deepDocument(depth), niceyaml.WithDepthLimit(niceyaml.NoLimit)).Decode[problemDeep](
			t.Context(),
		)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)
		assert.Empty(t, yamltest.ProblemsOf(srcErr))
		assert.Equal(t, "expected integer, got string", srcErr.Message())
		assert.Equal(t, "$"+strings.Repeat(".c", depth)+".v", yamltest.PathOf(t, srcErr).String())
	})

	t.Run("many problems", func(t *testing.T) {
		t.Parallel()

		// The report holds every problem, and the message lists the first of
		// them and counts the rest.
		const servers = 500

		_, err := yamltest.FirstDocument(t, "servers:\n"+strings.Repeat("  - port: http\n", servers)).
			Decode[problemConfig](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)
		require.Len(t, yamltest.ProblemsOf(srcErr), servers)

		lines := strings.Split(err.Error(), "\n")
		require.Len(t, lines, niceyaml.ErrorListLimit+2)
		assert.Equal(t, "500 problems", lines[0])
		assert.Equal(t, "2:11: $.servers[0].port: expected integer, got string", lines[1])
		assert.Equal(t, "and 490 more", lines[len(lines)-1])
	})
}

func TestDocument_Decode_Problems_Unmarshalers(t *testing.T) {
	t.Parallel()

	custom := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodePulled))

	// The documents several cases share. Each holds replicas no integer
	// field takes. The image of the first lacks the repo its unmarshalers
	// require, the image of the second passes them, and the image of the
	// third holds a repo no string field takes.
	const (
		noRepo   = "image: {pull: always}\nreplicas: x\n"
		withRepo = "replicas: x\nimage: {repo: r, pull: always}\n"
		listRepo = "replicas: x\nimage: {repo: [r], pull: always}\n"
	)

	tcs := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
		is     error
		input  string
		want   string
		// The problems of the report, when a heading takes a row of want.
		problems int
	}{
		// The unmarshaler reads pull as text, so the boolean field of
		// the type is no problem, and its own error stays the report.
		"unmarshaler whose fields do not mirror the document": {
			decode: decodeAs[problemImaged[problemImage]](),
			input:  "image: {pull: always}\n",
			is:     errRepoRequired,
			want:   "1:1: $.image: repo is required",
		},
		"unmarshaler error beside a value": {
			decode: decodeAs[problemImaged[problemImage]](),
			input:  noRepo,
			is:     errRepoRequired,
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.image: repo is required",
				"2:11: $.replicas: expected integer, got string",
			),
		},
		// The unmarshaler names a field of its value, and the report
		// holds the error at that field beside the other problem.
		"unmarshaler error at a path of its own beside a value": {
			decode: decodeAs[struct {
				Spans    []span `yaml:"spans"`
				Replicas int    `yaml:"replicas"`
			}](),
			input: stringtest.LinesLF(
				"spans:",
				"  - {from: 9, to: 3}",
				"replicas: x",
			),
			is: errSpan,
			want: stringtest.JoinLF(
				"2 problems",
				"2:19: $.spans[0].to: to is below from",
				"3:11: $.replicas: expected integer, got string",
			),
		},
		// Each element of an array binds at its own index, after an
		// element that does not decode too.
		"unmarshaler errors in an array": {
			decode: decodeAs[struct {
				Pair [3]time.Duration `yaml:"pair"`
			}](),
			input: "pair: [a, soon, later]\n",
			want: stringtest.JoinLF(
				"3 problems",
				`1:8: $.pair[0]: time: invalid duration "a"`,
				`1:11: $.pair[1]: time: invalid duration "soon"`,
				`1:17: $.pair[2]: time: invalid duration "later"`,
			),
		},
		// The unmarshaler recovers a panic below its callback, so its
		// error binds at its own value, and the problems after it bind at
		// their own paths.
		"unmarshaler that recovers a panic of its callback": {
			decode: decodeAs[struct {
				G problemGuard  `yaml:"g"`
				N int           `yaml:"n"`
				T time.Duration `yaml:"t"`
			}](),
			input: "g: {deep: {p: x}}\nn: y\nt: soon\n",
			is:    errGuarded,
			want: stringtest.JoinLF(
				"3 problems",
				"1:1: $.g: guarded",
				"2:4: $.n: expected integer, got string",
				`3:4: $.t: time: invalid duration "soon"`,
			),
		},
		"value beside an unmarshaler that passes": {
			decode: decodeAs[problemImaged[problemImage]](),
			input:  withRepo,
			want:   "1:11: $.replicas: expected integer, got string",
		},
		// The option names the type its function decodes, so the error
		// of the function binds at the value, beside the other problem.
		"custom unmarshaler function": {
			decode: decodeAs[problemImaged[problemPulled]](custom),
			input:  noRepo,
			is:     errRepoRequired,
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.image: repo is required",
				"2:11: $.replicas: expected integer, got string",
			),
		},
		// The decoder leaves the image to the function, which takes pull
		// as text, so the boolean field of the type is no problem.
		"value beside a custom unmarshaler function that passes": {
			decode: decodeAs[problemImaged[problemPulled]](custom),
			input:  withRepo,
			want:   "1:11: $.replicas: expected integer, got string",
		},
		// The option turns the method on, so the decoder leaves the image
		// to the method, which accepts it.
		"json unmarshaler under its option": {
			decode: decodeAs[problemImaged[problemJSON]](niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))),
			input:  listRepo,
			want:   "1:11: $.replicas: expected integer, got string",
		},
		// The decoder reads the fields of the type, and it reports each
		// one that it rejects.
		"json unmarshaler without its option": {
			decode: decodeAs[problemImaged[problemJSON]](),
			input:  listRepo,
			want: stringtest.JoinLF(
				"3 problems",
				"1:11: $.replicas: expected integer, got string",
				"2:9: $.image.repo: expected string, got sequence",
				"2:26: $.image.pull: expected boolean, got string",
			),
		},
		// The error of the unmarshaler keeps its wrapper and its
		// sentinel beside the other problems.
		"unmarshaler that wraps a sentinel": {
			decode: decodeAs[struct {
				Server   problemWrapped `yaml:"server"`
				Replicas int            `yaml:"replicas"`
				Limit    int            `yaml:"limit"`
			}](),
			input: stringtest.LinesLF(
				"server: {timeout: soon}",
				"replicas: x",
				"limit: y",
			),
			is: errBadServer,
			want: stringtest.JoinLF(
				"3 problems",
				`1:1: $.server: bad server: time: invalid duration "soon"`,
				"2:11: $.replicas: expected integer, got string",
				"3:8: $.limit: expected integer, got string",
			),
		},
		// The unmarshaler wraps the rejection of its callback, and each
		// alias that reads the anchor gets the problem at its own path.
		"wrapped rejection that aliases read": {
			decode: decodeAs[struct {
				Base problemLimits `yaml:"base"`
				Web  problemLimits `yaml:"web"`
				API  problemLimits `yaml:"api"`
			}](),
			input: stringtest.LinesLF(
				"base: &b {cpu: x, memory: 1}",
				"web: *b",
				"api: *b",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:16: $.base.cpu: limits: expected integer, got string",
				"1:16: $.web.cpu: limits: expected integer, got string",
				"1:16: $.api.cpu: limits: expected integer, got string",
			),
		},
		// The unmarshaler wraps the rejection of its callback beside a
		// sentinel, and each alias that reads the anchor gets the problem
		// at its own path.
		"rejection that a wrapper with several %w verbs wraps, read by aliases": {
			decode: decodeAs[map[string]problemNotedLimits](),
			input: stringtest.LinesLF(
				"a: &x {cpu: q}",
				"b: *x",
			),
			is: errLimitsNote,
			want: stringtest.JoinLF(
				"2 problems",
				"1:13: $.a.cpu: limits: expected integer, got string; see the limits docs",
				"1:13: $.b.cpu: limits: expected integer, got string; see the limits docs",
			),
		},
		// The message of the unmarshaler holds the rejection of its
		// callback twice, and each copy reads as the placed rejection.
		"rejection that a wrapper with several %w verbs repeats, read by aliases": {
			decode: decodeAs[map[string]problemRepeatedLimits](),
			input: stringtest.LinesLF(
				"a: &x {cpu: q}",
				"b: *x",
			),
			is: errLimitsNote,
			want: stringtest.JoinLF(
				"2 problems",
				"1:13: $.a.cpu: limits expected integer, got string: expected integer, got string; see the limits docs",
				"1:13: $.b.cpu: limits expected integer, got string: expected integer, got string; see the limits docs",
			),
		},
		// The unmarshaler refuses the defaults that its value starts from.
		"unmarshaler that refuses its defaults": {
			decode: decodeAs[struct {
				P problemDefaulted `yaml:"p"`
				N int              `yaml:"n"`
			}](niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(p *problemDefaulted) { p.Port = 7 }))),
			input: stringtest.LinesLF(
				"p: {port: 1}",
				"n: 2",
			),
			is:   errFromDefault,
			want: "1:1: $.p: started from the default",
		},
		// The callback returns two rejections, and the text of the
		// unmarshaler heads them at its value, before the later problem.
		"wrapped rejections beside a later value": {
			decode: decodeAs[struct {
				Replicas int           `yaml:"replicas"`
				Limits   problemLimits `yaml:"limits"`
			}](),
			input: stringtest.LinesLF(
				"limits: {cpu: x, memory: y}",
				"replicas: z",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.limits: limits:",
				"1:15: $.limits.cpu: expected integer, got string",
				"1:26: $.limits.memory: expected integer, got string",
				"2:11: $.replicas: expected integer, got string",
			),
			problems: 3,
		},
		// Each alias heads the rejections of the anchor with the text of
		// the unmarshaler, at the paths of its own read.
		"wrapped rejections that an alias reads": {
			decode: decodeAs[struct {
				Base problemLimits `yaml:"base"`
				Web  problemLimits `yaml:"web"`
			}](),
			input: stringtest.LinesLF(
				"base: &b {cpu: x, memory: y}",
				"web: *b",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.base: limits:",
				"1:16: $.base.cpu: expected integer, got string",
				"1:27: $.base.memory: expected integer, got string",
				"2:6: $.web: limits:",
				"1:16: $.web.cpu: expected integer, got string",
				"1:27: $.web.memory: expected integer, got string",
			),
			problems: 4,
		},
		// An enum reports every value its UnmarshalText method rejects,
		// because the decoder hands the method each scalar.
		"values that decode themselves": {
			decode: decodeAs[struct {
				Tiers []tier `yaml:"tiers"`
				N     int    `yaml:"n"`
			}](),
			input: "tiers: [low, mid, top]\nn: x\n",
			is:    errUnknownTier,
			want: stringtest.JoinLF(
				"3 problems",
				`1:14: $.tiers[1]: unknown tier "mid"`,
				`1:19: $.tiers[2]: unknown tier "top"`,
				"2:4: $.n: expected integer, got string",
			),
		},
		// The decoder reports the tier and the port in the order of the
		// document, not in the order of the fields.
		"text value beside a value of the wrong kind": {
			decode: decodeAs[struct {
				Port int  `yaml:"port"`
				Tier tier `yaml:"tier"`
			}](),
			input: "tier: mid\nport: x\n",
			is:    errUnknownTier,
			want: stringtest.JoinLF(
				"2 problems",
				`1:7: $.tier: unknown tier "mid"`,
				"2:7: $.port: expected integer, got string",
			),
		},
		// The struct declares the timeout before the tier, and the report
		// lists the tier first, in the order of the document.
		"text value beside a duration": {
			decode: decodeAs[tierServer](),
			input:  "tier: mid\ntimeout: soon\n",
			is:     errUnknownTier,
			want: stringtest.JoinLF(
				"2 problems",
				`1:7: $.tier: unknown tier "mid"`,
				`2:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		// The map holds pointers, and the decoder reads the value each
		// points to.
		"text values of a map": {
			decode: decodeAs[struct {
				Tiers map[string]*tier `yaml:"tiers"`
			}](),
			input: "tiers: {a: mid, b: low, c: top}\n",
			is:    errUnknownTier,
			want: stringtest.JoinLF(
				"2 problems",
				`1:12: $.tiers.a: unknown tier "mid"`,
				`1:28: $.tiers.c: unknown tier "top"`,
			),
		},
		// An alias reads the scalar into an element of its own, so the
		// element reports at the alias, as a duration behind one does.
		"alias to a text value": {
			decode: decodeAs[struct {
				Tiers []tier `yaml:"tiers"`
			}](),
			input: "tiers: [&t mid, *t, top]\n",
			is:    errUnknownTier,
			want: stringtest.JoinLF(
				"3 problems",
				`1:12: $.tiers[0]: unknown tier "mid"`,
				`1:17: $.tiers[1]: unknown tier "mid"`,
				`1:21: $.tiers[2]: unknown tier "top"`,
			),
		},
		// The document writes the tier once, and each server that merges
		// it is a use with a problem of its own at that place.
		"text value a merge key brings in": {
			decode: decodeAs[struct {
				Servers []problemTiered `yaml:"servers"`
			}](),
			input: stringtest.LinesLF(
				"base: &b {tier: mid}",
				"servers:",
				"  - {<<: *b, name: a}",
				"  - {<<: *b, name: b, port: x}",
			),
			is: errUnknownTier,
			want: stringtest.JoinLF(
				"3 problems",
				`1:17: $.servers[0].tier: unknown tier "mid"`,
				`1:17: $.servers[1].tier: unknown tier "mid"`,
				"4:29: $.servers[1].port: expected integer, got string",
			),
		},
		// The key that the method rejects reports at its path.
		"text keys of a map": {
			decode: decodeAs[struct {
				N     int          `yaml:"n"`
				Tiers map[tier]int `yaml:"tiers"`
			}](),
			input: "n: x\ntiers: {mid: 1, low: 2}\n",
			want: stringtest.JoinLF(
				"2 problems",
				"1:4: $.n: expected integer, got string",
				`2:9: $.tiers.mid~: unknown tier "mid"`,
			),
		},
		// The error of the method points at a place of its own, so it
		// binds there and not at the value.
		"text error that names a place": {
			decode: decodeAs[struct {
				N      int           `yaml:"n"`
				Placed problemPlaced `yaml:"placed"`
			}](),
			input: "n: x\nplaced: a\n",
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: bad server",
				"1:4: $.n: expected integer, got string",
			),
		},
		// The decoder refuses a mapping or a sequence for a text type
		// with no call of its method, so the decoder reports each one.
		"mappings and sequences in a text type": {
			decode: decodeAs[struct {
				Tiers []tier `yaml:"tiers"`
				N     int    `yaml:"n"`
			}](),
			input: "tiers: [low, [a], mid, {b: 1}]\nn: x\n",
			is:    errUnknownTier,
			want: stringtest.JoinLF(
				"4 problems",
				"1:14: $.tiers[1]: expected string, got sequence",
				`1:19: $.tiers[2]: unknown tier "mid"`,
				"1:24: $.tiers[3]: expected string, got mapping",
				"2:4: $.n: expected integer, got string",
			),
		},
		// The struct declares the port first, and the report lists the
		// sequence first, in the order of the document.
		"sequence in a text type beside a value of the wrong kind": {
			decode: decodeAs[struct {
				Port int  `yaml:"port"`
				Tier tier `yaml:"tier"`
			}](),
			input: "tier: [a]\nport: x\n",
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.tier: expected string, got sequence",
				"2:7: $.port: expected integer, got string",
			),
		},
		// The struct declares the tier first, and the report holds the
		// sequence once.
		"sequence in a text type that the struct declares first": {
			decode: decodeAs[struct {
				Tier tier `yaml:"tier"`
				Port int  `yaml:"port"`
			}](),
			input: "tier: [a]\nport: x\n",
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.tier: expected string, got sequence",
				"2:7: $.port: expected integer, got string",
			),
		},
		// The option hands the mapping to the UnmarshalJSON method of the
		// type, so the decoder leaves it to that method.
		"mapping in a text type with an UnmarshalJSON method under its option": {
			decode: decodeAs[struct {
				Either map[string]problemTextual `yaml:"either"`
				Port   int                       `yaml:"port"`
			}](niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))),
			input: "either: {a: {b: 1}}\nport: x\n",
			want:  "2:7: $.port: expected integer, got string",
		},
		// The unmarshaler returns an error bound to a source of its own,
		// which keeps its position in that source.
		"unmarshaler error bound to another source": {
			decode: decodeAs[struct {
				Nested   problemNested `yaml:"nested"`
				Replicas int           `yaml:"replicas"`
			}](),
			input: "nested: {prt: 80}\nreplicas: x\n",
			want: stringtest.JoinLF(
				"2 problems",
				`inner.yaml:1:2: $.prt~: unknown field "prt"`,
				"2:11: $.replicas: expected integer, got string",
			),
		},
		"mapping in a text type with an UnmarshalJSON method": {
			decode: decodeAs[struct {
				Either map[string]problemTextual `yaml:"either"`
				Port   int                       `yaml:"port"`
			}](),
			input: "either: {a: {b: 1}}\nport: x\n",
			want: stringtest.JoinLF(
				"2 problems",
				"1:10: $.either.a: expected string, got mapping",
				"2:7: $.port: expected integer, got string",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
			if tc.problems != 0 {
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				requireInvalid(t, err, tc.problems)
			} else {
				requireRejected(t, err, tc.want)
			}

			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}
		})
	}
}

func TestDocument_Decode_Problems_References(t *testing.T) {
	t.Parallel()

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	// The reference document defines b, as some of the documents do.
	references := stringtest.LinesLF(
		"defaults: &defaults {port: http}",
		"limit: &limit soon",
		"b: &b {port: 1}",
		"sidecar: &sidecar {sidecar: {port: 1, note: *defaults}}",
		"wrap: &wrap {<<: *pair}",
		"seq: &seq [{ok: {port: 1}}, {bad: *defaults}]",
		"named: &named {name: x}",
		"counts: &counts {x: 2}",
		"spec: &spec {spec: {a: 3}}",
		"unknown: &unknown {x: 1, y: 2}",
		"extra: &extra {extra: 2}",
		"pair: &pair {a: *defaults}",
		"other: &other {extra: 2, other: 3}",
		"sub: &sub {sub: {extra: 2}}",
	)

	// The decoder reads the port before the fallback, which is a server
	// too.
	type fallbackPort struct {
		Name     string         `yaml:"name"`
		Port     int            `yaml:"port"`
		Fallback *problemServer `yaml:"fallback"`
	}

	// The server holds a sub mapping with a name.
	type subServer struct {
		Name string `yaml:"name"`
		Sub  struct {
			Name string `yaml:"name"`
		} `yaml:"sub"`
	}

	// The decoder reads the timeout before any other field.
	type timeoutFirst struct {
		Timeout  int             `yaml:"timeout"`
		Replicas int             `yaml:"replicas"`
		Servers  []problemServer `yaml:"servers"`
	}

	// The counts hold the keys of the mapping inline.
	type countsInline struct {
		Name   string         `yaml:"name"`
		Counts map[string]int `yaml:",inline"`
	}

	// The spec holds a field of its own.
	type kindSpec struct {
		Kind string `yaml:"kind"`
		Spec struct {
			A int `yaml:"a"`
		} `yaml:"spec"`
	}

	tcs := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
		input  string
		want   string
		scope  paths.Path
	}{
		// An alias reads the anchor of its own document, so the port of
		// the reference document is no part of the report.
		"anchor name the reference document defines too": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"base: &b {port: bad}",
				"servers:",
				"  - *b",
				"  - {<<: *b, name: [a]}",
				"replicas: x",
			),
			want: stringtest.JoinLF(
				"4 problems",
				"1:17: $.servers[0].port: expected integer, got string",
				"1:17: $.servers[1].port: expected integer, got string",
				"4:14: $.servers[1].name: expected string, got sequence",
				"5:11: $.replicas: expected integer, got string",
			),
		},
		// The document holds no line for a value of a reference document,
		// so the port that the merge key brings in binds at its alias.
		"mapping that merges a reference document": {
			decode: decodeAs[problemConfig](strict),
			input: stringtest.LinesLF(
				"servers:",
				"  - {<<: *defaults, name: [a], prt: 1}",
				"  - {port: y, nme: 2}",
				"replicas: x",
				"rplicas: 2",
			),
			want: stringtest.JoinLF(
				"7 problems",
				"2:10: $.servers[0].port: expected integer, got string",
				"2:21: $.servers[0].name: expected string, got sequence",
				`2:32: $.servers[0].prt~: unknown field "prt"`,
				"3:12: $.servers[1].port: expected integer, got string",
				`3:15: $.servers[1].nme~: unknown field "nme"`,
				"4:11: $.replicas: expected integer, got string",
				`5:1: $.rplicas~: unknown field "rplicas"`,
			),
		},
		// The rejection of the timeout of the reference document binds at
		// the alias, and the others report beside it.
		"rejection inside a reference document": {
			decode: decodeAs[timeoutFirst](),
			input: stringtest.LinesLF(
				"replicas: x",
				"timeout: *limit",
				"servers:",
				"  - {port: y}",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:11: $.replicas: expected integer, got string",
				"2:10: $.timeout: expected integer, got string",
				"4:12: $.servers[0].port: expected integer, got string",
			),
		},
		"value of a reference document beside a rejection": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"replicas: x",
				"timeout: *limit",
				"servers:",
				"  - {port: y}",
			),
			want: stringtest.JoinLF(
				"3 problems",
				"1:11: $.replicas: expected integer, got string",
				"2:10: $.timeout: expected integer, got string",
				"4:12: $.servers[0].port: expected integer, got string",
			),
		},
		// Two aliases read the reference document, but only the anchor
		// defaults holds the port that the decoder rejects.
		"rejection beside another alias to a reference document": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"replicas: x",
				"timeout: *limit",
				"servers:",
				"  - *defaults",
				"  - {port: y}",
			),
			want: stringtest.JoinLF(
				"4 problems",
				"1:11: $.replicas: expected integer, got string",
				"2:10: $.timeout: expected integer, got string",
				"4:5: $.servers[0].port: expected integer, got string",
				"5:12: $.servers[1].port: expected integer, got string",
			),
		},
		// Both aliases read the anchor defaults, and each binds the
		// rejection of its own read.
		"two aliases to one anchor of a reference document": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"servers:",
				"  - *defaults",
				"  - *defaults",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"2:5: $.servers[0].port: expected integer, got string",
				"3:5: $.servers[1].port: expected integer, got string",
			),
		},
		// An alias inside an anchor of the document reads the reference
		// document. Each alias to that anchor reads the value again, and
		// each read binds at the inner alias with its own path.
		"aliases to an anchor that reads a reference document": {
			decode: decodeAs[struct {
				A problemServer `yaml:"a"`
				B problemServer `yaml:"b"`
			}](),
			input: stringtest.LinesLF(
				"tmpl: &t {port: *limit}",
				"a: *t",
				"b: *t",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:17: $.a.port: expected integer, got string",
				"1:17: $.b.port: expected integer, got string",
			),
		},
		"merge key and alias that read one anchor of a reference document": {
			decode: decodeAs[struct {
				Server fallbackPort `yaml:"server"`
			}](),
			input: stringtest.LinesLF("server:", "  <<: *defaults", "  fallback: *defaults"),
			want: stringtest.JoinLF(
				"2 problems",
				"2:7: $.server.port: expected integer, got string",
				"3:13: $.server.fallback.port: expected integer, got string",
			),
		},
		"merge key before a field that reads the same value": {
			decode: decodeAs[struct {
				A problemServer `yaml:"a"`
				B problemServer `yaml:"b"`
			}](),
			input: stringtest.LinesLF("<<: *pair", "b: *defaults"),
			want: stringtest.JoinLF(
				"2 problems",
				"1:5: $.a.port: expected integer, got string",
				"2:4: $.b.port: expected integer, got string",
			),
		},
		// The decoder of a map stops at the error of a merge key, so it
		// rejects the port that the merge key brings in alone.
		"merge key of a map before a member that reads the same value": {
			decode: decodeAs[map[string]map[string]problemServer](),
			input:  stringtest.LinesLF("x:", "  <<: *pair", "  b: *defaults"),
			want:   "2:7: $.x.a.port: expected integer, got string",
		},
		"member of a map before a merge key that reads the same value": {
			decode: decodeAs[map[string]map[string]problemServer](),
			input:  stringtest.LinesLF("x:", "  b: *defaults", "  <<: *pair"),
			want: stringtest.JoinLF(
				"2 problems",
				"2:6: $.x.b.port: expected integer, got string",
				"3:7: $.x.a.port: expected integer, got string",
			),
		},
		// The merge key reads the same value at a key that the server does
		// not declare. Its merge thus decodes, and the decoder rejects the
		// member.
		"member of a map beside a merge key that reads the same value and decodes": {
			decode: decodeAs[struct {
				Services map[string]problemServer `yaml:"services"`
			}](),
			input: stringtest.LinesLF("services:", "  web: *defaults", "  <<: *sidecar"),
			want:  "2:8: $.services.web.port: expected integer, got string",
		},
		"member of a nested map beside a merge key that reads the same value and decodes": {
			decode: decodeAs[map[string]map[string]problemServer](),
			input:  stringtest.LinesLF("x:", "  a: *defaults", "  <<: *sidecar"),
			want:   "2:6: $.x.a.port: expected integer, got string",
		},
		"member of a map before a merge key whose sources decode": {
			decode: decodeAs[map[string]map[string]problemServer](),
			input:  stringtest.LinesLF("x:", "  b: *defaults", "  <<: [*sidecar, *spec]"),
			want:   "2:6: $.x.b.port: expected integer, got string",
		},
		// The decoder merges the sources in order, and the first source
		// decodes.
		"second source of a merge key that reads the same value as a member": {
			decode: decodeAs[map[string]map[string]problemServer](),
			input:  stringtest.LinesLF("x:", "  b: *defaults", "  <<: [*sidecar, *pair]"),
			want: stringtest.JoinLF(
				"2 problems",
				"2:6: $.x.b.port: expected integer, got string",
				"3:18: $.x.a.port: expected integer, got string",
			),
		},
		"two merge keys that read one anchor of a reference document": {
			decode: decodeAs[struct {
				Timeout problemServer `yaml:"timeout"`
				Server  problemServer `yaml:"server"`
			}](),
			input: stringtest.LinesLF(
				"server: {<<: *defaults, name: a}",
				"timeout: {<<: *defaults, name: b}",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"1:14: $.server.port: expected integer, got string",
				"2:15: $.timeout.port: expected integer, got string",
			),
		},
		// The decoder reads the port of the mapping, which wins over the
		// port that the merge key brings in from the reference document.
		"entry before a merge key that reads a reference document": {
			decode: decodeAs[problemServer](),
			input:  stringtest.LinesLF("name: [a]", "port: x", "<<: *b"),
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.name: expected string, got sequence",
				"2:7: $.port: expected integer, got string",
			),
		},
		// The decoder reads the port that the merge key brings in from the
		// reference document, because the mapping does not write a port.
		"entry that only a merge key of a reference document brings in": {
			decode: decodeAs[problemServer](),
			input:  stringtest.LinesLF("name: a", "<<: *defaults"),
			want:   "2:5: $.port: expected integer, got string",
		},
		// The inline map takes the name too, as an integer, and the x of
		// the mapping wins over the x of the reference document.
		"member of an inline map before a merge key that reads a reference document": {
			decode: decodeAs[countsInline](),
			input:  stringtest.LinesLF("name: [a]", "x: y", "<<: *counts"),
			want: stringtest.JoinLF(
				"3 problems",
				"1:1: $.name: expected string, got sequence",
				"1:1: $.name: expected integer, got sequence",
				"2:4: $.x: expected integer, got string",
			),
		},
		// The decoder reads the spec of the mapping, which wins over the
		// spec of the reference document.
		"unknown field below an entry before a merge key that reads a reference document": {
			decode: decodeAs[kindSpec](strict),
			input:  stringtest.LinesLF("kind: [1]", "spec: {a: 1, bogus: 2}", "<<: *spec"),
			want: stringtest.JoinLF(
				"2 problems",
				"1:1: $.kind: expected string, got sequence",
				`2:14: $.spec.bogus~: unknown field "bogus"`,
			),
		},
		// The decoder reads the extra of the mapping, not the extra of the
		// merge key, so the key counts once, at the key of the mapping.
		"unknown field that a merge key of a reference document brings in too": {
			decode: decodeAs[problemServer](strict),
			input:  stringtest.LinesLF("extra: 1", "<<: *extra"),
			want:   `1:1: $.extra~: unknown field "extra"`,
		},
		"unknown field of a nested mapping that a merge key of a reference document brings in too": {
			decode: decodeAs[problemConfig](strict),
			input:  stringtest.LinesLF("servers:", "  - extra: 1", "    <<: *extra"),
			want:   `2:5: $.servers[0].extra~: unknown field "extra"`,
		},
		// The mapping does not write the key, so the key counts at the
		// alias of the merge key.
		"unknown field that only a merge key of a reference document brings in": {
			decode: decodeAs[problemServer](strict),
			input:  stringtest.LinesLF("name: a", "<<: *extra"),
			want:   `2:5: $.extra~: unknown field "extra"`,
		},
		// The reference document holds the key below another key, so the
		// decoder reads the extra of the mapping.
		"unknown field that a merge key of a reference document holds below another key": {
			decode: decodeAs[subServer](strict),
			input:  stringtest.LinesLF("extra: 1", "<<: *sub"),
			want: stringtest.JoinLF(
				"2 unknown fields",
				`1:1: $.extra~: unknown field "extra"`,
				`2:5: $.sub.extra~: unknown field "extra"`,
			),
		},
		// The decoder rejects the extra of each server, at the alias of
		// its merge key.
		"unknown field that merge keys of two mappings bring in": {
			decode: decodeAs[problemConfig](strict),
			input:  stringtest.LinesLF("servers:", "  - name: a", "    <<: *extra", "  - name: b", "    <<: *extra"),
			want: stringtest.JoinLF(
				"2 unknown fields",
				`3:9: $.servers[0].extra~: unknown field "extra"`,
				`5:9: $.servers[1].extra~: unknown field "extra"`,
			),
		},
		"unknown fields of a reference document and of the document": {
			decode: decodeAs[problemConfig](strict),
			input:  stringtest.LinesLF("servers:", "  - <<: *extra", "rplicas: 2"),
			want: stringtest.JoinLF(
				"2 unknown fields",
				`2:9: $.servers[0].extra~: unknown field "extra"`,
				`3:1: $.rplicas~: unknown field "rplicas"`,
			),
		},
		"entry of a nested mapping before a merge key that reads a reference document": {
			decode: decodeAs[problemConfig](),
			input: stringtest.LinesLF(
				"servers:",
				"  - name: [a]",
				"    port: x",
				"    <<: *b",
			),
			want: stringtest.JoinLF(
				"2 problems",
				"2:5: $.servers[0].name: expected string, got sequence",
				"3:11: $.servers[0].port: expected integer, got string",
			),
		},
		"scoped decode": {
			decode: decodeAs[problemServer](),
			input: stringtest.LinesLF(
				"base: &b {port: bad}",
				"servers:",
				"  - {name: a}",
				"  - {<<: *b, name: [b], timeout: *limit}",
			),
			scope: paths.MustParse("$.servers[1]"),
			want: stringtest.JoinLF(
				"3 problems",
				"1:17: $.servers[1].port: expected integer, got string",
				"4:14: $.servers[1].name: expected string, got sequence",
				`4:34: $.servers[1].timeout: time: invalid duration "soon"`,
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, yamltest.References(references))
			node := yamltest.AtOrSelf(t, doc, tc.scope)

			err := tc.decode(t.Context(), node)
			requireRejected(t, err, tc.want)
		})
	}

	t.Run("rejection below an alias to a reference document", func(t *testing.T) {
		t.Parallel()

		// The path of the price enters the alias, so the rejection binds at
		// the alias as a validator error at that path does.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("servers:", "  - *b", "  - {port: 2}"),
			yamltest.References(stringtest.LinesLF("b: &b", "  name: a", "  port: bad")))

		// A validator that decodes the Node of each element gets the same
		// error as the decode of the document.
		servers := paths.Current().Child("servers").IndexAll()
		each := niceyaml.Each(servers, niceyaml.ValidatorFunc(decodeAs[problemServer]()))

		for _, err := range []error{decodeAs[problemConfig]()(t.Context(), doc), doc.Validate(t.Context(), each)} {
			require.EqualError(t, err, "2:5: $.servers[0].port: expected integer, got string")
			require.ErrorIs(t, err, niceyaml.ErrWrongKind)

			bound := yamltest.RequireSourceError(t, err)
			assert.Equal(t, paths.Doc().Child("servers").Index(0).Child("port"), yamltest.PathOf(t, bound))

			near, ok := bound.Nearest()
			require.True(t, ok)
			assert.Equal(t, paths.Doc().Child("servers").Index(0), near)
			require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)
		}
	})

	t.Run("rejection of an entry that a merge key brings in", func(t *testing.T) {
		t.Parallel()

		// The document cannot tell the port of the merge key from a port of
		// the mapping, so the rejection binds at the alias of the merge key
		// by its position, and its path names the port.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("servers:", "  - name: a", "    <<: *defaults"),
			yamltest.References(references))

		_, err := doc.Decode[problemConfig](t.Context())
		require.EqualError(t, err, "3:9: $.servers[0].port: expected integer, got string")

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, paths.Doc().Child("servers").Index(0).Child("port"), yamltest.PathOf(t, bound))

		pos, ok := bound.Position()
		require.True(t, ok)
		assert.Equal(t, position.New(2, 8), pos)

		// The value lies in the reference document, as for a value at an
		// alias, and the mapping that holds the merge key is the nearest
		// node of the document.
		near, ok := bound.Nearest()
		require.True(t, ok)
		assert.Equal(t, paths.Doc().Child("servers").Index(0), near)
		require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)
	})

	t.Run("rejection below a value alias before a merge key", func(t *testing.T) {
		t.Parallel()

		// The anchor named does not hold the key of the alias, so the
		// decoder reads the alias that the mapping writes, and the rejection
		// binds there as a validator error at its path does.
		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			input  string
			want   string
			near   paths.Path
			// The alias that the reason of Unresolved names.
			alias string
		}{
			"field of a struct": {
				decode: decodeAs[fallbackPort](),
				input:  stringtest.LinesLF("fallback: *defaults", "<<: *named"),
				want:   "1:11: $.fallback.port: expected integer, got string",
				near:   paths.Doc().Child("fallback"),
				alias:  "*defaults",
			},
			"field of an element": {
				decode: decodeAs[struct {
					Servers []fallbackPort `yaml:"servers"`
				}](),
				input: stringtest.LinesLF("servers:", "  - fallback: *defaults", "    <<: *named"),
				want:  "2:15: $.servers[0].fallback.port: expected integer, got string",
				near:  paths.Doc().Child("servers").Index(0).Child("fallback"),
				alias: "*defaults",
			},
			"unknown field": {
				decode: decodeAs[struct {
					Name     string `yaml:"name"`
					Fallback *struct {
						Port int `yaml:"port"`
					} `yaml:"fallback"`
				}](strict),
				input: stringtest.LinesLF("fallback: *named", "<<: *named"),
				want:  `1:11: $.fallback.name~: unknown field "name"`,
				near:  paths.Doc().Child("fallback"),
				alias: "*named",
			},
			"member of a map": {
				decode: decodeAs[map[string]map[string]problemServer](),
				input:  stringtest.LinesLF("x:", "  b: *defaults", "  <<: *spec"),
				want:   "2:6: $.x.b.port: expected integer, got string",
				near:   paths.Doc().Child("x", "b"),
				alias:  "*defaults",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, yamltest.References(references))

				err := tc.decode(t.Context(), doc)
				require.EqualError(t, err, tc.want)

				bound := yamltest.RequireSourceError(t, err)

				near, ok := bound.Nearest()
				require.True(t, ok)
				assert.Equal(t, tc.near, near)
				require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)
				require.ErrorContains(t, bound.Unresolved(), tc.alias)

				// A validator error at the path binds at the same alias.
				at := niceyaml.AtPath(yamltest.PathOf(t, bound))
				again := yamltest.RequireSourceError(t, doc.Bind(niceyaml.NewError("x", at)))
				assert.Equal(t, yamltest.PositionOf(t, bound), yamltest.PositionOf(t, again))

				near, ok = again.Nearest()
				require.True(t, ok)
				assert.Equal(t, tc.near, near)
			})
		}
	})

	t.Run("warning for an unknown field that only a merge key of a reference document brings in", func(t *testing.T) {
		t.Parallel()

		// The mapping does not write the extra, so the decoder reads the
		// extra of the merge key, and the warning binds at the alias.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("name: a", "<<: *extra"), yamltest.References(references))
		warnings := niceyaml.NewWarnings()

		_, err := doc.Decode[problemServer](warnings.Context(t.Context()),
			niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn))
		require.NoError(t, err)
		require.EqualError(t, warnings.Err(), `2:5: warning: $.extra~: unknown field "extra"`)
	})

	t.Run("unknown field of an anchor that two merge keys read", func(t *testing.T) {
		t.Parallel()

		// The decoder rejects each key of the anchor once for each merge
		// key, at the alias of that merge key.
		type named struct {
			Name string `yaml:"name"`
		}

		doc := yamltest.FirstDocument(t, stringtest.LinesLF("b: {<<: *unknown}", "a: {<<: *unknown}"),
			yamltest.References(references))

		_, err := doc.Decode[struct {
			A named `yaml:"a"`
			B named `yaml:"b"`
		}](t.Context(), strict)
		require.EqualError(t, err, stringtest.JoinLF(
			"4 unknown fields",
			`1:9: $.b.x~: unknown field "x"`,
			`1:9: $.b.y~: unknown field "y"`,
			`2:9: $.a.x~: unknown field "x"`,
			`2:9: $.a.y~: unknown field "y"`,
		))
		require.ErrorIs(t, err, niceyaml.ErrUnknownField)
	})

	t.Run("unknown fields among the keys of a merge key", func(t *testing.T) {
		t.Parallel()

		// The decoder rejects each unknown key of a mapping, in the order
		// of the source. A key that a merge key of a reference document
		// brings in binds at the alias of the merge key.
		tcs := map[string]struct {
			input string
			want  string
		}{
			"keys that a merge key brings in": {
				input: stringtest.LinesLF("name: a", "<<: *other"),
				want: stringtest.JoinLF(
					"2 unknown fields",
					`2:5: $.extra~: unknown field "extra"`,
					`2:5: $.other~: unknown field "other"`,
				),
			},
			"key of the document that a merge key brings in too": {
				input: stringtest.LinesLF("extra: 1", "<<: *other"),
				want: stringtest.JoinLF(
					"2 unknown fields",
					`1:1: $.extra~: unknown field "extra"`,
					`2:5: $.other~: unknown field "other"`,
				),
			},
			"keys of the document and of a merge key": {
				input: stringtest.LinesLF("zzz: 1", "<<: *extra"),
				want: stringtest.JoinLF(
					"2 unknown fields",
					`1:1: $.zzz~: unknown field "zzz"`,
					`2:5: $.extra~: unknown field "extra"`,
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, yamltest.References(references))

				_, err := doc.Decode[problemServer](t.Context(), strict)
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrUnknownField)
			})
		}
	})

	t.Run("rejection inside a merge source of a map", func(t *testing.T) {
		t.Parallel()

		type services struct {
			Tmpl     any                      `yaml:"tmpl"`
			Services map[string]problemServer `yaml:"services"`
		}

		// Two or more aliases lead to the token that the decoder rejects.
		// The rejection binds at the alias that the decoder read the token
		// through, not at the first alias of the source.
		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			input  string
			want   string
		}{
			"flow mapping": {
				decode: decodeAs[services](),
				input: stringtest.LinesLF(
					"services:",
					"  <<: {q: {name: *limit, port: 1}, r: {name: a, port: *limit}}",
				),
				want: "2:55: $.services.r.port: expected integer, got string",
			},
			"block mapping": {
				decode: decodeAs[services](),
				input: stringtest.LinesLF(
					"services:",
					"  <<:",
					"    q: {name: *limit, port: 1}",
					"    r: {name: a, port: *limit}",
				),
				want: "4:24: $.services.r.port: expected integer, got string",
			},
			"anchor of the document": {
				decode: decodeAs[services](),
				input: stringtest.LinesLF(
					"tmpl: &t {q: {name: *limit, port: 1}, r: {name: a, port: *limit}}",
					"services:",
					"  <<: *t",
				),
				want: "1:58: $.services.r.port: expected integer, got string",
			},
			"element of a sequence": {
				decode: decodeAs[services](),
				input: stringtest.LinesLF(
					"services:",
					"  <<: [{q: {name: *limit, port: 1}, r: {name: a, port: *limit}}]",
				),
				want: "2:56: $.services.r.port: expected integer, got string",
			},
			// The server does not declare the note, so the decoder does not
			// read the alias there.
			"alias at a key that the type does not declare": {
				decode: decodeAs[services](),
				input: stringtest.LinesLF(
					"services:",
					"  <<: {q: {name: s, port: 1, note: *defaults}, r: *defaults}",
				),
				want: "2:51: $.services.r.port: expected integer, got string",
			},
			// The decoder reads each element by itself. It reports the entry
			// of the first element and the merge key of the second.
			"merge key of a later element of a sequence": {
				decode: decodeAs[map[string]map[string]problemServer](),
				input:  stringtest.LinesLF("x:", "  <<: [{b: *defaults}, {<<: *pair}]"),
				want: stringtest.JoinLF(
					"2 problems",
					"2:12: $.x.b.port: expected integer, got string",
					"2:29: $.x.a.port: expected integer, got string",
				),
			},
			"merge key of a later element in a reference document": {
				decode: decodeAs[map[string]map[string]problemServer](),
				input:  stringtest.LinesLF("x:", "  <<: [{b: *defaults}, *wrap]"),
				want: stringtest.JoinLF(
					"2 problems",
					"2:12: $.x.b.port: expected integer, got string",
					"2:24: $.x.a.port: expected integer, got string",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, yamltest.References(references))

				err := tc.decode(t.Context(), doc)
				require.ErrorIs(t, err, niceyaml.ErrWrongKind)
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("rejection through a merge source names the entry of the merging mapping", func(t *testing.T) {
		t.Parallel()

		type services struct {
			Services map[string]problemServer `yaml:"services"`
		}

		// The path names an entry that a merge key brings in as an entry of
		// the mapping that holds the merge key, as a validator error at that
		// path names it. It does not name the merge key or an index of the
		// sequence there.
		tcs := map[string]struct {
			input string
			want  string
			near  paths.Path
			// The alias that the reason of Unresolved names.
			alias string
		}{
			"sequence anchor of a reference document": {
				input: stringtest.LinesLF("services:", "  <<: *seq"),
				want:  "2:7: $.services.bad.port: expected integer, got string",
				near:  paths.Doc().Child("services"),
				alias: "*seq",
			},
			"mapping that the document writes": {
				input: stringtest.LinesLF("services:", "  web: {port: 1}", "  <<: {q: *defaults}"),
				want:  "3:11: $.services.q.port: expected integer, got string",
				near:  paths.Doc().Child("services", "q"),
				alias: "*defaults",
			},
			"sequence beside an alias of a reference document": {
				input: stringtest.LinesLF("services:", "  <<: [*sidecar, {q: *defaults}]"),
				want:  "2:22: $.services.q.port: expected integer, got string",
				near:  paths.Doc().Child("services", "q"),
				alias: "*defaults",
			},
			"merge key of a mapping that the document writes": {
				input: stringtest.LinesLF("services:", "  <<: {<<: *pair}"),
				want:  "2:12: $.services.a.port: expected integer, got string",
				near:  paths.Doc().Child("services"),
				alias: "*pair",
			},
			// An entry of the mapping or of an earlier element takes the path
			// through the merge, so the path goes through the merge key,
			// which selects the alias.
			"mapping that the document writes before an entry of the key": {
				input: stringtest.LinesLF("services:", "  <<: {q: *defaults}", "  q: {port: 1}"),
				want:  "2:11: $.services.<<.q.port: expected integer, got string",
				near:  paths.Doc().Child("services", "<<", "q"),
				alias: "*defaults",
			},
			"sequence element after an element with the key": {
				input: stringtest.LinesLF("services:", "  <<: [{q: {port: 1}}, {q: *defaults}]"),
				want:  "2:28: $.services.<<[1].q.port: expected integer, got string",
				near:  paths.Doc().Child("services", "<<").Index(1).Child("q"),
				alias: "*defaults",
			},
			"sequence element beside an alias of a reference document before an entry of the key": {
				input: stringtest.LinesLF("services:", "  <<: [{q: *defaults}, *sidecar]", "  q: {port: 1}"),
				want:  "2:12: $.services.<<[0].q.port: expected integer, got string",
				near:  paths.Doc().Child("services", "<<").Index(0).Child("q"),
				alias: "*defaults",
			},
			"sequence anchor of a reference document before an entry of the key": {
				input: stringtest.LinesLF("services:", "  <<: *seq", "  bad: {port: 1}"),
				want:  "2:7: $.services.<<[1].bad.port: expected integer, got string",
				near:  paths.Doc().Child("services", "<<"),
				alias: "*seq",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, yamltest.References(references))

				err := decodeAs[services]()(t.Context(), doc)
				require.EqualError(t, err, tc.want)

				bound := yamltest.RequireSourceError(t, err)

				near, ok := bound.Nearest()
				require.True(t, ok)
				assert.Equal(t, tc.near, near)
				require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)
				require.ErrorContains(t, bound.Unresolved(), tc.alias)

				// A validator error at the path binds at the same alias.
				at := niceyaml.AtPath(yamltest.PathOf(t, bound))
				again := yamltest.RequireSourceError(t, doc.Bind(niceyaml.NewError("x", at)))
				assert.Equal(t, yamltest.PositionOf(t, bound), yamltest.PositionOf(t, again))

				near, ok = again.Nearest()
				require.True(t, ok)
				assert.Equal(t, tc.near, near)
			})
		}
	})
}

func TestDocument_Decode_Problems_UnmarshalerCalls(t *testing.T) {
	t.Parallel()

	// The unmarshaler takes each name once. A second call for a name it
	// has seen would report a duplicate.
	stateful := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
	}{
		"unmarshaler with state": {
			decode: decodeAs[struct {
				Names    []problemUnique `yaml:"names"`
				Timeout  int             `yaml:"timeout"`
				Replicas int             `yaml:"replicas"`
			}](),
		},
		// The decoder calls the UnmarshalYAML method of the type and
		// never its UnmarshalText method.
		"unmarshaler with state and an UnmarshalText method": {
			decode: decodeAs[struct {
				Names    []problemUniqueText `yaml:"names"`
				Timeout  int                 `yaml:"timeout"`
				Replicas int                 `yaml:"replicas"`
			}](),
		},
		// The decoder calls the function in place of the UnmarshalText
		// method of the type.
		"custom unmarshaler function with state": {
			decode: decodeAs[struct {
				Names    []tier `yaml:"names"`
				Timeout  int    `yaml:"timeout"`
				Replicas int    `yaml:"replicas"`
			}](niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(uniqueTier))),
		},
	}

	for name, tc := range stateful {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := &problemCalls{seen: map[string]bool{}}
			ctx := context.WithValue(t.Context(), callsKey{}, calls)

			err := tc.decode(ctx, yamltest.FirstDocument(t, stringtest.LinesLF(
				"names: [a, b, c]",
				"timeout: soon",
				"replicas: x",
			)))
			require.EqualError(t, err, stringtest.JoinLF(
				"2 problems",
				"2:10: $.timeout: expected integer, got string",
				"3:11: $.replicas: expected integer, got string",
			))
			assert.Len(t, calls.seen, 3)
		})
	}

	// The decode calls the method once for each level, also for each
	// level that the method rejects.
	t.Run("UnmarshalText method", func(t *testing.T) {
		t.Parallel()

		_, err := yamltest.FirstDocument(t, stringtest.LinesLF(
			"services:",
			"  - {name: a, level: info, port: 1}",
			"  - {name: b, level: loud, port: x}",
			"  - {name: c, level: quiet, port: y}",
		)).Decode[struct {
			Services []struct {
				Name  string       `yaml:"name"`
				Level problemLevel `yaml:"level"`
				Port  int          `yaml:"port"`
			} `yaml:"services"`
		}](t.Context())
		requireRejected(t, err, stringtest.JoinLF(
			"4 problems",
			`3:22: $.services[1].level: unknown level "loud"`,
			"3:34: $.services[1].port: expected integer, got string",
			`4:22: $.services[2].level: unknown level "quiet"`,
			"4:35: $.services[2].port: expected integer, got string",
		))
		assert.Equal(t, map[string]int{"info": 1, "loud": 1, "quiet": 1}, levelCalls.take())
	})

	// The method panics at a second call. The decode calls it once and
	// rejects the port.
	t.Run("UnmarshalText method that panics at a second call", func(t *testing.T) {
		t.Parallel()

		_, err := yamltest.FirstDocument(t, "port: x\nmode: fast\n").Decode[struct {
			Port int         `yaml:"port"`
			Mode problemOnce `yaml:"mode"`
		}](t.Context())
		requireRejected(t, err, "1:7: $.port: expected integer, got string")
		assert.Equal(t, map[string]int{"fast": 1}, onceCalls.take())

		var p *niceyaml.PanicError

		assert.NotErrorAs(t, err, &p, "the error holds a panic")
	})

	// The decoder hands the mapping to the UnmarshalJSON method of the
	// type, once.
	t.Run("UnmarshalJSON method beside an UnmarshalText method", func(t *testing.T) {
		t.Parallel()

		_, err := yamltest.FirstDocument(t, "either: {a: 1}\nport: x\n").Decode[struct {
			Either problemEither `yaml:"either"`
			Port   int           `yaml:"port"`
		}](t.Context(), niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)))
		require.EqualError(t, err, "2:7: $.port: expected integer, got string")
		assert.Equal(t, map[string]int{"json": 1}, eitherCalls.take())
	})

	// The decoder calls the unmarshaler of the inline field once, and it
	// reports each field beside that field.
	t.Run("inline field that decodes itself", func(t *testing.T) {
		t.Parallel()

		calls := &problemCalls{}
		ctx := context.WithValue(t.Context(), callsKey{}, calls)

		_, err := yamltest.FirstDocument(t, stringtest.LinesLF(
			"name: a",
			"port: http",
			"limit: x",
			"rest: {port: y}",
		)).Decode[struct {
			Meta  problemCounted `yaml:",inline"`
			Port  int            `yaml:"port"`
			Rest  problemServer  `yaml:"rest"`
			Limit int            `yaml:"limit"`
		}](ctx)
		require.EqualError(t, err, stringtest.JoinLF(
			"3 problems",
			"2:7: $.port: expected integer, got string",
			"3:8: $.limit: expected integer, got string",
			"4:14: $.rest.port: expected integer, got string",
		))
		assert.Equal(t, 1, calls.count)
	})

	// The decode calls the method once and rejects the port.
	t.Run("struct that decodes itself without an unknown field", func(t *testing.T) {
		t.Parallel()

		calls := &problemCalls{}
		ctx := context.WithValue(t.Context(), callsKey{}, calls)

		_, err := yamltest.FirstDocument(t, "self: {a: 1, b: 2, c: 3}\nport: x\n").Decode[struct {
			Self problemMirror `yaml:"self"`
			Port int           `yaml:"port"`
		}](ctx, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
		require.EqualError(t, err, "2:7: $.port: expected integer, got string")
		assert.Equal(t, 1, calls.count)
	})

	// The decode finds the unknown fields under UnknownFieldsWarn as it
	// decodes, so it calls each unmarshaler once for each value, whether
	// it passes or fails. It warns of a field that the callback of an
	// unmarshaler reads too.
	t.Run("unknown fields mode warn", func(t *testing.T) {
		t.Parallel()

		type target struct {
			A    problemCounted   `yaml:"a"`
			B    problemCounted   `yaml:"b"`
			Tier tier             `yaml:"tier"`
			L    []problemCounted `yaml:"l"`
			Port int              `yaml:"port"`
		}

		// The function counts its calls and decodes the tier as its
		// UnmarshalText method does.
		countedTier := niceyaml.CustomUnmarshaler(func(ctx context.Context, v *tier, decode func(any) error) error {
			if calls, ok := ctx.Value(callsKey{}).(*problemCalls); ok {
				calls.count++
			}

			var text string

			err := decode(&text)
			if err != nil {
				return err
			}

			return v.UnmarshalText([]byte(text))
		})

		tcs := map[string]struct {
			port string
			want string
		}{
			"passing decode": {port: "1"},
			"failing decode": {port: "x", want: "7:7: $.port: expected integer, got string"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				calls := &problemCalls{}
				warnings := niceyaml.NewWarnings()
				ctx := context.WithValue(warnings.Context(t.Context()), callsKey{}, calls)

				_, err := yamltest.FirstDocument(t, stringtest.LinesLF(
					"a: {name: x}",
					"b: {name: y, extra: 1}",
					"tier: low",
					"l: [{name: p}, {name: q}, {name: r}]",
					"d: 1",
					"e: 2",
					"port: "+tc.port,
				)).Decode[target](ctx,
					niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn),
					niceyaml.OverrideTypeRules(countedTier))
				if tc.want == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, tc.want)
				}

				assert.Equal(t, 6, calls.count)
				require.EqualError(t, warnings.Err(), stringtest.JoinLF(
					"3 warnings",
					`2:14: warning: $.b.extra~: unknown field "extra"`,
					`5:1: warning: $.d~: unknown field "d"`,
					`6:1: warning: $.e~: unknown field "e"`,
				))
			})
		}
	})
}

func TestDocument_Decode_Problems_Warnings(t *testing.T) {
	t.Parallel()

	// The decoder calls the method once, and the method warns once. The
	// walk that spells the map keys calls it again. The collector does not
	// get the warnings of that call.
	deprecated := "inner.yaml: warning: a is deprecated"
	legacy := &problemModeWarner{Mode: "legacy"}

	tcs := map[string]struct {
		target any
		value  any
		input  string
		opts   []niceyaml.DecodeOption
		want   string
		err    string
	}{
		"a decode that rejects unknown fields": {
			target: &problemWarned{},
			input:  "self: {a: 1}\nport: x\n",
			opts:   []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)},
			want:   deprecated,
			err:    "2:7: $.port: expected integer, got string",
		},
		"a decode that warns of unknown fields and passes": {
			target: &problemWarned{},
			input:  "self: {a: 1}\nport: 1\n",
			opts:   []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)},
			want:   deprecated,
		},
		"a decode that warns of unknown fields and fails": {
			target: &problemWarned{},
			input:  "self: {a: 1}\nport: x\n",
			opts:   []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn)},
			want:   deprecated,
			err:    "2:7: $.port: expected integer, got string",
		},
		"an error without a token": {
			target: &problemWarned{},
			input:  "self: {a: -1}\nport: 1\n",
			want:   deprecated,
			err:    "1:1: $.self: a must not be negative",
		},
		// The decoder starts the element from its defaults.
		"an element that starts from its defaults": {
			target: &[]problemWarner{},
			input:  "- {a: 1}\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(w *problemWarner) { w.A = 9 })),
			},
			want: deprecated,
		},
		// The decoder calls the method once, on an element that starts
		// from the defaults, so the warning names the mode of the
		// defaults.
		"an element whose method warns about its defaults": {
			target: &[]problemModeWarner{},
			value:  &[]problemModeWarner{{Mode: "legacy"}},
			input:  "- {}\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(w *problemModeWarner) { w.Mode = "legacy" })),
			},
			want: `inner.yaml: warning: mode "legacy"`,
		},
		// The decoder starts the field of the element from its defaults.
		"a field of an element": {
			target: &[]problemWarned{},
			input:  "- {self: {a: 1}, port: 1}\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(w *problemWarner) { w.A = 9 })),
			},
			want: deprecated,
		},
		// The decode allocates a value for a nil pointer that the target
		// points to, and that value starts from its defaults. So the
		// decoder calls the method once, on the defaults.
		"the target of a nil pointer that the target points to": {
			target: new(*problemModeWarner),
			value:  &legacy,
			input:  "{}\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(w *problemModeWarner) { w.Mode = "legacy" })),
			},
			want: `inner.yaml: warning: mode "legacy"`,
		},
		// The decode starts from the map that the target holds.
		"a map that the target holds": {
			target: &map[problemWarnerKey]int{},
			input:  "a: 1\n",
			want:   deprecated,
		},
		// The decoder starts each key from the defaults of its type.
		"a map whose key type has defaults": {
			target: new(map[problemWarnerKey]int),
			value:  &map[problemWarnerKey]int{"a": 1},
			input:  "a: 1\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(k *problemWarnerKey) { *k = "d" })),
			},
			want: deprecated,
		},
		// The function of TypeDefaults for the key type leaves the key at
		// zero.
		"a map whose key type has a function that sets nothing": {
			target: new(map[problemWarnerKey]int),
			value:  &map[problemWarnerKey]int{"a": 1},
			input:  "a: 1\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(*problemWarnerKey) {})),
			},
			want: deprecated,
		},
		// The struct that holds the map inline has defaults, but the
		// target starts from its own value, so its port stays zero.
		"a map that a struct with defaults holds inline": {
			target: &problemWarnerInline{},
			value:  &problemWarnerInline{Extra: map[problemWarnerKey]int{"a": 1}},
			input:  "a: 1\n",
			opts: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(w *problemWarnerInline) { w.Port = 8080 })),
			},
			want: deprecated,
		},
		// The value below the key validates itself, so the walk decodes
		// the key again to name its path.
		"the key that the self-validation walk spells": {
			target: new(map[problemWarnerKey]problemValid),
			input:  "a: {port: 1}\n",
			want:   deprecated,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			warnings := niceyaml.NewWarnings()

			err := yamltest.FirstDocument(t, tc.input).DecodeInto(warnings.Context(t.Context()), tc.target, tc.opts...)
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.err)
			}

			require.EqualError(t, warnings.Err(), tc.want)

			if tc.value != nil {
				assert.Equal(t, tc.value, tc.target)
			}
		})
	}
}

func TestDocument_Decode_Problems_Context(t *testing.T) {
	t.Parallel()

	type config struct {
		Ending   problemEnding `yaml:"ending"`
		Replicas int           `yaml:"replicas"`
		Timeout  int           `yaml:"timeout"`
	}

	input := stringtest.LinesLF(
		"ending: now",
		"replicas: x",
		"timeout: soon",
	)
	imageInput := stringtest.LinesLF(
		"replicas: x",
		"timeout: soon",
		"image: {pull: always}",
	)

	t.Run("context that goes on", func(t *testing.T) {
		t.Parallel()

		_, err := yamltest.FirstDocument(t, input).Decode[config](t.Context())
		require.EqualError(t, err, stringtest.JoinLF(
			"2 problems",
			"2:11: $.replicas: expected integer, got string",
			"3:10: $.timeout: expected integer, got string",
		))
	})

	// The decoder checks the context only after it reads many nodes, so
	// the decode of a short document still returns its problems.
	t.Run("context that ends in the decode", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		ctx = context.WithValue(ctx, callsKey{}, &problemCalls{cancel: cancel})

		_, err := yamltest.FirstDocument(t, input).Decode[config](ctx)
		require.EqualError(t, err, stringtest.JoinLF(
			"2 problems",
			"2:11: $.replicas: expected integer, got string",
			"3:10: $.timeout: expected integer, got string",
		))
	})

	// The unmarshaler returns the error of the context that it ended. That
	// error ends the decode and comes back alone, without the problem of
	// the later value.
	t.Run("unmarshaler that returns the error of an ended context", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		ctx = context.WithValue(ctx, callsKey{}, &problemCalls{cancel: cancel})

		_, err := yamltest.FirstDocument(t, "z: 1\na: hi\nb: y\n").Decode[struct {
			Z int          `yaml:"z"`
			A problemEnded `yaml:"a"`
			B int          `yaml:"b"`
		}](ctx)
		require.EqualError(t, err, "context canceled")
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, niceyaml.ErrDecode)
	})

	// The method of the mode ends the context at a second call. The decode
	// that fails calls it once, so the context goes on.
	t.Run("text method that ends the context at a second call", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		textEndings.Store("ends-at-second-call", cancel)

		_, err := yamltest.FirstDocument(t, "replicas: x\ntimeout: soon\nmode: ends-at-second-call\n").Decode[struct {
			Replicas int               `yaml:"replicas"`
			Timeout  int               `yaml:"timeout"`
			Mode     problemEndingText `yaml:"mode"`
		}](ctx)
		require.EqualError(t, err, stringtest.JoinLF(
			"2 problems",
			"1:11: $.replicas: expected integer, got string",
			"2:10: $.timeout: expected integer, got string",
		))
		assert.Equal(t, map[string]int{"ends-at-second-call": 1}, endingCalls.take())
		require.NoError(t, ctx.Err())
	})

	// The option names the type its function decodes, so the decoder calls
	// the function once for the image, and reports the timeout.
	t.Run("custom unmarshaler beside other problems", func(t *testing.T) {
		t.Parallel()

		calls := 0
		counting := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(context.Context, *problemPulled, func(any) error) error {
				calls++

				return nil
			}),
		)

		_, err := yamltest.FirstDocument(t, imageInput).Decode[struct {
			Replicas int           `yaml:"replicas"`
			Timeout  int           `yaml:"timeout"`
			Image    problemPulled `yaml:"image"`
		}](t.Context(), counting)
		require.EqualError(t, err, stringtest.JoinLF(
			"2 problems",
			"1:11: $.replicas: expected integer, got string",
			"2:10: $.timeout: expected integer, got string",
		))
		assert.Equal(t, 1, calls)
	})
}

func TestNewSourceFromLayers_Decode_Problems(t *testing.T) {
	t.Parallel()

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	// Own returns a file whose own key holds word, below a comment and a
	// blank line and between a port and a timeout the decoder rejects.
	own := func(word string) string {
		return stringtest.LinesLF("# prod", "", "port: 70000", "own: "+word, "timeout: soon")
	}

	// The decoder names no token for the value it rejects first in each
	// input. The layers hold one file, so their decode reports what a
	// decode of that file reports.
	tcs := map[string]struct {
		err      error
		input    string
		want     string
		opts     []niceyaml.DecodeOption
		panicked bool
	}{
		"one problem": {
			input: "timeout: soon\n",
			want:  `base.yaml:1:10: $.timeout: time: invalid duration "soon"`,
		},
		"duration beside an unknown field": {
			input: "timeout: soon\nextra: 1\n",
			opts:  []niceyaml.DecodeOption{strict},
			want: stringtest.JoinLF(
				"base.yaml: 2 problems",
				`base.yaml:1:10: $.timeout: time: invalid duration "soon"`,
				`base.yaml:2:1: $.extra~: unknown field "extra"`,
			),
		},
		"text value beside a number out of range": {
			input: "tier: mid\nport: 70000\n",
			err:   errUnknownTier,
			want: stringtest.JoinLF(
				"base.yaml: 2 problems",
				`base.yaml:1:7: $.tier: unknown tier "mid"`,
				"base.yaml:2:7: $.port: expected integer from 0 to 65535, got 70000",
			),
		},
		// The rows come in the order of the file, with the rejection of
		// the decoder among them.
		"rejection after the other problems": {
			input: stringtest.LinesLF(
				"extra: 1",
				"port: 70000",
				"tier: mid",
				"timeout: soon",
			),
			opts: []niceyaml.DecodeOption{strict},
			err:  errUnknownTier,
			want: stringtest.JoinLF(
				"base.yaml: 4 problems",
				`base.yaml:1:1: $.extra~: unknown field "extra"`,
				"base.yaml:2:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:3:7: $.tier: unknown tier "mid"`,
				`base.yaml:4:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		// The merged text holds each value on a line of its own, at
		// another position than the file has for it. Each value still
		// reports once, at its place in the file.
		"flow mapping": {
			input: "{port: 70000, timeout: soon, extra: 1}\n",
			opts:  []niceyaml.DecodeOption{strict},
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:1:8: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:1:24: $.timeout: time: invalid duration "soon"`,
				`base.yaml:1:30: $.extra~: unknown field "extra"`,
			),
		},
		"flow mapping below a comment": {
			input: stringtest.LinesLF(
				"# prod",
				"",
				"{tier: mid, port: 70000, timeout: soon}",
			),
			err: errUnknownTier,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				`base.yaml:3:8: $.tier: unknown tier "mid"`,
				"base.yaml:3:19: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:3:35: $.timeout: time: invalid duration "soon"`,
			),
		},
		"alias to a duration": {
			input: stringtest.LinesLF(
				"wait: &wait soon",
				"timeout: *wait",
				"port: 70000",
			),
			want: stringtest.JoinLF(
				"base.yaml: 2 problems",
				`base.yaml:2:10: $.timeout: time: invalid duration "soon"`,
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
			),
		},
		// The merged text leaves out the blank line of each input below,
		// so the unmarshaler reads another position than the file has for
		// its value.
		"unmarshaler error with no location": {
			input: own("plain"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				"base.yaml:4:6: $.own: bad server",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		"unmarshaler error at a position": {
			input: own("position"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				"base.yaml:4:6: bad server",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		"unmarshaler error at a range": {
			input: own("range"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				"base.yaml:4:6: bad server",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		// The error names the port, so it binds there beside the problem
		// of the port itself.
		"unmarshaler error at the path of another problem": {
			input: own("path"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				"base.yaml:3:7: $.port: bad server",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		"unmarshaler error from BindValue": {
			input: own("unplaced"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				"base.yaml:3:7: $.port: bad server",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		// The error binds at the key of the mapping that lacks the key.
		"unmarshaler error at a path the document leaves out": {
			input: own("absent"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:1: $.absent: bad server",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
			),
		},
		// The panic ends the decode, which returns the panic alone, bound
		// at the first key of the mapping.
		"unmarshaler that panics": {
			input: stringtest.LinesLF(
				"# prod",
				"",
				"extra: 1",
				"own: panic",
				"timeout: soon",
			),
			opts:     []niceyaml.DecodeOption{strict},
			err:      errBadServer,
			want:     "base.yaml:3:1: decoder panicked: bad server",
			panicked: true,
		},
		// The range of the error lies past the last line of the file, and
		// the error binds without it.
		"unmarshaler error at a range no line holds": {
			input: own("far"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
				"base.yaml: bad server",
			),
		},
		"unmarshaler error at a path that resolves nowhere": {
			input: own("wildcard"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
				"base.yaml: $.port.*: bad server",
			),
		},
		// The path of the error reads from the value of the unmarshaler.
		"unmarshaler error at a path several keys share": {
			input: own("ambiguous"),
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
				"base.yaml: $.own.1.limit: limit must be at least 1",
			),
		},
		// The position of the error lies in the other source.
		"unmarshaler error bound to another source": {
			input: own("elsewhere"),
			err:   errBadServer,
			want: stringtest.JoinLF(
				"base.yaml: 3 problems",
				"base.yaml:3:7: $.port: expected integer from 0 to 65535, got 70000",
				`base.yaml:5:10: $.timeout: time: invalid duration "soon"`,
				"inner.yaml:1:7: $.port: bad server",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("base.yaml"))

			_, fromLayers := yamltest.Layers(t, doc).Decode[problemTimed](t.Context(), tc.opts...)
			_, fromSource := doc.Source().Decode[problemTimed](t.Context(), tc.opts...)

			for route, err := range map[string]error{"layers": fromLayers, "source": fromSource} {
				require.EqualError(t, err, tc.want, route)

				if tc.panicked {
					requirePanic(t, err)
				} else {
					require.ErrorIs(t, err, niceyaml.ErrDecode, route)
				}

				if tc.err != nil {
					require.ErrorIs(t, err, tc.err, route)
				}
			}

			want := decodeRows(doc, fromSource)
			assert.Equal(t, want, decodeRows(doc, fromLayers))
		})
	}
}

// tier decodes itself from text and reports errUnknownTier for any text
// but "low" and "high".
type tier int

func (t *tier) UnmarshalText(text []byte) error {
	switch string(text) {
	case "low":
		*t = 1
	case "high":
		*t = 2
	default:
		return fmt.Errorf("%w %q", errUnknownTier, text)
	}

	return nil
}

// tierServer holds a value of each kind the decoder returns the error of
// with no token.
type tierServer struct {
	Name    string        `yaml:"name"`
	Timeout time.Duration `yaml:"timeout"`
	Tier    tier          `yaml:"tier"`
}

// aliasedServer is a [tierServer] whose inline field reads the anchor a
// `<<` key names. With the omitempty option beside it, the decoder leaves
// out the entries the `<<` keys bring in.
type aliasedServer struct {
	*StrictBase `yaml:",omitempty,inline,alias"`

	Name string `yaml:"name"`
	Tier tier   `yaml:"tier"`
}

// mirrored decodes itself through a second type with the same fields, so
// the error of a field comes back as the field reported it.
type mirrored struct {
	Name    string       `yaml:"name"`
	Servers []tierServer `yaml:"servers"`
}

func (m *mirrored) UnmarshalYAML(unmarshal func(any) error) error {
	type plain mirrored

	return unmarshal((*plain)(m))
}

// prefixing decodes itself through a second type and puts text of its
// own in front of the error, so no field below it reports that message.
type prefixing struct {
	Server tierServer
}

func (p *prefixing) UnmarshalYAML(unmarshal func(any) error) error {
	err := unmarshal(&p.Server)
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}

	return nil
}

// opaqueValue decodes itself from YAML bytes and rejects any that hold
// the word bad, so its fields mirror nothing in the document.
type opaqueValue struct{}

func (*opaqueValue) UnmarshalYAML(data []byte) error {
	if strings.Contains(string(data), "bad") {
		return errUnmarshal
	}

	return nil
}

// jsonDecoded decodes itself from JSON, which the decoder hands it only
// under niceyaml.JSONUnmarshalers.
type jsonDecoded struct {
	V string `yaml:"v"`
}

func (*jsonDecoded) UnmarshalJSON([]byte) error {
	return errUnmarshal
}

// jsonFielded has an UnmarshalJSON method the decoder calls only under
// niceyaml.JSONUnmarshalers. Without it, the decoder reads its field.
type jsonFielded struct {
	Tier tier `yaml:"tier"`
}

func (*jsonFielded) UnmarshalJSON([]byte) error {
	return nil
}

// tierHolder decodes itself from text and holds a field that decodes
// from text too, which the decoder never reads.
type tierHolder struct {
	Tier tier `yaml:"tier"`
}

func (*tierHolder) UnmarshalText([]byte) error {
	return nil
}

// lockable decodes itself from text unless the value it decodes into is
// locked already, which only a value the caller filled can be.
type lockable struct {
	Text   string
	Locked bool
}

func (l *lockable) UnmarshalText(text []byte) error {
	if l.Locked {
		return errUnmarshal
	}

	l.Text = string(text)

	return nil
}

// rejectsOnce decodes itself by reporting errUnmarshal on the first call
// that the counter in the context of the decode counts, and by panicking
// on every call after it.
type rejectsOnce struct{}

func (*rejectsOnce) UnmarshalYAML(ctx context.Context, _ []byte) error {
	if calls, ok := ctx.Value(panicCallsKey{}).(*atomic.Int32); ok && calls.Add(1) == 1 {
		return errUnmarshal
	}

	panic("decoded twice")
}

// positioned decodes itself from its node and reports an error at the
// position of that node.
type positioned struct{}

func (*positioned) UnmarshalYAML(node ast.Node) error {
	return niceyaml.Invalid(errUnmarshal, niceyaml.AtPosition(position.NewFromToken(node.GetToken())))
}

// spanError returns errSpan at the path of the to, which reads from the
// value that reports it.
func spanError() error {
	return niceyaml.Invalid(errSpan, niceyaml.AtPath(paths.Current().Child("to")))
}

// span decodes itself through a second type with the same fields and
// reports a to below its from, as spanError returns it.
type span struct {
	From int `yaml:"from"`
	To   int `yaml:"to"`
}

func (s *span) UnmarshalYAML(unmarshal func(any) error) error {
	type plain span

	err := unmarshal((*plain)(s))
	if err != nil {
		return err
	}

	if s.To < s.From {
		return spanError()
	}

	return nil
}

// spanNode decodes itself from its node and reports spanError for every
// node.
type spanNode struct{}

func (*spanNode) UnmarshalYAML(ast.Node) error {
	return spanError()
}

// spanBytes decodes itself from YAML bytes and reports spanError for
// every node.
type spanBytes struct{}

func (*spanBytes) UnmarshalYAML(context.Context, []byte) error {
	return spanError()
}

// spanMirror decodes itself through a second type with the same fields,
// so the error of its span comes back as the span reported it.
type spanMirror struct {
	Name string `yaml:"name"`
	Span span   `yaml:"span"`
}

func (m *spanMirror) UnmarshalYAML(unmarshal func(any) error) error {
	type plain spanMirror

	return unmarshal((*plain)(m))
}

// spanWrapper decodes itself as [spanMirror] does and puts text of its
// own in front of the error of its span.
type spanWrapper struct {
	Span span `yaml:"span"`
}

func (w *spanWrapper) UnmarshalYAML(unmarshal func(any) error) error {
	type plain spanWrapper

	err := unmarshal((*plain)(w))
	if err != nil {
		return fmt.Errorf("wrapper: %w", err)
	}

	return nil
}

// spanRebaser decodes itself as [spanMirror] does and puts the error of
// its span under the path of that field itself.
type spanRebaser struct {
	Span span `yaml:"span"`
}

func (r *spanRebaser) UnmarshalYAML(unmarshal func(any) error) error {
	type plain spanRebaser

	//nolint:wrapcheck // The test inspects the error as it is.
	return niceyaml.Rebase(unmarshal((*plain)(r)), paths.Current().Child("span"))
}

// tierNamer decodes itself through a second type with the same fields
// and names its tier in the error of that tier, at a path of its own.
type tierNamer struct {
	Tier tier `yaml:"tier"`
}

func (n *tierNamer) UnmarshalYAML(unmarshal func(any) error) error {
	type plain tierNamer

	return niceyaml.Invalid(unmarshal((*plain)(n)), niceyaml.AtPath(paths.Current().Child("tier")))
}

// reportKey is the context key of the error a [reporting] returns.
type reportKey struct{}

// reporting decodes itself from any value and reports the error the
// context of the decode holds under reportKey.
type reporting struct{}

func (*reporting) UnmarshalYAML(ctx context.Context, _ func(any) error) error {
	err, ok := ctx.Value(reportKey{}).(error)
	if !ok {
		return nil
	}

	return err
}

// rebasing decodes itself through a second type with the same fields
// and puts the error of its item under the path of that field itself.
type rebasing struct {
	Item reporting `yaml:"item"`
}

func (r *rebasing) UnmarshalYAML(unmarshal func(any) error) error {
	type plain rebasing

	//nolint:wrapcheck // The test inspects the error as it is.
	return niceyaml.Rebase(unmarshal((*plain)(r)), paths.Current().Child("item"))
}

// optionDecoded has no method of its own. A function from
// niceyaml.CustomUnmarshaler decodes it.
type optionDecoded struct{}

// cancelKey is the context key of the function canceling calls.
type cancelKey struct{}

// canceling decodes itself with the context of the decode, which it ends
// before it reports errUnmarshal.
type canceling struct{}

func (*canceling) UnmarshalYAML(ctx context.Context, _ []byte) error {
	cancel, ok := ctx.Value(cancelKey{}).(context.CancelFunc)
	if ok {
		cancel()
	}

	return errUnmarshal
}

// tierConfig names a service and its tier, which a T decodes.
type tierConfig[T any] struct {
	Name string `yaml:"name"`
	Tier T      `yaml:"tier"`
}

// wrappedTierWarnings decodes nothing, and its UnmarshalYAML method returns
// two warnings under a heading of its own.
type wrappedTierWarnings struct{}

func (*wrappedTierWarnings) UnmarshalYAML([]byte) error {
	return fmt.Errorf("tier: %w", errors.Join(
		niceyaml.NewWarning(`"mid" is deprecated`),
		niceyaml.NewWarning(`"mid" ends in 2027`),
	))
}

// joinedTierWarnings decodes nothing, and its UnmarshalYAML method returns
// a join of two warnings.
type joinedTierWarnings struct{}

func (*joinedTierWarnings) UnmarshalYAML([]byte) error {
	return errors.Join(
		niceyaml.NewWarning(`"mid" is deprecated`),
		niceyaml.NewWarning(`"mid" ends in 2027`),
	)
}

// summarizedTierWarnings decodes nothing, and its UnmarshalYAML method
// returns a summary of two warnings.
type summarizedTierWarnings struct{}

func (*summarizedTierWarnings) UnmarshalYAML([]byte) error {
	return niceyaml.NewSummary("2 problems",
		niceyaml.NewWarning(`"mid" is deprecated`),
		niceyaml.NewWarning(`"mid" ends in 2027`),
	)
}

// problemHours holds an integer that a document can define in an anchor
// of another type.
type problemHours struct {
	Open int `yaml:"open"`
}

// rejectionServer is an element of [rejectionConfig].
type rejectionServer struct {
	Host  string `yaml:"host"`
	Port  int    `yaml:"port"`
	Small int8   `yaml:"small"`
	Wide  uint16 `yaml:"wide"`
}

// rejectionConfig holds a field of each kind the go-yaml decoder rejects
// a value for with a token of the source.
type rejectionConfig struct {
	When    time.Time         `yaml:"when"`
	Labels  map[string]string `yaml:"labels"`
	Counts  map[int]int       `yaml:"counts"`
	Name    string            `yaml:"name"`
	Servers []rejectionServer `yaml:"servers"`
	One     rejectionServer   `yaml:"one"`
	Top     int               `yaml:"top"`
	Ratio   float64           `yaml:"ratio"`
	Wait    time.Duration     `yaml:"wait"`
	On      bool              `yaml:"on"`
}

// requireNamedPath returns the path srcErr carries, after checking that
// want, the message of the error, names that path behind its position.
func requireNamedPath(t *testing.T, srcErr *niceyaml.SourceError, want string) paths.Path {
	t.Helper()

	path := yamltest.PathOf(t, srcErr)
	assert.Contains(t, want, ": "+path.String()+": ")

	return path
}

func TestDocument_Decode_Rejection(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		opts  []niceyaml.DecodeOption
	}{
		"scalar in an element": {
			input: stringtest.LinesLF(
				"servers:",
				"  - host: h",
				"    port: abc",
			),
			want: "3:11: $.servers[0].port: expected integer, got string",
		},
		"block mapping for an integer": {
			input: stringtest.LinesLF(
				"top:",
				"  a: 1",
				"  b: 2",
			),
			want: "1:1: $.top: expected integer, got mapping",
		},
		"block mapping for a string in a map": {
			input: stringtest.LinesLF(
				"labels:",
				"  a:",
				"    b: 1",
			),
			want: "2:3: $.labels.a: expected string, got mapping",
		},
		"block sequence for an integer": {
			input: stringtest.LinesLF(
				"top:",
				"  - 1",
				"  - 2",
			),
			want: "1:1: $.top: expected integer, got sequence",
		},
		"flow sequence for a string": {
			input: "name: [a, b]\n",
			want:  "1:1: $.name: expected string, got sequence",
		},
		"flow mapping for an integer": {
			input: "top: {a: 1}\n",
			want:  "1:1: $.top: expected integer, got mapping",
		},
		"empty flow sequence for an integer": {
			input: "top: []\n",
			want:  "1:1: $.top: expected integer, got sequence",
		},
		"string for a sequence": {
			input: "servers: abc\n",
			want:  "1:10: $.servers: expected sequence, got string",
		},
		"string for a mapping": {
			input: "one: abc\n",
			want:  "1:6: $.one: expected mapping, got string",
		},
		"block sequence for a mapping": {
			input: stringtest.LinesLF("one:", "  - a"),
			want:  "1:1: $.one: expected mapping, got sequence",
		},
		"sequence element for a mapping": {
			input: stringtest.LinesLF("servers:", "  - - a"),
			want:  "2:3: $.servers[0]: expected mapping, got sequence",
		},
		"integer for a sequence": {
			input: "servers: 5\n",
			want:  "1:10: $.servers: expected sequence, got integer",
		},
		"boolean for a mapping": {
			input: "one: true\n",
			want:  "1:6: $.one: expected mapping, got boolean",
		},
		"block scalar for a mapping": {
			input: stringtest.LinesLF("one: |", "  abc"),
			want:  "1:6: $.one: expected mapping, got string",
		},
		"anchored scalar": {
			input: "top: &t abc\n",
			want:  "1:9: $.top: expected integer, got string",
		},
		"tagged scalar": {
			input: "top: !!str abc\n",
			want:  "1:12: $.top: expected integer, got string",
		},
		"map key": {
			input: stringtest.LinesLF("counts:", "  x: 1"),
			want:  "2:3: $.counts.x~: expected integer, got string",
		},
		"explicit map key": {
			input: stringtest.LinesLF(
				"counts:",
				"  ? x",
				"  : 1",
			),
			want: "2:5: $.counts.x~: expected integer, got string",
		},
		"map value": {
			input: stringtest.LinesLF("counts:", "  1: x"),
			want:  "2:6: $.counts.1: expected integer, got string",
		},
		"key a path quotes": {
			input: stringtest.LinesLF("labels:", `  "a.b": [1]`),
			want:  "2:3: $.labels.'a.b': expected string, got sequence",
		},
		"overflow of a signed integer": {
			input: stringtest.LinesLF("servers:", "  - small: 300"),
			want:  "2:12: $.servers[0].small: expected integer from -128 to 127, got 300",
		},
		"negative for an unsigned integer": {
			input: stringtest.LinesLF("servers:", "  - wide: -1"),
			want:  "2:11: $.servers[0].wide: expected integer from 0 to 65535, got -1",
		},
		"overflow of an unsigned integer": {
			input: "one: {wide: 70000}\n",
			want:  "1:13: $.one.wide: expected integer from 0 to 65535, got 70000",
		},
		"float past an integer": {
			input: "one: {small: 1e10}\n",
			want:  "1:14: $.one.small: expected integer from -128 to 127, got 1e10",
		},
		"boolean for an integer": {
			input: "top: true\n",
			want:  "1:6: $.top: expected integer, got boolean",
		},
		"integer for a boolean": {
			input: "on: 5\n",
			want:  "1:5: $.on: expected boolean, got integer",
		},
		"mapping for a float": {
			input: "ratio: {a: 1}\n",
			want:  "1:1: $.ratio: expected float, got mapping",
		},
		"sequence for a timestamp": {
			input: "when: [1]\n",
			want:  "1:1: $.when: expected timestamp, got sequence",
		},
		"sequence for a duration": {
			input: "wait: [1]\n",
			want:  "1:1: $.wait: expected duration, got sequence",
		},
		"tagged null for an integer": {
			input: "top: !!null x\n",
			want:  "1:13: $.top: expected integer, got null",
		},
		"binary for an integer": {
			input: "top: !!binary YWJj\n",
			want:  "1:15: $.top: expected integer, got binary",
		},
		"timestamp for an integer": {
			input: "top: !!timestamp 2020-01-01\n",
			want:  "1:18: $.top: expected integer, got timestamp",
		},
		"ordered mapping for an integer": {
			input: "top: {a: 1}\n",
			opts:  []niceyaml.DecodeOption{niceyaml.WithYAMLOrderedMaps(true)},
			want:  "1:1: $.top: expected integer, got mapping",
		},
		"unknown field": {
			input: "name: x\nfoo: 1\n",
			opts:  []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)},
			want:  `2:1: $.foo~: unknown field "foo"`,
		},
		"unknown field in an element": {
			input: stringtest.LinesLF("servers:", "  - zzz: 1"),
			opts:  []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)},
			want:  `2:5: $.servers[0].zzz~: unknown field "zzz"`,
		},
		"alias with no anchor": {
			input: "top: *nope\n",
			want:  `1:6: $.top: could not find alias "nope"`,
		},
		"value beside a reused anchor name": {
			input: stringtest.LinesLF(
				"a: &x 1",
				"b: &x 2",
				"top: abc",
			),
			want: "3:6: $.top: expected integer, got string",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			var v rejectionConfig

			err := dd.DecodeInto(t.Context(), &v, tc.opts...)
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)
			require.NoError(t, srcErr.Unresolved())

			path := requireNamedPath(t, srcErr, tc.want)

			// The message names no Go type or field.
			for _, word := range []string{"unmarshal", "Go ", "struct", "interface"} {
				assert.NotContains(t, srcErr.Message(), word)
			}

			// The rejection binds where an error at its path binds, as one
			// from a validator does.
			atPath := yamltest.RequireSourceError(t, dd.Bind(niceyaml.NewError("at the path", niceyaml.AtPath(path))))
			require.NoError(t, atPath.Unresolved())

			_, near := atPath.Nearest()
			require.False(t, near, "the path selects nothing")
			assert.Equal(t, yamltest.RangeOf(t, atPath), yamltest.RangeOf(t, srcErr))

			// The position of the error lies at the path: on the key for
			// the path of a key, and at or inside the value for any other.
			pos := yamltest.PositionOf(t, srcErr)

			under, ok := dd.PathAt(pos)
			require.True(t, ok)

			if strings.HasSuffix(path.String(), "~") {
				assert.Equal(t, path, under)

				return
			}

			_, ok = under.CutPrefix(path)
			assert.True(t, ok, "position %s lies at %s", pos, under)
		})
	}
}

func TestDocument_Decode_Rejection_Aliases(t *testing.T) {
	t.Parallel()

	// A rejection of a value that an alias or a `<<` merge key brings in
	// names the path of that use, at the position of the text of the
	// anchor, as a schema error does.
	tcs := map[string]struct {
		input string
		want  string
		// The path of the place that the anchor defines the value at.
		anchor string
		opts   []niceyaml.DecodeOption
	}{
		"value an alias reads": {
			input: stringtest.LinesLF(
				"defs:",
				"  p: &p abc",
				"servers:",
				"  - port: *p",
			),
			want:   "2:9: $.servers[0].port: expected integer, got string",
			anchor: "$.defs.p",
		},
		"value inside a mapping an alias reads": {
			input: stringtest.LinesLF(
				"defs: &d {port: abc}",
				"one: *d",
			),
			want:   "1:17: $.one.port: expected integer, got string",
			anchor: "$.defs.port",
		},
		"value a merge key brings in": {
			input: stringtest.LinesLF(
				"defs: &d",
				"  port: abc",
				"servers:",
				"  - <<: *d",
				"    host: h",
			),
			want:   "2:9: $.servers[0].port: expected integer, got string",
			anchor: "$.defs.port",
		},
		"unknown field a merge key brings in": {
			input: stringtest.LinesLF(
				"labels: &d",
				"  zzz: 1",
				"one:",
				"  <<: *d",
			),
			opts:   []niceyaml.DecodeOption{niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)},
			want:   `2:3: $.one.zzz~: unknown field "zzz"`,
			anchor: "$.labels.zzz~",
		},
		"unknown field under an allowed prefix": {
			input: stringtest.LinesLF(
				"x-defs: &d {zzz: 1}",
				"one: *d",
			),
			opts: []niceyaml.DecodeOption{
				niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
				niceyaml.WithAllowedFieldPrefixes("x-"),
			},
			want:   `1:13: $.one.zzz~: unknown field "zzz"`,
			anchor: "$.x-defs.zzz~",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			var v rejectionConfig

			err := dd.DecodeInto(t.Context(), &v, tc.opts...)
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)
			require.NoError(t, srcErr.Unresolved())

			path := requireNamedPath(t, srcErr, tc.want)

			// The path resolves through the use to the value.
			_, err = dd.At(path)
			require.NoError(t, err)

			// The position lies where the anchor defines the value.
			under, ok := dd.PathAt(yamltest.PositionOf(t, srcErr))
			require.True(t, ok)
			assert.Equal(t, tc.anchor, under.String())
		})
	}
}

func TestDocument_Decode_Rejection_GoTypes(t *testing.T) {
	t.Parallel()

	// An inline field that takes the value of the anchor a `<<` key names.
	// The decoder assigns the value as it decoded the anchor, and rejects
	// one of any Go type but the type of the field.
	type aliased struct {
		*StrictBase `yaml:",inline,alias"`

		B int `yaml:"b"`
	}

	type other struct {
		A int `yaml:"a"`
	}

	// An endless pointer type never reaches a value that is not a pointer.
	type endless *endless

	merge := stringtest.LinesLF(
		"defs: &d",
		"  a: 1",
		"v:",
		"  <<: *d",
		"  b: 1",
	)

	tcs := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
		input  string
		want   string
	}{
		"channel": {
			decode: decodeAs[struct {
				V chan int `yaml:"v"`
			}](),
			input: "v: 5\n",
			want:  "1:4: $.v: expected no value, got integer",
		},
		"pointer to a channel": {
			decode: decodeAs[struct {
				V *chan int `yaml:"v"`
			}](),
			input: "v: {a: 1}\n",
			want:  "1:1: $.v: expected no value, got mapping",
		},
		"function": {
			decode: decodeAs[struct {
				V func() `yaml:"v"`
			}](),
			input: "v: abc\n",
			want:  "1:4: $.v: expected no value, got string",
		},
		"complex number": {
			decode: decodeAs[struct {
				V complex128 `yaml:"v"`
			}](),
			input: "v: 5\n",
			want:  "1:4: $.v: expected no value, got integer",
		},
		"element of an array of complex numbers": {
			decode: decodeAs[struct {
				V [2]complex64 `yaml:"v"`
			}](),
			input: "v: [1.5]\n",
			want:  "1:5: $.v[0]: expected no value, got float",
		},
		"value of a map of functions": {
			decode: decodeAs[struct {
				V map[string]func() `yaml:"v"`
			}](),
			input: "v: {a: true}\n",
			want:  "1:8: $.v.a: expected no value, got boolean",
		},
		"unsafe pointer": {
			decode: decodeAs[struct {
				V unsafe.Pointer `yaml:"v"`
			}](),
			input: "v: 5\n",
			want:  "1:4: $.v: expected no value, got integer",
		},
		"endless pointer type at a string": {
			decode: decodeAs[struct {
				V endless `yaml:"v"`
			}](),
			input: "v: abc\n",
			want:  "1:4: $.v: expected no value, got string",
		},
		"endless pointer type at an integer": {
			decode: decodeAs[struct {
				V endless `yaml:"v"`
			}](),
			input: "v: 5\n",
			want:  "1:4: $.v: expected no value, got integer",
		},
		"endless pointer type at a mapping": {
			decode: decodeAs[struct {
				V endless `yaml:"v"`
			}](),
			input: "v: {a: 1}\n",
			want:  "1:1: $.v: expected no value, got mapping",
		},
		"endless pointer type at a sequence": {
			decode: decodeAs[endless](),
			input:  "[1]\n",
			want:   "1:1: $: expected no value, got sequence",
		},
		"anchor read into an interface": {
			decode: decodeAs[struct {
				Defs any     `yaml:"defs"`
				V    aliased `yaml:"v"`
			}](),
			input: merge,
			want:  "1:1: $.defs: expected mapping, got value of another type",
		},
		"anchor read into another struct": {
			decode: decodeAs[struct {
				Defs *other  `yaml:"defs"`
				V    aliased `yaml:"v"`
			}](),
			input: merge,
			want:  "1:1: $.defs: expected mapping, got mapping of another type",
		},
		"anchor read into a map": {
			decode: decodeAs[struct {
				Defs map[string]int `yaml:"defs"`
				V    aliased        `yaml:"v"`
			}](),
			input: merge,
			want:  "1:1: $.defs: expected mapping, got mapping of another type",
		},
		"anchor read into no field": {
			decode: decodeAs[struct {
				V aliased `yaml:"v"`
			}](),
			input: merge,
			want:  "1:1: $.defs: expected mapping, got mapping of another type",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			// The decoder reports the two Go types it compared, and the
			// message spells neither of them.
			var typeErr *yaml.TypeError

			require.ErrorAs(t, err, &typeErr)

			srcErr := yamltest.RequireSourceError(t, err)

			for _, typ := range []reflect.Type{typeErr.DstType, typeErr.SrcType} {
				// The kinds integer, string, and boolean hold the names of
				// the Go types int, string, and bool.
				if spelled := typ.String(); !slices.Contains([]string{"int", "string", "bool"}, spelled) {
					assert.NotContains(t, srcErr.Message(), spelled)
				}
			}

			for _, word := range []string{"chan", "func", "complex", "unsafe", "interface", "struct", "map[", "*", "niceyaml"} {
				assert.NotContains(t, srcErr.Message(), word)
			}
		})
	}
}

func TestDocument_Decode_Rejection_GoYAMLError(t *testing.T) {
	t.Parallel()

	// The message reads in YAML terms, and [errors.As] still finds the
	// error the decoder returned, with its Go types.
	t.Run("type mismatch", func(t *testing.T) {
		t.Parallel()

		var v rejectionConfig

		err := yamltest.FirstDocument(t, "top: abc\n").DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "1:6: $.top: expected integer, got string")

		got, ok := errors.AsType[*yaml.TypeError](err)
		require.True(t, ok)
		assert.Equal(t, reflect.TypeFor[int](), got.DstType)
		assert.Equal(t, reflect.TypeFor[string](), got.SrcType)
		assert.NotNil(t, got.StructFieldName)
	})

	// A rejection through an alias reports the path of the use, and its
	// cause is still the error the decoder returned.
	t.Run("type mismatch through an alias", func(t *testing.T) {
		t.Parallel()

		var v rejectionConfig

		err := yamltest.FirstDocument(t, "name: &b abc\ntop: *b\n").DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "1:10: $.top: expected integer, got string")

		got, ok := errors.AsType[*yaml.TypeError](err)
		require.True(t, ok)
		assert.Equal(t, reflect.TypeFor[int](), got.DstType)
		assert.Equal(t, reflect.TypeFor[string](), got.SrcType)
		assert.NotNil(t, got.StructFieldName)
	})

	// Two uses read one value as different Go types. The problem of each
	// use wraps an error with the Go type of that use.
	t.Run("type mismatch through two aliases", func(t *testing.T) {
		t.Parallel()

		var v struct {
			D any `yaml:"d"`
			A struct {
				Open int `yaml:"open"`
			} `yaml:"a"`
			B struct {
				Open bool `yaml:"open"`
			} `yaml:"b"`
		}

		err := yamltest.FirstDocument(t, "d: &d {open: abc}\na: *d\nb: *d\n").DecodeInto(t.Context(), &v)
		require.Error(t, err)

		want := map[string]reflect.Type{
			"$.a.open": reflect.TypeFor[int](),
			"$.b.open": reflect.TypeFor[bool](),
		}
		got := map[string]reflect.Type{}

		for problem := range niceyaml.NewErrorTree(err).Problems() {
			path, ok := problem.Path()
			require.True(t, ok)

			typeErr, ok := errors.AsType[*yaml.TypeError](problem.Err)
			require.True(t, ok, path.String())

			got[path.String()] = typeErr.DstType
		}

		assert.Equal(t, want, got)
	})

	// Two uses in two struct types read one value the same way. The
	// decoder rejects each use with an error of its own, which names the
	// struct field of that use.
	t.Run("same type mismatch through two aliases", func(t *testing.T) {
		t.Parallel()

		var v struct {
			D any `yaml:"d"`
			A struct {
				Open int `yaml:"open"`
			} `yaml:"a"`
			B struct {
				Open int `yaml:"open"`
			} `yaml:"b"`
		}

		err := yamltest.FirstDocument(t, "d: &d {open: abc}\na: *d\nb: *d\n").DecodeInto(t.Context(), &v)
		require.Error(t, err)

		got := map[string]string{}

		for problem := range niceyaml.NewErrorTree(err).Problems() {
			path, ok := problem.Path()
			require.True(t, ok)

			typeErr, ok := errors.AsType[*yaml.TypeError](problem.Err)
			require.True(t, ok, path.String())
			assert.Equal(t, reflect.TypeFor[int](), typeErr.DstType, path.String())
			assert.Equal(t, reflect.TypeFor[string](), typeErr.SrcType, path.String())
			require.NotNil(t, typeErr.StructFieldName, path.String())

			got[path.String()] = *typeErr.StructFieldName
		}

		assert.Equal(t, map[string]string{"$.a.open": ".A", "$.b.open": ".B"}, got)
	})

	t.Run("overflow", func(t *testing.T) {
		t.Parallel()

		var v rejectionConfig

		err := yamltest.FirstDocument(t, "one: {small: 300}\n").DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "1:14: $.one.small: expected integer from -128 to 127, got 300")

		got, ok := errors.AsType[*yaml.OverflowError](err)
		require.True(t, ok)
		assert.Equal(t, reflect.TypeFor[int8](), got.DstType)
		assert.Equal(t, "300", got.SrcNum)
	})

	t.Run("unexpected node", func(t *testing.T) {
		t.Parallel()

		var v rejectionConfig

		err := yamltest.FirstDocument(t, "servers: abc\n").DecodeInto(t.Context(), &v)
		require.EqualError(t, err, "1:10: $.servers: expected sequence, got string")

		got, ok := errors.AsType[*yaml.UnexpectedNodeTypeError](err)
		require.True(t, ok)
		assert.Equal(t, ast.SequenceType, got.Expected)
		assert.Equal(t, ast.StringType, got.Actual)
	})

	t.Run("unknown field", func(t *testing.T) {
		t.Parallel()

		var v rejectionConfig

		err := yamltest.FirstDocument(t, "foo: 1\n").
			DecodeInto(t.Context(), &v, niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
		require.EqualError(t, err, `1:1: $.foo~: unknown field "foo"`)

		got, ok := errors.AsType[*yaml.UnknownFieldError](err)
		require.True(t, ok)
		assert.Equal(t, `unknown field "foo"`, got.GetMessage())
	})
}

// requireSentinels checks that err matches each sentinel in want, and
// none of the other sentinels a decode or the parse reports a problem
// with.
func requireSentinels(t *testing.T, err error, want ...error) {
	t.Helper()

	sentinels := []error{
		niceyaml.ErrDecode,
		niceyaml.ErrSyntax,
		niceyaml.ErrUnknownField,
		niceyaml.ErrWrongKind,
		niceyaml.ErrOverflow,
		niceyaml.ErrOutOfRange,
	}

	for _, sentinel := range sentinels {
		if slices.Contains(want, sentinel) {
			require.ErrorIs(t, err, sentinel)
		} else {
			assert.NotErrorIs(t, err, sentinel)
		}
	}
}

func TestDocument_Decode_Rejection_Label(t *testing.T) {
	t.Parallel()

	// The target holds a field of each kind whose rejection a decode
	// labels, and of each kind whose error it gives no label.
	type target struct {
		Addr   netip.Addr               `yaml:"addr"`
		Bare   bareReparsingUnmarshaler `yaml:"bare"`
		Self   opaqueValue              `yaml:"self"`
		Option optionDecoded            `yaml:"option"`
		One    rejectionServer          `yaml:"one"`
		Wait   time.Duration            `yaml:"wait"`
		Ratio  float64                  `yaml:"ratio"`
		Top    int                      `yaml:"top"`
		Tier   tier                     `yaml:"tier"`
	}

	strict := niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)

	// The function decodes the value as an int8 and puts text of its own
	// in front of the rejection.
	wrapping := niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
		func(_ context.Context, _ *optionDecoded, decode func(any) error) error {
			var small int8

			err := decode(&small)
			if err != nil {
				return fmt.Errorf("option: %w", err)
			}

			return nil
		},
	))

	refs := yamltest.References("base: &base {small: 300}\n")

	tcs := map[string]struct {
		input string
		// The message of the one problem the decode reports.
		want string
		// The sentinels that problem matches.
		err    []error
		opts   []niceyaml.DecodeOption
		source []niceyaml.SourceOption
	}{
		"unknown field": {
			input: "other: 1\n",
			opts:  []niceyaml.DecodeOption{strict},
			want:  `unknown field "other"`,
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrUnknownField},
		},
		"scalar for a mapping": {
			input: "one: abc\n",
			want:  "expected mapping, got string",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
		},
		"mapping for a scalar": {
			input: "top: {a: 1}\n",
			want:  "expected integer, got mapping",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
		},
		// The decode words this rejection itself, so its chain holds no
		// go-yaml error to name its kind.
		"sequence for a value that decodes from text": {
			input: "addr: [1]\n",
			want:  "expected string, got sequence",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
		},
		// The decoder reports a type error for a number no float64 holds.
		"number too large for a float": {
			input: "ratio: 1e400\n",
			want:  "expected float, got string",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
		},
		"number past the range of an int8": {
			input: "one: {small: 300}\n",
			want:  "expected integer from -128 to 127, got 300",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrOverflow},
		},
		// The decoder reports an overflow for an infinity in an integer.
		"infinity for an integer": {
			input: "one: {small: .inf}\n",
			want:  "expected integer from -128 to 127, got +Inf",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrOverflow},
		},
		"number an alias reads from a reference document": {
			input:  "one: *base\n",
			source: []niceyaml.SourceOption{refs},
			want:   "expected integer from -128 to 127, got 300",
			err:    []error{niceyaml.ErrDecode, niceyaml.ErrOverflow},
		},
		"rejection a custom unmarshaler wraps": {
			input: "option: 300\n",
			opts:  []niceyaml.DecodeOption{wrapping},
			want:  "option: expected integer from -128 to 127, got 300",
			err:   []error{niceyaml.ErrDecode, niceyaml.ErrOverflow},
		},
		"error of an UnmarshalYAML method": {
			input: "self: bad\n",
			want:  "unmarshaler rejected the value",
			err:   []error{niceyaml.ErrDecode},
		},
		"error of an UnmarshalText method": {
			input: "tier: mid\n",
			want:  `unknown tier "mid"`,
			err:   []error{niceyaml.ErrDecode},
		},
		"duration that does not parse": {
			input: "wait: soon\n",
			want:  `time: invalid duration "soon"`,
			err:   []error{niceyaml.ErrDecode},
		},
		"alias with no anchor": {
			input: "top: *nope\n",
			want:  `could not find alias "nope"`,
			err:   []error{niceyaml.ErrDecode},
		},
		"syntax error": {
			input: "top: [1\n",
			want:  "sequence end token ']' not found",
			err:   []error{niceyaml.ErrSyntax},
		},
		"duplicate key": {
			input: "top: 1\ntop: 2\n",
			want:  `mapping key "top" already defined at [1:1]`,
			err:   []error{niceyaml.ErrSyntax},
		},
		"duplicate alias key": {
			input: "k: &k abc\n*k : 1\n*k : 2\n",
			want:  `mapping key "*k" already defined at [2:1]`,
			err:   []error{niceyaml.ErrSyntax},
		},
		"duplicate flow collection key": {
			input: "{[a]: 1, [a]: 2}\n",
			want:  `mapping key "[a]" already defined at [1:2]`,
			err:   []error{niceyaml.ErrSyntax},
		},
		"duplicate flow collection key before a later error": {
			input: "{[a]: 1, [a]: 2, b: [- c]}\n",
			want:  `mapping key "[a]" already defined at [1:2]`,
			err:   []error{niceyaml.ErrSyntax},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input, tc.source...).Decode[target](t.Context(), tc.opts...)
			require.Error(t, err)

			problem := yamltest.OnlyProblem(t, err)
			assert.Equal(t, tc.want, problem.Message())
			requireSentinels(t, problem.Err, tc.err...)
		})
	}

	// The method returns the error of a go-yaml decode of its bytes, with
	// go-yaml's text. The message decides the label, so the go-yaml error
	// in the chain gives the problem none.
	t.Run("go-yaml error of an UnmarshalYAML method", func(t *testing.T) {
		t.Parallel()

		_, err := niceyaml.NewSourceFromString("bare: {name: abc}\n").Decode[target](t.Context())
		require.Error(t, err)

		problem := yamltest.OnlyProblem(t, err)
		requireSentinels(t, problem.Err, niceyaml.ErrDecode)
		require.ErrorAs(t, problem.Err, new(*yaml.UnexpectedNodeTypeError))
	})

	// A summary matches each label that one of its problems matches, and
	// a problem matches no label but its own.
	t.Run("several problems", func(t *testing.T) {
		t.Parallel()

		input := stringtest.LinesLF(
			"other: 1",
			"top: abc",
			"one: {small: 300}",
			"addr: [1]",
			"wait: soon",
		)

		_, err := niceyaml.NewSourceFromString(input).Decode[target](t.Context(), strict)
		require.Error(t, err)
		requireSentinels(t, err,
			niceyaml.ErrDecode, niceyaml.ErrUnknownField, niceyaml.ErrWrongKind, niceyaml.ErrOverflow)

		want := [][]error{
			{niceyaml.ErrDecode, niceyaml.ErrUnknownField},
			{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
			{niceyaml.ErrDecode, niceyaml.ErrOverflow},
			{niceyaml.ErrDecode, niceyaml.ErrWrongKind},
			{niceyaml.ErrDecode},
		}

		problems := slices.Collect(niceyaml.Problems(err))
		require.Len(t, problems, len(want))

		for i, problem := range problems {
			requireSentinels(t, problem.Err, want[i]...)
		}
	})
}

func TestDocument_Decode_Rejection_Scoped(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocumentWithPath(t, stringtest.Input(`
		defs: &d
		  port: abc
		servers:
		  - host: h
		    port: xyz
		  - <<: *d
	`), "s.yaml")

	tcs := map[string]struct {
		scope string
		want  string
	}{
		// The path starts at `$`, so the scope of the Node does not go
		// in front of it a second time.
		"value inside the scope": {
			scope: "$.servers[0]",
			want:  "s.yaml:5:11: $.servers[0].port: expected integer, got string",
		},
		// The merge key brings the value in from outside the scope. The
		// path names the use inside the scope, and the position the place
		// where the anchor defines the value.
		"value a merge key brings in from outside the scope": {
			scope: "$.servers[1]",
			want:  "s.yaml:2:9: $.servers[1].port: expected integer, got string",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			scoped := yamltest.At(t, doc, paths.MustParse(tc.scope))

			_, err := scoped.Decode[rejectionServer](t.Context())
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)

			path := requireNamedPath(t, srcErr, tc.want)

			// The error stays bound to the Node that decoded, and its
			// path resolves from the root of the document.
			assert.Same(t, scoped, yamltest.BoundNode(t, srcErr))
			assert.Same(t, doc, yamltest.BoundDocument(t, srcErr))

			ranges, err := yamltest.BoundDocument(t, srcErr).Ranges(path)
			require.NoError(t, err)
			require.Len(t, ranges, 1)
			assert.Equal(t, ranges[0].Start, yamltest.PositionOf(t, srcErr))
		})
	}

	// The decoder rejects the anchor that the merge key names, and the
	// decode cannot tie the rejection to the use. The error keeps the path
	// where the document writes the value, outside the scope.
	t.Run("rejection the decode cannot tie to a use", func(t *testing.T) {
		t.Parallel()

		type merged struct {
			B int `yaml:"b"`
		}

		doc := yamltest.FirstDocumentWithPath(t, stringtest.LinesLF(
			"defs: &d [1]",
			"v:",
			"  <<: *d",
			"  b: 1",
		), "s.yaml")

		scoped := yamltest.At(t, doc, paths.MustParse("$.v"))

		_, err := scoped.Decode[merged](t.Context())
		require.EqualError(t, err, "s.yaml:1:11: $.defs[0]: expected mapping, got integer")
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)
		assert.Same(t, scoped, yamltest.BoundNode(t, srcErr))
	})

	// An inline field that reads the anchor of a `<<` merge key reads an
	// anchor outside the scope as the decode of the whole document reads
	// it. A map takes the entries of the anchor. A struct rejects the
	// value that the decoder reads for the anchor, as the decode of the
	// whole document rejects it.
	t.Run("inline alias field reads an anchor outside the scope", func(t *testing.T) {
		t.Parallel()

		type mapped struct {
			Base map[string]any `yaml:",inline,alias"`
			B    int            `yaml:"b"`
		}

		type aliased struct {
			*StrictBase `yaml:",inline,alias"`

			B int `yaml:"b"`
		}

		doc := yamltest.FirstDocumentWithPath(t, stringtest.LinesLF(
			"defs: &d",
			"  a: 1",
			"v:",
			"  <<: *d",
			"  b: 2",
		), "s.yaml")

		scoped := yamltest.At(t, doc, paths.MustParse("$.v"))

		got, err := scoped.Decode[mapped](t.Context())
		require.NoError(t, err)

		whole, err := doc.Decode[struct {
			V mapped `yaml:"v"`
		}](t.Context())
		require.NoError(t, err)
		assert.Equal(t, mapped{Base: map[string]any{"a": uint64(1)}, B: 2}, got)
		assert.Equal(t, whole.V, got)

		_, err = scoped.Decode[aliased](t.Context())
		require.EqualError(t, err, "s.yaml:1:1: $.defs: expected mapping, got mapping of another type")
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)
		assert.Same(t, scoped, yamltest.BoundNode(t, srcErr))
	})
}

// A rejection at the root of a Node at an alias binds at the alias, under
// the path of the Node, whatever the form of the alias. The view of the
// Node thus holds the error.
func TestDocument_Decode_Rejection_AliasRoot(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		opts  []niceyaml.SourceOption
		input string
		path  paths.Path
		want  string
	}{
		"alias": {
			input: stringtest.LinesLF("base: &x {port: 80}", "c: *x"),
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:2:4: $.c: expected integer, got mapping",
		},
		"tagged alias": {
			input: stringtest.LinesLF("base: &x {port: 80}", "d: !t *x"),
			path:  paths.Doc().Child("d"),
			want:  "a.yaml:2:7: $.d: expected integer, got mapping",
		},
		"alias element": {
			input: stringtest.LinesLF("base: &x {port: 80}", "list:", "  - *x"),
			path:  paths.Doc().Child("list").Index(0),
			want:  "a.yaml:3:5: $.list[0]: expected integer, got mapping",
		},
		"alias of a block mapping": {
			input: stringtest.LinesLF("base: &x", "  port: 80", "c: *x"),
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:3:4: $.c: expected integer, got mapping",
		},
		"alias of a scalar": {
			input: stringtest.LinesLF("base: &x one", "c: *x"),
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:2:4: $.c: expected integer, got string",
		},
		"alias of a hidden entry": {
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			input: stringtest.LinesLF("a: &x {k: 1}", "a: 2", "c: *x"),
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:3:4: $.c: expected integer, got mapping",
		},
		"alias of a hidden merge value": {
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			input: stringtest.LinesLF("m:", "  <<: &x {k: 1}", "  <<: {j: 2}", "c: *x"),
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:4:4: $.c: expected integer, got mapping",
		},
		"alias in a document that reuses another anchor name": {
			input: stringtest.LinesLF("u: &y 1", "v: &y 2", "a: &x {p: 1}", "b: *x"),
			path:  paths.Doc().Child("b"),
			want:  "a.yaml:4:4: $.b: expected integer, got mapping",
		},
		"alias whose anchor name a later anchor reuses": {
			input: stringtest.LinesLF("a: &x {p: 1}", "b: *x", "c: &x 2", "d: *x"),
			path:  paths.Doc().Child("b"),
			want:  "a.yaml:2:4: $.b: expected integer, got mapping",
		},
		"alias to a reference": {
			opts:  []niceyaml.SourceOption{yamltest.References("base: &x {port: 80}\n")},
			input: "c: *x\n",
			path:  paths.Doc().Child("c"),
			want:  "a.yaml:1:4: $.c: expected integer, got mapping",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, append(tc.opts, niceyaml.WithName("a.yaml"))...)
			n := yamltest.At(t, doc, tc.path)

			_, err := n.Decode[int](t.Context())
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)
			assert.True(t, srcErr.Annotate(n.View()))
		})
	}

	// The anchor itself is no alias, so a rejection there binds at the
	// anchor.
	t.Run("anchor", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(
			t,
			stringtest.LinesLF("base: &x {port: 80}", "c: *x"),
			niceyaml.WithName("a.yaml"),
		)
		n := yamltest.At(t, doc, paths.Doc().Child("base"))

		_, err := n.Decode[int](t.Context())
		require.EqualError(t, err, "a.yaml:1:1: $.base: expected integer, got mapping")
	})

	// A decode of an enclosing Node reads the alias below its root, so the
	// same rejection binds at the anchor under the path of the alias.
	t.Run("enclosing node", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(
			t,
			stringtest.LinesLF("base: &x {port: 80}", "c: *x"),
			niceyaml.WithName("a.yaml"),
		)

		_, err := doc.Decode[struct {
			C int `yaml:"c"`
		}](t.Context())
		require.EqualError(t, err, "a.yaml:1:1: $.c: expected integer, got mapping")
	})
}

func TestDocument_Decode_Rejection_Unselected(t *testing.T) {
	t.Parallel()

	t.Run("path that selects another entry", func(t *testing.T) {
		t.Parallel()

		// The document may hold the key twice, and a decode into a map
		// reads every entry, so the decoder rejects the value of the
		// second. A path through the key selects the third, so the error
		// binds at the token the decoder reported, and the path names
		// the value in the message.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF(
			"name: 1",
			"name: y",
			"name: 3",
		), niceyaml.WithAllowDuplicateKeys(true))

		_, err := doc.Decode[map[string]int](t.Context())
		require.EqualError(t, err, "2:7: $.name: expected integer, got string")
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)
		require.NoError(t, srcErr.Unresolved())

		path := yamltest.PathOf(t, srcErr)
		assert.Equal(t, "$.name", path.String())

		pos := yamltest.PositionOf(t, srcErr)
		assert.Equal(t, position.New(1, 6), pos)

		ranges, err := doc.Ranges(path)
		require.NoError(t, err)
		require.Len(t, ranges, 1)
		assert.Equal(t, position.New(2, 6), ranges[0].Start)

		_, ok := doc.PathAt(pos)
		assert.False(t, ok, "a path selects the second entry")
	})

	t.Run("key with no name", func(t *testing.T) {
		t.Parallel()

		// An alias key that names no anchor has no name, so no path
		// spells its entry and the rejection carries the position alone.
		doc := yamltest.FirstDocument(t, "b: 2\n*nope : 1\n")

		_, err := doc.Decode[map[string]int](t.Context())
		require.EqualError(t, err, `2:2: could not find alias "nope"`)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)

		_, ok := srcErr.Path()
		assert.False(t, ok)
		assert.Equal(t, position.New(1, 1), yamltest.PositionOf(t, srcErr))
	})
}

func TestDocument_Decode_Rejection_MergeSources(t *testing.T) {
	t.Parallel()

	// The values of refmap are integers, as the values of x are.
	references := yamltest.References("refmap: &refmap {a: 1}")

	type server struct {
		X problemServer `yaml:"x"`
	}

	type counts struct {
		X map[string]int `yaml:"x"`
	}

	tcs := map[string]struct {
		decode func(context.Context, *niceyaml.Node) error
		input  string
		want   string
		scope  paths.Path
	}{
		// The path names an entry that a merge key writes in place as an
		// entry of the mapping that holds the merge key.
		"mapping that the merge key writes": {
			decode: decodeAs[server](),
			input:  stringtest.LinesLF("x:", "  <<: {port: bad}"),
			want:   "2:14: $.x.port: expected integer, got string",
		},
		"block mapping that the merge key writes": {
			decode: decodeAs[server](),
			input:  stringtest.LinesLF("x:", "  <<:", "    port: bad"),
			want:   "3:11: $.x.port: expected integer, got string",
		},
		"anchored mapping that the merge key writes": {
			decode: decodeAs[server](),
			input:  stringtest.LinesLF("x:", "  <<: &a {port: bad}"),
			want:   "2:17: $.x.port: expected integer, got string",
		},
		"tagged mapping that the merge key writes": {
			decode: decodeAs[server](),
			input:  stringtest.LinesLF("x:", "  <<: !!map {port: bad}"),
			want:   "2:20: $.x.port: expected integer, got string",
		},
		"mapping for an integer": {
			decode: decodeAs[server](),
			input:  stringtest.LinesLF("x:", "  <<: {port: {a: 1}}"),
			want:   "2:8: $.x.port: expected integer, got mapping",
		},
		"unknown field": {
			decode: decodeAs[server](niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject)),
			input:  stringtest.LinesLF("x:", "  <<: {prt: 1}"),
			want:   `2:8: $.x.prt~: unknown field "prt"`,
		},
		"nested merge keys": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: {<<: {b: bad}}"),
			want:   "2:16: $.x.b: expected integer, got string",
		},
		"element of a sequence of mappings": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [{a: 1}, {b: bad}]"),
			want:   "2:20: $.x.b: expected integer, got string",
		},
		"element beside an alias of a reference document": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [*refmap, {b: bad}]"),
			want:   "2:21: $.x.b: expected integer, got string",
		},
		"scoped decode": {
			decode: decodeAs[problemServer](),
			input:  stringtest.LinesLF("x:", "  <<: {q: {port: 1}, r: {port: bad}}"),
			scope:  paths.Doc().Child("x", "r"),
			want:   "2:32: $.x.r.port: expected integer, got string",
		},
		// A merge key that reads an anchor of the document brings in the
		// entries where the anchor defines them, and the path goes through
		// the merge.
		"anchor of the document": {
			decode: decodeAs[struct {
				Base any           `yaml:"base"`
				X    problemServer `yaml:"x"`
			}](),
			input: stringtest.LinesLF("base: &b {port: bad}", "x:", "  <<: *b"),
			want:  "1:17: $.x.port: expected integer, got string",
		},
		// An entry of the mapping or of an earlier element takes the path
		// through the merge, so the path goes through the merge key.
		"mapping before an entry of the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: {b: bad}", "  b: 2"),
			want:   "2:11: $.x.<<.b: expected integer, got string",
		},
		"mapping after an entry of the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  b: 2", "  <<: {b: bad}"),
			want:   "3:11: $.x.<<.b: expected integer, got string",
		},
		"element before an element with the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [{b: bad}, {b: 2}]"),
			want:   "2:12: $.x.b: expected integer, got string",
		},
		"element after an element with the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [{b: 2}, {b: bad}]"),
			want:   "2:20: $.x.<<[1].b: expected integer, got string",
		},
		"element before an alias of a reference document with the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [{a: bad}, *refmap]"),
			want:   "2:12: $.x.a: expected integer, got string",
		},
		"element after an alias of a reference document with the key": {
			decode: decodeAs[counts](),
			input:  stringtest.LinesLF("x:", "  <<: [*refmap, {a: bad}]"),
			want:   "2:21: $.x.<<[1].a: expected integer, got string",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, references)

			err := tc.decode(t.Context(), yamltest.AtOrSelf(t, doc, tc.scope))
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrDecode)

			srcErr := yamltest.RequireSourceError(t, err)
			require.NoError(t, srcErr.Unresolved())

			// The rejection binds where an error at its path binds, as one
			// from a validator does.
			at := niceyaml.AtPath(yamltest.PathOf(t, srcErr))
			atPath := yamltest.RequireSourceError(t, doc.Bind(niceyaml.NewError("at the path", at)))
			require.NoError(t, atPath.Unresolved())

			_, near := atPath.Nearest()
			require.False(t, near, "the path selects nothing")
			assert.Equal(t, yamltest.RangeOf(t, atPath), yamltest.RangeOf(t, srcErr))
		})
	}
}

func TestNode_Decode_SelfAliasInReferenceAnchor(t *testing.T) {
	t.Parallel()

	// A Node at an alias of a reference document decodes the anchor as the
	// decode of the whole document reads the alias there. An alias inside
	// the anchor that names it reads null in both. The alias limit refuses
	// a document whose aliases reach such an anchor, so each Source turns
	// the limit off.
	tcs := map[string]struct {
		// The value at the path in the decode of the whole document.
		pick  func(t *testing.T, whole map[string]any) any
		ref   string
		input string
		path  paths.Path
	}{
		"mapping": {
			ref:   "r: &r {a: *r}\n",
			input: "m: *r\nn: 1\n",
			path:  paths.Current().Child("m"),
			pick:  func(_ *testing.T, whole map[string]any) any { return whole["m"] },
		},
		"sequence": {
			ref:   "r: &r [*r]\n",
			input: "m: *r\n",
			path:  paths.Current().Child("m"),
			pick:  func(_ *testing.T, whole map[string]any) any { return whole["m"] },
		},
		"item": {
			ref:   "r: &r {a: *r}\n",
			input: "m: [*r, {b: 1}]\n",
			path:  paths.Current().Child("m").Index(0),
			pick: func(t *testing.T, whole map[string]any) any {
				t.Helper()

				items, ok := whole["m"].([]any)
				require.True(t, ok)

				return items[0]
			},
		},
		"entry below the root": {
			ref:   "r: &r {a: *r, b: 2}\n",
			input: "m: {x: *r}\n",
			path:  paths.Current().Child("m").Child("x"),
			pick: func(t *testing.T, whole map[string]any) any {
				t.Helper()

				m, ok := whole["m"].(map[string]any)
				require.True(t, ok)

				return m["x"]
			},
		},
		"control: an anchor without an alias of itself": {
			ref:   "r: &r {a: 1}\n",
			input: "m: *r\nn: 1\n",
			path:  paths.Current().Child("m"),
			pick:  func(_ *testing.T, whole map[string]any) any { return whole["m"] },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.ref), niceyaml.WithAliasLimit(false))

			whole, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			got, err := yamltest.At(t, doc, tc.path).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.pick(t, whole), got)
		})
	}
}

func TestDocument_Decode_AliasLoopAcrossReferenceAnchors(t *testing.T) {
	t.Parallel()

	// The anchors b and c of the reference document alias each other. Each
	// alias of the document reads its anchor with the alias inside that
	// closes the loop as null, whichever alias the decode reads first. The
	// alias limit refuses such a loop, so the Source turns the limit off.
	ref := yamltest.References("b: &b {k: *c, y: 2}\nc: &c {k: *b, y: 3}\n")

	type entry struct {
		K *entry `yaml:"k"`
		Y int    `yaml:"y"`
	}

	type pair struct {
		B entry `yaml:"b"`
		C entry `yaml:"c"`
	}

	wantAny := map[string]any{
		"b": map[string]any{"k": map[string]any{"k": nil, "y": uint64(3)}, "y": uint64(2)},
		"c": map[string]any{"k": map[string]any{"k": nil, "y": uint64(2)}, "y": uint64(3)},
	}
	wantTyped := pair{
		B: entry{K: &entry{Y: 3}, Y: 2},
		C: entry{K: &entry{Y: 2}, Y: 3},
	}

	inputs := map[string]string{
		"b first": "b: *b\nc: *c\n",
		"c first": "c: *c\nb: *b\n",
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, input, ref, niceyaml.WithAliasLimit(false))

			gotAny, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, wantAny, gotAny)

			gotTyped, err := doc.Decode[pair](t.Context())
			require.NoError(t, err)
			assert.Equal(t, wantTyped, gotTyped)
		})
	}
}

func TestDocument_Decode_NullAliasAtPointerRoot(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	refs := yamltest.References("a: &a null\nb: &b !t *a\n")

	// Each root reads as null in a pointer, as the same node does below
	// the root. The anchor b holds a tagged alias of the null at a, and
	// the alias inside the anchor e names e.
	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
	}{
		"alias of an anchor that holds a tagged alias of a null": {
			input: "*b\n",
			opts:  []niceyaml.SourceOption{refs},
		},
		"anchor over a tagged alias of that anchor": {
			input: "&x !t *b\n",
			opts:  []niceyaml.SourceOption{refs},
		},
		"anchor over a tagged alias of its name": {
			input: "&e !t *e\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, tc.opts...)

			gotInner, err := doc.Decode[*inner](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotInner)

			gotInt, err := doc.Decode[*int](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotInt)

			gotStr, err := doc.Decode[*string](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotStr)

			gotSlice, err := doc.Decode[*[]int](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotSlice)

			gotTime, err := doc.Decode[*time.Time](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotTime)

			// DecodeInto sets a filled pointer to nil.
			intoInner := &inner{A: 1}
			require.NoError(t, doc.DecodeInto(t.Context(), &intoInner))
			assert.Nil(t, intoInner)

			intoTime := new(time.Unix(5, 0))
			require.NoError(t, doc.DecodeInto(t.Context(), &intoTime))
			assert.Nil(t, intoTime)
		})
	}
}

func TestDocument_Decode_NullChainAtPointerRoot(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	// Each root reads as null in a pointer, as the same node does below
	// the root. The anchor c reaches the null at a through two tagged
	// aliases, and the anchor m holds a tagged alias of a tagged null.
	tcs := map[string]struct {
		input string
		refs  string
	}{
		"alias of two tagged hops to a null": {
			input: "*c\n",
			refs:  "a: &a null\nb: &b !t *a\nc: &c !t *b\n",
		},
		"alias of a tagged hop to a tagged null": {
			input: "*m\n",
			refs:  "n: &n !!null null\nm: &m !t *n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.refs))

			gotInner, err := doc.Decode[*inner](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotInner)

			gotInt, err := doc.Decode[*int](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotInt)

			gotStr, err := doc.Decode[*string](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotStr)

			gotSlice, err := doc.Decode[*[]int](t.Context())
			require.NoError(t, err)
			assert.Nil(t, gotSlice)
		})
	}
}

func TestDocument_DecodeInto_NullChainAtPointerRoot(t *testing.T) {
	t.Parallel()

	type inner struct{ A int }

	doc := yamltest.FirstDocument(t, "*c\n",
		yamltest.References("a: &a null\nb: &b !t *a\nc: &c !t *b\n"))

	// DecodeInto sets a filled pointer to nil.
	got := &inner{A: 1}
	require.NoError(t, doc.DecodeInto(t.Context(), &got))
	assert.Nil(t, got)
}

func TestDocument_Decode_AliasInsideMergedReferenceAnchor(t *testing.T) {
	t.Parallel()

	// The anchor b of the reference document holds an alias to itself, and
	// the anchor s is a sequence of an alias to b. The alias inside b reads
	// as null where the document merges b, alone, in a sequence, or through
	// s, and where it reads b through an alias. The alias limit refuses
	// such a loop, so the Source turns the limit off.
	ref := yamltest.References("b: &b {x: *b, y: 1}\ns: &s [*b]\n")
	doc := yamltest.FirstDocument(t, "m: {<<: *b}\nn: {<<: [*b]}\np: *b\nq: {<<: *s}\n", ref,
		niceyaml.WithAliasLimit(false))

	entries := map[string]any{"x": nil, "y": uint64(1)}

	gotAny, err := doc.Decode[map[string]any](t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"m": entries, "n": entries, "p": entries, "q": entries}, gotAny)

	type entry struct {
		X any `yaml:"x"`
		Y int `yaml:"y"`
	}

	type target struct {
		M entry          `yaml:"m"`
		N map[string]any `yaml:"n"`
		P entry          `yaml:"p"`
		Q map[string]any `yaml:"q"`
	}

	gotTyped, err := doc.Decode[target](t.Context())
	require.NoError(t, err)
	assert.Equal(t, target{M: entry{Y: 1}, N: entries, P: entry{Y: 1}, Q: entries}, gotTyped)

	for _, key := range []string{"n", "q"} {
		gotScoped, err := doc.DecodeAt[map[string]any](t.Context(), paths.Current().Child(key))
		require.NoError(t, err)
		assert.Equal(t, entries, gotScoped, key)
	}
}

func TestNode_Decode_TextAtReferenceAlias(t *testing.T) {
	t.Parallel()

	// The decode of a Node at an alias to a reference document reads the
	// value of the anchor. A text type thus reads the text of that value,
	// as a field at the alias does.
	doc := yamltest.FirstDocument(t, "a: *addr\n", yamltest.References("addr: &addr 10.0.0.1\n"))
	at := yamltest.At(t, doc, paths.Current().Child("a"))

	addr, err := at.Decode[netip.Addr](t.Context())
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("10.0.0.1"), addr)

	tiers, err := yamltest.FirstDocument(t, "tier: *low\n", yamltest.References("low: &low low\n")).
		DecodeAt[tier](t.Context(), paths.Current().Child("tier"))
	require.NoError(t, err)
	assert.Equal(t, tier(1), tiers)
}

func TestDocument_Decode_TextOfReferenceAlias(t *testing.T) {
	t.Parallel()

	// A type that reads text gets each alias to a reference document
	// written out as the value of its anchor, as it gets an alias to an
	// anchor of its own document. The space and the line breaks that end
	// the reference document stay out of the text.
	const flow = "m: &m {k: 1, j: 2}\n"

	tcs := map[string]struct {
		ref   string
		input string
		want  rawString
	}{
		"alias in a flow mapping": {
			ref:   flow,
			input: "v: {a: *m}\n",
			want:  "{a: {k: 1, j: 2}}\n",
		},
		"merge in a flow mapping": {
			ref:   flow,
			input: "v: {<<: *m}\n",
			want:  "{<<: {k: 1, j: 2}}\n",
		},
		"merge in a block mapping": {
			ref:   flow,
			input: "v:\n  <<: *m\n",
			want:  "<<: {k: 1, j: 2}",
		},
		"alias in a flow sequence": {
			ref:   flow,
			input: "v: [*m, 1]\n",
			want:  "[{k: 1, j: 2}, 1]\n",
		},
		"block mapping in a flow mapping": {
			ref:   "m: &m\n  k: 1\n  j: 2\n",
			input: "v: {a: *m}\n",
			want:  "{a: {k: 1, j: 2}}\n",
		},
		"block sequence in a flow sequence": {
			ref:   "m: &m\n  - 1\n  - 2\n",
			input: "v: [*m, *m]\n",
			want:  "[[1, 2], [1, 2]]\n",
		},
		"block mapping before a key": {
			ref:   "m: &m\n  k: 1\n  j: 2\n",
			input: "v:\n  a: *m\n  b: 1\n",
			want:  "a:\n  k: 1\n  j: 2\nb: 1\n",
		},
		"scalar before trailing space": {
			ref:   "m: &m x  \n\n",
			input: "v: {a: *m}\n",
			want:  "{a: x}\n",
		},
		"literal keeps its line break": {
			ref:   "m: &m |\n  text\n",
			input: "v:\n  a: *m\n",
			want:  "a: |\n  text\n",
		},
		"alias as a key in a flow mapping": {
			ref:   "m: &m x\n",
			input: "v: {*m : 1}\n",
			want:  "{x: 1}\n",
		},
		"alias as a key in a block mapping": {
			ref:   "m: &m x\n",
			input: "v:\n  *m : 1\n",
			want:  "x: 1\n",
		},
		"literal with a header comment keeps its line break": {
			ref:   "m: &m | # c\n  text\n",
			input: "v:\n  a: *m\n",
			want:  "a: | # c\n  text\n",
		},
		"folded with a header comment keeps its line break": {
			ref:   "m: &m > # c\n  text\n",
			input: "v:\n  a: *m\n",
			want:  "a: > # c\n  text\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, limit := range []bool{true, false} {
				doc := yamltest.FirstDocument(t, tc.input,
					yamltest.References(tc.ref), niceyaml.WithAliasLimit(limit))

				got, err := doc.Decode[map[string]rawString](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got["v"], "alias limit %t", limit)
			}
		})
	}
}

func TestDocument_Decode_TextOfAliasKey(t *testing.T) {
	t.Parallel()

	// A type that reads text gets each alias that is a key written out as
	// its anchor in flow style on one line. The text reads as the value
	// that a decode of the document into any gives.
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"flow mapping": {
			input: "m: &m x\nv: {*m : 1}\n",
			want:  "{x: 1}\n",
		},
		"flow mapping after a key": {
			input: "m: &m x\nv: {a: 2, *m : 1}\n",
			want:  "{a: 2, x: 1}\n",
		},
		"block mapping": {
			input: "m: &m x\nv:\n  *m : 1\n",
			want:  "x: 1\n",
		},
		"block mapping between keys": {
			input: "m: &m x\nv:\n  a: 1\n  *m : 2\n  c: 3\n",
			want:  "a: 1\nx: 2\nc: 3\n",
		},
		"block mapping before a key": {
			input: "m: &m x\nv:\n  *m : 1 # c\n  b: 2\n",
			want:  "x: 1 # c\nb: 2\n",
		},
		"alias as the value too": {
			input: "m: &m x\nv:\n  *m : *m\n",
			want:  "x: x\n",
		},
		"plain with a colon": {
			input: "m: &m 'a: b'\nv:\n  *m : 1\n",
			want:  "'a: b': 1\n",
		},
		"literal": {
			input: "m: &m |\n  text\nv:\n  *m : 1\n",
			want:  "\"text\\n\": 1\n",
		},
		"explicit key": {
			input: "m: &m x\nv:\n  ? *m\n  : 1\n",
			want:  "? x\n: 1\n",
		},
		"explicit key after a key": {
			input: "m: &m x\nv:\n  a: 1\n  ? *m\n  : 2\n",
			want:  "a: 1\n? x\n: 2\n",
		},
		"explicit key without a value": {
			input: "m: &m x\nv:\n  ? *m\n  b: 2\n",
			want:  "? x\n:\nb: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfExplicitKeyWithoutColon(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a colon alone on the line after each
	// explicit key of a block mapping that the document writes without a
	// colon. The text reads as the value that a decode of the document into
	// any gives.
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"before a key": {
			input: "v:\n  ? a\n  b: 2\n",
			want:  "? a\n:\nb: 2\n",
		},
		"before a blank line": {
			input: "v:\n  ? a\n\n  b: 2\n",
			want:  "? a\n\n:\nb: 2\n",
		},
		"before an explicit key": {
			input: "v:\n  ? a\n  ? b\n",
			want:  "? a\n:\n? b\n:\n",
		},
		"last key": {
			input: "v:\n  ? a\nw: 1\n",
			want:  "? a\n:\n",
		},
		"with a comment": {
			input: "v:\n  ? a # c\n  b: 2\n",
			want:  "? a # c\n:\nb: 2\n",
		},
		"before a comment line": {
			input: "v:\n  ? a\n  # c\n  b: 2\n",
			want:  "? a\n:\n# c\nb: 2\n",
		},
		"literal with keep chomping": {
			input: "v:\n  ? |+\n    a\n\n  b: 2\n",
			want:  "? |+\n  a\n\n:\nb: 2\n",
		},
		"alias": {
			input: "m: &m x\nv:\n  ? *m\n  b: 2\n",
			want:  "? x\n:\nb: 2\n",
		},
		"nested mapping": {
			input: "v:\n  w:\n    a: 1\n    ? b\n    c: 2\n  d: 3\n",
			want:  "w:\n  a: 1\n  ? b\n  :\n  c: 2\nd: 3\n",
		},
		"value below a tag": {
			input: "v:\n  ? !!str\n    a\n  b: 2\n",
			want:  "? !!str\n: a\nb: 2\n",
		},
		"value below a tag as the last key": {
			input: "v:\n  ? !t\n    a\n",
			want:  "? !t\n: a\n",
		},
		"value below a tag in a nested mapping": {
			input: "v:\n  w:\n    ? !t\n      a\n    c: 2\n",
			want:  "w:\n  ? !t\n  : a\n  c: 2\n",
		},
		"value below a tag in a sequence entry": {
			input: "v:\n  - ? !t\n      a\n    b: 2\n",
			want:  "- ? !t\n  : a\n  b: 2\n",
		},
		"literal with keep chomping below a tag": {
			input: "v:\n  ? !t\n    |+\n     a\n\n  b: 2\n",
			want:  "? !t\n: |+\n   a\n\nb: 2\n",
		},
		"block sequence below a tag": {
			input: "v:\n  ? !t\n    - a\n    - b\n  b: 2\n",
			want:  "? !t\n:\n  - a\n  - b\nb: 2\n",
		},
		"value below a tag with a comment": {
			input: "v:\n  ? !t # c\n    a\n  b: 2\n",
			want:  "? !t # c\n: a\nb: 2\n",
		},
		"tag with a comment before a key": {
			input: "v:\n  ? !t # c\n  b: 2\n",
			want:  "? !t # c\n:\nb: 2\n",
		},
		"string tag with a comment before a key": {
			input: "v:\n  ? !!str # c\n  b: 2\n",
			want:  "? !!str # c\n:\nb: 2\n",
		},
		"tag with a comment before an explicit key": {
			input: "v:\n  ? !t # c\n  ? b\n",
			want:  "? !t # c\n:\n? b\n:\n",
		},
		"tag before a key": {
			input: "v:\n  ? !t\n  b: 2\n",
			want:  "? !t\n:\nb: 2\n",
		},
		"anchor after a tag": {
			input: "v:\n  ? !t &x\n  b: 2\n",
			want:  "? !t \n: &x null\nb: 2\n",
		},
		"anchor after a tag with a comment": {
			input: "v:\n  ? !t &x # c\n  b: 2\n",
			want:  "? !t # c\n: &x null\nb: 2\n",
		},
		"literal below a tag with a comment": {
			input: "v:\n  ? !t # c\n    |\n     a\n  b: 2\n",
			want:  "? !t # c\n: |\n   a\nb: 2\n",
		},
		"alias below a tag": {
			input: "m: &m x\nv:\n  ? !t\n    *m\n  b: 2\n",
			want:  "? !t\n: x\nb: 2\n",
		},
		"alias of a mapping below a tag": {
			input: "m: &m\n  c: d\nv:\n  ? !t\n    *m\n  b: 2\n",
			want:  "? !t\n:\n    c: d\nb: 2\n",
		},
		"no node as the last key": {
			input: "v:\n  ?\n",
			want:  "? null\n:\n",
		},
		"no node before a space as the last key": {
			input: "v:\n  ? \n",
			want:  "? null \n:\n",
		},
		"no node with a comment": {
			input: "v:\n  ? # c\n  b: 2\n",
			want:  "? null # c\n:\nb: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfExplicitKeyWithoutNode(t *testing.T) {
	t.Parallel()

	// A type that reads text gets "null" after the "?" of an explicit key
	// without a node, in a block mapping and in a flow collection. The
	// colon after the key takes a line of its own. The text reads as the
	// value that a decode of the document into any gives, where "?: 1"
	// reads as the key "?".
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"value": {
			input: "v:\n  ?\n  : 1\n",
			want:  "? null\n: 1\n",
		},
		"space after the key": {
			input: "v:\n  ? \n  : 1\n",
			want:  "? null\n: 1\n",
		},
		"blank line before the colon": {
			input: "v:\n  ?\n\n  : 1\n",
			want:  "? null\n: 1\n",
		},
		"comment after the key": {
			input: "v:\n  ? # c\n  : 1\n",
			want:  "? null # c\n: 1\n",
		},
		"comment after the colon": {
			input: "v:\n  ?\n  : # c\n    1\n",
			want:  "? null\n: # c\n  1\n",
		},
		"comments after the key and the colon": {
			input: "v:\n  ? !t # c\n  : # d\n    1\n",
			want:  "? !t # c\n: # d\n  1\n",
		},
		"no value before a key": {
			input: "v:\n  ?\n  :\n  b: 2\n",
			want:  "? null\n:\nb: 2\n",
		},
		"value before a key": {
			input: "v:\n  ?\n  : 1\n  b: 2\n",
			want:  "? null\n: 1\nb: 2\n",
		},
		"after a key": {
			input: "v:\n  a: 0\n  ?\n  : 1\n",
			want:  "a: 0\n? null\n: 1\n",
		},
		"block mapping value": {
			input: "v:\n  ?\n  :\n    a: 1\n",
			want:  "? null\n:\n  a: 1\n",
		},
		"literal with keep chomping": {
			input: "v:\n  ?\n  : |+\n    a\n\n  b: 2\n",
			want:  "? null\n: |+\n  a\n\nb: 2\n",
		},
		"nested mapping": {
			input: "v:\n  w:\n    ?\n    : 1\n",
			want:  "w:\n  ? null\n  : 1\n",
		},
		"sequence entry": {
			input: "v:\n  - ?\n    : 1\n",
			want:  "- ? null\n  : 1\n",
		},
		"tag with a comment": {
			input: "v:\n  ? !t # c\n  : 1\n",
			want:  "? !t # c\n: 1\n",
		},
		"tag before a blank line": {
			input: "v:\n  ? !t\n\n  : 1\n",
			want:  "? !t\n\n: 1\n",
		},
		"comments after the key and the colon without a tag": {
			input: "v:\n  ? # c\n  : # d\n    1\n",
			want:  "? null # c\n: # d\n  1\n",
		},
		"flow mapping": {
			input: "v: {? : 1}\n",
			want:  "{? null\n    : 1}\n",
		},
		"flow sequence": {
			input: "v: [? : 1]\n",
			want:  "[? null\n    : 1]\n",
		},
		"flow mapping after a key": {
			input: "v: {a: 0, ? : 1}\n",
			want:  "{a: 0, ? null\n          : 1}\n",
		},
		"flow mapping without a colon": {
			input: "v: {? , a: 1}\n",
			want:  "{? null\n    : , a: 1}\n",
		},
		"flow mapping with a comment after the key": {
			input: "v: {? # c\n  : 1}\n",
			want:  "{? null # c\n    : 1}\n",
		},
		"flow mapping with a tag and a comment": {
			input: "v: {? !t # c\n  : 1}\n",
			want:  "{? !t # c\n    : 1}\n",
		},
		"flow mapping with a comment after the colon": {
			input: "v: {? : # d\n 1}\n",
			want:  "{? null\n    : # d\n 1}\n",
		},
		"flow mapping with an anchor": {
			input: "v: {? &a , a: 1}\n",
			want:  "{? &a null\n    : , a: 1}\n",
		},
		"flow sequence with an anchor": {
			input: "v: [? &a ]\n",
			want:  "[? &a null\n    : ]\n",
		},
		"flow mapping with a tag and an anchor": {
			input: "v: {? !t &a\n , a: 1}\n",
			want:  "{? &a null\n    :\n , a: 1}\n",
		},
		"flow mapping with a tag and a comment without a colon": {
			input: "v: {? !t # c\n , a: 1}\n",
			want:  "{? !t # c\n    : null , a: 1}\n",
		},
		"flow sequence with a tag and a comment": {
			input: "v: [? !t # c\n ]\n",
			want:  "[? !t # c\n    : null ]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfExplicitKeyBeforeColonLine(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the colon after an explicit key of a block
	// mapping on the line where the document puts it, also after a flow
	// collection or a quoted scalar. The text reads as the value that a
	// decode of the document into any gives. The parser refuses the text
	// "? [a]: 1".
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"flow sequence": {
			input: "v:\n  ? [a]\n  : 1\n",
			want:  "? [a]\n: 1\n",
		},
		"flow mapping": {
			input: "v:\n  ? {a: b}\n  : 1\n",
			want:  "? {a: b}\n: 1\n",
		},
		"double-quoted scalar": {
			input: "v:\n  ? \"a\"\n  : 1\n",
			want:  "? \"a\"\n: 1\n",
		},
		"single-quoted scalar": {
			input: "v:\n  ? 'a'\n  : 1\n",
			want:  "? 'a'\n: 1\n",
		},
		"blank line before the colon": {
			input: "v:\n  ? [a]\n\n  : 1\n",
			want:  "? [a]\n\n: 1\n",
		},
		"flow sequence on two lines": {
			input: "v:\n  ? [a,\n    b]\n  : 1\n",
			want:  "? [a,\n  b]\n: 1\n",
		},
		"comment after the key": {
			input: "v:\n  ? [a] # c\n  : 1\n",
			want:  "? [a] # c\n: 1\n",
		},
		"comments after the key and the colon": {
			input: "v:\n  ? [a] # c\n  : # d\n    1\n",
			want:  "? [a] # c\n: # d\n  1\n",
		},
		"tag with a comment": {
			input: "v:\n  ? !t [a] # c\n  : 1\n",
			want:  "? !t [a] # c\n: 1\n",
		},
		"value before a key": {
			input: "v:\n  ? [a]\n  : 1\n  b: 2\n",
			want:  "? [a]\n: 1\nb: 2\n",
		},
		"sequence entry": {
			input: "v:\n  - ? [a]\n    : 1\n",
			want:  "- ? [a]\n  : 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfAliasInFlow(t *testing.T) {
	t.Parallel()

	// A type that reads text gets each alias inside a flow collection
	// written out as its anchor in flow style. An empty node under a
	// secondary scalar tag takes the default value of the tag. The text
	// reads as the value that a decode of the document into any gives, and
	// go-yaml reads it as that value too.
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"block mapping in a flow mapping": {
			input: "m: &m\n  k: 1\n  j: 2\nv: {a: *m}\n",
			want:  "{a: {k: 1, j: 2}}\n",
		},
		"block sequence in a flow sequence": {
			input: "m: &m\n  - 1\n  - 2\nv: [*m, *m]\n",
			want:  "[[1, 2], [1, 2]]\n",
		},
		"literal in a flow sequence": {
			input: "m: &m |\n  text\nv: [*m]\n",
			want:  "[\"text\\n\"]\n",
		},
		"plain with a comma in a flow sequence": {
			input: "m: &m a,b\nv: [*m]\n",
			want:  "[\"a,b\"]\n",
		},
		"no-break space in a flow sequence": {
			input: "m: &m\n  k: \u00a0x\n  j: x \nv: [*m]\n",
			want:  "[{k: \u00a0x, j: x}]\n",
		},
		"block mapping in a block mapping": {
			input: "m: &m\n  k: 1\n  j: 2\nv:\n  a: *m\n",
			want:  "a:\n  k: 1\n  j: 2\n",
		},
		"int tag without content in a flow sequence": {
			input: "v: [&x !!int , *x]\n",
			want:  "[&x !!int 0 , !!int 0]\n",
		},
		"bool tag without content in a flow sequence": {
			input: "v: [&x !!bool , *x]\n",
			want:  "[&x !!bool false , !!bool false]\n",
		},
		"float tag without content in a flow sequence": {
			input: "v: [&x !!float , *x]\n",
			want:  "[&x !!float 0 , !!float 0]\n",
		},
		"int tag without content in a flow mapping": {
			input: "v: {a: &x !!int , b: *x}\n",
			want:  "{a: &x !!int 0 , b: !!int 0}\n",
		},
		"int tag without content in an earlier sequence": {
			input: "m: [&x !!int ]\nv: [*x]\n",
			want:  "[!!int 0]\n",
		},
		"int tag without content before a comma": {
			input: "m: [&x !!int , 1]\nv: [*x]\n",
			want:  "[!!int 0]\n",
		},
		"int tag without content in an earlier mapping": {
			input: "m: {a: &x !!int }\nv: [*x]\n",
			want:  "[!!int 0]\n",
		},
		"bool tag without content before an entry": {
			input: "m: [&x !!bool ]\nv: [*x, 2]\n",
			want:  "[!!bool false, 2]\n",
		},
		"int tag without content as a block key": {
			input: "m: [&x !!int ]\nv:\n  *x : d\n",
			want:  "!!int 0: d\n",
		},
		"int tag without content as a flow key": {
			input: "m: [&x !!int ]\nv: {*x : d}\n",
			want:  "{!!int 0: d}\n",
		},
		"float tag without content in an anchored mapping": {
			input: "m: &m {a: !!float }\nv: [*m]\n",
			want:  "[{a: !!float 0}]\n",
		},
		"int tag key alone in an anchored mapping": {
			input: "x: &k {!!int}\nv: [*k]\n",
			want:  "[{!!int 0: null}]\n",
		},
		"int tag key before an entry in an anchored mapping": {
			input: "x: &k {!!int, a: 1}\nv: {b: *k}\n",
			want:  "{b: {!!int 0: null, a: 1}}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)

			var upstream any

			require.NoError(t, yaml.Unmarshal([]byte(got["v"]), &upstream))
			assert.Equal(t, want["v"], upstream)
		})
	}
}

func TestDocument_Decode_TextOfBlockScalarAlias(t *testing.T) {
	t.Parallel()

	// A type that reads text gets each alias to a block scalar written out
	// as the scalar with the line breaks of its content. The line breaks
	// after the alias stay out of the text, so a scalar with keep chomping
	// reads as the value of the document. An anchor of a reference document
	// gives the same text.
	tcs := map[string]struct {
		anchor string
		input  string
		want   rawString
	}{
		"keep literal before a key": {
			anchor: "m: &m |+\n  text\n\n",
			input:  "v:\n  a: *m\n  b: 1\n",
			want:   "a: |+\n  text\n\nb: 1\n",
		},
		"keep folded before a sequence entry": {
			anchor: "m: &m >+\n  text\n",
			input:  "v:\n  - *m\n\n  - 1\n",
			want:   "- >+\n  text\n- 1\n",
		},
		"keep literal at the end": {
			anchor: "m: &m |+\n  text\n\n",
			input:  "v:\n  a: *m\n",
			want:   "a: |+\n  text\n\n",
		},
		"comment line after a literal in a sequence": {
			anchor: "m: &m |\n  text\n",
			input:  "v:\n  - *m\n    # c\n  - 1\n",
			want:   "- |\n  text\n# c\n- 1\n",
		},
		"comment line after a literal at a key": {
			anchor: "m: &m |\n  text\n",
			input:  "v:\n  a: *m\n    # c\n  b: 1\n",
			want:   "a: |\n  text\n# c\nb: 1\n",
		},
		"comment lines after a literal at the end": {
			anchor: "m: &m |\n  text\n",
			input:  "v:\n  - *m\n    # c\n    # d\n",
			want:   "- |\n  text\n# c\n# d\n",
		},
		"comment line with a tab after a literal": {
			anchor: "m: &m |\n  text\n",
			input:  "v:\n  - *m\n    \t# c\n  - 1\n",
			want:   "- |\n  text\n# c\n- 1\n",
		},
		"comment line after a folded scalar": {
			anchor: "m: &m >\n  text\n",
			input:  "v:\n  - *m\n    # c\n  - 1\n",
			want:   "- >\n  text\n# c\n- 1\n",
		},
		"comment line after a mapping that ends in a literal": {
			anchor: "m: &m\n  p: |\n    text\n",
			input:  "v:\n  - *m\n        # c\n  - 1\n",
			want:   "-\n  p: |\n    text\n# c\n- 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want, err := yamltest.FirstDocument(t, tc.anchor+tc.input).Decode[map[string]any](t.Context())
			require.NoError(t, err)

			docs := map[string]*niceyaml.Node{
				"same document": yamltest.FirstDocument(t, tc.anchor+tc.input),
				"reference":     yamltest.FirstDocument(t, tc.input, yamltest.References(tc.anchor)),
			}
			for source, doc := range docs {
				got, err := doc.Decode[map[string]rawString](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got["v"], source)

				reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, want["v"], reread, source)
			}
		})
	}

	t.Run("comment line after a later token keeps its indent", func(t *testing.T) {
		t.Parallel()

		// The comments that follow the alias text before any other token
		// drop to the indent of the alias. A comment line in a later flow
		// sequence keeps the indent of its line. The test checks that line
		// alone, because the text moves the comment past the last entry of
		// the sequence.
		anchor := "m: &m |\n  text\n"
		input := "v:\n  - *m\n  - [1,\n      # c\n    2]\n"

		docs := map[string]*niceyaml.Node{
			"same document": yamltest.FirstDocument(t, anchor+input),
			"reference":     yamltest.FirstDocument(t, input, yamltest.References(anchor)),
		}
		for source, doc := range docs {
			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Contains(t, string(got["v"]), "\n    # c\n", source)
		}
	})

	t.Run("comment line in the whole document", func(t *testing.T) {
		t.Parallel()

		// The comment line drops to the indent of the alias, so it ends
		// the literal of the alias text and does not read as its content.
		input := "x: &x |\n  lit\nv:\n  - *x\n    # e\n  - f\n"

		got, err := yamltest.FirstDocument(t, input).Decode[rawText](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "x: &x |\n  lit\nv:\n  - |\n    lit\n  # e\n  - f\n", got.text)
	})
}

func TestDocument_Decode_TextOfIndicatorAlias(t *testing.T) {
	t.Parallel()

	// A type that reads text gets an alias to a block scalar with an
	// indentation indicator in a block collection with the content of the
	// scalar at the indicator past the column of that collection. The
	// spaces that start the lines of the value follow. A header on a line
	// of its own starts past that column. Niceyaml reads the text as the
	// document reads the entry.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"key in an entry at the column of the sequence": {
			input: "a: &a |1\n  x\nm:\n- k: *a\n",
			want:  "k: |1\n  x\n",
		},
		"key in an indented entry": {
			input: "a: &a |1\n  x\nm:\n  - k: *a\n",
			want:  "k: |1\n  x\n",
		},
		"entry of a nested anchor": {
			input: "a:\n  b: &a |1\n    x\nm:\n- *a\n",
			want:  "|1\n  x\n",
		},
		"entry of an anchor at the root mapping": {
			input: "a: &a |2\n   x\n  y\nm:\n  - *a\n",
			want:  "|2\n   x\n  y\n",
		},
		"entry of a nested sequence": {
			input: "a: &a |1\n  x\nm:\n  - - *a\n",
			want:  "- |1\n  x\n",
		},
		"value below its key": {
			input: "a: &a |1\n  x\nm:\n  - k:\n      *a\n",
			want:  "k: |1\n  x\n",
		},
		"keep chomping before the next key": {
			input: "a: &a |1+\n  x\n\nm:\n  - k: *a\n    l: 2\n",
			want:  "k: |1+\n  x\n\nl: 2\n",
		},
		"strip chomping before the next key": {
			input: "a: &a |1-\n  x\nm:\n  - k: *a\n    l: 1\n",
			want:  "k: |1-\n  x\nl: 1\n",
		},
		"folded scalar": {
			input: "a: &a >1\n  x\n  y\n\n   z\nm:\n  - k: *a\n",
			want:  "k: >1\n  x\n  y\n\n   z\n",
		},
		"tagged scalar": {
			input: "a: &a !!str |1\n  x\nm:\n- k: *a\n",
			want:  "k: !!str |1\n  x\n",
		},
		"anchor deeper than the alias": {
			input: "x:\n  y:\n    a: &a |3\n       x\nm:\n      - k: *a\n",
			want:  "k: |3\n   x\n",
		},
		"line of spaces that ends the content of an anchor left of the alias": {
			input: "a: &a |1\n  x\n     \nm:\n    - k: *a\n",
			want:  "k: |1\n  x\n     \n",
		},
		"line of spaces that ends the content of an anchor deeper than the alias": {
			input: "x:\n  y:\n    a: &a |1\n       x\n        \nm:\n- k: *a\n",
			want:  "k: |1\n   x\n    \n",
		},
		"comment line after the alias": {
			input: "a: &a |1\n  x\nm:\n  - k: *a\n    # c\n",
			want:  "k: |1\n  x\n# c\n",
		},
		"header on a line of its own": {
			input: "a: &a\n  |1\n   x\nm:\n- k: *a\n",
			want:  "k:\n |1\n   x\n",
		},
		"header on a line of its own below a tag": {
			input: "a: &a\n  !!str\n  |1\n   x\nm:\n- k: *a\n",
			want:  "k:\n !!str\n |1\n   x\n",
		},
		"header on a line of its own in an entry": {
			input: "a: &a\n  |1\n   x\nm:\n- *a\n",
			want:  "|1\n   x\n",
		},
		"tag that ends with the header above a header on a line of its own": {
			input: "m:\n  - !t|1\n    |1\n      x\n     y\n",
			want:  "!t|1\n  |1\n    x\n   y\n",
		},
		"comment that ends with the header above a header on a line of its own": {
			input: "m:\n  - !t # |1\n    |1\n      x\n     y\n",
			want:  "!t # |1\n  |1\n    x\n   y\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			type wrapper struct {
				M []*rawText `yaml:"m"`
			}

			texts, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			require.NotEmpty(t, texts.M)

			got := texts.M[len(texts.M)-1].text
			assert.Equal(t, tc.want, got)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			entries, ok := all["m"].([]any)
			require.True(t, ok)
			require.NotEmpty(t, entries)

			var reread any

			require.NoError(t, niceyaml.NewSourceFromString(got).DecodeInto(t.Context(), &reread))
			assert.Equal(t, fmt.Sprintf("%#v", entries[len(entries)-1]), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestDocument_Decode_TextOfSequenceWithIndicatorAlias(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a block sequence that holds an alias to
	// a block scalar with an indentation indicator. The text of the anchor
	// ends with the indent of the line after the anchor, and the alias
	// leaves it out. Niceyaml reads the text as the document reads the
	// sequence.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"alias at the end": {
			input: "m:\n  - &a |1\n     x\n  - *a\n",
			want:  "- &a |1\n   x\n- |1\n   x\n",
		},
		"alias before an entry": {
			input: "m:\n  - &a |1\n     x\n  - *a\n  - b\n",
			want:  "- &a |1\n   x\n- |1\n   x\n- b\n",
		},
		"anchor under a key of an entry": {
			input: "m:\n  - k: &a |1\n      x\n  - *a\n",
			want:  "- k: &a |1\n    x\n- |1\n  x\n",
		},
		"header on a line of its own": {
			input: "m:\n  - &a\n    |1\n     x\n  - *a\n  - b\n",
			want:  "- &a\n  |1\n   x\n-\n    |1\n   x\n- b\n",
		},
		"keep chomping": {
			input: "m:\n  - &a |1+\n     x\n\n  - *a\n  - b\n",
			want:  "- &a |1+\n   x\n\n- |1+\n   x\n\n- b\n",
		},
		"line of spaces that ends the content": {
			input: "a:\n  b: &a |1\n    x\n      \nm:\n- *a\n",
			want:  "- |1\n  x\n    \n",
		},
		"comment after the alias": {
			input: "m:\n  - &a |1\n     x\n  - *a # c\n  - b\n",
			want:  "- &a |1\n   x\n- |1\n   x\n# c\n- b\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			type wrapper struct {
				M *rawText `yaml:"m"`
			}

			text, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			require.NotNil(t, text.M)
			assert.Equal(t, tc.want, text.M.text)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, niceyaml.NewSourceFromString(text.M.text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, fmt.Sprintf("%#v", all["m"]), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestDocument_Decode_TextOfSequenceWithBlockScalarAlias(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a block sequence that holds an alias
	// whose anchor ends with a block scalar. The text of the anchor ends
	// with the indent of the line after the anchor, and the alias leaves
	// it out. Otherwise a scalar with keep chomping reads the line of that
	// indent as one more line break. Niceyaml reads the text as the
	// document reads the sequence.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"keep chomping before an entry": {
			input: "m:\n  - &a |+\n     x\n\n  - *a\n  - b\n",
			want:  "- &a |+\n   x\n\n- |+\n     x\n\n- b\n",
		},
		"keep chomping at the end": {
			input: "m:\n  - &a |+\n     x\n\n  - *a\n",
			want:  "- &a |+\n   x\n\n- |+\n     x\n\n",
		},
		"folded scalar with keep chomping": {
			input: "m:\n  - &a >+\n     x\n\n  - *a\n  - b\n",
			want:  "- &a >+\n   x\n\n- >+\n     x\n\n- b\n",
		},
		"clip chomping": {
			input: "m:\n  - &a |\n     x\n  - *a\n  - b\n",
			want:  "- &a |\n   x\n- |\n     x\n- b\n",
		},
		"mapping that ends with a keep scalar": {
			input: "m:\n  - &a\n    k: |+\n      x\n\n  - *a\n  - b\n",
			want:  "- &a\n  k: |+\n    x\n\n-\n    k: |+\n      x\n\n- b\n",
		},
		"comment after the alias": {
			input: "m:\n  - &a |+\n     x\n\n  - *a # c\n  - b\n",
			want:  "- &a |+\n   x\n\n- |+\n     x\n\n# c\n- b\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			type wrapper struct {
				M *rawText `yaml:"m"`
			}

			text, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			require.NotNil(t, text.M)
			assert.Equal(t, tc.want, text.M.text)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, niceyaml.NewSourceFromString(text.M.text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, fmt.Sprintf("%#v", all["m"]), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestDocument_Decode_TextOfAnchoredBlockScalar(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the node of the anchor of an alias to a
	// block scalar, and the scalar under an anchor in its own entry. The
	// text keeps the spaces that start each content line past the indent
	// of the collection that holds the anchor. So a more indented line and
	// a last line of spaces past the content indent stay content. Niceyaml
	// reads each text as the document reads the entry.
	tcs := map[string]struct {
		input string
		want  []string
	}{
		"keep chomping with a last line of spaces": {
			input: "a: &a |+\n  x\n   \nm:\n  - *a\n  - b\n",
			want:  []string{"|+\n  x\n   \n", "b\n"},
		},
		"anchor and alias in the sequence": {
			input: "m:\n  - &a |+\n     x\n      \n  - *a\n",
			want:  []string{"|+\n   x\n    \n", "|+\n   x\n    \n"},
		},
		"more indented line": {
			input: "a: &a |\n  x\n    y\nm:\n  - *a\n",
			want:  []string{"|\n  x\n    y\n"},
		},
		"tag after the anchor": {
			input: "a: &a !!str |+\n  x\n   \nm:\n  - *a\n",
			want:  []string{"!!str |+\n  x\n   \n"},
		},
		"indentation indicator": {
			input: "m:\n  - &a |1+\n     x\n       \n  - *a\n  - b\n",
			want:  []string{"|1+\n   x\n     \n", "|1+\n   x\n     \n", "b\n"},
		},
		"comment after the anchor": {
			input: "a: &a # c\n    |+\n  x\n   \nm:\n  - *a\n",
			want:  []string{"|+\n  x\n   \n"},
		},
		"comment after the anchor and a more indented line": {
			input: "a: &a # c\n    |\n  x\n    y\nm:\n  - *a\n",
			want:  []string{"|\n  x\n    y\n"},
		},
		"comment after the anchor in the sequence": {
			input: "m:\n  - &a # c\n      |\n    x\n      y\n  - *a\n",
			want:  []string{"|\n  x\n    y\n", "|\n  x\n    y\n"},
		},
		"comment after the tag": {
			input: "a: &a !!str # c\n    |+\n  x\n   \nm:\n  - *a\n",
			want:  []string{"!!str # c\n    |+\n  x\n   \n"},
		},
		"explicit key": {
			input: "? &a |+\n  x\n   \n: v\nm:\n  - *a\n",
			want:  []string{"|+\n  x\n   \n"},
		},
		"explicit key in the sequence": {
			input: "m:\n  - ? &a |+\n      x\n       \n    : v\n  - *a\n",
			want:  []string{"? &a |+\n  x\n   \n: v\n", "|+\n  x\n   \n"},
		},
		"explicit key and a more indented line": {
			input: "? &a |\n  x\n    y\n: v\nm:\n  - *a\n",
			want:  []string{"|\n  x\n    y\n"},
		},
		"anchor on the key": {
			input: "&k k: &a |+\n  x\n   \nm:\n  - *a\n",
			want:  []string{"|+\n  x\n   \n"},
		},
		"tag on the key and a more indented line": {
			input: "!t k: &a |\n  x\n    y\nm:\n  - *a\n",
			want:  []string{"|\n  x\n    y\n"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			type wrapper struct {
				M []*rawText `yaml:"m"`
			}

			texts, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)

			got := make([]string, 0, len(texts.M))
			for _, text := range texts.M {
				got = append(got, text.text)
			}

			assert.Equal(t, tc.want, got)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			entries, ok := all["m"].([]any)
			require.True(t, ok)
			require.Len(t, entries, len(got))

			for i, text := range got {
				var reread any

				require.NoError(t, niceyaml.NewSourceFromString(text).DecodeInto(t.Context(), &reread))
				assert.Equal(t, entries[i], reread, "entry %d", i)
			}
		})
	}
}

func TestDocument_Decode_TextOfAnchoredNull(t *testing.T) {
	t.Parallel()

	// A type that reads text gets an anchor without a node with "null"
	// after the name and before the comment of the anchor. The next entry
	// starts its own line, and the text reads back as the document reads.
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"mapping value with a comment": {
			input: "v:\n  k: &x # c\n  b: 2\n",
			want:  "k: &x null # c\nb: 2\n",
		},
		"mapping value": {
			input: "v:\n  k: &x\n  b: 2\n",
			want:  "k: &x null\nb: 2\n",
		},
		"sequence entry with a comment": {
			input: "v:\n  - &x # c\n  - 2\n",
			want:  "- &x null # c\n- 2\n",
		},
		"mapping value in a sequence entry with a comment": {
			input: "v:\n  - k: &x # c\n  - 2\n",
			want:  "- k: &x null # c\n- 2\n",
		},
		"anchored key with a comment": {
			input: "v:\n  &y k: &x # c\n  b: 2\n",
			want:  "&y k: &x null # c\nb: 2\n",
		},
		"comment before a blank line": {
			input: "v:\n  k: &x # c\n\n  b: 2\n",
			want:  "k: &x null # c\n\nb: 2\n",
		},
		"comment before an alias": {
			input: "v:\n  k: &x # c\n  b: *x\n",
			want:  "k: &x null # c\nb: null",
		},
		"alias of a mapping that holds it": {
			input: "m: &m\n  k: &x # c\n  b: 2\nv: *m\n",
			want:  "k: &x null # c\nb: 2\n",
		},
		"last mapping value with a comment": {
			input: "v:\n  b: 1\n  k: &x # c\nw: 2\n",
			want:  "b: 1\nk: &x null # c\n",
		},
		"last mapping value": {
			input: "v:\n  k: &x\nw: 2\n",
			want:  "k: &x null",
		},
		"last sequence entry with a comment": {
			input: "v:\n  - &x # c\nw: 2\n",
			want:  "- &x null # c\n",
		},
		"last mapping value before a document end": {
			input: "v:\n  k: &x # c\n...\n",
			want:  "k: &x null # c\n",
		},
		"comment after spaces": {
			input: "v:\n  k: &x   # c\n  b: 2\n",
			want:  "k: &x null   # c\nb: 2\n",
		},
		"flow mapping before a comment": {
			input: "v: {k: &x , b: 2} # c\n",
			want:  "{k: &x null , b: 2} # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfNullAfterExplicitColonComment(t *testing.T) {
	t.Parallel()

	// A type that reads text gets "null" before the comment after the
	// colon of an explicit key without a value. The next entry starts its
	// own line, and the text reads back as the document reads.
	tcs := map[string]struct {
		input string
		want  rawString
	}{
		"key": {
			input: "v:\n  ? a\n  : # c\n  b: 2\n",
			want:  "? a\n: null # c\nb: 2\n",
		},
		"key without a node": {
			input: "v:\n  ? \n  : # c\n  b: 2\n",
			want:  "? null\n: null # c\nb: 2\n",
		},
		"tag key": {
			input: "v:\n  ? !t\n  : # c\n  b: 2\n",
			want:  "? !t\n: null # c\nb: 2\n",
		},
		"last entry": {
			input: "v:\n  b: 1\n  ? a\n  : # c\nw: 2\n",
			want:  "b: 1\n? a\n: null # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]rawString](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"])

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, string(got["v"])).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfBlanksAfterColon(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the spaces, tabs, line breaks, and blank
	// lines after the colon of a pair. The value or the next entry then
	// starts on its own line, and go-yaml reads the text as the document
	// reads the value.
	type wrapper struct {
		V rawText `yaml:"v"`
	}

	tcs := map[string]struct {
		input string
		want  string
	}{
		"space after the colon": {
			input: "v:\n  k: \n  j: 2\n",
			want:  "k: \nj: 2\n",
		},
		"tab after the colon": {
			input: "v:\n  k:\t\n  j: 2\n",
			want:  "k:\t\nj: 2\n",
		},
		"sequence entry": {
			input: "v:\n  - k: \n  - 2\n",
			want:  "- k: \n- 2\n",
		},
		"comment in the document": {
			input: "v:\n  k: \n  j: 2\n  l: 3 # c\n",
			want:  "k: null \nj: 2\nl: 3 # c\n",
		},
		"mapping value": {
			input: "v:\n  k: \n    j: 2\n  l: 3\n",
			want:  "k: \n  j: 2\nl: 3\n",
		},
		"sequence value": {
			input: "v:\n  k: \n    - a\n  l: 3\n",
			want:  "k: \n  - a\nl: 3\n",
		},
		"sequence value at the indent of the key": {
			input: "v:\n  k: \n  - a\n  l: 3\n",
			want:  "k: \n- a\nl: 3\n",
		},
		"blank line before the value": {
			input: "v:\n  k: \n\n    j: 2\n  l: 3\n",
			want:  "k: \n\n  j: 2\nl: 3\n",
		},
		"line of spaces after the colon line": {
			input: "v:\n  w:\n    \n    a: 1\n",
			want:  "w:\n  \n  a: 1\n",
		},
		"line of a tab after the colon line": {
			input: "v:\n  w:\n    \t\n    - a\n",
			want:  "w:\n  \t\n  - a\n",
		},
		"explicit key": {
			input: "v:\n  ? k\n  : \n  j: 2\n",
			want:  "? k\n: \nj: 2\n",
		},
		"explicit key without a node": {
			input: "v:\n  ?\n  : \n  j: 2\n",
			want:  "? null\n: \nj: 2\n",
		},
		"explicit key without a node and a value below": {
			input: "v:\n  ?\n  : \n    j: 2\n",
			want:  "? null\n: \n  j: 2\n",
		},
		"no blanks": {
			input: "v:\n  k:\n  j: 2\n",
			want:  "k:\nj: 2\n",
		},
		"colon at the end of the document": {
			input: "v:\n  k:\n",
			want:  "k: null\n",
		},
		"alias of a mapping": {
			input: "w: &b {x: 1}\nv:\n  k: \n    *b\n  l: 3\n",
			want:  "k: {x: 1}\nl: 3\n",
		},
		"alias of a scalar in a sequence entry": {
			input: "w: &b x\nv:\n  - k: \n      *b\n  - 2\n",
			want:  "- k: x\n- 2\n",
		},
		"alias in a flow mapping": {
			input: "w: &b x\nv: {k: \n  *b, l: 3}\n",
			want:  "{k: \n  x, l: 3}\n",
		},
		"flow explicit key with a colon in its text": {
			input: "v: {? \"a:\n  b\"}\n",
			want:  "{? \"a:\n  b\":}\n",
		},
		"flow key with a colon in its text": {
			input: "v: {\"a:\n  b\"}\n",
			want:  "{\"a:\n  b\":}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[struct {
				V any `yaml:"v"`
			}](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, want.V, reread)
		})
	}

	t.Run("whole document", func(t *testing.T) {
		t.Parallel()

		got, err := yamltest.FirstDocument(t, "k: \nj: 2\n").Decode[rawText](t.Context())
		require.NoError(t, err)
		assert.Equal(t, "k: \nj: 2\n", got.text)
	})
}

func TestDocument_Decode_TextOfEmptyTagInFlow(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a value for a tag without content in a
	// flow collection. A secondary scalar tag takes its default value, and
	// "null" takes the place of any other tag. Go-yaml reads the text as
	// the document reads it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"null tag before a brace": {
			input: "v: {a: !!null}\n",
			want:  "{a: !!null null}\n",
		},
		"null tag before a space": {
			input: "v: [!!null ]\n",
			want:  "[!!null null ]\n",
		},
		"null tag in a pair": {
			input: "v: [a: !!null ]\n",
			want:  "[a: !!null null ]\n",
		},
		"null tag before a line break": {
			input: "v: [!!null\n  ]\n",
			want:  "[!!null null\n  ]\n",
		},
		"null tag in a pair before a comma": {
			input: "v: [a: !!null, b]\n",
			want:  "[a: !!null null, b]\n",
		},
		"custom tag before a brace": {
			input: "v: {a: !t}\n",
			want:  "{a: null}\n",
		},
		"custom tag before a space and a brace": {
			input: "v: {a: !t }\n",
			want:  "{a: null }\n",
		},
		"custom tag before a space": {
			input: "v: [!t ]\n",
			want:  "[null ]\n",
		},
		"custom tag before a comma": {
			input: "v: [!t, a]\n",
			want:  "[null, a]\n",
		},
		"custom tag before a space and a comma": {
			input: "v: [!t , a]\n",
			want:  "[null , a]\n",
		},
		"custom tag in a mapping before a comma": {
			input: "v: {a: !t , b: 1}\n",
			want:  "{a: null , b: 1}\n",
		},
		"custom tag before a line break": {
			input: "v: [!t\n  ]\n",
			want:  "[null\n  ]\n",
		},
		"verbatim tag": {
			input: "v: [!<tag:x> ]\n",
			want:  "[null ]\n",
		},
		"map tag": {
			input: "v: [!!map ]\n",
			want:  "[null ]\n",
		},
		"set tag": {
			input: "v: [!!set ]\n",
			want:  "[null ]\n",
		},
		"map tag in a mapping": {
			input: "v: {a: !!map , b: 1}\n",
			want:  "{a: null , b: 1}\n",
		},
		"str tag": {
			input: "v: [!!str ]\n",
			want:  "[!!str \"\" ]\n",
		},
		"str tag before a comma": {
			input: "v: {a: !!str, b: 1}\n",
			want:  "{a: !!str \"\", b: 1}\n",
		},
		"int tag": {
			input: "v: [!!int ]\n",
			want:  "[!!int 0 ]\n",
		},
		"int tag before a tab": {
			input: "v: [!!int\t, b]\n",
			want:  "[!!int 0\t, b]\n",
		},
		"float tag": {
			input: "v: [!!float ]\n",
			want:  "[!!float 0 ]\n",
		},
		"bool tag": {
			input: "v: [!!bool ]\n",
			want:  "[!!bool false ]\n",
		},
		"binary tag": {
			input: "v: [!!binary ]\n",
			want:  "[!!binary \"\" ]\n",
		},
		"int tag key": {
			input: "v: {!!int : a}\n",
			want:  "{!!int 0 : a}\n",
		},
		"explicit keys above their colons": {
			input: "v: {? !!null\n  : 1, ? !!str\n  : 2}\n",
			want:  "{? !!null null\n: 1, ? !!str \"\"\n: 2}\n",
		},
		"explicit null key before a comment": {
			input: "v: {? !!null\n  : 1} # x\n",
			want:  "{? !!null null\n: 1} # x\n",
		},
		"explicit int key before a comment": {
			input: "v: {? !!int\n  : 1} # x\n",
			want:  "{? !!int 0\n: 1} # x\n",
		},
		"explicit bool key before a comment": {
			input: "v: {? !!bool\n  : 1, a: b} # x\n",
			want:  "{? !!bool false\n: 1, a: b} # x\n",
		},
		"explicit key in a sequence before a comment": {
			input: "v: [? !!null\n  : 1] # x\n",
			want:  "[? !!null null\n: 1] # x\n",
		},
		"str tag before an anchor": {
			input: "v: [!!str &x ]\n",
			want:  "[!!str &x \"\" ]\n",
		},
		"int tag before an anchor and a comma": {
			input: "v: [!!int &x , b]\n",
			want:  "[!!int &x 0 , b]\n",
		},
		"anchor before a custom tag": {
			input: "v: [&x !t ]\n",
			want:  "[&x null ]\n",
		},
		"anchor before a map tag": {
			input: "v: [&x !!map ]\n",
			want:  "[&x null ]\n",
		},
		"custom tag before a comment": {
			input: "v: [!t # c\n  ]\n",
			want:  "[null   ]\n",
		},
		"custom tag before a comment and a comma": {
			input: "v: [!t # c\n  , 1]\n",
			want:  "[null   , 1]\n",
		},
		"custom tag after a comment": {
			input: "v: [1, # c\n  !t ]\n",
			want:  "[1, # c\n  null ]\n",
		},
		"str tag before a comment": {
			input: "v: [!!str # c\n  ]\n",
			want:  "[!!str \"\"   ]\n",
		},
		"null tag before a comment": {
			input: "v: [!!null # c\n  ]\n",
			want:  "[!!null null   ]\n",
		},
		"seq tag": {
			input: "v: [!!seq ]\n",
			want:  "[!!seq ]\n",
		},
		"anchor alone in a pair": {
			input: "v: [a: &n ]\n",
			want:  "[a: &n null ]\n",
		},
		"custom tag before an anchor": {
			input: "v: [!t &x ]\n",
			want:  "[&x null ]\n",
		},
	}

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfEmptyAnchorAfterTag(t *testing.T) {
	t.Parallel()

	// A type that reads one flow entry as text gets the default value of
	// a secondary scalar tag after an anchor without content that follows
	// the tag. Niceyaml and go-yaml read the text as the document reads
	// the entry.
	tcs := map[string]struct {
		input   string
		want    string
		mapping bool
		nullKey bool
	}{
		"int tag": {
			input: "m: [!!int &x ]\n",
			want:  "!!int &x 0",
		},
		"bool tag": {
			input: "m: [!!bool &x ]\n",
			want:  "!!bool &x false",
		},
		"float tag": {
			input: "m: [!!float &x ]\n",
			want:  "!!float &x 0",
		},
		"null tag": {
			input: "m: [!!null &x ]\n",
			want:  "!!null &x null",
		},
		"str tag": {
			input: "m: [!!str &x ]\n",
			want:  "!!str &x \"\"",
		},
		"binary tag": {
			input: "m: [!!binary &x ]\n",
			want:  "!!binary &x \"\"",
		},
		"int tag before a comma": {
			input: "m: [!!int &x , 1]\n",
			want:  "!!int &x 0",
		},
		"int tag before a line break": {
			input: "m: [!!int &x\n  ]\n",
			want:  "!!int &x 0",
		},
		"str tag before a comment": {
			input: "m: [!!str &x # c\n  ]\n",
			want:  "!!str &x \"\" # c\n",
		},
		"binary tag before a comment": {
			input: "m: [!!binary &x # c\n  ]\n",
			want:  "!!binary &x \"\" # c\n",
		},
		"int tag before a comment": {
			input: "m: [!!int &x # c\n  ]\n",
			want:  "!!int &x 0 # c\n",
		},
		"int tag after a comment": {
			input: "m: [\n  # d\n  !!int &x ]\n",
			want:  "!!int &x 0",
		},
		"bool tag after a comment": {
			input: "m: [\n  # d\n  !!bool &x ]\n",
			want:  "!!bool &x false",
		},
		"null tag after a comment before a comma": {
			input: "m: [\n  # d\n  !!null &x , 1]\n",
			want:  "!!null &x null",
		},
		"comment between the tag and the anchor": {
			input: "m: [!!int\n  # d\n  &x ]\n",
			want:  "!!int\n&x 0",
		},
		"explicit int key": {
			input: "m: [? !!int &x : b]\n",
			want:  "? !!int &x 0\n: b",
		},
		"explicit str key": {
			input: "m: [? !!str &x : b]\n",
			want:  "? !!str &x \"\"\n: b",
		},
		"flow mapping value": {
			input:   "m: {a: !!int &x }\n",
			want:    "!!int &x 0",
			mapping: true,
		},
		"custom tag": {
			input: "m: [!t &x ]\n",
			want:  "&x null",
		},
		"custom tag on an explicit key": {
			input:   "m: [? !t &x : b]\n",
			want:    "? &x null\n: b",
			nullKey: true,
		},
		"anchor before a custom tag on an explicit key": {
			input:   "m: [? &y !t &x : b]\n",
			want:    "? &y !!null &x null\n: b",
			nullKey: true,
		},
		"anchor before a custom tag alone on an explicit key": {
			input:   "m: [? &x !t : b]\n",
			want:    "? &x null\n: b",
			nullKey: true,
		},
		"anchor before a custom tag alone on an explicit key before a comment": {
			input:   "m: [? &x !t # c\n  : b]\n",
			want:    "? &x null # c\n: b",
			nullKey: true,
		},
		"map tag on an explicit key": {
			input:   "m: [? !!map &x : b]\n",
			want:    "? &x null\n: b",
			nullKey: true,
		},
		"set tag on an explicit key": {
			input:   "m: [? !!set &x : b]\n",
			want:    "? &x null\n: b",
			nullKey: true,
		},
		"map tag on an explicit key before a colon on the next line": {
			input:   "m: [? !!map &x\n  : b]\n",
			want:    "? &x null\n: b",
			nullKey: true,
		},
		"map tag on an explicit key before a comment": {
			input:   "m: [? !!map &x # c\n  : b]\n",
			want:    "? &x null # c\n: b",
			nullKey: true,
		},
		"map tag on an explicit key without a colon": {
			input:   "m: [? !!map &x]\n",
			want:    "? &x null\n:",
			nullKey: true,
		},
		"map tag on an explicit key above a comment line": {
			input:   "m: [? !!map\n   # c\n   &x : b]\n",
			want:    "? \n &x null\n: b",
			nullKey: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			var got string

			if tc.mapping {
				texts, err := doc.Decode[map[string]map[string]*rawText](t.Context())
				require.NoError(t, err)

				got = texts["m"]["a"].text
			} else {
				texts, err := doc.Decode[map[string][]*rawText](t.Context())
				require.NoError(t, err)

				got = texts["m"][0].text
			}

			assert.Equal(t, tc.want, got)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread, goyaml any

			require.NoError(t, niceyaml.NewSourceFromString(got).DecodeInto(t.Context(), &reread))
			require.NoError(t, yaml.Unmarshal([]byte(got), &goyaml))

			var want any

			if tc.mapping {
				m, ok := all["m"].(map[string]any)
				require.True(t, ok)

				want = m["a"]
			} else {
				s, ok := all["m"].([]any)
				require.True(t, ok)
				require.NotEmpty(t, s)

				want = s[0]
			}

			assert.Equal(t, want, reread)
			assert.Equal(t, want, goyaml)

			if tc.nullKey {
				// A map of string keys reads a null key as "null", so the
				// key of a map of any keys tells null from "null".
				keys, err := doc.Decode[map[string][]map[any]any](t.Context())
				require.NoError(t, err)
				require.NotEmpty(t, keys["m"])

				var rereadKeys map[any]any

				require.NoError(t, niceyaml.NewSourceFromString(got).DecodeInto(t.Context(), &rereadKeys))
				assert.Equal(t, keys["m"][0], rereadKeys)
				assert.Contains(t, rereadKeys, nil)
			}
		})
	}
}

func TestDocument_Decode_TextOfFlowWithEmptyAnchorAfterTag(t *testing.T) {
	t.Parallel()

	// A type that reads a whole flow collection as text gets the default
	// value of a secondary scalar tag after an anchor without content that
	// follows the tag, before any comment after the anchor name. Niceyaml
	// and go-yaml read the text as the document reads it.
	tcs := map[string]struct {
		input   string
		want    string
		nullKey bool
	}{
		"bool tag in a mapping": {
			input: "v: {a: !!bool &x , b: 1}\n",
			want:  "{a: !!bool &x false , b: 1}\n",
		},
		"float tag": {
			input: "v: [!!float &x ]\n",
			want:  "[!!float &x 0 ]\n",
		},
		"str tag before a comment": {
			input: "v: [!!str &x # c\n  ]\n",
			want:  "[!!str &x \"\" # c\n  ]\n",
		},
		"int tag before a comment": {
			input: "v: [!!int &x # c\n  ]\n",
			want:  "[!!int &x 0 # c\n  ]\n",
		},
		"null tag before a comment": {
			input: "v: [!!null &x # c\n  ]\n",
			want:  "[!!null &x null # c\n  ]\n",
		},
		"explicit int key": {
			input: "v: {? !!int &x : b}\n",
			want:  "{? !!int &x 0: b}\n",
		},
		"custom tag": {
			input: "v: [!t &x ]\n",
			want:  "[&x null ]\n",
		},
		"custom tag on an explicit key": {
			input:   "v: {? !t &x : b}\n",
			want:    "{? &x null\n    : b}\n",
			nullKey: true,
		},
		"anchor before a custom tag": {
			input: "v: [&y !t &x ]\n",
			want:  "[&y !!null &x null ]\n",
		},
		"anchor before a custom tag on a key": {
			input:   "v: {&y !t &x : b}\n",
			want:    "{&y !!null &x null: b}\n",
			nullKey: true,
		},
		"anchor above a custom tag on an explicit key": {
			input: "v: [? &y\n   !t &x : b]\n",
			want:  "[? \n   &y !!null &x null\n    : b]\n",
		},
		"alias of an anchor before a custom tag": {
			input: "v: [&y !t &x , *y]\n",
			want:  "[&y !!null &x null , !!null &x null]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[map[string]*rawText](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got["v"].text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, niceyaml.NewSourceFromString(got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)

			var goyaml any

			require.NoError(t, yaml.Unmarshal([]byte(got["v"].text), &goyaml))
			assert.Equal(t, want["v"], goyaml)

			if tc.nullKey {
				// A map of string keys reads a null key as "null", so the
				// key of a map of any keys tells null from "null".
				keys, err := doc.Decode[map[string]map[any]any](t.Context())
				require.NoError(t, err)

				var rereadKeys map[any]any

				require.NoError(t, niceyaml.NewSourceFromString(got["v"].text).DecodeInto(t.Context(), &rereadKeys))
				assert.Equal(t, keys["v"], rereadKeys)
				assert.Contains(t, rereadKeys, nil)
			}
		})
	}
}

func TestDocument_Decode_TextOfEmptyTagEntry(t *testing.T) {
	t.Parallel()

	// A type that reads one flow entry as text gets the default value of
	// a secondary scalar tag without content, also after an anchor before
	// the tag and in an explicit key. Niceyaml and go-yaml read the text
	// as the document reads the entry.
	tcs := map[string]struct {
		input   string
		want    string
		mapping bool
	}{
		"int tag after an anchor before a comma": {
			input: "m: [&y !!int, 1]\n",
			want:  "!!int 0",
		},
		"int tag after an anchor": {
			input: "m: [&y !!int ]\n",
			want:  "!!int 0 ",
		},
		"bool tag after an anchor": {
			input: "m: [&y !!bool]\n",
			want:  "!!bool false",
		},
		"float tag after an anchor": {
			input: "m: [&y !!float, 1]\n",
			want:  "!!float 0",
		},
		"null tag after an anchor": {
			input: "m: [&y !!null , 1]\n",
			want:  "!!null null ",
		},
		"str tag after an anchor": {
			input: "m: [&y !!str, 1]\n",
			want:  "!!str \"\"",
		},
		"binary tag after an anchor": {
			input: "m: [&y !!binary, 1]\n",
			want:  "!!binary \"\"",
		},
		"int tag after an anchor before a tab": {
			input: "m: [&y !!int\t, 1]\n",
			want:  "!!int 0\t",
		},
		"int tag after an anchor before a comment": {
			input: "m: [&y !!int # c\n  , 1]\n",
			want:  "!!int 0 # c\n",
		},
		"int tag after an anchor and a comment": {
			input: "m: [\n  # d\n  &y !!int , 1]\n",
			want:  "!!int 0 ",
		},
		"int tag below its anchor": {
			input: "m: [&y\n  !!int , 1]\n",
			want:  "!!int 0 ",
		},
		"int tag": {
			input: "m: [!!int, 1]\n",
			want:  "!!int 0",
		},
		"bool tag": {
			input: "m: [!!bool]\n",
			want:  "!!bool false",
		},
		"str tag": {
			input: "m: [!!str, 1]\n",
			want:  "!!str \"\"",
		},
		"int tag before a comment": {
			input: "m: [!!int # c\n  , 1]\n",
			want:  "!!int 0 # c\n",
		},
		"int tag before a line break": {
			input:   "m: {a: !!int\n  , b: 1}\n",
			want:    "!!int 0\n",
			mapping: true,
		},
		"flow mapping value after an anchor": {
			input:   "m: {a: &y !!int , b: 1}\n",
			want:    "!!int 0 ",
			mapping: true,
		},
		"int tag of an explicit key": {
			input: "m: [? !!int : 1]\n",
			want:  "? !!int 0\n: 1",
		},
		"bool tag of an explicit key": {
			input: "m: [? !!bool : 1]\n",
			want:  "? !!bool false\n: 1",
		},
		"int tag of an explicit key before a comment": {
			input: "m: [? !!int # c\n  : 1]\n",
			want:  "? !!int 0 # c\n: 1",
		},
		"int tag of an explicit key without a colon": {
			input: "m: [? !!int, 1]\n",
			want:  "? !!int 0\n:",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			var got string

			if tc.mapping {
				texts, err := doc.Decode[map[string]map[string]*rawText](t.Context())
				require.NoError(t, err)

				got = texts["m"]["a"].text
			} else {
				texts, err := doc.Decode[map[string][]*rawText](t.Context())
				require.NoError(t, err)

				got = texts["m"][0].text
			}

			assert.Equal(t, tc.want, got)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread, goyaml any

			require.NoError(t, niceyaml.NewSourceFromString(got).DecodeInto(t.Context(), &reread))
			require.NoError(t, yaml.Unmarshal([]byte(got), &goyaml))

			var want any

			if tc.mapping {
				m, ok := all["m"].(map[string]any)
				require.True(t, ok)

				want = m["a"]
			} else {
				s, ok := all["m"].([]any)
				require.True(t, ok)
				require.NotEmpty(t, s)

				want = s[0]
			}

			assert.Equal(t, want, reread)
			assert.Equal(t, want, goyaml)
		})
	}
}

func TestDocument_Decode_TextOfTabAfterAnchorName(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a space in place of each tab after the
	// name of an anchor. Go-yaml reads a tab after an anchor name, and the
	// text after the tab, into the name. Go-yaml reads the text as the
	// document reads it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"flow sequence": {
			input: "v: [&x\tb]\n",
			want:  "[&x b]\n",
		},
		"flow mapping value": {
			input: "v: {a: &x\tb}\n",
			want:  "{a: &x b}\n",
		},
		"block mapping value": {
			input: "v:\n  k: &x\t1\n",
			want:  "k: &x 1\n",
		},
		"anchor after a tag": {
			input: "v: !!str &x\tb\n",
			want:  "!!str &x b\n",
		},
		"block mapping key": {
			input: "v:\n  &x\tk: 1\n",
			want:  "&x k: 1\n",
		},
		"block sequence entry": {
			input: "v:\n  - &x\tb\n",
			want:  "- &x b\n",
		},
		"explicit key": {
			input: "v:\n  ? &x\tk\n  : 1\n",
			want:  "? &x k\n: 1\n",
		},
		"flow mapping under a block mapping value": {
			input: "v:\n  k: &x\t{a: 1}\n",
			want:  "k: &x {a: 1}\n",
		},
		"double-quoted scalar": {
			input: "v:\n  k: &x\t\"q\"\n",
			want:  "k: &x \"q\"\n",
		},
		"anchor before its alias": {
			input: "v: [&x\t1, *x]\n",
			want:  "[&x 1, 1]\n",
		},
		"comment after the name": {
			input: "v:\n  k: &x\t# c\n    b\n",
			want:  "k: &x # c\n  b\n",
		},
	}

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, fmt.Sprintf("%#v", want["v"]), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestDocument_Decode_TextOfExplicitKeyAnchorAboveNode(t *testing.T) {
	t.Parallel()

	// A type that reads text gets an anchor that ends the line of the "?"
	// of an explicit key, and a tag after it, on the line of the node.
	// Go-yaml groups an anchor only with a scalar on its line. The lines
	// that held the properties stay, so the text keeps its line count, and
	// go-yaml reads the text as the document reads it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"block mapping": {
			input: "v:\n  ? &k\n    a\n  : 1\n",
			want:  "? \n  &k a\n: 1\n",
		},
		"block sequence entry": {
			input: "v:\n  - ? &k\n      a\n    : 1\n",
			want:  "- ? \n    &k a\n  : 1\n",
		},
		"flow sequence": {
			input: "v: [? &k\n    a\n  : 1]\n",
			want:  "[? \n    &k a\n  : 1]\n",
		},
		"flow mapping": {
			input: "v: {? &k\n    a\n  : 1}\n",
			want:  "{? \n    &k a\n  : 1}\n",
		},
		"comment after the anchor": {
			input: "v:\n  ? &k # c\n    a\n  : 1\n",
			want:  "? # c\n  &k a\n: 1\n",
		},
		"tag after the anchor": {
			input: "v: [? &k !t\n    a\n  : 1]\n",
			want:  "[? \n    &k !t a\n  : 1]\n",
		},
		"tag on a line of its own": {
			input: "v: [? &k\n    !t\n    a\n  : 1]\n",
			want:  "[? \n\n    &k !t a\n  : 1]\n",
		},
		"tag on the line of the node": {
			input: "v:\n  ? &k\n    !t a\n  : 1\n",
			want:  "? \n  &k !t a\n: 1\n",
		},
		"implicit value in a flow mapping": {
			input: "v: {? &k\n    a: b}\n",
			want:  "{? \n    &k a: b}\n",
		},
		"double-quoted node": {
			input: "v:\n  ? &k\n    \"a\"\n  : 1\n",
			want:  "? \n  &k \"a\"\n: 1\n",
		},
		"plain node on two lines": {
			input: "v:\n  ? &k\n    a\n    b\n  : 1\n",
			want:  "? \n  &k a\n  b\n: 1\n",
		},
		"block scalar node": {
			input: "v:\n  ? &k\n    |\n     a\n  : 1\n",
			want:  "? \n  &k |\n   a\n: 1\n",
		},
		"second entry of a flow sequence": {
			input: "v: [x, ? &k\n    a\n  : 1]\n",
			want:  "[x, ? \n    &k a\n  : 1]\n",
		},
		"comment that holds the tag": {
			input: "v:\n  ? &k # !t\n    !t a\n  : 1\n",
			want:  "? # !t\n  &k !t a\n: 1\n",
		},
		"comment that holds the tag above the tag": {
			input: "v: {? &k # !t\n    !t\n    a\n  : 1}\n",
			want:  "{? # !t\n\n    &k !t a\n  : 1}\n",
		},
		"non-specific tag": {
			input: "v:\n  ? &k # hi!\n    ! a\n  : 1\n",
			want:  "? # hi!\n  &k ! a\n: 1\n",
		},
		"comment after the tag that holds the tag": {
			input: "v: [? &k\n    !t # !t\n    a\n  : 1]\n",
			want:  "[? \n        &k !t a\n  : 1]\n",
		},
		"tabs after the properties": {
			input: "v: [? &k\t!t\t\n    a\n  : 1]\n",
			want:  "[? \n    &k !t a\n  : 1]\n",
		},
		"tab between the tag and the node": {
			input: "v:\n  ? &k\n    !t\t a\n  : 1\n",
			want:  "? \n  &k !t a\n: 1\n",
		},
		"tag without content in a flow mapping": {
			input: "v: {? &k\n    !t\n  : 1}\n",
			want:  "{? \n    &k null\n    : 1}\n",
		},
		"tag without content in a flow sequence": {
			input: "v: [? &k\n    !t\n  : 1]\n",
			want:  "[? \n    &k null\n    : 1]\n",
		},
		"comment after the anchor of a tag without content": {
			input: "v: {? &k # c\n    !t\n  : 1}\n",
			want:  "{? &k null # c\n    : 1}\n",
		},
	}

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, fmt.Sprintf("%#v", want["v"]), fmt.Sprintf("%#v", reread))
		})
	}
}

func TestDocument_Decode_TextOfFlowSequencePair(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the single pair of a flow sequence as a
	// block mapping. A flow collection lets a line of the pair start left
	// of the first token of the pair. The text moves such lines right, so
	// that each starts past the column of that token. The lines before the
	// colon and the lines after it keep their place relative to each other.
	// The content of a block scalar with an indentation indicator starts at
	// the indicator past that column. A comment line after that content
	// starts at the column. Properties that end the line of the
	// "?" move to the line of the node. Niceyaml and go-yaml read the text
	// as the document reads the entry.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"anchor above a tagged node": {
			input: "m: [? &y\n   !t a\n  : b]\n",
			want:  "? \n &y !t a\n: b",
		},
		"anchor above a null tag": {
			input: "m: [? &y\n   !!null\n  : b]\n",
			want:  "? \n &y !!null null\n: b",
		},
		"anchor above a str tag": {
			input: "m: [? &y\n   !!str\n  : b]\n",
			want:  "? \n &y !!str \"\"\n: b",
		},
		"anchor above a null tag before a comment": {
			input: "m: [? &y\n   !!null # c\n  : b]\n",
			want:  "? \n &y !!null null # c\n: b",
		},
		"anchor and int tag on the line of the explicit key": {
			input: "m: [? &y !!int\n  : b]\n",
			want:  "? &y !!int 0\n: b",
		},
		"anchor above a node on the line of the colon": {
			input: "m: [? &x\n  a : b]\n",
			want:  "? \n &x a\n: b",
		},
		"anchor above a tagged node on the line of the colon": {
			input: "m: [? &x\n  !t a : b]\n",
			want:  "? \n &x !t a\n: b",
		},
		"anchor above a custom tag alone": {
			input: "m: [? &x\n  !t\n  : b]\n",
			want:  "? \n &x null\n: b",
		},
		"anchor and tag above the node": {
			input: "m: [? &x !t\n   a\n  : b]\n",
			want:  "? \n &x !t a\n: b",
		},
		"comment after the anchor": {
			input: "m: [? &x # c\n   a\n  : b]\n",
			want:  "? # c\n &x a\n: b",
		},
		"node below the explicit key": {
			input: "m: [? \n   a\n  : b]\n",
			want:  "? \n a\n: b",
		},
		"explicit key without a colon": {
			input: "m: [? &x\n  a]\n",
			want:  "? \n &x a\n:",
		},
		"plain key on two lines": {
			input: "m: [? a\n  b\n  : c]\n",
			want:  "? a\n b\n: c",
		},
		"value on two lines": {
			input: "m: [? a : b\n  c]\n",
			want:  "? a\n: b\n c",
		},
		"value of an implicit key on two lines": {
			input: "m: [a: b\n  c]\n",
			want:  "a: b\n c",
		},
		"flow sequence value": {
			input: "m: [a: [b,\n  c]]\n",
			want:  "a: [b,\n c]",
		},
		"second entry": {
			input: "m: [x, ? &y\n   !t a\n  : b]\n",
			want:  "? \n &y !t a\n: b",
		},
		"alias of a block mapping": {
			input: "a: &a\n  x: 1\n  y: [2,\n   3]\nm: [k: *a]\n",
			want:  "k:\n x: 1\n y: [2,\n  3]",
		},
		"alias of a block scalar": {
			input: "a: &a |\n  x\n  y\nm: [? k\n  : *a]\n",
			want:  "? k\n: |\n x\n y\n",
		},
		"alias of a block scalar with an indentation indicator": {
			input: "a: &a |1\n  x\nm: [? k\n  : *a]\n",
			want:  "? k\n: |1\n  x\n",
		},
		"alias of a block scalar with an indentation indicator after an implicit key": {
			input: "a: &a |2\n   x\n  y\nm: [k: *a]\n",
			want:  "k: |2\n   x\n  y\n",
		},
		"alias of a folded scalar with an indentation indicator": {
			input: "a: &a >1\n   x\n  y\n  z\nm: [k: *a]\n",
			want:  "k: >1\n   x\n  y\n  z\n",
		},
		"alias of a block scalar with an indentation indicator after a colon past the column": {
			input: "a: &a |2-\n    x\n   y\nm: [? k\n        : *a]\n",
			want:  "? k\n: |2-\n    x\n   y\n",
		},
		"alias of a tagged block scalar with an indentation indicator": {
			input: "a: &a !t |1\n  x\nm: [k: *a]\n",
			want:  "k: !t |1\n  x\n",
		},
		"comment after an alias of a block scalar with an indentation indicator": {
			input: "a: &a |1\n  x\nm: [k: *a # c\n  ]\n",
			want:  "k: |1\n  x\n# c\n",
		},
		"comment after an alias of a block scalar with an indentation indicator after an explicit key": {
			input: "a: &a |1\n  x\nm: [? k\n  : *a # c\n  ]\n",
			want:  "? k\n: |1\n  x\n# c\n",
		},
		"alias of a block scalar with an indentation indicator below a comment": {
			input: "a: &a |1\n  x\nm: [k: # c\n   *a]\n",
			want:  "k: # c\n |1\n  x\n",
		},
		"alias of a block scalar with an indentation indicator below a comment after an explicit key": {
			input: "a: &a |2\n   x\nm: [? k\n  : # c\n   *a]\n",
			want:  "? k\n: # c\n |2\n   x\n",
		},
		"colon past the column of the explicit key": {
			input: "m: [? k\n        : b]\n",
			want:  "? k\n: b",
		},
		"anchor above a str tag without a colon": {
			input: "m: [? &y\n   !!str]\n",
			want:  "? \n &y !!str \"\"\n:",
		},
		"anchor above an int tag without a colon": {
			input: "m: [? &y\n   !!int\n  ]\n",
			want:  "? \n &y !!int 0\n:\n",
		},
		"anchor above a custom tag alone without a colon": {
			input: "m: [? &y\n   !t\n  ]\n",
			want:  "? \n &y null\n:",
		},
		"anchor and null tag on the line of the explicit key without a colon": {
			input: "m: [? &y !!null\n  ]\n",
			want:  "? &y !!null null\n:\n",
		},
		"tag above an anchored node": {
			input: "m: [? !t\n   &y a\n  : b]\n",
			want:  "? \n !t &y a\n: b",
		},
		"str tag above an anchor alone": {
			input: "m: [? !!str\n   &y\n  : b]\n",
			want:  "? \n !!str &y \"\"\n: b",
		},
		"tag above the node": {
			input: "m: [? !t\n  a\n  : b]\n",
			want:  "? \n !t a\n: b",
		},
		"tag and anchor above the node": {
			input: "m: [? !t &y\n  a\n  : b]\n",
			want:  "? \n !t &y a\n: b",
		},
		"tag and anchor on lines of their own above the node": {
			input: "m: [? !t\n  &y\n  a\n  : b]\n",
			want:  "? \n\n !t &y a\n: b",
		},
		"comment after the tag": {
			input: "m: [? !t # c\n  a\n  : b]\n",
			want:  "? # c\n !t a\n: b",
		},
		"tag above the node without a colon": {
			input: "m: [? !t\n  a]\n",
			want:  "? \n !t a\n:",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			type wrapper struct {
				M []*rawText `yaml:"m"`
			}

			texts, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			require.NotEmpty(t, texts.M)

			got := texts.M[len(texts.M)-1].text
			assert.Equal(t, tc.want, got)

			all, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			entries, ok := all["m"].([]any)
			require.True(t, ok)
			require.NotEmpty(t, entries)

			want := fmt.Sprintf("%#v", entries[len(entries)-1])

			var reread, goyaml any

			require.NoError(t, niceyaml.NewSourceFromString(got).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want, fmt.Sprintf("%#v", reread))

			require.NoError(t, yaml.Unmarshal([]byte(got), &goyaml))
			assert.Equal(t, want, fmt.Sprintf("%#v", goyaml))
		})
	}
}

func TestDocument_Decode_TextOfFlowImplicitKeyComment(t *testing.T) {
	t.Parallel()

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	// A type that reads text gets "null" and a space before the line
	// comment of an implicit key in a flow mapping that the document
	// writes without a colon, and it gets that comment once. Go-yaml reads
	// the text as the document reads it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"plain key": {
			input: "v: {a # c\n  }\n",
			want:  "{a : null # c\n  }\n",
		},
		"plain key in a block sequence": {
			input: "v:\n  - {a # c\n    }\n",
			want:  "- {a : null # c\n  }\n",
		},
		"plain key in a block mapping": {
			input: "v:\n  k: {a # c\n    }\n",
			want:  "k: {a : null # c\n  }\n",
		},
		"two plain keys": {
			input: "v: {a # c\n  , b # d\n  }\n",
			want:  "{a : null # c\n  , b : null # d\n  }\n",
		},
		"plain key after a pair": {
			input: "v: {a: 1, b # c\n  }\n",
			want:  "{a: 1, b : null # c\n  }\n",
		},
		"comment without a space after the hash": {
			input: "v: {a #c\n  }\n",
			want:  "{a : null #c\n  }\n",
		},
		"tab before the comment": {
			input: "v: {a\t# c\n  }\n",
			want:  "{a\t: null # c\n  }\n",
		},
		"single-quoted key": {
			input: "v: {'a' # c\n  }\n",
			want:  "{'a': null # c\n  }\n",
		},
		"single-quoted key in a block sequence": {
			input: "v:\n  - {'a' # c\n    }\n",
			want:  "- {'a': null # c\n  }\n",
		},
		"double-quoted key": {
			input: "v: {\"a\" # c\n  }\n",
			want:  "{\"a\": null # c\n  }\n",
		},
		"spaces before the comment of a quoted key": {
			input: "v: {'a'   # c\n  }\n",
			want:  "{'a': null   # c\n  }\n",
		},
		"key with a colon": {
			input: "v: {a: # c\n  }\n",
			want:  "{a: null # c\n  }\n",
		},
		"str tag key": {
			input: "v: {!!str # c\n  }\n",
			want:  "{!!str \"\" : null # c\n  }\n",
		},
		"null tag key": {
			input: "v: {!!null # c\n  }\n",
			want:  "{!!null null : null # c\n  }\n",
		},
		"anchored key": {
			input: "v: {&x a # c\n  }\n",
			want:  "{&x a # c\n: null  }\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfFlowExplicitKeyComment(t *testing.T) {
	t.Parallel()

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	// A type that reads text gets ": null" before the line comment of an
	// explicit key in a flow collection that the document writes without
	// a colon, on the line of the key, and it gets that comment once.
	// Go-yaml reads the text as the document reads it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"plain key in a flow sequence": {
			input: "v: [? a # c\n  ]\n",
			want:  "[? a : null # c\n  ]\n",
		},
		"plain key in a flow mapping": {
			input: "v: {? a # c\n  }\n",
			want:  "{? a : null # c\n  }\n",
		},
		"plain key before an entry": {
			input: "v: [? a # c\n  , b]\n",
			want:  "[? a : null # c\n  , b]\n",
		},
		"plain key in a block sequence": {
			input: "v:\n  - [? a # c\n    ]\n",
			want:  "- [? a : null # c\n  ]\n",
		},
		"plain key in a block mapping": {
			input: "v:\n  k: [? a # c\n    ]\n",
			want:  "k: [? a : null # c\n  ]\n",
		},
		"two plain keys": {
			input: "v: [? a # c\n  , ? b # d\n  ]\n",
			want:  "[? a : null # c\n  , ? b : null # d\n  ]\n",
		},
		"single-quoted key in a block sequence": {
			input: "v:\n  - [? 'a' # c\n    ]\n",
			want:  "- [? 'a': null # c\n  ]\n",
		},
		"anchored key": {
			input: "v: [? &x a # c\n  ]\n",
			want:  "[? &x a : null # c\n  ]\n",
		},
		"tagged key": {
			input: "v: [? !!str a # c\n  ]\n",
			want:  "[? !!str a : null # c\n  ]\n",
		},
		"tagged and anchored key in a block sequence": {
			input: "v:\n  - [? !!str &y a # c\n    , b]\n",
			want:  "- [? !!str &y a : null # c\n  , b]\n",
		},
		"str tag key in a flow sequence": {
			input: "v: [? !!str # c\n  ]\n",
			want:  "[? !!str \"\" : null # c\n  ]\n",
		},
		"str tag key in a flow mapping": {
			input: "v: {? !!str # c\n  }\n",
			want:  "{? !!str \"\" : null # c\n  }\n",
		},
		"str tag key in a block sequence": {
			input: "v:\n  - [? !!str # c\n    ]\n",
			want:  "- [? !!str \"\" : null # c\n  ]\n",
		},
		"null tag key": {
			input: "v: [? !!null # c\n  ]\n",
			want:  "[? !!null null : null # c\n  ]\n",
		},
		"colon on the next line": {
			input: "v: [? a\n  : # c\n  ]\n",
			want:  "[? a\n  : null # c\n  ]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			var reread any

			require.NoError(t, yaml.Unmarshal([]byte(got.V.text), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfExplicitKeyCommentLine(t *testing.T) {
	t.Parallel()

	type wrapper struct {
		V rawText `yaml:"v"`
	}

	// A type that reads text gets each comment line between the "?" of an
	// explicit key and its node, and between the key and its ":", where
	// the document has it. The text reads as the document reads.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"comment line after the ? in a block mapping": {
			input: "v:\n  ?\n    # c\n    j\n  : 2\n",
			want:  "?\n  # c\n  j\n: 2\n",
		},
		"comment line after the ? above a flow sequence": {
			input: "v:\n  ?\n    # c\n    [a]\n  : 2\n",
			want:  "?\n  # c\n  [a]\n: 2\n",
		},
		"comment line after the ? in a flow sequence": {
			input: "v:\n  a: [k, ?\n    # c\n    j: 2]\n",
			want:  "a: [k, ?\n  # c\n  j: 2]\n",
		},
		"comment line after the ? in a flow mapping": {
			input: "v:\n  a: {?\n    # c\n    j: 2}\n",
			want:  "a: {?\n  # c\n  j: 2}\n",
		},
		"comment lines on both sides of the node": {
			input: "v:\n  ?\n    # c\n    j\n    # d\n  : 2\n",
			want:  "?\n  # c\n  j\n  # d\n: 2\n",
		},
		"comment line before the colon": {
			input: "v:\n  ? j\n  # c\n  : 2\n",
			want:  "? j\n# c\n: 2\n",
		},
		"comment lines before the colon": {
			input: "v:\n  ? j\n  # c\n  # d\n  : 2\n",
			want:  "? j\n# c\n# d\n: 2\n",
		},
		"comment line between blank lines before the colon": {
			input: "v:\n  ? j\n\n  # c\n\n  : 2\n",
			want:  "? j\n\n# c\n\n: 2\n",
		},
		"comment line below a block scalar key that keeps its line breaks": {
			input: "v:\n  ? |+\n    lit\n\n  # c\n  : 2\n",
			want:  "? |+\n  lit\n\n# c\n: 2\n",
		},
		"comment line before the colon of a key without a node": {
			input: "v:\n  ?\n  # c\n  : 2\n",
			want:  "? null\n# c\n: 2\n",
		},
		"comment line before the colon of a quoted key": {
			input: "v:\n  ? 'j'\n  # c\n  : 2\n",
			want:  "? 'j'\n# c\n: 2\n",
		},
		"comment line before the colon of a flow sequence key": {
			input: "v:\n  ? [a]\n  # c\n  : 2\n",
			want:  "? [a]\n# c\n: 2\n",
		},
		"comment line before the colon of an alias key": {
			input: "w: &x a\nv:\n  ? *x\n  # c\n  : 2\n",
			want:  "? a\n# c\n: 2\n",
		},
		"comment line before the colon of a flow mapping key": {
			input: "v:\n  ? {a: b}\n  # c\n  : 2\n",
			want:  "? {a: b}\n# c\n: 2\n",
		},
		"comment line before the colon of a tag without content": {
			input: "v:\n  ? j\n  # c\n  : !!str\n",
			want:  "? j\n# c\n: !!str\n",
		},
		"line comment of an explicit key above a tag without content": {
			input: "v:\n  ? j # x\n  : !!str\n",
			want:  "? j # x\n: !!str\n",
		},
		"comment line before the colon of a block mapping value": {
			input: "v:\n  ? j\n  # c\n  :\n    a: 1\n",
			want:  "? j\n# c\n:\n  a: 1\n",
		},
		"comment lines before and after the colon": {
			input: "v:\n  ? j\n  # c\n  :\n  # d\n    - 1\n",
			want:  "? j\n# c\n:\n# d\n  - 1\n",
		},
		"comment line before the colon in a block sequence": {
			input: "v:\n  - ? j\n    # c\n    : 2\n",
			want:  "- ? j\n  # c\n  : 2\n",
		},
		"comment line between a tag and its colon": {
			input: "v:\n  !!str\n  # c\n  : 2\n",
			want:  "!!str\n# c\n: 2\n",
		},
		// The value would take the comment line as its head comment, in
		// place of its line comment. So the comment line drops, and the
		// line comment stays.
		"comment line before the colon of a value with a line comment": {
			input: "v:\n  ? j\n  # c\n  : 2 # v\n  k: 1\n",
			want:  "? j\n: 2 # v\nk: 1\n",
		},
		"comment line before the colon of a value with a line comment in a block sequence": {
			input: "v:\n  - ? j\n    # c\n    : 2 # v\n  - x\n",
			want:  "- ? j\n  : 2 # v\n- x\n",
		},
		"comment line before the colon of a quoted value with a line comment": {
			input: "v:\n  ? j\n  # c\n  : \"2\" # v\n  k: 1\n",
			want:  "? j\n: \"2\" # v\nk: 1\n",
		},
		"comment line before the colon of a flow sequence with a line comment": {
			input: "v:\n  ? j\n  # c\n  : [1,\n    2] # v\n  k: 1\n",
			want:  "? j\n: [1,\n  2] # v\nk: 1\n",
		},
		"comment line before the colon of a block scalar with a line comment": {
			input: "v:\n  ? j\n  # c\n  : | # v\n    lit\n  k: 1\n",
			want:  "? j\n: | # v\n  lit\nk: 1\n",
		},
		"comment line before the colon of an anchored value with a line comment": {
			input: "v:\n  ? j\n  # c\n  : &a 2 # v\n  k: 1\n",
			want:  "? j\n# c\n: &a 2 # v\nk: 1\n",
		},
		"comment line before the colon of an alias with a line comment": {
			input: "w: &a x\nv:\n  ? j\n  # c\n  : *a # v\n  k: 1\n",
			want:  "? j\n# c\n: x # v\nk: 1\n",
		},
		// The parser gives the line comment of a value that spans lines to
		// the next entry as its head comment, so the comment shows once.
		"comment line before the colon of an anchored value on two lines with a line comment": {
			input: "v:\n  ? j\n  # c\n  : &a 'x\n    y' # v\n  k: 1\n",
			want:  "? j\n# c\n: &a 'x\n  y' # v\nk: 1\n",
		},
		"comment line between a tag and the colon of a value on two lines with a line comment": {
			input: "v:\n  !!str\n  # c\n  : 'a\n    b' # v\n  k: 1\n",
			want:  "!!str\n# c\n: 'a\n  b' # v\nk: 1\n",
		},
		"comment line between a tag and the colon of a value with a line comment": {
			input: "v:\n  !!str\n  # c\n  : 2 # v\n  k: 1\n",
			want:  "!!str\n# c\n: 2 # v\nk: 1\n",
		},
		"comment line between a tag and the colon of a flow sequence with a line comment": {
			input: "v:\n  !!str\n  # c\n  : [2] # v\n  k: 1\n",
			want:  "!!str\n# c\n: [2] # v\nk: 1\n",
		},
		"comment line between a tag and the colon of a block scalar with a line comment": {
			input: "v:\n  !!str\n  # c\n  : | # v\n    lit\n  k: 1\n",
			want:  "!!str\n# c\n: | # v\n  lit\nk: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			got, err := doc.Decode[wrapper](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.V.text)

			want, err := doc.Decode[map[string]any](t.Context())
			require.NoError(t, err)

			reread, err := yamltest.FirstDocument(t, got.V.text).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_ExplicitKeyAnchorAboveNodeEndsDocument(t *testing.T) {
	t.Parallel()

	// An explicit key whose anchor ends the line of its "?" can end the
	// document. The decode of such a key into a type that reads text does
	// not fail.
	type wrapper struct {
		V rawText `yaml:"v"`
	}

	_, err := yamltest.FirstDocument(t, "v:\n  ? &k\n    a\n").Decode[wrapper](t.Context())
	require.NoError(t, err)
}

func TestNode_Decode_AnchorBeforeNodeReadsReference(t *testing.T) {
	t.Parallel()

	// The decode of a Node below the body reads the anchors of the document
	// before the node that its aliases need. Such an anchor can hold an
	// alias to a reference document, which the decode then reads too.
	ref := "s2: &r2 a b\n"

	tcs := map[string]struct {
		input string
		path  paths.Path
		want  any
	}{
		"alias of an anchor inside an anchored mapping that reads a reference document": {
			input: stringtest.LinesLF("c: &k0", "  a: *r2", "  d: &k4 1", "b: [*k4]"),
			path:  paths.Current().Child("b"),
			want:  []any{uint64(1)},
		},
		"alias of the anchored mapping that reads a reference document": {
			input: stringtest.LinesLF("c: &k0", "  a: *r2", "  d: &k4 1", "b: [*k0]"),
			path:  paths.Current().Child("b"),
			want:  []any{map[string]any{"a": "a b", "d": uint64(1)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, yamltest.References(ref))

			got, err := yamltest.At(t, doc, tc.path).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNode_Decode_AliasKeyOfInterfaceType(t *testing.T) {
	t.Parallel()

	// An alias key of a scalar anchor decodes into a map of interface keys
	// as a plain key of the anchor's text does.
	tcs := map[string]struct {
		input string
		refs  string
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
		"anchor in a reference document": {
			input: "s:\n  *k : 1\n",
			refs:  "k: &k 0x10\n",
			want:  uint64(16),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []niceyaml.SourceOption

			if tc.refs != "" {
				opts = append(opts, yamltest.References(tc.refs))
			}

			doc := yamltest.FirstDocument(t, tc.input, opts...)

			ints, err := doc.Decode[struct {
				S map[any]int `yaml:"s"`
			}](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[any]int{tc.want: 1}, ints.S)

			values, err := doc.Decode[struct {
				S map[any]any `yaml:"s"`
			}](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[any]any{tc.want: uint64(1)}, values.S)
		})
	}
}

func TestNode_Decode_AliasKeyOfTypedAnchor(t *testing.T) {
	t.Parallel()

	// An alias key takes the value that the decoder kept for its anchor. A
	// field that the decoder decodes before the map keeps a value of its own
	// type. A struct decodes its fields in the order that it declares them,
	// so a field after the map leaves the key at the value of the anchor's
	// text.
	tcs := map[string]struct {
		input  string
		decode func(*testing.T, *niceyaml.Node) (any, error)
		want   any
	}{
		"string field before the map": {
			input: "k: &k abc\ns:\n  *k : 1\n",
			decode: func(t *testing.T, n *niceyaml.Node) (any, error) {
				t.Helper()

				v, err := n.Decode[struct {
					K string      `yaml:"k"`
					S map[any]int `yaml:"s"`
				}](t.Context())

				return v.S, err
			},
			want: map[any]int{"abc": 1},
		},
		"int field before the map": {
			input: "k: &k 0x10\ns:\n  *k : 1\n",
			decode: func(t *testing.T, n *niceyaml.Node) (any, error) {
				t.Helper()

				v, err := n.Decode[struct {
					K int         `yaml:"k"`
					S map[any]int `yaml:"s"`
				}](t.Context())

				return v.S, err
			},
			want: map[any]int{16: 1},
		},
		"int field after the map": {
			input: "k: &k 0x10\ns:\n  *k : 1\n",
			decode: func(t *testing.T, n *niceyaml.Node) (any, error) {
				t.Helper()

				v, err := n.Decode[struct {
					S map[any]int `yaml:"s"`
					K int         `yaml:"k"`
				}](t.Context())

				return v.S, err
			},
			want: map[any]int{uint64(16): 1},
		},
		"map of string keys": {
			input: "k: &k 0x10\ns:\n  *k : 1\n",
			decode: func(t *testing.T, n *niceyaml.Node) (any, error) {
				t.Helper()

				v, err := n.Decode[struct {
					S map[string]int `yaml:"s"`
				}](t.Context())

				return v.S, err
			},
			want: map[string]int{"16": 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.decode(t, yamltest.FirstDocument(t, tc.input))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDocument_Decode_TextOfHeadCommentBeforeFlowMapping(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the comment lines above a flow mapping
	// before its opening brace. A Source reads that text without an
	// error.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"block mapping value": {
			input: "v:\n  # h\n  {a: 1}\n",
			want:  "v:\n  # h\n  {a: 1}\n",
		},
		"flow sequence entry": {
			input: "v: [\n  # h\n  {a: 1}]\n",
			want:  "v: [\n  # h\n  {a: 1}]\n",
		},
		"root": {
			input: "# h\n{a: 1}\n",
			want:  "# h\n{a: 1}\n",
		},
		"before another key": {
			input: "k:\n  # h\n  {a: 1}\nw: 2\n",
			want:  "k:\n  # h\n  {a: 1}\nw: 2\n",
		},
		"anchor on the key line": {
			input: "v: &a\n  # h\n  {a: 1}\n",
			want:  "v: &a\n  # h\n  {a: 1}\n",
		},
		"tag on the key line": {
			input: "v: !!map\n  # h\n  {a: 1}\n",
			want:  "v: !!map\n  # h\n  {a: 1}\n",
		},
		"flow mapping value": {
			input: "v: {k:\n  # h\n  {a: 1}}\n",
			want:  "v: {k:\n  # h\n  {a: 1}}\n",
		},
		"flow sequence entry after another": {
			input: "v: [a,\n  # h\n  {a: 1}]\n",
			want:  "v: [a,\n  # h\n  {a: 1}]\n",
		},
		"block sequence entry": {
			input: "-\n  # h\n  {a: 1}\n",
			want:  "-\n  # h\n  {a: 1}\n",
		},
		"two pairs": {
			input: "v:\n  # h\n  {a: 1, b: 2}\n",
			want:  "v:\n  # h\n  {a: 1, b: 2}\n",
		},
		"two comment lines": {
			input: "v:\n  # h1\n  # h2\n  {a: 1}\n",
			want:  "v:\n  # h1\n  # h2\n  {a: 1}\n",
		},
		"flow mapping entry after another": {
			input: "v: [{a: 1},\n  # h\n  {b: 2}]\n",
			want:  "v: [{a: 1},\n  # h\n  {b: 2}]\n",
		},
		"explicit key": {
			input: "v:\n  # h\n  {? a : 1}\n",
			want:  "v:\n  # h\n  {? a : 1}\n",
		},
		"flow mapping value of the first pair": {
			input: "v:\n  # h\n  {a: {b: 1}}\n",
			want:  "v:\n  # h\n  {a: {b: 1}}\n",
		},
		"flow sequence value of the first pair": {
			input: "v:\n  # h\n  {a: [1]}\n",
			want:  "v:\n  # h\n  {a: [1]}\n",
		},
		"comment line after the mapping": {
			input: "v:\n  # h\n  {a: 1}\n  # f\n",
			want:  "v:\n  # h\n  {a: 1}\n  # f\n",
		},
		"double-quoted key": {
			input: "v:\n  # h\n  {\"a\": 1}\n",
			want:  "v:\n  # h\n  {\"a\": 1}\n",
		},
		"key without a value": {
			input: "v:\n  # h\n  {a}\n",
			want:  "v:\n  # h\n  {a: null}\n",
		},
		"alias of the mapping": {
			input: "x: &x\n  # h\n  {a: 1}\nv: *x\n",
			want:  "x: &x\n  # h\n  {a: 1}\nv:\n  # h\n  {a: 1}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var r rawText

			require.NoError(t, yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), &r))
			assert.Equal(t, tc.want, r.text)

			yamltest.FirstDocument(t, r.text)
		})
	}
}

func TestDocument_Decode_TextOfCommentAfterFlowCollectionStart(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the comment after the opening bracket of
	// a flow collection right after that bracket, and the comment lines
	// that a flow collection keeps in its own comment group before that
	// bracket. A Source reads that text without an error.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"sequence in a sequence": {
			input: "v: [[ # c\n  1]]\n",
			want:  "v: [[ # c\n  1]]\n",
		},
		"empty sequence in a sequence": {
			input: "v: [[ # c\n  ]]\n",
			want:  "v: [[ # c\n  ]]\n",
		},
		"sequence in a mapping": {
			input: "v: {k: [ # c\n  1]}\n",
			want:  "v: {k: [ # c\n  1]}\n",
		},
		"sequence before another entry": {
			input: "v: [[ # c\n  1], 2]\n",
			want:  "v: [[ # c\n  1], 2]\n",
		},
		"sequence in a block sequence entry": {
			input: "v:\n  - [[ # c\n    1]]\n",
			want:  "v:\n  - [[ # c\n    1]]\n",
		},
		"sequence under a block mapping": {
			input: "v: [ # c\n  1]\n",
			want:  "v: [ # c\n  1]\n",
		},
		"sequence under a block sequence": {
			input: "- [ # c\n  1]\n",
			want:  "- [ # c\n  1]\n",
		},
		"comment after the closing bracket": {
			input: "v: [[1] # c\n  ]\n",
			want:  "v: [[1] # c\n  ]\n",
		},
		"comment after the closing bracket in a mapping": {
			input: "v: {k: [1] # c\n  }\n",
			want:  "v: {k: [1] # c\n  }\n",
		},
		"comments after both outer brackets": {
			input: "v: [[ # c\n  1]] # e\n",
			want:  "v: [[ # c\n  1]] # e\n",
		},
		"comment line above a sequence": {
			input: "v:\n  # h\n  [1]\n",
			want:  "v:\n  # h\n  [1]\n",
		},
		"comment line above a sequence before another key": {
			input: "k:\n  # h\n  [1]\nw: 2\n",
			want:  "k:\n  # h\n  [1]\nw: 2\n",
		},
		"comment line above an anchored sequence": {
			input: "v: &a\n  # h\n  [1]\n",
			want:  "v: &a\n  # h\n  [1]\n",
		},
		"comment line above a tagged sequence": {
			input: "v: !!seq\n  # h\n  [1]\n",
			want:  "v: !!seq\n  # h\n  [1]\n",
		},
		"comment line above a sequence in a sequence": {
			input: "v: [\n  # h\n  [1]]\n",
			want:  "v: [\n  # h\n  [1]]\n",
		},
		"comment line above a sequence in a mapping": {
			input: "v: {k:\n  # h\n  [1]}\n",
			want:  "v: {k:\n  # h\n  [1]}\n",
		},
		"comment line above an empty mapping": {
			input: "v:\n  # h\n  {}\n",
			want:  "v:\n  # h\n  {}\n",
		},
		"comment line above an empty mapping in a sequence": {
			input: "v: [\n  # h\n  {}]\n",
			want:  "v: [\n  # h\n  {}]\n",
		},
		"comment line above an empty mapping in a mapping": {
			input: "v: {k:\n  # h\n  {}}\n",
			want:  "v: {k:\n  # h\n  {}}\n",
		},
		"comment after the closing brace": {
			input: "v: [{a: 1} # c\n  ]\n",
			want:  "v: [{a: 1} # c\n  ]\n",
		},
		"comment after the closing brace in a mapping": {
			input: "v: {k: {a: 1} # c\n  }\n",
			want:  "v: {k: {a: 1} # c\n  }\n",
		},
		"comments after both inner brackets": {
			input: "v: [[ # c\n  1] # d\n  ]\n",
			want:  "v: [[ # c\n  1] # d\n  ]\n",
		},
		"comments after the bracket and an entry": {
			input: "v: [ # c\n  1, # e\n  2]\n",
			want:  "v: [ # c\n  1, # e\n  2]\n",
		},
		"comment line above a root sequence": {
			input: "# h\n[1]\n",
			want:  "# h\n[1]\n",
		},
		"comment line above a sequence after another entry": {
			input: "v: [a,\n  # h\n  [1]]\n",
			want:  "v: [a,\n  # h\n  [1]]\n",
		},
		"comment line above a sequence after an anchor": {
			input: "v: [&a\n  # h\n  [1]]\n",
			want:  "v: [&a\n  # h\n  [1]]\n",
		},
		"sequence as an explicit key": {
			input: "? [ # c\n  1]\n: 1\n",
			want:  "? [ # c\n  1]\n: 1\n",
		},
		"anchored sequence as an explicit key": {
			input: "? &x [ # c\n  1]\n: 1\n",
			want:  "? &x [ # c\n  1]\n: 1\n",
		},
		"sequence as a key of a flow mapping": {
			input: "v: {[ # c\n  1]: 2}\n",
			want:  "v: {[ # c\n  1]: 2}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var r rawText

			require.NoError(t, yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), &r))
			assert.Equal(t, tc.want, r.text)

			yamltest.FirstDocument(t, r.text)
		})
	}
}

func TestDocument_Decode_TextOfCommentLineInFlowSequence(t *testing.T) {
	t.Parallel()

	// A type that reads text gets each comment line before a "," or the
	// "]" of a flow sequence in its place. A Source reads that text without
	// an error, and it decodes to the value of the input.
	tcs := map[string]struct {
		input string
		// The text of a Source that the input reads as a reference.
		ref  string
		want string
	}{
		"before a comma": {
			input: "v:\n  a: [1\n    # c\n    , 2]\n",
			want:  "a: [1\n  # c\n  , 2]\n",
		},
		"before the closing bracket": {
			input: "v:\n  a: [1\n    # c\n    ]\n",
			want:  "a: [1\n  # c\n  ]\n",
		},
		"after a trailing comma": {
			input: "v:\n  a: [1,\n    # c\n    ]\n",
			want:  "a: [1\n  # c\n  ]\n",
		},
		"before a trailing comma": {
			input: "v:\n  a: [1\n    # c\n    ,]\n",
			want:  "a: [1\n  # c\n  ]\n",
		},
		"before a trailing comma on a line of its own": {
			input: "v:\n  a: [1\n    # c\n    ,\n    ]\n",
			want:  "a: [1\n  # c\n  \n  ]\n",
		},
		"empty sequence": {
			input: "v:\n  a: [\n    # c\n    ]\n",
			want:  "a: [\n  # c\n  ]\n",
		},
		"two comment lines": {
			input: "v:\n  a: [1\n    # c1\n\n    # c2\n    , 2]\n",
			want:  "a: [1\n  # c1\n\n  # c2\n  , 2]\n",
		},
		"comment line left of the entries": {
			input: "v:\n  a: [1\n# c\n    , 2]\n",
			want:  "a: [1\n# c\n  , 2]\n",
		},
		"another comment": {
			input: "v:\n  # h\n  a: [1\n    # c\n    , 2]\n",
			want:  "# h\na: [1\n  # c\n  , 2]\n",
		},
		"line comment after the sequence": {
			input: "v:\n  a: [1\n    # c\n    , 2] # lc\n",
			want:  "a: [1\n  # c\n  , 2] # lc\n",
		},
		"line comment before a comment line": {
			input: "v:\n  a: [1 # t\n    # c\n    , 2]\n",
			want:  "a: [1 # t\n  # c\n  , 2]\n",
		},
		"line comment before a comment line and the closing bracket": {
			input: "v:\n  a: [1 # t\n    # c\n    ]\n",
			want:  "a: [1 # t\n  # c\n  ]\n",
		},
		"nested flow sequence": {
			input: "v:\n  a: [[1\n    # c\n    ], 2]\n",
			want:  "a: [[1\n  # c\n  ], 2]\n",
		},
		"flow mapping entry": {
			input: "v:\n  a: [{k: 1}\n    # c\n    , 2]\n",
			want:  "a: [{k: 1}\n  # c\n  , 2]\n",
		},
		"single pair entry": {
			input: "v:\n  a: [j: 1\n    # c\n    , 2]\n",
			want:  "a: [j: 1\n  # c\n  , 2]\n",
		},
		"flow sequence in a flow mapping": {
			input: "v:\n  a: {b: [1\n    # c\n    ]}\n",
			want:  "a: {b: [1\n  # c\n  ]}\n",
		},
		"flow sequence value": {
			input: "v: [1\n  # c\n  , 2]\n",
			want:  "[1\n  # c\n  , 2]\n",
		},
		"block sequence entry": {
			input: "v:\n  - [1\n    # c\n    , 2]\n",
			want:  "- [1\n  # c\n  , 2]\n",
		},
		"tagged sequence": {
			input: "v:\n  a: !!seq [1\n    # c\n    ]\n",
			want:  "a: !!seq [1\n  # c\n  ]\n",
		},
		"explicit key without a colon before the closing bracket": {
			input: "v:\n  a: [? b\n    # c\n    ]\n",
			want:  "a: [? b:\n  # c\n  ]\n",
		},
		"explicit key without a colon before a comma": {
			input: "v:\n  a: [? b\n    # c\n    , 2]\n",
			want:  "a: [? b:\n  # c\n  , 2]\n",
		},
		"explicit key without a colon and another comment": {
			input: "v:\n  # h\n  a: [? b\n    # c\n    ]\n",
			want:  "# h\na: [? b: null\n  # c\n  ]\n",
		},
		"explicit keys without a colon": {
			input: "v:\n  a: [? b\n    # c\n    , ? d\n    # e\n    ]\n",
			want:  "a: [? b:\n  # c\n  , ? d:\n  # e\n  ]\n",
		},
		"explicit key without a colon after an entry": {
			input: "v:\n  a: [x, ? b\n    # c\n    ]\n",
			want:  "a: [x, ? b:\n  # c\n  ]\n",
		},
		"explicit key with an anchor without a colon": {
			input: "v:\n  a: [? &y b\n    # c\n    ]\n",
			want:  "a: [? &y b:\n  # c\n  ]\n",
		},
		"explicit key without a colon before an empty line": {
			input: "v:\n  a: [? b\n\n    # c\n    ]\n",
			want:  "a: [? b:\n\n  # c\n  ]\n",
		},
		"explicit key with a line comment without a colon": {
			input: "v:\n  a: [? b # lc\n    # c\n    ]\n",
			want:  "a: [? b : null # lc\n  # c\n  ]\n",
		},
		"explicit key of a tag alone without a colon": {
			input: "v:\n  a: [? !!str\n    # c\n    ]\n",
			want:  "a: [? !!str \"\" :\n  # c\n  ]\n",
		},
		"explicit key of a tag with a line comment without a colon": {
			input: "v:\n  a: [? !!str # lc\n    # c\n    ]\n",
			want:  "a: [? !!str \"\" : null # lc\n  # c\n  ]\n",
		},
		"explicit key of an alias without a colon": {
			input: "y: &y b\nv:\n  a: [? *y\n    # c\n    ]\n",
			want:  "a: [? b :\n  # c\n  ]\n",
		},
		"trailing comma before blanks": {
			input: "v: [1, \n# c\n  ]\n",
			want:  "[1\n# c\n  ]\n",
		},
		"trailing comma before blanks and an indented comment line": {
			input: "v: [1, \n  # c\n  ]\n",
			want:  "[1\n  # c\n  ]\n",
		},
		"empty explicit key before blanks": {
			input: "v: [? \n# c\n  ]\n",
			want:  "[? null\n    :\n# c\n  ]\n",
		},
		"empty explicit key before blanks and an indented comment line": {
			input: "v: [? \n  # c\n  ]\n",
			want:  "[? null\n    :\n  # c\n  ]\n",
		},
		"empty explicit key before blanks and a comma": {
			input: "v: [? \n# c\n  , 2]\n",
			want:  "[? null\n    :\n# c\n  , 2]\n",
		},
		"anchored empty explicit key before blanks": {
			input: "v: [? &a \n# c\n  ]\n",
			want:  "[? &a null\n    :\n# c\n  ]\n",
		},
		"anchored empty explicit key before blanks and an indented comment line": {
			input: "v: [? &a \n  # c\n  ]\n",
			want:  "[? &a null\n    :\n  # c\n  ]\n",
		},
		"alias entry before blanks": {
			input: "x: &x a\nv: [*x \n# c\n  ]\n",
			want:  "[a\n# c\n  ]\n",
		},
		"alias entry before blanks and an indented comment line": {
			input: "x: &x a\nv: [*x \n  # c\n  ]\n",
			want:  "[a\n  # c\n  ]\n",
		},
		"alias key before blanks": {
			input: "x: &x a\nv: [? *x \n# c\n  ]\n",
			want:  "[? a :\n# c\n  ]\n",
		},
		"alias key before blanks and an indented comment line": {
			input: "x: &x a\nv: [? *x \n  # c\n  ]\n",
			want:  "[? a :\n  # c\n  ]\n",
		},
		"empty explicit key before blanks and another comment": {
			input: "v:\n  # h\n  a: [? \n# c\n    ]\n",
			want:  "# h\na: [? null\n    : null\n# c\n  ]\n",
		},
		"trailing comma before blanks and another comment": {
			input: "v:\n  # h\n  a: [1, \n# c\n    ]\n",
			want:  "# h\na: [1\n# c\n  ]\n",
		},
		"alias of the sequence": {
			input: "x: &x [1\n    # c\n    , 2]\nv: *x\n",
			want:  "[1\n    # c\n    , 2]",
		},
		"alias of a sequence in a reference": {
			input: "v:\n  # h\n  a: *x\n",
			ref:   "x: &x [1\n  # c\n  , 2]\n",
			want:  "# h\na: [1\n  # c\n  , 2]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opts []niceyaml.SourceOption

			if tc.ref != "" {
				opts = append(opts, niceyaml.WithReferences(niceyaml.NewSourceFromString(tc.ref)))
			}

			n := yamltest.FirstDocument(t, tc.input, opts...)

			var got map[string]rawText

			require.NoError(t, n.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got["v"].text)

			var (
				want   map[string]any
				reread any
			)

			require.NoError(t, n.DecodeInto(t.Context(), &want))
			require.NoError(t, yamltest.FirstDocument(t, got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfLineCommentAfterFlowSequenceEntry(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the line comment after the value of a
	// flow sequence entry where the document puts it. That holds when
	// comment lines stand above the value and when the value spans
	// lines. A Source reads that text without an error, and it decodes
	// to the value of the input.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"last entry": {
			input: "v:\n  a: [1, # lc\n    # c\n    2 # d\n    ]\n",
			want:  "a: [1, # lc\n  # c\n  2 # d\n  ]\n",
		},
		"only entry": {
			input: "v:\n  a: [\n    # c\n    2 # d\n    ]\n",
			want:  "a: [\n  # c\n  2 # d\n  ]\n",
		},
		"entry before a comma": {
			input: "v:\n  a: [1,\n    # c\n    2 # d\n    , 3]\n",
			want:  "a: [1,\n  # c\n  2 # d\n  , 3]\n",
		},
		"entry before a comma with a line comment": {
			input: "v:\n  a: [\n    # c\n    2 # d\n    , # e\n    3]\n",
			want:  "a: [\n  # c\n  2 # d\n  , # e\n  3]\n",
		},
		"entry before a comment line": {
			input: "v:\n  a: [\n    # c\n    2 # d\n\n    # f\n    ]\n",
			want:  "a: [\n  # c\n  2 # d\n\n  # f\n  ]\n",
		},
		"null entry": {
			input: "v:\n  a: [\n    # c\n    ~ # d\n    ]\n",
			want:  "a: [\n  # c\n  ~ # d\n  ]\n",
		},
		"quoted entry": {
			input: "v:\n  a: [\n    # c\n    \"s\" # d\n    ]\n",
			want:  "a: [\n  # c\n  \"s\" # d\n  ]\n",
		},
		"flow sequence entry": {
			input: "v:\n  a: [\n    # c\n    [1] # d\n    ]\n",
			want:  "a: [\n  # c\n  [1] # d\n  ]\n",
		},
		"flow mapping entry": {
			input: "v:\n  a: [\n    # c\n    {k: 1} # d\n    ]\n",
			want:  "a: [\n  # c\n  {k: 1} # d\n  ]\n",
		},
		"line comment after the sequence": {
			input: "v:\n  a: [\n    # c\n    2 # d\n    ] # e\n",
			want:  "a: [\n  # c\n  2 # d\n  ] # e\n",
		},
		"flow sequence in a flow mapping": {
			input: "v:\n  a: {k: [\n    # c\n    2 # d\n    ]}\n",
			want:  "a: {k: [\n  # c\n  2 # d\n  ]}\n",
		},
		"flow sequence value": {
			input: "v: [\n  # c\n  2 # d\n  ]\n",
			want:  "[\n  # c\n  2 # d\n  ]\n",
		},
		"before a trailing comma": {
			input: "v:\n  a: [\n    # c\n    2 # d\n    ,]\n",
			want:  "a: [\n  # c\n  2 # d\n  ]\n",
		},
		"before a trailing comma on a line of its own": {
			input: "v:\n  a: [\n    # c\n    2 # d\n    ,\n    ]\n",
			want:  "a: [\n  # c\n  2 # d\n  \n  ]\n",
		},
		"before a trailing comma without a comment line": {
			input: "v:\n  a: [1 # d\n    ,]\n",
			want:  "a: [1 # d\n  ]\n",
		},
		"second entry before a trailing comma without a comment line": {
			input: "v:\n  a: [1, 2 # d\n    ,]\n",
			want:  "a: [1, 2 # d\n  ]\n",
		},
		"multi-line entry": {
			input: "v:\n  a: [\n    b\n    c # d\n    ]\n",
			want:  "a: [\n  b\n  c # d\n  ]\n",
		},
		"multi-line quoted entry": {
			input: "v:\n  a: [\n    'b\n    c' # d\n    ]\n",
			want:  "a: [\n  'b\n  c' # d\n  ]\n",
		},
		"multi-line entry before a comma": {
			input: "v:\n  a: [\n    b\n    c # d\n    , e]\n",
			want:  "a: [\n  b\n  c # d\n  , e]\n",
		},
		"multi-line entry before a trailing comma": {
			input: "v:\n  a: [\n    b\n    c # d\n    ,]\n",
			want:  "a: [\n  b\n  c # d\n  ]\n",
		},
		"multi-line entry with a held comment": {
			input: "v:\n  a: [\n    b\n    c # d\n    , e # f\n    ]\n",
			want:  "a: [\n  b\n  c # d\n  , e # f\n  ]\n",
		},
		"multi-line entry before a comment line": {
			input: "v:\n  a: [\n    b\n    c # d\n    # f\n    ]\n",
			want:  "a: [\n  b\n  c # d\n  # f\n  ]\n",
		},
		"pair with a multi-line value": {
			input: "v:\n  a: [\n    x: b\n    c # d\n    ]\n",
			want:  "a: [\n  x: b\n  c # d\n  ]\n",
		},
		"pair with a multi-line quoted value": {
			input: "v:\n  a: [x: 'b\n    c' # d\n    ]\n",
			want:  "a: [x: 'b\n  c' # d\n  ]\n",
		},
		"pair with a multi-line value before a held comment": {
			input: "v:\n  a: [\n    x: b\n    c # d\n    , e # f\n    ]\n",
			want:  "a: [\n  x: b\n  c # d\n  , e # f\n  ]\n",
		},
		"pair with a multi-line value before a blank line": {
			input: "v:\n  a: [\n    x: b\n    c # d\n\n    ]\n",
			want:  "a: [\n  x: b\n  c # d\n\n  ]\n",
		},
		"multi-line explicit key": {
			input: "v:\n  a: [\n    ? b\n    c # d\n    ]\n",
			want:  "a: [\n  ? b\n  c: # d\n  ]\n",
		},
		"multi-line explicit key before a trailing comma": {
			input: "v:\n  a: [\n    ? b\n    c # d\n    ,]\n",
			want:  "a: [\n  ? b\n  c: # d\n  ]\n",
		},
		"multi-line explicit key under a comment line": {
			input: "v:\n  a: [\n    # h\n    ? b\n    c # d\n    ]\n",
			want:  "a: [\n  # h\n  ? b\n  c: null # d\n  ]\n",
		},
		"multi-line entry under aliases": {
			input: "x: &a [\n  b\n  c # d\n\n  ]\nv:\n  a: *a\n  b: *a\n",
			want:  "a: [\n  b\n  c # d\n\n  ]\nb: [\n  b\n  c # d\n\n  ]",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.FirstDocument(t, tc.input)

			var got map[string]rawText

			require.NoError(t, n.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got["v"].text)

			var (
				want   map[string]any
				reread any
			)

			require.NoError(t, n.DecodeInto(t.Context(), &want))
			require.NoError(t, yamltest.FirstDocument(t, got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfAliasToCommentedAnchor(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the comments of the anchor of an alias
	// where the anchor puts them, also when the node that it reads holds
	// no comment of its own. A Source reads that text without an error,
	// and it decodes to the value of the input.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"flow sequence": {
			input: "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  a: *x\n",
			want:  "a: [\n  # c\n  2 # d\n  ]",
		},
		"flow sequence under a node with a comment": {
			input: "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  # h\n  a: *x\n",
			want:  "# h\na: [\n  # c\n  2 # d\n  ]",
		},
		"flow sequence in a block sequence": {
			input: "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  - *x\n  - 1\n",
			want:  "- [\n  # c\n  2 # d\n  ]\n- 1\n",
		},
		"block mapping": {
			input: "x: &x\n  # c\n  k: 1 # d\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  # c\n  k: 1 # d\n  j: 2\nb: 1\n",
		},
		"block sequence": {
			input: "x: &x\n  - 1 # d\n  # c\n  - 2\nv:\n  a: *x\n",
			want:  "a:\n  - 1 # d\n  # c\n  - 2\n",
		},
		"literal with a header comment": {
			input: "x: &x | # c\n  text\nv:\n  a: *x\n",
			want:  "a: | # c\n  text\n",
		},
		"alias in a flow sequence": {
			input: "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  a: *x\n  b: [1, *x]\n",
			want:  "a: [\n  # c\n  2 # d\n  ]\nb: [1, [2]]\n",
		},
		"tag with a line comment": {
			input: "x: &x !!seq # c\n  - 1\nv:\n  a: *x\n  b: 1\n",
			want:  "a: !!seq # c\n  - 1\nb: 1\n",
		},
		"tag with a line comment under a node with a comment": {
			input: "x: &x !!seq # c\n  - 1\nv:\n  # h\n  a: *x\n  b: 1\n",
			want:  "# h\na: !!seq # c\n  - 1\nb: 1\n",
		},
		"tag with a line comment in a block sequence": {
			input: "x: &x !!seq # c\n  - 1\nv:\n  - *x\n  - 1\n",
			want:  "- !!seq # c\n  - 1\n- 1\n",
		},
		"tag with a line comment in an entry": {
			input: "x: &x\n  - !!seq # c\n    - 1\n  - 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  - !!seq # c\n    - 1\n  - 2\nb: 1\n",
		},
		"anchor and tag with a line comment": {
			input: "x: &x\n  k: &k !!seq # c\n    - 1\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: &k !!seq # c\n    - 1\n  j: 2\nb: 1\n",
		},
		"name of the anchor with a line comment": {
			input: "x: &x # c\n  k: 1 # d\nv:\n  a: *x\n  b: 1\n",
			want:  "a: # c\n  k: 1 # d\nb: 1\n",
		},
		"name of the anchor with a line comment in a block sequence": {
			input: "x: &x # c\n  - 1 # d\nv:\n  - *x\n  - 1\n",
			want:  "- # c\n  - 1 # d\n- 1\n",
		},
		"name of the anchor with a line comment under a node with a comment": {
			input: "x: &x # c\n  - 1\nv:\n  # h\n  a: *x\n  b: 1\n",
			want:  "# h\na: # c\n  - 1\nb: 1\n",
		},
		"name of the anchor with a line comment in a flow sequence": {
			input: "x: &x # c\n  - 1\nv:\n  # h\n  a: [*x]\n",
			want:  "# h\na: [ # c\n    [1]]\n",
		},
		"name of the anchor with a line comment before a flow entry": {
			input: "x: &x # c\n  [1]\nv:\n  # h\n  a: [*x, 2]\n",
			want:  "# h\na: [ # c\n    [1], 2]\n",
		},
		"name of the anchor with a line comment in a flow sequence without a comment": {
			input: "x: &x # c\n  - 1\nv:\n  a: [*x]\n",
			want:  "a: [ # c\n    [1]]\n",
		},
		"name of the anchor with a line comment on a flow line of its own": {
			input: "x: &x # c\n  - 1\nv:\n  a: [1,\n    *x]\n",
			want:  "a: [1,\n  # c\n  [1]]\n",
		},
		"name of the anchor with a line comment in a flow mapping": {
			input: "x: &x # c\n  - 1\nv:\n  # h\n  a: {k: *x}\n",
			want:  "# h\na: {k: # c\n       [1]}\n",
		},
		"name of the anchor with a line comment in a flow anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y [*x, 3]\nv:\n  # h\n  a: [*y]\n",
			want:  "# h\na: [[ # c\n       [1], 3]]\n",
		},
		"name of the anchor with a line comment in a flow mapping of an alias": {
			input: "x: &x # c\n  - 1\ny: &y {k: *x}\nv:\n    a: [0, *y]\n",
			want:  "a: [0, {k: # c\n          [1]}]\n",
		},
		"name of the anchor with a line comment in a block anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y\n  k: [*x]\nv:\n  a: *y\n",
			want:  "a:\n  k: [ # c\n      [1]]",
		},
		"name of the anchor with a line comment in an explicit key": {
			input: "x: &x # c\n  - 1\nv:\n  # h\n  ? *x\n  : 1\n",
			want:  "# h\n? # c\n  [1]\n: 1\n",
		},
		"name of the anchor with a line comment in an explicit key on a line of its own": {
			input: "x: &x # c\n  - 1\nv:\n  ?\n    *x\n  : 1\n",
			want:  "?\n  # c\n  [1]\n: 1\n",
		},
		"name of the anchor with a line comment in an explicit key without a colon": {
			input: "x: &x # c\n  - 1\nv:\n  ? *x\n",
			want:  "? # c\n  [1]\n:",
		},
		"name of the anchor with a line comment in an explicit flow key": {
			input: "x: &x # c\n  - 1\nv:\n  a: {? *x : 1}\n",
			want:  "a: {? # c\n      [1]: 1}\n",
		},
		"name of the anchor with a line comment in an implicit key": {
			input: "x: &x # c\n  - 1\nv:\n  # h\n  *x : 1\n",
			want:  "# h\n[1]: 1\n",
		},
		"name of the anchor with a line comment in a flow sequence key": {
			input: "x: &x # c\n  - 1\nv:\n  [*x]: 1\n",
			want:  "[[1]]: 1\n",
		},
		"name of the anchor with a line comment in an implicit key of an alias": {
			input: "x: &x # c\n  - 1\ny: &y {[*x]: 1}\nv:\n  a: [*y]\n",
			want:  "a: [{[[1]]: 1}]\n",
		},
		"name of the anchor with a line comment after an entry in a flow anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y [0, *x]\nv:\n  a: [*y]\n",
			want:  "a: [[0, # c\n          [1]]]\n",
		},
		"name of the anchor with a line comment after a comment in a flow sequence": {
			input: "x: &x # c\n  - 1\nv:\n  a: [0, # e\n    *x]\n",
			want:  "a: [0, # e\n  # c\n  [1]]\n",
		},
		"name of the anchor with a line comment after a comment in a flow mapping": {
			input: "x: &x # c\n  - 1\nv:\n  a: {k: # e\n    *x}\n",
			want:  "a: {k: # e\n  # c\n  [1]}\n",
		},
		"name of the anchor with a line comment after a comment line in a flow sequence": {
			input: "x: &x # c\n  - 1\nv:\n  a: [\n    # e\n    *x, 2]\n",
			want:  "a: [\n  # e\n  # c\n  [1], 2]\n",
		},
		"name of the anchor with a line comment in an explicit key of a flow anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y {? *x : 1}\nv:\n  a: [*y]\n",
			want:  "a: [{? # c\n         [1]: 1}]\n",
		},
		"name of the anchor with a line comment in an explicit key of a block anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y\n  ? *x\n  : 1\nv:\n  a: [*y]\n",
			want:  "a: [{? # c\n    [1]: 1}]\n",
		},
		"name of the anchor with a line comment in a flow sequence in an explicit key of an anchor of an alias": {
			input: "x: &x # c\n  - 1\ny: &y\n  ? [*x]\n  : 1\nv:\n  a: [*y]\n",
			want:  "a: [{? [ # c\n     [1]]: 1}]\n",
		},
		"name of the anchor with a line comment in an explicit key of an anchor of an explicit key": {
			input: "x: &x # c\n  - 1\ny: &y\n  ? *x\n  : 1\nv:\n  ? *y\n  : 2\n",
			want:  "? {? # c\n    [1]: 1}\n: 2\n",
		},
		"alias to a flow mapping with a line comment": {
			input: "y: &y {a: 1}\nx: &x\n  k: *y # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: {a: 1} # c\n  j: 2\nb: 1\n",
		},
		"merge of an alias with a line comment": {
			input: "y: &y {a: 1}\nx: &x\n  <<: *y # c\n  k: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  <<: {a: 1} # c\n  k: 2\nb: 1\n",
		},
		"alias to a flow sequence with a line comment in an entry": {
			input: "y: &y [1]\nx: &x\n  - *y # c\n  - 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  - [1] # c\n  - 2\nb: 1\n",
		},
		"alias to a scalar with a line comment": {
			input: "y: &y 1\nx: &x\n  k: *y # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: 1 # c\n  j: 2\nb: 1\n",
		},
		"alias to a block mapping with a line comment": {
			input: "y: &y\n  a: 1\nx: &x\n  k: *y # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k:\n    a: 1\n # c\n  j: 2\nb: 1\n",
		},
		"alias to a literal with a line comment": {
			input: "y: &y |\n  text\nx: &x\n  k: *y # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: |\n    text\n # c\n  j: 2\nb: 1\n",
		},
		"alias inside its anchor with a line comment": {
			input: "x: &x\n  k: *x # c\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: null # c\n  j: 2\nb: 1\n",
		},
		"line comment of the alias that the node holds": {
			input: "x: &x [\n  # c\n  2 # d\n  ]\nv:\n  a: *x # e\n  b: 1\n",
			want:  "a: [\n  # c\n  2 # d\n  ] # e\nb: 1\n",
		},
		"line comment of an alias to a block mapping that the node holds": {
			input: "x: &x\n  k: 1\nv:\n  a: *x # e\n  b: 1\n",
			want:  "a:\n  k: 1\n# e\nb: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.FirstDocument(t, tc.input)

			var got map[string]rawText

			require.NoError(t, n.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got["v"].text)

			var (
				want   map[string]any
				reread any
			)

			require.NoError(t, n.DecodeInto(t.Context(), &want))
			require.NoError(t, yamltest.FirstDocument(t, got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfTagLineComment(t *testing.T) {
	t.Parallel()

	// A type that reads text gets the line comment of a tag when the node
	// that it reads holds a comment. The comment ends the line of the tag,
	// so a block collection under the tag starts on a line of its own.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"block sequence under a tag": {
			input: "v:\n  # h\n  a: !!seq # c\n    - 1\n  b: 1\n",
			want:  "# h\na: !!seq # c\n  - 1\nb: 1\n",
		},
		"block mapping under a tag in a block sequence": {
			input: "v:\n  # h\n  - !!map # c\n    k: 1\n  - 1\n",
			want:  "# h\n- !!map # c\n  k: 1\n- 1\n",
		},
		"block sequence under an anchor and a tag": {
			input: "v:\n  # h\n  a: &k !!seq # c\n    - 1\n  b: 1\n",
			want:  "# h\na: &k !!seq # c\n  - 1\nb: 1\n",
		},
		"scalar on the line below a tag": {
			input: "v:\n  # h\n  a: !!str # c\n    text\n  b: 1\n",
			want:  "# h\na: !!str # c\n  text\nb: 1\n",
		},
		"anchor and tag on the line of an explicit key": {
			input: "v:\n  # h\n  ? &a !!seq # c\n    [1]\n  : 1\n",
			want:  "# h\n? # c\n  &a !!seq [1]\n: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.FirstDocument(t, tc.input)

			var got map[string]rawText

			require.NoError(t, n.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got["v"].text)

			var (
				want   map[string]any
				reread any
			)

			require.NoError(t, n.DecodeInto(t.Context(), &want))
			require.NoError(t, yamltest.FirstDocument(t, got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestDocument_Decode_TextOfTagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// A type that reads text gets a tag before an anchor in the order and
	// with the blanks of the input, also when the two stand before a block
	// collection.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"block sequence": {
			input: "x: 0\nv:\n  k: !!seq &k\n    - 1\n  j: 2\n",
			want:  "k: !!seq &k\n  - 1\nj: 2\n",
		},
		"block mapping": {
			input: "x: 0\nv:\n  k: !!map &k\n    a: 1\n  j: 2\n",
			want:  "k: !!map &k\n  a: 1\nj: 2\n",
		},
		"block sequence in a block sequence": {
			input: "x: 0\nv:\n  - !!seq &k\n    - 1\n  - 2\n",
			want:  "- !!seq &k\n  - 1\n- 2\n",
		},
		"blanks between the tag and the anchor": {
			input: "x: 0\nv:\n  k: !!seq   &k\n    - 1\n  j: 2\n",
			want:  "k: !!seq   &k\n  - 1\nj: 2\n",
		},
		"scalar": {
			input: "x: 0\nv:\n  k: !!str &k text\n  j: 2\n",
			want:  "k: !!str &k text\nj: 2\n",
		},
		"flow sequence": {
			input: "x: 0\nv:\n  k: !!seq &k [1]\n  j: 2\n",
			want:  "k: !!seq &k [1]\nj: 2\n",
		},
		"flow sequence in a flow mapping": {
			input: "x: 0\nv: {k: !!seq &k [1], j: 2}\n",
			want:  "{k: !!seq &k [1], j: 2}\n",
		},
		"block mapping in a block sequence": {
			input: "x: 0\nv:\n  - !!map &k\n    a: 1\n",
			want:  "- !!map &k\n  a: 1\n",
		},
		"no node": {
			input: "x: 0\nv:\n  k: !!seq &k\n  j: 2\n",
			want:  "k: !!seq &k\nj: 2\n",
		},
		"explicit key": {
			input: "x: 0\nv:\n  ? !!seq &a\n    [1]\n  : 1\n",
			want:  "? !!seq &a\n  [1]\n: 1\n",
		},
		"explicit key with a line comment": {
			input: "v:\n  # h\n  ? !!seq &a # c\n    [1]\n  : 1\n",
			want:  "# h\n? !!seq &a # c\n  [1]\n: 1\n",
		},
		"line comment between the tag and the anchor": {
			input: "x: 0\nv:\n  k: !!seq # c\n    &k\n    - 1\n  j: 2\n",
			want:  "k: !!seq # c\n  &k\n  - 1\nj: 2\n",
		},
		"line comment between the tag and the anchor under a node with a comment": {
			input: "v:\n  # h\n  k: !!seq # c\n    &k\n    - 1\n  j: 2\n",
			want:  "# h\nk: !!seq # c\n  &k\n  - 1\nj: 2\n",
		},
		"block sequence under a node with a comment": {
			input: "v:\n  # h\n  k: !!seq &k # c\n    - 1\n  j: 2\n",
			want:  "# h\nk: !!seq &k # c\n  - 1\nj: 2\n",
		},
		"block mapping under a node with a comment": {
			input: "v:\n  # h\n  k: !!map &k # c\n    a: 1\n  j: 2\n",
			want:  "# h\nk: !!map &k # c\n  a: 1\nj: 2\n",
		},
		"alias to a mapping that holds the anchor": {
			input: "x: &x\n  k: !!seq &k\n    - 1\n  j: 2\nv:\n  a: *x\n  b: 1\n",
			want:  "a:\n  k: !!seq &k\n    - 1\n  j: 2\nb: 1\n",
		},
		"alias under a node with a comment": {
			input: "x: &x\n  k: !!seq &k # c\n    - 1\n  j: 2\nv:\n  # h\n  a: *x\n  b: 1\n",
			want:  "# h\na:\n  k: !!seq &k # c\n    - 1\n  j: 2\nb: 1\n",
		},
		"alias in a flow sequence": {
			input: "x: &x\n  k: !!seq &k\n    - 1\nv: [*x]\n",
			want:  "[{k: !!seq &k [1]}]\n",
		},
		"alias in a flow mapping": {
			input: "x: &x\n  k: !!seq &k\n    - 1\nv: {a: *x}\n",
			want:  "{a: {k: !!seq &k [1]}}\n",
		},
		"alias in a flow sequence to an anchor before its tag": {
			input: "x: &x\n  k: &k !!seq\n    - 1\nv: [*x]\n",
			want:  "[{k: &k !!seq [1]}]\n",
		},
		"alias in a flow sequence to a mapping with a tagged sequence key": {
			input: "x: &x\n  ? !!seq &a\n    [1]\n  : 1\nv: [*x]\n",
			want:  "[{&a !!seq [1]: 1}]\n",
		},
		"alias in a flow sequence to a mapping with a tagged mapping key": {
			input: "x: &x\n  ? !!map &a\n    {b: 1}\n  : 1\nv: [*x]\n",
			want:  "[{&a !!map {b: 1}: 1}]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.FirstDocument(t, tc.input)

			var got map[string]rawText

			require.NoError(t, n.DecodeInto(t.Context(), &got))
			assert.Equal(t, tc.want, got["v"].text)

			var (
				want   map[string]any
				reread any
			)

			require.NoError(t, n.DecodeInto(t.Context(), &want))
			require.NoError(t, yamltest.FirstDocument(t, got["v"].text).DecodeInto(t.Context(), &reread))
			assert.Equal(t, want["v"], reread)
		})
	}
}

func TestNode_YAMLComments_HeadCommentBeforeFlowMappingAfterDecode(t *testing.T) {
	t.Parallel()

	// The decode writes the comment lines above a flow mapping before its
	// opening brace without a change to the parsed node. So the comments
	// of the node and a second decode of it stay the same.
	tcs := map[string]struct {
		input string
		want  yaml.CommentMap
	}{
		"block mapping value": {
			input: "v:\n  # h\n  {a: 1}\n",
			want:  yaml.CommentMap{"$.v.a": {yaml.HeadComment(" h")}},
		},
		"flow sequence entry": {
			input: "v: [\n  # h\n  {a: 1}]\n",
			want:  yaml.CommentMap{"$.v[0].a": {yaml.HeadComment(" h")}},
		},
		"root": {
			input: "# h\n{a: 1}\n",
			want:  yaml.CommentMap{"$.a": {yaml.HeadComment(" h")}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.FirstDocument(t, tc.input)

			var first rawText

			require.NoError(t, n.DecodeInto(t.Context(), &first))

			got, err := n.YAMLComments(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			var second rawText

			require.NoError(t, n.DecodeInto(t.Context(), &second))
			assert.Equal(t, first.text, second.text)
		})
	}
}

func TestDocument_Decode_UnmarshalerError(t *testing.T) {
	t.Parallel()

	// A server whose tier names no tier.
	const midTier = "name: api\ntier: mid\n"

	// A list of one span whose to lies below its from.
	oneSpan := stringtest.LinesLF(
		"spans:",
		"  - from: 9",
		"    to: 3",
	)

	t.Run("binds at the value that reported it", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			input  string
			want   string
			// The path of the node that decodes, for a case that decodes
			// below the root.
			scope  paths.Path
			source []niceyaml.SourceOption
		}{
			"duration field": {
				input:  "name: api\ntimeout: soon\n",
				decode: decodeAs[tierServer](),
				want:   `2:10: $.timeout: time: invalid duration "soon"`,
			},
			"text unmarshaler in a sequence of structs": {
				input: stringtest.LinesLF(
					"- name: a",
					"  tier: low",
					"- name: b",
					"  tier: mid",
				),
				decode: decodeAs[[]tierServer](),
				want:   `4:9: $[1].tier: unknown tier "mid"`,
			},
			"pointer element": {
				input: "tiers: [low, mid]\n",
				decode: decodeAs[struct {
					Tiers []*tier `yaml:"tiers"`
				}](),
				want: `1:14: $.tiers[1]: unknown tier "mid"`,
			},
			"map key": {
				input: stringtest.LinesLF(
					"hosts:",
					"  10.0.0.1: a",
					"  nope: b",
				),
				decode: decodeAs[struct {
					Hosts map[netip.Addr]string `yaml:"hosts"`
				}](),
				want: `3:3: $.hosts.nope~: ParseAddr("nope"): unable to parse IP`,
			},
			"map value": {
				input:  "a: low\nb: mid\n",
				decode: decodeAs[map[string]tier](),
				want:   `2:4: $.b: unknown tier "mid"`,
			},
			// The path through a merge key resolves to the entry of the
			// mapping the key brings in.
			"map value a merge key brings in": {
				input: stringtest.LinesLF(
					"base: &base",
					"  timeout: soon",
					"servers:",
					"  api:",
					"    <<: *base",
				),
				decode: decodeAs[struct {
					Servers map[string]tierServer `yaml:"servers"`
				}](),
				want: `2:12: $.servers.api.timeout: time: invalid duration "soon"`,
			},
			"map entry a merge key brings in": {
				input: stringtest.LinesLF(
					"base: &base",
					"  b: mid",
					"tiers:",
					"  a: low",
					"  <<: *base",
				),
				decode: decodeAs[struct {
					Tiers map[string]tier `yaml:"tiers"`
				}](),
				want: `2:6: $.tiers.b: unknown tier "mid"`,
			},
			// The path of a value an alias holds points at the alias.
			"alias": {
				input: stringtest.LinesLF("label: &label mid", "tiers: [low, *label]"),
				decode: decodeAs[struct {
					Label string `yaml:"label"`
					Tiers []tier `yaml:"tiers"`
				}](),
				want: `2:14: $.tiers[1]: unknown tier "mid"`,
			},
			"inline struct": {
				input: stringtest.LinesLF(
					"id: 1",
					"name: api",
					"tier: mid",
				),
				decode: decodeAs[struct {
					Server tierServer `yaml:",inline"`
					ID     int        `yaml:"id"`
				}](),
				want: `3:7: $.tier: unknown tier "mid"`,
			},
			// The decoder reads no field of a struct from a mapping that
			// holds a key it does not read as a string, so the tier under s
			// reported nothing.
			"field of a mapping with a key of another kind": {
				input: "s: {1: a, tier: mid}\nt: mid\n",
				decode: decodeAs[struct {
					S tierServer `yaml:"s"`
					T tier       `yaml:"t"`
				}](),
				want: `2:4: $.t: unknown tier "mid"`,
			},
			// The decoder gathers nothing from a merge source that holds a
			// key it does not read as a string.
			"field a dropped merge source holds": {
				input: stringtest.LinesLF(
					"base: &base {1: a, tier: mid}",
					"s: {<<: *base, name: api}",
					"t: mid",
				),
				decode: decodeAs[struct {
					Base any        `yaml:"base"`
					S    tierServer `yaml:"s"`
					T    tier       `yaml:"t"`
				}](),
				want: `3:4: $.t: unknown tier "mid"`,
			},
			// A struct whose inline field reads the anchor of a merge key
			// reads none of the entries the merge key brings in. That field
			// takes the value the decoder holds for the anchor, so base
			// decodes into its type.
			"field a merge brings in to a struct that ignores merges": {
				input: stringtest.LinesLF(
					"base: &base {tier: mid}",
					"s: {<<: *base, name: api}",
					"t: mid",
				),
				decode: decodeAs[struct {
					Base *StrictBase   `yaml:"base"`
					S    aliasedServer `yaml:"s"`
					T    tier          `yaml:"t"`
				}](),
				want: `3:4: $.t: unknown tier "mid"`,
			},
			"inline map": {
				input: "id: low\nextra: mid\n",
				decode: decodeAs[struct {
					Tiers map[string]tier `yaml:",inline"`
					ID    string          `yaml:"id"`
				}](),
				want: `2:8: $.extra: unknown tier "mid"`,
			},
			"value that decodes through a second type": {
				input: stringtest.LinesLF(
					"name: prod",
					"servers:",
					"  - name: a",
					"    tier: low",
					"  - name: b",
					"    tier: mid",
				),
				decode: decodeAs[mirrored](),
				want:   `6:11: $.servers[1].tier: unknown tier "mid"`,
			},
			"field that decodes through a second type": {
				input: stringtest.LinesLF(
					"prod:",
					"  servers:",
					"    - timeout: soon",
				),
				decode: decodeAs[struct {
					Prod mirrored `yaml:"prod"`
				}](),
				want: `3:16: $.prod.servers[0].timeout: time: invalid duration "soon"`,
			},
			// No field below the value reports the message with the text
			// the value put in front, so the error points at the value.
			"value that adds text to the error of a field": {
				input: stringtest.LinesLF(
					"main:",
					"  name: api",
					"  tier: mid",
				),
				decode: decodeAs[struct {
					Main prefixing `yaml:"main"`
				}](),
				want: `1:1: $.main: server: unknown tier "mid"`,
			},
			"value whose fields mirror nothing": {
				input: stringtest.LinesLF(
					"name: api",
					"value:",
					"  a: 1",
					"  b: bad",
				),
				decode: decodeAs[struct {
					Name  string      `yaml:"name"`
					Value opaqueValue `yaml:"value"`
				}](),
				want: `2:1: $.value: unmarshaler rejected the value`,
			},
			"json unmarshaler under its option": {
				input: stringtest.LinesLF(
					"name: api",
					"value:",
					"  v: 1",
				),
				decode: decodeAs[struct {
					Name  string      `yaml:"name"`
					Value jsonDecoded `yaml:"value"`
				}](niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true))),
				want: `2:1: $.value: unmarshaler rejected the value`,
			},
			"type an option decodes": {
				input: "name: api\nvalue: bad\n",
				decode: decodeAs[struct {
					Name  string        `yaml:"name"`
					Value optionDecoded `yaml:"value"`
				}](niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
					func(context.Context, *optionDecoded, func(any) error) error { return errUnmarshal },
				))),
				want: `2:8: $.value: unmarshaler rejected the value`,
			},
			// The decoder reads the value field by field, so the field
			// reported the error.
			"json unmarshaler without its option": {
				input: stringtest.LinesLF(
					"name: api",
					"value:",
					"  tier: mid",
				),
				decode: decodeAs[struct {
					Name  string      `yaml:"name"`
					Value jsonFielded `yaml:"value"`
				}](),
				want: `3:9: $.value.tier: unknown tier "mid"`,
			},
			// The scalar the decode reads is the value, so the error
			// points at the node itself, which the path names from the
			// root of the document.
			"scalar the decode reads": {
				input:  midTier,
				scope:  paths.Current().Child("tier"),
				decode: decodeAs[tier](),
				want:   `2:7: $.tier: unknown tier "mid"`,
			},
			"value below a scoped node": {
				input: stringtest.LinesLF(
					"servers:",
					"  - name: a",
					"    tier: mid",
				),
				scope:  paths.Current().Child("servers").Index(0),
				decode: decodeAs[tierServer](),
				want:   `3:11: $.servers[0].tier: unknown tier "mid"`,
			},
			"DecodeInto": {
				input:  midTier,
				decode: decodeIntoAs[tierServer](),
				want:   `2:7: $.tier: unknown tier "mid"`,
			},
			// The document does not hold a line for a value of a reference
			// document, so the error binds at the alias.
			"duration at an alias to a reference document": {
				input:  "timeout: *limit\n",
				source: []niceyaml.SourceOption{yamltest.References("limit: &limit soon\n")},
				decode: decodeAs[tierServer](),
				want:   `1:10: $.timeout: time: invalid duration "soon"`,
			},
			// The decoder calls the UnmarshalText method of a field at the
			// alias, but not at the root of a decode, so the decode reads
			// the alias in place to find the error.
			"text unmarshaler at an alias to a reference document": {
				input:  "name: api\ntier: *mid\n",
				source: []niceyaml.SourceOption{yamltest.References("mid: &mid mid\n")},
				decode: decodeAs[tierServer](),
				want:   `2:7: $.tier: unknown tier "mid"`,
			},
			// The document does not hold a line for the value inside the
			// anchor, so the error binds at the alias, and its path names
			// that value.
			"value inside an anchor of a reference document": {
				input:  "servers: [{name: a}, *api]\n",
				source: []niceyaml.SourceOption{yamltest.References("api: &api {name: api, timeout: soon}\n")},
				decode: decodeAs[struct {
					Servers []tierServer `yaml:"servers"`
				}](),
				want: `1:22: $.servers[1].timeout: time: invalid duration "soon"`,
			},
			// The alias of the merge key stands for the entry that it brings
			// in, as for a value at an alias.
			"value that a merge key brings in from a reference document": {
				input:  "main: {<<: *api, name: main}\n",
				source: []niceyaml.SourceOption{yamltest.References("api: &api {timeout: soon}\n")},
				decode: decodeAs[struct {
					Main tierServer `yaml:"main"`
				}](),
				want: `1:12: $.main.timeout: time: invalid duration "soon"`,
			},
			// The decode reads the value of the anchor in place of the
			// alias, so the UnmarshalText method gets the text of the value.
			"text unmarshaler at a scoped alias to a reference document": {
				input:  "name: api\ntier: *mid\n",
				source: []niceyaml.SourceOption{yamltest.References("mid: &mid mid\n")},
				scope:  paths.Current().Child("tier"),
				decode: decodeAs[tier](),
				want:   `2:7: $.tier: unknown tier "mid"`,
			},
			"scoped decode at an alias to a reference document": {
				input:  "name: api\nmain: *api\n",
				source: []niceyaml.SourceOption{yamltest.References("api: &api {name: api, timeout: soon}\n")},
				scope:  paths.Current().Child("main"),
				decode: decodeAs[tierServer](),
				want:   `2:7: $.main.timeout: time: invalid duration "soon"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.source...), tc.scope)

				err := tc.decode(t.Context(), dd)
				require.EqualError(t, err, tc.want)

				srcErr := yamltest.RequireSourceError(t, err)

				requireNamedPath(t, srcErr, tc.want)

				// The error carries a location.
				yamltest.RangeOf(t, srcErr)
			})
		}
	})

	// The decoder hands an UnmarshalText method a scalar alone, and words
	// its refusal of any other node for neither the value nor its kind.
	t.Run("reads a mapping or a sequence in a text type as a string field does", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			input  string
			want   string
		}{
			"sequence element": {
				input: stringtest.LinesLF(
					"addrs:",
					"  - 10.0.0.1",
					"  - [a, b]",
				),
				decode: decodeAs[struct {
					Addrs []netip.Addr `yaml:"addrs"`
				}](),
				want: "3:3: $.addrs[1]: expected string, got sequence",
			},
			"mapping field": {
				input: "name: api\naddr: {a: b}\n",
				decode: decodeAs[struct {
					Name string     `yaml:"name"`
					Addr netip.Addr `yaml:"addr"`
				}](),
				want: "2:1: $.addr: expected string, got mapping",
			},
			"pointer field": {
				input: stringtest.LinesLF("tier:", "  a: b"),
				decode: decodeAs[struct {
					Tier *tier `yaml:"tier"`
				}](),
				want: "1:1: $.tier: expected string, got mapping",
			},
			"map value": {
				input:  "a: low\nb: [mid]\n",
				decode: decodeAs[map[string]tier](),
				want:   "2:1: $.b: expected string, got sequence",
			},
			// The path of a value an alias holds points at the alias.
			"alias to a sequence": {
				input: "all: &all [low, high]\ntier: *all\n",
				decode: decodeAs[struct {
					Tier tier `yaml:"tier"`
				}](),
				want: "2:7: $.tier: expected string, got sequence",
			},
			// The decoder reads nothing below the mapping, so the tier in
			// it reports nothing.
			"mapping that holds a sequence": {
				input: stringtest.LinesLF("holder:", "  tier: [a]"),
				decode: decodeAs[struct {
					Holder tierHolder `yaml:"holder"`
				}](),
				want: "1:1: $.holder: expected string, got mapping",
			},
			// The decoder calls the UnmarshalJSON method of the type only
			// under its option.
			"type with an UnmarshalJSON method too": {
				input: "either: {a: 1}\n",
				decode: decodeAs[struct {
					Either problemTextual `yaml:"either"`
				}](),
				want: "1:1: $.either: expected string, got mapping",
			},
			"sequence the decode reads": {
				input:  "[a, b]\n",
				decode: decodeAs[tier](),
				want:   "1:1: $: expected string, got sequence",
			},
			"empty mapping the decode reads": {
				input:  "{}\n",
				decode: decodeAs[*tier](),
				want:   "1:1: $: expected string, got mapping",
			},
			"mapping a scoped decode reads": {
				input:  "name: api\ntier: {a: b}\n",
				decode: decodeAtAs[tier](paths.Current().Child("tier")),
				want:   "2:1: $.tier: expected string, got mapping",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				assert.True(t, niceyaml.IsInvalid(err))

				requireNamedPath(t, yamltest.RequireSourceError(t, err), tc.want)
			})
		}
	})

	// The decoder hands back the node of the value that decodes itself, so
	// the error binds at that value, whatever the unmarshaler does.
	t.Run("binds at the value that the decoder read", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			input  string
			want   string
		}{
			// The fields of the value mirror nothing, so the error binds at
			// the mapping the decode reads.
			"mapping the decode reads": {
				input:  "a: 1\nb: bad\n",
				decode: decodeAs[opaqueValue](),
				want:   "1:1: $: unmarshaler rejected the value",
			},
			"value that adds text at the node the decode reads": {
				input:  midTier,
				decode: decodeAs[prefixing](),
				want:   `1:1: $: server: unknown tier "mid"`,
			},
			// The unmarshaler rejects the value that the caller locked.
			"unmarshaler that reads the value the caller filled": {
				input: "a: x\nb: y\n",
				decode: func(ctx context.Context, dd *niceyaml.Node) error {
					v := struct {
						A lockable `yaml:"a"`
						B lockable `yaml:"b"`
					}{B: lockable{Locked: true}}

					return dd.DecodeInto(ctx, &v)
				},
				want: "2:4: $.b: unmarshaler rejected the value",
			},
			// The unmarshaler panics at a second call, and the decode calls
			// it once.
			"unmarshaler that panics at a second call": {
				input: "a: 1\nv: x\n",
				decode: func(ctx context.Context, dd *niceyaml.Node) error {
					_, err := dd.Decode[struct {
						A int         `yaml:"a"`
						V rejectsOnce `yaml:"v"`
					}](context.WithValue(ctx, panicCallsKey{}, new(atomic.Int32)))

					return err
				},
				want: "2:4: $.v: unmarshaler rejected the value",
			},
			// The decoder reads each element after the context ends, since
			// it checks the context only after many nodes.
			"context an unmarshaler ends": {
				input: "- low\n- mid\n",
				decode: func(ctx context.Context, dd *niceyaml.Node) error {
					ctx, cancel := context.WithCancel(ctx)
					defer cancel()

					_, err := dd.Decode[[]canceling](context.WithValue(ctx, cancelKey{}, cancel))

					return err
				},
				want: stringtest.JoinLF(
					"2 problems",
					"1:3: $[0]: unmarshaler rejected the value",
					"2:3: $[1]: unmarshaler rejected the value",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			})
		}
	})

	t.Run("comes back with no location", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			input  string
			want   string
			source []niceyaml.SourceOption
		}{
			// Every decode of the node fails the same way, whatever the
			// target, so no value of the target reported the error. The
			// anchor the decoder rejects lies in a reference document that
			// two aliases read, so neither alias holds the error.
			"error of the decoder itself": {
				input:  stringtest.LinesLF("timeout: soon", "a: *limit", "b: *limit"),
				source: []niceyaml.SourceOption{yamltest.References("limit: &limit [*missing]\n")},
				decode: decodeAs[tierServer](),
				want:   `could not find alias "missing"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input, tc.source...))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				srcErr := yamltest.RequireSourceError(t, err)

				_, ok := srcErr.Path()
				assert.False(t, ok, "the error took a path")

				_, ok = srcErr.Range()
				assert.False(t, ok, "the error took a location")
			})
		}
	})

	t.Run("matches the decode sentinel", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			// An error the result matches beside the sentinel, for a case
			// that names one.
			is    error
			input string
			want  string
		}{
			// The error of an unmarshaler is the value's own, so it keeps
			// what it matched beside the sentinel.
			"error of an unmarshaler": {
				input:  midTier,
				decode: decodeAs[tierServer](),
				is:     errUnknownTier,
				want:   `2:7: $.tier: unknown tier "mid"`,
			},
			"field": {
				input:  "name: api\ntimeout: 5 minutes\n",
				decode: decodeAs[tierServer](),
				want:   `2:10: $.timeout: time: unknown unit " minutes" in duration "5 minutes"`,
			},
			"scalar the decode reads": {
				input:  "5 minutes\n",
				decode: decodeAs[time.Duration](),
				want:   `1:1: $: time: unknown unit " minutes" in duration "5 minutes"`,
			},
			"map key": {
				input:  "5 minutes: a\n",
				decode: decodeAs[map[time.Duration]string](),
				want:   `1:1: $.'5 minutes'~: time: unknown unit " minutes" in duration "5 minutes"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				if tc.is != nil {
					require.ErrorIs(t, err, tc.is)
				}
			})
		}
	})

	// The decoder stops at the first problem and reads no value past it, so
	// each warning that an unmarshaler returns fails the decode.
	t.Run("reports each warning that an unmarshaler returns as an error", func(t *testing.T) {
		t.Parallel()

		rows := []string{
			`cfg.yaml:2:7: $.tier: "mid" is deprecated`,
			`cfg.yaml:2:7: $.tier: "mid" ends in 2027`,
		}

		tcs := map[string]struct {
			decode func(context.Context, *niceyaml.Node) error
			want   string
		}{
			"below a wrapper": {
				decode: decodeAs[tierConfig[wrappedTierWarnings]](),
				want:   stringtest.JoinLF(append([]string{"cfg.yaml: tier:"}, rows...)...),
			},
			"in a join": {
				decode: decodeAs[tierConfig[joinedTierWarnings]](),
				want:   stringtest.JoinLF(rows...),
			},
			"in a summary": {
				decode: decodeAs[tierConfig[summarizedTierWarnings]](),
				want:   stringtest.JoinLF(append([]string{"cfg.yaml: 2 problems"}, rows...)...),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, midTier, niceyaml.WithName("cfg.yaml"))
				warnings := niceyaml.NewWarnings()

				err := tc.decode(warnings.Context(t.Context()), doc)
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
				assert.True(t, niceyaml.HasErrors(err))
				assert.NotContains(t, niceyaml.FormatError(err), "warning:")

				for problem := range niceyaml.Problems(err) {
					assert.False(t, problem.Warning, problem.Message())
				}

				require.NoError(t, warnings.Err())
			})
		}
	})

	// An unmarshaler holds no Node, so the path it writes reads from its
	// own value, as the path of a niceyaml.SelfValidator does.
	t.Run("puts the path an unmarshaler writes under its value", func(t *testing.T) {
		t.Parallel()

		// Returns a decode of a document whose items report err.
		reported := func(err error) func(context.Context, *niceyaml.Node) error {
			return func(ctx context.Context, dd *niceyaml.Node) error {
				_, derr := dd.Decode[struct {
					Name  string      `yaml:"name"`
					Items []reporting `yaml:"items"`
				}](context.WithValue(ctx, reportKey{}, err))

				return derr
			}
		}

		items := stringtest.LinesLF(
			"name: api",
			"items:",
			"  - from: 9",
			"    to: 3",
		)
		twoSpans := stringtest.LinesLF(
			"spans:",
			"  - {from: 1, to: 5}",
			"  - from: 9",
			"    to: 3",
		)
		mainSpan := stringtest.LinesLF("main:", "  span: {from: 9, to: 3}")

		// A span that a reference document holds below a mapping.
		apiSpan := yamltest.References("api: &api {name: api, span: {from: 9, to: 3}}\n")

		tcs := map[string]struct {
			decode func(ctx context.Context, dd *niceyaml.Node) error
			is     error
			input  string
			want   string
			source []niceyaml.SourceOption
		}{
			"method that takes a decode function": {
				input: twoSpans,
				decode: decodeAs[struct {
					Spans []span `yaml:"spans"`
				}](),
				is:   errSpan,
				want: "4:9: $.spans[1].to: to is below from",
			},
			"method that takes the node": {
				input: oneSpan,
				decode: decodeAs[struct {
					Spans []spanNode `yaml:"spans"`
				}](),
				is:   errSpan,
				want: "3:9: $.spans[0].to: to is below from",
			},
			"method that takes bytes": {
				input: oneSpan,
				decode: decodeAs[struct {
					Spans []spanBytes `yaml:"spans"`
				}](),
				is:   errSpan,
				want: "3:9: $.spans[0].to: to is below from",
			},
			"function of an option": {
				input: "name: api\nvalue: {from: 9, to: 3}\n",
				decode: decodeAs[struct {
					Name  string        `yaml:"name"`
					Value optionDecoded `yaml:"value"`
				}](niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
					func(context.Context, *optionDecoded, func(any) error) error { return spanError() },
				))),
				is:   errSpan,
				want: "2:22: $.value.to: to is below from",
			},
			"map value": {
				input:  stringtest.LinesLF("a: {from: 1, to: 2}", "b: {from: 9, to: 3}"),
				decode: decodeAs[map[string]span](),
				is:     errSpan,
				want:   "2:18: $.b.to: to is below from",
			},
			"pointer field": {
				input: stringtest.LinesLF(
					"span:",
					"  from: 9",
					"  to: 3",
				),
				decode: decodeAs[struct {
					Span *span `yaml:"span"`
				}](),
				is:   errSpan,
				want: "3:7: $.span.to: to is below from",
			},
			// The path goes through the alias to the line that holds the
			// value.
			"value an alias holds": {
				input: stringtest.LinesLF("base: &base {from: 9, to: 3}", "spans: [*base]"),
				decode: decodeAs[struct {
					Spans []span `yaml:"spans"`
				}](),
				is:   errSpan,
				want: "1:27: $.spans[0].to: to is below from",
			},
			"field a merge key brings in": {
				input: stringtest.LinesLF(
					"base: &base {to: 3}",
					"spans:",
					"  - <<: *base",
					"    from: 9",
				),
				decode: decodeAs[struct {
					Spans []span `yaml:"spans"`
				}](),
				is:   errSpan,
				want: "1:18: $.spans[0].to: to is below from",
			},
			// The document does not hold a line for the span inside the
			// anchor, so the error binds at the alias, and the path goes
			// under the span.
			"value inside an anchor of a reference document": {
				input:  "mains: [{name: a, span: {from: 1, to: 5}}, *api]\n",
				source: []niceyaml.SourceOption{apiSpan},
				decode: decodeAs[struct {
					Mains []spanMirror `yaml:"mains"`
				}](),
				is:   errSpan,
				want: "1:44: $.mains[1].span.to: to is below from",
			},
			"value inside an entry that a merge key brings in from a reference document": {
				input:  "mains: [{<<: *api, name: a}]\n",
				source: []niceyaml.SourceOption{apiSpan},
				decode: decodeAs[struct {
					Mains []spanMirror `yaml:"mains"`
				}](),
				is:   errSpan,
				want: "1:14: $.mains[0].span.to: to is below from",
			},
			"value below a scoped node": {
				input:  twoSpans,
				decode: decodeAtAs[[]span](paths.Current().Child("spans")),
				is:     errSpan,
				want:   "4:9: $.spans[1].to: to is below from",
			},
			// No value below the node reports the error, so the path reads
			// from the node, which is the value.
			"mapping the decode reads": {
				input:  "from: 9\nto: 3\n",
				decode: decodeAs[span](),
				is:     errSpan,
				want:   "2:5: $.to: to is below from",
			},
			"mapping a scoped decode reads": {
				input:  twoSpans,
				decode: decodeAtAs[span](paths.Current().Child("spans").Index(1)),
				is:     errSpan,
				want:   "4:9: $.spans[1].to: to is below from",
			},
			// The span wrote the path, so the path goes under the span and
			// not under the value that handed its error on.
			"value that returns the error of a field": {
				input: stringtest.LinesLF(
					"mirrors:",
					"  - name: a",
					"    span: {from: 9, to: 3}",
				),
				decode: decodeAs[struct {
					Mirrors []spanMirror `yaml:"mirrors"`
				}](),
				is:   errSpan,
				want: "3:25: $.mirrors[0].span.to: to is below from",
			},
			"value that adds text to the error of a field": {
				input: mainSpan,
				decode: decodeAs[struct {
					Main spanWrapper `yaml:"main"`
				}](),
				is:   errSpan,
				want: "2:23: $.main.span.to: wrapper: to is below from",
			},
			// The value wrote the path of its field, so the path goes
			// under the value once, and not under the field too.
			"value that rebases the error of a field": {
				input: mainSpan,
				decode: decodeAs[struct {
					Main spanRebaser `yaml:"main"`
				}](),
				is:   errSpan,
				want: "2:23: $.main.span.to: to is below from",
			},
			"value that names a field in the error of that field": {
				input: stringtest.LinesLF("main:", "  tier: mid"),
				decode: decodeAs[struct {
					Main tierNamer `yaml:"main"`
				}](),
				is:   errUnknownTier,
				want: `2:9: $.main.tier: unknown tier "mid"`,
			},
			"path of the value itself": {
				input:  items,
				decode: reported(niceyaml.Invalid(errUnmarshal, niceyaml.AtPath(paths.Current()))),
				is:     errUnmarshal,
				want:   "3:3: $.items[0]: unmarshaler rejected the value",
			},
			"error with no location": {
				input:  items,
				decode: reported(niceyaml.Invalid(errUnmarshal)),
				is:     errUnmarshal,
				want:   "3:3: $.items[0]: unmarshaler rejected the value",
			},
			"rebased error with no location": {
				input:  items,
				decode: reported(niceyaml.Rebase(errUnmarshal, paths.Current().Child("to"))),
				is:     errUnmarshal,
				want:   "4:9: $.items[0].to: unmarshaler rejected the value",
			},
			// A path from the root reads from no value, so it stays.
			"path from the root": {
				input:  items,
				decode: reported(niceyaml.Invalid(errUnmarshal, niceyaml.AtPath(paths.Doc().Child("name")))),
				is:     errUnmarshal,
				want:   "1:7: $.name: unmarshaler rejected the value",
			},
			// Each problem of a summary goes under the value on its own.
			"summary": {
				input: items,
				decode: reported(niceyaml.NewSummary(
					"2 problems in the span",
					yamltest.ErrorAt("from is odd", "from"),
					yamltest.ErrorAt("to is odd", "to"),
				)),
				want: stringtest.JoinLF(
					"2 problems in the span",
					"3:11: $.items[0].from: from is odd",
					"4:9: $.items[0].to: to is odd",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := tc.decode(t.Context(), yamltest.FirstDocument(t, tc.input, tc.source...))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)

				if tc.is != nil {
					require.ErrorIs(t, err, tc.is)
				}

				srcErr := yamltest.RequireSourceError(t, err)

				// A summary points at no value, so it carries no path.
				if len(yamltest.ProblemsOf(srcErr)) > 0 {
					_, ok := srcErr.Path()
					assert.False(t, ok)

					return
				}

				requireNamedPath(t, srcErr, tc.want)
			})
		}
	})

	// An error that heads several problems names no place itself. The
	// places of its problems tell the error a value rebased from the
	// error of its field, so each path goes under the value once.
	t.Run("puts the problems a value rebased under that value once", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			report error
			want   string
		}{
			"summary": {
				report: niceyaml.NewSummary(
					"2 problems in the span",
					yamltest.ErrorAt("from is odd", "from"),
					yamltest.ErrorAt("to is odd", "to"),
				),
				want: stringtest.JoinLF(
					"2 problems in the span",
					"3:11: $.main.item.from: from is odd",
					"4:9: $.main.item.to: to is odd",
				),
			},
			"join": {
				report: errors.Join(errors.New("from is odd"), errors.New("to is odd")),
				want: stringtest.JoinLF(
					"2:3: $.main.item: from is odd",
					"2:3: $.main.item: to is odd",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, stringtest.LinesLF(
					"main:",
					"  item:",
					"    from: 9",
					"    to: 3",
				))

				_, err := dd.Decode[struct {
					Main rebasing `yaml:"main"`
				}](context.WithValue(t.Context(), reportKey{}, tc.report))
				require.EqualError(t, err, tc.want)
				require.ErrorIs(t, err, niceyaml.ErrDecode)
			})
		}
	})

	// The detail explains the error, so it points at nothing itself, and
	// its path goes under the value all the same.
	t.Run("puts the path of a detail under the value", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, oneSpan)
		report := niceyaml.NewError("span is odd", niceyaml.WithDetails(
			yamltest.ErrorAt("to set here", "to"),
		))

		_, err := dd.Decode[struct {
			Spans []reporting `yaml:"spans"`
		}](context.WithValue(t.Context(), reportKey{}, error(report)))
		require.EqualError(t, err, "2:3: $.spans[0]: span is odd")

		details := yamltest.DetailsOf(yamltest.RequireSourceError(t, err))
		require.Len(t, details, 1)
		assert.EqualError(t, details[0].Bound, "3:9: $.spans[0].to: to set here")
	})

	t.Run("keeps the location the error carries", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "name: api\nvalue: [a, b]\n")

		_, err := dd.Decode[struct {
			Name  string     `yaml:"name"`
			Value positioned `yaml:"value"`
		}](t.Context())
		require.EqualError(t, err, "2:8: unmarshaler rejected the value")
		require.ErrorIs(t, err, errUnmarshal)
		require.ErrorIs(t, err, niceyaml.ErrDecode)

		srcErr := yamltest.RequireSourceError(t, err)

		_, ok := srcErr.Path()
		assert.False(t, ok, "the error took a path")
	})

	t.Run("leaves the decoded value alone", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"a: x",
			"b: y",
			"c: z",
		))

		// The second decode fills values of its own, so the value the
		// caller holds keeps what the first decode set.
		var v struct {
			A lockable `yaml:"a"`
			B tier     `yaml:"b"`
			C lockable `yaml:"c"`
		}

		err := dd.DecodeInto(t.Context(), &v)
		require.EqualError(t, err, `2:4: $.b: unknown tier "y"`)
		assert.Equal(t, lockable{Text: "x"}, v.A)
		assert.Equal(t, lockable{Text: "z"}, v.C)
	})
}

// anyText has no method of its own. A function from
// niceyaml.CustomUnmarshaler decodes its text into its field of type any.
type anyText struct {
	v any
}

func TestDocument_Decode_TextUnderTagDirective(t *testing.T) {
	t.Parallel()

	// The text that a value that reads text gets starts with the %TAG lines
	// of its document, so each tag in it reads as the document reads it.
	const directive = "%TAG !! tag:a,2000:\n---\n"

	customAny := niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler(func(_ context.Context, a *anyText, decode func(any) error) error {
			return decode(&a.v)
		}),
	)

	raw := func(t *testing.T, doc *niceyaml.Node) any {
		t.Helper()

		got, err := doc.Decode[map[string]*rawText](t.Context())
		require.NoError(t, err)
		require.Contains(t, got, "a")

		return got["a"].text
	}

	text := func(t *testing.T, doc *niceyaml.Node) any {
		t.Helper()

		got, err := doc.Decode[map[string]aliasText](t.Context())
		require.NoError(t, err)

		return string(got["a"])
	}

	custom := func(t *testing.T, doc *niceyaml.Node) any {
		t.Helper()

		got, err := doc.Decode[map[string]anyText](t.Context(), customAny)
		require.NoError(t, err)

		return got["a"].v
	}

	jsonText := func(t *testing.T, doc *niceyaml.Node) any {
		t.Helper()

		got, err := doc.Decode[map[string]aliasJSON](
			t.Context(), niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)),
		)
		require.NoError(t, err)

		return string(got["a"])
	}

	tcs := map[string]struct {
		decode func(*testing.T, *niceyaml.Node) any
		want   any
		input  string
		// The index of the document among [niceyaml.Source.Documents].
		doc int
	}{
		"unmarshaler bytes": {
			input:  directive + "a: !!int 3\n",
			decode: raw,
			want:   directive + "!!int 3\n",
		},
		"unmarshaler bytes without the comments of the preamble": {
			input:  "# c\n%TAG !! tag:a,2000:\n# d\n---\na: !!int 3\n",
			decode: raw,
			want:   directive + "!!int 3\n",
		},
		"unmarshaler bytes without the comment of the directive line": {
			input:  "%TAG !! tag:a,2000: # c\n---\na: !!int 3\n",
			decode: raw,
			want:   directive + "!!int 3\n",
		},
		"unmarshaler bytes of a later document": {
			input:  "a: 1\n...\n%TAG !! tag:a,2000:\n---\na: !!int 3\n",
			doc:    1,
			decode: raw,
			want:   directive + "!!int 3\n",
		},
		"unmarshaler bytes under two tag directives": {
			input:  "%TAG !! tag:a,2000:\n%TAG !e! tag:e,2000:\n---\na: !!int 3\n",
			decode: raw,
			want:   "%TAG !! tag:a,2000:\n%TAG !e! tag:e,2000:\n---\n!!int 3\n",
		},
		"unmarshaler bytes under a version and a tag directive": {
			input:  "%YAML 1.2\n" + directive + "a: !!int 3\n",
			decode: raw,
			want:   directive + "!!int 3\n",
		},
		"unmarshaler bytes under a version directive": {
			input:  "%YAML 1.2\n---\na: !!int 3\n",
			decode: raw,
			want:   "!!int 3\n",
		},
		"unmarshaler bytes under a reserved directive": {
			input:  "%FOO x y\n---\na: !!int 3\n",
			decode: raw,
			want:   "!!int 3\n",
		},
		"unmarshaler bytes without a directive": {
			input:  "a: !!int 3\n",
			decode: raw,
			want:   "!!int 3\n",
		},
		"text of a binary tag": {
			input:  directive + "a: !!binary aGk=\n",
			decode: text,
			want:   "aGk=",
		},
		"text of a null tag": {
			input:  directive + "a: !!null null\n",
			decode: text,
			want:   "null",
		},
		"custom unmarshaler of a binary tag": {
			input:  directive + "a: !!binary aGk=\n",
			decode: custom,
			want:   "aGk=",
		},
		"custom unmarshaler of an int tag": {
			input:  directive + "a: !!int 3\n",
			decode: custom,
			want:   "3",
		},
		"json of a binary tag": {
			input:  directive + "a: !!binary aGk=\n",
			decode: jsonText,
			want:   `"aGk="`,
		},
		"json of an int tag": {
			input:  directive + "a: !!int 3\n",
			decode: jsonText,
			want:   `"3"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)
			docs := yamltest.Documents(t, source, tc.doc+1)

			assert.Equal(t, tc.want, tc.decode(t, docs[tc.doc]))
		})
	}
}

func TestDocument_Decode_ExplicitNullKey(t *testing.T) {
	t.Parallel()

	// An explicit key that reads as a null decodes as the same key without
	// its "?" does. An integer key takes its zero value.
	tcs := map[string]struct {
		input  string
		decode func(*testing.T, *niceyaml.Node) (any, error)
		want   any
	}{
		"empty explicit key": {
			input:  "?\n: 1\n",
			decode: decodedAs[map[int]int],
			want:   map[int]int{0: 1},
		},
		"empty explicit key of a flow mapping": {
			input:  "{? : 1}\n",
			decode: decodedAs[map[int]int],
			want:   map[int]int{0: 1},
		},
		"explicit pair of a flow sequence": {
			input:  "[? ~ : 1]\n",
			decode: decodedAs[[]map[int]int],
			want:   []map[int]int{{0: 1}},
		},
		"alias inside its own anchor": {
			input:  stringtest.LinesLF("a: &a", "  ? *a", "  : 1"),
			decode: decodedAs[map[string]map[int]int],
			want:   map[string]map[int]int{"a": {0: 1}},
		},
		"alias of a null anchor": {
			input: stringtest.LinesLF("b: &k ~", "c:", "  ? *k", "  : 1"),
			decode: func(t *testing.T, n *niceyaml.Node) (any, error) {
				t.Helper()

				v, err := n.Decode[struct {
					C map[int]int `yaml:"c"`
				}](t.Context())

				return v.C, err
			},
			want: map[int]int{0: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			got, err := tc.decode(t, dd)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
