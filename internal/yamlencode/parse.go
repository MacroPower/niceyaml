package yamlencode

import (
	"errors"
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	yamlerrors "go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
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

	// ErrMisnested matches the error of a marshaler text in which the
	// parser nests a line deeper than YAML reads it, as [misnestError]
	// describes.
	ErrMisnested = errors.New("the parser misnests a line of marshaler YAML")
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

// syntaxError is a syntax error of the parse of a marshaler text that
// matches a sentinel. It reads as the syntax error and unwraps to it, so
// the message and the place of the error stay those of the syntax error.
type syntaxError struct {
	err      error
	sentinel error
}

// Error returns the message of the syntax error of e.
func (e *syntaxError) Error() string {
	return e.err.Error()
}

// Unwrap returns the syntax error of e.
func (e *syntaxError) Unwrap() error {
	return e.err
}

// Is reports whether target is the sentinel of e.
func (e *syntaxError) Is(target error) bool {
	return target == e.sentinel
}

// DetachErrors returns a copy of e around the error that detach makes of
// its syntax error, as the Detach function of niceyaml calls it.
func (e *syntaxError) DetachErrors(detach func(error) error) error {
	return &syntaxError{err: detach(e.err), sentinel: e.sentinel}
}

// ParseDocument returns the node of the one document of doc, the YAML
// text of a marshaler, as the encoder reads it. It parses doc as
// [parseDocument] describes, and it takes the node of the parse as
// [documentBody] describes.
//
// The error of a text that the parser panics on matches
// [ErrParserPanic]. The error of a text with a directive is a
// [*DirectiveError], and the error of a text with more than one
// document that holds a node matches [ErrDocuments]. The error of a
// text in which no document holds a node, such as a comment alone,
// matches [ErrNoNode]. The error of a line that the parser nests deeper
// than YAML reads it matches [ErrMisnested]. The error of a second key of a
// single pair of a flow sequence matches [docparse.ErrFlowPair]. The error of
// some invalid tokens of the tokenizer matches a sentinel of docparse, as
// [docparse.Failure] describes. Each such error but the panic, the error of
// more than one document, and the error of a text without a node unwraps
// to the [*yaml.SyntaxError] of the refusal or holds the directive. Each
// other error is the syntax error of the parse.
func ParseDocument(doc []byte) (ast.Node, error) {
	f, err := parseDocument(doc)
	if err != nil {
		return nil, err
	}

	return documentBody(f)
}

// documentBody returns the node of the one document of f, the parse of
// the YAML text of a marshaler. A value is one node, so documentBody
// returns an error that matches [ErrDocuments] when more than one document
// of f holds a node. Go-yaml's encoder writes the first of them and drops
// the others. It returns an error that matches [ErrNoNode] when no
// document of f holds a node, as for a comment alone, the empty text, or
// "---". Go-yaml's encoder returns a nil node for such a text, which its
// printer and its encode of a struct field do not handle.
//
// Each directive of a text fails the encode with a [*DirectiveError] of
// the first directive. The parser reads a directive as the body of a document
// of its own, before the document that the directive belongs to. So
// go-yaml's encoder writes the directive alone for a text with one before
// its value, though a decode reads the value after the directive. A %TAG
// directive also sets the meaning of the tags of its document, so the
// value without the directive can read back as another value.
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

	return body, nil
}

// parseDocument returns the parse of doc, the YAML text of a marshaler.
// It reads doc as a decode of niceyaml reads a text, without its comments.
// The scanner copy in internal/yamlscan tokenizes doc, as
// [tokens.Tokenize] does, and [docparse.ParseWithoutComments] parses the
// tokens with the parser copy in internal/yamlparse. A text of whitespace
// alone does not hold a node, as in a decode. The parse fails with the error of
// the first run of documents that [docparse] refuses. A panic of the
// parser comes back as an error that matches [ErrParserPanic]. When the
// parse fails, parseDocument parses doc again with its comments, as a
// decode does. When that parse fails too, parseDocument returns its
// error, which is the error of a decode. The parse of
// "[a: b\n   c\n   d # x\n   e: f]" without comments fails with "value
// is not allowed in this context". ParseDocument refuses that text with
// "',' or ']' must be specified", as a decode refuses it.
//
// Both parses take a tag with a named handle such as "!e!" that no %TAG
// directive of doc declares, with [yamlparse.AnyTagHandle]. The document
// that gets the value can declare the handle, and the edit package
// checks the handles of the edited document.
//
// The go-yaml parser nests the lines after a tag or an anchor on an
// empty value in that value, where YAML reads them outside it. A decode
// refuses such a text, so parseDocument fails with the error of
// [misnestError] for it, as in "a: !t\nb: 1" and "- k: !!str &e\n- 2".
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

	err = misnestError(f)
	if err != nil {
		return nil, err
	}

	return f, nil
}

// parseTokens returns the parse of tks, as
// [docparse.ParseWithoutComments] parses them, or the error of the parse.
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

// misnestError returns the syntax error of the first block entry or item
// that the parse f nests deeper than YAML reads it, as [astnode.Misnested]
// finds it, or nil. Go-yaml's parser nests the lines after a tag or an
// anchor on an empty value in that value. So it reads "a: !t\nb: 1" as
// {a: {b: 1}}, where YAML reads b beside a. The error binds at the anchor
// or the tag that holds the line, or at the line when neither does, and
// it reads as the error of a decode. The error matches [ErrMisnested].
func misnestError(f *ast.File) error {
	var (
		at    *token.Token
		props ast.Node
	)

	for _, doc := range f.Docs {
		stopped := astnode.Misnested(doc.Body, func(tk *token.Token, p ast.Node) bool {
			at, props = tk, p

			return false
		})
		if stopped {
			break
		}
	}

	if at == nil {
		return nil
	}

	msg := "go-yaml nests this line in the value of a line above it, but YAML reads it outside that value"

	switch p := props.(type) {
	case *ast.TagNode:
		at = p.Start
		msg = fmt.Sprintf("go-yaml nests the lines after the tag %s in its value, but YAML reads them outside it",
			p.Start.Value)

	case *ast.AnchorNode:
		name, _ := astnode.Name(p.Name)
		at = p.Start
		msg = fmt.Sprintf("go-yaml nests the lines after the anchor &%s in its value, but YAML reads them outside it",
			name)
	}

	return &syntaxError{err: yamlerrors.ErrSyntax(msg, at), sentinel: ErrMisnested}
}
