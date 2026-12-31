package niceyaml

import (
	"context"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/decodetree"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

// init sets the calls and the options that niceyaml hands to its manifest,
// schema, edit, encoder, and matcher packages, as the package [hook]
// describes.
//
//nolint:gochecknoinits // The hooks do not reach an API, so only init can set them.
func init() {
	hook.Tally = newTally
	hook.Isolate = func(ctx context.Context, w any) context.Context {
		held, _ := w.(*Warnings) //nolint:errcheck // The hook takes a *Warnings.

		return isolate(ctx, held)
	}
	hook.Rewrap = rewrap
	hook.Guard = guard
	hook.ReferenceName = func(n any, name string) (string, bool) {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return node.source.referenceName(name)
	}
	hook.ReferenceValue = func(src any, name string) (ast.Node, bool) {
		s, _ := src.(*Source) //nolint:errcheck // The hook takes a *Source.

		return s.exportedAnchors().Value(name)
	}
	hook.ReferenceError = func(n any) error {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return node.Bind(node.source.referenceErr)
	}
	hook.AliasContent = func(n any, alias *ast.AliasNode) (ast.Node, error) {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return node.doc.aliasContent(alias)
	}
	hook.Content = func(n any, node ast.Node) ast.Node {
		doc, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return doc.doc.content(node)
	}
	hook.Scope = func(n any, path paths.Path, node ast.Node) any {
		doc, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return doc.scoped(path, node)
	}
	hook.OwnDecode = func(ctx context.Context, n any, text string) (any, error) {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return node.source.ownDecode(ctx, text)
	}
	hook.SitePath = func(n any, pos position.Position, key bool) (paths.Path, bool, bool) {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		tk := node.source.lines.TokenAt(pos)
		if tk == nil || tk.Position == nil || node.doc.err != nil {
			return paths.Path{}, false, false
		}

		path, inKey := node.doc.pathIndex().SitePath(node.doc.pathResolver(), tk.Position.Offset, key)

		return path, inKey, true
	}
	hook.Keys = func(n any) *mapkey.Keys {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.

		return node.keyReader()
	}
	hook.LineBreaks = func(src any, read func(string) any) any {
		s, _ := src.(*Source) //nolint:errcheck // The hook takes a *Source.

		return s.lineBreaks.get(func() any { return read(s.Text()) })
	}
	hook.DecodeChanges = func(n any) bool {
		node, _ := n.(*Node) //nolint:errcheck // The hook takes a *Node.
		d := node.doc

		return decodetree.Changes(d.state.Facts(), len(d.node.source.references) > 0)
	}
	hook.AtData = func(shown paths.Path, names []string, key bool) any {
		d := newDataNames(names, key)
		d.shown = shown

		return d.option()
	}
	hook.Replacing = replacing()
	hook.AnyCharacter = SourceOption(func(c *sourceConfig) { c.anyCharacter = true })
	hook.AnyTagHandle = SourceOption(func(c *sourceConfig) { c.anyTagHandle = true })
	hook.Unmarshalers = func(rules any) unmarshaler.Options {
		list, _ := rules.([]TypeRule) //nolint:errcheck // The hook takes a []TypeRule.

		return typeRulesConfig(list).unmarshalers
	}
}

// rewrap returns a copy of err, a binding, with wrap applied to the error
// that err binds, as [hook.Rewrap] describes. For any other err, it
// returns wrap(err).
func rewrap(err error, wrap func(error) error) error {
	x, ok := err.(*SourceError) //nolint:errorlint // The node itself, not a chain search.
	if !ok || x == nil {
		return wrap(err)
	}

	c := &SourceError{
		err:     wrap(x.err),
		locErr:  x.locErr,
		source:  x.source,
		node:    x.node,
		kept:    x.kept,
		keptDoc: x.keptDoc,
		loc:     x.loc,
		end:     x.end,
		ranges:  x.ranges,
		below:   x.below,
		rng:     x.rng,
		adopted: x.adopted,
	}

	if x.free != nil {
		c.free = wrap(x.free)
	}

	return c
}
