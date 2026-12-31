package diff_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/diff/lcs"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

func TestDiffer_Views(t *testing.T) {
	t.Parallel()

	before := niceyaml.NewSourceFromString("a: 1\nb: 2\n")
	after := niceyaml.NewSourceFromString("a: 1\nb: 3\n")

	// The diff does not change the decoration of an input view.
	decorated := before.View()
	decorated.AddOverlay(kind.GenericHighlight, yamltest.LineRange(1, 0, 1))
	decorated.AnnotateLine(1, line.Annotation{Content: "note", Placement: line.Below})
	decorated.SetFlag(0, line.FlagInserted)

	result := yamltest.DiffLines(t, decorated, after.View())

	got := result.Unified()
	require.Equal(t, 3, got.Count())
	assert.Equal(t, map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted}, changedFlags(got))

	// A diff reads the lines of its inputs alone, so the result carries
	// only the flags of the diff. It does not carry any overlays or
	// annotations.
	for _, view := range []*line.View{got, result.Before(), result.After()} {
		for i := range view.All() {
			assert.Empty(t, view.Overlays(i))
			assert.Empty(t, view.Annotations(i))
		}
	}

	assert.Equal(t, line.FlagDefault, result.Before().Flag(0))
	assert.Len(t, decorated.Overlays(1), 1)
	assert.Len(t, decorated.Annotations(1), 1)
	assert.Equal(t, line.FlagInserted, decorated.Flag(0))

	// The diff of a diff is a diff of the lines the view holds, and it
	// ignores the flags of the first diff.
	again := yamltest.DiffLines(t, got, got)
	assert.Equal(t, 3, again.Unified().Count())
	assert.False(t, again.Stats().Changed())
	assert.Equal(t, line.FlagDefault, again.Unified().Flag(1))
}

func TestDiffer_Views_LineNumbers(t *testing.T) {
	t.Parallel()

	// An unchanged line keeps the number it has in each revision. An
	// insertion at the top of the after revision thus does not change the
	// numbers of the before view.
	result := yamltest.Diff(t, "a: 1\nb: 2\n", stringtest.LinesLF(
		"x: 0",
		"a: 1",
		"b: 2",
	))

	assert.Equal(t, []int{0, 1, 2}, yamltest.LineNumbers(result.Before()))
	assert.Equal(t, []int{1, 2, 3}, yamltest.LineNumbers(result.After()))
}

// sequenceFunc adapts an iterator to [line.Sequence]. It stands for an
// implementation from outside the line package.
type sequenceFunc iter.Seq2[int, *line.Line]

func (f sequenceFunc) All() iter.Seq2[int, *line.Line] {
	return iter.Seq2[int, *line.Line](f)
}

func TestDiffer_Diff_Sequences(t *testing.T) {
	t.Parallel()

	before := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
	))
	after := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"b: 9",
		"c: 3",
		"d: 4",
	))

	whole := stringtest.JoinLF(
		"   1 | a: 1",
		"   2 - b: 2",
		"   2 + b: 9",
		"   3 | c: 3",
		"   4 + d: 4",
	)
	afterAlone := stringtest.JoinLF(
		"   1 + a: 1",
		"   2 + b: 9",
		"   3 + c: 3",
		"   4 + d: 4",
	)

	tcs := map[string]struct {
		before    line.Sequence
		after     line.Sequence
		want      string
		wantStats diff.Stats
	}{
		"lines": {
			before:    before.Lines(),
			after:     after.Lines(),
			want:      whole,
			wantStats: diff.Stats{Added: 2, Removed: 1},
		},
		"views of every line": {
			before:    before.View(),
			after:     after.View(),
			want:      whole,
			wantStats: diff.Stats{Added: 2, Removed: 1},
		},
		"lines against a view": {
			before:    before.Lines(),
			after:     after.View(),
			want:      whole,
			wantStats: diff.Stats{Added: 2, Removed: 1},
		},
		"views of some lines": {
			before: before.View().Slice(position.NewSpan(1, 3)),
			after:  after.View().Slice(position.NewSpan(1, 3)),
			want: stringtest.JoinLF(
				"   2 - b: 2",
				"   2 + b: 9",
				"   3 | c: 3",
			),
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"views with a gap": {
			before: before.View().Slice(position.NewSpan(0, 1), position.NewSpan(2, 3)),
			after:  after.View().Slice(position.NewSpan(0, 1), position.NewSpan(2, 4)),
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   3 | c: 3",
				"   4 + d: 4",
			),
			wantStats: diff.Stats{Added: 1},
		},
		"another implementation": {
			before: sequenceFunc(func(yield func(int, *line.Line) bool) {
				_ = yield(0, before.Lines().Line(0)) && yield(2, before.Lines().Line(2))
			}),
			after: after.Lines(),
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 + b: 9",
				"   3 | c: 3",
				"   4 + d: 4",
			),
			wantStats: diff.Stats{Added: 2},
		},
		"nil sequences": {},
		"nil sequence against lines": {
			after:     after.Lines(),
			want:      afterAlone,
			wantStats: diff.Stats{Added: 4},
		},
		"nil view against a view": {
			before:    (*line.View)(nil),
			after:     after.View(),
			want:      afterAlone,
			wantStats: diff.Stats{Added: 4},
		},
		"nil pointer to lines": {
			before:    (*line.Lines)(nil),
			after:     after.Lines(),
			want:      afterAlone,
			wantStats: diff.Stats{Added: 4},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.DiffLines(t, tc.before, tc.after)

			got := result.Unified()
			assert.Equal(t, tc.want, got.String())
			assert.Equal(t, tc.wantStats, result.Stats())
			assert.Equal(t, tc.wantStats.Changed(), len(result.Changes()) > 0)

			// The result shares its lines with the inputs.
			for _, l := range got.All() {
				_, inBefore := before.View().Index(l)
				_, inAfter := after.View().Index(l)

				assert.True(t, inBefore || inAfter, "line %d", l.Number())
			}
		})
	}
}

