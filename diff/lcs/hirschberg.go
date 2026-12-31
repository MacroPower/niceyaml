package lcs

import (
	"context"
	"slices"
	"sync"
)

// Hirschberg implements [Algorithm] with a space-efficient search for a
// longest common subsequence.
//
// [Hirschberg.Diff] splits the inputs in two at a point that some shortest
// edit script passes through. It then solves each half the same way, as
// Hirschberg's divide-and-conquer algorithm does. It finds that point with
// the linear-space search from Myers' "An O(ND) Difference Algorithm". The
// search walks from both ends of the inputs at once and stops where the
// two walks meet. Before the search, Diff marks each line that the other
// input does not hold as changed and excludes it from the search. No
// common subsequence can hold such a line.
//
// The search takes O((m+n)*d) time. In that bound, m and n are the lengths
// of before and after. The value d counts the lines that the shortest edit
// script deletes or inserts among the lines both inputs hold. A diff of
// large inputs that differ in a few lines therefore runs in close to
// linear time, wherever those lines sit. So does a diff of inputs whose
// changed lines each appear in only one of them.
//
// A diff takes O(m+n) space for its working buffers and its result. The
// result holds one [Op] per changed line and one per pair of kept lines.
//
// Repeated lines often allow several shortest edit scripts. When the
// inputs hold the same lines in a different order, several longest common
// subsequences might exist. The split points of the search decide which
// one the result keeps.
//
// After the search, Hirschberg slides each run of changed lines among the
// kept lines as GNU diff does. A run moves down as far as the content
// allows. It then moves back up to the last place where it aligns with a
// run of changes in the other input, if such a place exists. A removed or
// added copy of a repeated block therefore shows as the later copy, and a
// replaced line sits next to its replacement. Within each run of changes,
// the deletions come before the insertions.
//
// A Hirschberg is safe for concurrent use. Each call borrows a set of
// working buffers from a pool, so concurrent calls never share one. The
// pool keeps the buffers for later calls until the garbage collector
// clears it.
//
// Create instances with [NewHirschberg].
type Hirschberg struct {
	pool sync.Pool
}

// NewHirschberg creates a new [*Hirschberg]. It does not allocate the
// working buffers, because [Hirschberg.Diff] allocates them to fit its
// inputs and pools them for later calls.
func NewHirschberg() *Hirschberg {
	return &Hirschberg{}
}

// Diff returns operations that transform before into after. Each call
// returns a fresh slice, so later calls do not change it.
//
// Diff checks ctx when it starts and before each round of its search. When
// ctx has ended at a check, Diff returns nil with the error of ctx, which
// matches [context.Canceled] or [context.DeadlineExceeded]. It does not
// return any other error.
func (h *Hirschberg) Diff(ctx context.Context, before, after []string) ([]Op, error) {
	err := ctx.Err()
	if err != nil {
		return nil, err //nolint:wrapcheck // The error of ctx, as Diff documents.
	}

	b, ok := h.pool.Get().(*buffers)
	if !ok {
		b = &buffers{}
	}

	defer h.pool.Put(b)

	// The lines the inputs share at the start and at the end pair up in
	// order, so only the middle needs the search. The search marks changed
	// lines only, and compact counts every line it leaves unmarked as
	// unchanged.
	prefix, suffix := commonEnds(before, after)
	bEnd, aEnd := len(before)-suffix, len(after)-suffix

	b.reset(len(before), len(after), bEnd-prefix, aEnd-prefix)

	numIDs := b.intern(before[prefix:bEnd], after[prefix:aEnd])
	b.discard(prefix, numIDs)

	err = b.recurse(ctx, 0, len(b.beforeIDs), 0, len(b.afterIDs))
	if err != nil {
		return nil, err
	}

	return b.compact(before, after), nil
}

// buffers is the working memory of one [Hirschberg.Diff] call.
type buffers struct {
	// Furthest points of the forward and backward walks of midpoint, by
	// diagonal. Each walk stores the before index it reached on each
	// diagonal.
	fwdDiag, bwdDiag []int

	// Line IDs of the lines the search covers, in input order. Equal lines
	// share one ID, so the search compares ints instead of strings.
	beforeIDs, afterIDs []int

	// Index in its input of the line behind each entry of beforeIDs and
	// afterIDs.
	beforeIdx, afterIdx []int

	// Whether the lines that the search covers in each input include a
	// line with a given ID, indexed by ID.
	inBefore, inAfter []bool

	// ID of each line while intern runs. The map is empty between calls,
	// so the pool does not hold a reference to the caller's lines.
	// Clearing a map keeps its capacity.
	ids map[string]int

	// Changed lines of each input. The functions discard and recurse mark
	// them, and compact slides them into place.
	changedBefore, changedAfter []bool

	// Estimate of the number of entries ids has room for. It starts at the
	// size hint that intern made the map with, and it grows to the most
	// entries the map has held.
	idsPeak int
}

