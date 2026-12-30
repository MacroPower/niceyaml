package edit_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

// services returns a document of n services, each with an image, a
// comment, a count of replicas, and a sequence of ports.
func services(n int) string {
	var b strings.Builder

	b.WriteString("services:\n")

	for i := range n {
		fmt.Fprintf(
			&b,
			"  svc%d:\n    image: \"nginx:1.%d\" # pinned\n    replicas: 1\n    ports:\n      - 80\n      - 443\n",
			i,
			i,
		)
	}

	return b.String()
}

// timedDoc returns a Doc of the first document of text, with the name and
// the options of a Doc from [newDoc]. Unlike newDoc, it does not keep a
// reference to the Doc, so the Doc of each timed turn becomes garbage when
// the turn ends. A test that times many Applies of a large text then holds
// the Doc of one turn at a time.
func timedDoc(t *testing.T, text string) *edit.Doc {
	t.Helper()

	doc := yamltest.FirstDocument(t, text, niceyaml.WithName("test.yaml"))

	d, err := edit.New(doc, edit.WithAppName("cafe"), edit.WithProtected(typeFields...))
	require.NoError(t, err)

	return d
}

// setTime returns the duration of an Apply that sets the one value at path
// to 3 on a new Doc of text. The Apply must fail when fails is true and
// pass otherwise. Tests bound the time of a larger Apply by a multiple of
// it, so the load of the machine scales the bound too.
func setTime(t *testing.T, text string, path paths.Path, fails bool) time.Duration {
	t.Helper()

	d := timedDoc(t, text)
	start := time.Now()

	err := d.Apply(t.Context(), path, func(ctx context.Context, n *edit.Node) error {
		return n.Set(ctx, 3)
	})
	elapsed := time.Since(start)

	if fails {
		require.Error(t, err)
	} else {
		require.NoError(t, err)
	}

	return elapsed
}

// turnTimes runs one and then all in each turn, for the given number of
// turns. It returns the median of the durations that one returns, then the
// median of the durations that all returns.
//
// Tests time a smaller Apply in one and a larger Apply in all. They bound
// the median time of the larger Apply by a multiple of the median time of
// the smaller one. A load on the machine that lasts for several turns
// slows both Applies, so it scales the bound too. A shorter burst of load
// slows only the Applies that run during it. The burst moves a median only
// when it lasts for more than half of the turns of one of them.
func turnTimes(turns int, one, all func() time.Duration) (time.Duration, time.Duration) {
	ones := make([]time.Duration, 0, turns)
	alls := make([]time.Duration, 0, turns)

	for range turns {
		ones = append(ones, one())
		alls = append(alls, all())
	}

	return median(ones), median(alls)
}

// threadTime returns the CPU time that the calling goroutine spends in f.
// It locks the goroutine to its thread while f runs. It reads the CPU
// clock of the thread, as [threadClock] gives it, before and after f. So
// the time does not count the time that the thread waits for a CPU. It
// does not count the work of other goroutines or most of the work of the
// garbage collector. It counts the share of the collection that the
// allocations of f pay.
func threadTime(t *testing.T, f func()) time.Duration {
	t.Helper()

	runtime.LockOSThread()

	defer runtime.UnlockOSThread()

	start := threadClock(t)

	f()

	return threadClock(t) - start
}

