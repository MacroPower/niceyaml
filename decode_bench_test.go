package niceyaml_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

// BenchmarkNode_Decode_FirstDecode decodes a new parse of a document in
// each iteration. So it measures the work that a document does one time,
// on its first decode. The other benchmarks spread that work over many
// decodes. The document holds a map and a list of small mappings, and its
// type validates each of them. So self-validation reads the keys of the
// map. The document does not hold a !!int tag, a reused anchor name, or an
// alias. So its first decode should cost about as much with
// self-validation as without it.
func BenchmarkNode_Decode_FirstDecode(b *testing.B) {
	type config struct {
		M     map[string]item `yaml:"m"`
		Items []item          `yaml:"items"`
	}

	yaml := stringtest.LinesLF(
		"m:",
		"  k: {name: a, price: 1}",
		"items:",
	) + yamltest.GenerateLines(1000, "  - {name: n%[1]d, price: %[1]d}")

	for _, mode := range selfValidationModes {
		b.Run(mode.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(yaml)))

			for b.Loop() {
				b.StopTimer()

				doc := yamltest.FirstDocument(b, yaml, yamltest.NoSizeLimits()...)

				b.StartTimer()

				_, err := doc.Decode[config](b.Context(), mode.opts...)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkNode_Decode_ProblemsNested decodes a document nested many
// levels deep whose innermost value the decoder rejects. The decoder reads
// each level once, so the time per level does not grow with the depth of
// the document.
func BenchmarkNode_Decode_ProblemsNested(b *testing.B) {
	for _, depth := range []int{500, 1000, 2000, 4000} {
		doc := yamltest.FirstDocument(b, deepDocument(depth), yamltest.NoSizeLimits()...)

		benchRejected(b, fmt.Sprintf("depth_%d", depth), depth, "level", decodeIntoAs[problemDeep](), doc)
	}
}

// benchRejected runs a benchmark under name that runs decode on each of
// docs in each iteration and stops unless the decoder rejects each one. It
// reports the time per unit, of which docs hold count.
func benchRejected(
	b *testing.B,
	name string,
	count int,
	unit string,
	decode func(context.Context, *niceyaml.Node) error,
	docs ...*niceyaml.Node,
) {
	b.Helper()

	b.Run(name, func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			for _, doc := range docs {
				err := decode(b.Context(), doc)
				if !errors.Is(err, niceyaml.ErrDecode) {
					b.Fatalf("got %v, want a rejection", err)
				}
			}
		}

		yamltest.ReportTimePer(b, count, unit)
	})
}

// benchProblemServers returns a document that lists count servers. It
// writes the last server with the format last and each one before it with
// the format server. Each format takes the index of its server.
func benchProblemServers(count int, server, last string) string {
	return "servers:\n" + yamltest.GenerateLines(count-1, server) + fmt.Sprintf(last+"\n", count-1)
}

// benchProblemLayouts runs [benchRejected] for a decode into T on two
// layouts of a list of servers, at each count in counts. The layout
// last_of_N writes N-1 servers with the format server and the last with
// the format last, so the decoder rejects the last server alone. The
// layout each_of_N writes all N with the format each, so the decoder
// rejects each server.
func benchProblemLayouts[T any](b *testing.B, counts []int, server, last, each string) {
	b.Helper()

	layouts := []struct{ name, server, last string }{
		{"last_of", server, last},
		{"each_of", each, each},
	}

	for _, layout := range layouts {
		for _, count := range counts {
			doc := yamltest.FirstDocument(
				b,
				benchProblemServers(count, layout.server, layout.last),
				yamltest.NoSizeLimits()...,
			)

			benchRejected(b, fmt.Sprintf("%s_%d", layout.name, count), count, "server", decodeIntoAs[T](), doc)
		}
	}
}

// BenchmarkNode_Decode_ProblemsWide decodes a list of servers. In the
// first layout the decoder rejects the last server alone. In the second it
// rejects each server, and it reports every problem in one pass. The time
// per server does not grow with the list.
func BenchmarkNode_Decode_ProblemsWide(b *testing.B) {
	bad := "  - {name: n%d, port: http}"

	benchProblemLayouts[problemConfig](b, []int{1000, 20000}, "  - {name: n%d, port: 80}", bad, bad)
}

