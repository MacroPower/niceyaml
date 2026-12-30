package diff_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// benchSizes lists the input sizes the diff benchmarks share.
var benchSizes = []struct {
	name  string
	lines int
}{
	{"small_50", 50},
	{"medium_500", 500},
	{"large_2000", 2000},
}

// partlyChangedYAML returns the content of [yamltest.GenerateYAML] with
// every tenth line changed.
func partlyChangedYAML(lines int) string {
	var sb strings.Builder

	for i := range lines {
		if i%10 == 0 {
			fmt.Fprintf(&sb, "modified_key_%d: modified_value_%d\n", i, i)
		} else {
			fmt.Fprintf(&sb, "key_%d: value_%d\n", i, i)
		}
	}

	return sb.String()
}

// benchDiff measures a diff and the call of render on its result. The diff
// compares the lines of the source "a", made from yamlA, with the lines of
// the source "b", made from yamlB. The sources have no size limits, so
// every line of a large input takes part.
func benchDiff(b *testing.B, yamlA, yamlB string, render func(*diff.Result)) {
	b.Helper()
	b.ReportAllocs()

	linesA := niceyaml.NewSourceFromString(yamlA, yamltest.NoSizeLimits(niceyaml.WithName("a"))...).Lines()
	linesB := niceyaml.NewSourceFromString(yamlB, yamltest.NoSizeLimits(niceyaml.WithName("b"))...).Lines()

	for b.Loop() {
		result, err := diff.Diff(b.Context(), linesA, linesB)
		if err != nil {
			b.Fatal(err)
		}

		render(result)
	}
}

// benchUnified measures a diff through [benchDiff] and the unified view of
// its result.
func benchUnified(b *testing.B, yamlA, yamlB string) {
	b.Helper()

	benchDiff(b, yamlA, yamlB, func(r *diff.Result) { _ = r.Unified() })
}

func BenchmarkFullDiffSource(b *testing.B) {
	for _, sz := range benchSizes {
		yamlA := yamltest.GenerateYAML(sz.lines)

		changes := []struct{ name, yamlB string }{
			{"identical", yamlA},
			// Every line differs.
			{"all_changed", yamltest.GenerateLines(sz.lines, "different_key_%[1]d: different_value_%[1]d")},
			{"partial_changes", partlyChangedYAML(sz.lines)},
		}

		for _, change := range changes {
			b.Run(sz.name+"/"+change.name, func(b *testing.B) {
				benchUnified(b, yamlA, change.yamlB)
			})
		}
	}
}

func BenchmarkHunksDiffSource(b *testing.B) {
	contexts := []int{0, 3, 10}

	for _, sz := range benchSizes {
		yamlA, yamlB := yamltest.GenerateYAML(sz.lines), partlyChangedYAML(sz.lines)

		for _, ctx := range contexts {
			b.Run(fmt.Sprintf("%s/context_%d", sz.name, ctx), func(b *testing.B) {
				benchDiff(b, yamlA, yamlB, func(r *diff.Result) { _ = r.Hunks(ctx) })
			})
		}
	}
}

func BenchmarkSideBySideDiffSource(b *testing.B) {
	for _, sz := range benchSizes {
		yamlA, yamlB := yamltest.GenerateYAML(sz.lines), partlyChangedYAML(sz.lines)

		b.Run(sz.name, func(b *testing.B) {
			benchDiff(b, yamlA, yamlB, func(r *diff.Result) {
				_ = r.Before()
				_ = r.After()
			})
		})
	}
}

func BenchmarkFullDiffSource_WorstCase(b *testing.B) {
	// In the worst case, both inputs hold the same lines in a different
	// order. The search then covers every line, and the number of edits
	// that it finds grows with the input. The time thus grows close to the
	// square of the input length.
	sizes := []int{100, 500, 1000}

	for _, size := range sizes {
		yamlA := yamltest.GenerateYAML(size)

		reversed := slices.Collect(strings.Lines(yamlA))
		slices.Reverse(reversed)

		shuffled := slices.Collect(strings.Lines(yamlA))
		rng := rand.New(rand.NewPCG(1, 2))
		rng.Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})

		orders := []struct {
			name  string
			lines []string
		}{
			{"reversed", reversed},
			{"shuffled", shuffled},
		}

		for _, order := range orders {
			b.Run(fmt.Sprintf("%s_%d", order.name, size), func(b *testing.B) {
				benchUnified(b, yamlA, strings.Join(order.lines, ""))
			})
		}
	}
}

func BenchmarkFullDiffSource_NearIdentical(b *testing.B) {
	// A watched file that changes one line at a time diffs two
	// near-identical revisions. Two edits far apart leave almost the whole
	// file between the shared start and end. A changed line appears in
	// only one input, so the search leaves it out and does not find any
	// other edit. Two lines that swap places appear in both inputs, so the
	// search covers the whole file and finds only a few edits.
	const size = 20000

	yamlA := yamltest.GenerateYAML(size)

	swapped := slices.Collect(strings.Lines(yamlA))
	swapped[1], swapped[size-2] = swapped[size-2], swapped[1]

	changes := map[string]string{
		"identical":        yamlA,
		"one_line_changed": strings.Replace(yamlA, "key_10000: value_10000\n", "key_10000: changed\n", 1),
		"two_far_edits": strings.Replace(
			strings.Replace(yamlA, "key_1: value_1\n", "key_1: changed\n", 1),
			"key_19998: value_19998\n", "key_19998: changed\n", 1,
		),
		"two_far_swapped": strings.Join(swapped, ""),
	}

	for name, yamlB := range changes {
		b.Run(fmt.Sprintf("%s_%d", name, size), func(b *testing.B) {
			benchUnified(b, yamlA, yamlB)
		})
	}
}

func BenchmarkFullDiffSource_InsertAtEnd(b *testing.B) {
	// In the best case for LCS, the after input only appends lines.
	sizes := []int{100, 500, 1000}

	for _, size := range sizes {
		// The after input holds the same content and 10% more at the end.
		yamlA, yamlB := yamltest.GenerateYAML(size), yamltest.GenerateYAML(size+size/10)

		b.Run(fmt.Sprintf("append_%d", size), func(b *testing.B) {
			benchUnified(b, yamlA, yamlB)
		})
	}
}
