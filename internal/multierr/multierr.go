// Package multierr reads and rebuilds errors that hold other errors.
//
// An error that holds several is one of these:
//
//   - A join that [errors.Join] builds.
//   - A wrapper that [fmt.Errorf] builds with several %w verbs.
//   - An error of another type whose Unwrap method returns several errors.
//
// The package also rebuilds errors that wrap one error, such as the
// wrappers that [fmt.Errorf] builds with one %w verb.
//
// [Rejoin], [Rewrap], [Rebranch], and [Replace] put new errors in place of
// the errors that an old error unwraps to. They return a stand-in that
// unwraps to the new errors and still matches the old error for
// [errors.Is] and [errors.As]. For a join that [errors.Join] builds,
// [Rejoin] returns another such join instead, which does not match the old
// one.
//
// A caller that must drop the old error rebuilds a wrapper of [fmt.Errorf]
// with [Wrap] or [WrapErrors]. The rebuilt wrapper does not match the old
// one. The fmt package does not export the types of its wrappers, so a
// caller cannot name them as a target of [errors.As] anyway.
//
// [Map] rebuilds an error that [IsBuilt] reports. The copy holds what a
// function returns for each error that the original holds.
package multierr

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

var (
	// The type of the errors that [errors.Join] builds.
	joinType = reflect.TypeOf(errors.Join(errors.New("")))

	// The type of the errors that [fmt.Errorf] builds with several %w verbs.
	wrapErrorsType = reflect.TypeOf(fmt.Errorf("%w%w", errors.New(""), errors.New("")))

	// The type of the errors that [fmt.Errorf] builds with one %w verb.
	wrapType = reflect.TypeOf(fmt.Errorf("%w", errors.New("")))
)

// Join returns nil for an empty errs, the error itself for one error, and
// the [errors.Join] of errs for more.
func Join(errs []error) error {
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	default:
		return errors.Join(errs...)
	}
}

// IsJoin reports whether err is an error that [errors.Join] builds.
func IsJoin(err error) bool {
	return reflect.TypeOf(err) == joinType
}

// IsWrapErrors reports whether err is a wrapper that [fmt.Errorf] builds
// with several %w verbs, a stand-in that [Rewrap] returns, or a wrapper
// that [WrapErrors] returns.
func IsWrapErrors(err error) bool {
	if _, ok := err.(*wrapError); ok { //nolint:errorlint // The error itself, not a chain search.
		return true
	}

	return reflect.TypeOf(err) == wrapErrorsType
}

// IsWrap reports whether err is a wrapper that [fmt.Errorf] builds with
// one %w verb, or a wrapper that [Wrap] returns. A stand-in that [Replace]
// returns does not count, because the error that it stands in for can be
// of any type.
func IsWrap(err error) bool {
	if p, ok := err.(*placedError); ok { //nolint:errorlint // The error itself, not a chain search.
		return p.like == nil
	}

	return reflect.TypeOf(err) == wrapType
}

// JoinMessage reports whether msg is the messages of branches one per
// line. [errors.Join] writes the message of a join that way. A nil branch
// does not add a line.
//
// JoinMessage compares msg with one branch at a time and stops at the
// first mismatch. So a caller that checks every level of a chain of
// wrappers does not copy a message.
func JoinMessage(msg string, branches []error) bool {
	first := true

	for _, branch := range branches {
		if branch == nil {
			continue
		}

		var ok bool

		if !first {
			if msg, ok = strings.CutPrefix(msg, "\n"); !ok {
				return false
			}
		}

		first = false

		if msg, ok = strings.CutPrefix(msg, branch.Error()); !ok {
			return false
		}
	}

	return msg == ""
}

// HoldsFirst reports whether msg holds the message of the first of
// branches that is not a nil interface.
func HoldsFirst(msg string, branches []error) bool {
	first := First(branches)

	return first != nil && strings.Contains(msg, first.Error())
}

// First returns the first of branches that is not a nil interface, or nil
// when every branch is one.
func First(branches []error) error {
	for _, branch := range branches {
		if branch != nil {
			return branch
		}
	}

	return nil
}

// Rejoin returns a join of branches in place of joined, an error that
// holds several. For a join that [errors.Join] builds, it returns another
// such join, which does not match joined.
//
// For an error of any other type, Rejoin returns a stand-in that unwraps
// to branches. The message of the stand-in is the messages of branches one
// per line. The stand-in matches joined for [errors.Is] and [errors.As],
// as joined matches itself, but it does not unwrap to joined.
func Rejoin(joined error, branches []error) error {
	if IsJoin(joined) {
		return errors.Join(branches...)
	}

	return &joinError{like: joined, branches: branches}
}

// Rewrap returns a stand-in for wrapper, a wrapper that [fmt.Errorf]
// builds with several %w verbs. The stand-in unwraps to branches in place
// of what wrapper unwraps to, and its message is msg. [IsWrapErrors]
// reports it as such a wrapper, so a caller reads it as it reads wrapper.
// It matches wrapper for [errors.Is] and [errors.As], as wrapper matches
// itself, and it matches what each of branches matches.
func Rewrap(wrapper error, branches []error, msg string) error {
	return &wrapError{like: wrapper, branches: branches, msg: msg}
}

