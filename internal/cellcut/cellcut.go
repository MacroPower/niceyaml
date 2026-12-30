// Package cellcut cuts a rendered row to a range of terminal cells. A
// rendered row carries the escape sequences of its styles.
//
// The package measures each grapheme cluster with [cells.First], so a cut
// counts the same cells as the [cells.Row] of the text that the row shows.
// A cluster that straddles an edge of the range becomes spaces, so cell
// left+k of the row is cell k of the cut.
//
// The package is separate from [cells] because it walks escape sequences
// with [parser]. Only the printer renders rows that hold escape sequences,
// so the other packages that import [cells] do not need the parser.
package cellcut

import (
	"strings"

	"github.com/charmbracelet/x/ansi/parser"

	"go.jacobcolvin.com/niceyaml/internal/cells"
)

// Cut returns cells left through right-1 of s. It returns "" when right is
// at or before left. A negative left counts as 0. Cut measures each
// grapheme cluster with [cells.First], so a keycap takes two cells.
// [github.com/charmbracelet/x/ansi.Cut] counts one cell for the ASCII base
// of a keycap.
//
// A cluster that straddles either edge becomes a space for each of its
// cells inside the range, so cell left+k of s is cell k of the result. The
// spaces take the place of the cluster, so they keep the style that s has
// there. A zero-width cluster at cell right falls outside the range.
//
// When right is past left, Cut keeps every byte outside a cluster, such as
// the bytes of an escape sequence. A style that s opens thus still closes.
func Cut(s string, left, right int) string {
	cut, _ := CutWidth(s, left, right)

	return cut
}

// CutWidth returns what [Cut] returns along with its width in cells, as
// [github.com/charmbracelet/x/ansi.StringWidth] measures it. A caller that
// pads the cut to a width does not need a second pass to measure it.
//
// Like Cut, CutWidth counts a negative left as 0. The width is 0 when
// right is at or before left. Otherwise, the width is right-left when s
// reaches cell right, and the cells that s has past left when s ends
// before cell right.
func CutWidth(s string, left, right int) (string, int) {
	left = max(0, left)
	if right <= left {
		return "", 0
	}

	var b strings.Builder

	state := parser.GroundState
	col, width := 0, 0

	// Each cluster that the cut drops or replaces with spaces moves kept
	// to the byte after it. The cut keeps every byte from kept up to the
	// next such cluster, so it writes them to b as one span. A cut that
	// keeps every cluster whole returns s itself.
	kept := 0

	for i := 0; i < len(s); {
		next, action := parser.Table.Transition(state, s[i])
		if action != parser.PrintAction && next != parser.Utf8State {
			state = next
			i++

			continue
		}

		cluster, w := cells.First(s[i:])

		// Cells lo through hi-1 are the cells of the cluster inside the
		// range. When the cluster straddles an edge, a space for each of
		// them takes the place of its bytes. The spaces thus keep the
		// style that s has there.
		lo, hi := max(col, left), min(col+w, right)

		switch {
		case col >= left && col < right && col+w <= right:
			width += w

		case hi > lo:
			b.WriteString(s[kept:i])
			b.WriteString(strings.Repeat(" ", hi-lo))

			kept = i + len(cluster)
			width += hi - lo

		default:
			b.WriteString(s[kept:i])

			kept = i + len(cluster)
		}

		state = parser.GroundState
		col += w
		i += len(cluster)
	}

	if kept == 0 {
		return s, width
	}

	b.WriteString(s[kept:])

	return b.String(), width
}
