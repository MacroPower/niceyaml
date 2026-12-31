package encoder

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
)

// errNoKey indicates a path step to a key that a mapping does not have.
var errNoKey = errors.New("mapping does not have the key")

// pathComments holds the comments for the node that a YAML path selects.
// Its key holds the path as the caller wrote it in the comment map. An
// error names the entry by its key, because [yaml.Path.String] can spell
// the same path another way, such as "$.a" for "$.'a'".
type pathComments struct {
	key      string
	steps    []pathStep
	comments []positionedComment
}

// pathStep is one step of a YAML path, which moves from a node to the
// nodes under it.
type pathStep struct {
	// Holds the mapping key that a stepKey step selects.
	name string
	// Holds the sequence index that a stepIndex step selects.
	index uint
	kind  stepKind
}

// stepKind names the kind of a [pathStep].
type stepKind int

const (
	// A stepKey step selects the value of a mapping key, as in "$.a".
	stepKey stepKind = iota
	// A stepIndex step selects an item of a sequence, as in "$[0]".
	stepIndex
	// A stepIndexAll step selects every item of a sequence, as in "$[*]".
	stepIndexAll
	// A stepRecursive step selects the values of a key at any depth, as in
	// "$..a".
	stepRecursive
)

// positionedComment holds the lines of one comment and the function that
// puts the comment in its position.
type positionedComment struct {
	set   commentSetter
	texts []string
}

// commentSetter puts comment in one position at target, a node in tree. It
// returns the error of go-yaml when the node cannot hold a comment in that
// position.
type commentSetter func(tree *commentTree, target ast.Node, comment *ast.CommentGroupNode) error

