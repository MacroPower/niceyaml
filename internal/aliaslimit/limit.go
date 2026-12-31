// Package aliaslimit holds the limit on how much YAML aliases can make a
// reader read. A reader counts the first read of each node as distinct, and
// each node that an alias repeats as aliased. [Excessive] reports whether
// the aliased nodes make up too large a share of all the nodes. It follows
// the rule that gopkg.in/yaml.v3 applies to the aliases in a document that
// it decodes.
//
// These readers apply the limit, and each refuses a count past it with
// [ErrExcessiveAliasing]:
//
//   - The decode check of the aliasing package applies it to what a decode
//     of a document reads. The decode that the schema validator runs makes
//     that check too, and so does the encoder for the text that it writes.
//   - A merge of layers applies it to the text of each layer with every
//     alias written out. That text can pass the limit for a layer that a
//     decode accepts.
//   - The schema validator applies it to a value that a caller hands it,
//     such as a decoded value. A decode shares the maps and slices of its
//     result between aliases.
//   - The paths package applies it to the nodes that one selector of a path
//     reaches.
//
// With niceyaml.WithAliasLimit, the source of a document turns the limit
// off for each decode of the document and for the selectors of a path that
// reads it. The option also turns the limit off for a merge that reads the
// document as a layer. A resolver from paths.NewResolver turns the limit
// off for its selectors with paths.WithAliasLimit. An encoder turns it off
// for the text that it writes with encoder.WithAliasLimit. No option turns
// the limit off for a value that a caller hands the validator.
package aliaslimit

import (
	"errors"
	"math"
)

// ErrExcessiveAliasing indicates a document or a value whose aliases make
// up too large a share of what a reader of it reads. The niceyaml, paths,
// and schema packages export the same error value.
var ErrExcessiveAliasing = errors.New("excessive aliasing")

// The bounds that [Excessive] applies are those of the rule that
// gopkg.in/yaml.v3 applies to the aliases in a document that it decodes.
const (
	// The aliases of a value count as excessive only when the value passes
	// both of these node counts, for aliased nodes and for all nodes.
	minAliased  = 100
	minExpanded = 1000

	// In a value of at most the lower count of nodes, aliases can make up
	// the larger share of the nodes. In a value of the higher count or
	// more, they can make up only the smaller share. The share falls in a
	// straight line between the two counts.
	maxAliasRatio       = 0.99
	minAliasRatio       = 0.10
	aliasRatioRangeLow  = 400_000
	aliasRatioRangeHigh = 4_000_000

	// CountCap is the count at which [AddCapped] stops, so the count of a
	// chain of nested aliases cannot overflow an int. It is far larger than
	// every other node count in this package.
	CountCap = math.MaxInt32
)

// Excessive reports whether aliased nodes make up too large a share of a
// value that holds distinct nodes and repeats aliased more through its
// aliases.
func Excessive(distinct, aliased int) bool {
	expanded := AddCapped(distinct, aliased)

	return aliased > minAliased && expanded > minExpanded &&
		float64(aliased)/float64(expanded) > allowedAliasRatio(expanded)
}

// Allows reports whether aliased is so low that [Excessive] reports false
// for it beside any count of distinct nodes. A reader that knows an upper
// bound on its aliased nodes can thus leave the distinct nodes uncounted
// when Allows reports true for that bound. When Allows reports false, the
// limit can still allow the nodes, and Excessive decides from both counts.
func Allows(aliased int) bool {
	return aliased <= minAliased
}

// AddCapped returns a+b, or [CountCap] when the sum is more than CountCap.
// Both a and b must be between zero and CountCap, inclusive.
func AddCapped(a, b int) int {
	if a > CountCap-b {
		return CountCap
	}

	return a + b
}

// allowedAliasRatio returns the largest share of the nodes that aliases can
// make up in a value. The expanded argument counts all the nodes of the
// value, distinct and aliased.
func allowedAliasRatio(expanded int) float64 {
	switch {
	case expanded <= aliasRatioRangeLow:
		return maxAliasRatio
	case expanded >= aliasRatioRangeHigh:
		return minAliasRatio
	default:
		progress := float64(expanded-aliasRatioRangeLow) / float64(aliasRatioRangeHigh-aliasRatioRangeLow)

		return maxAliasRatio - (maxAliasRatio-minAliasRatio)*progress
	}
}