// BenchmarkNode_Decode_ProblemsMap decodes a map of servers. In the first
// layout the decoder rejects the last server alone. In the second it
// rejects each server, and it reports every problem in one pass. The time
// per server does not grow with the map.
func BenchmarkNode_Decode_ProblemsMap(b *testing.B) {
	bad := "  s%[1]d: {name: n%[1]d, port: http}"

	benchProblemLayouts[struct {
		Servers map[string]problemServer `yaml:"servers"`
	}](b, []int{2000, 20000}, "  s%[1]d: {name: n%[1]d, port: 80}", bad, bad)
}

// BenchmarkNode_Decode_ProblemsText decodes a list of servers whose tier
// decodes itself from text. In the first layout the decoder rejects the
// port of the last server alone. In the second the tier of each server
// does not name a tier, and the decoder reports every problem in one pass.
func BenchmarkNode_Decode_ProblemsText(b *testing.B) {
	benchProblemLayouts[struct {
		Servers []problemTiered `yaml:"servers"`
	}](
		b,
		[]int{250, 1000},
		"  - {name: n%d, tier: low, port: 80}",
		"  - {name: n%d, tier: low, port: http}",
		"  - {name: n%d, tier: mid, port: 80}",
	)
}

// BenchmarkNode_Decode_ProblemsBesideReferenceMerge decodes a map whose
// `<<` merge key reads a reference document, and whose every own entry the
// decoder rejects. The value of each entry is a scalar in the first layout
// and a sequence in the second. Each problem binds through the path of its
// entry, which the resolver cannot read beside such a merge key. The
// lookups of those paths keep the keys of each merge source that they
// read. So the time per entry does not grow with the map.
func BenchmarkNode_Decode_ProblemsBesideReferenceMerge(b *testing.B) {
	ref := yamltest.References("b: &b {zz: 1}\n")

	for _, layout := range []struct{ name, value string }{{"scalars", "bad"}, {"sequences", "[bad]"}} {
		for _, count := range []int{1000, 4000, 16000} {
			doc := yamltest.FirstDocument(
				b,
				"x:\n"+yamltest.GenerateLines(count, "  a%d: "+layout.value)+"  <<: *b\n",
				yamltest.NoSizeLimits(ref)...,
			)

			benchRejected(b, fmt.Sprintf("%s_%d", layout.name, count), count, "entry", decodeAs[struct {
				X map[string]int `yaml:"x"`
			}](), doc)
		}
	}
}

// addrItem is a mapping with a field that reads its text.
type addrItem struct {
	A netip.Addr `yaml:"a"`
	B string     `yaml:"b"`
}

