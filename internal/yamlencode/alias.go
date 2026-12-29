package yamlencode

import (
	"fmt"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
)

// aliasAnchors maps each alias in the YAML of a marshaler to the anchor that
// it reads in that YAML. An alias that no anchor of the YAML precedes maps to
// nil, because it reads an anchor of the document around that YAML.
type aliasAnchors map[*ast.AliasNode]*ast.AnchorNode

// record adds the aliases of node, the YAML of a marshaler.
func (a aliasAnchors) record(node ast.Node) {
	inspectAliases(node, func(alias *ast.AliasNode, anchor *ast.AnchorNode) {
		a[alias] = anchor
	})
}

// check returns an error for the first alias of node, a document, that lost
// the anchor that it reads in the YAML of its marshaler, or nil. The encoder
// leaves out an entry of an inline field when another field has its key, and
// the entry can hold the anchor.
func (a aliasAnchors) check(node ast.Node) error {
	var err error

	inspectAliases(node, func(alias *ast.AliasNode, anchor *ast.AnchorNode) {
		if want := a[alias]; err == nil && want != nil && want != anchor {
			name, _ := astnode.Name(alias.Value)
			err = fmt.Errorf("alias *%s reads an anchor in an entry that another field replaces", name)
		}
	})

	return err
}

// inspectAliases calls f for each alias in node with the last anchor of its
// name before it, or with nil when no such anchor precedes it.
func inspectAliases(node ast.Node, f func(*ast.AliasNode, *ast.AnchorNode)) {
	anchors := make(map[string]*ast.AnchorNode)

	// The walk visits an anchor before its value and a key before its value,
	// which is the order of the text.
	astnode.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AnchorNode:
			if name, ok := astnode.Name(n.Name); ok {
				anchors[name] = n
			}

		case *ast.AliasNode:
			if name, ok := astnode.Name(n.Value); ok {
				f(n, anchors[name])
			}
		}

		return true
	})
}