func TestDoc_Apply_Queue(t *testing.T) {
	t.Parallel()

	setTo := func(v any) func(*edit.Doc) edit.Func {
		return func(*edit.Doc) edit.Func {
			return func(ctx context.Context, n *edit.Node) error { return n.Set(ctx, v) }
		}
	}

	// The Func of setBy sets each place to the value that its key names in
	// vs. It does not set a place whose key vs lacks.
	setBy := func(vs map[string]any) func(*edit.Doc) edit.Func {
		return func(*edit.Doc) edit.Func {
			return func(ctx context.Context, n *edit.Node) error {
				v, ok := vs[n.Key()]
				if !ok {
					return nil
				}

				return n.Set(ctx, v)
			}
		}
	}

	// The Func of setThenRead sets the scalar at the path set to "xyz". It
	// then returns the error of a decode of the path read.
	setThenRead := func(set, read string) func(*edit.Doc) edit.Func {
		return func(*edit.Doc) edit.Func {
			return func(ctx context.Context, n *edit.Node) error {
				err := n.At(paths.MustParse(set)).Set(ctx, "xyz")
				if err != nil {
					return err
				}

				_, err = n.At(paths.MustParse(read)).Decode[any](ctx)

				return err
			}
		}
	}

	// Each row runs on two Docs. The Sets of one Doc wait for the end of
	// the Apply. The other Doc parses and checks the text after each call.
	// Both Docs must fail with the same message or leave the same text.
	tcs := map[string]struct {
		fn     func(d *edit.Doc) edit.Func
		before string
		path   string
		// The text after the Apply, or "" for a row that only compares.
		want string
		// A part of the message of the error of the Apply, or "".
		err string
		dup bool
	}{
		"set of each count of replicas": {
			before: services(3),
			path:   "$.services.*.replicas",
			fn:     setTo(3),
			want:   strings.ReplaceAll(services(3), "replicas: 1", "replicas: 3"),
		},
		"set of each port": {
			before: services(2),
			path:   "$.services.*.ports[*]",
			fn:     setTo(8080),
			want:   strings.ReplaceAll(strings.ReplaceAll(services(2), "- 80\n", "- 8080\n"), "- 443\n", "- 8080\n"),
		},
		"set of each quoted value": {
			before: stringtest.LinesLF(`a: "x" # one`, "b: 'y'", "c: z  # three"),
			path:   "$.*",
			fn:     setTo("w"),
			want:   stringtest.LinesLF(`a: "w" # one`, "b: 'w'", "c: w  # three"),
		},
		"set of strings that need quotes": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3", "d: 4", "e: 5"),
			path:   "$.*",
			fn:     setBy(map[string]any{"a": "yes", "b": "", "c": "#x", "d": "- x", "e": "1.0"}),
		},
		"set of values of each kind": {
			before: stringtest.LinesLF("a: x", "b: 1", "c: true", "d: 1.5", "e: .inf"),
			path:   "$.*",
			fn: setBy(map[string]any{
				"a": int64(-7), "b": "one", "c": uint64(18446744073709551615), "d": false, "e": float32(2.5),
			}),
		},
		"set of a string on two lines": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   "$.*",
			fn:     setBy(map[string]any{"a": "x", "b": "one\ntwo", "c": "z"}),
		},
		"set of a long string": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn:     setTo(strings.Repeat("word ", 60)),
		},
		"set of the same values": {
			before: stringtest.LinesLF("a: 1 # one", "b: x", "c: 3"),
			path:   "$.*",
			fn:     setBy(map[string]any{"a": 1, "b": "x", "c": 4}),
			want:   stringtest.LinesLF("a: 1 # one", "b: x", "c: 4"),
		},
		"set of a key that go-yaml's encoder misreads between two sets": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   "$.*",
			fn:     setBy(map[string]any{"a": "x", "b": map[[1]int]int{{1}: 1}, "c": "w"}),
			err:    "go-yaml's encoder writes a key of type [1]int as a collection key",
		},
		"set of a key that go-yaml's encoder writes as a collection key": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn:     setBy(map[string]any{"a": 2, "b": map[[1]int]int{{1}: 1}}),
			err:    "$.b",
		},
		"set of a protected value": {
			before: stringtest.LinesLF("a: 1", "kind: Cafe", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					if n.Key() == "b" {
						return n.At(paths.Doc().Child("kind")).Set(ctx, "x")
					}

					return n.Set(ctx, "x")
				}
			},
			err: "protected",
		},
		"set that the decode of the user's text fails": {
			// The decode after the Set of $.b fails on $.a, and the
			// problem names the Set of $.b, which came first.
			before: stringtest.LinesLF("a: !!bool x", "b: 1", "c: 2"),
			path:   "$.*",
			fn:     setBy(map[string]any{"b": 5, "c": 6}),
			err:    "`-- cafe.jacobcolvin.com/v1 sets $.b",
		},
		"text with CRLF line breaks": {
			before: stringtest.JoinCRLF("a: 1", "b:", "  - 2", "  - 3", ""),
			path:   "$..*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					if n.Kind() != niceyaml.NodeScalar {
						return nil
					}

					return n.Set(ctx, "v")
				}
			},
			want: stringtest.JoinCRLF("a: v", "b:", "  - v", "  - v", ""),
		},
		"text without a final newline": {
			before: stringtest.JoinLF("a: 1", "b: 2"),
			path:   "$.*",
			fn:     setTo(9),
			want:   stringtest.JoinLF("a: 9", "b: 9"),
		},
		"text after a byte order mark": {
			before: "\uFEFFa: 1\nb: 2\n",
			path:   "$.*",
			fn:     setTo(9),
			want:   "a: 9\nb: 9\n",
		},
		"text of the first of two documents": {
			before: stringtest.LinesLF("a: 1", "b: 2", "# next", "---", "a: 3"),
			path:   "$.*",
			fn:     setTo(9),
			want:   stringtest.LinesLF("a: 9", "b: 9"),
		},
		"set beside a block scalar at the end of a text without a final newline": {
			before: stringtest.JoinLF("a: 1", "b: |", "  x"),
			path:   "$.a",
			fn:     setTo(2),
			want:   stringtest.JoinLF("a: 2", "b: |", "  x"),
		},
		"set beside a flow mapping and a tag": {
			before: stringtest.LinesLF("a: {x: 1}", "b: !t 2", "c: 3"),
			path:   "$..*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					if n.Kind() != niceyaml.NodeScalar {
						return nil
					}

					return n.Set(ctx, 7)
				}
			},
		},
		"set beside an anchor": {
			before: stringtest.LinesLF("a: &x 1", "b: 2", "c: *x"),
			path:   "$.*",
			fn:     setBy(map[string]any{"b": 5}),
			want:   stringtest.LinesLF("a: &x 1", "b: 5", "c: *x"),
		},
		"set of a key that the Source repeats": {
			before: stringtest.LinesLF("a: 1", "b: 2", "a: 3"),
			path:   "$.*",
			fn:     setTo(9),
			err:    "a key that its mapping repeats",
			dup:    true,
		},
		"decode of each place before its set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					v, err := n.Decode[int](ctx)
					if err != nil {
						return err
					}

					return n.Set(ctx, v*10)
				}
			},
			want: stringtest.LinesLF("a: 10", "b: 20", "c: 30"),
		},
		"reads of a place after its set": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, "x"+n.Key())
					if err != nil {
						return err
					}

					v, err := n.Decode[string](ctx)
					if err != nil {
						return err
					}

					text, ok := n.Scalar()
					if v != "x"+n.Key() || !ok || text != v || n.Kind() != niceyaml.NodeScalar {
						return fmt.Errorf("the reads of %s give %q and %q", n.Path(), v, text)
					}

					return nil
				}
			},
			want: stringtest.LinesLF("a: xa", "b: xb"),
		},
		"scalar of a place after its set, before a decode": {
			before: stringtest.LinesLF("a: 1 # one", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, "x"+n.Key())
					if err != nil {
						return err
					}

					text, ok := n.Scalar()
					if !ok || text != "x"+n.Key() {
						return fmt.Errorf("the scalar of %s reads %q after its set", n.Path(), text)
					}

					return nil
				}
			},
			want: stringtest.LinesLF("a: xa # one", "b: xb"),
		},
		"decode of the mapping after a set inside it": {
			before: stringtest.LinesLF("m:", "  a: 1", "  b: 2"),
			path:   "$.m",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.At(paths.Current().Child("a")).Set(ctx, 5)
					if err != nil {
						return err
					}

					m, err := n.Decode[map[string]int](ctx)
					if err != nil {
						return err
					}

					return n.At(paths.Current().Child("b")).Set(ctx, m["a"]+1)
				}
			},
			want: stringtest.LinesLF("m:", "  a: 5", "  b: 6"),
		},
		"text of the document after a set": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(d *edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, 7)
					if err != nil {
						return err
					}

					if !strings.Contains(d.Text(), n.Key()+": 7") || !d.Edited() {
						return fmt.Errorf("the Doc does not show the set of %s", n.Path())
					}

					return nil
				}
			},
			want: stringtest.LinesLF("a: 7", "b: 7"),
		},
		"edited state of the document after a set": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.a",
			fn: func(d *edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, 7)
					if err != nil {
						return err
					}

					if !d.Edited() {
						return fmt.Errorf("the Doc does not report the set of %s as an edit", n.Path())
					}

					return nil
				}
			},
			want: stringtest.LinesLF("a: 7", "b: 2"),
		},
		"node of the document after a set": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(d *edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, 7)
					if err != nil {
						return err
					}

					text := d.Node().Source().Text()
					if !strings.Contains(text, n.Key()+": 7") {
						return fmt.Errorf("the node of the Doc reads %q after the set of %s", text, n.Path())
					}

					return nil
				}
			},
			want: stringtest.LinesLF("a: 7", "b: 7"),
		},
		"decode of a key below a scalar after its set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c:", "  - 1"),
			path:   "$",
			fn:     setThenRead("$.a", "$.a.b"),
			err:    "sets $.a from this value",
		},
		"decode of an item below a scalar after its set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c:", "  - 1"),
			path:   "$",
			fn:     setThenRead("$.a", "$.a[3]"),
			err:    "sets $.a from this value",
		},
		"decode of a path two steps below a scalar after its set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c:", "  - 1"),
			path:   "$",
			fn:     setThenRead("$.a", "$.a[0].x"),
			err:    "sets $.a from this value",
		},
		"decode of a missing key beside a scalar after its set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c:", "  - 1"),
			path:   "$",
			fn:     setThenRead("$.a", "$.d"),
			err:    "$.d",
		},
		"decode of a missing item after a set": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c:", "  - 1"),
			path:   "$",
			fn:     setThenRead("$.a", "$.c[4]"),
			err:    "$.c[4]",
		},
		"decode of a missing key of a mapping after a set inside it": {
			before: stringtest.LinesLF("a: 1", "m:", "  b: 2", "  c: 3"),
			path:   "$",
			fn:     setThenRead("$.m.b", "$.m.x"),
			err:    "$.m.x",
		},
		"decode of a missing item of a sequence after a set inside it": {
			before: stringtest.LinesLF("a: 1", "s:", "  - 2", "  - 3"),
			path:   "$",
			fn:     setThenRead("$.s[0]", "$.s[5]"),
			err:    "$.s[5]",
		},
		"two sets of one place": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, 3)
					if err != nil {
						return err
					}

					return n.Set(ctx, "x")
				}
			},
			want: stringtest.LinesLF("a: x", "b: x"),
		},
		"set and then a removal": {
			before: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					if n.Key() == "b" {
						return n.Remove()
					}

					return n.Set(ctx, 0)
				}
			},
			want: stringtest.LinesLF("a: 0", "c: 0"),
		},
		"set and then a path through the scalar": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, "x")
					if err != nil {
						return err
					}

					return n.At(paths.Current().Child("c")).Set(ctx, 1)
				}
			},
			err: "$.a",
		},
		"set and then a node below the scalar from before the set": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					below := n.At(paths.Current().Child("c"))

					err := n.Set(ctx, "x")
					if err != nil {
						return err
					}

					return below.Set(ctx, 1)
				}
			},
			err: "lost its place",
		},
		"set and then an error of the func": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					err := n.Set(ctx, 5)
					if err != nil || n.Key() == "a" {
						return err
					}

					return errors.New("stop")
				}
			},
			err: "stop",
		},
		"set of a key that go-yaml's encoder misreads and then an error of the func": {
			before: stringtest.LinesLF("a: 1", "b: 2"),
			path:   "$.*",
			fn: func(*edit.Doc) edit.Func {
				return func(ctx context.Context, n *edit.Node) error {
					if n.Key() == "a" {
						return n.Set(ctx, map[[1]int]int{{1}: 1})
					}

					return errors.New("stop")
				}
			},
			err: "go-yaml's encoder writes a key of type [1]int as a collection key",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(tc.dup)}
			path := paths.MustParse(tc.path)

			run := func(d *edit.Doc) error {
				return d.Apply(t.Context(), path, tc.fn(d), label)
			}

			d := newDoc(t, tc.before, opts...)
			err := run(d)

			requireEachCall(t, d, err, tc.before, opts, run)

			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, niceyaml.FormatError(err), tc.err)
				assert.Equal(t, tc.before, d.Text())

				return
			}

			require.NoError(t, err)

			if tc.want != "" {
				assert.Equal(t, tc.want, d.Text())
			}
		})
	}
}

