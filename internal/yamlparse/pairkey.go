package yamlparse

import (
	"errors"

	"github.com/goccy/go-yaml"
)

// pairKeyMessage is the message of the syntax error of a key that follows
// the single pair of a flow sequence without a "," between them. It
// matches the message of go-yaml's parser for another entry that follows
// an entry without a ",". So the message alone does not tell the two
// apart.
const pairKeyMessage = "',' or ']' must be specified"

// ErrFlowPair matches the error of a key that follows the single pair of a
// flow sequence without a "," between them, as in "[a: b\n c: d]". YAML
// holds one key in such a pair. The error of another entry without a ","
// before it, as in "[x\n y: z]", carries the same message but does not
// match ErrFlowPair.
var ErrFlowPair = errors.New("a key follows a single pair of a flow sequence")

// pairKeyError is the error of a key that follows the single pair of a
// flow sequence. It reads as its [*yaml.SyntaxError] and unwraps to it. So
// the message and the place of the error stay those of the syntax error.
// It matches [ErrFlowPair].
type pairKeyError struct {
	err error
}

// newPairKeyError returns the error of the key that starts at tk.
func newPairKeyError(tk *Token) *pairKeyError {
	return &pairKeyError{err: &yaml.SyntaxError{Message: pairKeyMessage, Token: tk.RawToken()}}
}

// Error returns the message of the syntax error of e.
func (e *pairKeyError) Error() string {
	return e.err.Error()
}

// Unwrap returns the syntax error of e.
func (e *pairKeyError) Unwrap() error {
	return e.err
}

// Is reports whether target is [ErrFlowPair].
func (e *pairKeyError) Is(target error) bool {
	return target == ErrFlowPair
}

// DetachErrors returns a copy of e around the error that detach makes of
// its syntax error, as the Detach function of niceyaml calls it.
func (e *pairKeyError) DetachErrors(detach func(error) error) error {
	return &pairKeyError{err: detach(e.err)}
}