func TestDiffer_Full(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		before string
		after  string
		want   string
		// Holds the flag of each changed line by its index in the view.
		wantFlags map[int]line.Flag
		wantStats diff.Stats
	}{
		"no changes": {
			before: "key: value\n",
			after:  "key: value\n",
			want:   "   1 | key: value",
		},
		"simple insertion": {
			before: "a: 1\n",
			after:  "a: 1\nb: 2\n",
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 + b: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagInserted},
			wantStats: diff.Stats{Added: 1},
		},
		"simple deletion": {
			before: "a: 1\nb: 2\n",
			after:  "a: 1\n",
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 - b: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagDeleted},
			wantStats: diff.Stats{Removed: 1},
		},
		"modification": {
			before: "key: old\n",
			after:  "key: new\n",
			want: stringtest.JoinLF(
				"   1 - key: old",
				"   1 + key: new",
			),
			wantFlags: map[int]line.Flag{0: line.FlagDeleted, 1: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"empty before": {
			before:    "",
			after:     "key: value\n",
			want:      "   1 + key: value",
			wantFlags: map[int]line.Flag{0: line.FlagInserted},
			wantStats: diff.Stats{Added: 1},
		},
		"empty after": {
			before:    "key: value\n",
			after:     "",
			want:      "   1 - key: value",
			wantFlags: map[int]line.Flag{0: line.FlagDeleted},
			wantStats: diff.Stats{Removed: 1},
		},
		"both empty": {
			before: "",
			after:  "",
			want:   "",
		},
		"multi-line modification": {
			before: stringtest.LinesLF(
				"first: 1",
				"second: 2",
				"third: 3",
			),
			after: stringtest.LinesLF(
				"first: 1",
				"second: changed",
				"third: 3",
			),
			want: stringtest.JoinLF(
				"   1 | first: 1",
				"   2 - second: 2",
				"   2 + second: changed",
				"   3 | third: 3",
			),
			wantFlags: map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"multiple scattered changes": {
			before: stringtest.Input(`
				first: 1
				second: 2
				third: 3
				fourth: 4
				fifth: 5
			`),
			after: stringtest.Input(`
				first: changed1
				second: 2
				third: changed3
				fourth: 4
				fifth: changed5
			`),
			want: stringtest.JoinLF(
				"   1 - first: 1",
				"   1 + first: changed1",
				"   2 | second: 2",
				"   3 - third: 3",
				"   3 + third: changed3",
				"   4 | fourth: 4",
				"   5 - fifth: 5",
				"   5 + fifth: changed5",
			),
			wantFlags: map[int]line.Flag{
				0: line.FlagDeleted,
				1: line.FlagInserted,
				3: line.FlagDeleted,
				4: line.FlagInserted,
				6: line.FlagDeleted,
				7: line.FlagInserted,
			},
			wantStats: diff.Stats{Added: 3, Removed: 3},
		},
		"consecutive insertions": {
			before: stringtest.Input(`
				before: 1
				after: 2
			`),
			after: stringtest.Input(`
				before: 1
				new1: a
				new2: b
				new3: c
				after: 2
			`),
			want: stringtest.JoinLF(
				"   1 | before: 1",
				"   2 + new1: a",
				"   3 + new2: b",
				"   4 + new3: c",
				"   5 | after: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagInserted, 2: line.FlagInserted, 3: line.FlagInserted},
			wantStats: diff.Stats{Added: 3},
		},
		"consecutive deletions": {
			before: stringtest.Input(`
				before: 1
				old1: a
				old2: b
				old3: c
				after: 2
			`),
			after: stringtest.Input(`
				before: 1
				after: 2
			`),
			want: stringtest.JoinLF(
				"   1 | before: 1",
				"   2 - old1: a",
				"   3 - old2: b",
				"   4 - old3: c",
				"   2 | after: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagDeleted, 3: line.FlagDeleted},
			wantStats: diff.Stats{Removed: 3},
		},
		"nested yaml structure": {
			before: stringtest.Input(`
				metadata:
				  name: myapp
				  namespace: default
				spec:
				  replicas: 3
				  template:
				    image: nginx:1.19
			`),
			after: stringtest.Input(`
				metadata:
				  name: myapp
				  namespace: production
				spec:
				  replicas: 5
				  template:
				    image: nginx:1.21
			`),
			want: stringtest.JoinLF(
				"   1 | metadata:",
				"   2 |   name: myapp",
				"   3 -   namespace: default",
				"   3 +   namespace: production",
				"   4 | spec:",
				"   5 -   replicas: 3",
				"   5 +   replicas: 5",
				"   6 |   template:",
				"   7 -     image: nginx:1.19",
				"   7 +     image: nginx:1.21",
			),
			wantFlags: map[int]line.Flag{
				2: line.FlagDeleted,
				3: line.FlagInserted,
				5: line.FlagDeleted,
				6: line.FlagInserted,
				8: line.FlagDeleted,
				9: line.FlagInserted,
			},
			wantStats: diff.Stats{Added: 3, Removed: 3},
		},
		"change at beginning": {
			before: stringtest.Input(`
				first: old
				second: 2
				third: 3
				fourth: 4
			`),
			after: stringtest.Input(`
				first: new
				second: 2
				third: 3
				fourth: 4
			`),
			want: stringtest.JoinLF(
				"   1 - first: old",
				"   1 + first: new",
				"   2 | second: 2",
				"   3 | third: 3",
				"   4 | fourth: 4",
			),
			wantFlags: map[int]line.Flag{0: line.FlagDeleted, 1: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"change at end": {
			before: stringtest.Input(`
				first: 1
				second: 2
				third: 3
				fourth: old
			`),
			after: stringtest.Input(`
				first: 1
				second: 2
				third: 3
				fourth: new
			`),
			want: stringtest.JoinLF(
				"   1 | first: 1",
				"   2 | second: 2",
				"   3 | third: 3",
				"   4 - fourth: old",
				"   4 + fourth: new",
			),
			wantFlags: map[int]line.Flag{3: line.FlagDeleted, 4: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"yaml with list items": {
			before: stringtest.Input(`
				items:
				  - name: item1
				    value: 100
				  - name: item2
				    value: 200
			`),
			after: stringtest.Input(`
				items:
				  - name: item1
				    value: 150
				  - name: item2
				    value: 200
			`),
			want: stringtest.JoinLF(
				"   1 | items:",
				"   2 |   - name: item1",
				"   3 -     value: 100",
				"   3 +     value: 150",
				"   4 |   - name: item2",
				"   5 |     value: 200",
			),
			wantFlags: map[int]line.Flag{2: line.FlagDeleted, 3: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"insert and delete in same region": {
			before: stringtest.Input(`
				keep1: a
				delete1: x
				delete2: y
				keep2: b
			`),
			after: stringtest.Input(`
				keep1: a
				insert1: p
				insert2: q
				keep2: b
			`),
			want: stringtest.JoinLF(
				"   1 | keep1: a",
				"   2 - delete1: x",
				"   3 - delete2: y",
				"   2 + insert1: p",
				"   3 + insert2: q",
				"   4 | keep2: b",
			),
			wantFlags: map[int]line.Flag{
				1: line.FlagDeleted,
				2: line.FlagDeleted,
				3: line.FlagInserted,
				4: line.FlagInserted,
			},
			wantStats: diff.Stats{Added: 2, Removed: 2},
		},
		"trailing blank line added": {
			before: "a: 1\n",
			after:  "a: 1\n\n",
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 + ",
			),
			wantFlags: map[int]line.Flag{1: line.FlagInserted},
			wantStats: diff.Stats{Added: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after)

			got := result.Unified()
			assert.Equal(t, tc.want, got.String())
			assert.Equal(t, tc.wantFlags, changedFlags(got))
			assert.Equal(t, tc.wantStats, result.Stats())
			assert.Equal(t, tc.wantStats != diff.Stats{}, result.Stats().Changed())
			assert.Equal(t, tc.wantStats.Changed(), len(result.Changes()) > 0)
		})
	}
}

func TestDiffer_Hunks(t *testing.T) {
	t.Parallel()

	tenLines := stringtest.Input(`
		l1: 1
		l2: 2
		l3: 3
		l4: 4
		l5: 5
		l6: 6
		l7: 7
		l8: 8
		l9: 9
		l10: 10
	`)
	// Deletes l2, inserts a line after l5, and changes l9.
	threeChanges := stringtest.Input(`
		l1: 1
		l3: 3
		l4: 4
		l5: 5
		new: x
		l6: 6
		l7: 7
		l8: 8
		l9: changed
		l10: 10
	`)

	fiveLines := stringtest.Input(`
		line1: 1
		line2: 2
		line3: old
		line4: 4
		line5: 5
	`)
	// Changes line3.
	oneChange := stringtest.Input(`
		line1: 1
		line2: 2
		line3: new
		line4: 4
		line5: 5
	`)

	tcs := map[string]struct {
		before      string
		after       string
		context     int
		wantLen     int
		flags       map[int]line.Flag
		annotations map[int]string
	}{
		"context 0 shows only changes": {
			before:      fiveLines,
			after:       oneChange,
			context:     0,
			wantLen:     2,
			flags:       map[int]line.Flag{2: line.FlagDeleted, 3: line.FlagInserted},
			annotations: map[int]string{2: "@@ -3 +3 @@"},
		},
		"context 1 adds a line on each side": {
			before:  fiveLines,
			after:   oneChange,
			context: 1,
			wantLen: 4,
			flags: map[int]line.Flag{
				1: line.FlagDefault,
				2: line.FlagDeleted,
				3: line.FlagInserted,
				4: line.FlagDefault,
			},
			annotations: map[int]string{1: "@@ -2,3 +2,3 @@"},
		},
		"context 2 adds two lines on each side": {
			before:  fiveLines,
			after:   oneChange,
			context: 2,
			wantLen: 6,
			flags: map[int]line.Flag{
				0: line.FlagDefault,
				1: line.FlagDefault,
				2: line.FlagDeleted,
				3: line.FlagInserted,
				4: line.FlagDefault,
				5: line.FlagDefault,
			},
			annotations: map[int]string{0: "@@ -1,5 +1,5 @@"},
		},
		"no changes returns empty": {
			before:  "key: value\n",
			after:   "key: value\n",
			context: 3,
		},
		"negative context treated as zero": {
			before: stringtest.Input(`
				line1: 1
				line2: old
				line3: 3
			`),
			after: stringtest.Input(`
				line1: 1
				line2: new
				line3: 3
			`),
			context:     -5,
			wantLen:     2,
			flags:       map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted},
			annotations: map[int]string{1: "@@ -2 +2 @@"},
		},
		"append reports line before insertion with zero count": {
			before: stringtest.Input(`
				a: 1
				b: 2
				c: 3
			`),
			after: stringtest.Input(`
				a: 1
				b: 2
				c: 3
				d: 4
				e: 5
			`),
			context:     0,
			wantLen:     2,
			flags:       map[int]line.Flag{3: line.FlagInserted, 4: line.FlagInserted},
			annotations: map[int]string{3: "@@ -3,0 +4,2 @@"},
		},
		"deletion reports line before removal with zero count": {
			before: stringtest.Input(`
				a: 1
				b: 2
				c: 3
			`),
			after: stringtest.Input(`
				a: 1
				c: 3
			`),
			context:     0,
			wantLen:     1,
			flags:       map[int]line.Flag{1: line.FlagDeleted},
			annotations: map[int]string{1: "@@ -2 +1,0 @@"},
		},
		"insertion at start reports zero line": {
			before: stringtest.Input(`
				a: 1
				b: 2
			`),
			after: stringtest.Input(`
				x: 0
				a: 1
				b: 2
			`),
			context:     0,
			wantLen:     1,
			flags:       map[int]line.Flag{0: line.FlagInserted},
			annotations: map[int]string{0: "@@ -0,0 +1 @@"},
		},
		"insertion into empty file": {
			before:      "",
			after:       "a: 1\n",
			context:     0,
			wantLen:     1,
			flags:       map[int]line.Flag{0: line.FlagInserted},
			annotations: map[int]string{0: "@@ -0,0 +1 @@"},
		},
		"deletion to empty file": {
			before:      "a: 1\nb: 2\n",
			after:       "",
			context:     0,
			wantLen:     2,
			flags:       map[int]line.Flag{0: line.FlagDeleted, 1: line.FlagDeleted},
			annotations: map[int]string{0: "@@ -1,2 +0,0 @@"},
		},
		"delete trailing repeated list item": {
			before: stringtest.Input(`
				containers:
				  - name: app
				    image: nginx
				    ports:
				      - containerPort: 80
				  - name: sidecar
				    image: nginx
				    ports:
				      - containerPort: 80
			`),
			after: stringtest.Input(`
				containers:
				  - name: app
				    image: nginx
				    ports:
				      - containerPort: 80
			`),
			context: 0,
			wantLen: 4,
			flags: map[int]line.Flag{
				5: line.FlagDeleted,
				6: line.FlagDeleted,
				7: line.FlagDeleted,
				8: line.FlagDeleted,
			},
			annotations: map[int]string{5: "@@ -6,4 +5,0 @@"},
		},
		"insert trailing repeated list item": {
			before: stringtest.Input(`
				containers:
				  - name: app
				    image: nginx
				    ports:
				      - containerPort: 80
			`),
			after: stringtest.Input(`
				containers:
				  - name: app
				    image: nginx
				    ports:
				      - containerPort: 80
				  - name: sidecar
				    image: nginx
				    ports:
				      - containerPort: 80
			`),
			context: 0,
			wantLen: 4,
			flags: map[int]line.Flag{
				5: line.FlagInserted,
				6: line.FlagInserted,
				7: line.FlagInserted,
				8: line.FlagInserted,
			},
			annotations: map[int]string{5: "@@ -5,0 +6,4 @@"},
		},
		"three hunks without context": {
			before:  tenLines,
			after:   threeChanges,
			context: 0,
			wantLen: 4,
			flags: map[int]line.Flag{
				1:  line.FlagDeleted,
				5:  line.FlagInserted,
				9:  line.FlagDeleted,
				10: line.FlagInserted,
			},
			annotations: map[int]string{
				1: "@@ -2 +1,0 @@",
				5: "@@ -5,0 +5 @@",
				9: "@@ -9 +9 @@",
			},
		},
		"three hunks with context": {
			before:  tenLines,
			after:   threeChanges,
			context: 1,
			wantLen: 10,
			flags: map[int]line.Flag{
				0:  line.FlagDefault,
				1:  line.FlagDeleted,
				2:  line.FlagDefault,
				4:  line.FlagDefault,
				5:  line.FlagInserted,
				6:  line.FlagDefault,
				8:  line.FlagDefault,
				9:  line.FlagDeleted,
				10: line.FlagInserted,
				11: line.FlagDefault,
			},
			annotations: map[int]string{
				0: "@@ -1,3 +1,2 @@",
				4: "@@ -5,2 +4,3 @@",
				8: "@@ -8,3 +8,3 @@",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after)
			got := result.Hunks(tc.context)

			// The hunks keep the indices of the unified view.
			require.NotNil(t, got)
			assertSameContent(t, result.Unified(), got)

			assert.Equal(t, tc.wantLen, got.Count())

			for lineIdx, wantFlag := range tc.flags {
				assert.True(t, got.Contains(lineIdx), "line %d not held", lineIdx)
				assert.Equal(t, wantFlag, got.Flag(lineIdx), "flag mismatch at line %d", lineIdx)
			}

			for lineIdx, wantAnnotation := range tc.annotations {
				anns := got.Annotations(lineIdx)
				require.NotEmpty(t, anns, "expected annotation at line %d", lineIdx)
				assert.Equal(t, wantAnnotation, anns[0].Content)
			}

			assert.Len(t, hunkHeaders(got), len(tc.annotations), "one header for each hunk")

			if tc.wantLen == 0 {
				// The empty view takes decoration as any other view does.
				got.AddOverlay(kind.GenericHighlight, yamltest.LineRange(0, 0, 1))
				assert.Empty(t, got.String())
			}
		})
	}
}

func TestDiffResult_HunksOf(t *testing.T) {
	t.Parallel()

	// The diff changes l2 of fourteen lines, so the unified view shows the
	// before and after l2 on rows 1 and 2, and l12 on row 12.
	lines := make([]string, 0, 14)
	for n := 1; n <= 14; n++ {
		lines = append(lines, fmt.Sprintf("l%d: %d", n, n))
	}

	before := stringtest.LinesLF(lines...)

	lines[1] = "l2: changed"
	after := stringtest.LinesLF(lines...)

	// The func errorAt marks the columns cols of line i of the after
	// revision with an error, as a validation of that revision does.
	errorAt := func(i int, cols position.Span) func(result *diff.Result, beforeView, afterView *line.View) *line.View {
		return func(result *diff.Result, beforeView, afterView *line.View) *line.View {
			afterView.AnnotateLine(i, yamltest.ErrorAnnotation(cols, "bad"))

			view := result.Unified()
			result.Carry(view, beforeView, afterView)

			return view
		}
	}

	tcs := map[string]struct {
		view    func(result *diff.Result, beforeView, afterView *line.View) *line.View
		want    string
		context int
	}{
		"unified view gives the hunks of the changes": {
			view: func(result *diff.Result, _, _ *line.View) *line.View { return result.Unified() },
			want: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"   3 | l3: 3",
			),
			context: 1,
		},
		"error on an unchanged row gets a hunk of its own": {
			view: errorAt(11, position.NewSpan(5, 7)),
			want: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"   3 | l3: 3",
				"     | @@ -11,3 +11,3 @@",
				"  11 | l11: 11",
				"  12 | l12: 12",
				"     |      ^^ bad",
				"  13 | l13: 13",
			),
			context: 1,
		},
		"error with no context": {
			view: errorAt(11, position.NewSpan(5, 7)),
			want: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"     | @@ -12 +12 @@",
				"  12 | l12: 12",
				"     |      ^^ bad",
			),
		},
		"error near a change joins its hunk": {
			view: errorAt(3, position.NewSpan(4, 5)),
			want: stringtest.JoinLF(
				"     | @@ -1,5 +1,5 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"   3 | l3: 3",
				"   4 | l4: 4",
				"     |     ^ bad",
				"   5 | l5: 5",
			),
			context: 1,
		},
		"header stays above a carried note": {
			view: func(result *diff.Result, beforeView, afterView *line.View) *line.View {
				afterView.AnnotateLine(9, line.Annotation{Content: "note", Placement: line.Above})

				view := result.Unified()
				result.Carry(view, beforeView, afterView)

				return view
			},
			want: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"     | @@ -10 +10 @@",
				"     | note",
				"  10 | l10: 10",
			),
		},
		// An error excerpt counts the problems it does not mark on a line
		// in a separator below that line. The separator labels the line
		// and not a gap.
		"a separator below a row stays with its row": {
			view: func(result *diff.Result, beforeView, afterView *line.View) *line.View {
				afterView.AnnotateLine(
					11,
					yamltest.ErrorAnnotation(position.NewSpan(5, 7), "bad"),
					line.Annotation{Content: "and 2 more on this line", Kind: kind.UISeparator, Placement: line.Below},
					line.Annotation{Content: "...", Kind: kind.UISeparator, Placement: line.Above},
				)

				view := result.Unified()
				result.Carry(view, beforeView, afterView)

				return view
			},
			want: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"     | @@ -12 +12 @@",
				"  12 | l12: 12",
				"     |      ^^ bad",
				"     | and 2 more on this line",
			),
		},
		"hunks of hunks match the hunks": {
			view: func(result *diff.Result, beforeView, afterView *line.View) *line.View {
				return result.HunksOf(errorAt(11, position.NewSpan(5, 7))(result, beforeView, afterView), 1)
			},
			want: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"   3 | l3: 3",
				"     | @@ -11,3 +11,3 @@",
				"  11 | l11: 11",
				"  12 | l12: 12",
				"     |      ^^ bad",
				"  13 | l13: 13",
			),
			context: 1,
		},
		"context stops at the rows the view leaves out": {
			view: func(result *diff.Result, _, _ *line.View) *line.View {
				return result.Hunks(1)
			},
			want: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   2 + l2: changed",
				"   3 | l3: 3",
			),
			context: 3,
		},
		// The slice leaves out row 1, the deleted l2, so the context of
		// the inserted l2 stops there and leaves l1 out. Each header
		// counts the lines that its hunk holds.
		"a slice of two spans stops at the gap": {
			view: func(result *diff.Result, _, _ *line.View) *line.View {
				return result.Unified().Slice(position.NewSpan(0, 1), position.NewSpan(2, 6))
			},
			want: stringtest.JoinLF(
				"     | @@ -3,3 +2,4 @@",
				"   2 + l2: changed",
				"   3 | l3: 3",
				"   4 | l4: 4",
				"   5 | l5: 5",
			),
			context: 3,
		},
		"a slice without the inserted row": {
			view: func(result *diff.Result, _, _ *line.View) *line.View {
				return result.Unified().Slice(position.NewSpan(0, 2), position.NewSpan(3, 6))
			},
			want: stringtest.JoinLF(
				"     | @@ -1,2 +1 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
			),
			context: 3,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			beforeView := niceyaml.NewSourceFromString(before).View()
			afterView := niceyaml.NewSourceFromString(after).View()
			result := yamltest.DiffLines(t, beforeView, afterView)

			view := tc.view(result, beforeView, afterView)
			assert.Equal(t, tc.want, result.HunksOf(view, tc.context).String())
		})
	}
}

