package docparse

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/blankline"
)

// keepEmptyLines rewrites the Origin of the content of each block scalar
// in f with the keep indicator "+", as [blankline.Keep] rewrites it. The
// go-yaml printer then writes each empty line that the scalar keeps.
func keepEmptyLines(f *ast.File) {
	for _, doc := range f.Docs {
		var blank map[*token.Token]bool

		ast.Walk(visitor(func(node ast.Node) {
			lit, ok := node.(*ast.LiteralNode)
			if !ok || lit.Start == nil || lit.Value == nil || lit.Value.Token == nil ||
				!strings.Contains(lit.Start.Value, "+") {
				return
			}

			if blank == nil {
				blank = blankline.After(doc)
			}

			tk := lit.Value.Token
			tk.Origin = blankline.Keep(tk.Origin, lit.Value.Value, blank[tk])
		}), doc)
	}
}

// visitor is an [ast.Visitor] that calls itself on each node.
type visitor func(node ast.Node)

// Visit implements [ast.Visitor].
func (v visitor) Visit(node ast.Node) ast.Visitor {
	v(node)

	return v
}
