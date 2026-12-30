package edit

import (
	"fmt"
	"slices"

	"go.jacobcolvin.com/niceyaml/paths"
)

// OpKind is what one call of an edit did to its place, as an [Op] reports
// it.
type OpKind int

const (
	// OpSet is a [Node.Set] or a [Node.Update] of a place that held a
	// value.
	OpSet OpKind = iota + 1
	// OpAdd is a [Node.Set] or a [Node.Update] that created its value, or
	// a [Node.Insert] or a [Node.Append] of an item.
	OpAdd
	// OpRename is a [Node.SetKey].
	OpRename
	// OpMove is a [Node.Move].
	OpMove
	// OpRemove is a [Node.Remove].
	OpRemove
	// OpComment is a [Node.SetHeadComment] or a [Node.SetLineComment].
	OpComment
)

// String returns "set" for [OpSet], "add" for [OpAdd], "rename" for
// [OpRename], "move" for [OpMove], "remove" for [OpRemove], "comment" for
// [OpComment], and "OpKind(n)" for any other value n.
func (k OpKind) String() string {
	switch k {
	case OpSet:
		return "set"
	case OpAdd:
		return "add"
	case OpRename:
		return "rename"
	case OpMove:
		return "move"
	case OpRemove:
		return "remove"
	case OpComment:
		return "comment"
	default:
		return fmt.Sprintf("OpKind(%d)", int(k))
	}
}

// Applied is the record of one Apply, as [Doc.LastApply] returns it. A
// program reads it to tell its user what an edit did and why, such as in
// a review of a migration.
type Applied struct {
	// Err is the error that failed the Apply, or nil. An Apply that fails
	// leaves the document as it found it, so its record does not hold
	// Places, Ops, or Removals.
	Err error
	// Title is the title that the [Func] gave the edit with
	// [Node.SetEditTitle], or "".
	Title string
	// Reason is the reason that the [Func] gave the edit with
	// [Node.SetEditReason], or "".
	Reason string
	// Label is the label that [WithLabel] gave the Apply, or "".
	Label string
	// Places holds each place that the path of the Apply selected, in
	// document order. [Op.Place] and [WithoutPlaces] name a place by its
	// index here.
	Places []Place
	// Ops holds each call of the [Func] that changed the text, in the
	// order of the calls.
	Ops []Op
	// Removals holds each value of the user's text that the Apply
	// removed, as [Doc.Removals] lists them.
	Removals []Removal
	// Path is the path of the Apply, which selects its places.
	Path paths.Path
}

// Place is one place that the path of an Apply selected, as an [Applied]
// reports it.
type Place struct {
	// Before is the `$` path of the place in the text before the Apply.
	Before paths.Path
	// After is the `$` path of the place in the text after the Apply. An
	// earlier call of the Apply can give the place another path, such as
	// a removal of an item before it. For a place that is Gone, After is
	// the last path that the place had.
	After paths.Path
	// Skipped reports whether [WithoutPlaces] passed over the place.
	Skipped bool
	// Gone reports whether the text after the Apply lacks the place,
	// because a call removed it or gave its path to another value.
	Gone bool
}

// Op is one call of a [Func] that changed the text, as an [Applied]
// reports it.
type Op struct {
	// Reason is the reason that [WithReason] gave the call, or "". The
	// [Applied] of the call holds the reason of its edit.
	Reason string
	// From is the `$` path of the value of the call in the text before the
	// Apply. It is the path of the place of the call in that text,
	// followed by the path from the place to the value at the call. For a
	// value outside the place, such as one that a `$` path of [Node.At]
	// reaches, From is the path of the value at the call.
	From paths.Path
	// To is the `$` path of the value in the text after the Apply. A
	// rename and a move give the value another path, and so can another
	// call of the Apply. For a value that the Apply removed, To is the
	// last path that the value had.
	To paths.Path
	// Kind is what the call did.
	Kind OpKind
	// Place is the index in [Applied.Places] of the place whose call of
	// the [Func] made the call. [WithoutPlaces] takes the same index.
	Place int
}

// opEntry is one [Op] of the Apply running, with the node of its call.
// The Apply reads the last path of the node when it ends.
type opEntry struct {
	node *Node
	op   Op
}

// placeEntry is one place that the path of the Apply running selected.
type placeEntry struct {
	node *Node
	// The path of the place in the text before the Apply.
	before paths.Path
	// Whether [WithoutPlaces] passes over the place.
	skipped bool
}

// SetEditTitle names the edit that the Apply running makes, for the user
// of the program, as in "Rename cost to price". An Apply makes one edit of
// the document: the calls of its [Func] on the places of its path. The
// Func sets the title from the node that it got, so the title can name
// what the document holds:
//
//	func(ctx context.Context, n *edit.Node) error {
//		n.SetEditTitle("Rename " + n.Key() + " to price")
//		n.SetEditReason("v2 reads the price of each item from price")
//
//		return n.SetKey("price")
//	}
//
// The [Applied] of the Apply holds the title, as [Doc.LastApply] returns
// it. The Func runs once for each place of the Apply, and the last title
// that a call sets wins. An Apply whose path does not select a place does
// not call the Func, so its edit does not have a title. Outside an Apply,
// SetEditTitle does nothing.
func (n *Node) SetEditTitle(title string) {
	if n.d.applying && !n.ended {
		n.d.last.Title = title
	}
}