func TestDiffResult_HunksOf_KeepsClip(t *testing.T) {
	t.Parallel()

	long := "k: " + strings.Repeat("x", 60)

	tcs := map[string]struct {
		before, after string
		// The row of the unified view that shows the long line. An error
		// marks a column near its end.
		row int
	}{
		"long row inside a hunk": {
			before: stringtest.LinesLF("a: 1", long),
			after:  stringtest.LinesLF("a: 2", long),
			row:    2,
		},
		// The hunk header sits above the long row, and the clip does not
		// center a window on it.
		"long row that starts a hunk": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3", long),
			after:  stringtest.LinesLF("a: 2", "b: 2", "c: 3", long),
			row:    4,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after)

			view := result.Unified()
			view.AnnotateLine(tc.row, yamltest.ErrorAnnotation(position.NewSpan(50, 51), "bad"))

			clipped := view.Clip(20)
			hunks := result.HunksOf(clipped, 0)

			assert.Equal(t, 20, hunks.ClipCols())
			assert.Equal(t, clipped.Windows(tc.row), hunks.Windows(tc.row))
			assert.Equal(t, result.HunksOf(view, 0).Clip(20).String(), hunks.String())
		})
	}
}

func TestDiffResult_HunksOf_MarksAgreeWithViewHunks(t *testing.T) {
	t.Parallel()

	// The diff changes k10 of twenty lines, so the hunks at context 3
	// start with a header above the context row of k7.
	lines := make([]string, 0, 20)
	for n := 1; n <= 20; n++ {
		lines = append(lines, fmt.Sprintf("k%d: %d", n, n))
	}

	before := stringtest.LinesLF(lines...)

	lines[9] = "k10: changed"
	after := stringtest.LinesLF(lines...)

	result := yamltest.Diff(t, before, after)
	hunks := result.Hunks(3)

	// View.Hunks does not count the header as a mark, so it forms the same
	// hunk as HunksOf. It cannot recompute the header, so it drops the
	// header.
	assert.Equal(t, stringtest.JoinLF(
		"  10 - k10: 10",
		"  10 + k10: changed",
	), hunks.Hunks(0).String())
	assert.Equal(t, stringtest.JoinLF(
		"     | @@ -10 +10 @@",
		"  10 - k10: 10",
		"  10 + k10: changed",
	), result.HunksOf(hunks, 0).String())
}

func TestDiffResult_HunksOf_Panics(t *testing.T) {
	t.Parallel()

	result := yamltest.Diff(t, "a: 1\n", "a: 2\n")
	other := niceyaml.NewSourceFromString("a: 1\n").View()

	require.Panics(t, func() { result.HunksOf(other, 1) })
}

func TestDiffResult_PaneHunks(t *testing.T) {
	t.Parallel()

	// The func numbered returns n lines, "k1: 1" through "kn: n".
	numbered := func(n int) []string {
		lines := make([]string, 0, n)
		for i := 1; i <= n; i++ {
			lines = append(lines, fmt.Sprintf("k%d: %d", i, i))
		}

		return lines
	}

	twelve := numbered(12)

	tcs := map[string]struct {
		before, after         string
		wantBefore, wantAfter string
		// The rows that View.Hunks of each pane alone holds.
		wantAloneBefore, wantAloneAfter []int
		context                         int
	}{
		// The insertion flags only rows of the after pane, and the
		// deletion flags only rows of the before pane. The hunks of each
		// pane alone thus lose the context of the change in the other
		// pane.
		"insertion and deletion keep both panes aligned": {
			before: stringtest.LinesLF(twelve...),
			after: stringtest.LinesLF(slices.Concat(
				twelve[:3], []string{"new1: x", "new2: y"}, twelve[3:8], twelve[9:],
			)...),
			context: 1,
			wantBefore: stringtest.JoinLF(
				"     | @@ -3,2 +3,4 @@",
				"   3 | k3: 3",
				"     | ",
				"     | ",
				"   4 | k4: 4",
				"     | @@ -8,3 +10,2 @@",
				"   8 | k8: 8",
				"   9 - k9: 9",
				"  10 | k10: 10",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -3,2 +3,4 @@",
				"   3 | k3: 3",
				"   4 + new1: x",
				"   5 + new2: y",
				"   6 | k4: 4",
				"     | @@ -8,3 +10,2 @@",
				"  10 | k8: 8",
				"     | ",
				"  11 | k10: 10",
			),
			wantAloneBefore: []int{9, 10, 11},
			wantAloneAfter:  []int{2, 3, 4, 5},
		},
		"modified lines share rows": {
			before:  stringtest.LinesLF(twelve...),
			after:   stringtest.LinesLF(slices.Concat(twelve[:5], []string{"k6: x", "k7: y"}, twelve[7:])...),
			context: 0,
			wantBefore: stringtest.JoinLF(
				"     | @@ -6,2 +6,2 @@",
				"   6 - k6: 6",
				"   7 - k7: 7",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -6,2 +6,2 @@",
				"   6 + k6: x",
				"   7 + k7: y",
			),
			wantAloneBefore: []int{5, 6},
			wantAloneAfter:  []int{5, 6},
		},
		"changes within twice the context share a hunk": {
			before:  stringtest.LinesLF(twelve...),
			after:   stringtest.LinesLF(slices.Concat(twelve[:3], twelve[4:6], twelve[7:])...),
			context: 1,
			wantBefore: stringtest.JoinLF(
				"     | @@ -3,6 +3,4 @@",
				"   3 | k3: 3",
				"   4 - k4: 4",
				"   5 | k5: 5",
				"   6 | k6: 6",
				"   7 - k7: 7",
				"   8 | k8: 8",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -3,6 +3,4 @@",
				"   3 | k3: 3",
				"     | ",
				"   4 | k5: 5",
				"   5 | k6: 6",
				"     | ",
				"   6 | k8: 8",
			),
			wantAloneBefore: []int{2, 3, 4, 5, 6, 7},
		},
		"no changes": {
			before: stringtest.LinesLF(twelve...),
			after:  stringtest.LinesLF(twelve...),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after)

			left, right := result.PaneHunks(tc.context)
			assert.Equal(t, tc.wantBefore, left.String())
			assert.Equal(t, tc.wantAfter, right.String())

			// Both results hold the same rows and keep the indices of
			// their panes.
			assert.Equal(t, heldRows(left), heldRows(right))
			assertSameContent(t, result.Before(), left)
			assertSameContent(t, result.After(), right)

			assert.Equal(t, tc.wantAloneBefore, heldRows(result.Before().Hunks(tc.context)))
			assert.Equal(t, tc.wantAloneAfter, heldRows(result.After().Hunks(tc.context)))

			// Without a gap, the headers match the unified hunks.
			assert.Equal(t, hunkHeaders(result.Hunks(tc.context)), hunkHeaders(left))
			assert.Equal(t, hunkHeaders(left), hunkHeaders(right))
		})
	}
}

func TestDiffResult_PaneHunksOf(t *testing.T) {
	t.Parallel()

	// The diff changes l2 of fourteen lines, so row 1 of each pane shows
	// l2 and row 11 shows l12.
	lines := make([]string, 0, 14)
	for n := 1; n <= 14; n++ {
		lines = append(lines, fmt.Sprintf("l%d: %d", n, n))
	}

	before := stringtest.LinesLF(lines...)

	lines[1] = "l2: changed"
	after := stringtest.LinesLF(lines...)

	// The func carried returns the panes with the marks of the inputs.
	carried := func(result *diff.Result, beforeView, afterView *line.View) (*line.View, *line.View) {
		left, right := result.Before(), result.After()
		result.Carry(left, beforeView, afterView)
		result.Carry(right, beforeView, afterView)

		return left, right
	}

	tcs := map[string]struct {
		mark                  func(beforeView, afterView *line.View)
		panes                 func(result *diff.Result, beforeView, afterView *line.View) (*line.View, *line.View)
		wantBefore, wantAfter string
		context               int
	}{
		"panes give the hunks of the changes": {
			panes: func(result *diff.Result, _, _ *line.View) (*line.View, *line.View) {
				return result.Before(), result.After()
			},
			context: 1,
			wantBefore: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   3 | l3: 3",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 + l2: changed",
				"   3 | l3: 3",
			),
		},
		"error in the after pane gets a hunk in both panes": {
			mark: func(_, afterView *line.View) {
				afterView.AnnotateLine(11, yamltest.ErrorAnnotation(position.NewSpan(5, 7), "bad"))
			},
			panes: carried,
			wantBefore: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 - l2: 2",
				"     | @@ -12 +12 @@",
				"  12 | l12: 12",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 + l2: changed",
				"     | @@ -12 +12 @@",
				"  12 | l12: 12",
				"     |      ^^ bad",
			),
		},
		"error in the before pane gets a hunk in both panes": {
			mark: func(beforeView, _ *line.View) {
				beforeView.AnnotateLine(9, yamltest.ErrorAnnotation(position.NewSpan(0, 3), "bad"))
			},
			panes: carried,
			wantBefore: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 - l2: 2",
				"     | @@ -10 +10 @@",
				"  10 | l10: 10",
				"     | ^^^ bad",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -2 +2 @@",
				"   2 + l2: changed",
				"     | @@ -10 +10 @@",
				"  10 | l10: 10",
			),
		},
		"hunks of pane hunks match the pane hunks": {
			mark: func(_, afterView *line.View) {
				afterView.AnnotateLine(11, yamltest.ErrorAnnotation(position.NewSpan(5, 7), "bad"))
			},
			panes: func(result *diff.Result, beforeView, afterView *line.View) (*line.View, *line.View) {
				left, right := carried(result, beforeView, afterView)

				return result.PaneHunksOf(left, right, 1)
			},
			context: 1,
			wantBefore: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 - l2: 2",
				"   3 | l3: 3",
				"     | @@ -11,3 +11,3 @@",
				"  11 | l11: 11",
				"  12 | l12: 12",
				"  13 | l13: 13",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -1,3 +1,3 @@",
				"   1 | l1: 1",
				"   2 + l2: changed",
				"   3 | l3: 3",
				"     | @@ -11,3 +11,3 @@",
				"  11 | l11: 11",
				"  12 | l12: 12",
				"     |      ^^ bad",
				"  13 | l13: 13",
			),
		},
		// The after pane leaves out row 0, so context stops there in both
		// panes.
		"a row that one pane leaves out is a gap": {
			panes: func(result *diff.Result, _, _ *line.View) (*line.View, *line.View) {
				return result.Before(), result.After().Slice(position.NewSpan(1, 14))
			},
			context: 1,
			wantBefore: stringtest.JoinLF(
				"     | @@ -2,2 +2,2 @@",
				"   2 - l2: 2",
				"   3 | l3: 3",
			),
			wantAfter: stringtest.JoinLF(
				"     | @@ -2,2 +2,2 @@",
				"   2 + l2: changed",
				"   3 | l3: 3",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			beforeView := niceyaml.NewSourceFromString(before).View()
			afterView := niceyaml.NewSourceFromString(after).View()
			result := yamltest.DiffLines(t, beforeView, afterView)

			if tc.mark != nil {
				tc.mark(beforeView, afterView)
			}

			left, right := tc.panes(result, beforeView, afterView)
			gotBefore, gotAfter := result.PaneHunksOf(left, right, tc.context)

			assert.Equal(t, tc.wantBefore, gotBefore.String())
			assert.Equal(t, tc.wantAfter, gotAfter.String())
		})
	}
}

func TestDiffResult_PaneHunksOf_KeepsClip(t *testing.T) {
	t.Parallel()

	long := "k: " + strings.Repeat("x", 60)
	result := yamltest.Diff(t, stringtest.LinesLF("a: 1", long), stringtest.LinesLF("a: 2", long))

	left, right := result.Before().Clip(20), result.After().Clip(30)
	gotBefore, gotAfter := result.PaneHunksOf(left, right, 1)

	assert.Equal(t, 20, gotBefore.ClipCols())
	assert.Equal(t, 30, gotAfter.ClipCols())
}