func TestDoc_Apply_Queue_Deadline(t *testing.T) {
	t.Parallel()

	// A Set of each of 500 counts in 45 KiB of text parses and checks
	// the text once. So the Apply takes a few times as long as a Set of
	// one count and ends well before a deadline of 100 times the time of
	// that Set. A parse and a check of the whole text after each Set takes
	// about 500 times as long.
	//
	// Each turn times a Set of one count and then runs the Apply with the
	// deadline that the Set gives it. The test requires the Apply to end
	// before its deadline in more than half of the turns. A load on the
	// machine that lasts for several turns slows both the Set and the
	// Apply of each turn. A shorter burst of load makes the Apply of a
	// turn miss its deadline only when the burst slows that Apply and not
	// its Set. So the burst fails the test only when it lasts for more
	// than half of the turns.
	const turns = 5

	before := services(500)
	want := strings.ReplaceAll(before, "replicas: 1", "replicas: 3")
	one := paths.MustParse("$.services.svc0.replicas")
	met := 0

	for range turns {
		unit := setTime(t, before, one, false)
		d := timedDoc(t, before)

		ctx, cancel := context.WithTimeout(t.Context(), 100*unit)
		err := d.Apply(ctx, paths.MustParse("$.services.*.replicas"), func(ctx context.Context, n *edit.Node) error {
			return n.Set(ctx, 3)
		})

		cancel()

		if err != nil {
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, before, d.Text())

			continue
		}

		met++

		assert.Equal(t, want, d.Text())
	}

	assert.Greater(t, met, turns/2)
}