// BenchmarkNode_DecodeScoped decodes each item of a list through the node
// of the item. The items of a merge layout take their value from defaults
// through a merge key. The items of the anchored layout also define an
// anchor each.
//
// The items of the text layout decode into a type with a field that reads
// text, which the items leave out. The document has a byte limit there, so
// each decode checks its tags against the limit. The items of the addr layout
// set such a field. The items of the reference_addr layout set it with an
// alias, each to an anchor of its own in a reference document. The items of
// the raw layout decode into a type that reads the whole item as text. The
// raw_flow_key layout does the same for items with a flow sequence as a key,
// and the raw_empty_key layout does so for items that start at an empty key.
//
// The time for each item does not grow with the number of items.
func BenchmarkNode_DecodeScoped(b *testing.B) {
	type item struct {
		Name  string `yaml:"name"`
		Value int    `yaml:"value"`
	}

	type textItem struct {
		Addr  *netip.Addr `yaml:"addr"`
		Name  string      `yaml:"name"`
		Value int         `yaml:"value"`
	}

	refs := func(count int) []niceyaml.SourceOption {
		return yamltest.NoSizeLimits(niceyaml.WithReferences(niceyaml.NewSourceFromString(
			yamltest.GenerateLines(count, "k%[1]d: &k%[1]d 10.0.0.1"),
			yamltest.NoSizeLimits()...,
		)))
	}

	// The defaults that the entries of a merge layout and of an anchored
	// layout take their value from.
	defaults := stringtest.LinesLF(
		"defaults: &d",
		"  value: 1",
	)

	// Each entry of a merge layout takes its value from the defaults
	// through a `<<` merge key.
	merge := stringtest.JoinLF(
		"  - <<: *d",
		"    name: item_%d",
	)

	// Each entry of an anchored layout also defines an anchor of its own.
	anchored := stringtest.JoinLF(
		"  - &a%[1]d",
		"    <<: *d",
		"    name: item_%[1]d",
	)

	noLimits := yamltest.NoSizeLimits()
	limits := []niceyaml.SourceOption{
		niceyaml.WithByteLimit(1 << 20),
		niceyaml.WithDocumentByteLimit(1 << 20),
	}

	sizes := []struct {
		decode func(context.Context, *niceyaml.Node) error
		name   string
		head   string
		entry  string
		opts   []niceyaml.SourceOption
		items  int
	}{
		{decodeAs[item](), "items_100", "", sourceBenchItem, noLimits, 100},
		{decodeAs[item](), "items_1000", "", sourceBenchItem, noLimits, 1000},
		{decodeAs[item](), "merge_items_100", defaults, merge, noLimits, 100},
		{decodeAs[item](), "merge_items_1000", defaults, merge, noLimits, 1000},
		{decodeAs[item](), "merge_items_4000", defaults, merge, noLimits, 4000},
		{decodeAs[item](), "anchored_items_4000", defaults, anchored, noLimits, 4000},
		{decodeAs[textItem](), "text_items_100", "", sourceBenchItem, limits, 100},
		{decodeAs[textItem](), "text_items_1000", "", sourceBenchItem, limits, 1000},
		{decodeAs[addrItem](), "addr_items_100", "", "  - {a: 10.0.0.1, b: x%d}", noLimits, 100},
		{decodeAs[addrItem](), "addr_items_1000", "", "  - {a: 10.0.0.1, b: x%d}", noLimits, 1000},
		{decodeAs[addrItem](), "reference_addr_items_100", "", "  - {a: *k%d, b: x}", refs(100), 100},
		{decodeAs[addrItem](), "reference_addr_items_1000", "", "  - {a: *k%d, b: x}", refs(1000), 1000},
		{decodeAs[rawText](), "raw_items_100", "", "  - a: %d", noLimits, 100},
		{decodeAs[rawText](), "raw_items_1000", "", "  - a: %d", noLimits, 1000},
		{decodeAs[rawText](), "raw_flow_key_items_100", "", "  - [a%d]: b", noLimits, 100},
		{decodeAs[rawText](), "raw_flow_key_items_1000", "", "  - [a%d]: b", noLimits, 1000},
		{decodeAs[rawText](), "raw_empty_key_items_100", "", "  - : x%d", noLimits, 100},
		{decodeAs[rawText](), "raw_empty_key_items_1000", "", "  - : x%d", noLimits, 1000},
	}

	for _, sz := range sizes {
		doc := yamltest.FirstDocument(
			b,
			sz.head+"items:\n"+yamltest.GenerateLines(sz.items, sz.entry),
			sz.opts...,
		)

		items, err := doc.Nodes(paths.Current().Child("items").IndexAll())
		require.NoError(b, err)

		b.Run(sz.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				for _, it := range items {
					err := sz.decode(b.Context(), it)
					if err != nil {
						b.Fatal(err)
					}
				}
			}

			yamltest.ReportTimePer(b, sz.items, "item")
		})
	}
}

// BenchmarkNode_DecodeRejectedStream decodes every document of a stream
// whose value at a is no int, so the decoder rejects each document. It
// reports the time per document.
func BenchmarkNode_DecodeRejectedStream(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		input := yamltest.GenerateLines(count, stringtest.JoinLF("---", "a: x%d", "b: y", "c: z"))
		docs := yamltest.Documents(b, niceyaml.NewSourceFromString(input, yamltest.NoSizeLimits()...), count)

		benchRejected(b, fmt.Sprintf("docs_%d", count), count, "doc", decodeIntoAs[struct{ A int }](), docs...)
	}
}

// benchFreshDecode runs a benchmark under name that parses input anew in
// each iteration and decodes each of its documents into a T. A document
// binds its aliases once, so only a new parse measures that work in every
// iteration. It reports the time per unit, of which input holds count.
func benchFreshDecode[T any](b *testing.B, name, input string, count int, unit string) {
	b.Helper()

	b.Run(name, func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			for _, doc := range niceyaml.NewSourceFromString(input, yamltest.NoSizeLimits()...).Documents() {
				_, err := doc.Decode[T](b.Context())
				if err != nil {
					b.Fatal(err)
				}
			}
		}

		yamltest.ReportTimePer(b, count, unit)
	})
}

