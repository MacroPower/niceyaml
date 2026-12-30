package edit

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/paths"
)

// queue holds the Sets of the Apply running whose edits wait for one parse
// and one check of the text. [Doc.queues] tells which Sets wait. Each Set
// of the queue read the text that the first one found. It wrote its edits
// inside the bytes of one scalar on one line of that text. So no Set of
// the queue moves the bytes or the places that another one reads. The
// edits of all of them thus make the text that the Sets make one after the
// other. [Doc.flush] makes the edits and checks the text once, as the end
// of a call checks it. When that check fails, the Sets run again one at a
// time, as [Doc.replay] runs them, so each problem names its call.
type queue struct {
	// The record of the last edit before the first Set. The merges and the
	// texts of the protected values are those of the text that the first
	// Set found.
	before   *editRecord
	mergesAt mergeState
	// Each node that a Set of the queue changed, as the queue found it.
	found  map[*Node]Node
	guards []string
	// The edits of the Sets that wait. They apply to the text of start,
	// which remains the current text until [Doc.flush] makes them.
	edits []edit
	sets  []queuedSet
	// The bytes that the Sets of the queue read and write, as [spans]
	// counts them.
	touched spans
	// The nodes of the Apply, as [queue.mightReach] reads them.
	reach nodeIndex
	// The text that the first Set of the queue found.
	start state
	// Whether the check of the queue changed the model.
	modeled bool
}

// nodeIndex holds the nodes of the Apply by the paths that reach their
// places. No call that changes the path of a node runs while the queue
// holds a Set, because each such call flushes the queue first. So the
// index holds the nodes by the paths that they hold.
type nodeIndex struct {
	// The nodes whose paths start with each path, by the text of that
	// path, as [paths.Path.String] writes it. A node without a hidden
	// entry is a node of each path from the root to its own.
	below map[string][]*Node
	// The nodes that held a hidden entry when the index took them, whose
	// paths read through that entry, as [Doc.reach] reads them.
	hidden []*Node
	// The number of the nodes of the Apply that the index holds.
	taken int
}

// queuedSet is one Set of a [queue].
type queuedSet struct {
	ctx context.Context //nolint:containedctx // The Set runs again with the context that it took.
	v   any
	n   *Node
	// The change of the Set in the model, which waits for the check of the
	// queue.
	change func() bool
	// What the Set does, as [modelCall] names it, and the path of its
	// place.
	named string
	path  paths.Path
	// The record of the Set, as [Doc.endModel] adds it to the model.
	rec editRecord
	// The bytes of the text of the queue that the Set reads and writes.
	touched span
	// The index of the place of the Apply whose call made the Set.
	place int
}

// errQueueModel is the problem of a queue whose text differs from the
// model. The Sets of the queue then run again, and the Set that causes the
// difference fails with the problem that names it.
var errQueueModel = errors.New("the text of the queued edits differs from the model")

// touches reports whether s overlaps the bytes that a Set of q reads or
// writes.
func (q *queue) touches(s span) bool {
	return q.touched.overlaps(s)
}

// mightReach returns the nodes of the Apply that might reach the place of
// s, a spot that only its own path reaches, as [Doc.reach] tells. Those
// are the nodes whose paths start with the path of s, and each node that
// reads through a hidden entry. It first takes the nodes of the Apply that
// the index does not hold yet.
func (q *queue) mightReach(d *Doc, s *spot) []*Node {
	x := &q.reach
	if x.below == nil {
		x.below = make(map[string][]*Node)
	}

	for ; x.taken < len(d.nodes); x.taken++ {
		n := d.nodes[x.taken]
		if len(n.hidden) > 0 {
			x.hidden = append(x.hidden, n)

			continue
		}

		key := n.path.Prefix(0).String()
		x.below[key] = append(x.below[key], n)

		for sel := range n.path.Selectors() {
			key += sel.String()
			x.below[key] = append(x.below[key], n)
		}
	}

	return slices.Concat(x.below[s.path.String()], x.hidden)
}

// mightReach returns the nodes of the Apply that might reach the place of
// s, as [Doc.reached] reads them. A Set of the queue reaches a place that
// only its own path reaches. So the index of the queue gives the nodes, as
// [queue.mightReach] reads it. For any other edit, the function returns
// every node of the Apply.
func (d *Doc) mightReach(s *spot) []*Node {
	if d.queueing && d.queue != nil && !s.shared {
		return d.queue.mightReach(d, s)
	}

	return d.nodes
}