func TestDoc_Apply_Queue_Scalars(t *testing.T) {
	t.Parallel()

	// Each row sets each of 5,000 small scalars in one Apply. Each Set
	// that waits costs about the same whatever the number of Sets before
	// it. So the Apply takes a few times as long as an Apply of the Set of
	// one scalar. That Apply parses and checks the text as well. A Set
	// whose cost grows with the number of the Sets that wait makes the
	// Apply take dozens of times as long.
	//
	// The test compares the CPU time that the goroutine of each Apply
	// spends, as [threadTime] measures it, and not the wall-clock time. A
	// load on the machine takes the CPUs away from the test for a share of
	// each second. A long Apply can lose a larger share than a short one.
	// The CPU time does not count the time that the Apply waits for a CPU,
	// so the load leaves it about the same.
	//
	// The test takes the median of each Apply in three turns. Under the
	// race detector, a turn on the mapping takes more than a second. So
	// the test takes fewer turns than the cheaper tests of the queue.
	//
	// The coverage counters of a coverage run slow the queue more than the
	// parse, so they about double the ratio. The bounds leave room for
	// them.
	const turns = 3

	tcs := map[string]struct {
		before string
		path   string
		one    string
		want   string
		bound  int
	}{
		"items of a sequence": {
			before: "s:\n" + strings.Repeat("  - 1\n", 5000),
			path:   "$.s[*]",
			one:    "$.s[0]",
			want:   "s:\n" + strings.Repeat("  - 3\n", 5000),
			bound:  30,
		},
		"keys of a mapping": {
			// The Set of one key costs more on a mapping of many keys than
			// the Set of one item costs on a sequence of as many items. So
			// the whole Apply takes fewer times as long as that Set, and
			// the bound is lower.
			before: strings.ReplaceAll(keys(5000), " # count", ""),
			path:   "$.*",
			one:    "$.k0",
			want:   strings.ReplaceAll(strings.ReplaceAll(keys(5000), " # count", ""), ": 1\n", ": 3\n"),
			bound:  12,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// ApplyTime runs an Apply that sets each place of path to 3 on
			// a new Doc of the text of the row. It returns the CPU time of
			// the Apply and the text that the Apply leaves.
			applyTime := func(path paths.Path) (time.Duration, string) {
				d := timedDoc(t, tc.before)

				var err error

				elapsed := threadTime(t, func() {
					err = d.Apply(t.Context(), path, func(ctx context.Context, n *edit.Node) error {
						return n.Set(ctx, 3)
					})
				})

				require.NoError(t, err)

				return elapsed, d.Text()
			}

			unit, elapsed := turnTimes(turns, func() time.Duration {
				elapsed, _ := applyTime(paths.MustParse(tc.one))

				return elapsed
			}, func() time.Duration {
				elapsed, text := applyTime(paths.MustParse(tc.path))
				assert.Equal(t, tc.want, text)

				return elapsed
			})

			assert.Less(t, elapsed, time.Duration(tc.bound)*unit)
		})
	}
}

