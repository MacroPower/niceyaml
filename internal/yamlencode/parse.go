package yamlencode

import (
	"errors"
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	yamlerrors "go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"go.jacobcolvin.com/niceyaml/tokens"
)

var (
	// The error of a marshaler text that the parser panics on matches
	// errParserPanic.
	errParserPanic = errors.New("parser panicked")

	// ErrDocuments matches the error of a marshaler text that holds more
	// than one document with a node, as [documentBody] describes.
	ErrDocuments = errors.New("marshaler YAML holds more than one document")

	// ErrDirective matches the error of a marshaler text that holds a
	// directive, such as %YAML or %TAG, as [documentBody] describes.
	ErrDirective = errors.New("marshaler YAML holds a directive")
)

// documentBody returns the node of the one document of f, the parse of
// the YAML text of a marshaler, or nil when no document of f holds a node.
// A value is one node, so documentBody returns an error that matches
// [ErrDocuments] when more than one document of f holds a node. Go-yaml's
// encoder writes the first of them and drops the others.
//
// Each directive of a text fails the encode with an error that matches
// [ErrDirective]. The parser reads a directive as the body of a document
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
			name, _ := astnode.Name(n.Name)

			return nil, fmt.Errorf("%w: %%%s at line %d", ErrDirective, name, n.Start.Position.Line)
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

	return body, nil
}

// parseDocument returns the parse of doc, the YAML text of a marshaler.
// It reads doc as a decode of niceyaml reads a text, without its comments.
// The scanner copy in internal/yamlscan tokenizes doc, as
// [tokens.Tokenize] does, and [docparse.ParseWithoutComments] parses the
// tokens with the parser copy in internal/yamlparse. A text of whitespace
// alone does not hold a node, as in a decode. The parse fails with the error of
// the first run of documents that [docparse] refuses. A panic of the
// parser comes back as an error that matches errParserPanic.
//
// The go-yaml parser skips the token group after the value of an anchor
// under a scalar tag that it reserves, such as !!str or !!null. It skips
// that group when the value is a collection or starts on a line below the
// anchor. A decode
// reads the comments of a text, so the parser there skips a comment line
// right after the value, and the decode reads the line below it. So a
// decode reads "p: !!str &k [1]\n# l\nq: 1" as {p: "[1]", q: 1}. Without
// the comments, the parser skips the line of q. So after a parse that
// leaves out a line, parseDocument parses doc again with the comments
// between each such value and the line, as [skippedComments] finds them.
// It does so until the parser reads each line or no such comment is left.
// The parser skips a comment in place of the line. A line comment on the
// line of the value does not take the place of the line, so in
// "p: !!str &k [1] # c\n# l\nq: 1" the parser skips "# l". The parse
// does not read any other comment, and parseDocument then removes each
// comment from the tree. When the parser still leaves out a line, the
// parse fails with the error of [droppedError], as a decode fails. So
// parseDocument refuses "p: !!str &k [1]\nq: 1".
func parseDocument(doc []byte) (*ast.File, error) {
	tks := tokens.Tokenize(string(doc))
	if len(tks) == 1 && tokens.IsPlaceholder(tks[0]) {
		tks = nil
	}

	// The comments that the parse reads.
	read := map[*token.Token]bool{}

	for {
		f, err := parseTokens(tks, read)
		if err != nil {
			return nil, err
		}

		tag, left, added := skippedComments(f, tks, read)
		if tag == nil {
			if len(read) > 0 {
				for _, doc := range f.Docs {
					ast.Walk(commentDropper{}, doc)
				}
			}

			return f, nil
		}

		if !added {
			return nil, droppedError(tag, left)
		}
	}
}

// parseTokens returns the parse of tks with only the comments in read, as
// [docparse.ParseSomeComments] parses them, or the error of the parse.
// Without a comment in read, it parses tks as
// [docparse.ParseWithoutComments] does.
func parseTokens(tks token.Tokens, read map[*token.Token]bool) (*ast.File, error) {
	var r *docparse.Result

	if len(read) == 0 {
		r = docparse.ParseWithoutComments(tks)
	} else {
		r = docparse.ParseSomeComments(tks, func(tk *token.Token) bool { return read[tk] })
	}

	if len(r.Failures) > 0 {
		failure := r.Failures[0]
		if failure.Err != nil {
			return nil, failure.Err //nolint:wrapcheck // The encoder names the cause.
		}

		return nil, fmt.Errorf("%w: %v", errParserPanic, failure.Panic)
	}

	return r.File, nil
}

// skippedComments adds comments of tks to read. For each tag of f where
// the parse of f leaves out a token, as [astnode.Dropped] finds them, it
// adds each comment between the value of the tag and that token that
// read does not hold yet. The tokens tks are those of the text that f
// parsed from. It returns the first such tag and token, or nil when the
// parse does not leave out any token. It also reports whether it added a
// comment to read.
func skippedComments(
	f *ast.File,
	tks token.Tokens,
	read map[*token.Token]bool,
) (*ast.TagNode, *token.Token, bool) {
	var (
		first *ast.TagNode
		left  *token.Token
		added bool
	)

	for _, doc := range f.Docs {
		astnode.Dropped(doc.Body, tks, func(tag *ast.TagNode, tk *token.Token) bool {
			if first == nil {
				first, left = tag, tk
			}

			end := astnode.ExtentOf(tag, false).Hi

			// A decode reads each comment between the value and the token.
			for _, c := range tks {
				off := c.Position.Offset
				if c.Type != token.CommentType || off <= end || off >= tk.Position.Offset || read[c] {
					continue
				}

				read[c] = true
				added = true
			}

			return true
		})
	}

	return first, left, added
}

// droppedError returns the syntax error of tk, a token after the value of
// tag that the parser leaves out. The error binds at the tag and names the
// line of tk, as the error of a decode does.
func droppedError(tag *ast.TagNode, tk *token.Token) error {
	msg := fmt.Sprintf("go-yaml leaves out line %d after the value of the tag %s, but YAML reads it",
		tk.Position.Line, tag.Start.Value)

	return yamlerrors.ErrSyntax(msg, tag.Start)
}

// commentDropper is an [ast.Visitor] that removes each comment of a tree.
type commentDropper struct{}

// Visit implements [ast.Visitor].
func (d commentDropper) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case nil, *ast.CommentGroupNode, *ast.CommentNode:
		return nil
	case *ast.MappingNode:
		n.FootComment = nil
	case *ast.MappingValueNode:
		n.FootComment = nil
	case *ast.SequenceNode:
		n.FootComment = nil
		n.ValueHeadComments = nil

	default:
	}

	_ = node.SetComment(nil) //nolint:errcheck // A node of go-yaml takes any comment.

	return d
}
