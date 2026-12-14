package yamlencode

import (
	"errors"
	"fmt"
	"slices"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	yamlerrors "go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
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

	// ErrDropped matches the error of a marshaler text in which the parser
	// leaves out a line, as [droppedError] describes.
	ErrDropped = errors.New("the parser leaves out a line of marshaler YAML")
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
// than YAML reads it matches [ErrMisnested], and the error of a line
// that it leaves out matches [ErrDropped]. The error of a second key of a
// single pair of a flow sequence matches [docparse.ErrFlowPair]. Each such
// error but the panic, the error of more than one document, and the error
// of a text without a node unwraps to the [*yaml.SyntaxError] of the
// refusal or holds the directive. Each other error is the syntax error of
// the parse.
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
// parser comes back as an error that matches [ErrParserPanic].
//
// The go-yaml parser skips the token group after the value of an anchor
// under a scalar tag that it reserves, such as !!str or !!null. It skips
// that group when the value is a collection or starts on a line below the
// anchor. A decode reads the comments of a text, so the parser there
// skips a comment line right after the value, and the decode reads the
// line below it. So a decode reads "p: !!int &k\n  4\n# l\nq: 1" as
// {p: 4, q: 1}. Without the comments, the parser skips the line of q.
// So after a parse that leaves out a line, parseDocument parses doc again
// with the comments between each such value and the line, as
// [skippedComments] finds them. It does so until the parser reads each
// line or no such comment is left.
//
// Before a sequence entry, the skip takes the "-" of the entry, and the
// parse fails. So after a parse that fails, parseDocument parses doc
// again with the comments right after the value of each anchor under such
// a tag that has a value, as [failedComments] finds them. It reads
// "- !!int &k\n  4\n# c\n- 2" as [4, 2], as a decode reads it.
//
// The parser skips a comment in place of the line. A line comment on the
// line of the value does not take the place of the line, so in
// "p: !!str &k [1] # c\n# l\nq: 1" the parser skips "# l". The parse
// reads only the comments that skippedComments and failedComments add.
// When the parser still leaves out a line, the parse fails with the error
// of [droppedError], as a decode fails. So parseDocument refuses
// "p: !!str &k [1]\nq: 1". When a parse fails and the parse with each
// comment fails too, parseDocument returns the error of the parse with
// each comment, which is the error of a decode. So it refuses
// "- !!str &k [1]\n- 2". When a parse fails after failedComments adds no
// comment, parseDocument returns the error of that parse.
//
// The tree of a successful parse keeps each comment that the parser
// skipped in place of a line, as [keepSkipped] places it. Each other
// comment leaves the tree. So the printer writes
// "p: !!int &k\n  4\n# l\nq: 1" as "p: !!int &k 4\n# l\nq: 1", with its
// comment line, and a decode of the output reads the same value.
//
// The go-yaml parser also nests the lines after a tag or an anchor on an
// empty value in that value, where YAML reads them outside it. A decode
// refuses such a text, so parseDocument fails with the error of
// [misnestError] for it, as in "a: !t\nb: 1" and "- k: !!str &e\n- 2".
// That error comes ahead of the error of a line that the parse leaves
// out, as in a decode.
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
			added, decodeErr := failedComments(tks, read)
			if decodeErr != nil {
				return nil, decodeErr
			}

			if !added {
				return nil, err
			}

			continue
		}

		tag, left, added := skippedComments(f, tks, read)
		if tag != nil && added {
			continue
		}

		// A decode refuses a misnested line ahead of a line that the
		// parse leaves out.
		err = misnestError(f)
		if err != nil {
			return nil, err
		}

		if tag != nil {
			return nil, droppedError(tag, left)
		}

		if len(read) > 0 {
			keepSkipped(f, tks, read)
		}

		return f, nil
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

// failedComments adds comments of tks to read after a parse of tks that
// fails, and it reports whether it added one. It parses tks with each
// comment, as a decode does. For each tag of that parse that
// [astnode.SkipTags] returns, it adds each comment between the value of
// the tag and the next token that is not a comment, when read does not
// hold the comment yet. It adds the comments after every such tag, also
// after a tag where the parser does not skip a group. It leaves out a tag
// whose anchor does not have a value, as [emptyAnchor] finds it. The
// parse with those comments then reads each of them as a decode does.
//
// The skip of a token that the parse needs makes the parse fail, as the
// skip of the "-" of the next entry does in "- !!str &k [1]\n- 2". A
// decode reads the comments of "- !!str &k [1]\n# c\n- 2", so the parser
// skips "# c" there and reads "- 2".
//
// When the parse with each comment fails too, failedComments adds nothing
// and returns the error of that parse, which is the error of a decode.
func failedComments(tks token.Tokens, read map[*token.Token]bool) (bool, error) {
	r := docparse.Parse(tks)

	err := failureErr(r)
	if err != nil {
		return false, err
	}

	added := false

	for _, doc := range r.File.Docs {
		for _, tag := range astnode.SkipTags(doc.Body) {
			end := astnode.ExtentOf(tag, false)
			if !end.OK || emptyAnchor(tag) {
				continue
			}

			// The scan starts at the first token after the value, so the
			// cost of each tag does not grow with the tokens before it.
			i, _ := slices.BinarySearchFunc(tks, end.Hi+1, func(tk *token.Token, off int) int {
				return tokenOffset(tk) - off
			})

			for _, c := range tks[i:] {
				if c.Type != token.CommentType {
					break
				}

				if !read[c] {
					read[c] = true
					added = true
				}
			}
		}
	}

	return added, nil
}