func TestDoc_Apply_Queue_Reads(t *testing.T) {
	t.Parallel()

	// The Func reads each item of a sequence of 20,000 small scalars
	// before it sets the item. Each read checks the bytes of the Sets that
	// wait, and a read of an item that no Set wrote keeps the queue. The
	// check costs about the same whatever the number of Sets that wait. So
	// the reads of one of the last 2,000 items take about as long as the
	// reads of one of the first 2,000, when fewer than 2,000 Sets waited.
	// A check that compares the bytes of the read with those of each Set
	// that waits makes the last reads take many times as long.
	//
	// The test compares the median time of the reads of an item in the two
	// windows. A burst of load on the machine slows only the reads that
	// run during it. So the burst moves a median only when it lasts for
	// more than half of a window.
	const (
		items  = 20000
		window = 2000
		reads  = 4
	)

	before := "s:\n" + strings.Repeat("  - 1\n", items)
	d := newDoc(t, before)

	// The time of the reads of each item, in the order of the items.
	times := make([]time.Duration, 0, items)

	err := d.Apply(t.Context(), paths.MustParse("$.s[*]"), func(ctx context.Context, n *edit.Node) error {
		start := time.Now()

		for range reads {
			ok, err := n.Exists()
			if err != nil {
				return err
			}

			if !ok {
				return fmt.Errorf("%s holds no value", n.Path())
			}
		}

		times = append(times, time.Since(start))

		return n.Set(ctx, 3)
	})

	require.NoError(t, err)
	require.Len(t, times, items)
	assert.Less(t, median(times[items-window:]), 3*median(times[:window]))
	assert.Equal(t, "s:\n"+strings.Repeat("  - 3\n", items), d.Text())
}

