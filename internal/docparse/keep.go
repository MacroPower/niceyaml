package docparse

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/blankline"
)

// keepEmptyLines rewrites the Origin of the content of each block scalar
// in f with the keep indicator "+", as [blankline.Keep] rewrites it. The
// go-yaml printer then writes each empty line at the end of the scalar.
// Keep does not change a scalar whose content is not indented, so the
// printer drops the empty lines of that scalar.
//
// The printer can also write a blank line after a scalar that does not end
// in an empty line. It does so when the last line with content holds only
// spaces and ends the scalar, as [blankline.EndsAtContent] finds. The
// blank line then reads as one more line break of the value. So
// [blankline.Drop] rewrites the links back to the content of that scalar,
// and the printer does not write the blank line.
func keepEmptyLines(f *ast.File) {
	for _, doc := range f.Docs {
		var blank map[*token.Token]bool

		ends := map[*token.Token]bool{}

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
			if blank[tk] && blankline.EndsAtContent(tk.Origin, lit.Value.Value) {
				ends[tk] = true

				return
			}

			tk.Origin = blankline.Keep(tk.Origin, lit.Value.Value, blank[tk])
		}), doc)

		if len(ends) > 0 {
			blankline.Drop(doc, ends)
		}
	}
}

// visitor is an [ast.Visitor] that calls the function on each node.
type visitor func(node ast.Node)

// Visit implements [ast.Visitor].
func (v visitor) Visit(node ast.Node) ast.Visitor {
	v(node)

	return v
}