// emptyAnchor reports whether the anchor of tag, a tag that
// [astnode.SkipTags] returns, has a null that the parse made up in place
// of a value. The text does not hold a value after such an anchor, so the
// parser takes a comment after it as its value. The printer writes the
// anchor without the comment, and a decode of the output reads the line
// after the anchor inside its value.
func emptyAnchor(tag *ast.TagNode) bool {
	anchor, ok := tag.Value.(*ast.AnchorNode)
	if !ok {
		return false
	}

	null, ok := anchor.Value.(*ast.NullNode)

	return ok && null.Token != nil && null.Token.Type == token.ImplicitNullType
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
			// The tokens tks run in the order of their offsets. So the
			// loop starts at the first token after the value and stops
			// at the token. A scan of all of tks for each tag takes time
			// that grows with the square of the tags.
			i, _ := slices.BinarySearchFunc(tks, end+1, func(c *token.Token, off int) int {
				return c.Position.Offset - off
			})

			for _, c := range tks[i:] {
				if c.Position.Offset >= tk.Position.Offset {
					break
				}

				if c.Type != token.CommentType || read[c] {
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

// droppedError returns the syntax error of tk, a token after the value of
// tag that the parser leaves out. The error binds at the tag and names the
// line of tk, as the error of a decode does. The error matches
// [ErrDropped].
func droppedError(tag *ast.TagNode, tk *token.Token) error {
	msg := fmt.Sprintf("go-yaml leaves out line %d after the value of the tag %s, but YAML reads it",
		tk.Position.Line, tag.Start.Value)

	return &syntaxError{err: yamlerrors.ErrSyntax(msg, tag.Start), sentinel: ErrDropped}
}

// keepSkipped removes each comment of f, the parse of tks with the
// comments in read, except the comments that the parser skipped in place
// of a line. The parser skips a comment of read that the tree of f does
// not hold. Each run of such comments goes back into the tree as the head
// comment of the node that starts at the next token of tks that is not a
// comment. That node is an entry of a block sequence or of a block
// mapping, so the printer writes the comments on the lines between the
// skipped group and that node, and a decode of the output skips them in
// place of the node. A run without such a node leaves the tree.
func keepSkipped(f *ast.File, tks token.Tokens, read map[*token.Token]bool) {
	// The parse reads copies of the tokens of tks, so the comments of the
	// tree are known by their offsets.
	held := map[int]bool{}

	hold := func(g *ast.CommentGroupNode) {
		if g == nil {
			return
		}

		for _, line := range g.Comments {
			held[tokenOffset(line.Token)] = true
		}
	}

	// A walk does not visit the foot comments and the head comments of the
	// entries of a sequence, so those come from their nodes.
	for _, doc := range f.Docs {
		astnode.Inspect(doc, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CommentGroupNode:
				hold(n)
			case *ast.CommentNode:
				held[tokenOffset(n.Token)] = true
			case *ast.MappingNode:
				hold(n.FootComment)
			case *ast.MappingValueNode:
				hold(n.FootComment)
			case *ast.SequenceNode:
				hold(n.FootComment)

				for _, g := range n.ValueHeadComments {
					hold(g)
				}
			}

			return true
		})

		ast.Walk(commentDropper{}, doc)
	}

	// The runs of skipped comments, keyed by the offset of the token after
	// each run.
	runs := map[int][]*token.Token{}

	var run []*token.Token

	for _, tk := range tks {
		if tk.Type == token.CommentType {
			if read[tk] && !held[tokenOffset(tk)] {
				run = append(run, tk)
			}

			continue
		}

		if len(run) > 0 && tk.Position != nil {
			runs[tk.Position.Offset] = run
		}

		run = nil
	}

	if len(runs) == 0 {
		return
	}

	for _, doc := range f.Docs {
		astnode.Inspect(doc, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SequenceNode:
				keepEntryComments(n, runs)
			case *ast.MappingNode:
				keepKeyComments(n, runs)
			}

			return true
		})
	}
}

// tokenOffset returns the offset of tk, or -1 for a token without a
// position.
func tokenOffset(tk *token.Token) int {
	if tk == nil || tk.Position == nil {
		return -1
	}

	return tk.Position.Offset
}

// keepKeyComments sets the head comment of each entry of m that starts at
// an offset of runs to the comments of that offset. The printer writes a
// comment inside a flow mapping on the line of the entry, so keepKeyComments
// leaves a flow mapping alone.
func keepKeyComments(m *ast.MappingNode, runs map[int][]*token.Token) {
	if m.IsFlowStyle {
		return
	}

	for _, entry := range m.Values {
		if entry == nil {
			continue
		}

		comments, ok := runs[tokenOffset(astnode.StartToken(entry))]
		if ok {
			_ = entry.SetComment(ast.CommentGroup(comments)) //nolint:errcheck // An entry takes any comment.
		}
	}
}

// keepEntryComments sets the head comment of each entry of seq whose "-"
// starts at an offset of runs to the comments of that offset. It leaves a
// flow sequence alone, as [keepKeyComments] leaves a flow mapping.
func keepEntryComments(seq *ast.SequenceNode, runs map[int][]*token.Token) {
	if seq.IsFlowStyle {
		return
	}

	for i, entry := range seq.Entries {
		if i >= len(seq.Values) || entry == nil || entry.Start == nil || entry.Start.Position == nil {
			continue
		}

		comments, ok := runs[entry.Start.Position.Offset]
		if !ok {
			continue
		}

		if len(seq.ValueHeadComments) != len(seq.Values) {
			seq.ValueHeadComments = make([]*ast.CommentGroupNode, len(seq.Values))
		}

		seq.ValueHeadComments[i] = ast.CommentGroup(comments)
	}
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
