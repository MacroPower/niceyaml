package docparse

import (
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/internal/preamble"
	"go.jacobcolvin.com/niceyaml/position"
)

// Document is one YAML document of a parsed file.
type Document struct {
	// Root is the node of the document. For a document that did not parse,
	// it is a stand-in with a nil body.
	Root *ast.DocumentNode
	// Tokens holds the tokens of the whole document.
	Tokens token.Tokens
	// Positioned holds the tokens that carry a position, in the order of
	// their offsets.
	Positioned token.Tokens
	// Span holds the lines the document covers.
	Span position.Span
	// Preamble is the number of tokens at the start of Tokens before the
	// content.
	Preamble int
	// Failure is the index in [Result.Failures] of the run that the
	// document failed in, or -1 for a document that parsed.
	Failure int
}

// Documents returns each YAML document of the file that r holds, in file
// order. It also returns each document that did not parse, because the
// file holds a stand-in for it. The Failure of such a document names its
// run. The argument tks holds the tokens that r parsed, and lines is the
// number of lines that they cover.
//
// The parser cuts some comments and directives into nodes of their own.
// Their tokens join the document below them, or the last document when
// they sit below it.
func (r *Result) Documents(tks token.Tokens, lines int) []Document {
	docs := foldPreambles(r.File.Docs, alignDocumentTokens(r.File, tks, r.standIns), r.standIns)
	liftHeaderComments(docs)
	returnSameLineComments(docs)

	groups := make([]token.Tokens, len(docs))
	for i, doc := range docs {
		groups[i] = doc.Tokens
	}

	spans := documentSpans(groups, lines)

	out := make([]Document, len(docs))

	for i, doc := range docs {
		doc.Span = spans[i]
		doc.Preamble = preamble.Len(doc.Tokens)
		doc.Positioned = slices.DeleteFunc(slices.Clone(doc.Tokens), func(tk *token.Token) bool {
			return tk == nil || tk.Position == nil
		})
		out[i] = *doc
	}

	return out
}

// foldPreambles pairs each document node with its token group. It folds
// each node that [isPreambleNode] reports into the next document as its
// preamble, or into the last document when the node follows it. For a file
// of such nodes alone, it returns one document with the first node as its
// root. A stand-in that carries a failure always gets a document of its
// own, which takes the failure.
func foldPreambles(
	nodes []*ast.DocumentNode,
	groups []token.Tokens,
	standIns map[*ast.DocumentNode]standIn,
) []*Document {
	var (
		docs    []*Document
		pending token.Tokens
	)

	for i, node := range nodes {
		failure := -1
		if in, ok := standIns[node]; ok {
			failure = in.failure
		}

		if failure < 0 && isPreambleNode(node) {
			pending = append(pending, groups[i]...)

			continue
		}

		docs = append(
			docs,
			&Document{Root: node, Tokens: slices.Concat(pending, groups[i]), Failure: failure},
		)
		pending = nil
	}

	switch {
	case len(docs) > 0 && len(pending) > 0:
		last := docs[len(docs)-1]
		last.Tokens = append(last.Tokens, pending...)

	case len(docs) == 0 && len(nodes) > 0:
		docs = append(docs, &Document{Root: nodes[0], Tokens: pending, Failure: -1})
	}

	return docs
}

// liftHeaderComments moves the whole-line comments that close the tokens
// of each document to the front of the document below when that one has a
// "---" header. The parser leaves them with the document above. Without
// the move, a schema directive above a header is not in the preamble of
// the document that it describes.
func liftHeaderComments(docs []*Document) {
	for i := 1; i < len(docs); i++ {
		if docs[i].Root.Start == nil {
			continue
		}

		prev := docs[i-1]

		cut := trailingCommentsStart(prev.Tokens)
		if cut == len(prev.Tokens) {
			continue
		}

		docs[i].Tokens = slices.Concat(prev.Tokens[cut:], docs[i].Tokens)
		prev.Tokens = prev.Tokens[:cut]
	}
}

// returnSameLineComments moves the comments that open the tokens of each
// document back to the document above when they sit on the line of its
// last token. A comment on the line of a "..." marker is one, because it
// starts the token group after the marker. Call returnSameLineComments
// after [liftHeaderComments], which moves only comments on lines of their
// own.
func returnSameLineComments(docs []*Document) {
	for i := 1; i < len(docs); i++ {
		prev, cur := docs[i-1], docs[i]

		// The lexer gives an empty block scalar a token with no text at
		// the position of the token after it. So the last token that holds
		// text sets the line.
		var last *token.Token

		for _, tk := range slices.Backward(prev.Tokens) {
			if tk != nil && tk.Position != nil && strings.Trim(tk.Origin, " \t\r\n") != "" {
				last = tk

				break
			}
		}

		if last == nil {
			continue
		}

		end := textEndLine(last)

		cut := 0
		for cut < len(cur.Tokens) {
			tk := cur.Tokens[cut]
			if tk == nil || tk.Type != token.CommentType || tk.Position == nil || tk.Position.Line != end {
				break
			}

			cut++
		}

		if cut == 0 {
			continue
		}

		prev.Tokens = slices.Concat(prev.Tokens, cur.Tokens[:cut])
		cur.Tokens = cur.Tokens[cut:]
	}
}