// Rebranch returns a stand-in for multi, an error whose Unwrap method
// returns several errors. The type of multi must be neither that of the
// joins of [errors.Join] nor that of the wrappers of [fmt.Errorf]. Neither
// [IsJoin] nor [IsWrapErrors] reports the stand-in, so a caller reads it
// as it reads multi.
//
// The stand-in unwraps to branches in place of what multi unwraps to, and
// its message is msg. It matches multi for [errors.Is] and [errors.As], as
// multi matches itself, and it matches what each of branches matches.
func Rebranch(multi error, branches []error, msg string) error {
	return &branchError{like: multi, branches: branches, msg: msg}
}

// Rebranched returns the error that err stands in for when err is a
// stand-in that [Rebranch] returns. It returns nil for any other err.
func Rebranched(err error) error {
	if b, ok := err.(*branchError); ok { //nolint:errorlint // The error itself, not a chain search.
		return b.like
	}

	return nil
}

// Replaced returns the error that err stands in for when err is a stand-in
// that [Replace] returns. It returns nil for any other err.
func Replaced(err error) error {
	if p, ok := err.(*placedError); ok { //nolint:errorlint // The error itself, not a chain search.
		return p.like
	}

	return nil
}

// Replace returns a stand-in for wrapper, an error that wraps others. The
// stand-in unwraps to err in place of what wrapper wraps, and its message
// is msg. It matches wrapper for [errors.Is] and [errors.As], as wrapper
// matches itself. It also matches what err matches and what each error of
// beside matches, although it does not unwrap to the errors of beside.
func Replace(wrapper, err error, msg string, beside []error) error {
	return &placedError{like: wrapper, err: err, msg: msg, beside: beside}
}

// Wrap returns an error whose message is msg and which unwraps to err, as
// a wrapper that [fmt.Errorf] builds with one %w verb does. [IsWrap]
// reports it as such a wrapper. Unlike the stand-in that [Replace]
// returns, the error does not refer to the wrapper that it replaces, so it
// does not match that wrapper.
func Wrap(err error, msg string) error {
	return &placedError{err: err, msg: msg}
}

// WrapErrors returns an error whose message is msg and which unwraps to
// branches, as a wrapper that [fmt.Errorf] builds with several %w verbs
// does. [IsWrapErrors] reports it as such a wrapper. Unlike the stand-in
// that [Rewrap] returns, the error does not refer to the wrapper that it
// replaces, so it does not match that wrapper.
func WrapErrors(branches []error, msg string) error {
	return &wrapError{branches: branches, msg: msg}
}

// Original returns the error that err stands in for when err is a stand-in
// that [Rejoin], [Rewrap], [Rebranch], or [Replace] returns. That error can
// be a stand-in too. Original returns nil for any other err, such as a
// wrapper that [Wrap] or [WrapErrors] returns.
func Original(err error) error {
	x, ok := err.(interface{ original() error }) //nolint:errorlint // The error itself, not a chain search.
	if !ok {
		return nil
	}

	return x.original()
}

// IsBuilt reports whether err is of a type of this package. The stand-ins
// of [Rejoin], [Rewrap], [Rebranch], and [Replace] count, and so do the
// wrappers of [Wrap] and [WrapErrors]. A join that [errors.Join] builds
// does not count, even when [Join] or [Rejoin] returns it.
func IsBuilt(err error) bool {
	switch err.(type) { //nolint:errorlint // The error itself, not a chain search.
	case *joinError, *wrapError, *branchError, *placedError:
		return true
	default:
		return false
	}
}

// Map returns a copy of err, an error that [IsBuilt] reports, with f
// applied to each error that err holds. Those are the error that err
// stands in for, the errors that it unwraps to, and the errors that
// [Replace] received as beside. Map does not pass a nil error to f.
//
// The function f returns the error that the copy holds in place of the one
// that f receives, and whether the two differ. Map also reports whether f
// changed an error. When f does not change any error, or [IsBuilt] reports
// false for err, Map returns err itself and false.
func Map(err error, f func(error) (error, bool)) (error, bool) {
	switch x := err.(type) { //nolint:errorlint // The error itself, not a chain search.
	case *joinError:
		like, stands := mapOne(x.like, f)
		branches, holds := mapAll(x.branches, f)

		if !stands && !holds {
			return err, false
		}

		return &joinError{like: like, branches: branches}, true

	case *wrapError:
		like, stands := mapOne(x.like, f)
		branches, holds := mapAll(x.branches, f)

		if !stands && !holds {
			return err, false
		}

		return &wrapError{like: like, branches: branches, msg: x.msg}, true

	case *branchError:
		like, stands := mapOne(x.like, f)
		branches, holds := mapAll(x.branches, f)

		if !stands && !holds {
			return err, false
		}

		return &branchError{like: like, branches: branches, msg: x.msg}, true

	case *placedError:
		like, stands := mapOne(x.like, f)
		inner, holds := mapOne(x.err, f)
		beside, keeps := mapAll(x.beside, f)

		if !stands && !holds && !keeps {
			return err, false
		}

		return &placedError{like: like, err: inner, msg: x.msg, beside: beside}, true

	default:
		return err, false
	}
}

