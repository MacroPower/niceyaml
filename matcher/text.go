package matcher

import (
	"context"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/paths"
)

// textMatcher matches documents by the text of a single YAML scalar.
type textMatcher struct {
	match func(text string) bool
	path  paths.Path
}

// Text creates a new [Matcher] that matches documents whose scalar at path
// holds text that match accepts.
//
// Match calls match with the string that the scalar holds, quoted or
// plain. A plain number or bool keeps its spelling, so swagger: 2.0 gives
// "2.0" and python: 3.10 gives "3.10". A decode into a string gives "2"
// and "3.1" instead. A quoted scalar gives the characters that its escapes
// name, so "a\tb" gives a tab between its letters. A block scalar gives
// its lines with the line breaks that its header keeps, so a `|` scalar
// that holds 1.10 gives "1.10\n". A tag that makes a quoted scalar a
// number or a bool respells it, so !!float "1.10" gives "1.1".
//
// Nulls, mappings, and sequences do not hold text, so they do not match,
// and Match does not call match for them. The same goes for a document
// without the path. The path resolves as it does for [Content]. Match
// returns an error where [Content] does, and it refuses the documents that
// [Content] refuses for their aliases.
//
// [niceyaml.Node.Scalar] returns the text of a scalar as the document
// writes it, and the text that Match passes differs from it in two ways.
// First, Match reads a scalar after a tag converts it, plain or quoted.
// Such a tag can respell the text, so !!float "1.10" gives "1.1" here and
// "1.10" from Scalar, and !!binary aGk= gives "hi" here and "aGk=" from
// Scalar. Such a tag can also keep the scalar from matching, as
// !!timestamp 2001-12-14 does, but Scalar returns "2001-12-14". Second, a
// written null such as ~ does not match, but Scalar returns its text.
// Match reads the text that [Content] compares a string with, so the two
// matchers read one text.
//
// The Matcher describes itself as `$.apiVersion passes a text test`,
// through [Describer]. That description is the reason that
// [go.jacobcolvin.com/niceyaml/schema.When] gives when it declines.
// [Described] words the test itself.
//
// Text panics if match is nil.
//
//	// Matches apiVersion: apps/v1 and apiVersion: apps/v1beta1.
//	matcher.Text(paths.Doc().Child("apiVersion"), func(text string) bool {
//	    return strings.HasPrefix(text, "apps/")
//	})
//
//	// Matches swagger: 2.0 and swagger: "2.0".
//	matcher.Text(paths.Doc().Child("swagger"), func(text string) bool {
//	    return strings.HasPrefix(text, "2.")
//	})
func Text(path paths.Path, match func(text string) bool) Matcher {
	if match == nil {
		panic("matcher.Text: match is nil")
	}

	return &textMatcher{path: path, match: match}
}

// Describe implements [Describer].
func (m *textMatcher) Describe() string {
	return m.path.String() + " passes a text test"
}

// Match implements [Matcher].
func (m *textMatcher) Match(ctx context.Context, doc *niceyaml.Node) (bool, error) {
	node, raw, err := readScalar(ctx, doc, m.path)
	if err != nil || raw == nil {
		return false, err
	}

	// A decode that fails means that the node does not hold text, as a
	// mapping or a sequence does not. The matcher reports such a node as a
	// no rather than a failure.
	decoded, err := decodeScalar[string](ctx, node)
	if declines(err) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return m.match(writtenText(node, decoded)), nil
}