// spans counts the starts and the ends of a set of spans of a text. So
// [spans.overlaps] runs in time logarithmic in the size of the text. Each
// count is a Fenwick tree over the offsets of the text.
type spans struct {
	starts, ends []int32
}

// newSpans creates new [spans] for a text of size bytes.
func newSpans(size int) spans {
	return spans{starts: make([]int32, size+2), ends: make([]int32, size+2)}
}

// add adds s to the set.
func (t *spans) add(s span) {
	fenwickAdd(t.starts, s.start)
	fenwickAdd(t.ends, s.end)
}

// overlaps reports whether s overlaps a span of the set. A span of the set
// overlaps s when it starts before the end of s and ends after its start.
// Each span that ends at or before the start of s also starts before its
// end. So the spans that overlap s are those that start before its end
// less those that end at or before its start.
func (t *spans) overlaps(s span) bool {
	return fenwickSum(t.starts, s.end-1) > fenwickSum(t.ends, s.start)
}

// fenwickAdd counts one more at the offset off of the Fenwick tree f. An
// offset past the last of the tree counts at the last.
func fenwickAdd(f []int32, off int) {
	for i := min(max(off, 0), len(f)-2) + 1; i < len(f); i += i & -i {
		f[i]++
	}
}

// fenwickSum returns the count of the Fenwick tree f at the offsets from 0
// to off, inclusive, or 0 for a negative offset.
func fenwickSum(f []int32, off int) int32 {
	var sum int32

	for i := min(off, len(f)-2) + 1; i > 0; i -= i & -i {
		sum += f[i]
	}

	return sum
}

// queues reports whether a Set of v through n, with opts, waits in the
// queue of the Apply running. It returns the bytes of the scalar that the
// Set replaces.
//
// Such a Set replaces a scalar on one line of a block collection, without
// an anchor or a tag, that does not read null. Its value is a Go value of
// a basic type, such as a string or an int. A marshaler does not write the
// value, and the Set does not take an option. The text does not hold an
// anchor, an alias, or a `<<` merge key, so only that place reads the
// scalar. The Set does not reach any byte that a Set of the queue reaches.
func (d *Doc) queues(n *Node, v any, opts []SetOption) (span, bool) {
	switch {
	case !d.applying, d.replaying, d.queueing, n.ended, n.err != nil, n.gone, len(n.hidden) > 0,
		len(opts) > 0, len(d.cfg.marshalers) > 0, !basicValue(v):
		return span{}, false
	}

	if d.displaced(n) || !d.simpleText() {
		return span{}, false
	}

	p, err := d.nodePlace(n)
	if err != nil || !p.exists || p.root || p.bare || p.flow || p.shared || p.merged || p.anchored ||
		len(p.via) > 0 || p.end != 0 {
		return span{}, false
	}

	switch p.value.(type) {
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
	default:
		return span{}, false
	}

	s, ok := d.nodeSpan(p.value)
	if !ok || s.start >= s.end || s.end > len(d.cur) || strings.ContainsAny(d.cur[s.start:s.end], "\r\n") {
		return span{}, false
	}

	if d.queue != nil && d.queue.touches(s) {
		return span{}, false
	}

	return s, true
}

// simpleText reports whether the current text does not hold an anchor, an
// alias, or a `<<` merge key. In such a text, each value has one place
// that reads it.
func (d *Doc) simpleText() bool {
	t := d.readRefs()

	return len(t.anchors) == 0 && len(t.aliases) == 0 && len(d.mergeMappings()) == 0
}

