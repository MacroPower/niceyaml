package matcher

import (
	"context"
	"reflect"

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
// plain. A plain number or bool keeps its spelling, so python: 3.10 gives
// "3.10", but a decode into a string gives "3.1". [Content] compares a
// string with the same text.
//
// Match reads the scalar after its tag converts it, so !!binary aGk= gives
// "hi". To test the text as the document writes it, use
// [niceyaml.Node.Scalar] in a [Func].
//
// Nulls, mappings, and sequences do not hold text, so they do not match,
// and neither does a document without the path. Match does not call match
// for them. When a rule of [niceyaml.WithTypeRules] decodes the string
// type, Match calls match with the string that the rule gives, also for a
// mapping or a sequence.
//
// The path resolves as it does for [Content]. Match returns the errors of
// a path and of a context that [Content] returns, and it refuses the
// documents that [Content] refuses for their aliases.
//
// The Matcher describes itself through [Describer] as `$.apiVersion passes
// a text test`. The description does not say what match tests, so use
// [Described] to name the test.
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
	ruled := decodesByRule(node, reflect.TypeFor[string]())

	decoded, err := decodeScalar[string](ctx, node, ruled)
	if declines(err) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if ruled {
		return m.match(decoded), nil
	}

	return m.match(writtenText(node, decoded)), nil
}
