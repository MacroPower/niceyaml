package edit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/paths"
)

// opDoc returns a Doc of the one document of text.
func opDoc(t *testing.T, text string) *edit.Doc {
	t.Helper()

	doc, err := niceyaml.NewSourceFromString(text).Document()
	require.NoError(t, err)

	d, err := edit.New(doc)
	require.NoError(t, err)

	return d
}

// opStrings returns each Op of the last Apply of d as "kind from to", with
// its reason after it when it has one.
func opStrings(d *edit.Doc) []string {
	var got []string

	for _, op := range d.LastApply().Ops {
		s := op.Kind.String() + " " + op.From.String() + " " + op.To.String()
		if op.Reason != "" {
			s += " because " + op.Reason
		}

		got = append(got, s)
	}

	return got
}

// placeStrings returns each place of the last Apply of d as "before
// after", with "skipped" and "gone" after it when they hold.
func placeStrings(d *edit.Doc) []string {
	var got []string

	for _, pl := range d.LastApply().Places {
		s := pl.Before.String() + " " + pl.After.String()
		if pl.Skipped {
			s += " skipped"
		}

		if pl.Gone {
			s += " gone"
		}

		got = append(got, s)
	}

	return got
}

func TestOpKind_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want string
		kind edit.OpKind
	}{
		"set":     {kind: edit.OpSet, want: "set"},
		"add":     {kind: edit.OpAdd, want: "add"},
		"rename":  {kind: edit.OpRename, want: "rename"},
		"move":    {kind: edit.OpMove, want: "move"},
		"remove":  {kind: edit.OpRemove, want: "remove"},
		"comment": {kind: edit.OpComment, want: "comment"},
		"zero":    {kind: edit.OpKind(0), want: "OpKind(0)"},
		"unknown": {kind: edit.OpKind(9), want: "OpKind(9)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.kind.String())
		})
	}
}

func TestDoc_LastApply_Ops(t *testing.T) {
	t.Parallel()

	const text = "a: 1\nb: two\nlist:\n  - x\nm:\n  k: v\n"

	tcs := map[string]struct {
		fn   edit.Func
		path string
		want []string
	}{
		"set of a value": {
			path: "$.a",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, 2)
			},
			want: []string{"set $.a $.a"},
		},
		"set with an option": {
			path: "$.a",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, []int{1}, edit.Flow(), edit.WithReason("a list"))
			},
			want: []string{"set $.a $.a because a list"},
		},
		"set of the same value": {
			path: "$.a",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, 1)
			},
		},
		"set of the same value with an option": {
			path: "$.b",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, "two", edit.WithReason("the same"))
			},
		},
		"set that creates": {
			path: "$.m",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.At(paths.Current().Child("new")).Set(ctx, 1, edit.WithReason("new in v2"))
			},
			want: []string{"add $.m.new $.m.new because new in v2"},
		},
		"update": {
			path: "$.m",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Update(ctx, map[string]string{"k": "w"}, edit.WithReason("a new value"))
			},
			want: []string{"set $.m $.m because a new value"},
		},
		"insert": {
			path: "$.list[0]",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Insert(ctx, "first", edit.WithReason("goes first"))
			},
			want: []string{"add $.list[0] $.list[0] because goes first"},
		},
		"append": {
			path: "$.list",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Append(ctx, "last", edit.WithReason("goes last"))
			},
			want: []string{"add $.list[1] $.list[1] because goes last"},
		},
		"rename": {
			path: "$.a",
			fn: func(_ context.Context, n *edit.Node) error {
				return n.SetKey("alpha", edit.WithReason("a longer name"))
			},
			want: []string{"rename $.a $.alpha because a longer name"},
		},
		"rename to the same key": {
			path: "$.a",
			fn: func(_ context.Context, n *edit.Node) error {
				return n.SetKey("a")
			},
		},
		"move": {
			path: "$.b",
			fn: func(_ context.Context, n *edit.Node) error {
				return n.Move(paths.MustParse("$.m.b"), edit.WithReason("belongs to m"))
			},
			want: []string{"move $.b $.m.b because belongs to m"},
		},
		"remove": {
			path: "$.b",
			fn: func(_ context.Context, n *edit.Node) error {
				return n.Remove(edit.WithReason("unused"))
			},
			want: []string{"remove $.b $.b because unused"},
		},
		"comments": {
			path: "$.b",
			fn: func(_ context.Context, n *edit.Node) error {
				err := n.SetHeadComment("above")
				if err != nil {
					return err
				}

				return n.SetLineComment("beside")
			},
			want: []string{"comment $.b $.b", "comment $.b $.b"},
		},
		"the last reason wins": {
			path: "$.b",
			fn: func(_ context.Context, n *edit.Node) error {
				return n.Remove(edit.WithReason("first"), edit.WithReason("last"))
			},
			want: []string{"remove $.b $.b because last"},
		},
		"calls in order": {
			path: "$.a",
			fn: func(ctx context.Context, n *edit.Node) error {
				err := n.SetKey("alpha")
				if err != nil {
					return err
				}

				err = n.Set(ctx, 2)
				if err != nil {
					return err
				}

				return n.Move(paths.MustParse("$.m.alpha"))
			},
			// Each Op names the value in the text before the Apply and
			// in the text after it.
			want: []string{"rename $.a $.m.alpha", "set $.a $.m.alpha", "move $.a $.m.alpha"},
		},
		"a call that fails": {
			path: "$.a",
			fn: func(ctx context.Context, n *edit.Node) error {
				// The rename to a key that the mapping holds fails, and
				// the Func continues without it.
				_ = n.SetKey("b") //nolint:errcheck // The test reads the Ops of the call.

				return n.Set(ctx, 2)
			},
			want: []string{"set $.a $.a"},
		},
		"a path without a value": {
			path: "$.none",
			fn: func(ctx context.Context, n *edit.Node) error {
				return n.Set(ctx, 2)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := opDoc(t, text)
			require.NoError(t, d.Apply(t.Context(), paths.MustParse(tc.path), tc.fn))
			assert.Equal(t, tc.want, opStrings(d))
		})
	}
}