// reset clears the change marks and sizes the buffers for inputs of
// lengths beforeLen and afterLen. The search covers bLen lines of before
// and aLen lines of after.
func (b *buffers) reset(beforeLen, afterLen, bLen, aLen int) {
	// The walks of midpoint touch the diagonals from -aLen-1 through
	// bLen+1.
	if needed := bLen + aLen + 3; cap(b.fwdDiag) < needed {
		b.fwdDiag = make([]int, needed)
		b.bwdDiag = make([]int, needed)
	}

	b.beforeIDs = slices.Grow(b.beforeIDs[:0], bLen)[:bLen]
	b.afterIDs = slices.Grow(b.afterIDs[:0], aLen)[:aLen]
	b.beforeIdx = slices.Grow(b.beforeIdx[:0], bLen)
	b.afterIdx = slices.Grow(b.afterIdx[:0], aLen)

	b.changedBefore = cleared(b.changedBefore, beforeLen)
	b.changedAfter = cleared(b.changedAfter, afterLen)
}

// intern stores an ID for each line of before and after in b.beforeIDs and
// b.afterIDs. Equal lines get the same ID. It returns the number of
// distinct lines, and every ID is less than that number.
func (b *buffers) intern(before, after []string) int {
	// Inserting into a map and clearing it take time that grows with its
	// capacity. A map left from a much larger input slows every later
	// call, so intern replaces it with one sized for this input.
	if lines := len(before) + len(after); b.ids == nil || b.idsPeak > 4*lines+64 {
		b.ids = make(map[string]int, len(before))
		b.idsPeak = len(before)
	}

	ids := b.ids

	// Emptying the map after use keeps the pool from holding on to the
	// caller's lines between calls.
	defer func() {
		b.idsPeak = max(b.idsPeak, len(ids))
		clear(ids)
	}()

	id := func(line string) int {
		n, ok := ids[line]
		if !ok {
			n = len(ids)
			ids[line] = n
		}

		return n
	}

	for i, line := range before {
		b.beforeIDs[i] = id(line)
	}

	for j, line := range after {
		b.afterIDs[j] = id(line)
	}

	return len(ids)
}

// discard marks as changed each line of b.beforeIDs and b.afterIDs whose
// ID the other of the two slices does not hold. It drops that line from
// the search, because no common subsequence of the two can hold it. Each
// such line adds to the number of edits that the search walks through.
// Without this step, inputs that share few lines take time close to the
// square of their length.
//
// The lines left keep their order at the front of b.beforeIDs and
// b.afterIDs. The slices b.beforeIdx and b.afterIdx record the index of
// each one in its input. When the call starts, the first entry of
// b.beforeIDs and of b.afterIDs is the line at index offset of its input.
func (b *buffers) discard(offset, numIDs int) {
	b.inBefore = cleared(b.inBefore, numIDs)
	b.inAfter = cleared(b.inAfter, numIDs)

	for _, id := range b.beforeIDs {
		b.inBefore[id] = true
	}

	for _, id := range b.afterIDs {
		b.inAfter[id] = true
	}

	b.beforeIDs, b.beforeIdx = keepShared(b.beforeIDs, b.beforeIdx, b.inAfter, b.changedBefore, offset)
	b.afterIDs, b.afterIdx = keepShared(b.afterIDs, b.afterIdx, b.inBefore, b.changedAfter, offset)
}

// keepShared moves each entry of ids that inOther marks to the front of
// ids, in order. The entry at position i of ids names the input line at
// index offset+i when the call starts. The function empties idx first,
// then records the index of the line of each kept entry in idx. It marks
// each line it drops in changed, and it returns the kept IDs and their
// indices.
func keepShared(ids, idx []int, inOther, changed []bool, offset int) ([]int, []int) {
	kept := ids[:0]
	idx = idx[:0]

	for i, id := range ids {
		if !inOther[id] {
			changed[offset+i] = true

			continue
		}

		kept = append(kept, id)
		idx = append(idx, offset+i)
	}

	return kept, idx
}

// commonEnds returns the number of lines that before and after share at
// the start. Its second result is the number they share at the end of what
// remains.
func commonEnds(before, after []string) (int, int) {
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}

	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix &&
		before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}

	return prefix, suffix
}