// SetEditReason says why the program makes the edit that the Apply running
// makes, as [Node.SetEditTitle] names the edit. The [Applied] of the Apply
// holds the reason. Each [Removal] of the Apply holds it too, unless its
// call gave a reason of its own with [WithReason]. The last reason that a
// call sets wins. Outside an Apply, SetEditReason does nothing.
func (n *Node) SetEditReason(reason string) {
	if n.d.applying && !n.ended {
		n.d.last.Reason = reason
	}
}

// LastApply returns the record of the last Apply of the Doc, even when
// that Apply failed. Before the first Apply, it returns the zero
// [Applied]. A program reads it after each Apply to show its user what the
// edit did:
//
//	err := d.Apply(ctx, path, fn)
//	last := d.LastApply()
//
//	for _, op := range last.Ops {
//		fmt.Printf("%s %s: %s\n", op.Kind, op.From, cmp.Or(op.Reason, last.Reason))
//	}
//
// During an Apply, LastApply returns what the earlier calls set, without
// Places, Ops, or Removals. Every call returns the same record with new
// slices.
func (d *Doc) LastApply() Applied {
	a := d.last
	a.Places, a.Ops, a.Removals = slices.Clone(a.Places), slices.Clone(a.Ops), slices.Clone(a.Removals)

	return a
}

// finish completes the record of the Apply running, which ended with err.
// From holds the state at the start of the Apply. An Apply that passed
// records its places, its Ops, and its Removals. A node keeps the path of
// its place through the calls of the Apply. So the record reads the path
// of each place and each value in the text after the Apply from its node.
// A Removal without a reason of its own takes the reason of the edit.
func (d *Doc) finish(from state, err error) {
	a := &d.last

	if err != nil {
		a.Err = err

		return
	}

	a.Places = make([]Place, len(d.sel))
	for i, s := range d.sel {
		a.Places[i] = Place{
			Before:  s.before,
			After:   s.node.path,
			Skipped: s.skipped,
			Gone:    s.node.gone || d.displaced(s.node),
		}
	}

	a.Ops = make([]Op, len(d.ops))
	for i, e := range d.ops {
		a.Ops[i] = e.op
		a.Ops[i].To = e.node.path
	}

	for i := from.removals; i < len(d.removals); i++ {
		if d.removals[i].Reason == "" {
			d.removals[i].Reason = a.Reason
		}
	}

	a.Removals = slices.Clone(d.removals[from.removals:])
}

// WithoutPlaces is an [ApplyOption] that passes over places of the Apply.
// Each index names one place among the places that the path selects, in
// document order, from 0. The Apply does not call the [Func] on such a
// place, and it calls the Func on each other place as it does without the
// option. An index that does not name a place does nothing.
//
// The [Op.Place] of each [Op] holds the index of its place. A program thus
// applies an edit, shows its Ops to the user, and applies the edit again
// without the places that the user rejects:
//
//	err := d.Apply(ctx, path, fn, edit.WithoutPlaces(1, 3))
func WithoutPlaces(places ...int) ApplyOption {
	return func(c *applyConfig) {
		if c.skip == nil {
			c.skip = make(map[int]bool, len(places))
		}

		for _, i := range places {
			c.skip[i] = true
		}
	}
}

// records sets the kind of the Op that the call c leaves when it changes
// the text, and the reason of the call. The Op and each Removal of the
// call take that reason. It also notes the path of the value of the call
// in the text before the Apply, as [Op.From] describes it. A nil c is a
// call outside an Apply, which does not edit.
func (d *Doc) records(c *modelCall, kind OpKind, reason string) {
	if c == nil {
		return
	}

	c.kind, c.from, d.callReason = kind, c.path, reason

	if d.place >= len(d.sel) {
		return
	}

	// The node of a place keeps the path of the place through the calls
	// before this one. So the path from the place to the value is the same
	// in the text before the Apply.
	s := d.sel[d.place]
	if rest, ok := c.path.CutPrefix(s.node.path); ok {
		c.from = s.before.Join(rest)
	}
}

// recordOp adds the Op of the call c, which passed and changed the text.
func (d *Doc) recordOp(c *modelCall) {
	if c == nil || c.kind == 0 {
		return
	}

	kind := c.kind
	if kind == OpSet && !c.existed {
		kind = OpAdd
	}

	d.ops = append(d.ops, opEntry{
		node: c.node,
		op:   Op{Reason: d.callReason, From: c.from, Kind: kind, Place: d.place},
	})
}
