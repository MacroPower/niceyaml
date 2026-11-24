package yamlparse_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// outcome holds what a parse returns, or the value of its panic.
type outcome struct {
	file  *ast.File
	err   error
	panic any
}

// parseOf runs parse on src and returns its outcome.
func parseOf(parse func(src string) (*ast.File, error), src string) outcome {
	var out outcome

	func() {
		defer func() {
			if p := recover(); p != nil {
				out = outcome{panic: p}
			}
		}()

		out.file, out.err = parse(src)
	}()

	return out
}

// summary is a short form of an outcome for the report of a test that
// finds two outcomes apart.
type summary struct {
	Panic string
	Err   string
	Docs  []string
}

// summarize returns the summary of out.
func summarize(out outcome) summary {
	s := summary{}
	if out.panic != nil {
		s.Panic = fmt.Sprint(out.panic)
	}

	if out.err != nil {
		s.Err = out.err.Error()
	}

	if out.file != nil {
		for _, doc := range out.file.Docs {
			s.Docs = append(s.Docs, doc.String())
		}
	}

	return s
}

// PatchedScans holds each input of the corpus where a patch of the copy
// reads the tokens of the scanner of internal/yamlscan otherwise than
// go-yaml's parser, with that patch. The copy parses each input, and
// go-yaml's parser refuses it or reads another tree. Go-yaml's lexer gives
// other tokens for these inputs, so both parsers read its tokens alike.
var patchedScans = map[string]string{
	// The scanner reads the "?" before a line break as the indicator of an
	// explicit key, and the key lacks its node.
	"../yamlscan/testdata/corpus/suite/spec-example-7-16-flow-mapping-entries.yaml": "06-explicit-key-without-node",
}

// TestParse_Corpus parses each input of the corpus of internal/yamlscan
// with the copy and with go-yaml's parser. Both parses read the same
// tokens, from go-yaml's lexer or from the scanner of internal/yamlscan,
// in each mode and with each option of the parser. The copy returns the
// same tree, the same error, and the same panic as go-yaml's parser,
// except where a patch of the copy reads the tokens of the scanner
// otherwise. The test checks that those parses still differ, so each
// entry of patchedScans stays needed.
func TestParse_Corpus(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("..", "yamlscan", "testdata", "corpus", "*", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	// Each parse reads tokens of its own, because a parse links the tokens
	// that it reads.
	readings := map[string]struct {
		stock, copy func(src string) (*ast.File, error)
		// The parse reads the tokens of the scanner of internal/yamlscan.
		scanner bool
	}{
		"lexer tokens": {
			stock: func(src string) (*ast.File, error) { return parser.ParseBytes([]byte(src), 0) },
			copy:  func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"lexer tokens with comments": {
			stock: func(src string) (*ast.File, error) {
				return parser.ParseBytes([]byte(src), parser.ParseComments)
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
		},
		"scanner tokens with comments": {
			stock: func(src string) (*ast.File, error) {
				return parser.Parse(yamlscan.Tokenize(src), parser.ParseComments)
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			scanner: true,
		},
		"scanner tokens with repeated keys": {
			stock: func(src string) (*ast.File, error) {
				return parser.Parse(yamlscan.Tokenize(src), 0, parser.AllowDuplicateMapKey())
			},
			copy: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0, yamlparse.AllowDuplicateMapKey())
			},
			scanner: true,
		},
	}

	for _, file := range files {
		name := filepath.ToSlash(file)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := os.ReadFile(file)
			require.NoError(t, err)

			for reading, tc := range readings {
				want := parseOf(tc.stock, string(src))
				got := parseOf(tc.copy, string(src))

				if patch := patchedScans[name]; tc.scanner && patch != "" {
					require.NoError(t, got.err, "%s: %s", reading, patch)
					assert.NotEqual(t, summarize(want), summarize(got), "%s: %s", reading, patch)

					continue
				}

				// The error of each parse holds the token where the parser
				// stopped, so the test compares the whole value.
				if reflect.DeepEqual(want, got) { //nolint:govet // The tokens of the errors must match.
					continue
				}

				// The summaries can match where a field of a node or a token
				// differs, so the test fails on its own.
				assert.Equal(t, summarize(want), summarize(got), reading)
				assert.Fail(t, "the parses differ", reading)
			}
		})
	}
}