// median returns the middle duration of ds in sorted order, or the slower
// of the two in the middle when ds holds an even number of durations.
func median(ds []time.Duration) time.Duration {
	sorted := slices.Sorted(slices.Values(ds))

	return sorted[len(sorted)/2]
}

func TestDoc_Apply_Queue_FailedSets(t *testing.T) {
	t.Parallel()

	// For each of 200 small scalars, the Func sets the protected kind of
	// the document and ignores the error. Each such Set fails before it
	// joins the queue, so it does not leave a queue behind it. A Set that
	// fails costs the same whatever the size of the text. So a Set on a
	// text with a long string after the scalars takes about as long as a
	// Set on the text without it. A Set that fails but still takes memory
	// that grows with the text takes several times as long on the longer
	// text, even under the race detector.
	//
	// The longer text holds 1 MiB of string. That string is more than the
	// default byte limit, so both Docs turn the limits off.
	//
	// The test compares the median time of a Set on the two texts. The
	// Applies on the two texts take turns, so a load on the machine that
	// lasts for several turns slows the Sets on both texts. A shorter
	// burst of load slows only the Sets that run during it. So the burst
	// moves a median only when it lasts for more than half of the turns on
	// one text.
	const (
		items = 200
		turns = 10
	)

	short := "kind: Cafe\ns:\n" + strings.Repeat("  - 1\n", items)
	long := short + "pad: " + strings.Repeat("x", 1<<20) + "\n"
	kind := paths.Doc().Child("kind")

	// FailTimes runs one Apply on d, whose text is text, and adds the time
	// of each Set to times. Every Set fails, so d keeps its text, and the
	// next turn can run its Apply on the same d.
	failTimes := func(d *edit.Doc, text string, times []time.Duration) []time.Duration {
		fails := 0

		err := d.Apply(t.Context(), paths.MustParse("$.s[*]"), func(ctx context.Context, n *edit.Node) error {
			start := time.Now()
			err := n.At(kind).Set(ctx, "x")

			times = append(times, time.Since(start))

			if err != nil {
				fails++
			}

			return nil
		})

		require.NoError(t, err)
		assert.Equal(t, items, fails)
		assert.Equal(t, text, d.Text())

		return times
	}

	var shortTimes, longTimes []time.Duration

	shortDoc := newDoc(t, short, niceyaml.WithoutLimits())
	longDoc := newDoc(t, long, niceyaml.WithoutLimits())

	for range turns {
		shortTimes = failTimes(shortDoc, short, shortTimes)
		longTimes = failTimes(longDoc, long, longTimes)
	}

	assert.Less(t, median(longTimes), 3*median(shortTimes))
}

func TestDoc_Apply_Queue_ContextEnded(t *testing.T) {
	t.Parallel()

	// The Set of $.a returns nil. The decode of the text after it fails on
	// $.x, but the Apply finds that problem only after the next call ended
	// the context. The Apply fails with the problem of the Set, which came
	// first.
	before := stringtest.LinesLF("x: !!bool y", "a: 1", "b: 2", "c: 3")
	d := newDoc(t, before)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var calls []string

	err := d.Apply(ctx, paths.MustParse("$.*"), func(ctx context.Context, n *edit.Node) error {
		calls = append(calls, n.Key())

		switch n.Key() {
		case "x":
			return nil

		case "b":
			cancel()

			return nil

		default:
			return n.Set(ctx, 5)
		}
	})
	require.Error(t, err)
	require.NotErrorIs(t, err, context.Canceled)
	assert.Contains(t, niceyaml.FormatError(err), stringtest.JoinLF(
		`test.yaml:1:11: $.x: cannot convert "y" to boolean`,
		"`-- the edit sets $.a",
	))

	assert.Equal(t, []string{"x", "a", "b"}, calls)
	assert.Equal(t, before, d.Text())
}

