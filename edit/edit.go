package edit

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/fault"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

var (
	// ErrEngine indicates an edit that the engine cannot write so that the
	// text reads as the calls ask. It marks a bug in the engine, and it
	// also marks go-yaml behavior that the engine cannot avoid. Go-yaml's
	// parser can refuse the edited text without its comments, misread it,
	// or panic on it. Go-yaml's decoder can refuse it. Go-yaml's encoder
	// can write text that go-yaml's decoder reads as another value. It can
	// also write a character that YAML does not allow in a text, or both
	// "\n" and "\r\n" line breaks for YAML of one kind. A call can also
	// move a byte order mark to a place where the tokenizer of the
	// [niceyaml.Source] drops it. Go-yaml reads such a mark as text. The
	// engine wrote that text, so the call fails with ErrEngine. The
	// message names go-yaml in each of those cases.
	//
	// YAML does not have an escape for a byte that is not UTF-8. So a key
	// with such a byte that a call writes for a name, as [Node.SetKey]
	// does, keeps the byte as it is. That call fails with ErrEngine too,
	// and the message names the byte.
	//
	// ErrEngine also indicates new text that differs from the model of the
	// calls of an Apply, as the Transactions section of the package
	// documentation describes. It also indicates a call that the model
	// cannot take. The error binds where the user's text holds the value
	// that differs, or at the place of the call, as the Errors section of
	// the package documentation describes. An error that matches ErrEngine
	// never matches [ErrUnsupported].
	ErrEngine = errors.New("the engine cannot write this edit")

	// ErrUsage indicates a call with an argument that the package does not
	// take, whatever the document holds. [New] fails with ErrUsage for a
	// nil [niceyaml.Node], a Node below the root of its document, or a
	// path of [WithProtected] that is not a `$` path of names and indexes.
	// [Doc.Apply] fails with it for a path that does not start at `$` or
	// that holds a `~`. [FileText] fails with it for a [Doc] of another
	// [niceyaml.Source], or for two Docs of one document. Those errors
	// bind nowhere, and the message says what the call takes, as in "Apply
	// takes a $ path without ~, not @.spec".
	//
	// The methods of [Node] fail with ErrUsage too, and the error binds at
	// the place of the call, as the Errors section of the package
	// documentation describes. They fail with it for:
	//
	//   - a path of [Node.At] that selects more than one value or holds a
	//     `~`, at each method that edits or decodes and at a [Node.Nodes]
	//     of an `@` path
	//   - a path of [Node.Nodes] that holds a `~`
	//   - a Set of the root of a document that holds a value, or a
	//     [Node.Update] that replaces that root
	//   - a SetKey, a Move, or a Remove of the root
	//   - a SetKey of an item of a sequence
	//   - a SetHeadComment or a SetLineComment of the root, or with a text
	//     that holds a line break or a character that YAML does not allow
	//     in a text
	//   - an Insert at a path that does not end in an index
	//   - a Move to a target that is not a `$` path of names and indexes,
	//     to `$`, or to a path inside the value that moves
	//   - a [Before] or an [After] of a Move to a target in the mapping of
	//     the entry that moves, when it names the key of that entry
	//   - an Update that changes the value of a key that no path can name
	//
	// The program is at fault for each, so
	// [go.jacobcolvin.com/niceyaml.IsInvalid] reports false for the error.
	// Each of these calls also fails at a place that does not hold a
	// value, where the call otherwise does nothing. The exceptions are a
	// Set and an Update, which write a value there. A Before or an After
	// can name the entry that moves through an alias of the document. The
	// document decides that problem, so its error does not match ErrUsage.
	ErrUsage = errors.New("the program passes an argument that the package does not take")

	// ErrValue indicates a Go value of [Node.Set] or [Node.Insert] that
	// the engine cannot write, whatever the document holds. The error
	// binds at the place of the call. The program wrote the value, so
	// [go.jacobcolvin.com/niceyaml.IsInvalid] reports false for the error.
	// A value that go-yaml's encoder cannot write so that go-yaml reads it
	// back fails with [ErrEngine] instead, as [Node.Set] describes.
	//
	// Such values include:
	//
	//   - a value of a type that go-yaml's encoder does not encode, such
	//     as a channel or a function, or a value that holds one
	//   - a value that holds itself, or that holds two keys that a decode
	//     reads as one
	//   - a chain of more than 1,000 marshalers
	//   - a value that holds a string that is not UTF-8, as a value or as
	//     a key
	//
	// The error for a string that is not UTF-8 also matches
	// [go.jacobcolvin.com/niceyaml/encoder.ErrEncode].
	//
	// A Set also fails with ErrValue for some YAML of a marshaler, as
	// [Node.Set] describes. Such YAML includes:
	//
	//   - YAML that holds more than one document, or that repeats a key
	//   - a "-" right after an anchor or a tag on its line
	//   - a "-" that starts an entry inside a flow collection, or a "-"
	//     there right before a flow indicator, as in "[-]"
	//   - a "?" in a flow collection right before a ",", a "]", or a "}",
	//     as in "{x: [1, ?]}"
	//   - a plain scalar in a flow collection that holds a flow indicator,
	//     as in "[a}]"
	//   - a line of a flow collection that does not pass the indent of the
	//     block node that holds the collection, as in "x: [y\n]"
	//   - a line of a quoted scalar that does not pass the indent of the
	//     block node that holds the scalar, as in "x: 'y\nz'"
	//   - a block scalar header that does not pass the indent of the block
	//     node that holds the scalar, as in "x:\n|\n y"
	//   - a leading blank line of a block scalar with more spaces than its
	//     first content line, as in "|\n   \n  foo\n"
	//   - a plain implicit key of a flow sequence on a line below its tag
	//     or anchor, as in "[&x\na: b]"
	//   - a "#" that no white space precedes outside a plain scalar, as in
	//     "[a,#c]"
	//   - a verbatim tag that does not match the production "!<"
	//     ns-uri-char+ ">" of YAML, as in "!<a b"
	//   - a verbatim tag that names neither a local tag nor a URI, as in
	//     "!<!> a"
	//   - the name of an anchor or an alias that holds a flow indicator,
	//     as in "[&x} 1]"
	//   - a "&" or a "*" without a name, as in "x: & 1"
	//   - a block scalar in a flow collection, as in "[x, |\n  a\n]"
	//   - a key that the parser refuses on a line that continues a plain
	//     scalar in a flow collection, as in "{x: y\n    z: w}"
	//   - a key that the parser refuses on the line below a single pair of
	//     a flow sequence, without a "," before the key, as in "[a: b\n c:
	//     d]"
	//   - an entry of a flow collection without a "," between it and a
	//     quoted scalar, a flow collection, an alias, or a plain scalar
	//     that a comment ends, as in "[x # c\n y]"
	//   - a line below such a scalar, collection, or alias outside every
	//     flow collection, as in "a: 'b'\n c" and "a: [b]\n c"
	//   - a "%" that opens a plain scalar, as in "[%x]" and "x: %y"
	//
	// After the end of a quoted scalar, a flow collection, or an alias,
	// YAML does not continue the node onto the next line. It does not
	// continue a plain scalar past a comment either.
	//
	// A marshaler that returns an error also fails the Set with ErrValue.
	// [errors.Is] and [errors.As] find the error of the marshaler through
	// the error of the Set. But [errors.Is] does not find a sentinel of
	// the package, such as ErrEngine, through it. The error of the Set
	// binds at the place of the call, and IsInvalid reports false for it,
	// whatever the error of the marshaler declares. So a marshaler that
	// returns a problem of another document does not blame the user's
	// document.
	//
	// The error of the Set keeps its own binding and fault, so [errors.As]
	// does not find a [*niceyaml.Error], a [*niceyaml.SourceError], or a
	// [*niceyaml.PanicError] of the marshaler. When a marshaler returns
	// the error of a context, the error of the Set binds nowhere. A
	// binding of niceyaml does not give the error of a context a place in
	// the text.
	//
	// A marshaler can return a problem of the user's document, such as the
	// error of a [Node] of the same [Doc] whose place does not hold a
	// value. Such a marshaler fails the Set without ErrValue. The values
	// of the document decide that problem, so the error of the Set keeps
	// the fault and the sentinels of the problem. The error of the Set
	// still binds at the place of the call.
	ErrValue = errors.New("the value cannot be written")

	// ErrProtected indicates an edit of a protected value of
	// [WithProtected], of a value inside one, or of a value that holds
	// one. It also indicates a call that changes or creates a protected
	// value through another place, such as an alias. The error binds at
	// the place of the call. The program declares the protected values and
	// writes the edits, so [go.jacobcolvin.com/niceyaml.IsInvalid] reports
	// false for the error.
	ErrProtected = errors.New("the edit changes a protected value")

	// ErrNested indicates an Apply that a [Func] of the same [Doc] calls.
	// The nested Apply fails with the error and calls its Func zero times.
	// The outer Apply fails with the error only when its Func returns it,
	// and the error then binds at the node of that call. A Func selects
	// the places of another path with [Node.Nodes] instead.
	ErrNested = errors.New("Apply runs inside another Apply of the Doc")

	// ErrEnded indicates an edit or a decode through a [Node] after the
	// Apply that gave the node returned. [Node.Exists] and [Node.Nodes]
	// return the error then, and so does each method of the node that
	// edits or decodes. The error binds nowhere, and
	// [go.jacobcolvin.com/niceyaml.IsInvalid] reports false for it.
	ErrEnded = errors.New("the Apply that gave the node has returned")

	// ErrDisplaced indicates a call through a [Node] that lost its place
	// to an earlier edit of the Apply, as [Node] describes. The edit
	// removed the place, or it made the path of the node read another
	// value. [Node.Exists] returns the error then, and so does a
	// [Node.Nodes] of an `@` path. So does each method of the node that
	// edits or decodes. [Doc.Apply] does not call its Func for a node that
	// lost its place to an earlier call. A [Func] that loops over the
	// nodes it kept can thus skip each node whose Exists returns the
	// error. The error binds as [Node] describes, and
	// [go.jacobcolvin.com/niceyaml.IsInvalid] reports true for it.
	ErrDisplaced = errors.New("the node lost its place to an earlier edit")

	// The problem of a call of New with a nil Node or a Node below the
	// root.
	errDocument = usage("New takes the root of a document")
	// The problem of a document that holds a byte order mark that the
	// Source does not read as YAML does.
	errMarkPlace = errors.New("a byte order mark")
	// The problem of a call of New with a protected path that is not a `$`
	// path of names and indexes.
	errProtectedPath = usage("WithProtected takes a $ path of names and indexes")
	// The problem of an Apply on a path that does not start at `$`, or
	// that holds a `~`.
	errPath = usage("Apply takes a $ path without ~")
	// The problems of a call of FileText with a Doc of another Source than
	// the one it takes, and with two Docs of one document.
	errFileTextSources = usage("FileText takes Docs of its Source")
	errFileTextTwice   = usage("FileText takes each document once")
	// The problem of a parse of the text that does not find a document in
	// it.
	errNoDocument = errors.New("the text holds no document")
)

