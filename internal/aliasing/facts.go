package aliasing

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Facts holds what one walk of a document finds about its anchors and
// aliases.
//
// Create instances with [NewFacts].
type Facts struct {
	// The body of the document, which the counts of the alias limit read.
	body ast.Node
	// The resolver that binds each alias of body to its anchor.
	resolver *paths.Resolver
	// Enclosed holds each alias that lies inside the anchor that it refers
	// to, other than one that a `<<` merge key merges. The decoder reads
	// such an alias as null.
	Enclosed map[*ast.AliasNode]bool
	// The aliases that count as null, as [NewFacts] describes them.
	nulls map[*ast.AliasNode]bool
	// Aliases holds each alias of the document, in document order.
	Aliases []AliasFact
	// Anchors holds each anchor of the document, in document order.
	Anchors []AnchorFact
}

// AliasFact is an alias of a document and the anchor that it refers to.
type AliasFact struct {
	// Node is the alias.
	Node *ast.AliasNode
	// Anchor is the anchor that the resolver binds the alias to, or nil
	// when the resolver does not bind the alias, as for an alias to a
	// reference document.
	Anchor *ast.AnchorNode
	// Read is the node that the alias reads, as
	// [paths.Resolver.AliasValue] gives it, or nil when Anchor is nil. It
	// is the tag right above Anchor where a tag comes before the anchor,
	// and the value of Anchor otherwise.
	Read ast.Node
	// Name is the name of the alias, or empty when it does not have one.
	Name string
	// Inside reports whether the alias lies under the value of Anchor.
	Inside bool
	// Merge reports whether a `<<` merge key merges the alias.
	Merge bool
}

// AnchorFact is an anchor of a document.
type AnchorFact struct {
	// Node is the anchor.
	Node *ast.AnchorNode
	// Name is the name of the anchor, or empty when it does not have one.
	Name string
	// Extent holds the lowest and the highest offset of the tokens under
	// the anchor, comments included, as [astnode.Bounds] finds them.
	Extent astnode.Extent
}

// NewFacts creates new [*Facts] for body, a document body whose aliases r
// binds to their anchors. It walks body once and keeps a stack of the
// anchors that the walk is inside. The stack tells it which anchors each
// alias lies in.
//
// The decoder reads an alias inside the anchor that it refers to as null.
// The decoder rejects a `<<` merge key that names an alias inside its own
// anchor. It does not read a value for that alias, so the alias counts as
// null as well.
func NewFacts(body ast.Node, r *paths.Resolver) *Facts {
	f := &Facts{
		body:     body,
		resolver: r,
		Enclosed: map[*ast.AliasNode]bool{},
		nulls:    map[*ast.AliasNode]bool{},
	}

	var (
		// The indexes in Anchors of the anchors the walk is inside, the
		// innermost last.
		stack []int
		// The anchors the walk is inside.
		open = map[*ast.AnchorNode]bool{}
		// The aliases `<<` merge keys merge.
		merged = map[*ast.AliasNode]bool{}
		visit  func(ast.Node) bool
		// The comment group of the node that the walk visited last, and
		// the token that [astnode.CommentToken] gives for that node. The
		// walk visits the group next. It sets both only when the group
		// starts with the comment of the colon above the node, as
		// [astnode.SplitColonComment] finds it.
		colonGroup *ast.CommentGroupNode
		colonToken *token.Token
	)

	// Widens the Extent of the innermost open anchor to tk.
	widen := func(tk *token.Token) {
		if len(stack) > 0 {
			top := &f.Anchors[stack[len(stack)-1]]
			top.Extent = top.Extent.With(tk)
		}
	}

	visit = func(node ast.Node) bool {
		// The comment of the colon above a node stands on the line of the
		// key, outside the node, as [astnode.Bounds] counts it.
		if group, ok := node.(*ast.CommentGroupNode); ok && group == colonGroup {
			colonGroup = nil

			widen(colonToken)

			return false
		}

		colonGroup = nil
		if colon, _ := astnode.SplitColonComment(node); colon != nil {
			colonGroup, colonToken = node.GetComment(), astnode.CommentToken(node)
		}

		anchor, ok := node.(*ast.AnchorNode)
		if ok {
			name, _ := astnode.Name(anchor.Name)

			i := len(f.Anchors)
			f.Anchors = append(f.Anchors, AnchorFact{Node: anchor, Name: name})
			stack = append(stack, i)

			widen(anchor.GetToken())
			widen(astnode.CommentToken(anchor))

			astnode.Inspect(anchor.Name, visit)

			open[anchor] = true

			astnode.Inspect(anchor.Value, visit)
			delete(open, anchor)

			stack = stack[:len(stack)-1]

			if len(stack) > 0 {
				outer := &f.Anchors[stack[len(stack)-1]]
				outer.Extent = outer.Extent.Union(f.Anchors[i].Extent)
			}

			return false
		}

		// The walk visits the nodes inside a collection. It does not visit
		// the token that closes a flow collection or the "-" that opens
		// each entry of a block sequence, so the switch widens the Extent
		// to them.
		widen(node.GetToken())

		switch n := node.(type) {
		case *ast.AliasNode:
			f.Aliases = append(f.Aliases, f.alias(n, merged[n], open))

		case *ast.MappingValueNode:
			for _, source := range astnode.MergeValues(n) {
				if alias, ok := source.(*ast.AliasNode); ok {
					merged[alias] = true
				}
			}

		case *ast.MappingNode:
			widen(n.End)

		case *ast.SequenceNode:
			widen(n.End)

			for _, entry := range n.Entries {
				if entry != nil {
					widen(entry.Start)
				}
			}
		}

		return true
	}

	astnode.Inspect(body, visit)

	return f
}

// alias returns the [AliasFact] of alias and records whether alias counts
// as null. With merge set, a `<<` merge key merges alias. The open set
// holds the anchors that the walk is inside.
func (f *Facts) alias(alias *ast.AliasNode, merge bool, open map[*ast.AnchorNode]bool) AliasFact {
	fact := AliasFact{Node: alias, Merge: merge}
	fact.Name, _ = astnode.Name(alias.Value)

	anchor, err := f.resolver.Anchor(alias)
	if err == nil {
		fact.Anchor = anchor
		fact.Read, _ = f.resolver.AliasValue(alias) //nolint:errcheck // Anchor found the anchor.
	}

	if fact.Anchor == nil {
		return fact
	}

	fact.Inside = open[fact.Anchor]

	if fact.Inside {
		f.nulls[alias] = true
	}

	if fact.Inside && !merge {
		f.Enclosed[alias] = true
	}

	return fact
}