func TestDoc_Apply_Queue_ContextEndedLater(t *testing.T) {
	t.Parallel()

	// A Set of a key after $.k0 fails the check, and the call of $.x ends
	// the context. The Sets of $.k0 to $.k9 wait, so the Apply finds the
	// problem only after the context ended. The Set of $.k0 runs again and
	// passes, and the Apply then fails with the error of the context. A
	// Doc whose Sets do not wait fails at the Set, before the call of $.x.
	before := keys(10) + "x: !!bool y\n"

	run := func(d *edit.Doc, calls *[]string) error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		return d.Apply(ctx, paths.MustParse("$.*"), func(ctx context.Context, n *edit.Node) error {
			*calls = append(*calls, n.Key())

			if n.Key() == "x" {
				cancel()
			}

			return setKeys(ctx, n)
		})
	}

	var calls []string

	d := newDoc(t, before)
	err := run(d, &calls)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{"k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8", "k9", "x"}, calls)
	assert.Equal(t, before, d.Text())

	_, oracle := newSourceDocWith(t, before, []edit.Option{eachCall})
	calls = nil
	err = run(oracle, &calls)
	require.Error(t, err)
	require.NotErrorIs(t, err, context.Canceled)
	assert.Contains(t, niceyaml.FormatError(err), `$.x: cannot convert "y" to boolean`)
	assert.NotContains(t, calls, "x")
	assert.Equal(t, before, oracle.Text())
}

func TestDoc_Apply_Queue_PanicLater(t *testing.T) {
	t.Parallel()

	// A Set of a key after $.k0 fails the check, and the call of $.x
	// panics. The Sets of $.k0 to $.k9 wait, and the panic keeps them from
	// running. So the Apply fails with the panic. A Doc whose Sets do not
	// wait fails at the Set, before the call of $.x.
	before := keys(10) + "x: !!bool y\n"

	run := func(d *edit.Doc, calls *[]string) error {
		var err error

		require.NotPanics(t, func() {
			err = d.Apply(t.Context(), paths.MustParse("$.*"), func(ctx context.Context, n *edit.Node) error {
				*calls = append(*calls, n.Key())

				if n.Key() == "x" {
					panic("boom")
				}

				return setKeys(ctx, n)
			})
		})

		return err //nolint:wrapcheck // The test reads the error of the Apply.
	}

	var calls []string

	d := newDoc(t, before)
	err := run(d, &calls)
	require.Error(t, err)
	assert.Equal(t, "test.yaml:11:11: $.x: the edit panicked: boom", err.Error())

	var p *niceyaml.PanicError

	require.ErrorAs(t, err, &p)
	assert.Equal(t, "boom", p.Value)
	assert.Equal(t, []string{"k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8", "k9", "x"}, calls)
	assert.Equal(t, before, d.Text())

	_, oracle := newSourceDocWith(t, before, []edit.Option{eachCall})
	calls = nil
	err = run(oracle, &calls)
	require.Error(t, err)
	require.NotErrorAs(t, err, &p)
	assert.Contains(t, niceyaml.FormatError(err), `$.x: cannot convert "y" to boolean`)
	assert.NotContains(t, calls, "x")
	assert.Equal(t, before, oracle.Text())
}

// keys returns a mapping of n keys, each with the value 1 and a comment.
func keys(n int) string {
	var b strings.Builder

	for i := range n {
		fmt.Fprintf(&b, "k%d: 1 # count\n", i)
	}

	return b.String()
}

// setKeys returns a Func that sets each place to 3, except the place of
// the key x.
func setKeys(ctx context.Context, n *edit.Node) error {
	if n.Key() == "x" {
		return nil
	}

	return n.Set(ctx, 3)
}

// tallyMarshaler marshals as 3 and counts each of its marshals.
type tallyMarshaler struct{ marshals *int }

// MarshalYAML adds one to the count of m and returns 3.
func (m tallyMarshaler) MarshalYAML() (any, error) {
	*m.marshals++

	return 3, nil
}