// sentinelError is a problem that matches sentinel, an error of the
// package such as [ErrEngine], or [paths.ErrNotFound]. It has the message
// of err, the error behind it. A report that lists the problems of the
// error thus reads the problem once, rather than once for the sentinel and
// once for err.
//
// The error of a call can also have a cause, such as the error of a
// marshaler. [errors.Is] and [errors.As] find the cause, but Unwrap does
// not return it. The Is method does not match the mark of a fault through
// the cause. The As method does not find a binding, a located error, or a
// recovered panic in it. A binding thus reads the place and the fault of
// the error, not those of the cause. The sentinel is nil for a problem
// that keeps only a cause beside err.
type sentinelError struct {
	sentinel error
	err      error
	cause    error
}

// usage returns the problem of a call that msg describes, which matches
// [ErrUsage].
func usage(msg string) error {
	return &sentinelError{sentinel: ErrUsage, err: errors.New(msg)}
}

// Error returns the message of the error behind e.
func (e *sentinelError) Error() string {
	return e.err.Error()
}

// Is reports whether target is the sentinel of e or matches the cause of
// e. It reports false for [fault.ErrInvalid], so a fault that the cause
// declares does not reach e. When the sentinel of e is [ErrValue], it also
// reports false for the other sentinels of the package. The cause of such
// a problem comes from the program, so a sentinel in it does not describe
// the call.
func (e *sentinelError) Is(target error) bool {
	if e.sentinel != nil && target == e.sentinel {
		return true
	}

	if e.cause == nil || target == fault.ErrInvalid {
		return false
	}

	if e.sentinel == ErrValue {
		switch target {
		case ErrEngine, ErrUnsupported, ErrUsage, ErrProtected, ErrNested, ErrEnded, ErrDisplaced:
			return false
		}
	}

	return errors.Is(e.cause, target)
}

// As reports whether the cause of e holds an error that target points to,
// and sets target to the first such error, as [errors.As] does. It reports
// false for a target of a [*niceyaml.SourceError], a [*niceyaml.Error], or
// a [*niceyaml.PanicError]. So the binding, the location, and a panic of
// the cause do not reach e.
func (e *sentinelError) As(target any) bool {
	if e.cause == nil {
		return false
	}

	switch target.(type) {
	case **niceyaml.SourceError, **niceyaml.Error, **niceyaml.PanicError:
		return false
	}

	return errors.As(e.cause, target)
}

// Unwrap returns the error behind e.
func (e *sentinelError) Unwrap() error {
	return e.err
}

// DetachErrors returns a copy of e with the error behind e and the cause
// of e detached by detach. A cause that binds in the user's document, such
// as the error of a decode that a marshaler returns, thus does not keep
// the Source of that document. [niceyaml.Detach] calls it.
func (e *sentinelError) DetachErrors(detach func(error) error) error {
	c := *e
	c.err = detach(e.err)
	c.cause = detach(e.cause)

	return &c
}

// Func edits a document through n, a node on one place that the path of
// [Doc.Apply] selects. An error fails the Apply, and an error without a
// location binds at the value of n.
//
// A panic that leaves a call of the Func fails the Apply with an error
// that holds a [*niceyaml.PanicError], as Doc.Apply describes. That error
// binds at the value of n too, even for a panic in a write through another
// node. Its message holds the value of the panic, as in "the edit
// panicked: boom".
//
// An edit through a [Node] parses and checks the whole text, unless the
// edit waits for the edits after it, as [Doc.Apply] describes. Apply
// checks ctx between calls, not inside one. A Func that makes many edits
// in one call should check ctx between them and return its error.
type Func func(ctx context.Context, n *Node) error

