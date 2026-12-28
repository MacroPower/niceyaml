package yamlparse_test

import (
	"fmt"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

// firstKey returns the key of the first entry of the mapping at the root of
// the last document of src.
func firstKey(t *testing.T, src string) ast.MapKeyNode {
	t.Helper()

	file, err := yamlparse.ParseBytes([]byte(src), 0)
	require.NoError(t, err)
	require.NotEmpty(t, file.Docs)

	root, ok := file.Docs[len(file.Docs)-1].Body.(*ast.MappingNode)
	require.True(t, ok, "the root is a %T", file.Docs[len(file.Docs)-1].Body)
	require.NotEmpty(t, root.Values)

	return root.Values[0].Key
}

func TestScalarValue(t *testing.T) {
	t.Parallel()

	scalars := []string{
		"", `""`, "~", "null", `"null"`, "x", `"a b"`, "true", "True", `"true"`, "yes", "No", "f",
		"0", "1", `"1"`, "-1", "+1", "0x50", `"0x50"`, "0o17", "1_000", "1.0", "1.5", `"1.5"`,
		"100000000", `"100000000"`, "1e3", "18446744073709551615", ".inf", "-.Inf", ".nan", `".nan"`,
		"aGk=", `"aGk="`, "1234", "2001-12-14", `"2001-12-14 21:59:43.10 -5"`, "2001-13-14",
		"|\n  1", "|-\n  1", "|\n  aGk=",
	}

	tags := map[string]string{
		"no tag":        "",
		"str":           "!!str ",
		"binary":        "!!binary ",
		"int":           "!!int ",
		"float":         "!!float ",
		"bool":          "!!bool ",
		"null":          "!!null ",
		"timestamp":     "!!timestamp ",
		"verbatim int":  "!<tag:yaml.org,2002:int> ",
		"local":         "!t ",
		"named handle":  "!e!float ",
		"tagged anchor": "!!float &a ",
		"anchored tag":  "&a !!binary ",
	}

	heads := map[string]string{
		"default":        "",
		"named handle":   "%TAG !e! tag:yaml.org,2002:\n---\n",
		"custom handles": "%TAG !! tag:x,2000:\n---\n",
	}

	// Decoded counts the scalars that the decoder accepts. The test compares
	// only those, so a decode that refuses every scalar must not pass it.
	var decoded int

	for headName, head := range heads {
		for tagName, tag := range tags {
			for _, scalar := range scalars {
				if tagName == "named handle" && headName != "named handle" {
					continue
				}

				src := fmt.Sprintf("%s? %s%s\n: 1\n", head, tag, scalar)
				name := fmt.Sprintf("%s: %q", headName, tag+scalar)

				key := firstKey(t, src)

				got, ok := yamlparse.ScalarValue(key)
				if !assert.True(t, ok, name) {
					continue
				}

				var want any

				if yamldecode.NodeToValue(key, &want) != nil {
					continue
				}

				decoded++

				assert.Equal(t, fmt.Sprintf("%v", want), fmt.Sprintf("%v", got), name)
				assert.Equal(t, want == nil, got == nil, name)
			}
		}
	}

	assert.Greater(t, decoded, 500)
}

func TestScalarValue_Refused(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  any
		// WantScalar is false for a key that does not hold a scalar.
		wantScalar bool
	}{
		"a word under an int tag": {
			input:      "!!int x: 1\n",
			want:       "x",
			wantScalar: true,
		},
		"text under a binary tag that is not base64": {
			input:      "!!binary \"a\": 1\n",
			want:       "a",
			wantScalar: true,
		},
		"a flow sequence": {
			input: "[a]: 1\n",
		},
		"a flow mapping under a tag": {
			input: "? !!map {a: b}\n: 1\n",
		},
		"an alias": {
			input: "*x : 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := yamlparse.ScalarValue(firstKey(t, tc.input))
			assert.Equal(t, tc.wantScalar, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}