func TestDoc_LastApply(t *testing.T) {
	t.Parallel()

	errStop := errors.New("stop")
	d := opDoc(t, "a: 1\nb: 2\nc: 3\n")
	all := paths.MustParse("$.*")

	// A Doc without an Apply holds the zero record.
	assert.Equal(t, edit.Applied{}, d.LastApply())

	// The record of an Apply holds its label and its path. The Func reads
	// the record of its own Apply without its Ops.
	err := d.Apply(t.Context(), all, func(ctx context.Context, n *edit.Node) error {
		during := d.LastApply()
		assert.Equal(t, "v2", during.Label)
		assert.Empty(t, during.Ops)

		return n.Set(ctx, 20)
	}, edit.WithLabel("v2"))
	require.NoError(t, err)

	last := d.LastApply()
	require.NoError(t, last.Err)
	assert.Equal(t, "v2", last.Label)
	assert.Equal(t, "$.*", last.Path.String())
	assert.Equal(t, []string{"set $.a $.a", "set $.b $.b", "set $.c $.c"}, opStrings(d))
	assert.Equal(t, []string{"$.a $.a", "$.b $.b", "$.c $.c"}, placeStrings(d))

	places := make([]int, 0, 3)
	for _, op := range last.Ops {
		places = append(places, op.Place)
	}

	assert.Equal(t, []int{0, 1, 2}, places)

	// The slices of the record belong to the caller.
	last.Ops[0].Reason = "changed"
	last.Places[0].Skipped = true

	assert.Empty(t, d.LastApply().Ops[0].Reason)
	assert.False(t, d.LastApply().Places[0].Skipped)

	// The record of an Apply that fails holds its error, and it does not
	// hold an Op or a place.
	err = d.Apply(t.Context(), paths.MustParse("$.a"), func(ctx context.Context, n *edit.Node) error {
		require.NoError(t, n.Set(ctx, 30))

		return errStop
	})
	require.ErrorIs(t, err, errStop)

	last = d.LastApply()
	require.ErrorIs(t, last.Err, errStop)
	assert.Equal(t, "$.a", last.Path.String())
	assert.Empty(t, last.Label)
	assert.Empty(t, last.Ops)
	assert.Empty(t, last.Places)
	assert.Empty(t, last.Removals)

	// The record of an Apply whose path the Doc refuses holds its error
	// too.
	err = d.Apply(t.Context(), paths.MustParse("$.a~"), func(context.Context, *edit.Node) error {
		return nil
	})
	require.ErrorIs(t, err, edit.ErrUsage)
	require.ErrorIs(t, d.LastApply().Err, edit.ErrUsage)
	assert.Equal(t, "$.a~", d.LastApply().Path.String())

	// The record of an Apply whose path does not select a place does not
	// hold a place.
	require.NoError(t, d.Apply(t.Context(), paths.MustParse("$.none"), func(context.Context, *edit.Node) error {
		return errStop
	}))
	assert.Empty(t, d.LastApply().Places)
}