// mapOne returns err as f maps it, and whether f changed it. A nil err
// comes back as it is.
func mapOne(err error, f func(error) (error, bool)) (error, bool) {
	if err == nil {
		return nil, false
	}

	return f(err)
}

// mapAll returns errs with each mapped as [mapOne] maps it, and whether
// that changed any of them. It returns errs itself when it did not change
// any of them.
func mapAll(errs []error, f func(error) (error, bool)) ([]error, bool) {
	var out []error

	for i, err := range errs {
		mapped, changed := mapOne(err, f)
		if changed && out == nil {
			out = slices.Clone(errs)
		}

		if out != nil {
			out[i] = mapped
		}
	}

	if out == nil {
		return errs, false
	}

	return out, true
}

// joinError is the stand-in that [Rejoin] returns.
type joinError struct {
	mimic

	// The branches of the join.
	branches []error
}

// Error returns the messages of the branches one per line.
func (j *joinError) Error() string {
	msgs := make([]string, 0, len(j.branches))
	for _, branch := range j.branches {
		msgs = append(msgs, branch.Error())
	}

	return strings.Join(msgs, "\n")
}

// Unwrap returns the branches.
func (j *joinError) Unwrap() []error {
	return j.branches
}

// wrapError is the stand-in that [Rewrap] returns, or the wrapper that
// [WrapErrors] returns.
type wrapError struct {
	mimic

	msg string
	// The errors that take the place of the branches of the wrapper.
	branches []error
}

// Error returns the message that [Rewrap] or [WrapErrors] received.
func (w *wrapError) Error() string {
	return w.msg
}

// Unwrap returns the errors that take the place of the branches of the
// wrapper.
func (w *wrapError) Unwrap() []error {
	return w.branches
}

// branchError is the stand-in that [Rebranch] returns.
type branchError struct {
	mimic

	msg string
	// The errors that take the place of the branches of the error.
	branches []error
}

// Error returns the message that [Rebranch] received.
func (b *branchError) Error() string {
	return b.msg
}

// Unwrap returns the errors that take the place of the branches of the
// error.
func (b *branchError) Unwrap() []error {
	return b.branches
}

// placedError is the stand-in that [Replace] returns, or the wrapper that
// [Wrap] returns.
type placedError struct {
	mimic

	// The error that takes the place of what the wrapper wraps.
	err error
	msg string
	// The errors that the stand-in matches as well, without unwrapping to
	// them.
	beside []error
}

// Error returns the message that [Replace] or [Wrap] received.
func (p *placedError) Error() string {
	return p.msg
}

// Unwrap returns the error that takes the place of what the wrapper wraps.
func (p *placedError) Unwrap() error {
	return p.err
}

// Is reports whether the wrapper matches target itself, or whether an
// error beside it matches target, as [errors.Is] reports it.
func (p *placedError) Is(target error) bool {
	if p.mimic.Is(target) {
		return true
	}

	return slices.ContainsFunc(p.beside, func(err error) bool { return errors.Is(err, target) })
}

// As reports whether the wrapper sets target itself, or whether an error
// beside it does, as [errors.As] reports it.
func (p *placedError) As(target any) bool {
	if p.mimic.As(target) {
		return true
	}

	return slices.ContainsFunc(p.beside, func(err error) bool { return errors.As(err, target) })
}

// mimic matches what its error matches itself, as [errors.Is] and
// [errors.As] ask of one error in a chain. It does not read the errors
// that its error unwraps to. A mimic without an error does not match
// anything.
type mimic struct {
	like error
}

// Is reports whether the error equals target, or whether the Is method of
// the error, when it has one, matches target. It compares the two only
// when the type of target is comparable.
func (m mimic) Is(target error) bool {
	//nolint:errorlint // The error itself, not a chain search.
	if target != nil && reflect.TypeOf(target).Comparable() && m.like == target {
		return true
	}

	x, ok := m.like.(interface{ Is(target error) bool }) //nolint:errorlint // The error itself, not a chain search.

	return ok && x.Is(target)
}

// original returns the error that the stand-in with m stands in for.
func (m mimic) original() error {
	return m.like
}

// As sets target to the error and returns true when target points at a
// type that the error is assignable to. Otherwise it calls the As method
// of the error, when the error has one, and reports its result.
func (m mimic) As(target any) bool {
	if m.like == nil {
		return false
	}

	val := reflect.ValueOf(target)
	if val.Kind() == reflect.Pointer && !val.IsNil() && reflect.TypeOf(m.like).AssignableTo(val.Type().Elem()) {
		val.Elem().Set(reflect.ValueOf(m.like))

		return true
	}

	x, ok := m.like.(interface{ As(target any) bool }) //nolint:errorlint // The error itself, not a chain search.

	return ok && x.As(target)
}