// trailingCommentsStart returns the index of the first token in the run of
// comments that closes tks. Each comment of the run sits on a line below
// the last token of any other type that holds text. When the run is empty,
// trailingCommentsStart returns len(tks). It also returns len(tks) when
// that last token is a "---" header, because the comments below a header
// belong to its document. It does the same when tks does not hold such a
// token, or when that token does not have a position.
func trailingCommentsStart(tks token.Tokens) int {
	last := -1

	for i, tk := range tks {
		// The lexer gives an empty block scalar a token with no text at
		// the position of the token after it, which can be a comment.
		if tk.Type != token.CommentType && strings.Trim(tk.Origin, " \t\r\n") != "" {
			last = i
		}
	}

	if last < 0 || tks[last].Type == token.DocumentHeaderType || tks[last].Position == nil {
		return len(tks)
	}

	end := textEndLine(tks[last])
	start := len(tks)

	for i := len(tks) - 1; i > last; i-- {
		if tks[i].Type != token.CommentType || tks[i].Position == nil || tks[i].Position.Line <= end {
			break
		}

		start = i
	}

	return start
}

// textEndLine returns the line where the text of tk ends. The lexer might
// end a token with a line break and the indentation of the next line. The
// text of tk therefore does not include the spaces, tabs, and line breaks
// around it. It includes any other Unicode space, because YAML reads such
// a space as text. The position of tk must not be nil.
func textEndLine(tk *token.Token) int {
	return tk.Position.Line + lineend.CountBreaks(strings.Trim(tk.Origin, " \t\r\n"))
}

// isPreambleNode reports whether node is one that the parser separated
// from the document it belongs to. Such a node does not have a "---"
// header, and its body does not hold a value. A node with a header and a
// body of comments is an explicit empty document, not a preamble.
func isPreambleNode(node *ast.DocumentNode) bool {
	return node.Start == nil && !astnode.HasContent(node.Body)
}

// documentSpans returns the lines that each token group covers in a view
// of total lines. A group runs from the line of its first token to the
// line where the next group starts. The first group runs from the top of
// the view, and the last group runs to the end of the view. An empty group
// after the first gets an empty span at the line where the next group
// starts, or at the end of the view when no group follows it.
func documentSpans(groups []token.Tokens, total int) []position.Span {
	spans := make([]position.Span, len(groups))

	end := total
	for i := len(groups) - 1; i >= 0; i-- {
		start := end
		if len(groups[i]) > 0 {
			start = min(end, max(0, groups[i][0].Position.Line-1))
		}

		spans[i] = position.NewSpan(start, end)
		end = start
	}

	// The lines above the first token of the first group, such as blank
	// lines, do not belong to a later group. The first group takes them,
	// as the last group takes the lines below its last token. A first
	// group without tokens takes them too, so the spans cover every line
	// of the view.
	if len(groups) > 0 {
		spans[0] = position.NewSpan(0, spans[0].End)
	}

	return spans
}

// alignDocumentTokens returns the tokens of each document of file, from
// the groups that [SplitGroups] cuts tks into. It pairs them by offset,
// because the parser and the splitter might disagree on bounds, such as on
// a leading "..." marker.
//
// A document anchors at the offset that [documentOffset] or its stand-in
// gives. It takes the groups that earlier documents did not take, up to
// the group that the next anchored document anchors in. A document that
// anchors in a group that an earlier document took does not get any
// tokens, and neither does a document without an anchor.
func alignDocumentTokens(file *ast.File, tks token.Tokens, standIns map[*ast.DocumentNode]standIn) []token.Tokens {
	var (
		groups []token.Tokens
		starts []int
	)

	for _, group := range SplitGroups(tks) {
		if len(group) == 0 || group[0].Position == nil {
			continue
		}

		groups = append(groups, group)
		starts = append(starts, group[0].Position.Offset)
	}

	anchors := make([]int, len(file.Docs))
	anchored := make([]bool, len(file.Docs))

	for i, doc := range file.Docs {
		if in, ok := standIns[doc]; ok {
			if in.anchor != nil {
				anchors[i], anchored[i] = in.anchor.Position.Offset, true
			}

			continue
		}

		anchors[i], anchored[i] = documentOffset(doc)
	}

	result := make([]token.Tokens, len(file.Docs))

	// The index of the first group that no document has taken yet. A
	// document takes its groups from this index on, so the groups before
	// its anchor join it too.
	next := 0

	for i := range file.Docs {
		if !anchored[i] {
			continue
		}

		// The index of the last group that starts at or before the anchor.
		idx := sort.Search(len(starts), func(j int) bool { return starts[j] > anchors[i] }) - 1
		if idx < 0 {
			continue
		}

		// An earlier document took the group, as for each directive after
		// the first above one header. The splitter cuts only at markers,
		// so all of those directives are in one group. A group that two of
		// their nodes take puts its tokens into the folded document twice.
		if idx < next {
			continue
		}

		idx = min(idx, next)

		// This document takes the groups before the one that the next
		// anchored document starts in. The last anchored document takes
		// the rest.
		end := len(starts)

		for j := i + 1; j < len(file.Docs); j++ {
			if anchored[j] {
				end = sort.Search(len(starts), func(k int) bool { return starts[k] > anchors[j] }) - 1

				break
			}
		}

		next = max(end, idx+1)
		result[i] = slices.Concat(groups[idx:next]...)
	}

	return result
}

// documentOffset returns the offset of the token that anchors doc. That
// token is its header, or the token of its body when it does not have a
// header. The token of a block mapping is its first ":". When doc does not
// have a header or a body, the token is the "..." marker that ends it, as
// for the empty document of a stream of markers alone. The boolean is
// false when doc does not have any of them.
func documentOffset(doc *ast.DocumentNode) (int, bool) {
	if doc.Start != nil && doc.Start.Position != nil {
		return doc.Start.Position.Offset, true
	}

	if doc.Body != nil {
		if tk := doc.Body.GetToken(); tk != nil && tk.Position != nil {
			return tk.Position.Offset, true
		}
	}

	if doc.End != nil && doc.End.Position != nil {
		return doc.End.Position.Offset, true
	}

	return 0, false
}