// Option configures a [Doc].
//
// Options:
//   - [WithAppName]
//   - [WithMarshalers]
//   - [WithProtected]
//   - [WithTypeRules]
type Option func(*config)

// config holds the settings that each [Option] gives a [Doc].
type config struct {
	// The name of the app in the messages of the engine.
	app string
	// The paths of the values that [WithProtected] protects.
	protected []paths.Path
	// The type rules that each decode applies ahead of those of the Source
	// of the document.
	typeRules []niceyaml.TypeRule
	// The marshalers that each Set and Insert encodes its value with.
	marshalers []encoder.Marshaler
}

// WithAppName is an [Option] that names the app in the messages of the
// engine. A refusal of YAML that the engine does not edit names it, as in
// "cafe does not edit a document that defines the anchor &x twice". So
// does the message of a bug in the engine, which asks the user to report
// the bug to the authors of the app. Without WithAppName, a message names
// "this program".
func WithAppName(name string) Option {
	return func(c *config) {
		c.app = name
	}
}

// WithProtected is an [Option] that protects the value at each of ps, a
// `$` path of names and indexes, and every value inside it. Each Apply
// protects the node of the text that each path reaches when it starts,
// through an alias or a `<<` merge key too, whichever path names the node.
//
// A path of [Doc.Apply] that selects more than one value, such as `.*` or
// `..name`, passes over each protected value and each value inside one. A
// path of names and indexes selects such a value as it selects any other.
//
// A [Func] cannot set, rename, move, or remove a protected value or a
// value inside one. It cannot write the comments of such a value either,
// and it cannot set, move, or remove a value that holds one. An Apply also
// protects a path that does not hold a value when the Apply starts, as the
// Apply found the path. So a call that creates a value there fails. A path
// that a reference document decides protects the alias or the mapping
// whose lookup reads that document, as a value that holds the protected
// value.
//
// Each WithProtected adds to the paths before it. An Apply with
// [WithoutProtection] runs without the protection. The Protected Values
// section of the package documentation gives the rules.
func WithProtected(ps ...paths.Path) Option {
	return func(c *config) {
		c.protected = append(c.protected, ps...)
	}
}

// WithTypeRules is an [Option] that gives each decode of the document the
// rules, ahead of those of its [niceyaml.Source], as though
// [niceyaml.WithTypeRules] gave them first. [Node.Decode] and
// [Node.DecodeInto] apply them, and so does each decode of the
// [niceyaml.Node] that [Doc.Node] returns. Each WithTypeRules adds to the
// ones before it.
//
// The defaults of a [niceyaml.TypeDefaults] among the rules reach each
// such decode too. They reach the value that Decode returns and each value
// that DecodeInto creates inside its v. The v of DecodeInto keeps what it
// holds. A [Func] that decodes a value, changes it, and sets it back then
// writes the defaults into the document. A program whose Funcs set decoded
// values back keeps its defaults out of these rules.
func WithTypeRules(rules ...niceyaml.TypeRule) Option {
	return func(c *config) {
		c.typeRules = append(c.typeRules, rules...)
	}
}

// WithMarshalers is an [Option] that sets how the Go types of the program
// write YAML. [Node.Set] and [Node.Insert] encode each value under the
// marshalers ms, as [encoder.Marshal] does under [encoder.WithMarshalers].
// [Node.SetKey] does not run a marshaler on its key. A [Func] that reads a
// value with [Node.Decode] through the unmarshalers of the program thus
// writes it back the way the document holds it:
//
//	cidr := encoder.CustomMarshaler(func(ctx context.Context, n net.IPNet) (any, error) {
//		return n.String(), nil
//	})
//
//	d, err := edit.New(doc, edit.WithMarshalers(cidr, encoder.JSONMarshalers(true)))
//
// Each WithMarshalers adds to the ones before it, so a later function for
// a type replaces an earlier one.
func WithMarshalers(ms ...encoder.Marshaler) Option {
	return func(c *config) {
		c.marshalers = append(c.marshalers, ms...)
	}
}

// ApplyOption configures one call of [Doc.Apply].
//
// Options:
//   - [WithLabel]
//   - [WithoutPlaces]
//   - [WithoutProtection]
type ApplyOption func(*applyConfig)

// applyConfig holds the settings that each [ApplyOption] gives an Apply.
type applyConfig struct {
	// The places that [WithoutPlaces] passes over, or nil.
	skip  map[int]bool
	label string
	// Whether the Apply runs without the guards of [WithProtected].
	unprotected bool
}

// WithLabel is an [ApplyOption] that names the edits of the Apply in its
// messages, as "v2" does in `v2 renames "cost" to "price", which already
// exists`. Without it, a message names "the edit". Each [Removal] of the
// Apply holds the label too.
func WithLabel(label string) ApplyOption {
	return func(c *applyConfig) {
		c.label = label
	}
}

// WithoutProtection is an [ApplyOption] that runs the Apply as if the
// [Doc] had no paths of [WithProtected]. The [Func] can then edit a
// protected value as it edits any other value. A path that selects more
// than one value selects the protected values too. Every other check of
// the Apply still runs. The option covers one Apply, so the next Apply
// without it guards the values again. A Func gets only a [Node], and an
// Apply that a Func calls fails with [ErrNested]. So only the owner of the
// Doc can lift the protection. For example, a framework runs the Funcs of
// others and then writes the type fields that it protects from them.
func WithoutProtection() ApplyOption {
	return func(c *applyConfig) {
		c.unprotected = true
	}
}