// recurse marks the input lines behind b.beforeIDs[bStart:bEnd] and
// b.afterIDs[aStart:aEnd] that a shortest edit script of those ranges
// deletes or inserts. It splits both ranges at the point that midpoint
// finds and solves each half the same way. It returns the error of
// midpoint as it is.
func (b *buffers) recurse(ctx context.Context, bStart, bEnd, aStart, aEnd int) error {
	before, after := b.beforeIDs, b.afterIDs

	// Lines the ranges share at the start and at the end pair up in order.
	// Trimming them also leaves midpoint two ranges that need at least two
	// edits. So each half beside the point it returns holds fewer lines
	// than the two ranges together.
	for bStart < bEnd && aStart < aEnd && before[bStart] == after[aStart] {
		bStart++
		aStart++
	}

	for bStart < bEnd && aStart < aEnd && before[bEnd-1] == after[aEnd-1] {
		bEnd--
		aEnd--
	}

	switch {
	case bStart == bEnd:
		for j := aStart; j < aEnd; j++ {
			b.changedAfter[b.afterIdx[j]] = true
		}

	case aStart == aEnd:
		for i := bStart; i < bEnd; i++ {
			b.changedBefore[b.beforeIdx[i]] = true
		}

	default:
		x, y, err := b.midpoint(ctx, before[bStart:bEnd], after[aStart:aEnd])
		if err != nil {
			return err
		}

		err = b.recurse(ctx, bStart, bStart+x, aStart, aStart+y)
		if err != nil {
			return err
		}

		return b.recurse(ctx, bStart+x, bEnd, aStart+y, aEnd)
	}

	return nil
}

// midpoint returns a point (x, y) that some shortest edit script of before
// and after passes through. The script thus splits into one script for
// before[:x] and after[:y] and another for before[x:] and after[y:].
//
// It follows diag in GNU diff without its heuristics, the linear-space
// search from Myers' "An O(ND) Difference Algorithm". Point (x, y) lies on
// diagonal x-y. A forward walk starts at (0, 0) and a backward walk at the
// ends of both inputs. In each round, each walk reaches one edit further
// on every diagonal it can, then follows the equal lines there to their
// end. The search stops where the two walks meet on a diagonal. On each
// diagonal, a walk takes whichever of the deletion and the insertion
// reaches further along it. When both reach the same point, the walk
// records only that point, so the choice does not change the result.
//
// The caller must pass two non-empty inputs and must trim the lines that
// both share at the start and at the end. Such inputs need at least two
// edits.
//
// Before each round of the two walks, midpoint checks ctx, and it returns
// the error of ctx when ctx has ended. The time of a round grows with the
// number of diagonals that the walks cover and the number of equal lines
// that they follow there. So midpoint does not search for longer than one
// round after ctx ends.
func (b *buffers) midpoint(ctx context.Context, before, after []int) (int, int, error) {
	n, m := len(before), len(after)

	// Diagonal k is at index k+off of both walks, and the walks keep to
	// the diagonals from -m through n.
	off := m + 1
	fwd, bwd := b.fwdDiag[:n+m+3], b.bwdDiag[:n+m+3]

	dmin, dmax := -m, n
	fmid, bmid := 0, n-m

	// The walks meet in the forward half of a round when the diagonals
	// they start on differ in parity, and in the backward half otherwise.
	odd := (fmid-bmid)&1 != 0

	fwd[fmid+off] = 0
	bwd[bmid+off] = n

	fmin, fmax := fmid, fmid
	bmin, bmax := bmid, bmid

	for {
		err := ctx.Err()
		if err != nil {
			return 0, 0, err //nolint:wrapcheck // The error of ctx, as Diff documents.
		}

		// Widen the forward walk by one diagonal on each side, or narrow
		// it on a side that is already at the last diagonal. The -1
		// beyond a new diagonal makes the step onto that diagonal come
		// from its other neighbor.
		if fmin > dmin {
			fmin--
			fwd[fmin-1+off] = -1
		} else {
			fmin++
		}

		if fmax < dmax {
			fmax++
			fwd[fmax+1+off] = -1
		} else {
			fmax--
		}

		for k := fmax; k >= fmin; k -= 2 {
			// A deletion moves right from diagonal k-1, and an insertion
			// moves down from diagonal k+1.
			lo, hi := fwd[k-1+off], fwd[k+1+off]

			x := hi
			if lo >= hi {
				x = lo + 1
			}

			y := x - k
			for x < n && y < m && before[x] == after[y] {
				x++
				y++
			}

			fwd[k+off] = x

			if odd && bmin <= k && k <= bmax && bwd[k+off] <= x {
				return x, y, nil
			}
		}

		// Widen or narrow the backward walk the same way, with n+1 in
		// place of -1.
		if bmin > dmin {
			bmin--
			bwd[bmin-1+off] = n + 1
		} else {
			bmin++
		}

		if bmax < dmax {
			bmax++
			bwd[bmax+1+off] = n + 1
		} else {
			bmax--
		}

		for k := bmax; k >= bmin; k -= 2 {
			// Walking backward, an insertion moves up from diagonal k-1,
			// and a deletion moves left from diagonal k+1.
			lo, hi := bwd[k-1+off], bwd[k+1+off]

			x := hi - 1
			if lo < hi {
				x = lo
			}

			y := x - k
			for x > 0 && y > 0 && before[x-1] == after[y-1] {
				x--
				y--
			}

			bwd[k+off] = x

			if !odd && fmin <= k && k <= fmax && x <= fwd[k+off] {
				return x, y, nil
			}
		}
	}
}