// BenchmarkNode_DecodeReusedAnchorStream decodes every document of a
// stream whose documents each reuse an anchor name. The time per document
// does not grow with the stream.
func BenchmarkNode_DecodeReusedAnchorStream(b *testing.B) {
	for _, count := range []int{500, 2000} {
		input := strings.Repeat(stringtest.LinesLF("---", "a: &x 1", "b: &x 2", "c: *x"), count)

		benchFreshDecode[map[string]int](b, fmt.Sprintf("docs_%d", count), input, count, "doc")
	}
}

// BenchmarkNode_DecodeTextStream decodes every document of a stream into a
// type with a field that reads text. The decoder reads the tokens of the
// stream once for all of its documents. So the time and the memory per
// document do not grow with the stream.
func BenchmarkNode_DecodeTextStream(b *testing.B) {
	for _, count := range []int{100, 1000} {
		input := yamltest.GenerateLines(count, stringtest.JoinLF("---", "a: 10.0.0.1", "b: x%d"))

		benchFreshDecode[addrItem](b, fmt.Sprintf("docs_%d", count), input, count, "doc")
	}
}

// BenchmarkNode_DecodeReferenceAliases decodes a document whose value the
// decoder rejects at a token of a reference document. The document also
// holds many anchors that one sequence reads through aliases. The
// rejection looks through the aliases of each anchor the decode reads, so
// the time per alias does not grow with the number of anchors.
func BenchmarkNode_DecodeReferenceAliases(b *testing.B) {
	type config struct {
		Item struct{ X int } `yaml:"item"`
		Refs []any           `yaml:"refs"`
	}

	ref := yamltest.References("base: &base {x: notint}\n")

	for _, count := range []int{2000, 8000} {
		aliases := make([]string, count)
		for i := range aliases {
			aliases[i] = fmt.Sprintf("*a%d", i)
		}

		input := yamltest.GenerateLines(count, "a%[1]d: &a%[1]d {v: %[1]d}") +
			"refs: [" + strings.Join(aliases, ", ") + "]\n" +
			"item: *base\n"

		doc := yamltest.Document(b, niceyaml.NewSourceFromString(input, yamltest.NoSizeLimits(ref)...))

		benchRejected(b, fmt.Sprintf("anchors_%d", count), count, "alias", decodeAs[config](), doc)
	}
}

// BenchmarkNode_Decode_RejectionsThroughReferenceAliases decodes a mapping
// whose every value is an alias of one reference anchor, and the decoder
// rejects a value in each. The collection layout writes a collection as
// each key, so no path spells the key. The decode finds the alias of each
// rejection from the place where the decoder read the value. It does not
// test the aliases of the other entries, so the time per entry does not
// grow with the mapping.
func BenchmarkNode_Decode_RejectionsThroughReferenceAliases(b *testing.B) {
	type point struct {
		A int `yaml:"a"`
	}

	ref := yamltest.References("z: &z shared\nw: &w {a: *z}\n")

	layouts := []struct {
		decode      func(context.Context, *niceyaml.Node) error
		name, entry string
	}{
		{name: "collection", entry: "  ? {a: %d}\n  : *w", decode: decodeAs[map[string]map[point]map[string]int]()},
		{name: "named", entry: "  k%d: *w", decode: decodeAs[map[string]map[string]map[string]int]()},
	}

	for _, layout := range layouts {
		for _, count := range []int{500, 2000, 8000} {
			doc := yamltest.FirstDocument(
				b,
				"i:\n"+yamltest.GenerateLines(count, layout.entry),
				yamltest.NoSizeLimits(ref)...,
			)

			benchRejected(b, fmt.Sprintf("%s_%d", layout.name, count), count, "entry", layout.decode, doc)
		}
	}
}

