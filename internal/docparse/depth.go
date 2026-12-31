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
// its "?", its key, or the ":" of an empty key. A key starts at the first
// anchor or tag in front of it on its line, at the "*" of an alias, or at
// the "[" or "{" of a flow collection. A sequence that is the value of a
// mapping entry also opens one in the column of its key.
//
// The levels of a flow collection that is a key count from the mapping
// that holds the key. So "[a]: 1" nests two levels.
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
		// The index of the bracket that opened the last flow collection
		// outside any other, or of a closing bracket without a partner.
		open = -1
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
			if flow == 0 {
				open = i

				// The mapping of the key opens before the key does.
				if isFlowKey(run, i) {
					at = keyStart(run, i)
					entry = &blockLevel{col: at.Position.Column}
				}
			}

			flow++

		case token.SequenceEndType, token.MappingEndType:
			if flow == 0 {
				open = i
			}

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
				// An empty key without an anchor or a tag starts at its ":".
				if prev >= 0 && sameLine(run[prev], tk) && !isBlockIndicator(run[prev]) {
					key := prev
					if isFlowEnd(run[prev]) && run[open].Position != nil {
						key = open
					}

					at = keyStart(run, key)
				}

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

		if isFlowStart(tk) && len(stack)+flow > limit {
			return tk, true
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

// keyStart returns the token that starts a block mapping key. The argument
// key is the index in run of the opening bracket of a flow collection key,
// or of the last token of any other key. The start is the first anchor or
// tag in front of the key on its line, the "*" of an alias, or run[key].
func keyStart(run token.Tokens, key int) *token.Token {
	start := key

	// The lexer splits an anchor into its "&" and its name, and an alias
	// into its "*" and its name.
	for {
		switch {
		case start > 0 && sameLine(run[start-1], run[key]) &&
			(run[start-1].Type == token.TagType ||
				run[start-1].Type == token.AnchorType ||
				run[start-1].Type == token.AliasType):
			start--

		case start > 1 && sameLine(run[start-2], run[key]) &&
			run[start-2].Type == token.AnchorType:
			start -= 2

		default:
			return run[start]
		}
	}
}

// isFlowKey reports whether the flow collection that opens at run[open] is
// the key of a block mapping. The ":" of such a key follows the closing
// bracket on its line.
func isFlowKey(run token.Tokens, open int) bool {
	if run[open].Position == nil {
		return false
	}

	var (
		flow int
		end  *token.Token
	)

	for _, tk := range run[open:] {
		if tk == nil || tk.Type == token.CommentType {
			continue
		}

		if end != nil {
			return tk.Type == token.MappingValueType && sameLine(end, tk)
		}

		switch {
		case tk.Type == token.DocumentHeaderType || tk.Type == token.DocumentEndType:
			return false

		case isFlowStart(tk):
			flow++

		case isFlowEnd(tk):
			flow--
			if flow == 0 {
				end = tk
			}
		}
	}

	return false
}

// isBlockIndicator reports whether tk is the "-", "?", or ":" of a block
// entry when tk stands outside every flow collection.
func isBlockIndicator(tk *token.Token) bool {
	return tk.Type == token.SequenceEntryType || tk.Type == token.MappingKeyType ||
		tk.Type == token.MappingValueType
}

// isFlowStart reports whether tk is the "[" or "{" of a flow collection.
func isFlowStart(tk *token.Token) bool {
	return tk.Type == token.SequenceStartType || tk.Type == token.MappingStartType
}

// isFlowEnd reports whether tk is the "]" or "}" of a flow collection.
func isFlowEnd(tk *token.Token) bool {
	return tk.Type == token.SequenceEndType || tk.Type == token.MappingEndType
}

// sameLine reports whether a and b start on one line. It returns false
// when either is nil or has no position.
func sameLine(a, b *token.Token) bool {
	return a != nil && b != nil && a.Position != nil && b.Position != nil &&
		a.Position.Line == b.Position.Line
}
