// Package aliaslimit holds the limit on how much YAML aliases can make a
// reader read. A reader counts the nodes that it reads once, as distinct,
// and the nodes that the aliases repeat, as aliased. [Excessive] reports
// whether the aliased nodes make up too large a share, under the rule that
// gopkg.in/yaml.v3 applies to the aliases in a document that it decodes.
//
// The decode check of the aliasing package applies the limit to what a
// decode of a document reads. The schema validator applies it to a decoded
// value that a caller hands it, whose maps and slices a decode shares
// between aliases. The paths package applies it to the nodes that one
// selector of a path reaches. Each refuses a count past the limit with
// [ErrExcessiveAliasing].
//
// With niceyaml.WithAliasLimit, the source of a document turns the limit
// off for each decode of the document. Those decodes include the decode
// that the schema validator runs. The source also turns the limit off for
// the selectors of a path that reads the document. A resolver from
// paths.NewResolver turns it off for the selectors of a path with
// paths.WithAliasLimit. The limit stays on for a value that a caller hands
// the validator.
package aliaslimit

import (
	"errors"
	"math"
)

// ErrExcessiveAliasing indicates a document or a value whose aliases make
// up too large a share of what a reader of it reads. The niceyaml, paths,
// and schema packages export the same error value.
var ErrExcessiveAliasing = errors.New("excessive aliasing")

// The limits on shared values follow the rule that gopkg.in/yaml.v3
// applies to the aliases in a document that it decodes.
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

	// CountCap is where a node count stops growing, far past every other
	// limit of this package, so a chain of nested aliases cannot overflow
	// it.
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

// Allows reports whether the limit allows aliased nodes beside any count
// of distinct nodes, so that [Excessive] reports false for them. A reader
// that knows a bound on the aliased nodes can thus leave the distinct
// nodes uncounted when the limit allows that bound.
func Allows(aliased int) bool {
	return aliased <= minAliased
}

// AddCapped returns a+b, or [CountCap] when the sum is more than CountCap.
// Both a and b fall between zero and CountCap, inclusive.
func AddCapped(a, b int) int {
	if a > CountCap-b {
		return CountCap
	}

	return a + b
}

// allowedAliasRatio returns the share of the expanded nodes that aliases
// can make up in a value of expanded nodes.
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
