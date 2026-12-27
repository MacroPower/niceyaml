package yamldecode

import (
	"context"

	"github.com/goccy/go-yaml/ast"
)

// ctxTextCallsKey is the context key of the calls that withTextCalls sets.
type ctxTextCallsKey struct{}

// withTextCalls returns ctx for a function from [CustomUnmarshaler] that
// decodes an inline field, with the calls that count what the function
// reads. For any other value, calls is nil. The context then does not hold
// the calls of a function that ctx comes from.
func withTextCalls(ctx context.Context, calls *callbackCalls) context.Context {
	if calls == nil && textCalls(ctx) == nil {
		return ctx
	}

	return context.WithValue(ctx, ctxTextCallsKey{}, calls)
}

// textCalls returns the calls that withTextCalls set in ctx, or nil.
func textCalls(ctx context.Context) *callbackCalls {
	calls, ok := ctx.Value(ctxTextCallsKey{}).(*callbackCalls)
	if !ok {
		return nil
	}

	return calls
}

// DecodeText runs read and returns its error. A function from
// [CustomUnmarshalerContext] calls DecodeText for each decode of its text
// with a decoder of its own. The context must be the one that the function
// got, and read must pass opts to that decoder and decode the root node of
// the text with [Decoder.DecodeFromNodeContext].
//
// The text of an inline field is that of the whole mapping of the struct
// that holds the field, so it holds the keys of the other fields too. Under
// [DisallowUnknownField] or [ReportUnknownField], the decoder in read then
// accepts each key of that mapping. The decoder that called the function
// rejects or reports each key that neither a struct from read nor another
// field declares, as it does for the callback of an unmarshaler. For any
// other value, opts is empty.
//
// A function can call DecodeText from several goroutines. A call that ends
// after the function returned does not count.
func DecodeText(ctx context.Context, read func(opts ...DecodeOption) error) error {
	calls := textCalls(ctx)
	if calls == nil {
		return read()
	}

	var unread map[string]ast.Node

	leave := func(keys map[string]ast.Node) { unread = keys }

	err := read(leaveRootKeys(leave, calls.warns))
	calls.count(err, nil, unread)

	return err
}

// leaveRootKeys has a decode from a node accept each unknown key of the
// mapping at that node and hand those keys to leave, as leaveUnread records
// them. The decoder still rejects the unknown fields below that mapping, or
// drops them when drop is set.
func leaveRootKeys(leave func(map[string]ast.Node), drop bool) DecodeOption {
	return func(d *Decoder) error {
		d.rootUnread = leave

		d.disallowUnknownField = true
		if drop {
			d.unknownField = func(error) {}
		}

		return nil
	}
}
