package aliasing

import (
	"sync"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/paths"
)

// StateOf returns the [*State] of the document of n, or nil for a nil
// Node. It panics unless n is a *niceyaml.Node or the [Node] that niceyaml
// passes to the checks for one. The niceyaml package sets StateOf when it
// loads, because this package cannot import niceyaml.
var StateOf func(n any) *State

// State is what one YAML document keeps for the checks of this package. It
// holds the [Budget] of the text that the aliases of the document write
// out, and whether the alias limit applies to the document. It also holds
// the [Facts] of its anchors and aliases, the [ReferenceWeights] of its
// reference documents, and the result of each count. Every Node of the
// document shares it, so a check of each item of a list counts the
// document once.
//
// Create instances with [NewState].
type State struct {
	facts     func() *Facts
	refs      func() *ReferenceWeights
	aliasErr  error
	textErr   error
	budget    Budget
	aliasOnce sync.Once
	textOnce  sync.Once
	limit     bool
}

// NewState creates a new [*State] for a document. The alias limit applies
// to the document when limit is set, and the text that its aliases write
// out must fit budget. The first call of [State.Facts] calls doc for the
// body of the document and the resolver that its aliases resolve through.
// [State.References] calls refs for the weights of the reference documents
// that the aliases of the document read. A nil refs stands for a document
// without reference documents.
func NewState(
	limit bool, budget Budget, doc func() (ast.Node, *paths.Resolver), refs func() *ReferenceWeights,
) *State {
	return &State{
		facts:  sync.OnceValue(func() *Facts { return NewFacts(doc()) }),
		refs:   refs,
		budget: budget,
		limit:  limit,
	}
}

// AliasLimit reports whether the alias limit applies to the document.
func (s *State) AliasLimit() bool {
	return s.limit
}

// Budget returns the [Budget] of the text that the aliases of the document
// write out.
func (s *State) Budget() Budget {
	return s.budget
}

// Facts returns the [*Facts] of the document, and finds them on the first
// call. Every caller gets the same Facts, so callers must not change them.
func (s *State) Facts() *Facts {
	return s.facts()
}

// References returns the [*ReferenceWeights] of the reference documents
// that the aliases of the document read, or nil for a document without
// reference documents.
func (s *State) References() *ReferenceWeights {
	if s.refs == nil {
		return nil
	}

	return s.refs()
}

// ExcessiveAliasing returns the error of count, which checks what a decode
// of the document reads. The first call runs count, and every later call
// returns its error.
func (s *State) ExcessiveAliasing(count func() error) error {
	s.aliasOnce.Do(func() {
		s.aliasErr = count()
	})

	return s.aliasErr
}

// ExcessiveTextAliasing returns the error of count, which checks the text
// that the decoder writes out for the document. The first call runs count,
// and every later call returns its error. The State keeps that error apart
// from the error of [State.ExcessiveAliasing].
func (s *State) ExcessiveTextAliasing(count func() error) error {
	s.textOnce.Do(func() {
		s.textErr = count()
	})

	return s.textErr
}
