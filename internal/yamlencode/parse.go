package yamlencode

import (
	"errors"
	"fmt"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// errParserPanic matches the error of a marshaler text that the parser
// panics on.
var errParserPanic = errors.New("parser panicked")

// parseDocument returns the parse of doc, the YAML text of a marshaler.
// It reads doc as a decode of niceyaml reads a text, without its comments.
// The scanner copy in internal/yamlscan tokenizes doc, as
// [tokens.Tokenize] does, and [docparse.ParseWithoutComments] parses the
// tokens with the parser copy in internal/yamlparse. A text of whitespace
// alone does not hold a node, as in a decode. The parse fails with the error of
// the first run of documents that [docparse] refuses. A panic of the
// parser comes back as an error that matches errParserPanic.
func parseDocument(doc []byte) (*ast.File, error) {
	tks := tokens.Tokenize(string(doc))
	if len(tks) == 1 && tokens.IsPlaceholder(tks[0]) {
		tks = nil
	}

	r := docparse.ParseWithoutComments(tks)
	if len(r.Failures) > 0 {
		failure := r.Failures[0]
		if failure.Err != nil {
			return nil, failure.Err //nolint:wrapcheck // The encoder names the cause.
		}

		return nil, fmt.Errorf("%w: %v", errParserPanic, failure.Panic)
	}

	return r.File, nil
}