// BenchmarkNode_DecodeOverReferences decodes many small files that each
// read one anchor of a shared file of defaults, each file from a Source of
// its own. A validator decodes each file too, so each file runs two
// decodes. Every Source shares the parse of the defaults, and each decode
// reads the anchors its aliases reach. So the time per file does not grow
// with the defaults.
func BenchmarkNode_DecodeOverReferences(b *testing.B) {
	type config struct {
		Server struct {
			Host string `yaml:"host"`
			Port int    `yaml:"port"`
		} `yaml:"server"`
		Local struct {
			Port int `yaml:"port"`
		} `yaml:"local"`
		Name string `yaml:"name"`
	}

	const files = 200

	untyped := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		_, err := n.Decode[any](ctx)

		return err
	})

	for _, anchors := range []int{100, 1000} {
		defaults := niceyaml.NewSourceFromString(
			yamltest.GenerateLines(anchors, "a%[1]d: &a%[1]d {host: host%[1]d.example.internal, port: %[1]d}"),
			yamltest.NoSizeLimits()...,
		)

		inputs := make([]string, files)
		for i := range inputs {
			inputs[i] = fmt.Sprintf("name: n%d\nlocal: &local {port: 1}\nserver: *a%d\nother: *local\n", i, i%anchors)
		}

		b.Run(fmt.Sprintf("defaults_%dKiB", len(defaults.Text())>>10), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				for _, input := range inputs {
					doc := yamltest.Document(b, niceyaml.NewSourceFromString(input, niceyaml.WithReferences(defaults)))

					_, err := doc.Decode[config](b.Context(), niceyaml.WithValidator(untyped))
					if err != nil {
						b.Fatal(err)
					}
				}
			}

			yamltest.ReportTimePer(b, files, "file")
		})
	}
}

// BenchmarkNode_DecodeSelfAliases decodes a document whose one anchor
// holds many aliases to itself, which the decoder reads as null. The
// decode walks the anchor once rather than once per alias, so the time per
// alias does not grow with the number of aliases.
func BenchmarkNode_DecodeSelfAliases(b *testing.B) {
	for _, count := range []int{2000, 8000} {
		input := "a: &a\n" + strings.Repeat("  - *a\n", count)

		benchFreshDecode[map[string]any](b, fmt.Sprintf("aliases_%d", count), input, count, "alias")
	}
}

// BenchmarkNode_Decode_RejectionInRepeatedReferenceAnchor decodes an alias
// of a reference anchor u whose values are aliases of an anchor b. The
// values of b are in turn aliases of an anchor a. The text of the
// reference grows with the count of keys of each anchor. The decoder reads
// u as a value of the count cubed.
//
// In the root layout, the decoder rejects u itself. In the repeated layout,
// it rejects b, which every value of u repeats. The decode finds the path
// to the rejected token through the anchors on the way to it. So the time
// per key does not grow with the anchors.
//
// The metric retained-B is the heap that the first decode leaves live on a
// new document and its Source.
func BenchmarkNode_Decode_RejectionInRepeatedReferenceAnchor(b *testing.B) {
	flow := func(count int, format string) string {
		parts := make([]string, count)
		for i := range parts {
			parts[i] = fmt.Sprintf(format, i)
		}

		return "{" + strings.Join(parts, ", ") + "}"
	}

	layouts := []struct {
		decode func(doc *niceyaml.Node) error
		name   string
	}{
		{name: "root", decode: func(doc *niceyaml.Node) error {
			_, err := doc.Decode[struct {
				Port int `yaml:"port"`
			}](b.Context())

			return err
		}},
		{name: "repeated", decode: func(doc *niceyaml.Node) error {
			_, err := doc.Decode[struct {
				Port struct {
					Y0 struct {
						X0 int `yaml:"x0"`
					} `yaml:"y0"`
				} `yaml:"port"`
			}](b.Context())

			return err
		}},
	}

	for _, layout := range layouts {
		for _, count := range []int{50, 100, 200} {
			ref := yamltest.References(stringtest.LinesLF(
				"a: &a "+flow(count, "k%d: 1"),
				"b: &b "+flow(count, "x%d: *a"),
				"u: &u "+flow(count, "y%d: *b"),
			))
			// The alias reads every key of a once for each key of b and of
			// u, so the Source turns the alias limit off.
			opts := yamltest.NoSizeLimits(ref, niceyaml.WithAliasLimit(false))
			newDoc := func() *niceyaml.Node { return yamltest.FirstDocument(b, "port: *u\n", opts...) }
			decode := func(doc *niceyaml.Node) {
				if !errors.Is(layout.decode(doc), niceyaml.ErrWrongKind) {
					b.Fatal("got no rejection of the kind of a value")
				}
			}

			b.Run(fmt.Sprintf("%s_%d", layout.name, count), func(b *testing.B) {
				b.ReportAllocs()

				doc := newDoc()

				for b.Loop() {
					decode(doc)
				}

				yamltest.ReportTimePer(b, count, "key")
				reportRetained(b, newDoc, decode)
			})
		}
	}
}

