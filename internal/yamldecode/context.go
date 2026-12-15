package yamldecode

import (
	"context"

	"github.com/goccy/go-yaml/ast"
)

type (
	ctxMergeKey     struct{}
	ctxAnchorKey    struct{}
	ctxAliasReadKey struct{}
)

// withAliasRead returns ctx for the reads of the entries that a merge of
// alias brings in. Those reads repeat the text of the anchor of the alias,
// as a read below an alias that the decoder follows does.
func withAliasRead(ctx context.Context, alias *ast.AliasNode) context.Context {
	return context.WithValue(ctx, ctxAliasReadKey{}, alias)
}

// readsThroughAlias returns the alias of the merge that ctx comes from,
// through withAliasRead, or nil for a ctx that does not.
func readsThroughAlias(ctx context.Context) *ast.AliasNode {
	v, _ := ctx.Value(ctxAliasReadKey{}).(*ast.AliasNode)
	return v
}

func withMerge(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxMergeKey{}, true)
}

func isMerge(ctx context.Context) bool {
	v, ok := ctx.Value(ctxMergeKey{}).(bool)
	if !ok {
		return false
	}
	return v
}

// anchorFrame is one anchor that a context has entered. A context holds
// the frame that it entered last, and each frame points to the frame of the
// context that it came from. So a withAnchor call adds one frame and does
// not copy the anchors that the context entered before.
type anchorFrame struct {
	parent *anchorFrame
	name   string
	// depth counts the frames from this frame to the root, inclusive.
	depth int
}

func withAnchor(ctx context.Context, name string) context.Context {
	parent := getAnchorFrame(ctx)
	return context.WithValue(ctx, ctxAnchorKey{}, &anchorFrame{
		parent: parent,
		name:   name,
		depth:  parent.depthOf() + 1,
	})
}

func getAnchorFrame(ctx context.Context) *anchorFrame {
	v, ok := ctx.Value(ctxAnchorKey{}).(*anchorFrame)
	if !ok {
		return nil
	}
	return v
}

// depthOf returns the depth of f, which is zero for a nil frame.
func (f *anchorFrame) depthOf() int {
	if f == nil {
		return 0
	}
	return f.depth
}

// getAnchorMap returns the names of the anchors that ctx has entered, in a
// new map.
func getAnchorMap(ctx context.Context) map[string]struct{} {
	f := getAnchorFrame(ctx)
	if f == nil {
		return nil
	}
	m := make(map[string]struct{}, f.depth)
	for ; f != nil; f = f.parent {
		m[f.name] = struct{}{}
	}
	return m
}

// isOpen reports whether ctx has entered the anchor of key. The decoder
// keeps the names of d.frame and of the frames that it comes from, with a
// count for each, in d.entered. isOpen moves that frame to the frame of
// ctx first. It removes the names of the frames from d.frame up to the
// frame that the two share. It then adds the names of the frames from that
// shared frame down to the frame of ctx. Decodes into interfaces, maps,
// and ordered maps read their contexts depth first. So the moves of such a
// decode pass each frame about twice in all. A struct reads its fields in
// the order of its type. So a move between two fields that come from
// merged mappings at different depths walks the frames between them.
func (d *Decoder) isOpen(ctx context.Context, key string) bool {
	to := getAnchorFrame(ctx)
	if d.entered == nil {
		d.entered = map[string]int{}
	}
	from := d.frame
	for up, down := from, to; up != down; {
		if up.depthOf() >= down.depthOf() {
			if d.entered[up.name] == 1 {
				delete(d.entered, up.name)
			} else {
				d.entered[up.name]--
			}
			up = up.parent
		} else {
			d.entered[down.name]++
			down = down.parent
		}
	}
	d.frame = to
	return d.entered[key] > 0
}