func TestDiffResult_PaneHunks_HeldLines(t *testing.T) {
	t.Parallel()

	// Each side holds lines 1-2 and 6-7 of a seven-line file.
	sevenLines := stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
		"e: 5",
		"f: 6",
		"g: 7",
	)
	gapped := []position.Span{position.NewSpan(0, 2), position.NewSpan(5, 7)}

	tcs := map[string]struct {
		after       string
		context     int
		want        []string
		wantUnified []string
	}{
		// The panes pair line 2 with line 2 and line 6 with line 6, so the
		// gap splits them between two rows. The unified view lists both
		// deletes ahead of both inserts, so the gap splits it inside the
		// run, and its hunks differ from the pane hunks.
		"changes on both sides of the gap": {
			after: stringtest.LinesLF(
				"a: 1",
				"b: 9",
				"c: 3",
				"d: 4",
				"e: 5",
				"f: 9",
				"g: 7",
			),
			want:        []string{"@@ -2 +2 @@", "@@ -6 +6 @@"},
			wantUnified: []string{"@@ -2 +1,0 @@", "@@ -6 +2 @@", "@@ -6,0 +6 @@"},
		},
		"context stops at the gap": {
			after: stringtest.LinesLF(
				"a: 1",
				"b: 9",
				"c: 3",
				"d: 4",
				"e: 5",
				"f: 6",
				"g: 8",
			),
			context:     1,
			want:        []string{"@@ -1,2 +1,2 @@", "@@ -6,2 +6,2 @@"},
			wantUnified: []string{"@@ -1,2 +1,2 @@", "@@ -6,2 +6,2 @@"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			beforeView := niceyaml.NewSourceFromString(sevenLines).View().Slice(gapped...)
			afterView := niceyaml.NewSourceFromString(tc.after).View().Slice(gapped...)

			result := yamltest.DiffLines(t, beforeView, afterView)

			left, right := result.PaneHunks(tc.context)
			assert.Equal(t, tc.want, hunkHeaders(left))
			assert.Equal(t, tc.want, hunkHeaders(right))
			assert.Equal(t, tc.wantUnified, hunkHeaders(result.Hunks(tc.context)))
		})
	}
}

func TestDiffResult_PaneHunksOf_Panics(t *testing.T) {
	t.Parallel()

	result := yamltest.Diff(t, "a: 1\n", "a: 2\n")

	tcs := map[string]struct {
		before, after *line.View
	}{
		"panes swapped":    {before: result.After(), after: result.Before()},
		"unified view":     {before: result.Unified(), after: result.After()},
		"view of an input": {before: result.Before(), after: niceyaml.NewSourceFromString("a: 2\n").View()},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.Panics(t, func() { result.PaneHunksOf(tc.before, tc.after, 1) })
		})
	}
}

func TestDiffResult_HunksKeepUnifiedIndices(t *testing.T) {
	t.Parallel()

	before := stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
		"e: 5",
	)

	tcs := map[string]struct {
		after    string
		mark     int
		wantHeld []int
	}{
		"changes": {
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
				"d: 4",
				"e: 6",
			),
			mark:     5,
			wantHeld: []int{3, 4, 5},
		},
		"no changes": {
			after: before,
			mark:  4,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, before, tc.after)

			unified := result.Unified()
			got := result.Hunks(1)
			assertSameContent(t, unified, got)

			var held []int

			for i, l := range got.All() {
				held = append(held, i)

				assert.Same(t, unified.Line(i), l, "line %d", i)
			}

			assert.Equal(t, tc.wantHeld, held)

			// A unified index marks the same line in the hunks.
			got.AddOverlay(kind.GenericHighlight, yamltest.LineRange(tc.mark, 0, 1))

			for i := range unified.All() {
				if i == tc.mark {
					assert.NotEmpty(t, got.Overlays(i), "line %d", i)
				} else {
					assert.Empty(t, got.Overlays(i), "line %d", i)
				}
			}
		})
	}
}

func TestDiffer_HunksOfPartOfASource(t *testing.T) {
	t.Parallel()

	// The second document starts after the separator on line 4, so its
	// body lines are 5, 6, and 7 in the file.
	head := stringtest.LinesLF(
		"x: 1",
		"y: 2",
		"z: 3",
	)
	body := stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
	)
	changed := stringtest.LinesLF(
		"a: 1",
		"b: 9",
		"c: 3",
	)

	tcs := map[string]struct {
		// Holds the second document of the before side, when it is not
		// body.
		before string
		// Holds the first document of the after side, when it is not head.
		afterHead string
		after     string
		context   int
		want      []string
	}{
		"modify one line": {
			after: changed,
			want:  []string{"@@ -6 +6 @@"},
		},
		"insert after the separator": {
			after: stringtest.LinesLF(
				"w: 0",
				"a: 1",
				"b: 2",
				"c: 3",
			),
			want: []string{"@@ -4,0 +5 @@"},
		},
		"append at end": {
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
				"d: 4",
			),
			want: []string{"@@ -7,0 +8 @@"},
		},
		"delete the last line": {
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
			),
			want: []string{"@@ -7 +6,0 @@"},
		},
		"two separate hunks": {
			before: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
				"d: 4",
				"e: 5",
			),
			after: stringtest.LinesLF(
				"a: 0",
				"b: 2",
				"c: 3",
				"d: 4",
				"e: 0",
			),
			want: []string{"@@ -5 +5 @@", "@@ -9 +9 @@"},
		},
		"context 1": {
			after:   changed,
			context: 1,
			want:    []string{"@@ -5,3 +5,3 @@"},
		},
		"earlier document grew": {
			afterHead: head + stringtest.LinesLF("v: 4", "u: 5"),
			after:     changed,
			want:      []string{"@@ -6 +8 @@"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := niceyaml.NewSourceFromString(head + "---\n" + cmp.Or(tc.before, body))
			after := niceyaml.NewSourceFromString(cmp.Or(tc.afterHead, head) + "---\n" + tc.after)

			beforeDocs := yamltest.Documents(t, before, 2)
			afterDocs := yamltest.Documents(t, after, 2)

			got := yamltest.DiffLines(t, beforeDocs[1].View(), afterDocs[1].View()).Hunks(tc.context)
			assert.Equal(t, tc.want, hunkHeaders(got))

			// With the same first document, a diff of the whole file names
			// the same lines.
			if tc.afterHead == "" {
				whole := yamltest.DiffLines(t, before.Lines(), after.Lines()).Hunks(tc.context)
				assert.Equal(t, tc.want, hunkHeaders(whole))
			}
		})
	}
}

func TestDiffer_HunksOfHeldLines(t *testing.T) {
	t.Parallel()

	// One before side holds lines 4-6 of a six-line file.
	sixLines := stringtest.LinesLF(
		"x: 1",
		"y: 2",
		"z: 3",
		"a: 1",
		"b: 2",
		"c: 3",
	)
	lastThree := []position.Span{position.NewSpan(3, 6)}
	// The other holds lines 1-2 and 6-7 of a seven-line file.
	sevenLines := stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
		"e: 5",
		"f: 6",
		"g: 7",
	)
	gapped := []position.Span{position.NewSpan(0, 2), position.NewSpan(5, 7)}

	tcs := map[string]struct {
		before      string
		beforeSpans []position.Span
		after       string
		afterSpans  []position.Span
		context     int
		want        []string
		// Each change falls within the spans, so a diff of the whole file
		// names the same lines.
		whole bool
	}{
		"insert before the first held line": {
			before:      sixLines,
			beforeSpans: lastThree,
			after: stringtest.LinesLF(
				"x: 1",
				"y: 2",
				"z: 3",
				"w: 0",
				"a: 1",
				"b: 2",
				"c: 3",
			),
			afterSpans: []position.Span{position.NewSpan(3, 7)},
			want:       []string{"@@ -3,0 +4 @@"},
			whole:      true,
		},
		"delete the first held line": {
			before:      sixLines,
			beforeSpans: lastThree,
			after: stringtest.LinesLF(
				"x: 1",
				"y: 2",
				"z: 3",
				"b: 2",
				"c: 3",
			),
			afterSpans: []position.Span{position.NewSpan(3, 5)},
			want:       []string{"@@ -4 +3,0 @@"},
			whole:      true,
		},
		"context stops at the gap": {
			before:      sevenLines,
			beforeSpans: gapped,
			after: stringtest.LinesLF(
				"a: 1",
				"b: 9",
				"c: 3",
				"d: 4",
				"e: 5",
				"f: 6",
				"g: 8",
			),
			afterSpans: gapped,
			context:    1,
			want:       []string{"@@ -1,2 +1,2 @@", "@@ -6,2 +6,2 @@"},
		},
		"no context past the gap": {
			before:      sevenLines,
			beforeSpans: gapped,
			after: stringtest.LinesLF(
				"a: 1",
				"b: 9",
				"c: 3",
				"d: 4",
				"e: 5",
				"f: 6",
				"g: 7",
			),
			afterSpans: gapped,
			context:    1,
			want:       []string{"@@ -1,2 +1,2 @@"},
		},
		"changes on both sides of the gap": {
			// The run of changes deletes lines 2 and 6 before it inserts
			// them, so it splits wherever a side skips lines.
			before:      sevenLines,
			beforeSpans: gapped,
			after: stringtest.LinesLF(
				"a: 1",
				"b: 9",
				"c: 3",
				"d: 4",
				"e: 5",
				"f: 9",
				"g: 7",
			),
			afterSpans: gapped,
			want:       []string{"@@ -2 +1,0 @@", "@@ -6 +2 @@", "@@ -6,0 +6 @@"},
		},
		"insert after the gap": {
			// Line 6 of the after side starts its part, so the insert
			// comes before line 6 of the before side, not after line 2.
			before:      sevenLines,
			beforeSpans: gapped,
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
				"d: 4",
				"e: 5",
				"x: 0",
				"f: 6",
				"g: 7",
			),
			afterSpans: []position.Span{position.NewSpan(0, 2), position.NewSpan(5, 8)},
			want:       []string{"@@ -5,0 +6 @@"},
			whole:      true,
		},
		"delete after the gap": {
			// Line 6 of the before side starts its part, so the delete
			// comes before line 6 of the after side, not after line 2.
			before:      sevenLines,
			beforeSpans: gapped,
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
				"d: 4",
				"e: 5",
				"g: 7",
			),
			afterSpans: []position.Span{position.NewSpan(0, 2), position.NewSpan(5, 6)},
			want:       []string{"@@ -6 +5,0 @@"},
			whole:      true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := niceyaml.NewSourceFromString(tc.before)
			after := niceyaml.NewSourceFromString(tc.after)
			beforeView := before.View().Slice(tc.beforeSpans...)
			afterView := after.View().Slice(tc.afterSpans...)

			got := yamltest.DiffLines(t, beforeView, afterView).Hunks(tc.context)
			assert.Equal(t, tc.want, hunkHeaders(got))

			// A diff of the lines that each view holds gives the same
			// headers as a diff of the views.
			held := yamltest.DiffLines(t, beforeView.Held(), afterView.Held()).Hunks(tc.context)
			assert.Equal(t, tc.want, hunkHeaders(held))

			if tc.whole {
				whole := yamltest.DiffLines(t, before.Lines(), after.Lines()).Hunks(tc.context)
				assert.Equal(t, tc.want, hunkHeaders(whole))
			}
		})
	}
}

func TestDiffer_HunksFallBackToPositions(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		before line.Lines
		after  line.Lines
		want   []string
	}{
		"line with no number": {
			before: line.Collect(&line.Line{}),
			after:  line.Collect(),
			want:   []string{"@@ -1 +0,0 @@"},
		},
		"second line with no number": {
			before: line.Collect(&line.Line{}, &line.Line{}),
			after:  line.Collect(&line.Line{}),
			want:   []string{"@@ -2 +1,0 @@"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := yamltest.DiffLines(t, tc.before, tc.after).Hunks(0)
			assert.Equal(t, tc.want, hunkHeaders(got))
		})
	}
}

func TestDiffer_Hunks_PlainText(t *testing.T) {
	t.Parallel()

	result := yamltest.Diff(t,
		stringtest.LinesLF("name: web", "replicas: 3", "ports:", "  - 80"),
		stringtest.LinesLF("name: web", "replicas: 5", "ports:", "  - 80", "  - 443"),
	)

	// The plain text of a rendering marks each line the diff deletes or
	// inserts, so the old and new lines of a change differ.
	tcs := map[string]struct {
		got  *line.View
		want string
	}{
		"hunks": {
			got: result.Hunks(1),
			want: stringtest.JoinLF(
				"     | @@ -1,4 +1,5 @@",
				"   1 | name: web",
				"   2 - replicas: 3",
				"   2 + replicas: 5",
				"   3 | ports:",
				"   4 |   - 80",
				"   5 +   - 443",
			),
		},
		"before pane": {
			got: result.Before(),
			want: stringtest.JoinLF(
				"   1 | name: web",
				"   2 - replicas: 3",
				"   3 | ports:",
				"   4 |   - 80",
				"     | ",
			),
		},
		"after pane": {
			got: result.After(),
			want: stringtest.JoinLF(
				"   1 | name: web",
				"   2 + replicas: 5",
				"   3 | ports:",
				"   4 |   - 80",
				"   5 +   - 443",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.got.String())
		})
	}
}

// opsAlgorithm is an [lcs.Algorithm] that returns a fixed op sequence.
type opsAlgorithm []lcs.Op

func (a opsAlgorithm) Diff(_ context.Context, _, _ []string) ([]lcs.Op, error) {
	return []lcs.Op(a), nil
}