// BenchmarkNode_Decode_UnknownFieldsFromReferenceMerge decodes, under
// [niceyaml.UnknownFieldsReject], mappings whose `<<` merge key brings in
// keys of a reference document that the struct does not declare. The
// decoder reports each such key at the alias of its merge key, in one
// pass.
//
// The keys layout reads one mapping that merges an anchor of more and more
// keys. The mappings layout reads more and more mappings that each merge
// one anchor of 200 keys. The merge keys of its larger documents repeat
// more than the alias limit allows, so each Source turns the limit off. The
// go-yaml decoder reads each key that each merge key brings in, so the time
// per merged key does not grow with the number of keys in either layout.
//
// The metric retained-B is the heap that the first decode leaves live on a
// new document and its Source. The documents of each size read one
// reference Source. It keeps the keys of its anchor that the decodes before
// the count read, so the count does not hold them.
func BenchmarkNode_Decode_UnknownFieldsFromReferenceMerge(b *testing.B) {
	// The anchor writes each key on a line of its own, as a file of
	// defaults does.
	keys := func(count int) string {
		return "\n  price: 1\n" + yamltest.GenerateLines(count, "  q%d: 1")
	}

	decode := func(doc *niceyaml.Node) {
		_, err := doc.Decode[struct {
			Items []struct {
				Price int `yaml:"price"`
			} `yaml:"items"`
		}](b.Context(), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
		if !errors.Is(err, niceyaml.ErrUnknownField) {
			b.Fatalf("got %v, want unknown fields", err)
		}
	}

	sizes := []struct {
		name            string
		mappings, count int
	}{
		{name: "keys_1000", mappings: 1, count: 1000},
		{name: "keys_4000", mappings: 1, count: 4000},
		{name: "keys_16000", mappings: 1, count: 16000},
		{name: "mappings_100", mappings: 100, count: 200},
		{name: "mappings_400", mappings: 400, count: 200},
		{name: "mappings_1600", mappings: 1600, count: 200},
	}

	for _, size := range sizes {
		input := "items:\n" + strings.Repeat("  - <<: *u\n", size.mappings)
		ref := yamltest.References("u: &u" + keys(size.count))
		opts := yamltest.NoSizeLimits(ref, niceyaml.WithAliasLimit(false))
		newDoc := func() *niceyaml.Node { return yamltest.FirstDocument(b, input, opts...) }

		b.Run(size.name, func(b *testing.B) {
			b.ReportAllocs()

			doc := newDoc()

			for b.Loop() {
				decode(doc)
			}

			yamltest.ReportTimePer(b, size.mappings*size.count, "key")
			reportRetained(b, newDoc, decode)
		})
	}
}

// BenchmarkNode_Decode_OrderedMergeOverride decodes into ordered maps a
// mapping that merges a large anchor and then writes each key of the
// anchor again. Each own key takes the place of the item that the merge
// key brought in. So the time per key does not grow with the anchor.
func BenchmarkNode_Decode_OrderedMergeOverride(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		yaml := "big: &big\n" + yamltest.GenerateLines(count, "  k%d: 0") +
			"m:\n  <<: *big\n" + yamltest.GenerateLines(count, "  k%d: 1")
		doc := yamltest.FirstDocument(b, yaml, yamltest.NoSizeLimits()...)

		b.Run(fmt.Sprintf("keys_%d", count), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := doc.Decode[any](b.Context(), niceyaml.WithYAMLOrderedMaps(true))
				if err != nil {
					b.Fatal(err)
				}
			}

			yamltest.ReportTimePer(b, count, "key")
		})
	}
}