// Doc is the text of one YAML document as the edits leave it. A Doc is not
// safe for concurrent use.
//
// Create instances with [New]. A decode does not fill a Doc, so a value
// for a field of type *Doc fails the decode. The Decoding section of the
// [niceyaml] package documentation gives that rule for a [niceyaml.Node].
type Doc struct {
	// The first problem of the Apply running that fails it whatever the
	// Func returns, as [Doc.failApply] keeps it. Such a problem matches
	// [ErrEngine], or the check after a write found it.
	callErr error
	// The document as the user wrote it.
	user *niceyaml.Node
	// The parse of the current text, and its document.
	src  *niceyaml.Source
	node *niceyaml.Node
	// The index of the current parse, which [Doc.parseIndex] makes again
	// after each parse, and one other index that it keeps. The end of an
	// Apply keeps only the reader of the keys of the current parse. The
	// readers of the parses of an Apply share the decodes of the keys
	// without an alias in plain.
	index, other *parseIndex
	plain        *mapkey.Plain
	// What go-yaml's decoder reads from each scalar key that the
	// canonical-key test read, by its token, as [Doc.readKey] reads it.
	keyReads map[keyRead]keyReading
	// The last edit of the Apply running.
	lastEdit *editRecord
	// The string of each block scalar of the user's document, by the
	// offset in orig of its indicator, which [Doc.readUserScalars] reads.
	scalars map[int]string
	// The text of the lines of the user's document.
	orig string
	// The offset in orig of each byte that a byte order mark stood in
	// front of in the user's text. The tokenizer drops such a mark, so
	// orig does not hold it. [New] refuses such a mark inside a document,
	// and a mark right after one that the tokenizer drops. [Doc.Text]
	// writes each other mark again.
	marks []int
	// The line break that ends a line that an edit adds when the current
	// text does not have one. It is the first line break of the user's
	// document, or else of its file, or else "\n".
	brk string
	// The current text.
	cur string
	// The text after the document through the "---" that opens the next
	// document, or "" when no such header follows. It holds the comment
	// lines above the header, which belong to the next document, as
	// [go.jacobcolvin.com/niceyaml.Node.Span] gives them to it. Each parse
	// reads the current text with it, as the parser reads the document in
	// its file, and no edit writes it.
	tail string
	// The label of the Apply running, or "" for one without a label.
	label string
	// What the call running does, as a message names it, such as "renames
	// $.a to "b"", or "" when no call runs.
	callNamed string
	// What the call running does, as the detail of a problem names it,
	// such as "reads $.a" for a read, or "" when no call runs. The calls
	// of [Node] and the write of a type field run, as [Doc.callDetails]
	// names them.
	running string
	// The reason of the call running.
	callReason string
	cfg        config
	notes      []note
	// The line starts of orig and of cur.
	origLines []int
	curLines  []int
	// The offsets of the runes of the lines of cur and of orig that a
	// lookup of an offset or a position read.
	runes, origRunes runeOffsets
	// The nodes of the Apply running, whose paths each edit keeps up to
	// date, and the guards of the paths of [WithProtected], as
	// [Doc.guardValues] gives them.
	nodes  []*Node
	guards []*guard
	// Each node that the edit of the call running changes, as the call
	// found it, which a call that fails restores.
	found    map[*Node]Node
	removals []Removal
	// Each call of the Apply running that changed the text, and each
	// place that its path selected.
	ops []opEntry
	sel []placeEntry
	// The record of the last Apply, as [Doc.LastApply] returns it.
	last Applied
	// The model of the calls of the Apply running, or nil before its first
	// call.
	model *model
	// The zones of the Apply running, in the order of their sites, as
	// [Doc.beginZones] finds them, and the key of each, as [Doc.heldZone]
	// reads it.
	zones    []*zone
	zoneKeys map[zoneKey]bool
	// The storage of the groups of keys that [Doc.constructZones] reads.
	groups *keyGroups
	// The reach of the Set running, which [Doc.renderPayload] checks, or
	// nil.
	pending *reachCall
	// The edits of values that [Node.Update] writes without a parse of
	// each, while deferring is true, as [Doc.writeValue] adds them. The
	// next [Doc.apply] makes them with its own edits.
	deferred []edit
	// The Sets of the Apply running whose edits wait for one parse, as
	// [Doc.queues] tells, or nil.
	queue *queue
	// The context of the Apply running, which [Doc.replay] checks between
	// the Sets that it runs again, or nil.
	applyCtx context.Context //nolint:containedctx // A flush outside a call of the Func checks the context of the Apply.
	// The capture of the site of an error that the edit package binds
	// again, as [Doc.sitePlace] fills it, or nil.
	capture *capture
	// The merges of the text that the call running found, which
	// [Doc.mergeKept] checks after the call.
	mergesAt mergeState
	// The place in orig that each byte of cur came from, or for a byte an
	// edit wrote, -1 minus the index of its note.
	origin []int
	// The first offset in origin of each origin that [Doc.partSpan] looked
	// up, as [Doc.firstOffset] reads it.
	firsts originFirsts
	// The text that the call running found, which holds the place of the
	// call, while calling reports that a call runs.
	callStart state
	// The site where the value that the Set running replaces binds, while
	// replacing reports that the Set replaces a value, as [Doc.startCall]
	// finds it.
	replaced site
	// The line of the user's text where orig starts.
	base int
	// Whether a block sequence that an edit creates indents its "-", as
	// [Doc.sequenceIndent] tells: 1 when it does, -1 when it does not, or
	// 0 before sequenceIndent reads it.
	seqIndent int
	// The bytes [start, end) of the text of the user's Source that orig
	// holds, with its byte order mark.
	start, end int
	// The index of the place whose call of the [Func] runs.
	place int
	// Whether an Apply is running, and whether a call of an edit runs.
	applying, calling bool
	// Whether the Set running replaces a value, as replaced holds its
	// site.
	replacing bool
	// Whether the check after the last call runs. The problems of that
	// check do not name a call, as [Doc.callDetails] tells.
	checking bool
	// Whether [Doc.writeValue] adds its edits to deferred instead of
	// making them.
	deferring bool
	// Whether a Set of the queue runs, and whether [Doc.replay] runs the
	// Sets of a queue again.
	queueing, replaying bool
	// Whether the error that binds in the current text is a problem that
	// the edit package found, as [Doc.bindOwn] binds it, and not an error
	// that a caller binds by a path.
	own bool
}

// state is the text of a [Doc] as an Apply found it, which a failed Apply
// restores.
type state struct {
	src      *niceyaml.Source
	node     *niceyaml.Node
	cur      string
	origin   []int
	curLines []int
	notes    int
	removals int
	ops      int
}

// save returns the text of d as it stands.
func (d *Doc) save() state {
	return state{
		src:      d.src,
		node:     d.node,
		cur:      d.cur,
		origin:   d.origin,
		curLines: d.curLines,
		notes:    len(d.notes),
		removals: len(d.removals),
		ops:      len(d.ops),
	}
}

// restore replaces the text of d with the text that s saved, and drops the
// notes and the removals after s.
func (d *Doc) restore(s state) {
	d.show(s)

	d.notes = d.notes[:s.notes]
	d.removals = d.removals[:s.removals]
	d.ops = d.ops[:s.ops]
}

// show replaces the text of d with the text that s saved, and keeps the
// notes and the removals. The notes of that text remain valid, because the
// edits only add notes.
func (d *Doc) show(s state) {
	d.src, d.node, d.cur, d.origin, d.curLines = s.src, s.node, s.cur, s.origin, s.curLines
}

// keepNode keeps n as the call running found it, unless the call kept it
// already, so a call that fails restores it.
func (d *Doc) keepNode(n *Node) {
	if !d.calling {
		return
	}

	if d.found == nil {
		d.found = make(map[*Node]Node)
	}

	if _, ok := d.found[n]; !ok {
		d.found[n] = *n
	}
}

// undoCall leaves the Doc as the call running found it, after the call
// failed. It restores the text, the removals, and the nodes that the call
// changed to what the call found. It keeps the notes of the call. Each is
// the origin of text that the call wrote, so nothing refers to it after
// undoCall removes that text. When the model took the change of the call,
// the model starts again from the text, as at the first call of an Apply.
// That text holds the values of the model before the call. The calls after
// the failed call thus read the text, the nodes, and the model as they
// stood before the call.
func (d *Doc) undoCall(changed bool) {
	d.show(d.callStart)

	d.removals = d.removals[:d.callStart.removals]
	d.ops = d.ops[:d.callStart.ops]

	for n, was := range d.found {
		*n = was
	}

	d.found = nil

	if changed {
		d.model = nil
	}
}

// Removal is one value of the user's text that an edit removed. A rename
// or a move can take the value to another place first, and a Set can
// replace it. Edits inside the value can take some of its text or move
// other text into it. Key, Path, Range, and Item still describe the value
// as the user's text holds it.
type Removal struct {
	// Reason is the reason that [WithReason] gave the call, or else the
	// reason of the Apply of the call, as [Node.SetEditReason] gave it,
	// or "". The Removal of a value that a [Node.Set] drops takes the
	// reason of that Set. A Removal holds the reason of its Apply after
	// the Apply returns.
	Reason string
	// Label is the label that [WithLabel] gave the Apply that removed the
	// value, or "".
	Label string
	// Key is the key that the user wrote for the value, or "" when the
	// user's text holds the value as an item.
	Key string
	// Path is the path of the value as the user's text spells it. It ends
	// in `~` when the user wrote the value under a key. [paths.Path.Value]
	// gives the path of the removed value. A mapping can repeat a key, and
	// the user's text does not give an earlier entry of that key a path of
	// its own. The Path of such an entry is the path of its key.
	Path paths.Path
	// Range is the range in the user's text of the key that the user wrote
	// for the value. For an item of a block sequence, it runs from the "-"
	// through the value. For an item of a flow sequence, it is the range
	// of the value.
	Range position.Range
	// Item is true when the user's text holds the value as an item of a
	// sequence.
	Item bool
}