func TestDoc_LastApply_Places(t *testing.T) {
	t.Parallel()

	const text = "items:\n  - name: a\n    x: 1\n  - name: b\n    x: 2\n  - name: c\n    x: 3\n"

	// The Func removes the item a, and it sets x of each other item.
	fix := func(ctx context.Context, n *edit.Node) error {
		name, _ := n.At(paths.Current().Child("name")).Scalar()
		if name == "a" {
			return n.Remove()
		}

		return n.At(paths.Current().Child("x")).Set(ctx, 99)
	}

	tcs := map[string]struct {
		skip   []int
		places []string
		ops    []string
	}{
		"a removal moves the places after it": {
			// The record names each place and each value in the text
			// before the Apply and in the text after it.
			places: []string{
				"$.items[0] $.items[0] gone",
				"$.items[1] $.items[0]",
				"$.items[2] $.items[1]",
			},
			ops: []string{
				"remove $.items[0] $.items[0]",
				"set $.items[1].x $.items[0].x",
				"set $.items[2].x $.items[1].x",
			},
		},
		"a place that the Apply passes over keeps its path": {
			skip: []int{0, 2},
			places: []string{
				"$.items[0] $.items[0] skipped",
				"$.items[1] $.items[1]",
				"$.items[2] $.items[2] skipped",
			},
			ops: []string{"set $.items[1].x $.items[1].x"},
		},
		"a place that the Apply passes over moves with a removal": {
			skip: []int{1},
			places: []string{
				"$.items[0] $.items[0] gone",
				"$.items[1] $.items[0] skipped",
				"$.items[2] $.items[1]",
			},
			ops: []string{
				"remove $.items[0] $.items[0]",
				"set $.items[2].x $.items[1].x",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := opDoc(t, text)
			err := d.Apply(t.Context(), paths.MustParse("$.items[*]"), fix, edit.WithoutPlaces(tc.skip...))
			require.NoError(t, err)

			assert.Equal(t, tc.places, placeStrings(d))
			assert.Equal(t, tc.ops, opStrings(d))
		})
	}
}

func TestDoc_LastApply_Queue(t *testing.T) {
	t.Parallel()

	// Sets of scalars wait for one check of the text. An Op of each names
	// the place of its own call, also when the Sets run again one at a
	// time.
	d := opDoc(t, "a: 1\nb: 2\nc: 3\n")

	err := d.Apply(t.Context(), paths.MustParse("$.*"), func(ctx context.Context, n *edit.Node) error {
		return n.Set(ctx, n.Key()+n.Key())
	})
	require.NoError(t, err)

	places := make([]int, 0, 3)
	for _, op := range d.LastApply().Ops {
		places = append(places, op.Place)
	}

	assert.Equal(t, []int{0, 1, 2}, places)
	assert.Equal(t, []string{"set $.a $.a", "set $.b $.b", "set $.c $.c"}, opStrings(d))
}

