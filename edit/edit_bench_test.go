package edit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func BenchmarkDoc_Apply(b *testing.B) {
	var (
		g = paths.Doc().Child("g")
		h = paths.Doc().Child("h")
	)

	// Each Apply reads a flow mapping on one line, as a minified JSON
	// document holds it. The path of the first matches the root, which
	// holds the mapping. The second removes the mapping.
	edits := []struct {
		fn   edit.Func
		name string
		at   paths.Path
	}{
		{
			name: "set_at_root",
			at:   paths.Doc(),
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.At(h).Set(ctx, 2)
			},
		},
		{
			name: "remove_mapping",
			at:   h,
			fn: func(_ context.Context, n *edit.Node) error {
				return n.At(g).Remove()
			},
		},
	}

	for _, e := range edits {
		for _, entries := range []int{1000, 2000, 4000} {
			var text strings.Builder

			text.WriteString("g: {")

			for i := range entries {
				if i > 0 {
					text.WriteString(", ")
				}

				fmt.Fprintf(&text, "k%d: %d", i, i)
			}

			text.WriteString("}\nh: 1\n")

			b.Run(fmt.Sprintf("%s_one_line_entries_%d", e.name, entries), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					b.StopTimer()

					doc := yamltest.FirstDocument(b, text.String(), yamltest.NoSizeLimits()...)

					d, err := edit.New(doc)
					require.NoError(b, err)

					b.StartTimer()

					require.NoError(b, d.Apply(b.Context(), e.at, e.fn))
				}
			})
		}
	}
}

func BenchmarkDoc_Apply_KeyText(b *testing.B) {
	name := paths.Doc().Child("name")

	// Each Apply sets a value beside a mapping whose keys each read as
	// another value than their text. For example, the key 01 reads as 1.
	// No call reaches such a key.
	for _, entries := range []int{1000, 2000, 4000} {
		var text strings.Builder

		text.WriteString("name: x\nids:\n")

		for i := range entries {
			fmt.Fprintf(&text, "  0%d: v\n", i+1)
		}

		b.Run(fmt.Sprintf("set_beside_entries_%d", entries), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				b.StopTimer()

				doc := yamltest.FirstDocument(b, text.String(), yamltest.NoSizeLimits()...)

				d, err := edit.New(doc)
				require.NoError(b, err)

				b.StartTimer()

				require.NoError(b, d.Apply(b.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
					return n.At(name).Set(ctx, "y")
				}))
			}
		})
	}

	ids := paths.Doc().Child("ids")

	// Each Apply removes a sequence of mappings, so the Remove takes the
	// mapping of each key whole. The time of the quoted keys is the time
	// to compare with, because the engine edits such a key.
	items := []struct {
		name, item string
	}{
		{name: "remove_items", item: "  - 0%d: v\n    k: 1\n"},
		{name: "remove_one_entry_items", item: "  - 0%d: v\n"},
		{name: "remove_quoted_items", item: "  - \"0%d\": v\n    k: 1\n"},
	}

	for _, it := range items {
		for _, entries := range []int{1000, 2000, 4000} {
			var text strings.Builder

			text.WriteString("name: x\nids:\n")

			for i := range entries {
				fmt.Fprintf(&text, it.item, i+1)
			}

			b.Run(fmt.Sprintf("%s_%d", it.name, entries), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					b.StopTimer()

					doc := yamltest.FirstDocument(b, text.String(), yamltest.NoSizeLimits()...)

					d, err := edit.New(doc)
					require.NoError(b, err)

					b.StartTimer()

					require.NoError(b, d.Apply(b.Context(), paths.Doc(), func(_ context.Context, n *edit.Node) error {
						return n.At(ids).Remove()
					}))
				}
			})
		}
	}
}

func BenchmarkDoc_Apply_NestedAliases(b *testing.B) {
	var (
		a   = paths.Doc().Child("a")
		k   = paths.MustParse("$.top.a.k")
		top = paths.Doc().Child("top")
	)

	// The aliases of the larger documents repeat more than the alias limit
	// allows, so each Source turns the limit off.
	opts := yamltest.NoSizeLimits(niceyaml.WithAliasLimit(false))

	// Each Apply sets a value inside top and then removes top. The aliases
	// inside top read the value ten times as often at each level, and none
	// of them reads it after the removal.
	for _, levels := range []int{6, 7, 8} {
		text := "top:\n" + aliasFan("  ", levels) + "z: 0\n"

		b.Run(fmt.Sprintf("inside_levels_%d", levels), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				b.StopTimer()

				doc := yamltest.FirstDocument(b, text, opts...)

				d, err := edit.New(doc)
				require.NoError(b, err)

				b.StartTimer()

				require.NoError(b, d.Apply(b.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
					err := n.At(k).Set(ctx, 2)
					if err != nil {
						return err
					}

					return n.At(top).Remove()
				}))
			}
		})
	}

	// Each Apply sets a value of the anchored mapping a and then replaces
	// a. The aliases outside a read the value ten times as often at each
	// level. The second Set keeps the anchor, so each alias of a reads the
	// new mapping.
	for _, levels := range []int{1, 2, 3} {
		text := aliasFan("", levels)

		b.Run(fmt.Sprintf("outside_levels_%d", levels), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				b.StopTimer()

				doc := yamltest.FirstDocument(b, text, opts...)

				d, err := edit.New(doc)
				require.NoError(b, err)

				b.StartTimer()

				require.NoError(b, d.Apply(b.Context(), paths.Doc(), func(ctx context.Context, n *edit.Node) error {
					err := n.At(a.Child("k")).Set(ctx, 2)
					if err != nil {
						return err
					}

					return n.At(a).Set(ctx, map[string]int{"k": 3})
				}))
			}
		})
	}
}

func BenchmarkDoc_Apply_Limits(b *testing.B) {
	replicas := paths.MustParse("$.services.svc0.replicas")

	// Each Apply sets one scalar of a file that holds one document. The
	// Source keeps its default limits, so the check of the Apply counts
	// the text against them.
	for _, n := range []int{200, 800} {
		text := services(n)

		b.Run(fmt.Sprintf("set_one_bytes_%d", len(text)), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				b.StopTimer()

				d, err := edit.New(yamltest.FirstDocument(b, text))
				require.NoError(b, err)

				b.StartTimer()

				require.NoError(b, d.Apply(b.Context(), replicas, func(ctx context.Context, n *edit.Node) error {
					return n.Set(ctx, 3)
				}))
			}
		})
	}
}