func TestDiffer_WithAlgorithm(t *testing.T) {
	t.Parallel()

	before, after := "a: 1\nb: 2\n", "a: 1\nc: 3\n"

	// The default algorithm lists the deleted line of the run first.
	deleteFirst := stringtest.JoinLF(
		"   1 | a: 1",
		"   2 - b: 2",
		"   2 + c: 3",
	)
	deleteFirstFlags := map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted}

	tcs := map[string]struct {
		algo      lcs.Algorithm
		want      string
		wantFlags map[int]line.Flag
		wantPanic string
	}{
		"known kinds render in order": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
			},
			want:      deleteFirst,
			wantFlags: deleteFirstFlags,
		},
		"deletes and inserts of a run in any order": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 + c: 3",
				"   2 - b: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagInserted, 2: line.FlagDeleted},
		},
		"unknown kind panics instead of dropping the line": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpKind(3), Before: -1, After: 1},
			},
			wantPanic: "diff: op 1 has unknown lcs.OpKind 3",
		},
		// Ops that do not hold every line of each revision once, in order,
		// render a wrong diff, so the diff panics on them.
		"no ops": {
			algo:      opsAlgorithm{},
			wantPanic: "diff: ops name 0 of 2 before lines",
		},
		"dropped line": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			wantPanic: "diff: ops name 1 of 2 after lines",
		},
		"repeated line": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
			},
			wantPanic: "diff: op 1 names before line 0, want 1",
		},
		"repeated line after the last line": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			wantPanic: "diff: op 3 names before line 1, want no more before lines",
		},
		"lines out of order": {
			algo: opsAlgorithm{
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpInsert, Before: -1, After: 0},
				{Kind: lcs.OpDelete, Before: 0, After: -1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			wantPanic: "diff: op 0 names after line 1, want 0",
		},
		"equal lines out of order": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 1},
				{Kind: lcs.OpEqual, Before: 1, After: 0},
			},
			wantPanic: "diff: op 0 names after line 1, want 0",
		},
		"index past the last line": {
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpInsert, Before: -1, After: 2},
			},
			wantPanic: "diff: op 3 names after line 2, want no more after lines",
		},
		"negative index": {
			algo: opsAlgorithm{
				{Kind: lcs.OpDelete, Before: -1, After: -1},
			},
			wantPanic: "diff: op 0 names before line -1, want 0",
		},
		// A nil algorithm falls back to the default.
		"untyped nil":         {algo: nil, want: deleteFirst, wantFlags: deleteFirstFlags},
		"nil *lcs.Hirschberg": {algo: (*lcs.Hirschberg)(nil), want: deleteFirst, wantFlags: deleteFirstFlags},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opt := diff.WithAlgorithm(tc.algo)

			if tc.wantPanic != "" {
				assert.PanicsWithValue(t, tc.wantPanic, func() {
					yamltest.Diff(t, before, after, opt)
				})

				return
			}

			got := yamltest.Diff(t, before, after, opt).Unified()
			assert.Equal(t, tc.want, got.String())
			assert.Equal(t, tc.wantFlags, changedFlags(got))
		})
	}
}

// squeezeKey is a line key that ignores the amount of whitespace after the
// indentation of a line.
func squeezeKey(l *line.Line) string {
	text := l.Content()
	body := strings.TrimLeft(text, " ")

	return text[:len(text)-len(body)] + strings.Join(strings.Fields(body), " ")
}

// commentKey is a line key that ignores comments. It reads the tokens of
// the line, so the key keeps a "#" inside a string.
func commentKey(l *line.Line) string {
	var sb strings.Builder

	for _, tk := range l.Tokens() {
		if tk.Type != token.CommentType {
			sb.WriteString(tk.Origin)
		}
	}

	return strings.TrimRight(sb.String(), " \r\n")
}

// recordingAlgorithm is an [lcs.Algorithm] that records the strings it
// gets and diffs them through [lcs.Hirschberg].
type recordingAlgorithm struct {
	before, after []string
}

func (a *recordingAlgorithm) Diff(ctx context.Context, before, after []string) ([]lcs.Op, error) {
	a.before, a.after = before, after

	return lcs.NewHirschberg().Diff(ctx, before, after) //nolint:wrapcheck // Passes the error on.
}

func TestDiffer_WithLineKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		key       func(*line.Line) string
		before    string
		after     string
		want      string
		wantFlags map[int]line.Flag
		wantStats diff.Stats
	}{
		"nil key compares the content": {
			before: stringtest.LinesLF("a:   1", "b: 2"),
			after:  stringtest.LinesLF("a: 1", "b: 2"),
			want: stringtest.JoinLF(
				"   1 - a:   1",
				"   1 + a: 1",
				"   2 | b: 2",
			),
			wantFlags: map[int]line.Flag{0: line.FlagDeleted, 1: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		// The unchanged row shows the after line as its revision wrote it.
		"equal keys make an unchanged row": {
			key:    squeezeKey,
			before: stringtest.LinesLF("a:   1", "b: 2"),
			after:  stringtest.LinesLF("a: 1", "b:  2"),
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 | b:  2",
			),
		},
		"different keys make a change": {
			key:    squeezeKey,
			before: stringtest.LinesLF("a:   1", "  b: 2"),
			after:  stringtest.LinesLF("a: 1", "b: 2"),
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 -   b: 2",
				"   2 + b: 2",
			),
			wantFlags: map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		"key reads the tokens of a line": {
			key:    commentKey,
			before: stringtest.LinesLF("a: 1 # one", `b: "# 2"`, "c: 3"),
			after:  stringtest.LinesLF("a: 1 # uno", `b: "# 3"`, "c: 3 # tres"),
			want: stringtest.JoinLF(
				"   1 | a: 1 # uno",
				`   2 - b: "# 2"`,
				`   2 + b: "# 3"`,
				"   3 | c: 3 # tres",
			),
			wantFlags: map[int]line.Flag{1: line.FlagDeleted, 2: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 1},
		},
		// A stricter key than the content makes equal content differ.
		"key that tells equal content apart": {
			key: func(l *line.Line) string {
				return strconv.Itoa(l.Number()) + l.Content()
			},
			before: stringtest.LinesLF("a: 1", "b: 2"),
			after:  stringtest.LinesLF("b: 2"),
			want: stringtest.JoinLF(
				"   1 - a: 1",
				"   2 - b: 2",
				"   1 + b: 2",
			),
			wantFlags: map[int]line.Flag{0: line.FlagDeleted, 1: line.FlagDeleted, 2: line.FlagInserted},
			wantStats: diff.Stats{Added: 1, Removed: 2},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after, diff.WithLineKey(tc.key))

			got := result.Unified()
			assert.Equal(t, tc.want, got.String())
			assert.Equal(t, tc.wantFlags, changedFlags(got))
			assert.Equal(t, tc.wantStats, result.Stats())
		})
	}

	t.Run("each pane shows the line of its revision", func(t *testing.T) {
		t.Parallel()

		result := yamltest.Diff(t, "a:   1\n", "a: 1\n", diff.WithLineKey(squeezeKey))

		assert.Equal(t, "   1 | a:   1", result.Before().String())
		assert.Equal(t, "   1 | a: 1", result.After().String())
		assert.Empty(t, changedFlags(result.Before()))
		assert.Empty(t, changedFlags(result.After()))

		// The lines map to the one row that shows the pair.
		for _, side := range []diff.Side{diff.Before, diff.After} {
			row, ok := result.UnifiedRow(diff.Origin{Side: side, Index: 0})
			require.True(t, ok)
			assert.Equal(t, 0, row)
		}
	})

	t.Run("algorithm receives the keys", func(t *testing.T) {
		t.Parallel()

		algo := &recordingAlgorithm{}
		result := yamltest.Diff(t,
			stringtest.LinesLF("a:   1", "b: 2"),
			stringtest.LinesLF("a: 1", "c:  3"),
			diff.WithLineKey(squeezeKey),
			diff.WithAlgorithm(algo),
		)

		assert.Equal(t, []string{"a: 1", "b: 2"}, algo.before)
		assert.Equal(t, []string{"a: 1", "c: 3"}, algo.after)
		assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, result.Stats())
	})

	t.Run("one Differ diffs many inputs", func(t *testing.T) {
		t.Parallel()

		differ := diff.New(diff.WithLineKey(commentKey))

		var wg sync.WaitGroup

		for i := range 8 {
			wg.Go(func() {
				n := strconv.Itoa(i)
				before := niceyaml.NewSourceFromString("a: " + n + " # before\nb: 1\n").Lines()
				after := niceyaml.NewSourceFromString("a: " + n + " # after\nb: 2\n").Lines()

				for range 20 {
					result, err := differ.Diff(t.Context(), before, after)
					if err != nil {
						t.Error(err)

						return
					}

					assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, result.Stats())
					assert.Equal(t, "a: "+n+" # after", result.Unified().Line(0).Content())
				}
			})
		}

		wg.Wait()
	})
}

func TestDiff_Concurrent(t *testing.T) {
	t.Parallel()

	before := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
	)).Lines()
	after := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"b: 5",
		"c: 3",
		"e: 6",
		"d: 4",
	)).Lines()
	wantResult, err := diff.New().Diff(t.Context(), before, after)
	require.NoError(t, err)

	want := wantResult.Unified()
	wantFlags := changedFlags(want)

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 50 {
				result, err := diff.Diff(t.Context(), before, after)
				if err != nil {
					t.Error(err)

					return
				}

				got := result.Unified()
				if !assert.Equal(t, want.Count(), got.Count()) {
					return
				}

				assert.Equal(t, want.String(), got.String())
				assert.Equal(t, wantFlags, changedFlags(got))
			}
		})
	}

	wg.Wait()
}

// contextAlgorithm is an [lcs.Algorithm] that records the value of ctxKey
// in the context it gets. It then returns err, or the ops of
// [lcs.Hirschberg] when err is nil.
type contextAlgorithm struct {
	err    error
	called bool
	value  any
}

// ctxKey is the context key that [contextAlgorithm] reads.
type ctxKey struct{}

func (a *contextAlgorithm) Diff(ctx context.Context, before, after []string) ([]lcs.Op, error) {
	a.called = true
	a.value = ctx.Value(ctxKey{})

	if a.err != nil {
		return nil, a.err
	}

	return lcs.NewHirschberg().Diff(ctx, before, after) //nolint:wrapcheck // Passes the error on.
}

func TestDiffer_Diff_Context(t *testing.T) {
	t.Parallel()

	errAlgo := errors.New("algorithm gave up")

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	before := niceyaml.NewSourceFromString("a: 1\nb: 2\n").Lines()
	after := niceyaml.NewSourceFromString("a: 1\nb: 3\n").Lines()

	tcs := map[string]struct {
		ctx        context.Context
		algoErr    error
		err        error
		wantCalled bool
	}{
		"live context reaches the algorithm": {
			ctx:        context.WithValue(t.Context(), ctxKey{}, "live"),
			wantCalled: true,
		},
		"ended context stops the diff before the algorithm": {
			ctx: canceled,
			err: context.Canceled,
		},
		"error of the algorithm returns as it is": {
			ctx:        context.WithValue(t.Context(), ctxKey{}, "live"),
			algoErr:    errAlgo,
			err:        errAlgo,
			wantCalled: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			algo := &contextAlgorithm{err: tc.algoErr}

			got, err := diff.New(diff.WithAlgorithm(algo)).Diff(tc.ctx, before, after)
			assert.Equal(t, tc.wantCalled, algo.called)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Nil(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, "live", algo.value)
			assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, got.Stats())
		})
	}

	t.Run("default Differ stops at an ended context", func(t *testing.T) {
		t.Parallel()

		got, err := diff.Diff(canceled, before, after)
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, got)
	})

	t.Run("deadline bounds the default Differ", func(t *testing.T) {
		t.Parallel()

		// The lines of both revisions come from three short texts in a
		// random order, so the revisions share every line in a different
		// order. The diff then takes seconds without a deadline, though
		// each revision is within the default byte limit of a Source.
		rng := rand.New(rand.NewPCG(5, 6))

		slow := func() line.Lines {
			var sb strings.Builder

			for range 60000 {
				sb.WriteString([]string{"- a\n", "- b\n", "- c\n"}[rng.IntN(3)])
			}

			return niceyaml.NewSourceFromString(sb.String()).Lines()
		}

		slowBefore, slowAfter := slow(), slow()

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		defer cancel()

		start := time.Now()
		got, err := diff.Diff(ctx, slowBefore, slowAfter)
		elapsed := time.Since(start)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Nil(t, got)
		assert.Less(t, elapsed, time.Second)
	})
}

