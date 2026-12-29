package reftable

import (
	"slices"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
)

// Table holds the anchors of reference documents by name.
//
// The anchors of the documents of a table hide those of the tables it
// reads, and a later table among those hides an earlier one. Within the
// documents, the last anchor of a name in the text wins, even one after
// the alias that reads it. An anchor inside another anchor comes after it
// in the text. In a document, the rule decides each alias that does not
// follow an anchor of its name. It also decides every alias inside a
// reference document, wherever a decode reads it.
//
// [Table.Weights] weighs an alias by the anchor that the rule picks for
// its name, the anchor that every decode reads for the alias.
//
// The go-yaml decoder reads the trees of a table and does not write to
// them, so the decodes of many goroutines share them. A nil Table does not
// hold any anchors.
//
// Create instances with [New].
type Table struct {
	// The anchors of the documents of the table, the last of each name.
	own map[string]*ast.AnchorNode
	// The tag right above each anchor of own that comes after a tag, as in
	// `!!str &k 5`.
	holders map[*ast.AnchorNode]*ast.TagNode
	// The weights of the anchors that the table holds, as [Table.Weights]
	// returns them.
	weights *aliasing.ReferenceWeights
	// The tables whose anchors those of own hide, in order.
	refs []*Table
}

// New creates a new [*Table] of the anchors under bodies, the bodies of
// documents in order, over the anchors of refs. New skips each nil table
// in refs.
func New(bodies []ast.Node, refs ...*Table) *Table {
	t := &Table{
		own:     map[string]*ast.AnchorNode{},
		holders: map[*ast.AnchorNode]*ast.TagNode{},
		refs:    slices.DeleteFunc(slices.Clone(refs), isNil),
	}
	t.weights = aliasing.NewReferenceWeights(t.Anchor, t.Value)

	// The walk visits the anchors in the order their names appear in the
	// text, so an anchor inside another comes after it. It visits a tag
	// before the anchor right below it.
	for _, body := range bodies {
		astnode.Inspect(body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AnchorNode:
				if name, ok := astnode.Name(n.Name); ok {
					t.own[name] = n
				}

			case *ast.TagNode:
				if anchor, ok := n.Value.(*ast.AnchorNode); ok && !astnode.IsNil(anchor) {
					t.holders[anchor] = n
				}
			}

			return true
		})
	}

	return t
}

// isNil reports whether t is nil.
func isNil(t *Table) bool {
	return t == nil
}

// Anchor returns the anchor the table holds for name, and reports false
// when it does not hold one.
func (t *Table) Anchor(name string) (*ast.AnchorNode, bool) {
	if t == nil {
		return nil, false
	}

	if anchor, ok := t.own[name]; ok {
		return anchor, true
	}

	for _, ref := range slices.Backward(t.refs) {
		if anchor, ok := ref.Anchor(name); ok {
			return anchor, true
		}
	}

	return nil, false
}

// Value returns the node that an alias of name reads in the anchor that
// the table holds for name, as [Table.Anchor] finds it. It reports false
// when the table does not hold one. That node is the tag right above the
// anchor where a tag comes before the anchor, as in `!!str &k 5`. YAML
// puts the tag and the anchor on one node, so the alias reads the tag too,
// as it does where the anchor comes first. For any other anchor, the node
// is the value of the anchor.
func (t *Table) Value(name string) (ast.Node, bool) {
	if t == nil {
		return nil, false
	}

	if anchor, ok := t.own[name]; ok {
		if tag, held := t.holders[anchor]; held {
			return tag, true
		}

		return anchor.Value, true
	}

	for _, ref := range slices.Backward(t.refs) {
		if value, ok := ref.Value(name); ok {
			return value, true
		}
	}

	return nil, false
}

// Weights returns what the alias limit weighs for the anchors that the
// table holds, as [aliasing.ReferenceWeights] describes. An alias under
// one of those anchors reads the anchor that this table holds for its
// name. The weights thus belong to this table and not to a table that it
// reads. Every document that reads the table shares them. The Weights of a
// nil Table are nil.
func (t *Table) Weights() *aliasing.ReferenceWeights {
	if t == nil {
		return nil
	}

	return t.weights
}
