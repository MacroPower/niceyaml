package matcher

import (
	"context"
	"errors"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/paths"
)

// existsMatcher matches documents that hold a node at a YAML path.
type existsMatcher struct {
	path paths.Path
}

// Exists creates a new [Matcher] that matches documents that hold a node
// at path, whatever its value. Keys with a null or empty value count as
// present, so `kind:` and `kind: ""` both match. Documents without the
// path do not match. To match a particular value, use [Content].
//
// The path resolves as it does for [Content], and Match returns the errors
// of a path and of a context that [Content] returns.
//
// The Matcher describes itself through [Describer] as `$.kind exists`.
//
//	// Matches documents that have a kind field.
//	matcher.Exists(paths.Doc().Child("kind"))
//
// To require several fields, combine with [All]:
//
//	// Matches Kubernetes manifests (documents with both apiVersion and kind).
//	matcher.All(
//	    matcher.Exists(paths.Doc().Child("apiVersion")),
//	    matcher.Exists(paths.Doc().Child("kind")),
//	)
func Exists(path paths.Path) Matcher {
	return &existsMatcher{path: path}
}

// Describe implements [Describer].
func (m *existsMatcher) Describe() string {
	return m.path.String() + " exists"
}

// Match implements [Matcher].
func (m *existsMatcher) Match(ctx context.Context, doc *niceyaml.Node) (bool, error) {
	err := ctx.Err()
	if err != nil {
		//nolint:wrapcheck // The error of the context is the reason the matcher cannot decide.
		return false, err
	}

	_, err = doc.At(m.path)
	if errors.Is(err, paths.ErrNotFound) {
		return false, nil
	}

	if err != nil {
		//nolint:wrapcheck // The Node binds the error already.
		return false, err
	}

	return true, nil
}