func TestDiffResult_BeforeAfter(t *testing.T) {
	t.Parallel()

	oneChange := struct{ before, after string }{"a: 1\nb: 2\n", "a: 1\nb: 3\n"}
	twoChanges := struct{ before, after string }{
		stringtest.LinesLF(
			"a: 1",
			"b: 2",
			"c: 3",
		),
		stringtest.LinesLF(
			"a: 1",
			"b: 3",
			"c: 4",
		),
	}

	tcs := map[string]struct {
		before string
		after  string
		// Holds the algorithm of the diff, when it is not the default.
		algo       lcs.Algorithm
		wantBefore []wantLine
		wantAfter  []wantLine
	}{
		"no changes": {
			before: "key: value\n",
			after:  "key: value\n",
			wantBefore: []wantLine{
				{content: "key: value", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "key: value", flag: line.FlagDefault},
			},
		},
		"simple insertion": {
			before: "a: 1\n",
			after:  "a: 1\nb: 2\n",
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				placeholder,
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagInserted},
			},
		},
		"simple deletion": {
			before: "a: 1\nb: 2\n",
			after:  "a: 1\n",
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				placeholder,
			},
		},
		"modification": {
			before: "key: old\n",
			after:  "key: new\n",
			wantBefore: []wantLine{
				{content: "key: old", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "key: new", flag: line.FlagInserted},
			},
		},
		"consecutive insertions": {
			before: stringtest.Input(`
				before: 1
				after: 2
			`),
			after: stringtest.Input(`
				before: 1
				new1: a
				new2: b
				after: 2
			`),
			wantBefore: []wantLine{
				{content: "before: 1", flag: line.FlagDefault},
				placeholder,
				placeholder,
				{content: "after: 2", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "before: 1", flag: line.FlagDefault},
				{content: "new1: a", flag: line.FlagInserted},
				{content: "new2: b", flag: line.FlagInserted},
				{content: "after: 2", flag: line.FlagDefault},
			},
		},
		"consecutive deletions": {
			before: stringtest.Input(`
				before: 1
				old1: a
				old2: b
				after: 2
			`),
			after: stringtest.Input(`
				before: 1
				after: 2
			`),
			wantBefore: []wantLine{
				{content: "before: 1", flag: line.FlagDefault},
				{content: "old1: a", flag: line.FlagDeleted},
				{content: "old2: b", flag: line.FlagDeleted},
				{content: "after: 2", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "before: 1", flag: line.FlagDefault},
				placeholder,
				placeholder,
				{content: "after: 2", flag: line.FlagDefault},
			},
		},
		"mixed changes": {
			before: stringtest.Input(`
				keep1: a
				delete1: x
				delete2: y
				keep2: b
			`),
			after: stringtest.Input(`
				keep1: a
				insert1: p
				insert2: q
				keep2: b
			`),
			wantBefore: []wantLine{
				{content: "keep1: a", flag: line.FlagDefault},
				{content: "delete1: x", flag: line.FlagDeleted},
				{content: "delete2: y", flag: line.FlagDeleted},
				{content: "keep2: b", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "keep1: a", flag: line.FlagDefault},
				{content: "insert1: p", flag: line.FlagInserted},
				{content: "insert2: q", flag: line.FlagInserted},
				{content: "keep2: b", flag: line.FlagDefault},
			},
		},
		"unbalanced delete insert": {
			// The run holds more deletes than inserts, so the extra rows
			// are placeholders.
			before: stringtest.Input(`
				keep: 1
				del1: a
				del2: b
				del3: c
				end: 2
			`),
			after: stringtest.Input(`
				keep: 1
				ins1: x
				end: 2
			`),
			wantBefore: []wantLine{
				{content: "keep: 1", flag: line.FlagDefault},
				{content: "del1: a", flag: line.FlagDeleted},
				{content: "del2: b", flag: line.FlagDeleted},
				{content: "del3: c", flag: line.FlagDeleted},
				{content: "end: 2", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "keep: 1", flag: line.FlagDefault},
				{content: "ins1: x", flag: line.FlagInserted},
				placeholder,
				placeholder,
				{content: "end: 2", flag: line.FlagDefault},
			},
		},
		"unbalanced insert delete": {
			// The run holds more inserts than deletes.
			before: stringtest.Input(`
				keep: 1
				del1: a
				end: 2
			`),
			after: stringtest.Input(`
				keep: 1
				ins1: x
				ins2: y
				ins3: z
				end: 2
			`),
			wantBefore: []wantLine{
				{content: "keep: 1", flag: line.FlagDefault},
				{content: "del1: a", flag: line.FlagDeleted},
				placeholder,
				placeholder,
				{content: "end: 2", flag: line.FlagDefault},
			},
			wantAfter: []wantLine{
				{content: "keep: 1", flag: line.FlagDefault},
				{content: "ins1: x", flag: line.FlagInserted},
				{content: "ins2: y", flag: line.FlagInserted},
				{content: "ins3: z", flag: line.FlagInserted},
				{content: "end: 2", flag: line.FlagDefault},
			},
		},
		"both empty": {
			before:     "",
			after:      "",
			wantBefore: nil,
			wantAfter:  nil,
		},
		// An algorithm can return the deletes and inserts of one change in
		// any order, and the views still pair them row by row.
		"delete then insert": {
			before: oneChange.before,
			after:  oneChange.after,
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
			},
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 3", flag: line.FlagInserted},
			},
		},
		"insert then delete": {
			before: oneChange.before,
			after:  oneChange.after,
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 3", flag: line.FlagInserted},
			},
		},
		"interleaved deletes and inserts": {
			before: twoChanges.before,
			after:  twoChanges.after,
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 2, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 2},
			},
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
				{content: "c: 3", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 3", flag: line.FlagInserted},
				{content: "c: 4", flag: line.FlagInserted},
			},
		},
		"inserts ahead of deletes": {
			before: twoChanges.before,
			after:  twoChanges.after,
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpInsert, Before: -1, After: 2},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpDelete, Before: 2, After: -1},
			},
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
				{content: "c: 3", flag: line.FlagDeleted},
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 3", flag: line.FlagInserted},
				{content: "c: 4", flag: line.FlagInserted},
			},
		},
		"more inserts than deletes": {
			before: oneChange.before,
			after:  twoChanges.after,
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 2},
			},
			wantBefore: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 2", flag: line.FlagDeleted},
				placeholder,
			},
			wantAfter: []wantLine{
				{content: "a: 1", flag: line.FlagDefault},
				{content: "b: 3", flag: line.FlagInserted},
				{content: "c: 4", flag: line.FlagInserted},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := yamltest.Diff(t, tc.before, tc.after, diff.WithAlgorithm(tc.algo))

			beforeView := result.Before()
			afterView := result.After()

			assert.Equal(t, beforeView.Count(), afterView.Count())
			assert.Equal(t, len(tc.wantBefore) == 0, beforeView.Held().IsEmpty(), "Before IsEmpty()")
			assert.Equal(t, len(tc.wantAfter) == 0, afterView.Held().IsEmpty(), "After IsEmpty()")

			verifyLines(t, "Before", beforeView, tc.wantBefore)
			verifyLines(t, "After", afterView, tc.wantAfter)
		})
	}
}

// wantLine specifies expected line content and flag for testing.
type wantLine struct {
	content string
	flag    line.Flag
	empty   bool // Whether the line is an empty placeholder, without tokens.
}

// placeholder is the line a side holds opposite a line that only the other
// side has.
var placeholder = wantLine{empty: true}

// verifyLines checks that the lines of a view match expected lines.
func verifyLines(t *testing.T, side string, actual *line.View, want []wantLine) {
	t.Helper()

	require.Equal(t, len(want), actual.Count(), "%s: line count mismatch", side)

	for i, actualLn := range actual.All() {
		wantLn := want[i]

		if wantLn.empty {
			// An empty placeholder does not have any tokens.
			assert.Empty(t, actualLn.Tokens(), "%s line %d: expected empty placeholder", side, i)
		} else {
			assert.Equal(t, wantLn.content, actualLn.Content(), "%s line %d content", side, i)
		}

		assert.Equal(t, wantLn.flag, actual.Flag(i), "%s line %d flag", side, i)
	}
}

func TestDiffResult_PlaceholdersAreDistinct(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		before string
		after  string
	}{
		"opposite standalone inserts": {
			before: "a: 1\n",
			after: stringtest.LinesLF(
				"a: 1",
				"b: 2",
				"c: 3",
			),
		},
		"opposite inserts paired with a delete": {
			before: "a: 1\n",
			after: stringtest.LinesLF(
				"x: 1",
				"b: 2",
				"c: 3",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			beforeSrc := niceyaml.NewSourceFromString(tc.before)
			afterSrc := niceyaml.NewSourceFromString(tc.after)

			left := yamltest.DiffLines(t, beforeSrc.Lines(), afterSrc.Lines()).Before()
			require.Equal(t, 3, left.Count())

			// Rows 1 and 2 are the placeholders opposite the two lines the
			// other pane added. Each names the one row it fills, so a
			// decorator that holds one marks that row alone.
			i, ok := left.Index(left.Line(1))
			require.True(t, ok)
			assert.Equal(t, 1, i)

			i, ok = left.Index(left.Line(2))
			require.True(t, ok)
			assert.Equal(t, 2, i)

			// A placeholder of one diff does not belong to any view of
			// another diff.
			other := yamltest.DiffLines(t, beforeSrc.Lines(), afterSrc.Lines()).Before()
			_, ok = other.Index(left.Line(1))
			assert.False(t, ok)
		})
	}
}

func TestDiffResult_ViewsAreIndependent(t *testing.T) {
	t.Parallel()

	before := niceyaml.NewSourceFromString("a: 1\nb: 2\n", niceyaml.WithName("a"))
	after := niceyaml.NewSourceFromString("a: 1\nb: 3\n", niceyaml.WithName("b"))
	result := yamltest.DiffLines(t, before.Lines(), after.Lines())

	highlight := yamltest.LineRange(0, 0, 1)

	t.Run("Unified", func(t *testing.T) {
		t.Parallel()

		first := result.Unified()
		text := first.String()
		first.AddOverlay(kind.GenericHighlight, highlight)
		assert.Len(t, first.Overlays(0), 1)

		second := result.Unified()
		assert.Empty(t, second.Overlays(0))
		assert.Equal(t, text, second.String())
	})

	t.Run("Before and After", func(t *testing.T) {
		t.Parallel()

		left := result.Before()
		right := result.After()

		left.AddOverlay(kind.GenericHighlight, highlight)

		assert.Empty(t, right.Overlays(0))
		assert.Empty(t, result.Before().Overlays(0))
	})
}

// originViews returns the two revisions the origin tests compare. Each
// view skips the lines above the change, two in the before revision and
// one in the after revision. The index of a line in the content of its
// input thus differs from its position among the lines the view holds.
//
// The unified diff and the panes show these lines:
//
//	row  unified    before     after
//	0    a: 1 (A1)  a: 1 (B2)  a: 1 (A1)
//	1    b: 2 (B3)  b: 2 (B3)  b: 9 (A2)
//	2    b: 9 (A2)  c: 3 (B4)  c: 3 (A3)
//	3    c: 3 (A3)  d: 4 (B5)  e: 5 (A4)
//	4    d: 4 (B5)  (filler)   f: 6 (A5)
//	5    e: 5 (A4)
//	6    f: 6 (A5)
func originViews() (*line.View, *line.View) {
	before := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"x: 0",
		"y: 0",
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
	)).View().Slice(position.NewSpan(2, 6))
	after := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"x: 0",
		"a: 1",
		"b: 9",
		"c: 3",
		"e: 5",
		"f: 6",
	)).View().Slice(position.NewSpan(1, 6))

	return before, after
}

func TestDiffResult_UnifiedOrigin(t *testing.T) {
	t.Parallel()

	before, after := originViews()
	result := yamltest.DiffLines(t, before, after)
	unified := result.Unified()
	hunks := result.Hunks(0)

	tcs := map[string]struct {
		want   diff.Origin
		row    int
		wantOK bool
	}{
		"unchanged line shows the after line": {row: 0, want: diff.Origin{Side: diff.After, Index: 1}, wantOK: true},
		"deleted line":                        {row: 1, want: diff.Origin{Side: diff.Before, Index: 3}, wantOK: true},
		"inserted line":                       {row: 2, want: diff.Origin{Side: diff.After, Index: 2}, wantOK: true},
		"line after a change":                 {row: 3, want: diff.Origin{Side: diff.After, Index: 3}, wantOK: true},
		"deleted line of a second change":     {row: 4, want: diff.Origin{Side: diff.Before, Index: 5}, wantOK: true},
		"last row":                            {row: 6, want: diff.Origin{Side: diff.After, Index: 5}, wantOK: true},
		"row before the view":                 {row: -1},
		"row past the view":                   {row: 7},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := result.UnifiedOrigin(tc.row)
			require.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)

			if !ok {
				return
			}

			// The index reaches the line the row shows through the input
			// view, and the row of the hunks shows the same line.
			input := before
			if got.Side == diff.After {
				input = after
			}

			assert.Same(t, input.Line(got.Index), unified.Line(tc.row))

			if hunks.Contains(tc.row) {
				assert.Same(t, unified.Line(tc.row), hunks.Line(tc.row))
			}

			// The row maps back to itself.
			row, ok := result.UnifiedRow(got)
			require.True(t, ok)
			assert.Equal(t, tc.row, row)
		})
	}
}

func TestDiffResult_PaneOrigin(t *testing.T) {
	t.Parallel()

	before, after := originViews()
	result := yamltest.DiffLines(t, before, after)

	tcs := map[string]struct {
		want   diff.Origin
		side   diff.Side
		row    int
		wantOK bool
	}{
		"unchanged line on the left": {
			side:   diff.Before,
			row:    0,
			want:   diff.Origin{Side: diff.Before, Index: 2},
			wantOK: true,
		},
		"unchanged line on the right": {
			side:   diff.After,
			row:    0,
			want:   diff.Origin{Side: diff.After, Index: 1},
			wantOK: true,
		},
		"deleted line": {
			side:   diff.Before,
			row:    1,
			want:   diff.Origin{Side: diff.Before, Index: 3},
			wantOK: true,
		},
		"inserted line": {
			side:   diff.After,
			row:    1,
			want:   diff.Origin{Side: diff.After, Index: 2},
			wantOK: true,
		},
		"line beside a placeholder": {
			side:   diff.After,
			row:    4,
			want:   diff.Origin{Side: diff.After, Index: 5},
			wantOK: true,
		},
		"placeholder":              {side: diff.Before, row: 4},
		"row past the pane":        {side: diff.After, row: 5},
		"row before the pane":      {side: diff.Before, row: -1},
		"side of neither revision": {side: diff.After + 1, row: 0},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := result.PaneOrigin(tc.side, tc.row)
			require.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)

			if !ok {
				return
			}

			input, pane := before, result.Before()
			if tc.side == diff.After {
				input, pane = after, result.After()
			}

			assert.Same(t, input.Line(got.Index), pane.Line(tc.row))

			row, ok := result.PaneRow(got)
			require.True(t, ok)
			assert.Equal(t, tc.row, row)
		})
	}
}