// New creates a new [Doc] that holds the text of doc, the root of a
// document of a [niceyaml.Source], such as one that
// [niceyaml.Source.Documents] returns. It returns the error of a document
// that does not parse, because a decode of the document then fails. For
// the same reason, it returns the error of a reference document of
// [niceyaml.WithReferences] that does not parse. That error binds in the
// reference document. New also returns an error for a nil doc and for a
// [niceyaml.Node] below the root. Such an error matches [ErrUsage]. So
// does the error of a path of [WithProtected] that is not a `$` path of
// names and indexes, which fails New too. The error of a Node below the
// root also matches [niceyaml.ErrScopedNode].
//
// A path that selects the root, as [paths.Doc] does in [niceyaml.Node.At],
// gives the root itself, so New takes that Node. So does a
// [niceyaml.Node.NodeAt] that finds the root.
//
// New reads the document as the decode of niceyaml reads it, so it reads
// each `<<` merge key in the order of YAML's merge spec. It refuses a
// document that holds YAML outside the subset that the engine edits, which
// the Supported YAML section of the package documentation lists. The
// problem of that refusal matches [ErrUnsupported]. The error of New holds
// a problem for each instance that it refuses, as that section describes.
//
// New takes an empty document, which [niceyaml.Node.IsEmpty] reports, such
// as an empty text or a text of comments alone. Its root does not hold a
// value, so a [Func] writes the first value with [Node.Set], as the Empty
// Documents section of the package documentation describes. Go-yaml's
// parser reads an empty value under a tag, so New takes "!t" with that
// value as its root.
//
// New takes a document of [niceyaml.NewSourceFromLayers], whose
// [niceyaml.Source.Layers] are not empty. Its Doc edits the merged text,
// which holds the values of every layer, as a program that shows an
// effective configuration wants. That text is not the text of the file
// that [niceyaml.Source.FilePath] names. A program that writes a file
// edits the document of the layer that holds the value instead. That
// document is the [niceyaml.Node.Document] of the Node that
// [niceyaml.Node.Origin] returns.
func New(doc *niceyaml.Node, opts ...Option) (*Doc, error) {
	switch {
	case doc == nil:
		return nil, fmt.Errorf("%w, not nil", errDocument)
	case doc != doc.Document():
		return nil, &sentinelError{
			sentinel: niceyaml.ErrScopedNode,
			err:      fmt.Errorf("%w, not the node at %s", errDocument, doc.Path()),
		}
	}

	var cfg config

	for _, opt := range opts {
		opt(&cfg)
	}

	err := doc.Err()
	if err != nil {
		return nil, err //nolint:wrapcheck // The error of the document binds in it.
	}

	// Every decode of the document fails on a reference document that does
	// not parse. So New fails with the error of that reference document.
	err = hook.ReferenceError(doc)
	if err != nil {
		return nil, err //nolint:wrapcheck // The error binds in the reference document.
	}

	for _, p := range cfg.protected {
		if !p.IsAbsolute() || !plain(p) {
			return nil, fmt.Errorf("%w, not %s", errProtectedPath, p)
		}
	}

	d, err := readDoc(doc, cfg)
	if err != nil {
		return nil, err
	}

	err = d.newRefusal()
	if err != nil {
		return nil, err
	}

	d.readUserScalars()

	return d, nil
}

// readDoc returns the [Doc] of doc, the root of a document that parses, as
// [New] reads it with cfg before it checks the text.
func readDoc(doc *niceyaml.Node, cfg config) (*Doc, error) {
	src := doc.Source()
	text := src.Text()
	span := doc.Span()

	// A byte order mark that the tokenizer drops lies before column 0 of
	// its line. So the document starts past the mark of its first line,
	// and its text does not hold that mark.
	start, ok := src.Offset(position.New(span.Start, 0))
	if !ok {
		start = 0
	}

	end := len(text)
	if span.End < src.Lines().Len() {
		if off, ok := src.Offset(position.New(span.End, 0)); ok {
			end = lineStart(text, off)
		}
	}

	d := &Doc{user: doc, base: span.Start, cfg: cfg, start: start}

	d.end = end
	orig := text[start:end]

	// The comment lines between the document and a "---" after it belong
	// to the next document, as its span holds them. The parse reads them
	// with the header, and no edit writes them.
	var tail string

	if line, ok := headerAfter(src, span.End); ok {
		tail = text[end:headerEnd(src, line)]
	}

	// The parse counts positions without the marks that the tokenizer
	// drops, such as one after the "---" of a later document. So the text
	// and its tail leave them out too. The tokenizer reads the tail after
	// the text. So one Drop of the two together finds the marks of the
	// tail that the tokenizer drops.
	dropped, _ := bom.Drop(orig + tail)
	orig, d.marks = bom.Drop(orig)
	d.tail = dropped[len(orig):]

	d.orig, d.cur = orig, orig
	d.origLines = lineStarts(orig)
	d.brk = cmp.Or(firstBreak(orig), firstBreak(text), "\n")

	d.origin = make([]int, len(orig))
	for i := range d.origin {
		d.origin[i] = i
	}

	err := d.parse()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEngine, err)
	}

	return d, nil
}

// tailContext returns the lines of the tail before the line of its "---",
// the comment lines above the header of the next document and the blank
// lines between them, with their line breaks.
func (d *Doc) tailContext() string {
	starts := lineStarts(d.tail)

	return d.tail[:starts[len(starts)-1]]
}

// headerMarker is the marker of a document header, which starts a
// document.
const headerMarker = "---"

// lineStart returns off, the offset in text of column 0 of a line as
// [niceyaml.Source.Offset] gives it, or the offset of the byte order mark
// before it. The tokenizer drops such a mark, which lies before column 0
// of its line.
func lineStart(text string, off int) int {
	if strings.HasSuffix(text[:off], bom.Mark) {
		return off - len(bom.Mark)
	}

	return off
}

// headerAfter returns the line of the "---" that opens the next document
// after line, the line where a document of src ends, past the comments
// between them. It reports false when another token, or no token, follows
// those comments. The tail that readDoc keeps for a document before such a
// header holds the comment lines between the document and the header, and
// the header itself.
func headerAfter(src *niceyaml.Source, line int) (int, bool) {
	lines := src.Lines()

	// The lines from line on hold the tokens after the document in the
	// order of the text. A token that starts before line is part of the
	// document.
	for l := line; l < lines.Len(); l++ {
		for _, tk := range lines.Line(l).SourceTokens() {
			switch {
			case tk.Position.Line <= line, tk.Type == token.CommentType:
			case tk.Type == token.DocumentHeaderType:
				return tk.Position.Line - 1, true
			default:
				return 0, false
			}
		}
	}

	return 0, false
}