func TestDoc_Apply_Queue_Marshaler(t *testing.T) {
	t.Parallel()

	// Each Set writes a value with a MarshalYAML method, so the Set does
	// not wait. The decode of the text fails on $.x after the Set of a key
	// after $.k0, so that Set fails. Sets that wait run one at a time
	// again after their check fails. So a Set of such a value that waited
	// runs the method again. The method runs as many times on a Doc whose
	// Sets wait as on a Doc whose Sets do not.
	before := keys(10) + "x: !!bool y\n"

	run := func(d *edit.Doc) (int, error) {
		var marshals int

		err := d.Apply(t.Context(), paths.MustParse("$.*"), func(ctx context.Context, n *edit.Node) error {
			if n.Key() == "x" {
				return nil
			}

			return n.Set(ctx, tallyMarshaler{marshals: &marshals})
		})

		return marshals, err //nolint:wrapcheck // The test reads the error of the Apply.
	}

	d := newDoc(t, before)
	marshals, err := run(d)
	require.Error(t, err)
	assert.Contains(t, niceyaml.FormatError(err), `$.x: cannot convert "y" to boolean`)
	assert.Equal(t, before, d.Text())

	_, oracle := newSourceDocWith(t, before, []edit.Option{eachCall})
	want, wantErr := run(oracle)
	assert.Equal(t, errorText(wantErr), errorText(err))
	assert.Positive(t, marshals)
	assert.Equal(t, want, marshals)
}

func TestDoc_Apply_Queue_FirstProblem(t *testing.T) {
	t.Parallel()

	// The decode after the Set of $.k0 fails on $.x, so the check of the
	// 800 Sets that wait fails. The Sets run again one at a time only
	// until the first of them fails, and the Apply fails with its problem.
	// An Apply of the Set of $.k0 alone does the same parses and checks,
	// so the Apply takes a few times as long. A run of each of the 800
	// Sets with a parse and a check of the text takes hundreds of times as
	// long. The test compares the median time of each Apply in several
	// turns. The Apply fails, so the Doc keeps its text, and each turn
	// runs the Apply on the same Doc.
	const turns = 5

	before := "x: !!bool y\n" + keys(800)
	path := paths.MustParse("$.*")
	one := paths.MustParse("$.k0")

	run := func(d *edit.Doc) error {
		return d.Apply(t.Context(), path, setKeys)
	}

	d := newDoc(t, before)

	var err error

	unit, elapsed := turnTimes(turns, func() time.Duration {
		return setTime(t, before, one, true)
	}, func() time.Duration {
		start := time.Now()
		err = run(d)
		elapsed := time.Since(start)

		require.Error(t, err)
		assert.Contains(t, niceyaml.FormatError(err), stringtest.JoinLF(
			`test.yaml:1:11: $.x: cannot convert "y" to boolean`,
			"`-- the edit sets $.k0",
		))
		assert.Equal(t, before, d.Text())

		return elapsed
	})

	assert.Less(t, elapsed, 50*unit)

	requireEachCall(t, d, err, before, nil, run)
}

func TestDoc_Apply_Queue_ReplayDeadline(t *testing.T) {
	t.Parallel()

	// The decode after the Set of a key near the end fails on $.x, so the
	// check of the 800 Sets that wait fails. When the context does not
	// end, the Sets then run again one at a time, each with a parse and a
	// check of the text. That run takes hundreds of times as long as an
	// Apply of the Set of $.k0 alone. The Func cancels the context of the
	// Apply at $.x, the last place. So the run of the Sets one at a time
	// stops after its first Set.
	//
	// The test compares the median time of each Apply in several turns.
	// The Apply fails, so the Doc keeps its text, and each turn runs the
	// Apply on the same Doc.
	const turns = 5

	before := keys(800) + "x: !!bool y\n"
	path := paths.MustParse("$.*")
	one := paths.MustParse("$.k0")
	d := newDoc(t, before)

	unit, elapsed := turnTimes(turns, func() time.Duration {
		return setTime(t, before, one, true)
	}, func() time.Duration {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		start := time.Now()
		err := d.Apply(ctx, path, func(ctx context.Context, n *edit.Node) error {
			if n.Key() == "x" {
				cancel()
			}

			return setKeys(ctx, n)
		})
		elapsed := time.Since(start)

		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, before, d.Text())

		return elapsed
	})

	assert.Less(t, elapsed, 40*unit)
}