func TestDiffResult_UnifiedRow(t *testing.T) {
	t.Parallel()

	before, after := originViews()
	result := yamltest.DiffLines(t, before, after)

	tcs := map[string]struct {
		origin diff.Origin
		want   int
		wantOK bool
	}{
		// The unified view shows an unchanged line as the after line, so
		// the before line maps to the row of the after line.
		"unchanged before line":        {origin: diff.Origin{Side: diff.Before, Index: 2}, want: 0, wantOK: true},
		"unchanged after line":         {origin: diff.Origin{Side: diff.After, Index: 1}, want: 0, wantOK: true},
		"unchanged line after changes": {origin: diff.Origin{Side: diff.Before, Index: 4}, want: 3, wantOK: true},
		"deleted line":                 {origin: diff.Origin{Side: diff.Before, Index: 5}, want: 4, wantOK: true},
		"inserted line":                {origin: diff.Origin{Side: diff.After, Index: 4}, want: 5, wantOK: true},
		"line the input skips":         {origin: diff.Origin{Side: diff.Before, Index: 0}},
		"index past the content":       {origin: diff.Origin{Side: diff.After, Index: 6}},
		"side of neither revision":     {origin: diff.Origin{Side: diff.After + 1, Index: 1}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := result.UnifiedRow(tc.origin)
			require.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDiffResult_PaneRow(t *testing.T) {
	t.Parallel()

	before, after := originViews()
	result := yamltest.DiffLines(t, before, after)

	tcs := map[string]struct {
		origin diff.Origin
		want   int
		wantOK bool
	}{
		"unchanged before line":    {origin: diff.Origin{Side: diff.Before, Index: 2}, want: 0, wantOK: true},
		"deleted line":             {origin: diff.Origin{Side: diff.Before, Index: 5}, want: 3, wantOK: true},
		"unchanged after line":     {origin: diff.Origin{Side: diff.After, Index: 3}, want: 2, wantOK: true},
		"inserted line":            {origin: diff.Origin{Side: diff.After, Index: 5}, want: 4, wantOK: true},
		"line the input skips":     {origin: diff.Origin{Side: diff.After, Index: 0}},
		"index before the content": {origin: diff.Origin{Side: diff.Before, Index: -1}},
		"side of neither revision": {origin: diff.Origin{Side: diff.After + 1, Index: 1}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := result.PaneRow(tc.origin)
			require.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDiffResult_Origins_SharedLines(t *testing.T) {
	t.Parallel()

	// Both revisions hold the same lines, and the after revision moves the
	// first line to the end, so the unified diff shows that line twice.
	src := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
	)).Lines()
	before := line.Collect(src.Line(0), src.Line(1), src.Line(2))
	after := line.Collect(src.Line(1), src.Line(2), src.Line(0))

	result := yamltest.DiffLines(t, before, after)
	unified := result.Unified()
	require.Equal(t, 4, unified.Count())

	// Each row names a line of one revision and maps back to itself,
	// though two rows show one line pointer.
	seen := map[diff.Origin]bool{}

	for row := range unified.All() {
		origin, ok := result.UnifiedOrigin(row)
		require.True(t, ok)
		assert.False(t, seen[origin], "row %d repeats %v", row, origin)

		seen[origin] = true

		got, ok := result.UnifiedRow(origin)
		require.True(t, ok)
		assert.Equal(t, row, got)
	}

	deleted, ok := result.UnifiedRow(diff.Origin{Side: diff.Before, Index: 0})
	require.True(t, ok)

	inserted, ok := result.UnifiedRow(diff.Origin{Side: diff.After, Index: 2})
	require.True(t, ok)

	assert.Same(t, unified.Line(deleted), unified.Line(inserted))
	assert.NotEqual(t, deleted, inserted)
	assert.Equal(t, line.FlagDeleted, unified.Flag(deleted))
	assert.Equal(t, line.FlagInserted, unified.Flag(inserted))

	// Index finds only the first of the two rows.
	index, ok := unified.Index(src.Line(0))
	require.True(t, ok)
	assert.Equal(t, min(deleted, inserted), index)

	// The marks of each revision appear on the row of its own copy.
	beforeView, afterView := line.NewView(before), line.NewView(after)
	beforeView.AnnotateLine(0, line.Annotation{Content: "before"})
	afterView.AnnotateLine(2, line.Annotation{Content: "after"})

	result.Carry(unified, beforeView, afterView)
	assert.Equal(t, []string{"before"}, unified.Annotations(deleted).Contents())
	assert.Equal(t, []string{"after"}, unified.Annotations(inserted).Contents())
}

// linesAt returns a [line.Sequence] that yields an empty line at each of
// indices, for a diff whose algorithm ignores the content of its lines.
func linesAt(indices ...int) line.Sequence {
	return sequenceFunc(func(yield func(int, *line.Line) bool) {
		for _, i := range indices {
			if !yield(i, &line.Line{}) {
				return
			}
		}
	})
}

func TestDiffResult_Changes(t *testing.T) {
	t.Parallel()

	lines := func(ls ...string) line.Sequence {
		return niceyaml.NewSourceFromString(stringtest.LinesLF(ls...)).Lines()
	}
	change := func(rowStart, rowEnd, beforeStart, beforeEnd, afterStart, afterEnd int) diff.Change {
		return diff.Change{
			Rows:   position.NewSpan(rowStart, rowEnd),
			Before: position.NewSpan(beforeStart, beforeEnd),
			After:  position.NewSpan(afterStart, afterEnd),
		}
	}

	originBefore, originAfter := originViews()

	tcs := map[string]struct {
		before line.Sequence
		after  line.Sequence
		// Holds the algorithm of the diff, when it is not the default.
		algo lcs.Algorithm
		want []diff.Change
	}{
		"empty inputs": {},
		"identical inputs": {
			before: lines("a: 1", "b: 2"),
			after:  lines("a: 1", "b: 2"),
		},
		"replace, insert, and delete": {
			before: lines("a: 1", "b: 2", "c: 3", "d: 4", "e: 5", "f: 6", "g: 7", "h: 8"),
			after:  lines("a: 1", "B: 2", "c: 3", "d: 4", "e: 5", "f: 6", "new: 1", "new: 2", "g: 7"),
			want: []diff.Change{
				change(1, 3, 1, 2, 1, 2),
				// The inserted lines belong in front of the before line at
				// index 6.
				change(7, 9, 6, 6, 6, 8),
				// The deleted line stood at the end of after.
				change(10, 11, 7, 8, 9, 9),
			},
		},
		"insert before the first line": {
			before: lines("b: 2"),
			after:  lines("a: 1", "b: 2"),
			want:   []diff.Change{change(0, 1, 0, 0, 0, 1)},
		},
		"insert into an empty input": {
			after: lines("a: 1", "b: 2"),
			want:  []diff.Change{change(0, 2, 0, 0, 0, 2)},
		},
		"delete every line": {
			before: lines("a: 1", "b: 2"),
			want:   []diff.Change{change(0, 2, 0, 2, 0, 0)},
		},
		"adjacent deletes and inserts form one change": {
			before: lines("keep: 1", "old: 1", "old: 2", "keep: 2"),
			after:  lines("keep: 1", "new: 1", "new: 2", "new: 3", "keep: 2"),
			want:   []diff.Change{change(1, 6, 1, 3, 1, 4)},
		},
		// The before view starts at index 2 of its content, and the after
		// view starts at index 1.
		"sliced views keep the indices of their content": {
			before: originBefore,
			after:  originAfter,
			want: []diff.Change{
				change(1, 3, 3, 4, 2, 3),
				change(4, 7, 5, 6, 4, 6),
			},
		},
		// The after view skips indices 1 to 3 of its content, inclusive.
		// The run deletes three lines and inserts the two lines after the
		// gap.
		"run across a gap splits at the gap": {
			before: lines("a: 1", "b: 2", "c: 3", "d: 4"),
			after: niceyaml.NewSourceFromString(stringtest.LinesLF(
				"a: 1", "w: 0", "x: 0", "y: 0", "q: 1", "r: 2",
			)).View().Slice(position.NewSpan(0, 1), position.NewSpan(4, 6)),
			want: []diff.Change{
				change(1, 4, 1, 4, 1, 1),
				change(4, 6, 4, 4, 4, 6),
			},
		},
		"insert that follows the line before a gap": {
			before: linesAt(2, 10),
			after:  linesAt(2, 3, 21),
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpEqual, Before: 1, After: 2},
			},
			want: []diff.Change{change(1, 2, 3, 3, 3, 4)},
		},
		"insert that precedes the line after a gap": {
			before: linesAt(2, 10),
			after:  linesAt(2, 20, 21),
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpEqual, Before: 1, After: 2},
			},
			want: []diff.Change{change(1, 2, 10, 10, 20, 21)},
		},
		"insert with a gap on each side of it": {
			before: linesAt(2, 10),
			after:  linesAt(2, 20, 30),
			algo: opsAlgorithm{
				{Kind: lcs.OpEqual, Before: 0, After: 0},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpEqual, Before: 1, After: 2},
			},
			want: []diff.Change{change(1, 2, 3, 3, 20, 21)},
		},
		"insert before every line of the other side": {
			before: linesAt(10, 11),
			after:  linesAt(0, 10, 11),
			algo: opsAlgorithm{
				{Kind: lcs.OpInsert, Before: -1, After: 0},
				{Kind: lcs.OpEqual, Before: 0, After: 1},
				{Kind: lcs.OpEqual, Before: 1, After: 2},
			},
			want: []diff.Change{change(0, 1, 10, 10, 0, 1)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := diff.New(diff.WithAlgorithm(tc.algo)).Diff(t.Context(), tc.before, tc.after)
			require.NoError(t, err)

			got := result.Changes()
			assert.Equal(t, tc.want, got)
			assert.Equal(t, result.Stats().Changed(), len(got) > 0)

			// Each changed row belongs to one change, and the span of its
			// side holds the line that the row shows.
			unified := result.Unified()
			changed := changedFlags(unified)

			var stats diff.Stats

			for _, c := range got {
				stats.Removed += c.Before.Len()
				stats.Added += c.After.Len()

				for row := c.Rows.Start; row < c.Rows.End; row++ {
					require.Contains(t, changed, row)
					delete(changed, row)

					origin, ok := result.UnifiedOrigin(row)
					require.True(t, ok)

					span := c.Before
					if origin.Side == diff.After {
						span = c.After
					}

					assert.True(t, span.Contains(origin.Index), "row %d shows %v outside %v", row, origin, span)
				}
			}

			assert.Empty(t, changed)
			assert.Equal(t, result.Stats(), stats)

			// Each call returns a slice of its own.
			if len(got) > 0 {
				got[0] = diff.Change{}

				assert.Equal(t, tc.want, result.Changes())
			}
		})
	}
}

