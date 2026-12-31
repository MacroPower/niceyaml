package docparse

import (
	"math"
	"strconv"

	"github.com/goccy/go-yaml/token"
)

// DepthError is the failure of a run that holds a document that nests more
// levels than the limit allows. [ParseLimits] reports it in place of a
// parse of the run, so the parser never reads such a document.
type DepthError struct {
	// Token is the token that opens the first level past the limit.
	Token *token.Token
	// Limit is the number of levels that a document can nest.
	Limit int
}

// Error returns the message of e, such as "document nests more than 100
// levels".
func (e *DepthError) Error() string {
	return "document nests more than " + strconv.Itoa(e.Limit) + " levels"
}

// blockLevel is one block collection that is open at a point of the scan
// in [TooDeep].
type blockLevel struct {
	col int
	seq bool
}

// TooDeep returns the first token of run that opens a level past limit,
// and true. It returns nil and false when the documents of run do not nest
// that deep. A limit of [math.MaxInt] disables the check. [ParseLimits]
// runs the check on each run of documents, and each document counts from
// zero.
//
// A flow collection opens a level at its "[" or "{". A block collection
// opens one at its first entry when that entry starts in a column deeper
// than the block collection that holds it. The entry starts at its "-",
// its "?", its key, or the ":" of an empty key. A sequence that is the
// value of a mapping entry also opens one in the column of its key.
//
// An alias does not open a level. The aliasing package bounds the levels
// that aliases add where a reader expands them.
func TooDeep(run token.Tokens, limit int) (*token.Token, bool) {
	if limit == math.MaxInt {
		return nil, false
	}

	var (
		stack []blockLevel
		flow  int
		prev  = -1
	)

	for i, tk := range run {
		if tk == nil || tk.Type == token.CommentType {
			continue
		}

		var entry *blockLevel

		at := tk

		switch tk.Type {
		case token.DocumentHeaderType, token.DocumentEndType:
			stack, flow = stack[:0], 0

		case token.SequenceStartType, token.MappingStartType:
			flow++

			if len(stack)+flow > limit {
				return tk, true
			}

		case token.SequenceEndType, token.MappingEndType:
			flow = max(0, flow-1)

		case token.SequenceEntryType:
			if flow == 0 && tk.Position != nil {
				entry = &blockLevel{col: tk.Position.Column, seq: true}
			}

		case token.MappingKeyType:
			if flow == 0 && tk.Position != nil {
				entry = &blockLevel{col: tk.Position.Column}
			}

		case token.MappingValueType:
			if flow == 0 && tk.Position != nil {
				at = blockKeyStart(run, prev, tk)
				entry = &blockLevel{col: at.Position.Column}
			}

		default:
			// Other tokens, such as a scalar, an alias, or a tag, do not
			// open a level.
		}

		if entry != nil {
			var deeper bool

			stack, deeper = enterBlock(stack, *entry)
			if deeper && len(stack) > limit {
				return at, true
			}
		}

		prev = i
	}

	return nil, false
}

// enterBlock returns stack after a block entry at level opens. It also
// reports whether the entry opened a level. An entry that joins an open
// collection does not open one. An entry at a column left of a collection
// ends that collection. A key in the column of a sequence that is the
// value of a mapping entry ends that sequence.
func enterBlock(stack []blockLevel, level blockLevel) ([]blockLevel, bool) {
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		if top.col > level.col || top.col == level.col && top.seq && !level.seq {
			stack = stack[:len(stack)-1]

			continue
		}

		break
	}

	if len(stack) > 0 {
		top := stack[len(stack)-1]
		if top.col == level.col && top.seq == level.seq {
			return stack, false
		}
	}

	return append(stack, level), true
}

// blockKeyStart returns the token that starts the key of colon, a block
// mapping value indicator. That token is the first anchor or tag in front
// of the key on its line, or the key itself. For a colon that opens its
// line, as after an explicit key, blockKeyStart returns colon. The
// argument prev is the index in run of the token before colon, or -1.
func blockKeyStart(run token.Tokens, prev int, colon *token.Token) *token.Token {
	if prev < 0 || run[prev].Position == nil || run[prev].Position.Line != colon.Position.Line {
		return colon
	}

	start := run[prev]

	for j := prev - 1; j >= 0; j-- {
		tk := run[j]
		if tk == nil || tk.Position == nil || tk.Position.Line != start.Position.Line {
			break
		}

		if tk.Type != token.AnchorType && tk.Type != token.TagType {
			break
		}

		start = tk
	}

	return start
}