// headerEnd returns the offset in the text of src past the "---" that
// starts the next document on line, as [headerAfter] gives it.
func headerEnd(src *niceyaml.Source, line int) int {
	text := src.Text()

	off, ok := src.Offset(position.New(line, 0))
	if !ok {
		return len(text)
	}

	at := strings.Index(text[off:], headerMarker)
	if at < 0 {
		return len(text)
	}

	return off + at + len(headerMarker)
}

// Apply runs fn once on each place that path selects, in document order,
// and then checks the result. The path starts at `$` and does not hold a
// `~`. When path does not select any place, Apply calls fn zero times.
// Each entry and each item of the text is a place of its own, even when
// its value is an alias, so each takes a call. A path that reaches one
// entry or one item through an alias or a `<<` merge key reaches the same
// text, so all such paths take one call.
//
// An Apply at a path that the document lacks thus calls fn zero times, so
// a Set inside fn does not run. To set a value whether or not the document
// holds it, apply at `$` and call [Node.Set] on the node that [Node.At]
// returns. That Set creates the value and the mappings above it:
//
//	err := d.Apply(ctx, paths.Doc(), func(ctx context.Context, root *edit.Node) error {
//		return root.At(paths.MustParse("$.image.tag")).Set(ctx, "v2")
//	})
//
// A [Func] edits the places of other paths through [Node.Nodes], which
// selects the places that Apply selects. All the edits of one Apply then
// pass or fail together.
//
// The one call for each place covers the places that path selects. It does
// not cover the nodes that [Node.At] returns. Those nodes can reach the
// same text in two calls. The nodes at `@.retries` reach one value when
// path selects each mapping that merges one anchored mapping. An fn that
// sets that value from the value that it reads then edits it one time for
// each such mapping. [Node.Own] returns the same path for those nodes, so
// fn can keep the paths that it edited and skip the later calls.
//
// A [niceyaml.Source] that [niceyaml.WithAllowDuplicateKeys] gives can
// hold two entries of one key in a mapping. A path of the key selects the
// last of them, as a decode reads it. A selector that selects more than
// one value, such as `.*`, `..*`, or `..name`, selects each entry of the
// key that it selects, so each takes a call. The selectors after it read
// below each such entry. The node of an entry that a later entry hides has
// the path of its key too, and an `@` path of [Node.At] reads below that
// entry. So the node reads the values of its own entry. A call that edits
// either entry fails with [ErrUnsupported], as [ConstructRepeatedKey]
// names it.
//
// [Node.Own] returns the path of the key for the node of a hidden entry.
// It can return that path for the node of the last entry too, so fn cannot
// distinguish those entries by Own.
//
// Apply calls fn only on places that hold a value. A recursive selector
// thus does not select a place below a tag that converts a collection,
// such as !!str. A decode does not read the collection under that tag as a
// collection. The root of an empty document is the one place without a
// value that a path selects. The path `$` selects it, so fn writes the
// first value there, and no other path selects a place. A `$` path of
// [WithProtected] protects the root, so `$` then selects it only in an
// Apply with [WithoutProtection].
//
// In an Apply without [WithoutProtection], a path that selects more than
// one value, such as `.*`, `[*]`, `..name`, or `..*`, passes over each
// place that is a protected value of [WithProtected] or lies inside one. A
// path of names and indexes alone selects such a place when it holds a
// value, so fn runs there and can read the value. Each edit that fn makes
// there fails with an error that matches [ErrProtected], as an edit
// through [Node.At] fails. So when WithProtected protects `$.apiVersion`,
// an Apply at `$.apiVersion` whose fn sets the value fails. The same Apply
// at `$.*` calls fn on each other value of the root and passes.
//
// Each call sees the edits of the calls before it. A read after the write
// of an earlier call thus reads the written value, through an alias too.
// The calls act in order, so a later call can edit a value that an earlier
// call edited, through any path. Apply skips each place that an earlier
// call removed, either directly or by replacing a value above it.
//
// When a method of [Node] finds a problem before it writes, it returns the
// problem to fn and leaves the Doc as it found it. The Apply fails with
// that problem only when fn returns it or when the problem matches
// [ErrEngine]. So fn can skip the edit or try another.
//
// After the write of each call, Apply parses the text and checks it. The
// text must hold the values of a model of the calls, and each alias must
// read the value that the model holds at its place. Otherwise the call
// fails with [ErrEngine] at the first difference. A call also fails with
// ErrEngine when it moves a byte order mark to a place where the tokenizer
// of the Source drops it, such as the start of the text. A call that
// writes YAML that the engine does not edit fails with [ErrUnsupported],
// as the Supported YAML section of the package documentation lists it. A
// Set of a new key after a block scalar that ends the text without a line
// break is one such call. The lines that it adds change the string of the
// scalar. A read does not write, so it never fails that check.
//
// The method of such a call returns nil and leaves the Doc as it found it.
// So the reads and the calls after it find the text before it. The Apply
// fails with the problem of the check whatever fn returns. The problem
// names the call that failed the check.
//
// A Set of some values waits, so that Apply parses and checks the text
// once for many Sets. Such a Set writes a Go bool, number, or string in
// place of a scalar on one line of a block collection. The text must not
// hold an anchor, an alias, or a `<<` merge key, and the Doc must not have
// a marshaler of [WithMarshalers]. The edit of the Set waits until a later
// call edits the text or a read reaches a value that a waiting Set writes.
// An error of fn and the return of the last call end the wait too, and so
// do [Doc.Text] and the other methods of the Doc. The time of each Set
// that waits does not grow with the number of Sets that wait before it. So
// the time of an Apply that sets each of many such scalars grows about
// linearly with the size of the text and the number of Sets.
//
// When the check of the waiting Sets fails, they run again one at a time
// until one of them fails. The problem thus names the Set that failed the
// check, as it does for a Set that does not wait. Apply can thus call fn
// again after the call of that Set, before the Apply fails.
//
// The text and the error of the Apply are the same whether a Set waits or
// not, unless ctx ends during the Apply or a later call of fn panics. A
// panic fails the Apply without the check of the Sets that wait. Apply
// checks ctx before each Set that runs again after the first. When ctx has
// ended, Apply fails with its error. Suppose that ctx ends after the call
// of a failing Set, and that the Set is not the first that waits. Then the
// Apply fails with the error of ctx. On a Doc whose Sets do not wait, it
// fails with the problem of the Set.
//
// After the last call, Apply checks the text. The text must decode, and it
// must hold the values of the model, as the package documentation
// describes. A difference from the model shows a bug in the engine or a
// misread of go-yaml. Its error matches [ErrEngine] and binds where the
// user's text holds the value that differs.
//
// Each call that does not wait parses and checks the whole text that it
// leaves. So the cost of a path that selects several places grows with the
// number of such calls times the size of the text. A rename of each key of
// a text of 400 keys, 3.7 KiB, took 0.5 s and allocated more than 900 MiB.
// A Set of each of 800 counts in 130 KiB of text, half of the default byte
// limit, took 15.9 s when each Set parsed and checked the text. The Sets
// that wait parse and check it once, so a similar Apply took 0.12 s.
//
// An Apply that set each key of a mapping of 20000 keys, 184 KiB of text,
// took about 1.5 times as long as an Apply that set one of its keys. The
// parse and the check of the text, which an Apply of one Set also runs,
// took most of that time.
//
// A program that edits untrusted input should keep the byte limits and the
// alias limit of its Source on, which [niceyaml.WithByteLimit],
// [niceyaml.WithDocumentByteLimit], and [niceyaml.WithAliasLimit] set.
// Those limits bound the text that the Apply starts from, so they bound
// the cost of each call that does not grow the text. They do not bound the
// number of calls, so the byte limit alone does not bound the cost of an
// Apply. The calls read the text without the limits, and Apply checks the
// limits again only after the last call. A deadline on ctx bounds the
// number of calls, and the number of Sets that run again.
//
// Apply checks ctx before each call of fn. When ctx has ended, Apply
// returns its error, bound to the user's Source, and the Doc drops the
// edits of the calls so far. So fn runs zero times on a context that ended
// before the Apply. To let an Apply finish after its context ends, pass it
// the context that [context.WithoutCancel] returns.
//
// A panic that leaves a call of fn fails the Apply with an error that
// holds a [*niceyaml.PanicError] with the value and the stack of the
// panic. A write of a [Node] lets a panic of a marshaler or of go-yaml's
// encoder through to fn, so such a panic fails the Apply too. The error of
// the panic replaces a problem that the call recorded before the panic,
// and the Sets that wait do not run. The error binds at the place of the
// call. Its message names the label of [WithLabel], or "the edit", as in
// "the edit panicked: boom".
//
// The error of a panic matches what the value of the panic matches, except
// the decode and syntax sentinels of the niceyaml package, such as
// [niceyaml.ErrDecode]. A caller thus tests for the PanicError before a
// sentinel such as [ErrEngine]. [niceyaml.IsInvalid] does not report the
// error.
//
// Apply returns the first problem, bound in the user's text, and stops
// there. A failed Apply leaves the Doc as it found it, so the Doc drops
// every edit of the calls before the problem.
//
// Apply returns an error that matches [ErrUsage], and calls fn zero times,
// for a path that does not start at `$` or that holds a `~`. It returns an
// error that matches [ErrNested] for a call from a Func of the same Doc.
// The outer Apply fails with that error only when its Func returns it. A
// text whose aliases expand past the alias limit also fails before fn
// runs, with the error that a decode of the text gives. A path whose
// matches read through an alias that the text does not resolve, such as an
// alias of a reference document at a `<<` merge key, fails the Apply too.
// That problem reads as the problem of such a path of [Node.At] does, and
// it binds at the alias.
func (d *Doc) Apply(ctx context.Context, path paths.Path, fn Func, opts ...ApplyOption) error {
	if d.applying {
		return ErrNested
	}

	var cfg applyConfig

	for _, opt := range opts {
		opt(&cfg)
	}

	d.last = Applied{Label: cfg.label, Path: path}

	if !path.IsAbsolute() || holdsKey(path) {
		d.last.Err = fmt.Errorf("%w, not %s", errPath, path)

		return d.last.Err
	}

	d.applying = true
	d.ops = nil
	saved := d.save()
	passed := false

	// A panic outside a call of fn leaves the Doc as it found it too.
	defer func() {
		if !passed {
			d.restore(saved)
		}

		d.endApply()
	}()

	err := d.run(ctx, path, fn, cfg)
	passed = err == nil

	d.finish(saved, err)

	return err
}