// basicValue reports whether v is a value of a predeclared Go type of a
// bool, a number, or a string. No such type has a method, so go-yaml's
// encoder writes it as a scalar, and no code of the program runs.
func basicValue(v any) bool {
	t := reflect.TypeOf(v)
	if t == nil || t.PkgPath() != "" || t.Name() == "" {
		return false
	}

	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

// queueSet runs a Set of v through n that [Doc.queues] lets wait, whose
// scalar holds the bytes s. The Set reads and checks the text as a Set
// does before it writes, and it returns the problems that it finds there.
// Its edits then wait in the queue. A Set that writes a value of another
// kind than a scalar, or text on more than one line, flushes the queue
// immediately, as [Doc.flush] does.
func (d *Doc) queueSet(ctx context.Context, n *Node, v any, s span) error {
	q := d.queue
	if q == nil {
		q = &queue{
			start:    d.save(),
			before:   d.lastEdit,
			mergesAt: d.mergeState(),
			guards:   d.guardTexts(),
			found:    make(map[*Node]Node),
		}
		d.queue = q
	}

	d.queueing, d.deferring = true, true

	c := d.modelStart(n, "sets "+n.path.String(), true)
	d.records(c, OpSet, "")

	mv, where, err := n.set(ctx, v, false, setConfig{}, "sets")
	mine := d.deferred

	d.queueing, d.deferring, d.deferred = false, false, nil

	if err != nil {
		// The call leaves the text that it found, which is the text of the
		// queue, so the edits of the queue wait again.
		if len(q.sets) == 0 {
			d.queue = nil
		}

		return d.modelEnd(c, err, nil)
	}

	for m, was := range d.found {
		if _, ok := q.found[m]; !ok {
			q.found[m] = was
		}
	}

	d.calling, d.found, d.callNamed = false, nil, ""
	d.endRunning()

	rec := editRecord{named: c.named}
	if d.lastEdit != nil && d.lastEdit != c.before {
		rec = *d.lastEdit
	}

	set := queuedSet{
		ctx:    ctx,
		n:      n,
		v:      v,
		change: func() bool { return c.set(mv, where) },
		rec:    rec,
		named:  c.named,
		path:   c.path,
		place:  d.place,
	}

	fits := mv != nil && mv.val != nil && mv.val.kind == vScalar

	set.touched = s
	for _, e := range mine {
		if strings.ContainsAny(e.text, "\r\n") || e.end > len(d.cur) ||
			strings.ContainsAny(d.cur[e.start:e.end], "\r\n") {
			fits = false
		}

		set.touched.start, set.touched.end = min(set.touched.start, e.start), max(set.touched.end, e.end)
	}

	// The counts of the bytes take memory that grows with the text. So the
	// queue makes them for its first Set that succeeds, and not for a Set
	// that fails before it.
	if len(q.sets) == 0 {
		q.touched = newSpans(len(d.cur))
	}

	q.sets = append(q.sets, set)
	q.touched.add(set.touched)

	// A Set that writes the bytes that it replaces leaves the text, so its
	// bytes keep their origins, as [Doc.keepOrigins] keeps them. When the
	// edits of two Sets overlap, [Doc.apply] refuses them at the flush, so
	// the Sets run again one at a time.
	if !sameText(d.cur, mine) {
		q.edits = append(q.edits, mine...)

		d.recordOp(c)
	}

	if !fits {
		d.flush()
	}

	return nil
}

// sameText reports whether each of edits writes the bytes of text that it
// replaces.
func sameText(text string, edits []edit) bool {
	for _, e := range edits {
		if e.end > len(text) || text[e.start:e.end] != e.text {
			return false
		}
	}

	return true
}

// settle flushes the queue of the Apply running, as [Doc.flush] does,
// unless a Set of the queue runs.
func (d *Doc) settle() {
	if !d.queueing {
		d.flush()
	}
}

// settleRead flushes the queue of the Apply running before a read through
// n. The flush happens when a Set of the queue reaches the value of n, and
// when the path of n meets a problem. For a place without a value, the
// last value on the path of n decides. The flush happens when that value
// is a scalar that a Set of the queue reaches. The problem of the read
// binds at that scalar, and a scalar that a Set wrote adds a note that
// names the Set. A read of any other place reads the same value in the
// text that the queue found. So a Func that reads a key that a mapping
// might lack keeps the queue.
func (d *Doc) settleRead(n *Node) {
	q := d.queue
	if q == nil || d.queueing || n.ended || n.err != nil || n.gone {
		return
	}

	var last ast.Node

	p, err := d.walk(n.path, n.hidden, func(_ *place, cur ast.Node) bool {
		last = cur

		return true
	})
	if err == nil {
		if !p.exists {
			switch astnode.Content(last).(type) {
			case nil, *ast.MappingNode, *ast.SequenceNode:
				return
			}
		}

		if s, ok := d.nodeSpan(last); ok && !q.touches(s) {
			return
		}
	}

	d.flush()
}

// flush ends the queue of the Apply running. It makes the edits of the
// queue, parses the text once, and checks it as [Doc.endModel] checks the
// text after a call. When the check passes, the model takes the change of
// each Set. When the check fails, flush restores the text that the queue
// found, as [Doc.rollback] describes. Each Set then runs again on its own,
// as [Doc.replay] runs it. The text and the problems are then those of the
// same Sets without a queue.
func (d *Doc) flush() {
	q := d.queue
	if q == nil || d.queueing {
		return
	}

	d.queue = nil

	if len(q.sets) == 0 {
		return
	}

	callErr := d.callErr

	if d.checkQueue(q) == nil {
		return
	}

	d.callErr = callErr
	d.rollback(q)
	d.replay(q)
}

// checkQueue makes the edits of q and checks the text, as [Doc.endModel]
// checks the text after one call. It returns a problem when a check fails,
// and nil when the text holds the model of the Sets of q.
//
//nolint:contextcheck // The checks after a call do not read any state that a context carries.
func (d *Doc) checkQueue(q *queue) error {
	last := q.sets[len(q.sets)-1]

	d.callStart, d.calling, d.found, d.callNamed = q.start, true, nil, last.named
	d.mergesAt = q.mergesAt

	defer func() {
		for m, was := range d.found {
			if _, ok := q.found[m]; !ok {
				q.found[m] = was
			}
		}

		d.calling, d.found, d.callNamed = false, nil, ""
		d.endRunning()
	}()

	if len(q.edits) > 0 {
		err := d.apply(q.edits...)
		if err != nil {
			return err
		}
	}

	h := &Node{d: d, path: last.path}

	err := d.printableProblem(q.start.cur)
	if err == nil {
		err = d.guardChanged(last.path, q.guards)
	}

	if err == nil {
		err = d.keepStrings(context.Background(), h)
	}

	if err == nil {
		d.keepOrigins()

		err = d.madeMisread(last.named)
	}

	if err == nil {
		err = d.scalarProblem(h, last.named)
	}

	if err == nil {
		err = d.commentProblem(h, last.named)
	}

	if err == nil {
		err = d.mergeKept(h, last.named)
	}

	if err == nil {
		err = d.madeProblem(h, last.named)
	}

	if err != nil {
		return err
	}

	x := d.model
	if x == nil {
		return nil
	}

	q.modeled = true
	x.wrote = x.wrote[:0]

	for _, set := range q.sets {
		x.calls = append(x.calls, set.rec)

		if !set.change() {
			return errQueueModel
		}
	}

	if x.synced == d.node {
		return nil
	}

	d.alignModel(x)

	for i, w := range x.wrote {
		if w.e.seen == x.epoch {
			x.wrote[i].te = w.e.mate
		}
	}

	if _, ok := x.repeat(x.wrote); ok || len(x.diffs) > 0 {
		return errQueueModel
	}

	return nil
}

// rollback leaves the Doc as the queue q found it, after the check of the
// queue failed. It restores the text, the removals, the Ops, the last
// edit, and the nodes that the Sets changed, as the first Set found them.
// When the check changed the model, the model starts again from that text,
// as after a call that fails.
func (d *Doc) rollback(q *queue) {
	d.show(q.start)

	d.removals = d.removals[:q.start.removals]
	d.ops = d.ops[:q.start.ops]
	d.lastEdit = q.before
	d.deferred = nil

	for m, was := range q.found {
		*m = was
	}

	if q.modeled {
		d.model = nil
	}
}

// replay runs each Set of q again on its own, in order, as a Set that does
// not wait runs. Each Set parses and checks the text that it leaves. So
// the problem of the first Set that fails names that Set, and the Apply
// fails with it. A Set that fails before it writes leaves the Doc as it
// found it too. The [Func] did not see a problem from such a Set, so the
// Apply fails with that problem as well. The Apply fails whatever the Sets
// after the first failure do, so replay stops there.
//
// Each Set that runs again costs a parse and a check of the whole text. So
// replay checks the context of the Apply before each Set after the first.
// When that context has ended, the Apply fails with its error, as an Apply
// does when its context ends between two calls.
//
//nolint:contextcheck // Each Set runs again with the context that it took.
func (d *Doc) replay(q *queue) {
	d.replaying = true

	defer func() { d.replaying = false }()

	for i, set := range q.sets {
		if d.callErr != nil {
			return
		}

		if i > 0 && d.applyCtx != nil {
			err := d.applyCtx.Err()
			if err != nil {
				d.failApply(d.user.Bind(err))

				return
			}
		}

		// The Set runs again as a call of its own place, so its Op names
		// that place.
		place := d.place
		d.place = set.place

		err := set.n.Set(context.WithoutCancel(set.ctx), set.v)

		d.place = place

		if err != nil {
			d.failApply(err)
		}
	}
}
