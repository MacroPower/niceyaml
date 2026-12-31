package yamlencode

import (
	"errors"
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

var (
	// ErrParserPanic matches the error of a marshaler text that the parser
	// panics on.
	ErrParserPanic = errors.New("parser panicked")

	// ErrDocuments matches the error of a marshaler text that holds more
	// than one document with a node, as [documentBody] describes.
	ErrDocuments = errors.New("marshaler YAML holds more than one document")

	// ErrNoNode matches the error of a marshaler text in which no document
	// holds a node, such as a comment alone, as [documentBody] describes.
	ErrNoNode = errors.New("marshaler YAML holds no node")

	// ErrDirective matches the error of a marshaler text that holds a
	// directive, such as %YAML or %TAG, as [documentBody] describes. The
	// error is a [*DirectiveError].
	ErrDirective = errors.New("marshaler YAML holds a directive")
)

// DirectiveError is the error of a directive of a marshaler text, as
// [documentBody] describes. It matches [ErrDirective].
type DirectiveError struct {
	// Directive is the node of the directive in the parse of the text.
	Directive *ast.DirectiveNode
}

// Error returns the message of e, which names the directive and its line.
func (e *DirectiveError) Error() string {
	name, _ := astnode.Name(e.Directive.Name)

	return fmt.Sprintf("%v: %%%s at line %d", ErrDirective, name, e.Directive.Start.Position.Line)
}

// Is reports whether target is [ErrDirective].
func (e *DirectiveError) Is(target error) bool {
	return target == ErrDirective
}

// ParseDocument returns the node of the one document of doc, the YAML text
// of a marshaler, as the encoder reads it. It parses doc as
// [parseDocument] describes, and it takes the node of the parse as
// [documentBody] describes.
//
// These errors do not unwrap to a [*yaml.SyntaxError]:
//
//   - The error of a text that the parser panics on matches
//     [ErrParserPanic].
//   - The error of a text with a directive is a [*DirectiveError], which
//     holds the directive.
//   - The error of a text with more than one document that holds a node
//     matches [ErrDocuments].
//   - The error of a text in which no document holds a node, such as a
//     comment alone, matches [ErrNoNode].
//
// Every other error is the [*yaml.SyntaxError] of the parse or unwraps to
// it. The error of a second key of a single pair of a flow sequence
// matches [docparse.ErrFlowPair]. The error of some invalid tokens of the
// tokenizer matches a sentinel of docparse, as [docparse.Failure]
// describes.
func ParseDocument(doc []byte) (ast.Node, error) {
	f, err := parseDocument(doc)
	if err != nil {
		return nil, err
	}

	return documentBody(f)
}

// documentBody returns the node of the one document of f, the parse of the
// YAML text of a marshaler. A value is one node, so documentBody returns
// an error that matches [ErrDocuments] when more than one document of f
// holds a node. Go-yaml's encoder writes the first of them and drops the
// others. It returns an error that matches [ErrNoNode] when no document of
// f holds a node, as for a comment alone, the empty text, or "---".
// Go-yaml's encoder returns a nil node for such a text. Its printer and
// its encode of a struct field do not handle that node.
//
// Each directive of a text fails the encode with a [*DirectiveError] of
// the first directive. The parser reads a directive as the body of a
// document of its own, before the document that the directive belongs to.
// So go-yaml's encoder writes the directive alone for a text with one
// before its value, though a decode reads the value after the directive. A
// %TAG directive also sets the meaning of the tags of its document, so the
// value without the directive can read back as another value.
//
// The node keeps the text of each written null under a "!!str" or
// "!!binary" tag, as [keepWrittenNulls] describes. So "!!str ~" encodes as
// a string that reads "~", where go-yaml's encoder writes "!!str null".
//
// Each entry without a ":" starts at a token of its own, as
// [separateStarts] describes, so the encoder can move the node to another
// column.
func documentBody(f *ast.File) (ast.Node, error) {
	var body ast.Node

	for _, doc := range f.Docs {
		switch n := doc.Body.(type) {
		case nil:
			continue
		case *ast.DirectiveNode:
			return nil, &DirectiveError{Directive: n}
		}

		if body != nil {
			// The token of a mapping is the colon of its first entry, so
			// the line comes from the first token of the node.
			start := astnode.StartToken(doc.Body)
			if start == nil {
				start = doc.Body.GetToken()
			}

			return nil, fmt.Errorf("%w: a document starts at line %d",
				ErrDocuments, start.Position.Line)
		}

		body = doc.Body
	}

	if body == nil {
		return nil, ErrNoNode
	}

	keepWrittenNulls(body)
	separateStarts(body)

	return body, nil
}

// separateStarts gives each entry without a ":" in node a start token of
// its own. An entry with only an explicit key and the entry a of
// "{a, b: 1}" are such entries. The parser takes the last token of the key
// as the start of such an entry. When the entry is the first one of a block
// mapping, that token is the start of the mapping too. The AddColumn
// methods of the nodes move the start of the mapping, the start of the
// entry, and the key one after the other. Without a token of its own for
// each of them, the key moves two or three times as far as the nodes around
// it.
func separateStarts(node ast.Node) {
	astnode.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.MappingNode:
			if len(n.Values) > 0 && n.Start == n.Values[0].Start && n.Start.Type != token.MappingValueType {
				n.Start = n.Start.Clone()
			}

		case *ast.MappingValueNode:
			if n.Start.Type != token.MappingValueType {
				n.Start = n.Start.Clone()
			}
		}

		return true
	})
}