// run runs fn on each place that path selects, as the Apply that cfg
// describes, and checks the result.
func (d *Doc) run(ctx context.Context, path paths.Path, fn Func, cfg applyConfig) error {
	start := d.save()
	d.applyCtx = ctx

	// A text whose aliases take a decode past the alias limit fails with
	// the error of that decode, before the calls read its aliases.
	if aliasing.PastLimit(d.node) {
		err := d.userDecode(ctx)
		if err != nil {
			return err
		}
	}

	d.begin(cfg.label)

	if !cfg.unprotected {
		d.guardValues()
	}

	nodes, err := d.matches(path)
	if err != nil {
		return err
	}

	d.sel = make([]placeEntry, len(nodes))
	for i, n := range nodes {
		d.sel[i] = placeEntry{node: n, before: n.path, skipped: cfg.skip[i]}
	}

	for i, n := range nodes {
		if cfg.skip[i] || n.gone || d.displaced(n) {
			continue
		}

		d.place = i

		// Each call that does not wait parses and checks the whole text,
		// so the context bounds the number of such calls.
		err := ctx.Err()
		if err != nil {
			// The first Set that waits runs again before the check of the
			// context. So its problem fails the Apply in place of the
			// error of the context. A later Set that waits finds the
			// context ended, and the Apply fails with the error of the
			// context.
			d.settle()

			if d.callErr != nil {
				return d.callErr
			}

			return d.user.Bind(err) //nolint:wrapcheck // The error binds in the user's text.
		}

		err = d.call(ctx, n, fn)
		if err != nil {
			return err
		}
	}

	d.settle()

	if d.callErr != nil {
		return d.callErr
	}

	return d.check(ctx, start)
}

// call runs fn on n, one call of the Func of the Apply running, and
// returns the problem that fails the Apply, as [Doc.endCall] gives it. For
// a panic that leaves fn, call returns an error that holds a
// [*niceyaml.PanicError], bound at n, in place of a problem that the call
// recorded before the panic. It does not run the Sets that wait. When a
// panic interrupts a write, call restores the text that the write found,
// even when fn recovers the panic and returns. The error of the call binds
// in that text. No state of that write, such as the detail that names it,
// reaches the binding, a later call, or a later Apply.
func (d *Doc) call(ctx context.Context, n *Node, fn Func) error {
	returned := false

	err := hook.Guard(d.subject(), func() error {
		err := fn(ctx, n)
		returned = true

		return err
	})

	if returned {
		// The flag calling is true here only when fn recovered a panic
		// that interrupted a write.
		if d.calling {
			d.undoCall(true)

			d.calling, d.found, d.callNamed = false, nil, ""
			d.endRunning()
		}

		return d.endCall(n, err)
	}

	if d.calling {
		d.undoCall(true)
	}

	d.calling, d.found, d.callNamed, d.callErr = false, nil, "", nil
	d.endRunning()

	return n.bind(err)
}

// holdsKey reports whether path holds a `~` selector.
func holdsKey(path paths.Path) bool {
	for sel := range path.Selectors() {
		if sel.Kind == paths.SelectorKey {
			return true
		}
	}

	return false
}

// endApply ends the Apply running. Its nodes stop taking edits, and the
// Doc drops what its calls kept, as [Doc.endCalls] drops it.
func (d *Doc) endApply() {
	for _, n := range d.nodes {
		n.ended = true
	}

	d.nodes, d.guards = nil, nil
	d.applying = false
	d.queue, d.queueing, d.replaying, d.deferring, d.deferred = nil, false, false, false, nil
	d.applyCtx = nil
	d.callReason, d.place, d.sel = "", 0, nil
	d.endCalls()
}

// Text returns the current text of the document. During an Apply, Text
// returns the text after the last call that passed.
//
// The tokenizer can drop a byte order mark after the first line of the
// document. For example, it drops one after a comment line in the prefix
// of the document. Text writes such a mark in front of the line where the
// user wrote it. When an edit removed that line, Text writes the mark in
// front of the next line of the user's text that the edits kept. Text
// leaves the mark out when the edits removed all of the text after it. An
// edit can write content in front of the line of a mark in the prefix of
// the document. Text then writes the mark in front of that content, where
// the tokenizer still drops it.
//
// A mark at the start of the document stands before the text of the
// document, so Text leaves it out, and [FileText] keeps it. Before the
// first edit, Text thus returns the bytes that [niceyaml.Node.Text]
// returns for the document, without a mark at its start.
func (d *Doc) Text() string {
	d.settle()

	return d.withMarks(d.textMarks())
}

