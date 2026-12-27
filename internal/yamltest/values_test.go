package yamltest_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

func TestSameValue(t *testing.T) {
	t.Parallel()

	type node struct {
		Next *node
		Any  any
		Map  map[string]node
		List []float64
	}

	nested := func(leaf any) node {
		return node{
			Next: &node{Any: []any{leaf}},
			Map:  map[string]node{"a": {Any: map[string]any{"b": leaf}}},
			List: []float64{1, math.NaN()},
		}
	}

	tcs := map[string]struct {
		x, y any
		want bool
	}{
		"nil":                       {want: true},
		"nil and a value":           {y: 1},
		"equal scalars":             {x: "a", y: "a", want: true},
		"unequal scalars":           {x: "a", y: "b"},
		"integers of two types":     {x: 1, y: uint64(1)},
		"NaN":                       {x: math.NaN(), y: math.NaN(), want: true},
		"NaN and a number":          {x: math.NaN(), y: 1.0},
		"equal nested values":       {x: nested(math.NaN()), y: nested(math.NaN()), want: true},
		"unequal nested values":     {x: nested(1), y: nested(2)},
		"nil and set pointers":      {x: node{}, y: node{Next: &node{}}},
		"nil and empty slices":      {x: []any(nil), y: []any{}},
		"slices of two lengths":     {x: []any{1}, y: []any{1, 1}},
		"nil and empty maps":        {x: map[string]any(nil), y: map[string]any{}},
		"maps with different keys":  {x: map[string]any{"a": nil}, y: map[string]any{"b": nil}},
		"maps with different value": {x: map[string]any{"a": 1}, y: map[string]any{"a": 2}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamltest.SameValue(tc.x, tc.y))
			assert.Equal(t, tc.want, yamltest.SameValue(tc.y, tc.x))
		})
	}
}

func TestHoldsBytesOrTime(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input any
		want  bool
	}{
		"nil":                {},
		"string":             {input: "a"},
		"bytes":              {input: []byte("a"), want: true},
		"time":               {input: time.Time{}, want: true},
		"plain collections":  {input: map[string]any{"a": []any{1, map[string]any{"b": nil}}}},
		"bytes in a mapping": {input: []any{1, map[string]any{"b": []byte{}}}, want: true},
		"time in a sequence": {input: map[string]any{"a": []any{1, time.Time{}}}, want: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamltest.HoldsBytesOrTime(tc.input))
		})
	}
}