func TestNode_SetEditTitle(t *testing.T) {
	t.Parallel()

	// The Func removes the items that the menu drops, and it names its
	// edit from the items that it reads.
	tidy := func(ctx context.Context, n *edit.Node) error {
		name, _ := n.Scalar()
		n.SetEditTitle("Tidy the menu up to " + name)
		n.SetEditReason("v2 keeps a short menu")

		switch name {
		case "old":
			return n.Remove()
		case "odd":
			return n.Remove(edit.WithReason("nobody orders it"))
		default:
			return n.Set(ctx, name+"!")
		}
	}

	menu := paths.MustParse("$.menu[*]")

	t.Run("gives the record of the Apply its title and its reason", func(t *testing.T) {
		t.Parallel()

		d := opDoc(t, "menu:\n  - bulle\n  - old\n  - odd\n")

		require.NoError(t, d.Apply(t.Context(), menu, tidy, edit.WithLabel("v2")))

		// The last call of the Func names the edit.
		last := d.LastApply()
		assert.Equal(t, "menu:\n  - bulle!\n", d.Text())
		assert.Equal(t, "Tidy the menu up to odd", last.Title)
		assert.Equal(t, "v2 keeps a short menu", last.Reason)

		// An Op holds the reason of its own call alone.
		assert.Equal(t, []string{
			"set $.menu[0] $.menu[0]",
			"remove $.menu[1] $.menu[1]",
			"remove $.menu[2] $.menu[1] because nobody orders it",
		}, opStrings(d))

		// A removal takes the reason of its call, or else that of its
		// Apply. The record holds the removals of its Apply.
		rms := d.Removals()
		require.Len(t, rms, 2)
		assert.Equal(t, "v2 keeps a short menu", rms[0].Reason)
		assert.Equal(t, "nobody orders it", rms[1].Reason)
		assert.Equal(t, rms, last.Removals)
	})

	t.Run("a call sets the reason after an earlier call edits", func(t *testing.T) {
		t.Parallel()

		// A removal takes the reason of its Apply when the Apply ends.
		d := opDoc(t, "a: 1\nb: 2\n")
		err := d.Apply(t.Context(), paths.MustParse("$.*"), func(_ context.Context, n *edit.Node) error {
			err := n.Remove()

			if n.Key() == "b" {
				n.SetEditReason("a late reason")
			}

			return err
		})
		require.NoError(t, err)

		rms := d.LastApply().Removals
		require.Len(t, rms, 2)
		assert.Equal(t, "a late reason", rms[0].Reason)
		assert.Equal(t, "a late reason", rms[1].Reason)
	})

	t.Run("a removal of a Set takes the reason of the Set", func(t *testing.T) {
		t.Parallel()

		drop := func(ctx context.Context, n *edit.Node) error {
			n.SetEditReason("the reason of the edit")

			err := n.At(paths.Current().Child("a")).Set(ctx, map[string]int{"x": 1}, edit.WithReason("y goes"))
			if err != nil {
				return err
			}

			return n.At(paths.Current().Child("b")).Set(ctx, map[string]int{"x": 1})
		}

		d := opDoc(t, "m:\n  a:\n    x: 1\n    y: 2\n  b:\n    x: 1\n    y: 2\n")
		require.NoError(t, d.Apply(t.Context(), paths.MustParse("$.m"), drop))

		rms := d.Removals()
		require.Len(t, rms, 2)
		assert.Equal(t, "y goes", rms[0].Reason)
		assert.Equal(t, "the reason of the edit", rms[1].Reason)
	})

	t.Run("an Apply starts without a title or a reason", func(t *testing.T) {
		t.Parallel()

		d := opDoc(t, "menu:\n  - bulle\n")
		require.NoError(t, d.Apply(t.Context(), menu, tidy))
		require.NoError(t, d.Apply(t.Context(), menu, func(ctx context.Context, n *edit.Node) error {
			return n.Set(ctx, "semla")
		}))

		assert.Empty(t, d.LastApply().Title)
		assert.Empty(t, d.LastApply().Reason)
		assert.Equal(t, []string{"set $.menu[0] $.menu[0]"}, opStrings(d))
	})

	t.Run("an Apply that fails keeps its title", func(t *testing.T) {
		t.Parallel()

		errStop := errors.New("stop")
		d := opDoc(t, "menu:\n  - bulle\n")

		err := d.Apply(t.Context(), menu, func(ctx context.Context, n *edit.Node) error {
			require.NoError(t, tidy(ctx, n))

			return errStop
		})
		require.ErrorIs(t, err, errStop)
		assert.Equal(t, "Tidy the menu up to bulle", d.LastApply().Title)
		assert.Equal(t, "v2 keeps a short menu", d.LastApply().Reason)
		assert.Empty(t, d.LastApply().Ops)
	})

	t.Run("a node outside its Apply does nothing", func(t *testing.T) {
		t.Parallel()

		var kept *edit.Node

		d := opDoc(t, "menu:\n  - bulle\n")
		require.NoError(t, d.Apply(t.Context(), menu, func(_ context.Context, n *edit.Node) error {
			kept = n

			return nil
		}))

		kept.SetEditTitle("late")
		kept.SetEditReason("late")
		assert.Empty(t, d.LastApply().Title)
		assert.Empty(t, d.LastApply().Reason)
	})
}

func TestWithoutPlaces(t *testing.T) {
	t.Parallel()

	const text = "menu:\n  - a\n  - b\n  - c\n  - d\n"

	upper := func(ctx context.Context, n *edit.Node) error {
		name, _ := n.Scalar()

		return n.Set(ctx, name+name)
	}

	tcs := map[string]struct {
		fn     edit.Func
		want   string
		skip   []int
		places []int
	}{
		"no place": {
			fn:     upper,
			want:   "menu:\n  - aa\n  - bb\n  - cc\n  - dd\n",
			places: []int{0, 1, 2, 3},
		},
		"some places": {
			fn:     upper,
			skip:   []int{1, 3},
			want:   "menu:\n  - aa\n  - b\n  - cc\n  - d\n",
			places: []int{0, 2},
		},
		"every place": {
			fn:   upper,
			skip: []int{0, 1, 2, 3},
			want: text,
		},
		"an index that does not name a place": {
			fn:     upper,
			skip:   []int{-1, 4, 2},
			want:   "menu:\n  - aa\n  - bb\n  - c\n  - dd\n",
			places: []int{0, 1, 3},
		},
		"an index keeps its place past a removal": {
			fn: func(_ context.Context, n *edit.Node) error {
				return n.Remove()
			},
			skip:   []int{2},
			want:   "menu:\n  - c\n",
			places: []int{0, 1, 3},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := opDoc(t, text)
			err := d.Apply(t.Context(), paths.MustParse("$.menu[*]"), tc.fn, edit.WithoutPlaces(tc.skip...))
			require.NoError(t, err)
			assert.Equal(t, tc.want, d.Text())

			var places []int

			for _, op := range d.LastApply().Ops {
				places = append(places, op.Place)
			}

			assert.Equal(t, tc.places, places)
		})
	}
}