// BenchmarkNode_Decode_MergeChain decodes a chain of mappings in which
// each mapping merges the mapping before it and adds a key of its own. It
// decodes the chain into maps, into ordered maps, into typed maps, and
// into structs with an inline map. The decoder reads each mapping through
// every mapping before it, so the document holds count*(count+1)/2 keys to
// read.
//
// The decoder writes each key that a merge brings in one time, straight
// into the map of the mapping that it decodes. At each merge key, the
// decoder adds one anchor to the anchors that it has entered. It does not
// copy them, so the time per key does not grow with the chain. The Source
// of each document turns the alias limit off, because the longest chain is
// past it.
func BenchmarkNode_Decode_MergeChain(b *testing.B) {
	loose := func(opts ...niceyaml.DecodeOption) func(context.Context, *niceyaml.Node) error {
		return func(ctx context.Context, doc *niceyaml.Node) error {
			_, err := doc.Decode[any](ctx, opts...)

			return err
		}
	}
	modes := []struct {
		decode func(context.Context, *niceyaml.Node) error
		name   string
	}{
		{loose(), "map"},
		{loose(niceyaml.WithYAMLOrderedMaps(true)), "ordered"},
		{func(ctx context.Context, doc *niceyaml.Node) error {
			_, err := doc.Decode[map[string]map[string]int](ctx)

			return err
		}, "typed"},
		{func(ctx context.Context, doc *niceyaml.Node) error {
			_, err := doc.Decode[map[string]struct {
				M map[string]int `yaml:",inline"`
			}](ctx)

			return err
		}, "struct"},
	}

	for _, count := range []int{60, 120, 240} {
		var sb strings.Builder

		sb.WriteString("a0: &a0 {k0: 0}\n")

		for i := 1; i < count; i++ {
			fmt.Fprintf(&sb, "a%[1]d: &a%[1]d {<<: *a%[2]d, k%[1]d: %[1]d}\n", i, i-1)
		}

		doc := yamltest.FirstDocument(b, sb.String(), yamltest.NoSizeLimits(niceyaml.WithAliasLimit(false))...)

		for _, mode := range modes {
			b.Run(fmt.Sprintf("%s_%d", mode.name, count), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					err := mode.decode(b.Context(), doc)
					if err != nil {
						b.Fatal(err)
					}
				}

				yamltest.ReportTimePer(b, count*(count+1)/2, "key")
			})
		}
	}
}

// BenchmarkNode_Decode_TextOfFlowSequence decodes a long flow sequence
// into a value that decodes itself from text. So the decoder writes the
// text of the sequence for that value. Each entry of the sequence is an
// explicit key with a string tag and without content. The decoder adds
// each entry to the text without a copy of the entries before it. It finds
// the end of the sequence one time for all of its entries. So the time and
// the memory per entry do not grow with the sequence.
func BenchmarkNode_Decode_TextOfFlowSequence(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		doc := yamltest.FirstDocument(
			b,
			"v: ["+strings.Repeat("? !!str, ", count)+"1]\n",
			yamltest.NoSizeLimits()...,
		)

		b.Run(fmt.Sprintf("entries_%d", count), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := doc.Decode[struct {
					V rawText `yaml:"v"`
				}](b.Context())
				if err != nil {
					b.Fatal(err)
				}
			}

			yamltest.ReportTimePer(b, count, "entry")
		})
	}
}

// BenchmarkNode_Decode_TextOfFlowMapping decodes a long flow mapping into
// a value that decodes itself from text. So the decoder writes the text of
// the mapping for that value. The decoder adds each pair to the text
// without a copy of the pairs before it. So the time and the memory per
// pair do not grow with the mapping.
func BenchmarkNode_Decode_TextOfFlowMapping(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		var pairs strings.Builder

		for i := range count {
			fmt.Fprintf(&pairs, "k%d: 1, ", i)
		}

		doc := yamltest.FirstDocument(
			b,
			"v: {"+pairs.String()+"z: 1}\n",
			yamltest.NoSizeLimits()...,
		)

		b.Run(fmt.Sprintf("entries_%d", count), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := doc.Decode[struct {
					V rawText `yaml:"v"`
				}](b.Context())
				if err != nil {
					b.Fatal(err)
				}
			}

			yamltest.ReportTimePer(b, count, "entry")
		})
	}
}