// parseComments parses each key of cm as a YAML path and returns the
// entries of cm in the order of their keys. It leaves out a nil comment,
// which has no text to place. It returns an error that matches
// [ErrComment] for a key that is not a path and for a comment with a
// position that go-yaml does not define. It also returns one for a comment
// text that holds a byte that is not UTF-8 and for a text that holds a
// line break ("\n", "\r", or "\r\n"). It returns one for a text that holds
// a character that YAML does not allow in a text, such as U+0001. The
// comment map alone decides these errors, so they do not depend on the
// document that gets the comments. A text with such a byte, line break, or
// character fails even under a path that the encoder skips, such as a path
// that does not select a node.
func parseComments(cm yaml.CommentMap) ([]pathComments, error) {
	if len(cm) == 0 {
		return nil, nil
	}

	entries := make([]pathComments, 0, len(cm))

	for _, key := range slices.Sorted(maps.Keys(cm)) {
		steps, err := parsePath(key)
		if err != nil {
			return nil, commentError(key, err)
		}

		entry := pathComments{key: key, steps: steps}

		for _, comment := range cm[key] {
			if comment == nil {
				continue
			}

			set, err := positionSetter(comment.Position)
			if err != nil {
				return nil, commentError(key, err)
			}

			for _, text := range comment.Texts {
				// Go-yaml writes a comment text byte for byte, and YAML
				// cannot hold a byte that is not UTF-8.
				b, found := invalidUTF8(text)
				if found {
					return nil, commentError(key, fmt.Errorf("text %q holds the byte %#x, which is not UTF-8", text, b))
				}

				// Go-yaml writes a comment as "#" and its text, so a line
				// break ends the comment, and the rest of the text becomes
				// YAML content.
				if strings.ContainsAny(text, "\r\n") {
					return nil, commentError(key, fmt.Errorf("text %q holds a line break", text))
				}

				// A comment has no escape, so no form of the text can hold
				// a character that YAML does not allow.
				r, found := firstUnprintable(text)
				if found {
					return nil, commentError(
						key,
						fmt.Errorf("text %q holds %U, which YAML does not allow in a comment", text, r),
					)
				}
			}

			entry.comments = append(entry.comments, positionedComment{set: set, texts: comment.Texts})
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

// positionSetter returns the function that puts a comment in position. It
// returns [yaml.ErrUnknownCommentPositionType] for a position that go-yaml
// does not define.
func positionSetter(position yaml.CommentPosition) (commentSetter, error) {
	switch position {
	case yaml.CommentHeadPosition:
		return setHeadComment, nil
	case yaml.CommentLinePosition:
		return setLineComment, nil
	case yaml.CommentFootPosition:
		return setFootComment, nil
	default:
		return nil, yaml.ErrUnknownCommentPositionType
	}
}

// parsePath parses key as a YAML path and returns its steps. It returns
// the error of [checkPath] for a key that is not a path. It also returns
// an error that wraps [yaml.ErrInvalidPathString] for an empty key and for
// a key that ends inside an index, such as "$.a[0". The go-yaml parser
// converts an empty key to a path that does not have a root. That path
// panics when it selects a node. Like the go-yaml parser, checkPath panics
// on a key that ends inside an index, because it reads past the end of the
// key.
func parsePath(key string) (_ []pathStep, err error) {
	if key == "" {
		return nil, fmt.Errorf("required '$' character at first: %w", yaml.ErrInvalidPathString)
	}

	defer func() {
		if recover() != nil {
			err = fmt.Errorf("unexpected end of YAML Path: %w", yaml.ErrInvalidPathString)
		}
	}()

	err = checkPath(key)
	if err != nil {
		return nil, err
	}

	return pathSteps(key), nil
}

// checkPath returns an error that wraps [yaml.ErrInvalidPathString] for a
// key that is not a YAML path. It copies the checks, the error texts, and
// the error positions of [yaml.PathString], but it does not build a
// [*yaml.Path]. PathString refuses a path with a "\" escape in a quoted
// step before a later step, such as "$.'a\'b'.c". Its reader of a quoted
// step returns the text of the path without the "\". PathString then reads
// the next step from the text with the "\", but at a position in the text
// without it. CheckPath reads the next step from the text that the reader
// returns, so it accepts such a path. A position in an error after an
// escape counts the runes of the text without the "\", as in PathString. A
// key that ends inside an index makes checkPath panic, as it makes
// PathString panic.
func checkPath(key string) error {
	buf := []rune(key)
	cursor := 0
	rooted := false

	for cursor < len(buf) {
		var err error

		switch buf[cursor] {
		case '$':
			rooted = true
			cursor++

		case '.':
			buf, cursor, err = checkPathDot(rooted, buf, cursor)

		case '[':
			cursor, err = checkPathIndex(rooted, buf, cursor)

		default:
			err = fmt.Errorf("invalid path at %d: %w", cursor, yaml.ErrInvalidPathString)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// checkPathRecursive checks the recursive step at cursor in buf, as in
// "$..a", and returns the position after it.
func checkPathRecursive(buf []rune, cursor int) (int, error) {
	cursor += 2 // Skip the ".." characters.
	start := cursor

	for ; cursor < len(buf); cursor++ {
		switch buf[cursor] {
		case '$':
			return 0, fmt.Errorf("specified '$' after '..' character: %w", yaml.ErrInvalidPathString)
		case '*':
			return 0, fmt.Errorf("specified '*' after '..' character: %w", yaml.ErrInvalidPathString)
		case ']':
			return 0, fmt.Errorf("specified ']' after '..' character: %w", yaml.ErrInvalidPathString)
		}

		if buf[cursor] == '.' || buf[cursor] == '[' {
			break
		}
	}

	if start == cursor {
		return 0, fmt.Errorf("not found recursive selector: %w", yaml.ErrInvalidPathString)
	}

	return cursor, nil
}

// checkPathDot checks the step at cursor in buf, which starts with a ".".
// It returns the text to read the rest of the path from and the position
// after the step in that text. The text differs from buf after a quoted
// step with a "\" escape, as [checkQuotedKey] describes.
func checkPathDot(rooted bool, buf []rune, cursor int) ([]rune, int, error) {
	if !rooted {
		return nil, 0, fmt.Errorf("required '$' character at first: %w", yaml.ErrInvalidPathString)
	}

	if cursor+1 < len(buf) && buf[cursor+1] == '.' {
		end, err := checkPathRecursive(buf, cursor)

		return buf, end, err
	}

	cursor++ // Skip the "." character.
	start := cursor

	if cursor < len(buf) && buf[cursor] == '\'' {
		return checkQuotedKey(buf, cursor)
	}

	for ; cursor < len(buf); cursor++ {
		switch buf[cursor] {
		case '$':
			return nil, 0, fmt.Errorf("specified '$' after '.' character: %w", yaml.ErrInvalidPathString)
		case '*':
			return nil, 0, fmt.Errorf("specified '*' after '.' character: %w", yaml.ErrInvalidPathString)
		case ']':
			return nil, 0, fmt.Errorf("specified ']' after '.' character: %w", yaml.ErrInvalidPathString)
		}

		if buf[cursor] == '.' || buf[cursor] == '[' {
			break
		}
	}

	if start == cursor {
		return nil, 0, fmt.Errorf("could not find by empty key: %w", yaml.ErrInvalidPathString)
	}

	return buf, cursor, nil
}

// checkQuotedKey checks the quoted step that starts with the quote at
// cursor in buf, as in "$.'a.b'". It returns a copy of buf without the "\"
// of each escape in the step, and the position after the step in that
// copy.
func checkQuotedKey(buf []rune, cursor int) ([]rune, int, error) {
	cursor++ // Skip the single quote.
	start := cursor
	foundEndDelim := false

	for ; cursor < len(buf); cursor++ {
		if buf[cursor] == '\\' {
			buf = append(append([]rune{}, buf[:cursor]...), buf[cursor+1:]...)

			continue
		}

		if buf[cursor] == '\'' {
			foundEndDelim = true

			break
		}
	}

	if !foundEndDelim {
		return nil, 0, fmt.Errorf("could not find end delimiter for key: %w", yaml.ErrInvalidPathString)
	}

	if start == cursor {
		return nil, 0, fmt.Errorf("could not find by empty key: %w", yaml.ErrInvalidPathString)
	}

	cursor++

	if cursor < len(buf) {
		switch buf[cursor] {
		case '$':
			return nil, 0, fmt.Errorf("specified '$' after '.' character: %w", yaml.ErrInvalidPathString)
		case '*':
			return nil, 0, fmt.Errorf("specified '*' after '.' character: %w", yaml.ErrInvalidPathString)
		case ']':
			return nil, 0, fmt.Errorf("specified ']' after '.' character: %w", yaml.ErrInvalidPathString)
		}
	}

	return buf, cursor, nil
}

// checkPathIndex checks the index step that starts with the "[" at cursor
// in buf, as in "$[0]" or "$[*]", and returns the position after it. It
// panics on an index that buf ends inside, such as "$[0".
func checkPathIndex(rooted bool, buf []rune, cursor int) (int, error) {
	if !rooted {
		return 0, fmt.Errorf("required '$' character at first: %w", yaml.ErrInvalidPathString)
	}

	cursor++ // Skip the "[" character.
	if len(buf) <= cursor {
		return 0, fmt.Errorf("unexpected end of YAML Path: %w", yaml.ErrInvalidPathString)
	}

	c := buf[cursor]
	if c != '*' && (c < '0' || c > '9') {
		return 0, fmt.Errorf("invalid character %q at %d: %w", c, cursor, yaml.ErrInvalidPathString)
	}

	start := cursor

	cursor++
	for cursor < len(buf) && buf[cursor] >= '0' && buf[cursor] <= '9' {
		cursor++
	}

	if buf[cursor] != ']' {
		return 0, fmt.Errorf(
			"invalid character %s at %d: %w", string(buf[cursor]), cursor, yaml.ErrInvalidPathString,
		)
	}

	numOrAll := string(buf[start:cursor])
	if numOrAll == "*" {
		return cursor + 1, nil
	}

	_, err := strconv.ParseInt(numOrAll, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", err, yaml.ErrInvalidPathString)
	}

	return cursor + 1, nil
}

// pathSteps returns the steps of key, a path that [checkPath] accepts. It
// reads key the way checkPath does, so that the steps select the node that
// [yaml.Path.FilterNode] selects. A "$" after an index starts the path
// again, so "$[0]$.a" has the steps of "$.a". A quoted key such as
// "$.'a.b'" holds the text between its quotes, and a "\" in it stands for
// the character after it. FilterNode strips one more pair of single quotes
// from around the text of a key, so this path selects the key a:
//
//	$.'\'a\''
func pathSteps(key string) []pathStep {
	buf := []rune(key)

	// NameEnd returns the position of the first "." or "[" at or after
	// start, or the end of buf.
	nameEnd := func(start int) int {
		for i := start; i < len(buf); i++ {
			if buf[i] == '.' || buf[i] == '[' {
				return i
			}
		}

		return len(buf)
	}

	var steps []pathStep

	for i := 0; i < len(buf); {
		switch {
		case buf[i] == '$':
			steps = steps[:0]
			i++

		case buf[i] == '[':
			end := i + slices.Index(buf[i:], ']')
			text := string(buf[i+1 : end])
			i = end + 1

			if text == "*" {
				steps = append(steps, pathStep{kind: stepIndexAll})
				continue
			}

			// The text parses, because checkPath read it as an int64.
			index, _ := strconv.ParseUint(text, 10, 64) //nolint:errcheck // The text parses.
			steps = append(steps, pathStep{kind: stepIndex, index: uint(index)})

		// Every other step starts with a ".", and checkPath rejects a "."
		// at the end of a path.
		case buf[i+1] == '.':
			i = nameEnd(i + 2)

			steps = append(steps, pathStep{kind: stepRecursive})

		case buf[i+1] == '\'':
			var name []rune

			for i += 2; buf[i] != '\''; i++ {
				if buf[i] == '\\' {
					i++
				}

				name = append(name, buf[i])
			}

			i++

			steps = append(steps, pathStep{kind: stepKey, name: trimQuotes(string(name))})

		default:
			end := nameEnd(i + 1)
			steps = append(steps, pathStep{kind: stepKey, name: string(buf[i+1 : end])})
			i = end
		}
	}

	return steps
}

// trimQuotes returns name without the single quotes around it. It returns
// name as it is when name does not start and end with a single quote.
func trimQuotes(name string) string {
	if len(name) > 1 && name[0] == '\'' && name[len(name)-1] == '\'' {
		return name[1 : len(name)-1]
	}

	return name
}

// commentError returns err, the problem with the comments under key, as an
// error that matches [ErrComment] and names the key.
func commentError(key string, err error) error {
	return fmt.Errorf("%w: %q: %w", ErrComment, key, err)
}

// setComments puts the comments of each entry on the node its path selects
// in the tree under root. An alias key without an anchor in the tree takes
// its name from refs, the reference documents of the encode. SetComments
// skips an entry whose path does not select a node, as
// [commentTree.selectNode] reports it. The head comment of the root goes
// above the root, so setComments returns it and does not put it on a node.
// Comments of the map that reach one slot join there, as
// [commentTree.join] describes. It places most other comments where the
// go-yaml encoder places them for a [yaml.WithComment] map. Go-yaml puts
// the line comment of a flow or empty sequence under a mapping key on the
// key, before the sequence. It fails on the line comment of a sequence at
// the root or as an item of a block sequence. Here each of these sequences
// holds its comment. The printer writes the comment of a block sequence
// above its first item and that of a flow or empty sequence after the "]".
// Go-yaml writes a line comment inside a flow collection, and a foot
// comment inside a flow mapping, before the closing bracket or brace. It
// drops the foot comment of an item of a flow sequence and of a flow or
// empty root sequence. Here each of these comments fails. Go-yaml drops
// the head comment of an item of a flow sequence. Here the head comment of
// the first item of a flow root sequence goes above the sequence, and that
// of any other item fails. Go-yaml writes the head comment of the first
// pair of a flow mapping right after the "{". Here that comment goes above
// a flow root mapping and fails in any other flow mapping. Go-yaml puts
// the line comment of a node with a tag or an anchor on the tag or the
// anchor. The printer does not write it there. Here the scalar or flow
// collection under the tag or the anchor holds it, as [setLineComment]
// describes. Go-yaml puts the line comment of an alias on the alias, and
// the printer does not write it there. Here the name of the alias holds
// it. Go-yaml drops a foot comment at "$" of a root mapping. Here the last
// entry of a block mapping holds it, and the comment fails on a flow or
// empty mapping. Go-yaml writes the head comment at "$" of a flow or empty
// root mapping after the closing brace. It drops that comment of a flow
// root sequence and panics on that of an empty root sequence. A head
// comment at "$" of a root mapping and the line comment there replace each
// other, and so do the head comments at "$" and "$[0]" of a block root
// sequence. Here each of these head comments goes above the collection.
// Go-yaml fails on a head comment at "$" of a root scalar or of a root
// under a tag or an anchor. Here that comment goes above the root. Each of
// these returns an error that matches [ErrComment] and wraps the error of
// go-yaml:
//
//   - A comment that its node cannot hold, such as a line comment or a
//     foot comment inside a flow collection.
//   - A path that go-yaml cannot follow past a mapping key it cannot read.
//   - A path that names a group of nodes, which has a recursive step or a
//     step after "[*]".
func setComments(
	root ast.Node, entries []pathComments, refs []*niceyaml.Source,
) (*ast.CommentGroupNode, error) {
	if len(entries) == 0 || root == nil {
		return nil, nil //nolint:nilnil // A nil head comment means that no comment goes above the text.
	}

	tree := newCommentTree(root, refs)

	for _, entry := range entries {
		target, err := tree.selectNode(root, entry.steps)
		if errors.Is(err, errNoKey) || errors.Is(err, yaml.ErrInvalidQuery) {
			continue
		}

		if err != nil {
			return nil, commentError(entry.key, err)
		}

		// A group of nodes is a sequence that the tree does not hold, so
		// each setter returns its error for the position.
		for _, comment := range entry.comments {
			tokens := make([]*token.Token, 0, len(comment.texts))
			for _, text := range comment.texts {
				tokens = append(tokens, token.New(text, text, nil))
			}

			err = comment.set(tree, target, ast.CommentGroup(tokens))
			if err != nil {
				return nil, commentError(entry.key, err)
			}
		}
	}

	return tree.head, nil
}

// setHeadComment puts comment on the line above target. It puts each head
// comment of the root in the tree before it looks at the parent of target.
// The encoder writes that comment above the rendered text. The root can be
// a mapping, a sequence, a scalar, or a node under a tag or an anchor. The
// printer writes the comment of a scalar after the value, and it writes
// that of a flow or empty mapping after the closing brace. It does not
// write a comment above the "[" of a flow or empty sequence, and the
// document node does not write a comment. The head comment of the first
// pair of a flow root mapping goes above the mapping. The first pair of
// any other flow mapping cannot hold a head comment, so setHeadComment
// returns [yaml.ErrUnsupportedHeadPositionType] for that mapping. The head
// comment of the first item of a flow root sequence goes above the
// sequence, as that of the root does. Any other item of a flow sequence
// cannot hold a head comment, so setHeadComment returns
// [yaml.ErrUnsupportedHeadPositionType] for that sequence.
func setHeadComment(tree *commentTree, target ast.Node, comment *ast.CommentGroupNode) error {
	// The root is its own parent, and selectNode returns the root sequence
	// for both "$" and "$[*]".
	if target == tree.root {
		tree.head = tree.join(tree.head, comment)

		return nil
	}

	switch parent := tree.parent(target).(type) {
	case *ast.MappingValueNode:
		// Go-yaml writes the head comment of the first pair of a flow
		// mapping right after the "{". The encoder writes it above a flow
		// root mapping, and no other flow mapping has a line above its
		// "{".
		if m, ok := tree.parent(parent).(*ast.MappingNode); ok && m.IsFlowStyle && m.Values[0] == parent {
			if m == tree.root {
				tree.head = tree.join(tree.head, comment)

				return nil
			}

			return yaml.ErrUnsupportedHeadPositionType(m) //nolint:wrapcheck // Return the original error.
		}

		return tree.setNodeComment(parent, comment)

	case *ast.SequenceNode:
		// The encoder writes the head comment of the first item of a flow
		// root sequence above the sequence, as it does that of the root.
		if parent == tree.root && parent.IsFlowStyle && slices.Index(parent.Values, target) == 0 {
			tree.head = tree.join(tree.head, comment)

			return nil
		}

		// Go-yaml writes a flow sequence on one line and drops the head
		// comments of its items.
		if parent.IsFlowStyle {
			return yaml.ErrUnsupportedHeadPositionType(parent) //nolint:wrapcheck // Return the original error.
		}

		// Every other sequence holds target as an item.
		if len(parent.ValueHeadComments) == 0 {
			parent.ValueHeadComments = make([]*ast.CommentGroupNode, len(parent.Values))
		}

		i := slices.Index(parent.Values, target)
		parent.ValueHeadComments[i] = tree.join(parent.ValueHeadComments[i], comment)

		return nil

	default:
		return yaml.ErrUnsupportedHeadPositionType(tree.root) //nolint:wrapcheck // Return the original error.
	}
}

// setLineComment puts comment at the end of the line that target starts
// on. Mapping entries and sequences do not have lines of their own, so
// setLineComment puts the comment of each one on its parent. A root block
// mapping has no line of its own. The printer writes its comment above the
// first entry. The exceptions are a sequence at the root or as an item of
// a block sequence, and a flow or empty sequence under a mapping key. Such
// a sequence holds the comment itself. The printer writes the comment of a
// block sequence above its first item and that of a flow or empty sequence
// after the "]". A target inside a flow mapping or a flow sequence cannot
// hold a line comment, so setLineComment returns
// [yaml.ErrUnsupportedLinePositionType] for that flow collection. The node
// under the tags and anchors of a target holds the comment of the target,
// as [setPropertyLineComment] describes. The name of an alias holds the
// comment of the alias.
func setLineComment(tree *commentTree, target ast.Node, comment *ast.CommentGroupNode) error {
	// The printer writes a flow collection on one line and writes the line
	// comment of a node inside it before the closing bracket or brace. The
	// comment turns the rest of the line, that bracket or brace too, into
	// comment text.
	if flow := tree.flowAncestor(target); flow != nil {
		return yaml.ErrUnsupportedLinePositionType(flow) //nolint:wrapcheck // Return the original error.
	}

	if value, ok := propertyValue(target); ok {
		return setPropertyLineComment(tree, value, comment)
	}

	switch t := target.(type) {
	case *ast.MappingValueNode, *ast.SequenceNode:
	// The printer writes an alias as `*` and the name of its anchor, and
	// it does not write the comment of the alias. It writes the comment of
	// the name after the name, as in `k: *x # c`.
	case *ast.AliasNode:
		return tree.setNodeComment(t.Value, comment)
	default:
		return tree.setNodeComment(target, comment)
	}

	switch parent := tree.parent(target).(type) {
	case *ast.MappingValueNode:
		// The printer writes a flow sequence on the line of its key, after
		// the comment of the key. A comment there turns the rest of the
		// line, the sequence too, into comment text. The sequence thus
		// holds the comment, and the printer writes it after the "]". The
		// printer writes an empty sequence as "[]" in any style.
		if seq, ok := target.(*ast.SequenceNode); ok && (seq.IsFlowStyle || len(seq.Values) == 0) {
			return tree.setNodeComment(seq, comment)
		}

		return tree.setNodeComment(parent.Key, comment)

	case *ast.SequenceNode:
		// The root is its own parent, and the parent of an item is its
		// sequence. The printer writes the comment of a block sequence
		// above its first item, as it does for a block mapping. It writes
		// that of a flow or empty sequence after the "]".
		if seq, ok := target.(*ast.SequenceNode); ok {
			return tree.setNodeComment(seq, comment)
		}

		return yaml.ErrUnsupportedLinePositionType(parent) //nolint:wrapcheck // Return the original error.

	case nil:
		return yaml.ErrUnsupportedLinePositionType(tree.root) //nolint:wrapcheck // Return the original error.
	default:
		return yaml.ErrUnsupportedLinePositionType(parent) //nolint:wrapcheck // Return the original error.
	}
}

// propertyValue returns the value under the tags and anchors of node. It
// reports false when node has neither a tag nor an anchor.
func propertyValue(node ast.Node) (ast.Node, bool) {
	value := node

	for {
		switch n := value.(type) {
		case *ast.TagNode:
			value = n.Value

			continue

		case *ast.AnchorNode:
			value = n.Value

			continue
		}

		return value, value != node
	}
}

// setPropertyLineComment puts comment at the end of the line of a node
// with a tag or an anchor. Value is the node under the tags and anchors,
// as [propertyValue] returns it. A go-yaml path selects the tag or the
// anchor and does not step to the value. The printer does not write the
// comment of a tag or an anchor. It writes the comment of a scalar or a
// flow collection after the value, so value holds the comment, as in `k:
// !!str x # c`. The printer writes a block collection on the lines after
// its tag or anchor, and no node holds a comment after either. For a block
// collection, setPropertyLineComment drops the comment and returns nil, as
// [yaml.WithComment] does.
func setPropertyLineComment(tree *commentTree, value ast.Node, comment *ast.CommentGroupNode) error {
	// The printer writes an empty collection as `[]` or `{}` even when its
	// node is not in flow style, and the comment follows the brackets.
	switch v := value.(type) {
	case nil, *ast.MappingValueNode:
		return nil
	case *ast.MappingNode:
		if !v.IsFlowStyle && len(v.Values) > 0 {
			return nil
		}

	case *ast.SequenceNode:
		if !v.IsFlowStyle && len(v.Values) > 0 {
			return nil
		}
	}

	return tree.setNodeComment(value, comment)
}

// commentTree holds the parent of each node in the tree under root. A
// comment setter then finds a parent without a walk of the whole tree.
// [ast.Parent] walks the tree from root on each call. So with it, a
// comment map with an entry for each node takes time that grows with the
// square of the size of the tree.
//
// Create instances with [newCommentTree].
type commentTree struct {
	root ast.Node
	// Holds the head comment of the root, which goes above the rendered
	// text.
	head *ast.CommentGroupNode
	// Holds each comment group that a setter put in a slot during the
	// encode, so that a later comment in that slot joins the group.
	placed  map[*ast.CommentGroupNode]struct{}
	parents map[ast.Node]ast.Node
	keys    map[*ast.MappingNode]*mappingKeys
	names   *keyNames
}

// mappingKeys holds the keys of a mapping as [yaml.Path.FilterNode] reads
// them, except for the keys that [namedByDecode] reports. Those keys take
// the names that a [keyNames] gives them. A path step then finds its key
// without a comparison against each key of the mapping. FilterNode
// compares the keys in order and returns the error of the first key that
// it cannot read. The keys after that key thus never select a value.
//
// Create instances with [newMappingKeys].
type mappingKeys struct {
	// Holds the first entry of each key before the first key that
	// FilterNode cannot read.
	values map[string]*ast.MappingValueNode
	// Holds the error of the first key that FilterNode cannot read.
	err error
}

// newMappingKeys creates new [mappingKeys] for mapping. FilterNode reads
// the text of the first token of each key. It unquotes a text that starts
// with a double quote. It strips the single quotes from around a text that
// starts and ends with one. The first token of a key that [namedByDecode]
// reports is not the text of the key, so names gives the name of such a
// key. NewMappingKeys leaves out a key that names does not name.
func newMappingKeys(mapping *ast.MappingNode, names *keyNames) *mappingKeys {
	keys := &mappingKeys{values: make(map[string]*ast.MappingValueNode, len(mapping.Values))}

	for _, value := range mapping.Values {
		key := value.Key.GetToken().Value

		switch {
		case namedByDecode(value.Key):
			name, ok := names.name(value.Key)
			if !ok {
				continue
			}

			key = name

		case strings.HasPrefix(key, `"`):
			unquoted, err := strconv.Unquote(key)
			if err != nil {
				keys.err = err

				return keys
			}

			key = unquoted

		default:
			key = trimQuotes(key)
		}

		if _, ok := keys.values[key]; !ok {
			keys.values[key] = value
		}
	}

	return keys
}

// namedByDecode reports whether the first token of key is a tag, or the
// "&", the "*", or the "?" before the text of the key. FilterNode compares
// a step with that token, so a [keyNames] names such a key instead.
func namedByDecode(key ast.MapKeyNode) bool {
	switch key.(type) {
	case *ast.TagNode, *ast.AnchorNode, *ast.AliasNode, *ast.MappingKeyNode:
		return true
	default:
		return false
	}
}

// keyNames names the keys that [namedByDecode] reports in the tree under
// root. It gives each key the name that a decode into an any value gives
// it, as [niceyaml.Node.YAMLComments] does. It walks the tree to bind the
// aliases only when a caller asks for the first name.
//
// Create instances with [newKeyNames].
type keyNames struct {
	root ast.Node
	// Binds the aliases, or nil before the first name.
	finder *scalarTagFinder
	// Decodes the keys, or nil before the first name.
	keys *mapkey.Keys
	// The reference documents of the encode.
	refs []*niceyaml.Source
}

// newKeyNames creates new [keyNames] for the tree under root, the tree of
// an encode with refs as its reference documents.
func newKeyNames(root ast.Node, refs []*niceyaml.Source) *keyNames {
	return &keyNames{root: root, refs: refs}
}

// name returns the name of key. It reports false for a key that holds a
// collection, also through an alias, and for a key that does not decode.
func (k *keyNames) name(key ast.MapKeyNode) (string, bool) {
	if k.finder == nil {
		k.finder = newScalarTagFinder(k.root, k.refs)
		k.keys = mapkey.NewKeys(k.resolve, nil)
	}

	node := ast.Node(key)
	if explicit, ok := key.(*ast.MappingKeyNode); ok {
		node = explicit.Value
	}

	content, ok := k.finder.content(node)
	if !ok {
		return "", false
	}

	switch c := content.(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		return "", false
	case *ast.MergeKeyNode:
		// A decode merges the value and does not give the key a name.
		return c.Token.Value, true
	}

	return k.keys.Key(key)
}

// resolve returns the node that a decode reads for alias, as
// [mapkey.Resolver] takes it. An alias inside its own anchor reads null.
func (k *keyNames) resolve(alias *ast.AliasNode) (ast.Node, bool) {
	if value, bound := k.finder.bound[alias]; bound && value == nil {
		return ast.Null(alias.Start), true
	}

	return k.finder.target(alias)
}

// value returns the entry of name. It returns the error of the first key
// that FilterNode cannot read when no key before that one is name, and
// [errNoKey] when the mapping does not have name.
func (k *mappingKeys) value(name string) (*ast.MappingValueNode, error) {
	if value, ok := k.values[name]; ok {
		return value, nil
	}

	if k.err != nil {
		return nil, k.err
	}

	return nil, errNoKey
}

// newCommentTree creates a new [commentTree] for the tree under root, the
// tree of an encode with refs as its reference documents. It walks the
// nodes that [ast.Parent] walks, in the same order. It keeps the first
// parent it finds for each node, so [commentTree.parent] returns what
// [ast.Parent] returns. The comments that the setters add do not change
// the parents, because the walk does not step into a comment.
func newCommentTree(root ast.Node, refs []*niceyaml.Source) *commentTree {
	tree := &commentTree{
		root:    root,
		placed:  make(map[*ast.CommentGroupNode]struct{}),
		parents: make(map[ast.Node]ast.Node),
		keys:    make(map[*ast.MappingNode]*mappingKeys),
		names:   newKeyNames(root, refs),
	}
	tree.add(root, root)

	return tree
}

// join returns the comment group that a slot holds after comment goes
// there. Old is the group that the slot holds before. When a setter put
// old there earlier, join appends the comments of comment to old and
// returns old. Each comment of the map that reaches the slot thus keeps
// its texts. Otherwise old is nil or a comment of the value, such as a
// comment line in the YAML of a marshaler. Join then returns comment,
// which replaces old.
func (t *commentTree) join(old, comment *ast.CommentGroupNode) *ast.CommentGroupNode {
	if _, ok := t.placed[old]; ok {
		old.Comments = append(old.Comments, comment.Comments...)

		return old
	}

	t.placed[comment] = struct{}{}

	return comment
}

// setNodeComment puts comment on node, joined with a comment that a setter
// put there earlier, as [commentTree.join] describes.
func (t *commentTree) setNodeComment(node ast.Node, comment *ast.CommentGroupNode) error {
	return node.SetComment(t.join(node.GetComment(), comment)) //nolint:wrapcheck // Return the original error.
}

// add records parent as the parent of node and of the nodes under node
// that the tree does not hold yet.
func (t *commentTree) add(parent, node ast.Node) {
	if node == nil {
		return
	}

	// A node that the walk already reached has its parent and the parents
	// of the nodes under it.
	if _, ok := t.parents[node]; ok {
		return
	}

	t.parents[node] = parent

	switch n := node.(type) {
	case *ast.LiteralNode:
		t.add(n, n.Value)
	case *ast.DirectiveNode:
		t.add(n, n.Name)

		for _, value := range n.Values {
			t.add(n, value)
		}

	case *ast.TagNode:
		t.add(n, n.Value)
	case *ast.DocumentNode:
		t.add(n, n.Body)
	case *ast.MappingNode:
		for _, value := range n.Values {
			t.add(n, value)
		}

	case *ast.MappingKeyNode:
		t.add(n, n.Value)
	case *ast.MappingValueNode:
		t.add(n, n.Key)
		t.add(n, n.Value)

	case *ast.SequenceNode:
		for _, value := range n.Values {
			t.add(n, value)
		}

	case *ast.AnchorNode:
		t.add(n, n.Name)
		t.add(n, n.Value)

	case *ast.AliasNode:
		t.add(n, n.Value)
	}
}

// parent returns the parent of node. The root node is its own parent. It
// returns nil for a node that the tree does not hold.
func (t *commentTree) parent(node ast.Node) ast.Node {
	return t.parents[node]
}

// selectNode returns the node that steps select from node, the node that
// [yaml.Path.FilterNode] returns for the same path. It returns [errNoKey]
// for a key that a mapping does not have, where FilterNode returns a nil
// node. It returns [yaml.ErrInvalidQuery], as FilterNode does, for an
// index past the end of a sequence and for a step into a node of another
// kind. An anchor, a tag, and an alias are nodes of another kind too,
// because a go-yaml path does not step through them. No such path selects
// a node. FilterNode takes the first token of a key with a tag or an
// anchor, of an alias key, and of an explicit key for the name of the key.
// SelectNode takes the name that a [keyNames] gives such a key instead.
//
// A recursive step and a step after "[*]" select a group of nodes. So
// selectNode returns a sequence that it builds and that the tree does not
// hold. A recursive step ends the path, as it does in go-yaml. A step
// after "[*]" goes on into each item of the sequence. When an item returns
// an error other than errNoKey, selectNode returns that error. It returns
// the group otherwise, even when no item has the rest of the path.
//
// For a step past a mapping key that go-yaml cannot read, selectNode
// returns the error of go-yaml, which [mappingKeys] holds. Two kinds of
// key do not unquote. One is a key from a marshaler's YAML, such as '"x'.
// The other is a string key that starts with a double quote and holds a
// line break, under [WithLiteralBlocks]. With that option, go-yaml leaves
// a string key with a line break unquoted, so the token value of the key
// is its raw text. The quoter marks that key as double-quoted and does not
// change its value.
func (t *commentTree) selectNode(node ast.Node, steps []pathStep) (ast.Node, error) {
	for i, step := range steps {
		switch step.kind {
		case stepKey:
			switch n := node.(type) {
			case *ast.MappingNode:
				value, err := t.keysOf(n).value(step.name)
				if err != nil {
					return nil, err
				}

				node = value.Value

			// Go-yaml compares the text of the key of a lone entry with
			// the name as it is.
			case *ast.MappingValueNode:
				name, ok := n.Key.GetToken().Value, true
				if namedByDecode(n.Key) {
					name, ok = t.names.name(n.Key)
				}

				if !ok || name != step.name {
					return nil, errNoKey
				}

				node = n.Value

			default:
				return nil, yaml.ErrInvalidQuery
			}

		case stepIndex:
			seq, ok := node.(*ast.SequenceNode)
			if !ok || step.index >= uint(len(seq.Values)) {
				return nil, yaml.ErrInvalidQuery
			}

			node = seq.Values[step.index]

		case stepIndexAll:
			seq, ok := node.(*ast.SequenceNode)
			if !ok {
				return nil, yaml.ErrInvalidQuery
			}

			rest := steps[i+1:]
			if len(rest) == 0 {
				return seq, nil
			}

			// Go-yaml puts a nil node in the group for an item that does
			// not have a key of the path.
			for _, value := range seq.Values {
				_, err := t.selectNode(value, rest)
				if err != nil && !errors.Is(err, errNoKey) {
					return nil, err
				}
			}

			return newGroup(), nil

		case stepRecursive:
			return newGroup(), nil
		}
	}

	return node, nil
}

// keysOf returns the [mappingKeys] of mapping. It builds them on the first
// call for mapping.
func (t *commentTree) keysOf(mapping *ast.MappingNode) *mappingKeys {
	keys, ok := t.keys[mapping]
	if !ok {
		keys = newMappingKeys(mapping, t.names)
		t.keys[mapping] = keys
	}

	return keys
}

// newGroup creates a new sequence that holds a group of nodes, as go-yaml
// builds for a path that selects one. The tree does not hold it.
func newGroup() *ast.SequenceNode {
	return &ast.SequenceNode{BaseNode: &ast.BaseNode{}}
}

// flowAncestor returns the closest flow mapping or flow sequence that
// holds node. It returns nil when no flow collection holds node. The node
// itself does not count.
func (t *commentTree) flowAncestor(node ast.Node) ast.Node {
	for {
		parent := t.parent(node)
		// The root node is its own parent.
		if parent == nil || parent == node {
			return nil
		}

		switch p := parent.(type) {
		case *ast.MappingNode:
			if p.IsFlowStyle {
				return p
			}

		case *ast.SequenceNode:
			if p.IsFlowStyle {
				return p
			}
		}

		node = parent
	}
}

// setFootComment puts comment on the line below the parent of target. A
// target inside a flow mapping or a flow sequence cannot hold a foot
// comment, so setFootComment returns [yaml.ErrUnsupportedFootPositionType]
// for that flow collection. A flow or empty root sequence cannot hold one
// either, so it returns the error for that sequence. The foot comment of a
// root block mapping goes below its last entry. A flow or empty root
// mapping cannot hold one, so it returns the error for that mapping.
func setFootComment(tree *commentTree, target ast.Node, comment *ast.CommentGroupNode) error {
	// The printer writes a flow collection on one line and writes the foot
	// comment of a node inside it before the closing bracket or brace, or
	// not at all.
	if flow := tree.flowAncestor(target); flow != nil {
		return yaml.ErrUnsupportedFootPositionType(flow) //nolint:wrapcheck // Return the original error.
	}

	switch parent := tree.parent(target).(type) {
	case *ast.MappingValueNode:
		parent.FootComment = tree.join(parent.FootComment, comment)
	case *ast.MappingNode:
		// Only "$" of a root mapping reaches this case, because the root
		// is its own parent. Go-yaml's printer does not write the foot
		// comment of a mapping, so the last entry of a block mapping holds
		// it.
		if parent.IsFlowStyle || len(parent.Values) == 0 {
			return yaml.ErrUnsupportedFootPositionType(parent) //nolint:wrapcheck // Return the original error.
		}

		last := parent.Values[len(parent.Values)-1]
		last.FootComment = tree.join(last.FootComment, comment)

	case *ast.SequenceNode:
		// The root is its own parent, so flowAncestor misses "$" and
		// "$[*]" of a flow root sequence. Go-yaml writes an empty sequence
		// as "[]" and drops its foot comment.
		if parent.IsFlowStyle || len(parent.Values) == 0 {
			return yaml.ErrUnsupportedFootPositionType(parent) //nolint:wrapcheck // Return the original error.
		}

		parent.FootComment = tree.join(parent.FootComment, comment)

	case nil:
		return yaml.ErrUnsupportedFootPositionType(tree.root) //nolint:wrapcheck // Return the original error.
	default:
		return yaml.ErrUnsupportedFootPositionType(parent) //nolint:wrapcheck // Return the original error.
	}

	return nil
}
