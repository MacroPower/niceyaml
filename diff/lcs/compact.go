package lcs

// compact slides each marked run of changed lines with [shiftBoundaries],
// then returns the ops that the marks describe. A slide swaps a changed
// line with an equal line beside its run. The unchanged lines thus keep
// their content and their order, and only the place of each run among them
// changes.
//
// The slides do not fully undo where recurse put a run among equal lines.
// The pass over before reads the marks of after before they slide, as GNU
// diff does. So two placements of a run in after might settle into
// different results. When the inputs share several longest common
// subsequences, the split points that midpoint finds still choose which
// one the result keeps.
func (b *buffers) compact(before, after []string) []Op {
	shiftBoundaries(before, b.changedBefore, b.changedAfter)
	shiftBoundaries(after, b.changedAfter, b.changedBefore)

	// Every line of after is an insertion or pairs with a line of before.
	// So the result holds one op per line of after and per deletion.
	n := len(after)
	for _, changed := range b.changedBefore {
		if changed {
			n++
		}
	}

	if n == 0 {
		return nil
	}

	ops := make([]Op, 0, n)

	i, j := 0, 0
	for i < len(before) || j < len(after) {
		// Each input holds as many unchanged lines as the other, so both
		// run out of them together. Checking deletions first puts them
		// ahead of the insertions of the same run.
		switch {
		case i < len(before) && b.changedBefore[i]:
			ops = append(ops, Op{Kind: OpDelete, Before: i, After: -1})
			i++

		case j < len(after) && b.changedAfter[j]:
			ops = append(ops, Op{Kind: OpInsert, Before: -1, After: j})
			j++

		default:
			ops = append(ops, Op{Kind: OpEqual, Before: i, After: j})
			i++
			j++
		}
	}

	return ops
}

// shiftBoundaries slides each run of changed lines in one input to a
// canonical place, as shift_boundaries in GNU diff does. The changed slice
// marks the changed lines of lines, and other marks those of the other
// input.
//
// A run can move down by one line when its first line equals the line
// below it. The two lines then swap roles, and the unchanged lines still
// pair up in order. Moving up works the same way with the run's last line
// and the line above it.
//
// Each run moves up as far as it can and merges with any run it meets,
// then moves down as far as it can. The run then moves back up to the last
// place where its end aligns with a run of changes in the other input. A
// replaced line thus sits next to its replacement. Without such a place,
// the run does not move back up. So a deleted copy of a repeated block
// shows as the last copy.
func shiftBoundaries(lines []string, changed, other []bool) {
	n := len(lines)

	otherChanged := func(k int) bool {
		return k >= 0 && k < len(other) && other[k]
	}

	// The index j tracks the line of other that pairs with line i of
	// lines, or len(other) past the last pair.
	i, j := 0, 0

	for {
		// Find the start of the next run.
		for i < n && !changed[i] {
			for otherChanged(j) {
				j++
			}

			i++
			j++
		}

		if i == n {
			return
		}

		start := i
		for i < n && changed[i] {
			i++
		}

		for otherChanged(j) {
			j++
		}

		var corresponding int

		for {
			runLength := i - start

			// Move the run up while the line above it matches its last
			// line, and merge it with any run above.
			for start > 0 && lines[start-1] == lines[i-1] {
				start--
				changed[start] = true
				i--
				changed[i] = false

				for start > 0 && changed[start-1] {
					start--
				}

				j--
				for otherChanged(j) {
					j--
				}
			}

			// Record the end of the run at the last place it lined up with
			// a run in other, or n when it never did.
			corresponding = n
			if otherChanged(j - 1) {
				corresponding = i
			}

			// Move the run down while its first line matches the line
			// below it, and merge it with any run below.
			for i < n && lines[start] == lines[i] {
				changed[start] = false
				start++
				changed[i] = true
				i++

				for i < n && changed[i] {
					i++
				}

				j++
				for otherChanged(j) {
					corresponding = i
					j++
				}
			}

			// A run that merged with another might move further, so repeat
			// until a pass does not change its length.
			if runLength == i-start {
				break
			}
		}

		// Move the run back up to where it lines up with a run in other.
		for corresponding < i {
			start--
			changed[start] = true
			i--
			changed[i] = false

			j--
			for otherChanged(j) {
				j--
			}
		}
	}
}

// cleared returns s resized to n elements, all false. It reuses the
// backing array of s when that array is large enough.
func cleared(s []bool, n int) []bool {
	if cap(s) < n {
		return make([]bool, n)
	}

	s = s[:n]
	clear(s)

	return s
}