// markPlace is a byte order mark that [Doc.Text] writes. The mark stands
// before the byte at in the current text, and mark is its index in the
// marks of the Doc.
type markPlace struct {
	at, mark int
}

// textMarks returns the places of the marks that [Doc.Text] writes, in the
// order of the current text.
func (d *Doc) textMarks() []markPlace {
	if len(d.marks) == 0 {
		return nil
	}

	var (
		places []markPlace
		next   = 0
		last   = 0
	)

	// The tokenizer drops a mark at the start of each line up to the first
	// line of content of the text. Those lines make the prefix of the
	// document.
	prefix, content := bom.ContentStart(d.orig), bom.ContentStart(d.cur)

	for i := range len(d.cur) {
		if next == len(d.marks) {
			break
		}

		o := d.origin[i]
		if o < d.marks[next] {
			continue
		}

		// The mark stands at the start of the line of the first byte at or
		// after its place that the edits kept, before the bytes that an
		// edit wrote there. A mark of the prefix remains in the prefix.
		// When an edit wrote content in front of its line, the mark stands
		// before that content.
		at := strings.LastIndexByte(d.cur[:i], '\n') + 1
		if d.marks[next] <= prefix {
			at = min(at, content)
		}

		at = max(at, last)
		last = at

		for next < len(d.marks) && d.marks[next] <= o {
			next++
		}

		// Of the marks that the line takes, the one nearest the byte
		// stands for them all.
		places = append(places, markPlace{at: at, mark: next - 1})
	}

	// A mark at the end of the text stands after the last byte of the
	// user.
	if next < len(d.marks) && d.marks[next] == len(d.orig) && d.cur != "" &&
		d.origin[len(d.cur)-1] == len(d.orig)-1 {
		places = append(places, markPlace{at: len(d.cur), mark: next})
	}

	return places
}

// withMarks returns the current text with a byte order mark at each of
// places.
func (d *Doc) withMarks(places []markPlace) string {
	if len(places) == 0 {
		return d.cur
	}

	var (
		b    strings.Builder
		last = 0
	)

	for _, p := range places {
		b.WriteString(d.cur[last:p.at])
		b.WriteString(bom.Mark)

		last = p.at
	}

	b.WriteString(d.cur[last:])

	return b.String()
}

// FileText returns the text of src, with the [Doc.Text] of each [Doc] in
// place of the text of its document. FileText keeps the text of the other
// documents of src, and each byte order mark before a document. A program
// that edits several documents of one file passes the Doc of each, in any
// order. Without a Doc, FileText returns the text of src as it is. A
// program that edits only the documents that match a test can thus pass
// the Docs that it made, even when no document matched.
//
// For a src with [niceyaml.Source.Layers], FileText returns the merged
// text that niceyaml wrote from every layer. A program must not write that
// text to the file that [niceyaml.Source.FilePath] names. The file then
// holds the values of the other layers and loses its comments. A program
// that writes a file edits the document of each layer instead, as [New]
// describes.
//
// FileText returns an error that matches [ErrUsage] when a Doc comes from
// another [niceyaml.Source] than src, and when two Docs come from one
// document.
//
// With one Doc or more, FileText checks the text that it returns against
// the byte limit of src, which [niceyaml.Source.ByteLimit] reports.
// [Doc.Apply] checks its document against the other documents as the user
// wrote them. So the Docs of several documents can each keep the limit and
// together break it. A text past the limit fails with the message that src
// gives such a text, as in "app.yaml: file is larger than 256 KiB". The
// error matches [niceyaml.ErrLimit], and [niceyaml.IsInvalid] does not
// report it. A program that writes a larger file builds src with a larger
// limit. Without a Doc, the text is the text of src, and FileText does not
// check it.
//
// During an Apply, FileText reads the text of each Doc as Doc.Text does.
// That text stands between two calls. So FileText can report the byte
// limit for a text that a later call brings back within it.
func FileText(src *niceyaml.Source, docs ...*Doc) (string, error) {
	sorted := slices.Clone(docs)
	slices.SortStableFunc(sorted, func(a, b *Doc) int { return a.start - b.start })

	var (
		b    strings.Builder
		text = src.Text()
		last = 0
	)

	for i, d := range sorted {
		switch {
		case d.user.Source() != src:
			return "", fmt.Errorf("%w, not a Doc of another Source", errFileTextSources)
		case i > 0 && d.start < last:
			return "", fmt.Errorf("%w, not the document at line %d twice", errFileTextTwice, d.base+1)
		}

		b.WriteString(text[last:d.start])
		b.WriteString(d.Text())

		last = d.end
	}

	b.WriteString(text[last:])

	// Without a Doc, the text is the user's text, which the check does not
	// cover. A path binds in one document, not in the file. So the error
	// names src alone, as the error of a load of the file does.
	if limit := src.ByteLimit(); len(docs) > 0 && b.Len() > limit {
		return "", src.Bind(niceyaml.Unchecked(&niceyaml.LimitError{Kind: niceyaml.LimitBytes, Max: limit}))
	}

	return b.String(), nil
}

// Node returns the current text of the document as a document, whose
// errors bind in the user's text. An error keeps the path that it names,
// as the Errors section of the package documentation describes. During an
// Apply, Node reads the document as [Doc.Text] does.
//
// A program that parses a copy of the text passes the node as the home of
// [niceyaml.NewSourceFromDerived]. Each error of the copy then binds in
// the user's text. A nil locate fits a copy that keeps every line and
// column of the node:
//
//	n := d.Node()
//	work := niceyaml.NewSourceFromDerived(n.Source().Text(), n, nil)
func (d *Doc) Node() *niceyaml.Node {
	d.settle()

	return d.node
}

// MarshalYAML returns the value that go-yaml's encoder writes for the Doc.
// That value is the value of the current text of the document, as
// [niceyaml.Node.MarshalYAML] returns it for the Node that [Doc.Node]
// returns. [encoder.Marshal] thus writes a Doc, or a value that holds Docs,
// as the values of the documents after the edits. The encode does not write
// the comments, the quotes, or the block and flow styles of the text. A
// program that keeps them writes [Doc.Text] instead.
//
// MarshalYAML fails as a decode of that Node fails. A Doc of an empty
// document and a nil Doc each encode as null. A Doc that is not behind a
// pointer encodes by the rule that [niceyaml.Node.MarshalYAML] gives for
// such a [niceyaml.Node].
func (d *Doc) MarshalYAML(ctx context.Context) (any, error) {
	if d == nil {
		return nil, nil //nolint:nilnil // A nil pointer encodes as null.
	}

	return d.Node().MarshalYAML(ctx) //nolint:wrapcheck // The error binds in the user's text.
}

// Edited reports whether the text of the document differs from the text
// that [New] took.
func (d *Doc) Edited() bool {
	d.settle()

	return d.cur != d.orig
}

// Removals returns the values of the user's text that [Node.Remove],
// [Node.Update], and [Node.Set] record as removed, in the order of the
// calls. Each of those calls says which values it records. Removals omits
// each value that an earlier edit created.
func (d *Doc) Removals() []Removal {
	d.settle()

	return slices.Clone(d.removals)
}