func TestDiffResult_MarshalJSON(t *testing.T) {
	t.Parallel()

	lines := func(ls ...string) line.Sequence {
		return niceyaml.NewSourceFromString(stringtest.LinesLF(ls...)).Lines()
	}

	tcs := map[string]struct {
		before line.Sequence
		after  line.Sequence
		// Holds the algorithm of the diff, when it is not the default.
		algo lcs.Algorithm
		// Holds the elements of the "changes" array, one for each change.
		want []string
	}{
		"empty inputs": {},
		"identical inputs": {
			before: lines("a: 1", "b: 2"),
			after:  lines("a: 1", "b: 2"),
		},
		"replace": {
			before: lines("a: 1", "b: [1, 2]", "c: 3"),
			after:  lines("a: 1", "b: [1, 3]", "c: 3"),
			want: []string{
				`{"deleted":["b: [1, 2]"],"inserted":["b: [1, 3]"],"before":{"start":1,"end":2},"after":{"start":1,"end":2}}`,
			},
		},
		"insert": {
			before: lines("a: 1", "c: 3"),
			after:  lines("a: 1", "b:", "  - 2", "c: 3"),
			want: []string{
				`{"deleted":[],"inserted":["b:","  - 2"],"before":{"start":1,"end":1},"after":{"start":1,"end":3}}`,
			},
		},
		"delete": {
			before: lines("a: 1", "b:", "  - 2", "c: 3"),
			after:  lines("a: 1", "c: 3"),
			want: []string{
				`{"deleted":["b:","  - 2"],"inserted":[],"before":{"start":1,"end":3},"after":{"start":1,"end":1}}`,
			},
		},
		"several changes": {
			before: lines("a: 1", "b: 2", "c: 3", "d: 4", "e: 5"),
			after:  lines("a: 1", "B: 2", "c: 3", "new: 1", "d: 4"),
			want: []string{
				`{"deleted":["b: 2"],"inserted":["B: 2"],"before":{"start":1,"end":2},"after":{"start":1,"end":2}}`,
				`{"deleted":[],"inserted":["new: 1"],"before":{"start":3,"end":3},"after":{"start":3,"end":4}}`,
				`{"deleted":["e: 5"],"inserted":[],"before":{"start":4,"end":5},"after":{"start":5,"end":5}}`,
			},
		},
		// The after view skips indices 1 to 3 of its content, inclusive,
		// so the spans after the gap do not count the held lines.
		"run across a gap": {
			before: lines("a: 1", "b: 2", "c: 3", "d: 4"),
			after: niceyaml.NewSourceFromString(stringtest.LinesLF(
				"a: 1", "w: 0", "x: 0", "y: 0", "q: 1", "r: 2",
			)).View().Slice(position.NewSpan(0, 1), position.NewSpan(4, 6)),
			want: []string{
				`{"deleted":["b: 2","c: 3","d: 4"],"inserted":[],"before":{"start":1,"end":4},"after":{"start":1,"end":1}}`,
				`{"deleted":[],"inserted":["q: 1","r: 2"],"before":{"start":4,"end":4},"after":{"start":4,"end":6}}`,
			},
		},
		"CRLF line endings": {
			before: niceyaml.NewSourceFromString("a: 1\r\nb: 2\r\n").Lines(),
			after:  niceyaml.NewSourceFromString("a: 1\r\nb: 3\r\nc: 4\r\n").Lines(),
			want: []string{
				`{"deleted":["b: 2"],"inserted":["b: 3","c: 4"],"before":{"start":1,"end":2},"after":{"start":1,"end":3}}`,
			},
		},
		"algorithm that interleaves deletes and inserts": {
			before: lines("a: 1", "b: 2"),
			after:  lines("c: 3", "d: 4"),
			algo: opsAlgorithm{
				{Kind: lcs.OpInsert, Before: -1, After: 0},
				{Kind: lcs.OpDelete, Before: 0, After: -1},
				{Kind: lcs.OpInsert, Before: -1, After: 1},
				{Kind: lcs.OpDelete, Before: 1, After: -1},
			},
			want: []string{
				`{"deleted":["a: 1","b: 2"],"inserted":["c: 3","d: 4"],"before":{"start":0,"end":2},"after":{"start":0,"end":2}}`,
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := diff.New(diff.WithAlgorithm(tc.algo)).Diff(t.Context(), tc.before, tc.after)
			require.NoError(t, err)

			got, err := json.Marshal(result)
			require.NoError(t, err)
			assert.Equal(t, `{"changes":[`+strings.Join(tc.want, ",")+`]}`, string(got))
		})
	}

	t.Run("the caller sets the escaping of HTML characters", func(t *testing.T) {
		t.Parallel()

		result := yamltest.DiffLines(t, lines("a: 1"), lines("a: 1", "b: <&>"))

		// The json.Marshal function escapes the characters.
		got, err := json.Marshal(result)
		require.NoError(t, err)
		assert.Contains(t, string(got), `"inserted":["b: \u003c\u0026\u003e"]`)

		var buf bytes.Buffer

		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		require.NoError(t, enc.Encode(result))
		assert.Contains(t, buf.String(), `"inserted":["b: <&>"]`)
	})

	t.Run("changes encode without the text", func(t *testing.T) {
		t.Parallel()

		result := yamltest.DiffLines(t, lines("a: 1", "b: 2"), lines("a: 1", "b: 3", "c: 4"))

		got, err := json.Marshal(result.Changes())
		require.NoError(t, err)
		assert.JSONEq(t,
			`[{"rows":{"start":1,"end":4},"before":{"start":1,"end":2},"after":{"start":1,"end":3}}]`,
			string(got),
		)
	})
}

func TestDiffResult_Carry(t *testing.T) {
	t.Parallel()

	note := func(content string) line.Annotation {
		return line.Annotation{Content: content, Kind: kind.TextError, Placement: line.Below}
	}

	// Marked returns the views of originViews with marks on lines of each
	// revision. Both views mark the unchanged line and a line that the
	// diff deletes or inserts. The before view also marks a line that it
	// does not hold.
	marked := func() (*line.View, *line.View) {
		before, after := originViews()

		before.AnnotateLine(2, note("a before"))
		before.AnnotateLine(3, note("b deleted"))
		before.AddOverlay(kind.GenericHighlight, yamltest.LineRange(3, 0, 1))
		before.AnnotateLine(0, note("x skipped"))

		after.AnnotateLine(1, note("a after"))
		after.AnnotateLine(4, note("e inserted"))
		after.AddOverlay(kind.GenericHighlight, yamltest.LineRange(4, 0, 1))

		return before, after
	}

	before, after := marked()
	result := yamltest.DiffLines(t, before, after)

	tcs := map[string]struct {
		dst          *line.View
		wantNotes    map[int][]string
		wantOverlays map[int]int
	}{
		// The unified view shows the unchanged line as the after line, so
		// it carries the marks of the after revision alone.
		"unified": {
			dst:          result.Unified(),
			wantNotes:    map[int][]string{0: {"a after"}, 1: {"b deleted"}, 5: {"e inserted"}},
			wantOverlays: map[int]int{1: 1, 5: 1},
		},
		// The marks follow the hunk header on the first line of a hunk.
		"hunks": {
			dst: result.Hunks(0),
			wantNotes: map[int][]string{
				1: {"@@ -4 +3 @@", "b deleted"},
				4: {"@@ -6 +5,2 @@"},
				5: {"e inserted"},
			},
			wantOverlays: map[int]int{1: 1, 5: 1},
		},
		"before pane": {
			dst:          result.Before(),
			wantNotes:    map[int][]string{0: {"a before"}, 1: {"b deleted"}},
			wantOverlays: map[int]int{1: 1},
		},
		"after pane": {
			dst:          result.After(),
			wantNotes:    map[int][]string{0: {"a after"}, 3: {"e inserted"}},
			wantOverlays: map[int]int{3: 1},
		},
		"slice of a pane": {
			dst:          result.After().Slice(position.NewSpan(2, 5)),
			wantNotes:    map[int][]string{3: {"e inserted"}},
			wantOverlays: map[int]int{3: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			flags := changedFlags(tc.dst)

			result.Carry(tc.dst, before, after)

			assert.Equal(t, tc.wantNotes, notesOf(tc.dst))
			assert.Equal(t, tc.wantOverlays, overlayCounts(tc.dst))
			assert.Equal(t, flags, changedFlags(tc.dst), "Carry keeps the flags of the diff")
		})
	}

	t.Run("marks added after the diff", func(t *testing.T) {
		t.Parallel()

		// Carry reads the input views when it runs, so it carries a mark
		// added after the diff. Another view over the content of an input
		// gives its marks as the input view does.
		plain, other := originViews()
		result := yamltest.DiffLines(t, plain, other)

		plain.AnnotateLine(3, note("b deleted"))

		clone := other.Clone()
		clone.AnnotateLine(4, note("e inserted"))

		dst := result.Unified()
		result.Carry(dst, plain, clone)

		assert.Equal(t, map[int][]string{1: {"b deleted"}, 5: {"e inserted"}}, notesOf(dst))
	})

	t.Run("carrying again", func(t *testing.T) {
		t.Parallel()

		// A row keeps each mark once, so a second Carry does not add any.
		dst := result.Hunks(0)
		result.Carry(dst, before, after)
		result.Carry(dst, before, after)

		assert.Equal(t, map[int][]string{
			1: {"@@ -4 +3 @@", "b deleted"},
			4: {"@@ -6 +5,2 @@"},
			5: {"e inserted"},
		}, notesOf(dst))
		assert.Equal(t, map[int]int{1: 1, 5: 1}, overlayCounts(dst))
	})

	t.Run("source that leaves out a line", func(t *testing.T) {
		t.Parallel()

		// The slice leaves out the deleted line at index 3 of before. The
		// row of that line thus does not take any marks from the slice,
		// though the slice carries a mark at that index.
		part := before.Slice(position.NewSpan(4, 6))
		part.AnnotateLine(3, note("b left out"))

		dst := result.Unified()
		result.Carry(dst, part, after)

		assert.Equal(t, map[int][]string{0: {"a after"}, 5: {"e inserted"}}, notesOf(dst))
		assert.Equal(t, map[int]int{5: 1}, overlayCounts(dst))
	})

	t.Run("views of the other revision", func(t *testing.T) {
		t.Parallel()

		// The two revisions hold distinct lines. Each view holds a line of
		// its own revision at the index of a line of the other revision.
		// It thus does not give any marks for the line of the other
		// revision.
		dst := result.Unified()
		result.Carry(dst, after, before)

		assert.Nil(t, notesOf(dst))
		assert.Nil(t, overlayCounts(dst))
	})

	t.Run("inputs that share lines", func(t *testing.T) {
		t.Parallel()

		// Both inputs are views of one source, so the unified view and the
		// before pane show the same line pointers. Each still takes the
		// marks of its own revision.
		src := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 2"))
		left, right := src.View(), src.View()
		left.AnnotateLine(0, note("before"))
		right.AnnotateLine(0, note("after"))

		result := yamltest.DiffLines(t, left, right)
		unified, beforePane, afterPane := result.Unified(), result.Before(), result.After()

		for _, dst := range []*line.View{unified, beforePane, afterPane} {
			result.Carry(dst, left, right)
		}

		assert.Equal(t, map[int][]string{0: {"after"}}, notesOf(unified))
		assert.Equal(t, map[int][]string{0: {"before"}}, notesOf(beforePane))
		assert.Equal(t, map[int][]string{0: {"after"}}, notesOf(afterPane))
	})

	t.Run("nil views", func(t *testing.T) {
		t.Parallel()

		dst := result.Unified()
		result.Carry(dst, nil, nil)
		assert.Nil(t, notesOf(dst))

		assert.NotPanics(t, func() { result.Carry(nil, before, after) })
	})

	t.Run("empty diff", func(t *testing.T) {
		t.Parallel()

		empty := yamltest.DiffLines(t, line.Lines{}, line.Lines{})
		dst := empty.Unified()

		assert.NotPanics(t, func() { empty.Carry(dst, before, after) })
		assert.Equal(t, 0, dst.Count())
	})

	t.Run("view of other content", func(t *testing.T) {
		t.Parallel()

		other := yamltest.DiffLines(t, before, after)

		for _, dst := range []*line.View{before, other.Unified(), other.Before()} {
			assert.PanicsWithValue(t, "diff: Carry: dst is not a view of this Result", func() {
				result.Carry(dst, before, after)
			})
		}
	})
}

// notesOf returns the contents of the annotations of each line of view
// that carries some, by the index of the line. It returns nil when no line
// carries an annotation.
func notesOf(view *line.View) map[int][]string {
	var notes map[int][]string

	for i := range view.All() {
		anns := view.Annotations(i)
		if len(anns) == 0 {
			continue
		}

		if notes == nil {
			notes = map[int][]string{}
		}

		notes[i] = anns.Contents()
	}

	return notes
}

// overlayCounts returns the number of overlays on each line of view that
// carries some, by the index of the line. It returns nil when no line
// carries an overlay.
func overlayCounts(view *line.View) map[int]int {
	var counts map[int]int

	for i := range view.All() {
		n := len(view.Overlays(i))
		if n == 0 {
			continue
		}

		if counts == nil {
			counts = map[int]int{}
		}

		counts[i] = n
	}

	return counts
}

// changedFlags returns the flag of each line of view that is not
// [line.FlagDefault], by the index of the line. It returns nil when every
// line has the default flag.
func changedFlags(view *line.View) map[int]line.Flag {
	var flags map[int]line.Flag

	for i := range view.All() {
		flag := view.Flag(i)
		if flag == line.FlagDefault {
			continue
		}

		if flags == nil {
			flags = map[int]line.Flag{}
		}

		flags[i] = flag
	}

	return flags
}

// hunkHeaders returns the hunk headers of a view from [diff.Result.Hunks]
// in the order the view holds them.
func hunkHeaders(view *line.View) []string {
	var headers []string

	for i := range view.All() {
		for _, ann := range view.Annotations(i) {
			if ann.Kind == kind.UIHunkHeader {
				headers = append(headers, ann.Content)
			}
		}
	}

	return headers
}

// heldRows returns the index of each line that view holds, in order.
func heldRows(view *line.View) []int {
	var rows []int

	for i := range view.All() {
		rows = append(rows, i)
	}

	return rows
}

// assertSameContent asserts that got is a view over the content that
// unified holds in full. So every index of unified reaches the same line
// through got, and the content of got ends where unified ends.
func assertSameContent(t *testing.T, unified, got *line.View) {
	t.Helper()

	for i, l := range unified.All() {
		assert.Same(t, l, got.Line(i), "line %d", i)
	}

	assert.Panics(t, func() { got.Line(unified.Count()) }, "the content ends where unified ends")
}

func TestSide_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want string
		side diff.Side
	}{
		"before":       {side: diff.Before, want: "before"},
		"after":        {side: diff.After, want: "after"},
		"out of range": {side: diff.Side(7), want: "Side(7)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.side.String())
		})
	}
}

func TestOrigin_Print(t *testing.T) {
	t.Parallel()

	// An Origin prints its side by name, as a log or a failed test shows
	// it.
	assert.Equal(t, "{after 3}", fmt.Sprint(diff.Origin{Side: diff.After, Index: 3}))
}