// keepWrittenNulls replaces the value of each "!!str" or "!!binary" tag
// over a written null in node with the value that
// [astnode.WrittenNullValue] returns. The null then becomes a string node
// of its text. A decode reads such a null by its text, so "!!str ~" reads
// "~". But go-yaml's printer writes every null node as "null", which reads
// back as the string "null". The parser puts a null where the text does
// not write a value, as in "!!str" alone. The function does not replace
// such a null.
func keepWrittenNulls(node ast.Node) {
	astnode.Inspect(node, func(n ast.Node) bool {
		if tag, ok := n.(*ast.TagNode); ok {
			if value, ok := astnode.WrittenNullValue(tag); ok {
				tag.Value = value
			}
		}

		return true
	})
}

// parseDocument returns the parse of doc, the YAML text of a marshaler. It
// reads doc as a decode of niceyaml reads a text, without its comments.
// The scanner copy in internal/yamlscan tokenizes doc, as
// [tokens.Tokenize] does, and [docparse.ParseWithoutComments] parses the
// tokens with the parser copy in internal/yamlparse. A text of whitespace
// alone does not hold a node, as in a decode.
//
// The parse fails with the error of the first run of documents that
// docparse refuses. A panic of the parser comes back as an error that
// matches [ErrParserPanic]. When the parse fails, parseDocument parses doc
// again with its comments, as a decode does. When that parse fails too,
// parseDocument returns its error, which is the error of a decode. For
// example, the parse of "[a: b\n   c\n   # x\n   d: e]" without comments
// fails with "value is not allowed in this context". ParseDocument refuses
// that text with "',' or ']' must be specified", as a decode refuses it.
//
// Both parses take a tag with a named handle such as "!e!" that no %TAG
// directive of doc declares, with [yamlparse.AnyTagHandle]. The document
// that gets the value can declare the handle, and the edit package checks
// the handles of the edited document.
func parseDocument(doc []byte) (*ast.File, error) {
	tks := tokens.Tokenize(string(doc))
	if len(tks) == 1 && tokens.IsPlaceholder(tks[0]) {
		tks = nil
	}

	f, err := parseTokens(tks)
	if err != nil {
		// A decode reads the comments. A comment ends a plain scalar, so
		// the parse with comments can fail with another error.
		decodeErr := failureErr(docparse.Parse(tks, yamlparse.AnyTagHandle()))
		if decodeErr != nil {
			return nil, decodeErr
		}

		return nil, err
	}

	return f, nil
}

// parseTokens returns the parse of tks, as [docparse.ParseWithoutComments]
// parses them, or the error of the parse.
func parseTokens(tks token.Tokens) (*ast.File, error) {
	r := docparse.ParseWithoutComments(tks, yamlparse.AnyTagHandle())

	err := failureErr(r)
	if err != nil {
		return nil, err
	}

	return r.File, nil
}

// failureErr returns the error of the first failure of r, or nil when r
// does not hold a failure. A panic of the parser comes back as an error
// that matches [ErrParserPanic].
func failureErr(r *docparse.Result) error {
	if len(r.Failures) == 0 {
		return nil
	}

	failure := r.Failures[0]
	if failure.Err != nil {
		return failure.Err //nolint:wrapcheck // The encoder names the cause.
	}

	return fmt.Errorf("%w: %v", ErrParserPanic, failure.Panic)
}
